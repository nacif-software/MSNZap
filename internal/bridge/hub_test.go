package bridge

import (
	"context"
	"errors"
	"testing"
	"time"
)

type delivery struct {
	id, text string
	failure  error
}

func (d *delivery) Send(_ context.Context, id, text string) error {
	d.id, d.text = id, text
	return d.failure
}
func (d *delivery) Photo(_ context.Context, id string) ([]byte, error) {
	d.id = id
	return []byte("photo"), d.failure
}
func openTest(t *testing.T, dir string) *Hub {
	t.Helper()
	h, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h
}
func event(t *testing.T, ch <-chan Event, kind string) Event {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok || e.Kind != kind {
			t.Fatalf("event = %+v (%v), want %s", e, ok, kind)
		}
		return e
	case <-time.After(time.Second):
		t.Fatalf("no %s event", kind)
	}
	return Event{}
}
func TestHistoryExpiryAndOfflineSend(t *testing.T) {
	h := openTest(t, t.TempDir())
	tr := &delivery{}
	h.SetTransport(tr)
	ch, stop := h.Subscribe()
	defer stop()
	now := time.Now().Truncate(time.Millisecond)
	last := now.Add(-59 * 24 * time.Hour)
	id := "123@s.whatsapp.net"
	h.Upsert(id, "Ana")
	c := event(t, ch, "contact").Contact
	if c.Online(now) {
		t.Fatal("never messaged but online")
	}
	h.Import(id, "", []HistoryEntry{{MessageID: "out", Outbound: true, Timestamp: last, Text: "hello"}})
	c = event(t, ch, "contact").Contact
	if !c.Online(now) || !c.Online(last.Add(60*24*time.Hour-time.Millisecond)) || c.Online(last.Add(60*24*time.Hour)) {
		t.Fatal("outbound 60-day boundary")
	}
	h.Import(id, "", []HistoryEntry{{MessageID: "older", Outbound: true, Timestamp: last.Add(-time.Hour)}, {MessageID: "recent-inbound", Timestamp: now}})
	event(t, ch, "rosterActivity")
	if len(h.Pending()) != 0 {
		t.Fatal("history replayed as a new message")
	}
	h.expire(last.Add(60 * 24 * time.Hour))
	e := event(t, ch, "contact")
	if !e.Contact.LastOutbound.Equal(last) {
		t.Fatalf("older sends or incoming messages changed clock: %+v", e)
	}
	if err := h.Send(context.Background(), id, "still here?"); err != nil || tr.id != id || tr.text != "still here?" {
		t.Fatalf("offline send: %v %+v", err, tr)
	}
	h.Import("999@s.whatsapp.net", "", []HistoryEntry{{MessageID: "stale", Outbound: true, Timestamp: now.Add(-61 * 24 * time.Hour)}})
	old := event(t, ch, "contact").Contact
	if old.Online(now) || old.Name != "+999" {
		t.Fatal(old)
	}
	if err := h.Incoming(id, "", "reply", "yes", now); err != nil {
		t.Fatal(err)
	}
	if event(t, ch, "message").Text != "yes" {
		t.Fatal("wrong reply")
	}
	if c, ok := h.ByEmail(c.Email); !ok || !c.LastOutbound.Equal(last) {
		t.Fatal(c, ok)
	}
}

func TestReopenedStoreReactivatesOlderOutbound(t *testing.T) {
	dir := t.TempDir()
	h := openTest(t, dir)
	stamp := time.Now().Truncate(time.Millisecond).Add(-50 * 24 * time.Hour)
	if err := h.Import("11@s.whatsapp.net", "peer", []HistoryEntry{{MessageID: "old", Timestamp: stamp, Outbound: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`UPDATE contacts SET active=0`); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = openTest(t, dir)
	ch, stop := h.Subscribe()
	defer stop()
	if !h.Contacts()[0].Online(time.Now()) {
		t.Fatal("50-day-old outbound not reactivated")
	}
	h.expire(stamp.Add(60 * 24 * time.Hour))
	if c := event(t, ch, "contact").Contact; c.Online(stamp.Add(60 * 24 * time.Hour)) {
		t.Fatal("no expiry on reactivated contact")
	}
}
func TestDurableInboxAndIdentityMerge(t *testing.T) {
	dir := t.TempDir()
	h := openTest(t, dir)
	now := time.Now().Truncate(time.Millisecond)
	lid, pn := "7@lid", "99@s.whatsapp.net"
	if err := h.Incoming(lid, "Ana", "abc", "reply", now); err != nil {
		t.Fatal(err)
	}
	old := h.Pending()[0].Contact
	h.Upsert(pn, "Address book name")
	h.Merge(lid, pn)
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = openTest(t, dir)
	pending := h.Pending()
	if len(pending) != 1 || pending[0].Contact.ID != pn || !pending[0].Contact.LastOutbound.IsZero() || pending[0].Contact.Name != "Address book name" || pending[0].Text != "reply" {
		t.Fatal(pending)
	}
	if contacts := h.Contacts(); len(contacts) != 1 {
		t.Fatal(contacts)
	}
	if c, ok := h.ByEmail(old.Email); !ok || c.ID != pn {
		t.Fatal(c, ok)
	}
	tr := &delivery{}
	h.SetTransport(tr)
	if _, err := h.Photo(context.Background(), lid); err != nil || tr.id != pn {
		t.Fatal(tr, err)
	}
	h.Delivered("abc")
	if err := h.Incoming(lid, "", "abc", "reply", now); err != nil {
		t.Fatal(err)
	}
	if len(h.Pending()) != 0 {
		t.Fatal("delivered retry resurrected")
	}
	sub, _ := h.Subscribe()
	h.Reset()
	if _, ok := <-sub; ok {
		t.Fatal("session survives logout")
	}
	if len(h.Contacts()) != 0 {
		t.Fatal("roster survives logout")
	}
	if _, ok := h.ByEmail(old.Email); ok {
		t.Fatal("old identity survives logout")
	}
}
func TestUnknownAndFailedOutbound(t *testing.T) {
	h := openTest(t, t.TempDir())
	tr := &delivery{failure: errors.New("unavailable")}
	h.SetTransport(tr)
	id := "1@s.whatsapp.net"
	if h.Send(context.Background(), id, "unknown") == nil || tr.id != "" {
		t.Fatal("sent to unknown recipient")
	}
	h.Upsert(id, "A")
	if !errors.Is(h.Send(context.Background(), id, "retry"), tr.failure) {
		t.Fatal("failure hidden")
	}
	if h.Contacts()[0].Online(time.Now()) {
		t.Fatal("outbound promoted presence")
	}
	sub, cancel := h.Subscribe()
	defer cancel()
	h.PictureChanged("unknown")
	h.PictureChanged(id)
	if event(t, sub, "picture").Contact.ID != id {
		t.Fatal("wrong picture invalidation")
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if err := h.Incoming(id, "", "lost", "body", time.Now()); err == nil {
		t.Fatal("acknowledged a closed inbox")
	}
}
