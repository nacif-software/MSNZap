package bridge

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestGroupRoutingWithDuplicateLabels(t *testing.T) {
	h := openTest(t, t.TempDir())
	tr := &delivery{}
	h.SetTransport(tr)
	const a, b = "1@g.us", "2@g.us"
	ch, cancel := h.Subscribe()
	defer cancel()
	if err := h.SetGroups(map[string]string{a: "Team", b: "Team"}); err != nil {
		t.Fatal(err)
	}
	event(t, ch, "groupsChanged")
	rooms := h.Contacts()
	if len(rooms) != 2 || rooms[0].Name != "[Grupo] Team" || rooms[1].Name != rooms[0].Name || rooms[0].Email == rooms[1].Email {
		t.Fatal("each joined room must have a distinct address regardless of subject")
	}
	for _, room := range rooms {
		peer, ok := h.ByEmail(room.Email)
		if !ok || peer.ID != room.ID || !peer.Online(time.Now()) || !peer.LastOutbound.IsZero() {
			t.Fatal("writable joined room not available independently of direct presence")
		}
		if err := h.Send(context.Background(), peer.ID, "unchanged"); err != nil || tr.id != room.ID || tr.text != "unchanged" {
			t.Fatal("reply did not target the selected room verbatim")
		}
	}
	const person = "3@s.whatsapp.net"
	h.Merge(a, b)
	h.Merge(person, a)
	h.Merge(b, person)
	if _, ok := h.ByEmail(emailFor(person)); ok {
		t.Fatal("group alias created a direct contact")
	}
	if err := h.SetGroupState(a, GroupState{Subject: "Renamed"}, true); err != nil {
		t.Fatal(err)
	}
	e := event(t, ch, "contact")
	const readonly = "[Grupo] Renamed (somente leitura)"
	if e.Contact.Email != rooms[0].Email || e.Contact.Name != readonly || !e.Contact.Online(time.Now()) || e.Contact.GroupWritable {
		t.Fatal("verified read-only room must stay online at its original address")
	}
	tr.id = ""
	if err := h.Send(context.Background(), a, "blocked"); err == nil || tr.id != "" {
		t.Fatal("read-only room reached transport")
	}
	if _, err := h.Photo(context.Background(), a); err != nil || tr.id != a {
		t.Fatal("verified read-only room did not route its photo")
	}
	for _, id := range []string{a, b} {
		h.Upsert(id, "wrong participant label")
	}
	if err := h.Incoming(a, "other sender", GroupMessageID(person, "m"), "Author: hello", time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := event(t, ch, "message"); got.Contact.Name != readonly || got.Contact.ID != a || got.Text != "Author: hello" || !got.Contact.Online(time.Now()) {
		t.Fatal("read-only room lost its inbound message or adopted sender identity")
	}
	if got := h.Pending(); len(got) != 1 || got[0].Contact.Name != readonly || !got[0].Contact.GroupVerified || got[0].Contact.GroupWritable {
		t.Fatal("queued room did not preserve read-only availability")
	}
	if recent, err := h.ConversationPage(0, 25); err != nil || len(recent) != 1 || recent[0] != e.Contact {
		t.Fatal("history and roster disagree on read-only room", err)
	}
}

func TestGroupScopedDeliveryAndHistoryAnchor(t *testing.T) {
	h := openTest(t, t.TempDir())
	const a, b = "1@g.us", "2@g.us"
	const u, v = "31@lid", "32@lid"
	if err := h.SetGroups(map[string]string{a: "A", b: "B"}); err != nil {
		t.Fatal(err)
	}
	ts := time.Unix(100, 0)
	for _, m := range []struct{ chat, sender, body string }{{a, u, "U: one"}, {a, v, "V: two"}, {b, u, "U: three"}, {a, u, "duplicate"}} {
		if err := h.Incoming(m.chat, "", GroupMessageID(m.sender, "same"), m.body, ts); err != nil {
			t.Fatal(err)
		}
	}
	q := h.Pending()
	if len(q) != 3 || q[0].Text != "U: one" || q[1].Text != "V: two" || q[2].Text != "U: three" {
		t.Fatal("colliding room/participant stanza IDs lost or duplicated a delivery")
	}
	h.Delivered(q[0].MessageID)
	if p := h.Pending(); len(p) != 2 || p[0].Text != q[1].Text || p[1].Text != q[2].Text {
		t.Fatal("delivery receipt crossed participant or chat boundaries")
	}
	if err := h.Import(a, "", []HistoryEntry{{MessageID: GroupMessageID(v, "same"), Text: "duplicate history", Timestamp: ts}, {MessageID: GroupMessageID("", "same"), Text: "unchanged", Timestamp: ts.Add(time.Second), Outbound: true}}); err != nil {
		t.Fatal(err)
	}
	if page, err := h.History(a, 0, 20); err != nil || len(page) != 3 || !page[0].Outbound || page[0].Text != "unchanged" {
		t.Fatal("wrong per-room history after inbound replay and outbound import", err)
	}
	anchor, err := h.HistoryAnchor(a)
	if err != nil || anchor.MessageID != "same" || anchor.SourceID != a || anchor.SenderID != u || anchor.Outbound || !anchor.Timestamp.Equal(ts) {
		t.Fatal("anchor did not recover the original group/sender/stanza coordinates", err)
	}
	if len(h.Contacts()) != 2 {
		t.Fatal("import created a direct contact for a participant")
	}
}

func TestGroupDepartureRestartAndAccountReset(t *testing.T) {
	dir := t.TempDir()
	h := openTest(t, dir)
	const a, b = "7@g.us", "8@g.us"
	ts := time.Unix(100, 0)
	if err := h.SetGroups(map[string]string{a: "First", b: "Second"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a, b} {
		if err := h.Incoming(id, "", "m1", "Sender: saved", ts); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.SetGroups(map[string]string{"9@s.whatsapp.net": "Not a group"}); err == nil || len(h.Pending()) != 2 || len(h.Contacts()) != 2 {
		t.Fatal("invalid snapshot partially changed the registry or durable inbox")
	}
	ch, cancel := h.Subscribe()
	defer cancel()
	if err := h.SetGroup(a, "", false); err != nil {
		t.Fatal(err)
	}
	if got := event(t, ch, "groupLeft").Contact; got.Email != emailFor(a) || got.Name != "[Grupo] First" {
		t.Fatal("missing former room identity for roster deletion")
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = openTest(t, dir)
	h.SetTransport(&delivery{})
	if got := h.Contacts(); len(got) != 1 || got[0].ID != b || got[0].Online(time.Now()) {
		t.Fatal("restart lost the joined roster or restored stale write rights")
	}
	if got := h.DepartedGroups(); len(got) != 1 || got[0].Email != emailFor(a) {
		t.Fatal("departure did not survive restart")
	}
	if err := h.Send(context.Background(), b, "no grant"); err == nil {
		t.Fatal("restart trusted cached send rights")
	}
	if err := h.Incoming(a, "not a join", "m2", "stale", ts); err != nil {
		t.Fatal(err)
	}
	if err := h.Import(a, "not a join", []HistoryEntry{{MessageID: "m3", Text: "stale import", Timestamp: ts}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.ByEmail(emailFor(a)); ok {
		t.Fatal("delayed ingress re-added a departed room")
	}
	if err := h.Send(context.Background(), a, "not joined"); err == nil {
		t.Fatal("departed room accepted send")
	}
	if got := h.Pending(); len(got) != 1 || got[0].Contact.ID != b {
		t.Fatal("departed room retained undeliverable inbox work")
	}
	if got, err := h.History(a, 0, 10); err != nil || len(got) != 0 {
		t.Fatal("departed room returned active history", err)
	}
	if _, err := h.HistoryAnchor(a); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("departed room returned a backfill anchor", err)
	}
	if err := h.SetGroups(map[string]string{a: "Again"}); err != nil {
		t.Fatal(err)
	}
	if got := h.DepartedGroups(); len(got) != 1 || got[0].ID != b || len(h.Pending()) != 0 {
		t.Fatal("snapshot did not reconcile tombstones and pending work")
	}
	if got, err := h.History(a, 0, 10); err != nil || len(got) != 1 || got[0].Text != "Sender: saved" {
		t.Fatal("rejoined room lost history or imported post-departure messages", err)
	}
	if err := h.InvalidateGroupWrites(); err != nil || len(h.Contacts()) != 1 || h.Send(context.Background(), a, "blocked") == nil {
		t.Fatal("disconnect did not revoke send rights while keeping roster", err)
	}
	h.Reset()
	if len(h.Contacts()) != 0 || len(h.DepartedGroups()) != 0 {
		t.Fatal("reset retained another account's groups")
	}
	if err := h.SetGroup(a, "New account", true); err != nil {
		t.Fatal(err)
	}
	if got, err := h.History(a, 0, 10); err != nil || len(got) != 0 {
		t.Fatal("new account inherited old room history", err)
	}
}

func TestGroupGrantMigrationAndReadonlyReconnect(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "bridge.db"))
	if err != nil {
		t.Fatal(err)
	}
	// Previous releases stored joined membership plus a writable bit. Preserve
	// these IDs/subjects, never their availability, across the schema upgrade.
	_, err = db.Exec(`CREATE TABLE wa_groups(id TEXT PRIMARY KEY,email TEXT NOT NULL UNIQUE COLLATE NOCASE,subject TEXT NOT NULL,joined INTEGER NOT NULL,writable INTEGER NOT NULL);
		CREATE VIEW roster AS SELECT id,email,'[Grupo] ' || subject AS name,0 AS last_outbound,writable AS group_writable FROM wa_groups WHERE joined=1;
		INSERT INTO wa_groups VALUES('71@g.us','r@wa.invalid','Announce',1,0),('72@g.us','w@wa.invalid','Team',1,1),('73@g.us','gone@wa.invalid','Departed',0,0);
		PRAGMA user_version=3`)
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("migration fixture: exec=%v, close=%v", err, closeErr)
	}
	h := openTest(t, dir)
	tr := &delivery{}
	h.SetTransport(tr)
	const id = "71@g.us"
	for _, email := range []string{"r@wa.invalid", "w@wa.invalid"} {
		if c, ok := h.ByEmail(email); !ok || c.Online(time.Now()) || c.GroupWritable {
			t.Fatal("old database lost a member or conferred stale access")
		}
	}
	if _, ok := h.ByEmail("gone@wa.invalid"); ok {
		t.Fatal("old departure restored as a room")
	}
	if _, err := h.Photo(context.Background(), id); err == nil || tr.id != "" {
		t.Fatal("unverified cached group reached photo transport")
	}
	ch, cancel := h.Subscribe()
	defer cancel()
	readonly := map[string]GroupState{id: {Subject: "Announce"}}
	for range 2 {
		if err := h.SetGroupStates(readonly); err != nil {
			t.Fatal(err)
		}
		event(t, ch, "groupsChanged")
		c, ok := h.ByEmail("r@wa.invalid")
		if !ok || c.Name != "[Grupo] Announce (somente leitura)" || !c.Online(time.Now()) || c.GroupWritable {
			t.Fatal("fresh authentication failed to restore read-only presence")
		}
		if err := h.InvalidateGroupWrites(); err != nil {
			t.Fatal(err)
		}
		event(t, ch, "groupsChanged")
		c, ok = h.ByEmail("r@wa.invalid")
		if !ok || c.Name != "[Grupo] Announce" || c.Online(time.Now()) || c.GroupWritable {
			t.Fatal("disconnected read-only room still advertises presence or stale policy")
		}
	}
}
