package bridge

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const ActivityDays = 60
const presenceWindow = ActivityDays * 24 * time.Hour

// HistoryEntry is one WhatsApp message, not a switchboard/inbox delivery.
// Empty bodies are activity/anchor metadata only and are never returned by History.
type HistoryEntry struct {
	Cursor    int64
	MessageID string
	Text      string
	Outbound  bool
	Timestamp time.Time
	// SourceID is provided by HistoryAnchor. It preserves the actual PN or LID
	// chat key of that message even if the displayed contact was merged later.
	SourceID string
	// SenderID is the author JID of an inbound group anchor, not its chat key.
	SenderID string
}

func initStore(db *sql.DB) error {
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA busy_timeout=5000; PRAGMA secure_delete=ON`); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > 6 {
		return fmt.Errorf("unsupported bridge database version %d", version)
	}
	if version == 1 {
		if _, err = tx.Exec(`ALTER TABLE history ADD COLUMN source TEXT`); err != nil {
			return err
		}
	}
	if version == 0 {
		var legacy bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='contacts')`).Scan(&legacy); err != nil {
			return err
		}
		if legacy {
			// v0's last/active were INBOUND. Do not promote them to outbound
			// activity, or guess timestamps for old (possibly delivered) inbox IDs.
			if _, err = tx.Exec(`ALTER TABLE contacts RENAME COLUMN last TO last_outbound; UPDATE contacts SET last_outbound=0,active=0`); err != nil {
				return err
			}
		}
	}
	if version == 3 {
		// Old writable=0 mixed verified read-only groups with disconnected
		// ones. Never infer a live grant from either value: groupSchema clears
		// all old grants before the new roster view can be read.
		if _, err = tx.Exec(`DROP VIEW roster; ALTER TABLE wa_groups RENAME COLUMN writable TO grant_state`); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS contacts(id TEXT PRIMARY KEY,email TEXT NOT NULL UNIQUE COLLATE NOCASE,name TEXT NOT NULL,last_outbound INTEGER NOT NULL,active INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS expiry ON contacts(last_outbound) WHERE active=1;
CREATE TABLE IF NOT EXISTS aliases(id TEXT PRIMARY KEY,email TEXT NOT NULL UNIQUE COLLATE NOCASE,target TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS messages(mid TEXT NOT NULL PRIMARY KEY,peer TEXT NOT NULL,body TEXT);
CREATE INDEX IF NOT EXISTS queue ON messages(peer) WHERE body IS NOT NULL;
CREATE TABLE IF NOT EXISTS history(seq INTEGER PRIMARY KEY AUTOINCREMENT,peer TEXT NOT NULL,mid TEXT NOT NULL,outbound INTEGER NOT NULL,stamp INTEGER NOT NULL,body TEXT NOT NULL,source TEXT,UNIQUE(peer,mid,outbound));
CREATE INDEX IF NOT EXISTS history_page ON history(peer,stamp,seq);
` + offlineSchema + bookSchema + groupSchema + readSchema + imageSchema + `PRAGMA user_version=6;`)
	if err != nil {
		return err
	}
	// Restore expiry tracking when a longer activity window reactivates old sends.
	if _, err = tx.Exec(`UPDATE contacts SET active=1 WHERE active=0 AND last_outbound>?`, time.Now().Add(-presenceWindow).UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

const addHistory = `INSERT INTO history(peer,mid,outbound,stamp,body,source) VALUES(?,?,?,?,?,NULLIF(?,?1)) ON CONFLICT(peer,mid,outbound) DO NOTHING`

// Called inside the contact/inbox transaction. The result reports whether a
// live first-seen message may be queued; history imports never create inbox work.
func saveHistory(tx *sql.Tx, id, source string, entries []HistoryEntry) (newest time.Time, inserted bool, err error) {
	if len(entries) == 0 {
		return
	}
	stmt, err := tx.Prepare(addHistory)
	if err != nil {
		return newest, false, err
	}
	defer stmt.Close()
	for _, m := range entries {
		if m.MessageID == "" || m.Timestamp.IsZero() {
			return newest, false, errors.New("WhatsApp message lacks an ID or timestamp")
		}
		res, e := stmt.Exec(id, m.MessageID, m.Outbound, m.Timestamp.UnixMilli(), m.Text, source)
		if e != nil {
			return newest, false, e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return newest, false, e
		}
		if n != 0 {
			inserted = true
			if m.Outbound && m.Timestamp.After(newest) {
				newest = m.Timestamp
			}
		}
	}
	return
}

const historyFields = `seq,mid,body,outbound,stamp`

func scanEntry(s scanner) (e HistoryEntry, err error) {
	var ms int64
	err = s.Scan(&e.Cursor, &e.MessageID, &e.Text, &e.Outbound, &ms)
	if err == nil {
		e.Timestamp = time.UnixMilli(ms)
	}
	return
}

// History returns text newest first by WhatsApp timestamp, not insertion
// order. before=0 starts a page; pass the oldest returned Cursor for the next.
func (h *Hub) History(id string, before int64, limit int) ([]HistoryEntry, error) {
	if before < 0 || limit < 1 || limit > 200 {
		return nil, errors.New("invalid history page")
	}
	q := `SELECT ` + historyFields + ` FROM history WHERE peer=` + canonical + ` AND body<>''`
	if isGroup(id) {
		q += ` AND EXISTS(SELECT 1 FROM wa_groups WHERE id=?1 AND joined=1)`
	}
	var rows *sql.Rows
	var err error
	if before == 0 {
		rows, err = h.db.Query(q+` ORDER BY stamp DESC,seq DESC LIMIT ?2`, id, limit)
	} else {
		rows, err = h.db.Query(q+` AND (stamp,seq)<(SELECT stamp,seq FROM history WHERE seq=?2 AND peer=`+canonical+`) ORDER BY stamp DESC,seq DESC LIMIT ?3`, id, before, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var page []HistoryEntry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		page = append(page, e)
	}
	return page, rows.Err()
}

// HistoryAnchor includes media-only entries: WA needs an actual ID, direction
// and timestamp, not necessarily a body, to request the preceding 50 messages.
func (h *Hub) HistoryAnchor(id string) (HistoryEntry, error) {
	var e HistoryEntry
	var ms int64
	q := `SELECT mid,outbound,stamp,COALESCE(source,peer) FROM history WHERE peer=` + canonical
	if isGroup(id) {
		q += ` AND EXISTS(SELECT 1 FROM wa_groups WHERE id=?1 AND joined=1 AND grant_state<>0)`
	}
	err := h.db.QueryRow(q+` ORDER BY stamp,seq LIMIT 1`, id).Scan(&e.MessageID, &e.Outbound, &ms, &e.SourceID)
	if err == nil {
		e.Timestamp = time.UnixMilli(ms)
		if isGroup(id) {
			if sender, rawID, scoped := strings.Cut(e.MessageID, "\x00"); scoped {
				e.SenderID, e.MessageID = sender, rawID
			}
		}
	}
	return e, err
}
