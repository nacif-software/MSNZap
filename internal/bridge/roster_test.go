package bridge

import (
	"slices"
	"testing"
	"time"
)

func TestMessengerRosterRanksRealMessages(t *testing.T) {
	h, err := Open(t.TempDir())
	if err != nil { t.Fatal(err) }
	defer h.Close()
	const room = "777@g.us"
	if err := h.SetGroup(room, "Group", true); err != nil { t.Fatal(err) }
	const alice, media, idle, bob, duplicate = "1@s.whatsapp.net", "2@s.whatsapp.net", "3@s.whatsapp.net", "4@s.whatsapp.net", "5@s.whatsapp.net"
	h.Upsert(idle, "Aardvark")
	add := func(id, name, mid string, stamp int64, outgoing bool, body string) {
		t.Helper()
		if err := h.Import(id, name, []HistoryEntry{{MessageID: mid, Text: body, Timestamp: time.UnixMilli(stamp), Outbound: outgoing}}); err != nil { t.Fatal(err) }
	}
	add(alice, "Alice", "1", 2000, false, "text")
	add(bob, "Beta", "2", 2000, true, "text")
	add(duplicate, "Beta", "5", 2000, false, "text")
	add(room, "", "3", 3000, true, "text")
	add(media, "Media", "4", 4000, false, "")
	add(room, "", "backfill", 1000, false, "old")
	check := func() {
		t.Helper()
		contacts, err := h.MessengerRoster()
		if err != nil { t.Fatal(err) }
		var ids []string
		for _, c := range contacts { ids = append(ids, c.ID) }
		if !slices.Equal(ids, []string{media, room, alice, bob, duplicate, idle}) { t.Fatal("incorrect activity, name, or identity tie-break order", ids) }
	}
	check()
	// Alias merges carry history and retire the obsolete native identity.
	const old = "22@lid"
	add(old, "Media", "original", 5000, false, "")
	h.Merge(old, media)
	check()
	if err := h.SetGroup(room, "", false); err != nil { t.Fatal(err) }
	visible, deleted, err := h.MessengerBook()
	if err != nil { t.Fatal(err) }
	if slices.ContainsFunc(visible, func(c Contact) bool { return c.ID == room || c.ID == old }) { t.Fatal("departed or merged identity visible") }
	for _, id := range []string{room, old} {
		if !slices.ContainsFunc(deleted, func(c Contact) bool { return c.ID == id && c.Email == emailFor(id) }) { t.Fatal("missing native removal for", id) }
	}
}

func TestConversationPageBeyondMessengerCapacity(t *testing.T) {
	h, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	// Same-time, media-only conversations, plus one more recent outgoing
	// conversation and one idle contact. Names deliberately reverse ID order.
	_, err = h.db.Exec(`WITH RECURSIVE n(i) AS (
		VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
		INSERT INTO contacts(id,email,name,last_outbound,active)
		SELECT printf('%05d@s.whatsapp.net',i),printf('%05d@test.invalid',i),
		  printf('Peer %05d',10000-i),0,0 FROM n`, MessengerRosterLimit+1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`INSERT INTO history(peer,mid,outbound,stamp,body)
		SELECT id,'test-media',0,2000,'' FROM contacts`); err != nil {
		t.Fatal(err)
	}
	h.Upsert("idle@s.whatsapp.net", "Idle")
	if err := h.Import("recent@s.whatsapp.net", "Recent", []HistoryEntry{{
		MessageID: "out", Outbound: true, Timestamp: time.UnixMilli(2500),
	}}); err != nil {
		t.Fatal(err)
	}
	first, err := h.ConversationPage(0, 2)
	if err != nil || len(first) != 2 || first[0].ID != "recent@s.whatsapp.net" || first[1].ID != "00001@s.whatsapp.net" {
		t.Fatal("private first page lost timestamp/identity order", err)
	}
	last, err := h.ConversationPage(MessengerRosterLimit, 10)
	if err != nil || len(last) != 2 || last[0].ID != "01500@s.whatsapp.net" || last[1].ID != "01501@s.whatsapp.net" {
		t.Fatal("private page truncated at native cap or included inactive contact", err)
	}
}
