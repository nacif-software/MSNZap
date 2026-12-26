package wa

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"whatsmsn/internal/bridge"
)

func openTest(t *testing.T) (*Client, *bridge.Hub, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "two words #1%")
	h, err := bridge.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	c, err := Open(t.Context(), dir, h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, h, dir
}

func saveTestDevice(t *testing.T, c *Client) {
	t.Helper()
	d := c.wa.Store
	d.ID = new(types.NewADJID("15550001", 0, 3))
	d.LID = types.NewADJID("444444", 1, 3)
	d.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte{1}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err := d.Save(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func event(jid, mid, body string, ts time.Time) *events.Message {
	j := parse(jid)
	return &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: j, Sender: j}, PushName: "Push", Timestamp: ts, ID: mid}, Message: &waE2E.Message{Conversation: &body}}
}

func TestRetryAcrossDeviceRestartAndLIDMerge(t *testing.T) {
	c, h, dir := openTest(t)
	saveTestDevice(t, c)
	ctx := t.Context()
	lid := "12345@lid"
	pn := "155512345@s.whatsapp.net"
	stamp := time.Unix(1800000000, 0)
	msg := event(lid, "D1", "hi", stamp)
	if !c.handle(ctx, msg) {
		t.Fatal("first message wasn't accepted")
	}
	oldEmail := h.Contacts()[0].Email
	// A late LID/PN correlation must retarget existing queued messages.
	if err := c.wa.Store.Contacts.PutContactName(ctx, parse(pn), "Phone", "Phone book"); err != nil {
		t.Fatal(err)
	}
	msg.Info.SenderAlt = parse(pn)
	if !c.handle(ctx, msg) {
		t.Fatal("retry wasn't accepted")
	}
	if got := h.Pending(); len(got) != 1 || got[0].Contact.ID != pn || got[0].Contact.Name != "Phone book" || got[0].Text != "hi" {
		t.Fatalf("queued after merge: %+v", got)
	}
	if current, ok := h.ByEmail(oldEmail); !ok || current.ID != pn {
		t.Fatalf("old Messenger address no longer routes: %+v, %v", current, ok)
	}
	h.Delivered("D1")
	c.Close()
	linked, err := Open(ctx, dir, h)
	if err != nil {
		t.Fatal(err)
	}
	defer linked.Close()
	if linked.wa.Store.GetJID().User != "15550001" {
		t.Fatal("lost linked device on restart")
	}
	msg.Info.SenderAlt = noJID
	if !linked.handle(ctx, msg) || len(h.Pending()) != 0 || len(h.Contacts()) != 1 {
		t.Fatal("restart duplicated a previously delivered message/contact")
	}
	linked.handle(ctx, &events.LoggedOut{})
	linked.handle(ctx, msg)
	if len(h.Contacts()) != 0 || len(h.Pending()) != 0 {
		t.Fatal("revoked device data survived logout or was reimported")
	}
}

func hist(ts uint64, fromMe bool, m *waE2E.Message) *waHistorySync.HistorySyncMsg {
	return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{FromMe: &fromMe, ID: new(time.Unix(int64(ts), 0).UTC().Format(time.RFC3339))}, MessageTimestamp: &ts, Message: m}}
}

func TestHistorySeparatesInboundAndOutboundUserMessages(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	ctx := t.Context()
	const now = uint64(1800000000)
	text := &waE2E.Message{Conversation: new("never replay historical text")}
	protocol := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{}}
	c.handle(ctx, &events.HistorySync{Data: &waHistorySync.HistorySync{
		Conversations: []*waHistorySync.Conversation{
			{ID: new("1@g.us"), Messages: []*waHistorySync.HistorySyncMsg{hist(now, false, text)}},
			{ID: new("status@broadcast"), Messages: []*waHistorySync.HistorySyncMsg{hist(now, false, text)}},
			{ID: new("444444@lid"), Messages: []*waHistorySync.HistorySyncMsg{hist(now, false, text)}},
			{ID: new("2@c.us"), LastMsgTimestamp: new(now), Messages: []*waHistorySync.HistorySyncMsg{hist(now, true, text)}},
			{ID: new("3@lid"), PnJID: new("4@c.us"), Messages: []*waHistorySync.HistorySyncMsg{hist(now-100, false, text), hist(now, true, protocol), hist(now-200, false, text)}},
		},
	}})
	if _, _, err := c.wa.Store.Contacts.PutPushName(ctx, parse("666@lid"), "Unrelated group participant"); err != nil {
		t.Fatal(err)
	}
	if err := c.savedContacts(ctx); err != nil {
		t.Fatal(err)
	}
	got := h.Contacts()
	if len(got) != 2 || len(h.Pending()) != 0 {
		t.Fatalf("history leaked into inbox/roster: %+v", got)
	}
	for _, p := range got {
		switch p.ID {
		case "2@s.whatsapp.net":
			if p.LastOutbound.Unix() != int64(now) {
				t.Fatal("missing own historical send")
			}
		case "4@s.whatsapp.net":
			if !p.LastOutbound.IsZero() {
				t.Fatalf("inbound or control message promoted presence: %v", p.LastOutbound)
			}
		default:
			t.Fatalf("unexpected imported identity: %+v", p)
		}
	}
}

func TestFailedEnqueueWithholdsACK(t *testing.T) {
	c, h, _ := openTest(t)
	h.Close()
	if c.handle(context.Background(), event("12@lid", "ABC", "lost?", time.Now())) {
		t.Fatal("acknowledged a text that was not stored")
	}
}

func TestPhoneSendsMirrorOnceWithoutLocalEchoes(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	room := fixtureRoom("8002", "Team")
	connectRooms(t, c, room)
	ch, cancel := h.Subscribe()
	now := time.Now()
	self := c.wa.Store.GetJID()
	send := func(e *events.Message) {
		t.Helper()
		e.Info.IsFromMe = true
		e.Info.Sender = self
		if !c.handle(t.Context(), e) {
			t.Fatal("linked device event rejected")
		}
	}
	const dm = "321@s.whatsapp.net"
	req := c.localSend()
	send(event(dm, req.ID, "MSN first", now))
	c.localSends.Delete(req.ID)
	send(event(dm, req.ID, "MSN first", now))
	if err := c.confirmedSend(dm, "MSN second", whatsmeow.SendResponse{ID: "acked", Timestamp: now}); err != nil {
		t.Fatal(err)
	}
	send(event(dm, "acked", "MSN second", now))
	for range 2 {
		reply := event("32@lid", "phone", "from phone", now)
		reply.Info.RecipientAlt = parse(dm)
		send(reply)
		send(groupEvent(room.JID, self, "phone", "", "from group", now, true))
	}
	private := event(dm, "private", "hidden", now)
	private.IsViewOnce = true
	send(private)
	cancel()
	var got []string
	for e := range ch {
		if e.Kind == "linkedMessage" {
			got = append(got, e.Contact.ID+":"+e.Text)
		}
	}
	if len(got) != 2 || got[0] != dm+":from phone" || got[1] != room.JID.String()+":from group" || len(h.Pending()) != 0 {
		t.Fatalf("unexpected mirrors or inbox work: %v", got)
	}
}

func TestOwnDeviceRepliesAndViewOnce(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	ctx := t.Context()
	ts := time.Unix(1800000000, 0)
	m := event("32@lid", "M1", "", ts)
	m.Message = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: new("private"), ViewOnce: new(true)}}
	c.handle(ctx, m)
	reply := event("32@lid", "M2", "reply from phone", ts.Add(time.Hour))
	reply.Info.IsFromMe = true
	reply.Info.Sender = c.wa.Store.GetJID()
	reply.Info.SenderAlt = c.wa.Store.GetLID()
	reply.Info.RecipientAlt = parse("33@s.whatsapp.net")
	reply.Info.PushName = "my name"
	c.handle(ctx, reply)
	got := h.Contacts()
	if len(got) != 1 || got[0].ID != "33@s.whatsapp.net" || got[0].Name != "Push" || !got[0].LastOutbound.Equal(ts.Add(time.Hour)) || len(h.Pending()) != 0 {
		t.Fatalf("reply/view-once leaked text, name, or presence: %+v, %+v", got, h.Pending())
	}
	page, err := h.History("33@s.whatsapp.net", 0, 20)
	if err != nil || len(page) != 1 || page[0].Text != "reply from phone" || !page[0].Outbound {
		t.Fatalf("phone reply missing or private caption archived: %+v, %v", page, err)
	}
}

func TestPhotoDiscardsForeignContainerMetadata(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	b.WriteString("unexpected trailing payload")
	safe, err := readPhoto(&b)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(safe))
	if err != nil || cfg.Width != 96 || cfg.Height != 96 || format != "png" || bytes.Contains(safe, []byte("trailing payload")) {
		t.Fatalf("unsafe or damaged preview: %v, %v, %v", cfg, format, err)
	}
}

func TestPhotoRejectsUntrustedInputs(t *testing.T) {
	for _, s := range []string{"http://pps.whatsapp.net/p", "https://127.0.0.1/p", "https://pps.whatsapp.net@other.tld/p", "https://other.tld@pps.whatsapp.net/p", "https://pps.whatsapp.net.example.org/p", "https://pps.whatsapp.net:9000/p"} {
		if _, err := photoURL(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if _, err := photoURL("https://pps.whatsapp.net/v/profile?token=x"); err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"<html>", strings.Repeat("x", maxPhotoBytes+1)} {
		if _, err := readPhoto(strings.NewReader(b)); err == nil {
			t.Fatal("accepted non-image data")
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 1025, 2))); err != nil {
		t.Fatal(err)
	}
	if _, err := readPhoto(&b); err == nil {
		t.Fatal("accepted oversized preview dimensions")
	}
}
