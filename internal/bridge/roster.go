package bridge

import "errors"

// MessengerRosterLimit is the capacity of WLM 2009's My Contacts list. The
// bridge's directory, message history, and delivery queues aren't truncated.
const MessengerRosterLimit = 1500

// history_page(peer,stamp,seq) permits one index seek per contact; no message
// bodies or full history scans. NULL sorts after every real timestamp in DESC.
const rosterSelect = `SELECT ` + rosterFields + ` FROM roster r`
const latestMessage = `(SELECT stamp FROM history WHERE peer=r.id ORDER BY stamp DESC LIMIT 1)`
const rankedRoster = rosterSelect + ` ORDER BY ` + latestMessage + ` DESC, r.name COLLATE NOCASE, r.id`

func (h *Hub) readProjection(q string, args ...any) ([]Contact, error) {
	rows, err := h.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var contacts []Contact
	for rows.Next() {
		c, err := scanContact(rows)
		if err != nil {
			return nil, err
		}
		contacts = append(contacts, c)
	}
	return contacts, rows.Err()
}

// MessengerRoster is the shared native NS/SOAP order: latest inbound or
// outbound WhatsApp message (including media), then stable name/identity.
func (h *Hub) MessengerRoster() ([]Contact, error) {
	return h.readProjection(rankedRoster+` LIMIT ?`, MessengerRosterLimit)
}

// ConversationPage is the private uncapped conversation list. Participants
// without messages are omitted. An equal-time tie is broken by identity alone
// so a rename can't move a conversation between pages. A limit of 201 allows
// callers displaying 200 entries to request one more for next-page detection.
func (h *Hub) ConversationPage(offset, limit int) ([]Contact, error) {
	if offset < 0 || limit < 1 || limit > 201 {
		return nil, errors.New("invalid conversation page")
	}
	return h.readProjection(rosterSelect+` WHERE EXISTS(SELECT 1 FROM history WHERE peer=r.id)
	 ORDER BY `+latestMessage+` DESC, r.id LIMIT ? OFFSET ?`, limit, offset)
}

// MessengerBook returns the same visible window plus IDs the native cached
// address book must remove. A complete snapshot with tombstones also repairs
// clients coming back after a restart or a period of missed activity events.
func (h *Hub) MessengerBook() (visible, excluded []Contact, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	all, err := h.readProjection(rankedRoster)
	if err != nil {
		return nil, nil, err
	}
	n := min(len(all), MessengerRosterLimit)
	visible, excluded = all[:n:n], all[n:]
	// These identities aren't in the roster view at all. Old PN/LID aliases
	// may have been separate Messenger contacts before WhatsApp merged them.
	rows, err := h.db.Query(`SELECT id,email FROM wa_groups WHERE joined=0
	 UNION ALL SELECT a.id,a.email FROM aliases a WHERE NOT EXISTS
	 (SELECT 1 FROM contacts c WHERE c.id=a.id) ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Contact
		if err := rows.Scan(&c.ID, &c.Email); err != nil {
			return nil, nil, err
		}
		excluded = append(excluded, c)
	}
	return visible, excluded, rows.Err()
}
