package bridge

import (
	"database/sql"
	"errors"
	"strings"
)

// GroupState describes this account's authenticated membership and send rights,
// not the presence of any participant. Only joined rooms belong in a snapshot.
type GroupState struct {
	Subject  string
	Writable bool
}

// The stored grant is valid only for this authenticated connection. Membership
// and subject survive disconnect; neither grants access on the next connection.
type groupGrant int

const (
	grantNone groupGrant = iota
	grantRead
	grantWrite
)

func (c *Contact) applyGroupGrant(g groupGrant) {
	c.GroupVerified = g == grantRead || g == grantWrite
	c.GroupWritable = g == grantWrite
	if g == grantRead {
		c.Name += " (somente leitura)"
	}
}

const groupSchema = `CREATE TABLE IF NOT EXISTS wa_groups(
 id TEXT PRIMARY KEY,email TEXT NOT NULL UNIQUE COLLATE NOCASE,subject TEXT NOT NULL,
 joined INTEGER NOT NULL,grant_state INTEGER NOT NULL);
CREATE VIEW IF NOT EXISTS roster AS
 SELECT id,email,name,last_outbound,0 AS group_grant FROM contacts WHERE id NOT GLOB '*@g.us'
 UNION ALL SELECT id,email,'[Grupo] ' || subject,0,grant_state FROM wa_groups WHERE joined=1;
UPDATE wa_groups SET grant_state=0 WHERE grant_state<>0;`

func isGroup(id string) bool { return strings.HasSuffix(id, "@g.us") }

func validGroup(id string) bool {
	user, server, ok := strings.Cut(id, "@")
	return ok && server == "g.us" && user != "" && !strings.ContainsAny(user, " :/\t\n\r\x00")
}

// GroupMessageID preserves the participant dimension of WhatsApp group stanza
// keys without guessing it later from the author's mutable display name.
func GroupMessageID(sender, rawID string) string {
	if rawID == "" {
		return ""
	}
	return sender + "\x00" + rawID
}

const upsertGroup = `INSERT INTO wa_groups(id,email,subject,joined,grant_state) VALUES(?,?,?,1,?)
 ON CONFLICT(id) DO UPDATE SET subject=excluded.subject,joined=1,grant_state=excluded.grant_state
 WHERE joined=0 OR subject<>excluded.subject OR grant_state<>excluded.grant_state`

func putGroup(tx *sql.Tx, id string, state GroupState) (Contact, bool, error) {
	subject := strings.TrimSpace(state.Subject)
	if subject == "" {
		subject = "WhatsApp"
	}
	g := grantRead
	if state.Writable {
		g = grantWrite
	}
	c := Contact{ID: id, Email: emailFor(id), Name: "[Grupo] " + subject}
	c.applyGroupGrant(g)
	r, err := tx.Exec(upsertGroup, id, c.Email, subject, g)
	if err != nil {
		return Contact{}, false, err
	}
	n, err := r.RowsAffected()
	return c, n != 0, err
}

func leaveGroup(tx *sql.Tx, id string) (Contact, bool, error) {
	c := Contact{ID: id}
	err := tx.QueryRow(`UPDATE wa_groups SET joined=0,grant_state=0 WHERE id=? AND joined=1 RETURNING email,'[Grupo] ' || subject`, id).Scan(&c.Email, &c.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return Contact{}, false, nil
	}
	if err != nil {
		return Contact{}, false, err
	}
	if _, err = tx.Exec(`DELETE FROM read_candidates WHERE peer=? AND done=0`, id); err != nil {
		return Contact{}, false, err
	}
	if _, err = tx.Exec(`DELETE FROM image_offers WHERE peer=?`, id); err != nil {return Contact{},false,err}
	_, err = tx.Exec(`UPDATE messages SET body=NULL WHERE peer=? AND body IS NOT NULL`, id)
	return c, true, err
}

// SetGroup and SetGroups are for authenticated, known-writable memberships.
// Use the state variants when send permission is restricted or not yet known.
func (h *Hub) SetGroup(id, subject string, joined bool) error {
	return h.SetGroupState(id, GroupState{Subject: subject, Writable: joined}, joined)
}

func (h *Hub) SetGroups(groups map[string]string) error {
	return replaceGroups(h, groups, func(subject string) GroupState {
		return GroupState{Subject: subject, Writable: true}
	})
}

func (h *Hub) SetGroupState(id string, state GroupState, joined bool) error {
	if !validGroup(id) {
		return errors.New("invalid WhatsApp group identity")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var c Contact
	var changed bool
	kind := "contact"
	if joined {
		c, changed, err = putGroup(tx, id, state)
	} else {
		kind = "groupLeft"
		c, changed, err = leaveGroup(tx, id)
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err == nil && changed {
		h.publish(Event{Kind: kind, Contact: c})
	}
	return err
}

func (h *Hub) SetGroupStates(groups map[string]GroupState) error {
	return replaceGroups(h, groups, func(state GroupState) GroupState { return state })
}

func replaceGroups[T any](h *Hub, groups map[string]T, groupState func(T) GroupState) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Finish iterating before mutating the same table. Only departures need
	// temporary storage; a large roster refresh is one transaction/event.
	rows, err := tx.Query(`SELECT id FROM wa_groups WHERE joined=1`)
	if err != nil {
		return err
	}
	var left []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if _, joined := groups[id]; !joined {
			left = append(left, id)
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for _, id := range left {
		if _, _, err := leaveGroup(tx, id); err != nil {
			return err
		}
	}
	changed := len(left) != 0
	for id, state := range groups {
		if !validGroup(id) {
			return errors.New("invalid WhatsApp group identity")
		}
		_, updated, err := putGroup(tx, id, groupState(state))
		if err != nil {
			return err
		}
		changed = changed || updated
	}
	if err = tx.Commit(); err == nil && changed {
		h.publish(Event{Kind: "groupsChanged"})
	}
	return err
}

// InvalidateGroupWrites ends both read and send grants without inventing departures.
func (h *Hub) InvalidateGroupWrites() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, err := h.db.Exec(`UPDATE wa_groups SET grant_state=0 WHERE grant_state<>0`)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 0 {
		h.publish(Event{Kind: "groupsChanged"})
	}
	return err
}

func (h *Hub) DepartedGroups() []Contact {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listContacts(`SELECT id,email,'[Grupo] ' || subject,0,0 FROM wa_groups WHERE joined=0 ORDER BY id`)
}
