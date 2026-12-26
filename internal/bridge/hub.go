// Package bridge owns Messenger's view of a single linked WhatsApp device.
package bridge

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

type Config struct{ Email, Password, Ticket, WebURL, MSNPAddr string }
type Contact struct {
	ID, Email, Name string
	LastOutbound    time.Time
	GroupVerified   bool // joined room verified on the current connection
	GroupWritable   bool // current permission to send to that room
}

func (c Contact) Online(now time.Time) bool {
	return c.GroupVerified || (!c.LastOutbound.IsZero() && now.Before(c.LastOutbound.Add(presenceWindow)))
}

type Event struct {
	Kind            string
	Contact         Contact
	Text, MessageID string
	Picture         []byte // immutable selected profile bytes; never persisted
	Image           ImageOffer
	// Sent is the WhatsApp timestamp of a queued message or image offer;
	// zero when unknown (for example, inbox rows from before history existed).
	Sent time.Time
}
type Sink interface {
	SetGroupStates(map[string]GroupState) error
	SetGroupState(id string, state GroupState, joined bool) error
	InvalidateGroupWrites() error
	Upsert(id, name string)
	Import(id, name string, entries []HistoryEntry) error
	LinkedMessage(id, name, messageID, text string, timestamp time.Time) error
	HistoryAnchor(id string) (HistoryEntry, error)
	Incoming(id, name, messageID, text string, timestamp time.Time) error
	IncomingWithReadTarget(id, name, messageID, text string, timestamp time.Time, target ReadTarget) error
	IncomingImage(id,name,mid,text string,stamp time.Time,target ReadTarget,ref []byte,size int64,mime string) error
	AlreadyRead([]ReadTarget) error
	PictureChanged(id string)
	Merge(fromID, toID string)
	Reset()
}
type Transport interface {
	Send(context.Context, string, string) error
	Photo(context.Context, string) ([]byte, error)
}

type Hub struct {
	mu        sync.Mutex
	db        *sql.DB
	transport Transport
	subs      map[chan Event]struct{}
	photoSession uint64 // invalidates owner reads across a reset or transport change
	readSession context.Context
	endReadSession context.CancelFunc
	readSlot chan struct{}
	bookReadRevision atomic.Uint64
	wake      chan struct{}
	fatal     chan error
	closed    bool
}

func Open(dir string) (*Hub, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "bridge.db"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	err = initStore(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	readSession, cancel := context.WithCancel(context.Background())
	return &Hub{db: db, subs: make(map[chan Event]struct{}), wake: make(chan struct{}, 1), fatal: make(chan error, 1), readSession: readSession, endReadSession: cancel, readSlot: make(chan struct{}, 1)}, nil
}
func (h *Hub) SetTransport(t Transport) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.transport = t
	h.photoSession++
	h.renewReadSession()
}

func (h *Hub) renewReadSession() {
	h.endReadSession()
	h.readSession, h.endReadSession = context.WithCancel(context.Background())
}
func (h *Hub) Errors() <-chan error     { return h.fatal }

// AddressBookRead marks a completed authenticated roster response, not a
// change to the address book. A revision coalesces a burst of HTTP reads
// without queueing roster copies or racing the notification command channel.
func (h *Hub) AddressBookRead() { h.bookReadRevision.Add(1) }
func (h *Hub) AddressBookReadRevision() uint64 { return h.bookReadRevision.Load() }
func (h *Hub) fail(err error) {
	if err != nil && !h.closed {
		select {
		case h.fatal <- err:
		default:
		}
	}
}
func (h *Hub) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	h.closed = true
	h.endReadSession()
	h.disconnect()
	return h.db.Close()
}
func (h *Hub) disconnect() {
	for ch := range h.subs {
		delete(h.subs, ch)
		close(ch)
	}
}
func (h *Hub) Subscribe() (<-chan Event, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := make(chan Event, 256)
	if h.closed {
		close(ch)
	} else {
		h.subs[ch] = struct{}{}
	}
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// Slow consumers reconnect for a fresh roster and replay the durable inbox.
func (h *Hub) publish(e Event) {
	for ch := range h.subs {
		select {
		case ch <- e:
		default:
			delete(h.subs, ch)
			close(ch)
		}
	}
}
func (h *Hub) schedule() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}
func emailFor(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:16]) + "@wa.invalid"
}
func fallbackName(id string) string {
	user, server, _ := strings.Cut(id, "@")
	if server == "s.whatsapp.net" {
		return "+" + user
	}
	return user
}

type scanner interface{ Scan(...any) error }

func scanContact(row scanner) (c Contact, err error) {
	var ms int64
	var grant groupGrant
	err = row.Scan(&c.ID, &c.Email, &c.Name, &ms, &grant)
	c.applyGroupGrant(grant)
	if ms != 0 {
		c.LastOutbound = time.UnixMilli(ms)
	}
	return
}

const fields = `id,email,name,last_outbound`
const rosterFields = fields + `,group_grant`
const canonical = `COALESCE((SELECT target FROM aliases WHERE id=?1 AND id NOT GLOB '*@g.us' AND target NOT GLOB '*@g.us'),?1)`

func (h *Hub) Contacts() []Contact {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listContacts(`SELECT ` + rosterFields + ` FROM roster ORDER BY name COLLATE NOCASE,id`)
}

// Caller holds h.mu.
func (h *Hub) listContacts(query string) []Contact {
	rows, err := h.db.Query(query)
	if err != nil {
		h.fail(err)
		return nil
	}
	defer rows.Close()
	var all []Contact
	for rows.Next() {
		c, err := scanContact(rows)
		if err != nil {
			h.fail(err)
			return nil
		}
		all = append(all, c)
	}
	h.fail(rows.Err())
	return all
}
func (h *Hub) ByEmail(email string) (Contact, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c, err := scanContact(h.db.QueryRow(`SELECT `+rosterFields+` FROM roster WHERE email=?1 OR id=(SELECT target FROM aliases WHERE email=?1 AND id NOT GLOB '*@g.us' AND target NOT GLOB '*@g.us')`, email))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		h.fail(err)
	}
	return c, err == nil
}
func (h *Hub) Upsert(id, name string) { _ = h.Import(id, name, nil) }
func (h *Hub) Import(id, name string, entries []HistoryEntry) error {
	return h.ingest(id, name, entries, nil)
}

type liveMessage struct {
	target ReadTarget
	image  *incomingImage
}

// LinkedMessage mirrors a live send from another device, never a history
// import or a local send receipt. It must not create inbox or read work.
func (h *Hub) LinkedMessage(id, name, mid, text string, t time.Time) error {
	return h.ingest(id, name, []HistoryEntry{{MessageID: mid, Text: text, Timestamp: t, Outbound: true}}, &liveMessage{})
}
func (h *Hub) Incoming(id, name, mid, text string, t time.Time) error {
	return h.IncomingWithReadTarget(id, name, mid, text, t, ReadTarget{})
}

func (h *Hub) IncomingWithReadTarget(id, name, mid, text string, t time.Time, target ReadTarget) error {
	return h.ingest(id, name, []HistoryEntry{{MessageID: mid, Text: text, Timestamp: t}}, &liveMessage{target: target})
}
func (h *Hub) PictureChanged(id string) {
	h.contactEvent("picture", id, nil)
}

// ProfileViewed hands the authenticated viewer's immutable photo bytes to the
// notification session without changing presence or persisting the image.
func (h *Hub) ProfileViewed(id string, picture []byte) {
	h.contactEvent("profile-viewed", id, picture)
}

func (h *Hub) contactEvent(kind, id string, picture []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c, err := scanContact(h.db.QueryRow(`SELECT `+rosterFields+` FROM roster WHERE id=`+canonical, id))
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		h.fail(err)
		return
	}
	h.publish(Event{Kind: kind, Contact: c, Picture: picture})
}
func (h *Hub) ingest(id, name string, entries []HistoryEntry, live *liveMessage) (result error) {
	source := id
	if id == "" {
		return errors.New("missing contact ID")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return errors.New("bridge closed")
	}
	defer func() { h.fail(result) }()
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = tx.QueryRow(`SELECT `+canonical, id).Scan(&id); err != nil {
		return err
	}
	prev, err := scanContact(tx.QueryRow(`SELECT `+rosterFields+` FROM roster WHERE id=?`, id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	group := isGroup(id)
	if group && !prev.GroupVerified {
		// A delayed live/history stanza is not membership evidence.
		return nil
	}
	c := prev
	c.ID = id
	if c.Email == "" {
		c.Email = emailFor(id)
	}
	if !group && name != "" {
		c.Name = name
	} else if c.Name == "" {
		c.Name = fallbackName(id)
	}
	// id has been canonicalized; retain the key on the originating stanza too.
	t, inserted, err := saveHistory(tx, id, source, entries)
	if err != nil {
		return err
	}
	if !group && t.After(c.LastOutbound) {
		c.LastOutbound = time.UnixMilli(t.UnixMilli())
	}
	changed := prev.ID == "" || c.Name != prev.Name || !c.LastOutbound.Equal(prev.LastOutbound)
	if changed {
		var ms int64
		if !c.LastOutbound.IsZero() {
			ms = c.LastOutbound.UnixMilli()
		}
		_, err = tx.Exec(`INSERT INTO contacts VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,last_outbound=excluded.last_outbound,active=excluded.active`, id, c.Email, c.Name, ms, c.Online(time.Now()))
		if err != nil {
			return err
		}
	}
	var added bool
	var deliveryID string
	fresh := live != nil && inserted
	inbound := fresh && !entries[0].Outbound
	if inbound {
		if err := storeReadTarget(tx, id, source, entries[0].MessageID, live.target); err != nil {
			return err
		}
		if live.image != nil {
			if err := storeImage(tx, id, live.target.OwnerID, live.image); err != nil {
				return err
			}
		}
	}
	if inbound && entries[0].Text != "" {
		deliveryID = entries[0].MessageID
		if group {
			// messages.mid predates groups and is globally unique. Distinguish
			// the room as well as the participant-scoped stanza key.
			deliveryID = "group\x00" + id + "\x00" + deliveryID
		}
		res, err := tx.Exec(`INSERT INTO messages(mid,peer,body) VALUES(?,?,?) ON CONFLICT(mid) DO NOTHING`, deliveryID, id, entries[0].Text)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		added = n == 1
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if changed {
		h.publish(Event{Kind: "contact", Contact: c})
		h.schedule()
	}
	imageAdded := inbound && live.image != nil
	if imageAdded && !changed {
		h.schedule()
	}
	if fresh && entries[0].Outbound && entries[0].Text != "" {
		m := entries[0]
		h.publish(Event{Kind: "linkedMessage", Contact: c, MessageID: m.MessageID, Text: m.Text, Sent: m.Timestamp})
	} else if added || imageAdded {
		h.publish(Event{Kind: "message", Contact: c, MessageID: deliveryID, Text: entries[0].Text})
	} else if inserted && !changed {
		h.publish(Event{Kind: "rosterActivity"})
	}
	return nil
}
func (h *Hub) Pending() []Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	rows, err := h.db.Query(`SELECT roster.id,email,name,last_outbound,group_grant,mid,body FROM messages JOIN roster ON peer=roster.id WHERE body IS NOT NULL ORDER BY messages.rowid`)
	if err != nil {
		h.fail(err)
		return nil
	}
	defer rows.Close()
	var pending []Event
	for rows.Next() {
		e := Event{Kind: "message"}
		var ms int64
		var grant groupGrant
		if err := rows.Scan(&e.Contact.ID, &e.Contact.Email, &e.Contact.Name, &ms, &grant, &e.MessageID, &e.Text); err != nil {
			h.fail(err)
			return nil
		}
		e.Contact.applyGroupGrant(grant)
		if ms != 0 {
			e.Contact.LastOutbound = time.UnixMilli(ms)
		}
		pending = append(pending, e)
	}
	h.fail(rows.Err())
	rows.Close()
	for i := range pending {
		// Group inbox IDs are "group\x00<room>\x00<stanza id>"; history keeps the stanza id.
		e := &pending[i]
		mid := strings.TrimPrefix(e.MessageID, "group\x00"+e.Contact.ID+"\x00")
		var sent int64
		err := h.db.QueryRow(`SELECT stamp FROM history WHERE peer=? AND mid=? AND outbound=0`, e.Contact.ID, mid).Scan(&sent)
		if err == nil {
			e.Sent = time.UnixMilli(sent)
		} else if !errors.Is(err, sql.ErrNoRows) {
			h.fail(err)
		}
	}
	return h.pendingImages(pending)
}
func (h *Hub) Delivered(mid string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := h.db.Exec(`UPDATE messages SET body=NULL WHERE mid=? AND body IS NOT NULL`, mid)
	h.fail(err)
}
func (h *Hub) route(id string, sending bool) (Transport, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.routeLocked(id, sending)
}

func (h *Hub) routeLocked(id string, sending bool) (Transport, string, error) {
	if h.transport == nil || h.closed {
		return nil, "", errors.New("WhatsApp transport unavailable")
	}
	var target string
	var grant groupGrant
	err := h.db.QueryRow(`SELECT id,group_grant FROM roster WHERE id=`+canonical, id).Scan(&target, &grant)
	if err != nil {
		return nil, "", fmt.Errorf("unknown WhatsApp contact: %w", err)
	}
	if isGroup(target) {
		if grant == grantNone {
			return nil, "", errors.New("WhatsApp group is not verified on this connection")
		}
		if sending && grant != grantWrite {
			return nil, "", errors.New("WhatsApp group is not writable")
		}
	}
	return h.transport, target, nil
}
func (h *Hub) Send(ctx context.Context, id, text string) error {
	if text == "" {
		return errors.New("empty message")
	}
	return h.sendReply(ctx, id, func(ctx context.Context,tr Transport, peer string) error { return tr.Send(ctx,peer,text) })
}
func (h *Hub) Photo(ctx context.Context, id string) ([]byte, error) {
	tr, id, err := h.route(id, false)
	if err != nil {
		return nil, err
	}
	return tr.Photo(ctx, id)
}

// OwnPhoto is intentionally separate from contact-photo routing. Transports
// without owner-tile support cannot fall back to a caller-selected contact.
func (h *Hub) OwnPhoto(ctx context.Context) ([]byte, error) {
	h.mu.Lock()
	provider, ok := h.transport.(interface {
		OwnPhoto(context.Context) ([]byte, error)
	})
	session, closed := h.photoSession, h.closed
	h.mu.Unlock()
	if !ok || closed {
		return nil, errors.New("WhatsApp owner picture unavailable")
	}
	data, err := provider.OwnPhoto(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.photoSession != session {
		return nil, errors.New("WhatsApp owner picture session ended")
	}
	return data, err
}

func (h *Hub) Merge(from, to string) {
	if from == to || from == "" || to == "" || isGroup(from) || isGroup(to) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	tx, err := h.db.Begin()
	if err != nil {
		h.fail(err)
		return
	}
	defer tx.Rollback()
	var existing string
	err = tx.QueryRow(`SELECT target FROM aliases WHERE id=?`, from).Scan(&existing)
	if err == nil && existing == to {
		return
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		h.fail(err)
		return
	}
	old, err := scanContact(tx.QueryRow(`SELECT `+fields+`,0 FROM contacts WHERE id=?`, from))
	hadOld := err == nil
	if !hadOld && !errors.Is(err, sql.ErrNoRows) {
		h.fail(err)
		return
	}
	if hadOld {
		var ms int64
		if !old.LastOutbound.IsZero() {
			ms = old.LastOutbound.UnixMilli()
		}
		_, err = tx.Exec(`INSERT INTO contacts VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET last_outbound=max(last_outbound,excluded.last_outbound),active=max(active,excluded.active),name=CASE WHEN name=? THEN excluded.name ELSE name END`, to, emailFor(to), old.Name, ms, old.Online(time.Now()), fallbackName(to))
		if err != nil {
			h.fail(err)
			return
		}
	}
	if _, err = tx.Exec(`UPDATE OR IGNORE history SET source=COALESCE(source,peer),peer=? WHERE peer=?`, to, from); err != nil {
		h.fail(err)
		return
	}
	if _, err = tx.Exec(`DELETE FROM history WHERE peer=?`, from); err != nil {
		h.fail(err)
		return
	}
	_, err = tx.Exec(`UPDATE messages SET peer=? WHERE peer=?`, to, from)
	if err != nil {
		h.fail(err)
		return
	}
	if _, err = tx.Exec(`UPDATE read_candidates SET peer=? WHERE peer=?`, to, from); err != nil {
		h.fail(err)
		return
	}
	if _,err=tx.Exec(`UPDATE image_offers SET peer=? WHERE peer=?`,to,from);err!=nil{h.fail(err);return}
	_, err = tx.Exec(`DELETE FROM contacts WHERE id=?`, from)
	if err != nil {
		h.fail(err)
		return
	}
	_, err = tx.Exec(`UPDATE aliases SET target=? WHERE target=?`, to, from)
	if err != nil {
		h.fail(err)
		return
	}
	_, err = tx.Exec(`INSERT INTO aliases VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET target=excluded.target`, from, emailFor(from), to)
	if err != nil {
		h.fail(err)
		return
	}
	if err = tx.Commit(); err != nil {
		h.fail(err)
		return
	}
	if hadOld {
		h.disconnect()
		h.schedule()
	}
}
func (h *Hub) Reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.photoSession++
	h.renewReadSession()
	_, err := h.db.Exec(`BEGIN; DELETE FROM book_fields; DELETE FROM offline_receipts; DELETE FROM image_offers; DELETE FROM read_candidates; DELETE FROM messages; DELETE FROM history; DELETE FROM aliases; DELETE FROM contacts; DELETE FROM wa_groups; COMMIT;`)
	h.fail(err)
	h.disconnect()
	h.schedule()
}

// Run sleeps until the next real expiry, not once per contact or client.
func (h *Hub) Run(ctx context.Context) {
	for {
		d := h.expire(time.Now())
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-h.wake:
			t.Stop()
		case <-t.C:
		}
	}
}
func (h *Hub) expire(now time.Time) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 24 * time.Hour
	}
	cut := now.Add(-presenceWindow).UnixMilli()
	rows, err := h.db.Query(`UPDATE contacts SET active=0 WHERE active=1 AND last_outbound<=? RETURNING `+fields+`,0`, cut)
	if err != nil {
		h.fail(err)
		return time.Hour
	}
	for rows.Next() {
		c, err := scanContact(rows)
		if err != nil {
			h.fail(err)
			break
		}
		h.publish(Event{Kind: "contact", Contact: c})
	}
	h.fail(rows.Err())
	h.fail(rows.Close())
	if _,err=h.db.Exec(`DELETE FROM image_offers WHERE expires<=?`,now.Unix());err!=nil{h.fail(err);return time.Hour}
	var next sql.NullInt64
	err = h.db.QueryRow(`SELECT min(deadline) FROM (SELECT min(last_outbound)+? AS deadline FROM contacts WHERE active=1 UNION ALL SELECT min(expires)*1000 FROM image_offers)`,presenceWindow.Milliseconds()).Scan(&next)
	if err != nil {
		h.fail(err)
	}
	if !next.Valid {
		return 24 * time.Hour
	}
	return time.UnixMilli(next.Int64).Sub(now)
}
