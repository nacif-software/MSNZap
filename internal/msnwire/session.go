package msnwire

import (
	"context"
	"crypto/hmac"
	"encoding/xml"
	"fmt"
	"html"
	"log"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"whatsmsn/internal/bridge"
	"whatsmsn/internal/msnweb"
)

// MSNC5 supports MSNObject footer 12. Do not set the P2Pv2 capability:
// a virtual peer has no endpoint GUID or direct connection.
const capabilities = "1342177280:256"
const emptyTile = "%3Cmsnobj%2F%3E"

func publicPresence(name, object string) []byte {
	// Some MSNP18 clients read the tile from extended presence too. Stock
	// WLM 8117 uses the object field in the accompanying NLN instead.
	return []byte("<Data><PSM></PSM><CurrentMedia></CurrentMedia><FriendlyName>" + xmlText(name) + "</FriendlyName><UserTileLocation>" + object + "</UserTileLocation><DDP></DDP><SignatureSound></SignatureSound><Scene></Scene><ColorScheme></ColorScheme></Data>")
}

func escape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
func display(c bridge.Contact) string {
	name := xmlSafe(c.Name)
	if name == "" {
		return c.Email
	}
	return escape(name)
}

// xmlSafe drops what XML 1.0 cannot carry even as a character reference:
// invalid UTF-8, C0 controls other than tab/LF/CR, U+FFFE/U+FFFF. WhatsApp
// push names and group subjects are arbitrary strings from other users.
func xmlSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' || r >= 0x20 && r <= 0xD7FF || r >= 0xE000 && r <= 0xFFFD || r >= 0x10000 && r <= 0x10FFFF {
			return r
		}
		return -1
	}, strings.ToValidUTF8(s, "\uFFFD"))
}

// xmlText is xmlSafe text escaped for XML character data or a quoted attribute.
func xmlText(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(xmlSafe(s)))
	return b.String()
}

// forwardADL is the server-initiated FL add carrying the contact's name.
func forwardADL(email, name string) []byte {
	local, domain, _ := strings.Cut(email, "@")
	return []byte(fmt.Sprintf(`<ml><d n="%s"><c n="%s" l="1" t="1" f="%s"/></d></ml>`, xmlText(domain), xmlText(local), xmlText(name)))
}

type invite struct {
	id, cookie string
	peer       bridge.Contact
	expires    time.Time
}
type presence struct {
	name   string
	online bool
	object string
}
type photoJob struct {
	contact  bridge.Contact
	revision uint64
	object   string
	picture  []byte
	failed   bool
	delay    time.Duration
	retryAt  time.Time
}
type session struct {
	*server
	*socket
	ctx        context.Context
	cancel     context.CancelFunc
	endpoint   string
	ready      bool
	challenge  string
	challenged bool
	lists      map[string]int
	removedFL  map[string]bool           // explicit client RML survives roster refreshes this session
	aliasBL    map[string]bool           // any blocked historic address blocks its canonical contact
	visible    map[string]bridge.Contact // current native address book, keyed by email
	nextRoster map[string]bridge.Contact // reuse both halves of the diff between bursts
	rosterOrder []string // previous SOAP ranks, in ascending order
	outside    map[string]bool           // known overflow, departed, or retired identities
	seen       map[string]presence
	photos     map[string]string
	revisions  map[string]uint64
	jobs       map[string]photoJob
	// Switchboard readers claim a cookie and publish a fully joined board.
	mu         sync.Mutex
	ownerCaps  string
	serial     uint32
	invites    map[string]invite
	boards     map[string]*board
	roomBoards map[*board]struct{}   // includes older windows still transferring for a joined room
	offered    map[string]offerVisit // NS loop only; never holds file data or a socket
	offerPass  uint64
	// A bounded window keeps freshly advertised previews available to P2P
	// without retaining the entire address book's images.
	recent [16]struct {
		id   string
		data []byte
	}
	nextPhoto  int
	wake       chan struct{}
	roomOpened chan bridge.Contact
}

func newSession(ctx context.Context, s *server, p *socket, ep string) *session {
	ctx, cancel := context.WithCancel(ctx)
	return &session{server: s, socket: p, ctx: ctx, cancel: cancel, endpoint: ep, lists: map[string]int{}, removedFL: map[string]bool{}, aliasBL: map[string]bool{}, outside: map[string]bool{}, visible: map[string]bridge.Contact{}, seen: map[string]presence{}, photos: map[string]string{}, revisions: map[string]uint64{}, jobs: map[string]photoJob{}, invites: map[string]invite{}, boards: map[string]*board{}, wake: make(chan struct{}, 1), roomOpened: make(chan bridge.Contact, 1)}
}
func (n *session) signal() {
	select {
	case n.wake <- struct{}{}:
	default:
	}
}
func (n *session) run() {
	events, unsub := n.hub.Subscribe()
	defer unsub()
	commands := make(chan frame)
	jobs := make(chan photoJob)
	results := make(chan photoJob)
	delayed := make(map[string]photoJob)
	var wg sync.WaitGroup
	wg.Add(2)
	defer func() { n.cancel(); n.Close(); wg.Wait() }()
	go func() {
		defer wg.Done()
		defer n.cancel()
		for {
			f, e := n.read()
			if e != nil {
				return
			}
			select {
			case commands <- f:
			case <-n.ctx.Done():
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case j := <-jobs:
				ctx, cancel := context.WithTimeout(n.ctx, 10*time.Second)
				pic, err := n.hub.Photo(ctx, j.contact.ID)
				cancel()
				j.failed = err != nil
				if err == nil && len(pic) > 0 {
					j.object = descriptor(j.contact, pic)
					j.picture = pic
					traceTile("fetched")
				} else if err == nil {
					traceTile("unavailable")
				} else {
					traceTile("fetch failed")
				}
				select {
				case results <- j:
				case <-n.ctx.Done():
					return
				}
			case <-n.ctx.Done():
				return
			}
		}
	}()
	retry := time.NewTicker(time.Minute)
	defer retry.Stop()
	lastBook := n.hub.AddressBookReadRevision()
	var priority string
	lastRoomRefresh := make(map[string]time.Time)
	// History imports and a single live stanza can each publish several
	// hints. Re-rank once per burst, without postponing it under steady load.
	var reconcile <-chan time.Time
	var pending, groupsChanged bool
	for {
		var send chan photoJob
		var next photoJob
		for _, j := range n.jobs {
			send = jobs
			next = j
			break
		}
		if j, ok := n.jobs[priority]; ok {
			send, next = jobs, j
		}
		select {
		case <-n.ctx.Done():
			return
		case f := <-commands:
			// Capture the HTTP completion edge before handling this command.
			// A read finishing during it belongs to the next client turn.
			book := n.hub.AddressBookReadRevision()
			replay := n.ready && book != lastBook
			wasReady := n.ready
			if !n.command(f) {
				return
			}
			if !wasReady && n.ready && n.signedIn != nil {
				wg.Go(func() { n.signedIn(n.ctx) })
			}
			lastBook = book
			if replay {
				// WLM can install its HTTP roster *after* the initial NLNs.
				// Apply ADL/RML first, then replay only current subscriptions.
				// Do not reconcile membership, refetch photos or trigger NOT.
				now := time.Now()
				count := 0
				contacts, err := n.hub.MessengerRoster()
				if err != nil {
					return
				}
				for _, c := range contacts {
					if n.ctx.Err() != nil {
						return
					}
					prior, visible := n.visible[c.Email]
					if visible && n.seen[c.Email].online && prior.Online(now) && c.Online(now) && n.listFlags(c.Email)&5 == 1 {
						n.presence(prior, true)
						count++
					}
				}
				if traceEnabled {
					log.Printf("MSNP post-address-book replay: online=%d", count)
				}
			}
		case e, ok := <-events:
			if !ok {
				return
			}
			if !n.ready {
				continue
			}
			switch e.Kind {
			case "contact", "message", "image", "linkedMessage", "groupLeft", "groupsChanged", "rosterActivity":
				if e.Kind == "linkedMessage" && n.listFlags(e.Contact.Email)&4 == 0 {
					// The owner's bare handle already joined this switchboard.
					// Never ring a closed chat or enqueue a send back to WhatsApp.
					n.mu.Lock()
					b := n.boards[e.Contact.ID]
					n.mu.Unlock()
					if b != nil {
						if err := b.sendText(n.cfg.Email, "WhatsMSN", e.Text); err != nil {
							b.Close()
						}
					}
				}
				if reconcile == nil {
					reconcile = time.After(100 * time.Millisecond)
				}
				pending = pending || e.Kind == "message" || e.Kind == "image"
				groupsChanged = groupsChanged || e.Kind == "groupsChanged"
				if e.Kind == "groupLeft" {
					n.closeRoom(e.Contact.ID)
				}
			case "picture":
				if c, visible := n.visible[e.Contact.Email]; visible {
					n.update(c, true, false)
				}
			case "profile-viewed":
				c := e.Contact
				// PresenceIM discards picture contexts for offline peers. A
				// profile read must never move one online, even momentarily.
				if _, visible := n.visible[c.Email]; visible && len(e.Picture) != 0 && c.Online(time.Now()) && n.listFlags(c.Email)&5 == 1 {
					n.revisions[c.ID]++ // a slower background lookup is now obsolete
					delete(n.jobs, c.ID)
					delete(delayed, c.ID)
					n.cachePhoto(c.ID, e.Picture)
					n.photos[c.ID] = descriptor(c, e.Picture)
					n.presence(c, true)
				}
			}
		case <-reconcile:
			reconcile = nil
			contacts, err := n.hub.MessengerRoster()
			if err != nil {
				return
			}
			if n.applyRoster(contacts, false) {
				n.notifyAddressBook()
			}
			if groupsChanged {
				// Leaving a room revokes routing; falling outside the window
				// does not. An open conversation can outlive a roster slot.
				for _, c := range n.hub.DepartedGroups() {
					n.closeRoom(c.ID)
				}
				groupsChanged = false
			}
			if pending {
				n.deliver()
				pending = false
			}
		case send <- next:
			delete(n.jobs, next.contact.ID)
		case j := <-results:
			if c, visible := n.visible[j.contact.Email]; visible && n.revisions[j.contact.ID] == j.revision {
				if j.failed {
					if j.delay == 0 {
						j.delay = time.Minute
					} else {
						j.delay = min(2*j.delay, 15*time.Minute)
					}
					j.retryAt = time.Now().Add(j.delay)
					delayed[j.contact.ID] = j
					continue
				}
				n.cachePhoto(j.contact.ID, j.picture)
				n.photos[j.contact.ID] = j.object
				n.presence(c, false)
			}
		case <-retry.C:
			now := time.Now()
			for id, j := range delayed {
				if j.revision != n.revisions[id] || !n.seen[j.contact.Email].online {
					delete(delayed, id)
				} else if !now.Before(j.retryAt) {
					n.jobs[id] = j
					delete(delayed, id)
				}
			}
			n.deliver()
		case room := <-n.roomOpened:
			c, ok := n.visible[room.Email]
			if !ok || !c.Online(time.Now()) || n.listFlags(c.Email)&5 != 1 {
				continue
			}
			priority = c.ID
			// WLM opens switchboards for P2P too. Do not turn its fetch into
			// a loop of NLN -> P2P -> NLN; one refresh per minute suffices.
			if time.Since(lastRoomRefresh[c.ID]) >= time.Minute {
				lastRoomRefresh[c.ID] = time.Now()
				n.presence(c, true)
			}
		case <-n.wake:
			n.deliver()
		}
	}
}
func (n *session) command(f frame) bool {
	a, t := f.args, f.trid()
	switch a[0] {
	case "OUT":
		return false
	case "PNG":
		return n.line("QNG 45") == nil
	case "UUX":
		return n.line("UUX %s 0", t) == nil
	case "BLP":
		if len(a) == 3 && (a[2] == "AL" || a[2] == "BL") {
			return n.line("BLP %s %s", t, a[2]) == nil
		}
	case "PRP":
		if len(a) >= 3 && len(a) <= 4 {
			return n.send(strings.Join(a, " "), nil) == nil
		}
	case "ADL", "RML":
		var ml struct {
			XMLName xml.Name `xml:"ml"`
			Domains []struct {
				Name     string `xml:"n,attr"`
				Contacts []struct {
					Name string `xml:"n,attr"`
					List int    `xml:"l,attr"`
				} `xml:"c"`
			} `xml:"d"`
		}
		if err := xml.Unmarshal(f.body, &ml); err != nil {
			return n.line("241 %s", t) == nil
		}
		if n.line("%s %s OK", a[0], t) != nil {
			return false
		}
		var changed map[string]bool
		if n.ready {
			changed = make(map[string]bool)
		}
		blocksChanged := false
		for _, d := range ml.Domains {
			for _, c := range d.Contacts {
				email := strings.ToLower(c.Name + "@" + d.Name)
				before := n.lists[email]
				if a[0] == "ADL" {
					n.lists[email] |= c.List
					if c.List&1 != 0 {
						delete(n.removedFL, email)
					}
				} else {
					n.lists[email] &^= c.List
					if c.List&1 != 0 {
						n.removedFL[email] = true
					}
				}
				blocksChanged = blocksChanged || (before^n.lists[email])&4 != 0
				if n.ready {
					changed[email] = changed[email] || a[0] == "ADL" && c.List&1 != 0
				}
			}
		}
		if n.ready {
			// Apply the whole mask delta before publishing any state: a
			// single request can contain both a canonical and an alias row.
			if blocksChanged {
				n.rebuildAliasBlocks()
			}
			for email, forward := range changed {
				c, ok := n.visible[email]
				if !ok {
					if n.outside[email] {
						n.removeForward(email)
					}
					if blocksChanged || forward && !n.outside[email] {
						// A newly discovered overflow entry may not have been in
						// the login snapshot. Leave unrelated client rows alone.
						if canonical, found := n.hub.ByEmail(email); found {
							n.removeForward(email)
							if blocksChanged {
								c, ok = n.visible[canonical.Email]
							}
						}
					}
				}
				if ok {
					// The client may have discarded an eager NLN sent before
					// its actual FL subscription. Reply to that subscription.
					n.update(c, false, forward && c.Email == email)
				}
			}
			n.signal()
		}
		return true
	case "CHG":
		if len(a) < 3 {
			break
		}
		caps := "0:0"
		if len(a) > 3 {
			basic, extended, _ := strings.Cut(a[3], ":")
			if extended == "" {
				extended = "0"
			}
			_, bErr := strconv.ParseUint(basic, 10, 32)
			_, eErr := strconv.ParseUint(extended, 10, 32)
			if bErr != nil || eErr != nil {
				return n.line("201 %s", t) == nil
			}
			caps = basic + ":" + extended
		}
		n.mu.Lock()
		n.ownerCaps = caps
		n.mu.Unlock()
		if n.send(strings.Join(a, " "), nil) != nil {
			return false
		}
		if !n.ready {
			n.ready = true
			if !n.challenged {
				n.issueChallenge("0")
			}
			n.rebuildAliasBlocks()
			contacts, excluded, err := n.hub.MessengerBook()
			if err != nil {
				return false
			}
			refresh := false
			for _, c := range excluded {
				n.outside[c.Email] = true
				if n.removeForward(c.Email) {
					refresh = true
				}
			}
			if n.applyRoster(contacts, true) || refresh {
				n.notifyAddressBook()
			}
			n.deliver()
		}
		return true
	case "CHL":
		n.issueChallenge(t)
		return true
	case "QRY":
		if len(a) != 4 || a[2] != productID || n.challenge == "" || !hmac.Equal(f.body, []byte(productResponse(n.challenge))) {
			n.line("540 %s", t)
			return false
		}
		n.challenge = ""
		return n.line("QRY %s", t) == nil
	case "XFR":
		if len(a) >= 3 && a[2] == "SB" && n.ready {
			i, ok := n.issue(bridge.Contact{})
			if !ok {
				return n.line("600 %s", t) == nil
			}
			return n.line("XFR %s SB %s CKI %s U messenger.msn.com 1", t, n.cfg.MSNPAddr, i.cookie) == nil
		}
	case "USR":
		return n.line("911 %s", t) == nil // No circle authentication tickets are issued.
	}
	return n.line("500 %s", t) == nil
}
func (n *session) issueChallenge(t string) {
	n.challenge = nonce(21)
	n.challenged = true
	n.line("CHL %s %s", t, n.challenge)
}

func (n *session) listFlags(email string) int {
	flags := n.lists[email]
	if n.aliasBL[email] {
		flags |= 4
	}
	return flags
}

func (n *session) rebuildAliasBlocks() {
	clear(n.aliasBL)
	for email, flags := range n.lists {
		if flags&4 != 0 {
			if c, ok := n.hub.ByEmail(email); ok && c.Email != email {
				n.aliasBL[c.Email] = true
			}
		}
	}
}

// applyRoster evicts before promoting so even a full client never needs
// a spare slot. A rank-only change needs a book refresh, not ADL/RML.
func (n *session) applyRoster(contacts []bridge.Contact, initial bool) bool {
	previous := n.visible
	if n.nextRoster == nil {
		n.nextRoster = make(map[string]bridge.Contact, len(contacts))
	}
	n.visible, n.nextRoster = n.nextRoster, previous
	clear(n.visible)
	changed := false
	for i, c := range contacts {
		n.visible[c.Email] = c
		if i == len(n.rosterOrder) {
			n.rosterOrder = append(n.rosterOrder, c.Email)
		} else if n.rosterOrder[i] != c.Email {
			n.rosterOrder[i] = c.Email
			changed = !initial
		}
	}
	clear(n.rosterOrder[len(contacts):])
	n.rosterOrder = n.rosterOrder[:len(contacts)]
	for email, c := range previous {
		if _, keep := n.visible[email]; !keep {
			n.outside[email] = true
			n.evict(c)
			changed = true
		}
	}
	now := time.Now()
	for _, c := range contacts {
		if n.ctx.Err() != nil {
			break
		}
		old, known := previous[c.Email]
		if known && old == c && n.seen[c.Email].online == (c.Online(now) && n.listFlags(c.Email)&5 == 1) {
			continue // unchanged membership, name and presence; keep picture work intact
		}
		delete(n.outside, c.Email)
		if n.update(c, false, false) || !initial && (!known || old.Name != c.Name) {
			changed = true
		}
	}
	return changed
}

// Only the forward bit belongs to the native roster projection. In
// particular this is not a user RML, so a later promotion can restore it.
func (n *session) removeForward(email string) bool {
	if n.lists[email]&1 == 0 {
		return false
	}
	n.lists[email] &^= 1
	local, domain, _ := strings.Cut(email, "@")
	n.send("RML 0", []byte(fmt.Sprintf(`<ml><d n="%s"><c n="%s" l="1" t="1"/></d></ml>`, html.EscapeString(domain), html.EscapeString(local))))
	return true
}

func (n *session) evict(c bridge.Contact) {
	if n.seen[c.Email].online {
		n.line("FLN 1:%s 0:0", c.Email)
	}
	delete(n.seen, c.Email)
	n.removeForward(c.Email)
	n.revisions[c.ID]++
	delete(n.photos, c.ID)
	delete(n.jobs, c.ID)
	n.cachePhoto(c.ID, nil)
}

func (n *session) closeRoom(id string) {
	n.mu.Lock()
	for b := range n.roomBoards {
		if b.peer.ID == id {
			b.Close() // cancels downloads and streams on every window, not only the newest
		}
	}
	for token, inv := range n.invites {
		if inv.peer.ID == id {
			delete(n.invites, token)
		}
	}
	n.mu.Unlock()
}

func (n *session) update(c bridge.Contact, changedPhoto, replay bool) bool {
	old, known := n.seen[c.Email]
	email := strings.ToLower(c.Email)
	flags := n.listFlags(email)
	needFL := flags&5 == 0 && !n.removedFL[email]
	refresh := needFL || known && old.name != c.Name && flags&5 == 1
	if refresh {
		// Contacts in this bridge's address book belong on the forward
		// list. An AL-only roster row does not subscribe to presence.
		// Never add AL, clear BL, or undo the client's explicit FL removal.
		n.lists[email] |= 1
		n.send("ADL 0", forwardADL(c.Email, c.Name))
		// One address-book refresh suffices for an entire initial snapshot.
	}
	if changedPhoto {
		n.revisions[c.ID]++
		n.cachePhoto(c.ID, nil)
		delete(n.photos, c.ID)
	}
	online := c.Online(time.Now()) && n.listFlags(email)&5 == 1
	if !online && known && old.online {
		n.revisions[c.ID]++ // discard any fetch already in flight
		delete(n.jobs, c.ID)
	}
	_, cached := n.photos[c.ID]
	if online && (changedPhoto || !cached && (!known || !old.online)) {
		n.revisions[c.ID]++
		n.jobs[c.ID] = photoJob{contact: c, revision: n.revisions[c.ID]}
	}
	n.presence(c, replay)
	return refresh
}

func (n *session) presence(c bridge.Contact, replay bool) {
	old, known := n.seen[c.Email]
	flags := n.listFlags(c.Email)
	online := c.Online(time.Now()) && flags&5 == 1
	p := presence{name: c.Name, online: online, object: n.photos[c.ID]}
	n.seen[c.Email] = p
	if known && old == p && !(online && replay) {
		return
	}
	if online {
		obj := p.object
		if obj == "" {
			obj = emptyTile
		}
		n.line("NLN NLN 1:%s %s %s %s", c.Email, display(c), capabilities, obj)
		n.send("UBX 1:"+c.Email, publicPresence(c.Name, obj))
		if p.object != "" {
			traceTile("advertised")
		}
	} else if known && old.online {
		n.line("FLN 1:%s 0:0", c.Email)
	}
}
func (n *session) notifyAddressBook() {
	cid := msnweb.CID(n.cfg.Email)
	inner := fmt.Sprintf("<NotificationData><Service>ABCHInternal</Service><CID>%d</CID><LastModifiedDate>%s</LastModifiedDate><HasNewItem>false</HasNewItem></NotificationData>", cid, time.Now().UTC().Format(time.RFC3339Nano))
	n.send("NOT", []byte(fmt.Sprintf(`<NOTIFICATION id="0" siteid="45705" siteurl="http://contacts.msn.com/"><TO pid="0x%08X:0x%08X" name="%s"><VIA agent="messenger"/></TO><MSG id="0"><BODY>%s</BODY></MSG></NOTIFICATION>`, uint32(cid>>32), uint32(cid), html.EscapeString(n.cfg.Email), html.EscapeString(inner))))
}

func (n *session) cachePhoto(id string, data []byte) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for i := range n.recent {
		if n.recent[i].id == id {
			n.recent[i].id = ""
			n.recent[i].data = nil
		}
	}
	if len(data) == 0 || len(data) > 512<<10 {
		return
	}
	i := n.nextPhoto
	n.recent[i].id = id
	n.recent[i].data = data
	n.nextPhoto = (i + 1) % len(n.recent)
}
func (n *session) cachedPhoto(id string) []byte {
	n.mu.Lock()
	defer n.mu.Unlock()
	for i := range n.recent {
		if n.recent[i].id == id {
			return n.recent[i].data
		}
	}
	return nil
}

func (n *session) issue(c bridge.Contact) (invite, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	for k, i := range n.invites {
		if !i.expires.After(now) {
			delete(n.invites, k)
		} else if c.ID != "" && c.ID == i.peer.ID {
			return invite{}, false
		}
	}
	if len(n.invites) >= 512 || n.ctx.Err() != nil {
		return invite{}, false
	}
	n.serial++
	id := strconv.FormatUint(uint64(n.serial), 10)
	i := invite{id, id + "." + nonce(24), c, now.Add(60 * time.Second)}
	n.invites[i.cookie] = i
	return i, true
}

// The durable queue is authoritative. Subscribe before snapshotting it; a
// message event is only a wakeup, not a second copy to transmit. Text is
// delivered on write; file offers stay durable until a peer ACK or decline.
// RingWindow limits which queued messages open a conversation window by
// themselves. Older ones wait until the user opens a chat with that contact.
var RingWindow = 30 * time.Minute

func (n *session) deliver() {
	if !n.ready {
		return
	}
	n.offerPass++
	for _, e := range n.hub.Pending() {
		if n.ctx.Err() != nil {
			return
		}
		c := e.Contact
		if n.listFlags(c.Email)&4 != 0 {
			continue
		}
		n.mu.Lock()
		b := n.boards[c.ID]
		n.mu.Unlock()
		if e.Kind == "image" {
			v := n.offered[e.Image.Key]
			v.pass = n.offerPass
			if n.offered == nil {
				n.offered = make(map[string]offerVisit)
			}
			if b != nil {
				if v.board != b.id && (v.done == nil || channelClosed(v.done)) {
					select {
					case b.offers <- e.Image:
						v.board, v.done = b.id, b.ctx.Done()
					default: // queued offer or active transfer; completion wakes the NS
					}
				}
				n.offered[e.Image.Key] = v
				continue
			}
			n.offered[e.Image.Key] = v
			if v.rang || v.board != "" {
				continue // do not re-ring a dismissed/closed window on each reconciliation
			}
		}
		if b != nil {
			if b.sendText(b.peer.Email, display(b.peer), e.Text) == nil {
				n.hub.Delivered(e.MessageID)
			}
			continue
		}
		if !e.Sent.IsZero() && time.Since(e.Sent) > RingWindow {
			// Backlog from while MSNZap/Messenger was closed: don't pop a window
			// for it. It stays queued and arrives when the user opens a chat.
			continue
		}
		if i, ok := n.issue(c); ok {
			if e.Kind == "image" {
				v := n.offered[e.Image.Key]
				v.rang = true
				n.offered[e.Image.Key] = v
			}
			n.line("RNG %s %s CKI %s %s %s U messenger.hotmail.com 1", i.id, n.cfg.MSNPAddr, i.cookie, c.Email, display(c))
		}
	}
	for k, v := range n.offered {
		if v.pass != n.offerPass {
			delete(n.offered, k)
		}
	}
}
