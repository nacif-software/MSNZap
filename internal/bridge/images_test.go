package bridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"slices"
	"testing"
	"time"
)

type mediaRecorder struct {
	*readRecorder
	data               []byte
	downloads, uploads int
	lastPeer           string
	fetching           func()
}

func (m *mediaRecorder) SendImage(ctx context.Context, peer string, b []byte) error {
	m.uploads++
	m.lastPeer = peer
	if !bytes.Equal(b, m.data) {
		return errors.New("unexpected payload")
	}
	if m.onSend != nil {
		m.onSend()
	}
	return m.failure
}
func (m *mediaRecorder) DownloadImage(ctx context.Context, owner, peer string, ref []byte) ([]byte, error) {
	m.downloads++
	m.lastPeer = peer
	if string(ref) != "private fixture reference" || owner != m.owner {
		return nil, errors.New("wrong origin")
	}
	if m.fetching != nil {
		m.fetching()
	}
	return m.data, nil
}
func chatPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func mediaFixture(t *testing.T, h *Hub) *mediaRecorder {
	r := &mediaRecorder{readRecorder: &readRecorder{owner: "fixture:1@s.whatsapp.net", changed: make(chan struct{})}, data: chatPNG(t)}
	h.SetTransport(r)
	return r
}
func offerFixture(t *testing.T, h *Hub, m *mediaRecorder, peer, mid, caption string, stamp time.Time) {
	t.Helper()
	rt := ReadTarget{OwnerID: m.owner, ChatID: peer, MessageID: mid}
	key := mid
	if isGroup(peer) {
		rt.SenderID = "77@lid"
		key = GroupMessageID(rt.SenderID, mid)
	}
	if err := h.IncomingImage(peer, "", key, caption, stamp, rt, []byte("private fixture reference"), int64(len(m.data)), "image/png"); err != nil {
		t.Fatal(err)
	}
}
func offered(t *testing.T, h *Hub, peer string) ImageOffer {
	t.Helper()
	for _, e := range h.Pending() {
		if e.Kind == "image" && e.Contact.ID == peer {
			return e.Image
		}
	}
	t.Fatal("image offer missing")
	return ImageOffer{}
}
func TestChatImageOfferRequiresAcceptanceAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	h := openTest(t, dir)
	m := mediaFixture(t, h)
	const a, b = "1@lid", "2@s.whatsapp.net"
	h.Upsert(b, "")
	stamp := time.Now()
	offerFixture(t, h, m, a, "pic", "legenda", stamp)
	offerFixture(t, h, m, a, "pic", "legenda", stamp)
	p := h.Pending()
	if len(p) != 2 || p[0].Text != "legenda" || p[1].Kind != "image" || m.downloads != 0 {
		t.Fatal("duplicated message or prematurely fetched image")
	}
	key := p[1].Image.Key
	h.Delivered("pic")
	h.Close()
	h = openTest(t, dir)
	m = mediaFixture(t, h)
	const canon = "3@s.whatsapp.net"
	h.Merge(a, canon)
	if offered(t, h, canon).Key != key {
		t.Fatal("offer lost across restart or alias merge")
	}
	if _, err := h.FetchImage(t.Context(), b, key); err == nil || m.downloads != 0 {
		t.Fatal("another chat fetched this image")
	}
	if err := h.FinishImage(b, key); err != nil {
		t.Fatal(err)
	}
	data, err := h.FetchImage(t.Context(), canon, key)
	if err != nil || !bytes.Equal(data, m.data) || m.lastPeer != canon || len(m.batches) != 0 {
		t.Fatal("wrong download or read-on-open", err)
	}
	if err := h.FinishImage(canon, key); err != nil {
		t.Fatal(err)
	}
	if len(h.Pending()) != 0 || len(m.batches) != 0 {
		t.Fatal("finished image stayed pending or marked read")
	}
	offerFixture(t, h, m, a, "pic", "legenda", stamp)
	if len(h.Pending()) != 0 {
		t.Fatal("completed image was offered again")
	}
}
func TestImageReplyMarksOnlyEarlierMessagesAfterSuccess(t *testing.T) {
	h := openTest(t, t.TempDir())
	m := mediaFixture(t, h)
	const a, b = "10@s.whatsapp.net", "20@s.whatsapp.net"
	offerFixture(t, h, m, a, "first", "", time.Now())
	offerFixture(t, h, m, b, "elsewhere", "", time.Now())
	m.failure = errors.New("upload rejected")
	if h.SendImage(t.Context(), a, m.data) == nil || len(m.batches) != 0 {
		t.Fatal("failed upload marked read")
	}
	m.failure = nil
	m.onSend = func() { offerFixture(t, h, m, a, "later", "", time.Now()) }
	if err := h.SendImage(t.Context(), a, m.data); err != nil {
		t.Fatal(err)
	}
	if m.lastPeer != a || !slices.Equal(readIDs(m.readRecorder), []string{"first"}) {
		t.Fatal("wrong chat or cutoff")
	}
}
func TestImageOfferRevocationAndValidation(t *testing.T) {
	h := openTest(t, t.TempDir())
	m := mediaFixture(t, h)
	const room = "120000001@g.us"
	h.SetGroupState(room, GroupState{Subject: "room", Writable: false}, true)
	offerFixture(t, h, m, room, "group-pic", "", time.Now())
	k := offered(t, h, room).Key
	if err := h.SendImage(t.Context(), room, m.data); err == nil || m.uploads != 0 {
		t.Fatal("read-only room accepted upload")
	}
	m.fetching = func() { h.SetGroup(room, "", false) }
	if data, err := h.FetchImage(t.Context(), room, k); err == nil || len(data) > 0 {
		t.Fatal("data escaped group departure")
	}
	const direct = "2@lid"
	offerFixture(t, h, m, direct, "expired", "", time.Now().Add(-8*24*time.Hour))
	if len(h.Pending()) != 0 {
		t.Fatal("offered stale locator")
	}
	offerFixture(t, h, m, direct, "new", "", time.Now())
	k = offered(t, h, direct).Key
	m.fetching = h.Reset
	if data, err := h.FetchImage(t.Context(), direct, k); err == nil || len(data) > 0 || len(h.Pending()) != 0 {
		t.Fatal("previous user's file survived reset")
	}
}
func TestChatImageFileFormatsAndLimits(t *testing.T) {
	pngData := chatPNG(t)
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, image.NewRGBA(image.Rect(0, 0, 2, 3)), nil); err != nil {
		t.Fatal(err)
	}
	for m, b := range map[string][]byte{"image/jpeg": jb.Bytes(), "image/png": pngData} {
		if got, err := ValidateChatImage(b); err != nil || got != m {
			t.Fatal("valid image rejected", err)
		}
	}
	oversize := slices.Clone(pngData)
	binary.BigEndian.PutUint32(oversize[16:20], 8193)
	binary.BigEndian.PutUint32(oversize[29:33], crc32.ChecksumIEEE(oversize[12:29]))
	for _, b := range [][]byte{oversize, {}, []byte("not an image"), pngData[:40], make([]byte, MaxChatImageBytes+1)} {
		if _, err := ValidateChatImage(b); err == nil {
			t.Fatal("invalid image accepted")
		}
	}
}
