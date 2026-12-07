package wa

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Only the group service is substituted. Use the real adapter event paths,
// SQLite, ACK bookkeeping and Messenger projection. No connection is opened.
type fixtureGroups struct {
	auth bool
	infos []*types.GroupInfo
	last types.JID
	body string
	checked bool
	calls, snapshots int
	ack whatsmeow.SendResponse
	listErr, sendErr error
	onSend func(context.Context)
}

func (f *fixtureGroups) IsLoggedIn() bool { return f.auth }
func (f *fixtureGroups) IsConnected() bool { return f.auth }
func (f *fixtureGroups) GetJoinedGroups(context.Context) ([]*types.GroupInfo, error) {
	f.snapshots++
	return f.infos, f.listErr
}
func (f *fixtureGroups) SendMessage(ctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	f.calls++
	f.last, f.body = to, msg.GetConversation()
	f.checked = len(extra) == 1 && extra[0].CheckPermissions
	if f.onSend != nil { f.onSend(ctx) }
	return f.ack, f.sendErr
}

func fixtureRoom(user, name string) *types.GroupInfo {
	return &types.GroupInfo{JID: types.NewJID(user, types.GroupServer), GroupName: types.GroupName{Name: name}}
}

func connectRooms(t *testing.T, c *Client, groups ...*types.GroupInfo) *fixtureGroups {
	t.Helper()
	f := &fixtureGroups{auth: true, infos: groups, ack: whatsmeow.SendResponse{ID: "WA-ACK", Timestamp: time.Unix(1800000000, 0)}}
	c.groupConn = f
	if !c.handle(t.Context(), &events.PairSuccess{ID: c.wa.Store.GetJID()}) || !c.handle(t.Context(), &events.Connected{}) { t.Fatal("fixture snapshot failed") }
	return f
}

func groupEvent(room, sender types.JID, mid, push, body string, stamp time.Time, own bool) *events.Message {
	return &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: room, Sender: sender, IsGroup: true, IsFromMe: own}, ID: mid, Timestamp: stamp, PushName: push}, Message: &waE2E.Message{Conversation: &body}}
}

func TestRoomSendIsExactAndUsesServerReceipt(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	room := fixtureRoom("12345-6789", "Equipe")
	f := connectRooms(t, c, room)
	id := room.JID.String()
	peers := h.Contacts()
	if len(peers) != 1 || peers[0].ID != id || peers[0].Name != "[Grupo] Equipe" || !peers[0].Online(time.Now()) { t.Fatal("joined room not projected as available") }
	for _, bad := range []string{"12346@g.us", "12345-6789:0@g.us", "12345-6789.0:2@g.us", id+"@s.whatsapp.net", "x@g.us", "@g.us", "123-@g.us", "1--2@g.us"} {
		if err := c.Send(t.Context(), bad, "example"); err == nil { t.Error("accepted unknown or malformed group") }
	}
	if f.calls != 0 { t.Fatal("unknown room reached group service") }
	if err := c.Send(t.Context(), id, "example"); err != nil { t.Fatal(err) }
	if f.calls != 1 || f.last != room.JID || f.body != "example" || !f.checked { t.Fatal("room send did not preserve target/text or check native permissions") }
	// Own-phone and historical echoes must share the ACK identity.
	if !c.handle(t.Context(), groupEvent(room.JID, c.wa.Store.GetJID(), f.ack.ID, "Owner", "example", f.ack.Timestamp, true)) { t.Fatal("own echo rejected") }
	m := hist(uint64(f.ack.Timestamp.Unix()), true, &waE2E.Message{Conversation: new("example")})
	m.Message.Key.ID = &f.ack.ID
	if !c.handle(t.Context(), &events.HistorySync{Data: &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{{ID: &id, Messages: []*waHistorySync.HistorySyncMsg{m}}}}}) { t.Fatal("own history rejected") }
	page, err := h.History(id, 0, 20)
	if err != nil || len(page) != 1 || !page[0].Outbound || page[0].Text != "example" || !page[0].Timestamp.Equal(f.ack.Timestamp) || len(h.Pending()) != 0 { t.Fatal("receipt/echo was missing, prefixed, redelivered or duplicated", err) }
	anchor, err := h.HistoryAnchor(id)
	if err != nil { t.Fatal(err) }
	q := c.historyRequest(room.JID, anchor).GetProtocolMessage().GetPeerDataOperationRequestMessage().GetHistorySyncOnDemandRequest()
	if q.GetChatJID() != id || q.GetOldestMsgID() != f.ack.ID || !q.GetOldestMsgFromMe() || q.GetOldestMsgTimestampMS() != f.ack.Timestamp.Unix() { t.Fatal("on-demand request used a synthetic cursor or participant destination") }
	f.sendErr = errors.New("fixture service rejected send")
	if err := c.Send(t.Context(), id, "failed"); !errors.Is(err, f.sendErr) { t.Fatal("send rejection was not propagated") }
	page, err = h.History(id, 0, 20)
	if err != nil || len(page) != 1 { t.Fatal("failed send was archived") }
}

func TestRoomAuthorKeysStayInTheirRooms(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	a, b := fixtureRoom("8001", "A"), fixtureRoom("8002", "B")
	connectRooms(t, c, a, b)
	first, other := parse("701@lid"), parse("702@lid")
	stamp := time.Unix(1800000000, 0)
	pn := parse("1999@s.whatsapp.net")
	one := groupEvent(a.JID, first, "same", "Ana", "one", stamp, false)
	one.Info.SenderAlt = pn
	for _, e := range []*events.Message{
		one,
		groupEvent(a.JID, other, "same", "", "two", stamp, false),
		groupEvent(b.JID, first, "same", "Ana", "three", stamp, false),
	} {
		for range 2 { if !c.handle(t.Context(), e) { t.Fatal("live import failed") } }
	}
	// History has no top-level participant on some devices. Exercise both
	// supported locations and never queue recovered text as new messages.
	id := a.JID.String()
	historical := hist(uint64(stamp.Unix()-1), false, &waE2E.Message{Conversation: new("old")})
	historical.Message.Participant = new(other.String())
	historical.Message.PushName = new("Bia")
	echo := hist(uint64(stamp.Unix()), false, &waE2E.Message{Conversation: new("one")})
	echo.Message.Key.Participant, echo.Message.Key.ID = new(pn.String()), new("same")
	foreign := hist(uint64(stamp.Unix()+1), false, &waE2E.Message{Conversation: new("other room")})
	foreign.Message.Key.RemoteJID = new(b.JID.String())
	data := &events.HistorySync{Data: &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{{ID: &id, DisplayName: new("not authoritative"), Messages: []*waHistorySync.HistorySyncMsg{historical, echo, foreign}}}}}
	if !c.handle(t.Context(), data) { t.Fatal("group history import failed") }
	page, err := h.History(id, 0, 20)
	if err != nil || len(page) != 3 || page[2].Text != "Bia: old" { t.Fatal("missing or duplicate group history") }
	if peers := h.Contacts(); len(peers) != 2 { t.Fatal("group authors became Messenger contacts") }
	pending := h.Pending()
	if len(pending) != 3 || pending[0].Contact.ID != id || pending[0].Text != "Ana: one" || pending[1].Text != "Participante: two" || pending[2].Contact.ID != b.JID.String() || pending[2].Text != "Ana: three" { t.Fatal("cross-room or cross-author delivery collision") }
	h.Delivered(pending[0].MessageID)
	if len(h.Pending()) != 2 { t.Fatal("receipt cleared another author's message") }
}

func TestRoomGrantsFollowMembershipAndPolicy(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	room := fixtureRoom("9001", "Announcements")
	room.IsAnnounce = true
	// Another admin's role cannot grant the owner write access.
	room.Participants = []types.GroupParticipant{{JID: parse("101@lid"), IsAdmin: true}}
	f := connectRooms(t, c, room)
	id := room.JID.String()
	reject := func() {
		t.Helper()
		calls := f.calls
		if err := c.Send(t.Context(), id, "example"); err == nil || f.calls != calls { t.Fatal("unauthorized send reached service") }
	}
	reject()
	if _, err := c.groupGrant(room.JID, false); err != nil { t.Fatal("read-only group cannot be read") }
	self := c.wa.Store.GetLID().ToNonAD()
	room.Participants = append(room.Participants, types.GroupParticipant{LID: self, IsSuperAdmin: true})
	if !c.handle(t.Context(), &events.GroupInfo{JID: room.JID, Promote: []types.JID{self}}) { t.Fatal("promotion refresh failed") }
	grant, err := c.groupGrant(room.JID, true)
	if err != nil { t.Fatal("owner's superadmin role ignored") }
	if !c.handle(t.Context(), &events.GroupInfo{JID: room.JID, Suspended: true}) || grant.Err() == nil { t.Fatal("suspension did not revoke an active grant") }
	reject()
	// Suspension is independent of admin privileges. Source snapshot says
	// unsuspended, so a current grant may be issued again.
	if !c.handle(t.Context(), &events.GroupInfo{JID: room.JID, Unsuspended: true}) { t.Fatal("unsuspend failed") }
	if !c.handle(t.Context(), &events.GroupInfo{JID: room.JID, Demote: []types.JID{self}}) { t.Fatal("demote failed") }
	reject()
	if !c.handle(t.Context(), &events.GroupInfo{JID: room.JID, Name: &types.GroupName{Name: "New"}}) || h.Contacts()[0].Name != "[Grupo] New (somente leitura)" { t.Fatal("rename lost read-only group label") }
	f.infos = nil
	if !c.handle(t.Context(), &events.GroupInfo{JID: room.JID, Leave: []types.JID{self}}) { t.Fatal("self leave failed") }
	c.handle(t.Context(), &events.JoinedGroup{GroupInfo: *room}) // stale catch-up; service no longer lists it
	c.handle(t.Context(), groupEvent(room.JID, parse("101@lid"), "late", "", "late", time.Now(), false))
	if len(h.Contacts()) != 0 || len(h.Pending()) != 0 { t.Fatal("stale join/message recreated departed room") }
	reject()
	f.infos = []*types.GroupInfo{room}
	c.handle(t.Context(), &events.JoinedGroup{GroupInfo: *room})
	if _, err := c.groupGrant(room.JID, true); err != nil { t.Fatal("actual rejoin was ignored") }
	c.handle(t.Context(), &events.GroupInfo{JID: room.JID, Delete: &types.GroupDelete{Deleted: true}})
	reject()
	c.handle(t.Context(), &events.Connected{})
	c.handle(t.Context(), &events.Disconnected{})
	reject()
	if peers := h.Contacts(); len(peers) != 1 || peers[0].Online(time.Now()) { t.Fatal("disconnect lost room or retained write access") }
	f.listErr = errors.New("snapshot unavailable")
	if c.handle(t.Context(), &events.Connected{}) { t.Fatal("accepted failed snapshot") }
	reject()
}

func TestGroupRevokeDuringSendDoesNotArchiveLateACK(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	room := fixtureRoom("9002", "Room")
	f := connectRooms(t, c, room)
	f.onSend = func(ctx context.Context) {
		c.handle(t.Context(), &events.Disconnected{})
		select { case <-ctx.Done(): case <-time.After(2*time.Second): t.Fatal("disconnect did not cancel network operation") }
	}
	if err := c.Send(t.Context(), room.JID.String(), "late ack"); err == nil { t.Fatal("accepted receipt after revocation") }
	if page, err := h.History(room.JID.String(), 0, 20); err != nil || len(page) != 0 { t.Fatal("retained receipt after revocation") }
}

func TestRecoveryUsesPrimaryRoomMembership(t *testing.T) {
	s, tmp, secondary := recoveryFixture(t)
	room := fixtureRoom("8003", "Primary")
	// The active device was already paired when recovery obtained its grant.
	// Don't issue a fresh PairSuccess or that earlier grant would be invalid.
	s.active.groupConn = &fixtureGroups{auth: true, infos: []*types.GroupInfo{room}}
	if !s.active.handle(t.Context(), &events.Connected{}) || !s.prePair(secondary, "", "") { t.Fatal("fixture setup failed") }
	s.confirm(secondary)
	other := fixtureRoom("8004", "Scratch only")
	f := &fixtureGroups{auth: true, infos: []*types.GroupInfo{other}}
	tmp.groupConn = f
	s.event(t.Context(), tmp, &events.JoinedGroup{GroupInfo: *other})
	for _, j := range []types.JID{room.JID, other.JID} {
		if !s.event(t.Context(), tmp, groupEvent(j, parse("103@lid"), "old", "Ana", "recovered", s.started.Add(-time.Hour), false)) { t.Fatal("recovery import failed") }
	}
	page, err := s.hub.History(room.JID.String(), 0, 20)
	if err != nil || len(page) != 1 || page[0].Text != "Ana: recovered" || len(s.hub.Pending()) != 0 { t.Fatal("group recovery emitted inbox work or lost old text") }
	if ps := s.hub.Contacts(); f.snapshots != 0 || len(ps) != 1 || ps[0].ID != room.JID.String() { t.Fatal("temporary device replaced primary roster") }
}
