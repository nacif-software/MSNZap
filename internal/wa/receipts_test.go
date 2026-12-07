package wa

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"whatsmsn/internal/bridge"
)

type receiptWire struct {
	privacy types.PrivacySetting
	beforeWrite func()
	err error
	calls int
	chat, sender types.JID
	ids []string
	kind types.ReceiptType
}

func (w *receiptWire) TryFetchPrivacySettings(context.Context, bool) (*types.PrivacySettings, error) {
	if w.beforeWrite != nil { w.beforeWrite() }
	return &types.PrivacySettings{ReadReceipts: w.privacy}, nil
}

func (w *receiptWire) MarkRead(_ context.Context, ids []string, _ time.Time, chat, sender types.JID, kinds ...types.ReceiptType) error {
	w.chat, w.sender, w.ids, w.kind = chat, sender, ids, kinds[0]
	w.calls++
	return w.err
}

type readIngress struct {
	bridge.Sink
	targets []bridge.ReadTarget
	retired []bridge.ReadTarget
}

func (s *readIngress) IncomingWithReadTarget(id, name, mid, text string, ts time.Time, target bridge.ReadTarget) error {
	s.targets = append(s.targets, target)
	return s.Sink.IncomingWithReadTarget(id, name, mid, text, ts, target)
}

func (s *readIngress) AlreadyRead(targets []bridge.ReadTarget) error {
	s.retired = append(s.retired, targets...)
	return s.Sink.AlreadyRead(targets)
}

func TestOnlyVerifiedOwnPhoneReadsRetireExactStanzas(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	room := fixtureRoom("8001", "Group")
	connectRooms(t, c, room)
	sink := &readIngress{Sink: h}
	wire := &receiptWire{}
	c.primary, c.receipts = sink, wire
	self := c.wa.Store.GetLID()
	peer := parse("8400@lid")
	dm := events.Receipt{MessageSource: types.MessageSource{Chat: peer, Sender: self, IsFromMe: true}, Type: types.ReceiptTypeReadSelf, MessageIDs: []string{"D1", "D2"}}
	group := events.Receipt{MessageSource: types.MessageSource{Chat: room.JID, Sender: self, IsGroup: true}, Type: types.ReceiptTypeRead, MessageSender: peer, MessageIDs: []string{"D1"}}
	if !c.handle(t.Context(), &dm) || !c.handle(t.Context(), &group) { t.Fatal("own read rejected") }
	dm.Type = types.ReceiptTypeDelivered
	c.handle(t.Context(), &dm)
	group.Sender = peer // another participant reading an outbound message
	c.handle(t.Context(), &group)
	group.Sender, group.MessageSender = self, noJID // no exact group author in evidence
	c.handle(t.Context(), &group)
	owner, _ := c.ReadOwner()
	want := []bridge.ReadTarget{
		{OwnerID: owner, ChatID: peer.String(), MessageID: "D1"},
		{OwnerID: owner, ChatID: peer.String(), MessageID: "D2"},
		{OwnerID: owner, ChatID: room.JID.String(), SenderID: peer.String(), MessageID: "D1"},
	}
	if !slices.Equal(want, sink.retired) || wire.calls != 0 { t.Fatal("receipt observation acknowledged or retired unrelated messages") }
}

func TestOnlyConfirmedMSNReplyAcknowledgesUnreadDirectIDs(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	connectRooms(t, c)
	wire := &receiptWire{privacy: types.PrivacySettingAll}
	c.receipts = wire
	tr := &acknowledgingTransport{Client: c}
	h.SetTransport(tr)
	peer := parse("440@lid")
	stamp := time.Now().Truncate(time.Second)
	for _, id := range []string{"seen-on-phone", "unread"} {
		if !c.handle(t.Context(), event(peer.String(), id, "incoming", stamp)) { t.Fatal("inbound was not stored") }
	}
	seen := &events.Receipt{MessageSource: types.MessageSource{Chat: peer, Sender: c.wa.Store.GetLID(), IsFromMe: true}, Type: types.ReceiptTypeReadSelf, MessageIDs: []string{"seen-on-phone"}}
	if !c.handle(t.Context(), seen) { t.Fatal("phone read failed") }
	tr.ack = whatsmeow.SendResponse{ID: "unconfirmed"}
	if err := h.Send(t.Context(), peer.String(), "draft"); err == nil || wire.calls != 0 { t.Fatal("missing server ACK authorized a read") }
	tr.ack = whatsmeow.SendResponse{ID: "reply", Timestamp: stamp}
	if err := h.Send(t.Context(), peer.String(), "reply"); err != nil { t.Fatal(err) }
	if wire.calls != 1 || wire.chat != peer || !slices.Equal(wire.ids, []string{"unread"}) { t.Fatal("confirmed reply did not mark exactly the remaining unread ID") }
}

func TestReceiptCoordinatesAreFromPrimaryInboundStanzasOnly(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	room := fixtureRoom("8701", "Group")
	connectRooms(t, c, room)
	wire := &receiptWire{privacy: types.PrivacySettingAll}
	c.receipts = wire
	sink := &readIngress{Sink: h}
	c.primary = sink
	owner, epoch := c.ReadOwner()
	stamp := time.Unix(1800000000, 0)
	lid, pn := parse("701@lid"), parse("10701@s.whatsapp.net")
	dm := event(lid.String(), "M1", "hello", stamp)
	dm.Info.SenderAlt = pn
	group := groupEvent(room.JID, pn, "M1", "Ana", "caption", stamp, false)
	group.Info.SenderAlt = lid
	media := event(lid.String(), "M2", "", stamp)
	media.Message = &waE2E.Message{AudioMessage: &waE2E.AudioMessage{}}
	own := event(lid.String(), "PHONE", "my phone reply", stamp)
	own.Info.IsFromMe = true
	replay := event(lid.String(), "IMPORTED", "old", stamp)
	replay.SourceWebMsg = &waWeb.WebMessageInfo{}
	for _, e := range []*events.Message{dm, group, media, own, replay} {
		if !c.handle(t.Context(), e) { t.Fatal("fixture message not accepted") }
	}
	archived := hist(uint64(stamp.Unix()), false, dm.Message)
	hs := &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{{ID: new(lid.String()), MarkedAsUnread: new(true), UnreadCount: new(uint32(4)), Messages: []*waHistorySync.HistorySyncMsg{archived}}}}
	if !c.handle(t.Context(), &events.HistorySync{Data: hs}) { t.Fatal("fixture archive not accepted") }
	want := []bridge.ReadTarget{
		{OwnerID: owner, ChatID: lid.String(), MessageID: "M1"},
		{OwnerID: owner, ChatID: room.JID.String(), SenderID: pn.String(), MessageID: "M1"},
		{OwnerID: owner, ChatID: lid.String(), MessageID: "M2"},
	}
	if !slices.Equal(sink.targets, want) || wire.calls != 0 { t.Fatal("ingress marked something read, guessed history, or lost original stanza route") }
	for i := range want { want[i].OwnerSession = epoch }
	if err := c.MarkRead(t.Context(), []bridge.ReadTarget{want[0], want[2]}); err != nil { t.Fatal(err) }
	if wire.calls != 1 || wire.chat != lid || !wire.sender.IsEmpty() || !slices.Equal(wire.ids, []string{"M1", "M2"}) || wire.kind != types.ReceiptTypeRead { t.Fatal("direct read used another peer, message or receipt type") }
	wire.privacy = types.PrivacySettingNone
	if err := c.MarkRead(t.Context(), want[1:2]); err != nil { t.Fatal(err) }
	if wire.calls != 2 || wire.chat != room.JID || wire.sender != pn || !slices.Equal(wire.ids, []string{"M1"}) || wire.kind != types.ReceiptTypeReadSelf { t.Fatal("disabled receipts leaked a public read or addressed wrong author") }
	wire.err = errors.New("socket closed")
	if err := c.MarkRead(t.Context(), want[1:2]); !errors.Is(err, wire.err) { t.Fatal("unwritten receipts must remain retryable") }
}

func TestReceiptCannotCrossOwnerOrRoomGrant(t *testing.T) {
	c, _, _ := openTest(t)
	saveTestDevice(t, c)
	room := fixtureRoom("8701", "Group")
	groups := connectRooms(t, c, room)
	wire := &receiptWire{privacy: types.PrivacySettingAll}
	c.receipts = wire
	owner, epoch := c.ReadOwner()
	roomTarget := bridge.ReadTarget{OwnerID: owner, OwnerSession: epoch, ChatID: room.JID.String(), SenderID: "701@lid", MessageID: "M1"}
	dm := bridge.ReadTarget{OwnerID: owner, OwnerSession: epoch, ChatID: "702@lid", MessageID: "M2"}
	reject := func(targets ...bridge.ReadTarget) {
		t.Helper()
		if err := c.MarkRead(t.Context(), targets); err == nil || wire.calls != 0 { t.Fatal("out-of-scope read reached service") }
	}
	other := roomTarget
	other.SenderID = "703@lid"
	reject(roomTarget, other)
	reject(roomTarget, dm)
	wrong := dm
	wrong.OwnerID = "900:1@s.whatsapp.net"
	reject(wrong)
	wrong = roomTarget
	wrong.SenderID = ""
	reject(wrong)
	wrong = dm
	wrong.ChatID = "status@broadcast"
	reject(wrong)
	wire.privacy = types.PrivacySetting("")
	reject(dm)
	wire.privacy = types.PrivacySettingAll
	wire.beforeWrite = func() {
		// Leave and rejoin under the same JID while the preference fetch ran.
		groups.infos = nil
		c.handle(t.Context(), &events.GroupInfo{JID: room.JID, Leave: []types.JID{c.wa.Store.GetJID()}})
		groups.infos = []*types.GroupInfo{room}
		c.handle(t.Context(), &events.JoinedGroup{GroupInfo: *room})
	}
	reject(roomTarget)
	wire.beforeWrite = func() { c.handle(t.Context(), &events.PairSuccess{ID: c.wa.Store.GetJID()}) }
	reject(dm)
	wire.beforeWrite = nil
	reject(dm) // same device JID, stale epoch, even before preflight
	owner2, epoch2 := c.ReadOwner()
	if owner2 != owner || epoch2 == epoch { t.Fatal("new linking epoch missing") }
	dm.OwnerSession = epoch2
	wire.beforeWrite = func() { c.handle(t.Context(), &events.LoggedOut{}) }
	reject(dm)
	if owner, _ := c.ReadOwner(); owner != "" { t.Fatal("logged-out device still grants receipt capability") }
}
