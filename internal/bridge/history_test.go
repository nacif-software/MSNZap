package bridge

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestLegacyInboundClockNeverBecomesOutbound(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "bridge.db"))
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().UnixMilli()
	_, err = db.Exec(`CREATE TABLE contacts(id TEXT PRIMARY KEY,email TEXT NOT NULL UNIQUE COLLATE NOCASE,name TEXT NOT NULL,last INTEGER NOT NULL,active INTEGER NOT NULL);
CREATE INDEX expiry ON contacts(last) WHERE active=1;
CREATE TABLE messages(mid TEXT NOT NULL PRIMARY KEY,peer TEXT NOT NULL,body TEXT);
INSERT INTO messages VALUES('pending','p','old live text'),('delivered','p',NULL);
INSERT INTO contacts VALUES('p','old@wa.invalid','Pat',?,1)`, old)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	h := openTest(t, dir)
	p, ok := h.ByEmail("old@wa.invalid")
	if !ok || !p.LastOutbound.IsZero() || p.Name != "Pat" {
		t.Fatal(p, ok)
	}
	if got := h.Pending(); len(got) != 1 || got[0].Text != "old live text" {
		t.Fatal(got)
	}
	if got, err := h.History("p", 0, 20); err != nil || len(got) != 0 {
		t.Fatalf("dated legacy messages without timestamps: %+v, %v", got, err)
	}
	stamp := time.UnixMilli(old - 1000)
	if err := h.Import("p", "", []HistoryEntry{{MessageID: "out", Timestamp: stamp, Outbound: true, Text: "acknowledged"}}); err != nil {
		t.Fatal(err)
	}
	if err := h.Incoming("p", "", "delivered", "known", stamp); err != nil {
		t.Fatal(err)
	}
	if got := h.Pending(); len(got) != 1 || got[0].MessageID != "pending" {
		t.Fatal("duplicate delivery after migration", got)
	}
	h.Close()
	h = openTest(t, dir)
	if p, ok := h.ByEmail("old@wa.invalid"); !ok || !p.LastOutbound.Equal(stamp) {
		t.Fatal("remigrated new outbound clock", p)
	}
}

func TestHistoryPagingAcrossAliasAndImports(t *testing.T) {
	h := openTest(t, t.TempDir())
	const from, to = "9@lid", "99@s.whatsapp.net"
	base := time.Unix(1800000000, 0)
	ms := []HistoryEntry{
		{MessageID: "middle", Text: "one", Timestamp: base},
		{MessageID: "middle", Text: "two", Timestamp: base, Outbound: true}, // ID scoped by direction and peer.
		{MessageID: "latest", Text: "three", Timestamp: base.Add(2 * time.Minute)},
		{MessageID: "no-body", Timestamp: base.Add(-time.Hour)},
	}
	if err := h.Import(from, "Peer", ms); err != nil {
		t.Fatal(err)
	}
	if err := h.Import(to, "Peer", ms[:1]); err != nil {
		t.Fatal(err)
	}
	h.Merge(from, to)
	first, err := h.History(from, 0, 2)
	if err != nil || len(first) != 2 || first[0].Text != "three" {
		t.Fatal(first, err)
	}
	if err := h.Import(to, "", []HistoryEntry{{MessageID: "old", Text: "backfill", Timestamp: base.Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	next, err := h.History(to, first[1].Cursor, 2)
	if err != nil || len(next) != 2 || first[1].Text == next[0].Text || next[1].Text != "backfill" {
		t.Fatal(first, next, err)
	}
	anchor, err := h.HistoryAnchor(to)
	if err != nil || anchor.MessageID != "no-body" || anchor.SourceID != from {
		t.Fatal(anchor, err)
	}
	if err := h.Incoming(from, "", "middle", "one", base); err != nil {
		t.Fatal(err)
	}
	if len(h.Pending()) != 0 {
		t.Fatal("historical duplicate replayed live")
	}
	h.Reset()
	got, err := h.History(to, 0, 10)
	if err != nil || len(got) != 0 {
		t.Fatal("transcript survives unlink", got, err)
	}
}
