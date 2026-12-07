package bridge

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// ReadTarget is the original inbound WA stanza, not a display identity. The
// adapter supplies OwnerID at ingestion; the bridge attaches OwnerSession only
// on an authorized reply. The transport revalidates both at the wire boundary.
type ReadTarget struct {
	OwnerID, ChatID, SenderID, MessageID string
	OwnerSession <-chan struct{}
}

type readTransport interface {
	ReadOwner() (string, <-chan struct{})
	MarkRead(context.Context, []ReadTarget) error
}

// Never backfill candidates from archive or inbox rows. Neither records a
// verified unread stanza and its authenticated receiving account.
const readSchema = `CREATE TABLE IF NOT EXISTS read_candidates(
 seq INTEGER PRIMARY KEY AUTOINCREMENT,owner TEXT NOT NULL,peer TEXT NOT NULL,
 chat TEXT NOT NULL,sender TEXT NOT NULL,mid TEXT NOT NULL,done INTEGER NOT NULL DEFAULT 0,UNIQUE(owner,chat,sender,mid));
CREATE INDEX IF NOT EXISTS read_reply ON read_candidates(owner,peer,chat,seq) WHERE done=0;
CREATE INDEX IF NOT EXISTS read_batch ON read_candidates(owner,chat,sender,seq) WHERE done=0;`

func storeReadTarget(tx *sql.Tx, peer, source, key string, t ReadTarget) error {
	if t.OwnerID == "" || t.ChatID != source || t.MessageID == "" {
		return nil
	}
	if isGroup(peer) {
		// The history key may prefer an author's LID. A receipt must instead
		// carry the actual participant address from the authenticated stanza.
		_, raw, ok := strings.Cut(key, "\x00")
		if !ok || t.SenderID == "" || raw != t.MessageID {
			return nil
		}
	} else if t.SenderID != "" || key != t.MessageID {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO read_candidates(owner,peer,chat,sender,mid) VALUES(?,?,?,?,?) ON CONFLICT(owner,chat,sender,mid) DO NOTHING`, t.OwnerID, peer, t.ChatID, t.SenderID, t.MessageID)
	return err
}

// AlreadyRead consumes exact, authenticated receipts from this account's other
// devices. Record even a receipt that precedes its live message; replaying
// either event must not turn a known-read stanza into a new candidate.
func (h *Hub) AlreadyRead(targets []ReadTarget) error {
	if len(targets) == 0 {
		return nil
	}
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO read_candidates(owner,peer,chat,sender,mid,done) VALUES(?,'',?,?,?,1)
 ON CONFLICT(owner,chat,sender,mid) DO UPDATE SET done=1 WHERE done=0`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, t := range targets {
		if t.OwnerID == "" || t.ChatID == "" || t.MessageID == "" || isGroup(t.ChatID) != (t.SenderID != "") {
			continue
		}
		if _, err = stmt.Exec(t.OwnerID, t.ChatID, t.SenderID, t.MessageID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type readEdge struct {
	chat string
	cutoff int64
}

func (h *Hub) replyEdges(ctx context.Context, owner, peer string) ([]readEdge, error) {
	// Freeze the exact source chats as well as their arrival watermarks before
	// sending. A concurrent PN/LID merge cannot expand this authorization.
	rows, err := h.db.QueryContext(ctx, `SELECT chat,max(seq) FROM read_candidates WHERE done=0 AND owner=?2 AND peer=`+canonical+` GROUP BY chat`, peer, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var edges []readEdge
	for rows.Next() {
		var e readEdge
		if err := rows.Scan(&e.chat, &e.cutoff); err != nil {
			return nil, err
		}
		edges = append(edges, e)
	}
	return edges, rows.Err()
}

type replyOwnerKey struct{}
type replyOwner struct { owner string; epoch <-chan struct{} }

// ReplyOwnerMatches lets a transport bind its own grant to the account that
// initiated the reply, rather than whichever account completed an upload.
func ReplyOwnerMatches(ctx context.Context, owner string, epoch <-chan struct{}) bool {
	scope,bound:=ctx.Value(replyOwnerKey{}).(replyOwner)
	return !bound || (scope.owner==owner && scope.epoch==epoch)
}

func (h *Hub) sendReply(ctx context.Context, peer string, send func(context.Context,Transport,string) error) error {
	h.mu.Lock()
	tr, peer, err := h.routeLocked(peer, true)
	session := h.readSession
	h.mu.Unlock()
	if err != nil {
		return err
	}
	ctx,cancel:=context.WithCancel(ctx)
	defer cancel()
	stop:=context.AfterFunc(session,cancel)
	defer stop()
	if err:=session.Err();err!=nil{return err}
	r, ok := tr.(readTransport)
	if !ok {
		return send(ctx,tr,peer)
	}
	// Do not hold a Hub lock or SQL connection during a transport call: the
	// adapter can write a live stanza or the outbound ACK back into this Hub.
	owner, changed := r.ReadOwner()
	var edges []readEdge
	if owner != "" && changed != nil && session.Err() == nil {
		edges, err = h.replyEdges(ctx, owner, peer)
		if err != nil {
			return err
		}
	}
	if changed != nil {
		select {case <-changed:return context.Canceled;default:}
	}
	if err:=session.Err();err!=nil{return err}
	ctx=context.WithValue(ctx,replyOwnerKey{},replyOwner{owner,changed})
	if err := send(ctx,tr,peer); err != nil {
		return err
	}
	if len(edges) != 0 {
		h.readAfterReply(ctx, session, r, owner, changed, edges)
	}
	// WA already confirmed the user's reply. Receipt/network failure must
	// never translate into a failed MSN send and a duplicate user message.
	return nil
}

func (h *Hub) readAfterReply(ctx, session context.Context, r readTransport, owner string, changed <-chan struct{}, edges []readEdge) {
	// If WA is unavailable, leave the remaining exact candidates on disk for
	// the next confirmed reply in this chat. No timer or login can mark read.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(session, cancel)
	defer stop()
	// Simultaneous replies must not submit the same successful receipt twice.
	select {
	case h.readSlot <- struct{}{}:
		defer func() { <-h.readSlot }()
	case <-ctx.Done():
		return
	case <-changed:
		return
	}
	for _, e := range edges {
		for ctx.Err() == nil && session.Err() == nil {
			select {
			case <-changed:
				return
			default:
			}
			targets, last, err := h.nextReadBatch(ctx, owner, changed, e)
			if err != nil || len(targets) == 0 {
				break
			}
			if err := r.MarkRead(ctx, targets); err != nil {
				return
			}
			// seq is AUTOINCREMENT and never reset; an old completion cannot
			// acknowledge a replacement account's or rejoined room's newer rows.
			if _, err = h.db.Exec(`UPDATE read_candidates SET done=1 WHERE done=0 AND owner=? AND chat=? AND sender=? AND seq<=?`, owner, e.chat, targets[0].SenderID, last); err != nil {
				return
			}
		}
	}
}

func (h *Hub) nextReadBatch(ctx context.Context, owner string, changed <-chan struct{}, e readEdge) ([]ReadTarget, int64, error) {
	// Each call corresponds to one wire receipt for one exact source and
	// participant. This avoids a partially acknowledged multi-author batch.
	q := `SELECT seq,sender,mid FROM read_candidates
 WHERE done=0 AND owner=?1 AND chat=?2 AND seq<=?3 AND sender=(SELECT sender FROM read_candidates WHERE done=0 AND owner=?1 AND chat=?2 AND seq<=?3 ORDER BY sender,seq LIMIT 1)`
	if isGroup(e.chat) {
		q += ` AND EXISTS(SELECT 1 FROM wa_groups WHERE id=?2 AND joined=1 AND grant_state<>0)`
	}
	rows, err := h.db.QueryContext(ctx, q+` ORDER BY seq LIMIT 100`, owner, e.chat, e.cutoff)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var targets []ReadTarget
	var seq int64
	for rows.Next() {
		t := ReadTarget{OwnerID: owner, ChatID: e.chat, OwnerSession: changed}
		if err := rows.Scan(&seq, &t.SenderID, &t.MessageID); err != nil {
			return nil, 0, err
		}
		targets = append(targets, t)
	}
	return targets, seq, rows.Err()
}
