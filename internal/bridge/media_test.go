package bridge

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func mediaBox(kind string, payload []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(payload)+8))
	return append(append(b, kind...), payload...)
}

func TestTrackTypeNotFilenameOrBrand(t *testing.T) {
	track := func(kind string) []byte {
		handler := mediaBox("hdlr", append(make([]byte, 8), kind...))
		return mediaBox("trak", mediaBox("mdia", handler))
	}
	movie := func(brand string, tracks []byte) []byte {
		return bytes.Join([][]byte{mediaBox("ftyp", []byte(brand+"\x00\x00\x00\x00")), mediaBox("mdat", []byte("vide")), mediaBox("moov", tracks)}, nil)
	}
	audio := movie("isom", track("soun"))
	both := movie("isom", append(track("soun"), track("vide")...))
	for _, tc := range []struct {
		data []byte
		want string
	}{
		{audio, "audio/mp4"},
		{both, "video/mp4"},
		{movie("3gp4", track("vide")), "video/3gpp"},
		{movie("isom", track("text")), ""},
		{both[:len(both)-1], ""},
		{movie("isom", []byte("\xff\xff\xff\xfftrak")), ""},
		{movie("isom", []byte("\x00\x00\x00\x01trak")), ""},
	} {
		if got := MediaMIME(tc.data); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestAudioFramesAndTruncatedHeaders(t *testing.T) {
	ogg := append([]byte("OggS"), make([]byte, 22)...)
	ogg = append(ogg, 1, 19)
	ogg = append(ogg, []byte("OpusHead\x01\x01\x38\x01\x80\xbb\x00\x00\x00\x00\x00")...)
	mp3 := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x01x\xff\xfb\x90\x00"), make([]byte, 413)...)
	for want, data := range map[string][]byte{
		"audio/ogg":  ogg,
		"audio/mpeg": mp3,
		"audio/amr":  append([]byte("#!AMR\n\x04"), make([]byte, 12)...),
		"audio/aac":  {0xff, 0xf1, 0x50, 0x80, 0x01, 0x1f, 0xfc, 0x00},
	} {
		if got := MediaMIME(data); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		for i := range data {
			if MediaMIME(data[:i]) != "" {
				t.Fatalf("accepted truncated %s at byte %d", want, i)
			}
		}
	}
}

func TestAudioOfferChecksTypeAndSizeBeforeDelivery(t *testing.T) {
	h := openTest(t, t.TempDir())
	m := mediaFixture(t, h)
	const peer = "4@lid"
	m.data = append([]byte("#!AMR\n\x04"), make([]byte, 12)...)
	offer := func(size int64, mime string) error {
		r := ReadTarget{OwnerID: m.owner, ChatID: peer, MessageID: "audio"}
		return h.IncomingImage(peer, "", "audio", "", time.Now(), r, []byte("private fixture reference"), size, mime)
	}
	if offer(MaxChatMediaBytes+1, "audio/amr") == nil || offer(MaxChatImageBytes+1, "image/jpeg") == nil || offer(99, "application/octet-stream") == nil {
		t.Fatal("invalid offer accepted")
	}
	if err := offer(int64(len(m.data)), "audio/amr"); err != nil {
		t.Fatal(err)
	}
	o := offered(t, h, peer)
	if !strings.HasSuffix(o.Name, ".amr") || m.downloads != 0 {
		t.Fatal("wrong extension or premature download")
	}
	m.data[0] = 'X'
	if b, err := h.FetchImage(t.Context(), peer, o.Key); err == nil || b != nil {
		t.Fatal("accepted disguised payload")
	}
	m.data[0] = '#'
	if b, err := h.FetchImage(t.Context(), peer, o.Key); err != nil || !bytes.Equal(b, m.data) || len(m.batches) != 0 {
		t.Fatal("download failed or sent a read receipt", err)
	}
}
