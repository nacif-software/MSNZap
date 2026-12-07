package wa

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"whatsmsn/internal/bridge"
)

type fixtureMedia struct {
	*fixtureGroups
	data                       []byte
	msg                        *waE2E.Message
	afterUpload, afterDownload func()
	uploads, downloads         int
	uploadErr                  error
}

func (f *fixtureMedia) Upload(_ context.Context, data []byte, mediaType whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	f.uploads++
	if f.afterUpload != nil {
		f.afterUpload()
	}
	if f.uploadErr != nil || mediaType != whatsmeow.MediaImage || !bytes.Equal(data, f.data) {
		return whatsmeow.UploadResponse{}, errors.New("upload failed")
	}
	m := fixtureImage(data)
	return whatsmeow.UploadResponse{DirectPath: m.GetDirectPath(), URL: "https://cdn.example.invalid/image", MediaKey: m.MediaKey, FileLength: m.GetFileLength(), FileSHA256: m.FileSHA256, FileEncSHA256: m.FileEncSHA256}, nil
}
func (f *fixtureMedia) Download(_ context.Context, _ whatsmeow.DownloadableMessage) ([]byte, error) {
	f.downloads++
	if f.afterDownload != nil {
		f.afterDownload()
	}
	return f.data, nil
}
func (f *fixtureMedia) SendMessage(ctx context.Context, j types.JID, m *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	f.msg = m
	return f.fixtureGroups.SendMessage(ctx, j, m, extra...)
}
func fixtureImage(b []byte) *waE2E.ImageMessage {
	sum := sha256.Sum256(b)
	return &waE2E.ImageMessage{DirectPath: new("/v/image.enc?token=opaque"), Mimetype: new("image/png"), FileLength: new(uint64(len(b))), MediaKey: bytes.Repeat([]byte{3}, 32), FileEncSHA256: bytes.Repeat([]byte{7}, 32), FileSHA256: sum[:], Caption: new("private caption"), JPEGThumbnail: []byte("private thumbnail"), URL: new("https://example.invalid/not-a-download-target")}
}
func imageFixture(t *testing.T, rooms ...*types.GroupInfo) (*Client, *bridge.Hub, *fixtureMedia) {
	t.Helper()
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	f := &fixtureMedia{fixtureGroups: connectRooms(t, c, rooms...)}
	c.receipts = &receiptWire{privacy: types.PrivacySettingAll}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 3, 5))); err != nil {
		t.Fatal(err)
	}
	f.data = b.Bytes()
	c.media, c.groupConn = f, f
	h.SetTransport(c)
	return c, h, f
}

func TestNativeImageIngressAndDownload(t *testing.T) {
	room := fixtureRoom("4360", "Images")
	c, h, f := imageFixture(t, room)
	j := parse("456@lid")
	for _, group := range []bool{false, true} {
		id := j.String()
		e := event(id, "IN", "", time.Now())
		if group {
			id = room.JID.String()
			e = groupEvent(room.JID, j, "IN", "Ana", "", time.Now(), false)
		}
		m := fixtureImage(f.data)
		caption := m.GetCaption()
		if group {
			m.Caption = nil
			caption = "Ana: [Foto]"
		}
		e.Message = &waE2E.Message{ImageMessage: m}
		if !c.handle(t.Context(), e) || !c.handle(t.Context(), e) {
			t.Fatal("valid photo rejected")
		}
		var key string
		var offers, captions int
		for _, p := range h.Pending() {
			if p.Contact.ID != id {
				continue
			}
			if p.Kind == "image" {
				offers++
				key = p.Image.Key
			} else if p.Text == caption {
				captions++
			}
		}
		if offers != 1 || captions != 1 || f.downloads != 0 {
			t.Fatal("photo was downloaded, duplicated, or lost its author/caption")
		}
		got, err := h.FetchImage(t.Context(), id, key)
		if err != nil || !bytes.Equal(got, f.data) || f.downloads != 1 {
			t.Fatal("accepted image lost its media", err)
		}
		f.downloads = 0
		if err := h.FinishImage(id, key); err != nil {
			t.Fatal(err)
		}
	}
	var locator waE2E.ImageMessage
	if proto.Unmarshal(imageRef(fixtureImage(f.data)), &locator) != nil || locator.URL != nil || locator.Caption != nil || locator.JPEGThumbnail != nil || locator.ContextInfo != nil {
		t.Fatal("non-locator data persisted")
	}
}

func TestNativeImagePrivacyExclusions(t *testing.T) {
	c, h, f := imageFixture(t)
	id := "456@lid"
	for n, change := range []func(*events.Message){
		func(e *events.Message) { e.IsEphemeral = true },
		func(e *events.Message) {
			e.Message.ImageMessage.ContextInfo = &waE2E.ContextInfo{Expiration: new(uint32(30))}
		},
		func(e *events.Message) { e.IsViewOnceV2 = true },
		func(e *events.Message) { e.Message.ImageMessage.ViewOnce = new(true) },
		func(e *events.Message) { e.Message.ProtocolMessage = &waE2E.ProtocolMessage{} },
		func(e *events.Message) { e.Message.ReactionMessage = &waE2E.ReactionMessage{} },
		func(e *events.Message) { e.SourceWebMsg = &waWeb.WebMessageInfo{} },
		func(e *events.Message) { e.UnavailableRequestID = "request" },
		func(e *events.Message) { e.Info.IsFromMe = true },
		func(e *events.Message) { e.Message.ImageMessage.FileLength = new(uint64(bridge.MaxChatImageBytes + 1)) },
		func(e *events.Message) { e.Message.ImageMessage.DirectPath = new("https://example.invalid/image") },
		func(e *events.Message) { e.Info.Chat = groupJID("999@g.us"); e.Info.IsGroup = true },
	} {
		e := event(id, strconv.Itoa(n), "", time.Now())
		e.Message = &waE2E.Message{ImageMessage: fixtureImage(f.data)}
		change(e)
		if !c.handle(t.Context(), e) || len(h.Pending()) != 0 {
			t.Fatal("private image became deliverable")
		}
	}
	history, err := h.History(id, 0, 20)
	if err != nil || len(history) != 1 || history[0].Text != "[Foto]" || !history[0].Outbound || f.downloads != 0 {
		t.Fatal("excluded image caption/bytes escaped")
	}
}

func TestRecoveredAndHistoricalImagesRemainPrivate(t *testing.T) {
	s, tmp, secondary := recoveryFixture(t)
	if !s.prePair(secondary, "", "") {
		t.Fatal("same-account recovery rejected")
	}
	s.confirm(secondary)
	id := "461@lid"
	stamp := s.started.Add(-time.Hour)
	e := event(id, "OLD", "", stamp)
	e.Message = &waE2E.Message{ImageMessage: fixtureImage([]byte("historical data"))}
	history := &events.HistorySync{Data: &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{{ID: &id, Messages: []*waHistorySync.HistorySyncMsg{hist(uint64(stamp.Unix()), false, e.Message)}}}}}
	if !s.event(t.Context(), tmp, e) || !s.active.handle(t.Context(), history) {
		t.Fatal("offline import failed")
	}
	rows, err := s.hub.History(id, 0, 10)
	if err != nil || len(rows) != 0 || len(s.hub.Pending()) != 0 {
		t.Fatal("recovery exposed image/description")
	}
}

func TestNativeImageSendACKAndGrant(t *testing.T) {
	room := fixtureRoom("4360", "Photos")
	c, h, f := imageFixture(t, room)
	peer := "457@lid"
	h.Upsert(peer, "Peer")
	for _, id := range []string{peer, room.JID.String()} {
		if err := h.SendImage(t.Context(), id, f.data); err != nil {
			t.Fatal(err)
		}
		m := f.msg.GetImageMessage()
		if m.GetHeight() != 5 || m.GetWidth() != 3 || m.GetMimetype() != "image/png" || m.GetCaption() != "" || m.GetFileLength() != uint64(len(f.data)) || f.last.String() != id || f.checked != (id == room.JID.String()) {
			t.Fatal("altered target, permissions or photo metadata")
		}
		e := event(peer, f.ack.ID, "", f.ack.Timestamp)
		e.Info.IsFromMe = true
		if id == room.JID.String() {
			e = groupEvent(room.JID, c.owner, f.ack.ID, "", "", f.ack.Timestamp, true)
		}
		e.Message = f.msg
		if !c.handle(t.Context(), e) {
			t.Fatal("own echo rejected")
		}
		rows, err := h.History(id, 0, 10)
		if err != nil || len(rows) != 1 || !rows[0].Outbound || rows[0].Text != "[Foto]" || !rows[0].Timestamp.Equal(f.ack.Timestamp) || len(h.Pending()) != 0 {
			t.Fatal("missing or duplicated confirmed outgoing image")
		}
	}
	f.afterUpload = func() { c.handle(t.Context(), &events.GroupInfo{JID: room.JID, Leave: []types.JID{c.owner}}) }
	if err := c.SendImage(t.Context(), room.JID.String(), f.data); err == nil || f.calls != 2 {
		t.Fatal("sent after leaving group during upload")
	}
	f.afterUpload = func() { c.handle(t.Context(), &events.PairSuccess{ID: c.owner}) }
	if err := c.SendImage(t.Context(), peer, f.data); err == nil || f.calls != 2 {
		t.Fatal("sent after relinking during upload")
	}
	f.afterUpload = nil
	f.uploadErr = errImage
	if err := c.SendImage(t.Context(), peer, f.data); err == nil || f.calls != 2 {
		t.Fatal("upload failure sent a message")
	}
	f.uploadErr = nil
	f.ack = whatsmeow.SendResponse{}
	if err := c.SendImage(t.Context(), peer, f.data); err == nil {
		t.Fatal("missing ACK recorded as success")
	}
}

func TestNativeImageOnlyAcknowledgesAfterReply(t *testing.T) {
	c, h, f := imageFixture(t)
	id := "456@lid"
	in := event(id, "OFFER", "", time.Now())
	in.Message = &waE2E.Message{ImageMessage: fixtureImage(f.data)}
	if !c.handle(t.Context(), in) {
		t.Fatal("offer rejected")
	}
	var key string
	for _, e := range h.Pending() {
		if e.Kind == "image" {
			key = e.Image.Key
		}
	}
	if _, err := h.FetchImage(t.Context(), id, key); err != nil {
		t.Fatal(err)
	}
	if err := h.FinishImage(id, key); err != nil {
		t.Fatal(err)
	}
	wire := c.receipts.(*receiptWire)
	f.sendErr = errImage
	if err := h.SendImage(t.Context(), id, f.data); err == nil || wire.calls != 0 {
		t.Fatal("accept/download/failed reply sent read receipt")
	}
	f.sendErr = nil
	f.afterUpload = func() {
		if !c.handle(t.Context(), event(id, "LATER", "later", time.Now())) {
			t.Fatal("concurrent stanza rejected")
		}
	}
	if err := h.SendImage(t.Context(), id, f.data); err != nil {
		t.Fatal(err)
	}
	if wire.calls != 1 || wire.chat.String() != id || len(wire.ids) != 1 || wire.ids[0] != "OFFER" {
		t.Fatal("image reply read beyond its exact cutoff")
	}
}

func TestDisappearingRoomCannotOfferPhotos(t *testing.T) {
	room := fixtureRoom("4360", "Images")
	c, h, f := imageFixture(t, room)
	policy := &events.GroupInfo{JID: room.JID, Ephemeral: &types.GroupEphemeral{IsEphemeral: true, DisappearingTimer: 60}}
	if !c.handle(t.Context(), policy) {
		t.Fatal("privacy update rejected")
	}
	e := groupEvent(room.JID, parse("456@lid"), "PRIVATE", "Ana", "", time.Now(), false)
	e.Message = &waE2E.Message{ImageMessage: fixtureImage(f.data)}
	if !c.handle(t.Context(), e) || len(h.Pending()) != 0 {
		t.Fatal("disappearing room leaked caption/offer")
	}
	if _, err := c.DownloadImage(t.Context(), c.owner.String(), room.JID.String(), imageRef(e.Message.ImageMessage)); err == nil || f.downloads != 0 {
		t.Fatal("disappearing room downloaded bytes")
	}
}

func TestImageDownloadChecksOwnerDataAndGrant(t *testing.T) {
	room := fixtureRoom("4360", "Photos")
	room.IsAnnounce = true
	c, _, f := imageFixture(t, room)
	owner, _ := c.ReadOwner()
	id := room.JID.String()
	ref := imageRef(fixtureImage(f.data))
	if _, err := c.DownloadImage(t.Context(), "other", id, ref); err == nil || f.downloads != 0 {
		t.Fatal("other owner accessed locator")
	}
	if err := c.SendImage(t.Context(), id, f.data); err == nil || f.uploads != 0 {
		t.Fatal("read-only group reached upload")
	}
	original := f.data
	f.data = bytes.Repeat([]byte{0}, len(original))
	if b, err := c.DownloadImage(t.Context(), owner, id, ref); err == nil || b != nil {
		t.Fatal("mismatched digest released")
	}
	f.data = original
	f.afterDownload = func() { c.handle(t.Context(), &events.GroupInfo{JID: room.JID, Leave: []types.JID{c.owner}}) }
	if b, err := c.DownloadImage(t.Context(), owner, id, ref); err == nil || b != nil {
		t.Fatal("group departure released bytes")
	}
}

type mediaHTTPFixture struct{}

func (mediaHTTPFixture) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{ContentLength: -1, Body: io.NopCloser(bytes.NewReader(make([]byte, 512)))}, nil
}
func TestNativeImageBoundsChunkedEncryptedBody(t *testing.T) {
	ctx := context.WithValue(t.Context(), imageBodyLimit{}, int64(42))
	req, err := http.NewRequestWithContext(ctx, "GET", "https://example.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (mediaTransport{mediaHTTPFixture{}}).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if len(b) != 42 || err == nil {
		t.Fatal("unbounded encrypted SDK body")
	}
}
