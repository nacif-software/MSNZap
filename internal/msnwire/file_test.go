package msnwire

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"whatsmsn/internal/bridge"
)

const fakeMediaOwner = "77@s.whatsapp.net"

type fakeMedia struct {
	transport
	peer                 string
	data                 []byte
	epoch                chan struct{}
	fetch, upload, reads atomic.Int32
	fail                 atomic.Bool
	holdFetch            atomic.Bool
	fetchStarted         chan struct{}
	fetchCanceled        chan struct{}
}

func (m *fakeMedia) DownloadImage(ctx context.Context, owner, peer string, ref []byte) ([]byte, error) {
	m.fetch.Add(1)
	if owner != fakeMediaOwner || peer != m.peer || string(ref) != "fixture-reference" || m.fail.Load() {
		return nil, errors.New("fixture media unavailable")
	}
	if m.holdFetch.Load() {
		close(m.fetchStarted)
		<-ctx.Done()
		if m.fetchCanceled != nil {
			close(m.fetchCanceled)
		}
		return nil, ctx.Err()
	}
	return m.data, nil
}
func (m *fakeMedia) SendImage(_ context.Context, peer string, data []byte) error {
	m.upload.Add(1)
	if peer != m.peer || !bytes.Equal(data, m.data) || m.fail.Load() {
		return errors.New("fixture upload rejected")
	}
	return nil
}
func (m *fakeMedia) ReadOwner() (string, <-chan struct{}) { return fakeMediaOwner, m.epoch }
func (m *fakeMedia) MarkRead(_ context.Context, targets []bridge.ReadTarget) error {
	for _, v := range targets {
		if v.ChatID != m.peer || v.OwnerID != fakeMediaOwner || v.OwnerSession != m.epoch {
			return errors.New("wrong read target")
		}
		m.reads.Add(1)
	}
	return nil
}

type fileClient struct {
	*testClient
	h       *bridge.Hub
	cfg     bridge.Config
	ns      *testClient
	contact bridge.Contact
	media   *fakeMedia
	mime    string
}

type relayCase struct {
	label, mime, name string
	group             bool
}

var (
	directPNG  = relayCase{"DirectPNG", "image/png", "café 🌅.PNG", false}
	groupJPEG  = relayCase{"JoinedGroupJPEG", "image/jpeg", "café 🌅.jpeg", true}
	relayCases = []relayCase{
		directPNG, groupJPEG,
		{"DirectVoiceNote", "audio/ogg", "note.OGG", false},
		{"JoinedGroupVideo", "video/mp4", "clip.Mp4", true},
	}
)

func mediaFixture(t *testing.T, tc relayCase) *fileClient {
	t.Helper()
	h, cfg := fixture(t)
	id := "123@s.whatsapp.net"
	if tc.group {
		id = "12300045@g.us"
		if err := h.SetGroups(map[string]string{id: "Room", "56700067@g.us": "Room"}); err != nil {
			t.Fatal(err)
		}
	} else {
		h.Upsert(id, "Peer")
		h.Upsert("456@s.whatsapp.net", "Peer")
	}
	var c bridge.Contact
	for _, row := range h.Contacts() {
		if row.ID == id {
			c = row
		}
	}
	m := &fakeMedia{transport: transport{pic: []byte("avatar fixture")}, peer: id, data: relayData(t, tc.mime), epoch: make(chan struct{}), fetchStarted: make(chan struct{})}
	h.SetTransport(m)
	n := dial(t, cfg.MSNPAddr)
	n.login(h, cfg)
	n.tx("CHG 5 NLN 0:0 0")
	f := &fileClient{h: h, cfg: cfg, ns: n, contact: c, media: m, mime: tc.mime}
	f.open()
	return f
}

func relayData(t *testing.T, mime string) []byte {
	t.Helper()
	switch mime {
	case "audio/ogg":
		// One complete Ogg page with an Opus identification packet.
		page := make([]byte, 28+19)
		copy(page, "OggS")
		page[5], page[26], page[27] = 2, 1, 19
		copy(page[28:], "OpusHead\x01\x01")
		binary.LittleEndian.PutUint32(page[40:], 48000)
		return page
	case "video/mp4":
		// A video handler, plus enough media bytes to cross a relay boundary.
		box := func(typ string, payload []byte) []byte {
			b := make([]byte, 8+len(payload))
			binary.BigEndian.PutUint32(b, uint32(len(b)))
			copy(b[4:], typ)
			copy(b[8:], payload)
			return b
		}
		ftyp := box("ftyp", []byte("isom\x00\x00\x00\x00isom"))
		handler := make([]byte, 24)
		copy(handler[8:], "vide")
		moov := box("moov", box("trak", box("mdia", box("hdlr", handler))))
		return bytes.Join([][]byte{ftyp, moov, box("mdat", bytes.Repeat([]byte{1}, 1500))}, nil)
	}
	pic := image.NewGray(image.Rect(0, 0, 96, 96))
	var x uint32 = 2026
	for i := range pic.Pix {
		x = x*1664525 + 1013904223
		pic.Pix[i] = byte(x >> 24)
	}
	var buf bytes.Buffer
	if mime == "image/jpeg" {
		if err := jpeg.Encode(&buf, pic, nil); err != nil {
			t.Fatal(err)
		}
	} else if err := png.Encode(&buf, pic); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
func (c *fileClient) open() {
	c.ns.tx("XFR 6 SB")
	var cookie string
	for cookie == "" {
		line, _ := c.ns.rx()
		if strings.HasPrefix(line, "XFR 6 SB ") {
			cookie = strings.Fields(line)[5]
		}
	}
	c.testClient = dial(c.ns.T, c.cfg.MSNPAddr)
	c.tx("USR 1 " + c.cfg.Email + " " + cookie)
	c.expect("USR 1 OK " + c.cfg.Email + " WhatsMSN")
	c.tx("CAL 2 " + c.contact.Email)
	c.expect("CAL 2 RINGING " + strings.SplitN(cookie, ".", 2)[0])
	c.expect("JOI " + c.contact.Email + " " + display(c.contact) + " " + capabilities)
}
func (c *fileClient) incomingFile(id, caption string) {
	c.Helper()
	r := bridge.ReadTarget{OwnerID: fakeMediaOwner, ChatID: c.contact.ID, MessageID: id}
	key := id
	if strings.HasSuffix(c.contact.ID, "@g.us") {
		r.SenderID = "222@lid"
		key = bridge.GroupMessageID(r.SenderID, id)
	}
	if err := c.h.IncomingImage(c.contact.ID, "", key, caption, time.Now(), r, []byte("fixture-reference"), int64(len(c.media.data)), c.mime); err != nil {
		c.Fatal(err)
	}
}
func (c *fileClient) writePkt(p packet) {
	c.Helper()
	prefix := "MIME-Version: 1.0\r\nContent-Type: application/x-msnmsgrp2p\r\nP2P-Dest: " + c.contact.Email + "\r\n\r\n"
	c.tx("MSG 8 U", p.encode(prefix))
}
func (c *fileClient) readPkt() packet {
	c.Helper()
	line, body := c.rx()
	h, raw, err := splitMIME(body)
	if !strings.HasPrefix(line, "MSG "+c.contact.Email+" ") || err != nil || h.Get("P2P-Dest") != c.cfg.Email || h.Get("Content-Type") != p2pType {
		c.Fatal("misaddressed or missing native P2P frame", line)
	}
	p, err := unpack(raw)
	if err != nil {
		c.Fatal(err)
	}
	return p
}
func (c *fileClient) makeSLP(line, call, typ, fields string, seq int) []byte {
	body := fields + "\r\n\x00"
	return []byte(fmt.Sprintf("%s\r\nTo: <msnmsgr:%s>\r\nFrom: <msnmsgr:%s>\r\nVia: MSNSLP/1.0/TLP ;branch=%s\r\nCSeq: %d\r\nCall-ID: %s\r\nMax-Forwards: 0\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s", line, c.contact.Email, c.cfg.Email, testEndpoint, seq, call, typ, len(body), body))
}
func (c *fileClient) slp(raw []byte, id uint32) {
	c.Helper()
	total := uint64(len(raw))
	var offset uint64
	var token uint32
	for len(raw) > 0 {
		n := min(len(raw), 1202)
		token++
		c.writePkt(packet{id: id, ackID: token, flags: 0x1000000, total: total, offset: offset, data: raw[:n]})
		offset += uint64(n)
		raw = raw[n:]
	}
	p := c.readPkt()
	if p.flags != 2 || p.session != 0 || p.ackID != id || p.ackUID != token || p.ackSize != total {
		c.Fatal("wrong control receipt")
	}
}
func (c *fileClient) readSLP() (string, map[string]string) {
	c.Helper()
	var raw []byte
	var first packet
	for {
		p := c.readPkt()
		if len(raw) == 0 {
			first = p
		}
		if p.session != 0 || p.flags != 0x1000000 || p.app != 0 || p.id != first.id || p.offset != uint64(len(raw)) || p.total != first.total || len(p.data) == 0 || len(p.data) > 1202 {
			c.Fatal("malformed fragmented SLP")
		}
		raw = append(raw, p.data...)
		if uint64(len(raw)) == p.total {
			break
		}
	}
	line, rest, ok := bytes.Cut(raw, []byte("\r\n"))
	if !ok {
		c.Fatal("missing SLP line")
	}
	h, body, err := splitMIME(rest)
	if err != nil || h.Get("To") != "<msnmsgr:"+c.cfg.Email+">" || h.Get("From") != "<msnmsgr:"+c.contact.Email+">" || h.Get("Content-Length") != strconv.Itoa(len(body)) {
		c.Fatal("wrong SLP principals or size", err)
	}
	fields := map[string]string{"call": h.Get("Call-ID"), "type": h.Get("Content-Type")}
	for ln := range strings.SplitSeq(string(body), "\r\n") {
		k, v, ok := strings.Cut(ln, ": ")
		if ok {
			fields[k] = v
		}
	}
	return string(line), fields
}
func (c *fileClient) readOffer() (string, uint32) {
	c.Helper()
	line, fields := c.readSLP()
	if line != "INVITE MSNMSGR:"+c.cfg.Email+" MSNSLP/1.0" || fields["EUF-GUID"] != "{5D3E02AB-6190-11D3-BBBB-00C04F795683}" || fields["AppID"] != "2" {
		c.Fatal("not a native file offer")
	}
	raw, err := base64.StdEncoding.DecodeString(fields["Context"])
	if err != nil || len(raw) != 574 || binary.LittleEndian.Uint32(raw[4:]) != 2 || binary.LittleEndian.Uint64(raw[8:]) != uint64(len(c.media.data)) || binary.LittleEndian.Uint32(raw[16:]) != 1 {
		c.Fatal("offer exposed a preview or wrong metadata")
	}
	var u []uint16
	for i := 20; i < 540; i += 2 {
		v := binary.LittleEndian.Uint16(raw[i:])
		if v == 0 {
			break
		}
		u = append(u, v)
	}
	var name string
	for _, e := range c.h.Pending() {
		if e.Kind == "image" && e.Contact.ID == c.contact.ID {
			name = e.Image.Name
			break
		}
	}
	if string(utf16.Decode(u)) != name || !strings.HasSuffix(name, bridge.MediaExtension(c.mime)) {
		c.Fatal("invalid UTF-16 offer name")
	}
	sid, err := strconv.ParseUint(fields["SessionID"], 10, 32)
	if err != nil || sid == 0 {
		c.Fatal("missing session ID")
	}
	return fields["call"], uint32(sid)
}
func (c *fileClient) response(status, call string, sid uint32) {
	c.slp(c.makeSLP("MSNSLP/1.0 "+status, call, inviteType, fmt.Sprintf("SessionID: %d\r\n", sid), 1), 47)
}
func (c *fileClient) barrier() {
	c.tx("MSG 91 A", []byte("MIME-Version: 1.0\r\nContent-Type: text/x-clientcaps\r\n\r\n"))
	c.expect("ACK 91")
}
func (c *fileClient) filePending() int {
	n := 0
	for _, e := range c.h.Pending() {
		if e.Kind == "image" {
			n++
		}
	}
	return n
}

func TestIncomingNativeFileRelay(t *testing.T) {
	for _, tc := range relayCases {
		t.Run(tc.label, func(t *testing.T) {
			c := mediaFixture(t, tc)
			c.incomingFile("media", "fixture caption")
			_, text := c.rx()
			if string(text) != textHeaders+"fixture caption" {
				t.Fatal("caption not delivered normally")
			}
			call, sid := c.readOffer()
			if c.media.fetch.Load() != 0 || c.media.reads.Load() != 0 {
				t.Fatal("offer fetched data or marked read")
			}
			// Unacknowledged offers survive a disconnect and can be opened on a
			// freshly authenticated board, without another automatic popup here.
			c.Close()
			c.open()
			call, sid = c.readOffer()
			c.response("200 OK", call, sid)
			var out []byte
			var last packet
			for len(out) < len(c.media.data) {
				p := c.readPkt()
				if p.flags != 0x1000030 || p.app != 2 || p.session != sid || p.total != uint64(len(c.media.data)) || p.offset != uint64(len(out)) || len(p.data) > 1202 || len(p.data) == 0 || last.id != 0 && p.id != last.id {
					t.Fatal("wrong file framing")
				}
				if last.id != 0 && p.ackID != last.ackID {t.Fatal("file ACK token changed inside one message")}
				out = append(out, p.data...)
				last = p
			}
			if !bytes.Equal(out, c.media.data) || c.media.fetch.Load() != 1 || c.filePending() != 1 {
				t.Fatal("write was mistaken for receipt, or bytes changed")
			}
			ack := packet{id: 195, session: sid, flags: 2, ackID: last.id, ackUID: last.ackID + 1, ackSize: last.total}
			c.writePkt(ack)
			c.barrier()
			if c.filePending() != 1 {
				t.Fatal("unrelated ACK consumed offer")
			}
			ack.ackUID--
			if tc.group {
				ack.app = 2 // Some receivers echo the file application's footer.
			}
			c.writePkt(ack)
			c.barrier()
			if c.filePending() != 0 || c.media.reads.Load() != 0 {
				t.Fatal("final ACK not isolated from read state")
			}
			c.writePkt(ack)
			c.barrier()
			if c.media.fetch.Load() != 1 || c.media.upload.Load() != 0 {
				t.Fatal("replayed receipt started a transfer")
			}
			c.incomingFile("decline", "")
			call, sid = c.readOffer()
			c.response("603 Decline", call, sid)
			c.barrier()
			if c.filePending() != 0 || c.media.fetch.Load() != 1 || c.media.reads.Load() != 0 {
				t.Fatal("decline downloaded or retained offer")
			}
			c.incomingFile("unavailable", "")
			call, sid = c.readOffer()
			c.media.fail.Store(true)
			c.response("200 OK", call, sid)
			c.expectAbort(sid)
			c.barrier()
			if c.filePending() != 1 || c.media.fetch.Load() != 2 || c.media.reads.Load() != 0 {
				t.Fatal("failed fetch consumed offer or retried")
			}
		})
	}
}

// A separately encoded v3 native context with an opaque thumbnail trailer.
func wireContext(name string, n uint64, version, hdr int) string {
	raw := make([]byte, hdr+128)
	binary.LittleEndian.PutUint32(raw, uint32(hdr))
	binary.LittleEndian.PutUint32(raw[4:], uint32(version))
	binary.LittleEndian.PutUint64(raw[8:], n)
	for i, w := range utf16.Encode([]rune(name)) {
		binary.LittleEndian.PutUint16(raw[20+2*i:], w)
	}
	return base64.StdEncoding.EncodeToString(raw)
}
func (c *fileClient) invite(call, name string, size uint64, sid uint32, status string) {
	c.Helper()
	body := fmt.Sprintf("EUF-GUID: {5D3E02AB-6190-11D3-BBBB-00C04F795683}\r\nSessionID: %d\r\nAppID: 2\r\nContext: %s\r\n", sid, wireContext(name, size, 3, 638))
	c.slp(c.makeSLP("INVITE MSNMSGR:"+c.contact.Email+" MSNSLP/1.0", call, inviteType, body, 0), 22)
	line, fields := c.readSLP()
	if line != "MSNSLP/1.0 "+status || fields["call"] != call || fields["SessionID"] != strconv.FormatUint(uint64(sid), 10) {
		c.Fatal("incorrect invitation decision", line)
	}
}
func (c *fileClient) expectAbort(sid uint32) {
	c.Helper()
	p := c.readPkt()
	if p.flags != 0x80 || p.session != sid {
		c.Fatal("error produced a successful completion")
	}
	line, _ := c.readSLP()
	if line != "BYE MSNMSGR:"+c.cfg.Email+" MSNSLP/1.0" {
		c.Fatal("call never closed after abort")
	}
}
func (c *fileClient) sendData(sid uint32, data []byte) packet {
	var last packet
	for offset := 0; offset < len(data); {
		n := min(1202, len(data)-offset)
		last = packet{session: sid, id: 44, total: uint64(len(data)), offset: uint64(offset), flags: 0x1000030, app: 2, ackID: uint32(offset + 53), data: data[offset : offset+n]}
		c.writePkt(last)
		offset += n
	}
	return last
}

func TestOutgoingNativeFileRelay(t *testing.T) {
	for _, tc := range relayCases {
		t.Run(tc.label, func(t *testing.T) {
			c := mediaFixture(t, tc)
			name := tc.name
			// Seed an unread, fully authenticated incoming message. Only the
			// successful native file send (not the accepted invite) is a reply.
			id := "read-after-send"
			r := bridge.ReadTarget{OwnerID: fakeMediaOwner, ChatID: c.contact.ID, MessageID: id}
			if tc.group {
				r.SenderID = "444@lid"
				id = bridge.GroupMessageID(r.SenderID, id)
			}
			if err := c.h.IncomingWithReadTarget(c.contact.ID, "", id, "seed", time.Now(), r); err != nil {
				t.Fatal(err)
			}
			_, text := c.rx()
			if string(text) != textHeaders+"seed" {
				t.Fatal("missing seed")
			}
			const sid = 399
			call := newGUID()
			size := uint64(len(c.media.data))
			c.invite(call, name, size, sid, "200 OK")
			for _, typ := range []string{transReq, transResp} {
				c.slp(c.makeSLP("INVITE MSNMSGR:"+c.contact.Email+" MSNSLP/1.0", call, typ, "Bridges: TCPv1 SBBridge\r\nHashed-Nonce: "+testEndpoint+"\r\nIPv4Internal-Addrs: 192.0.2.8\r\nIPv4Internal-Port: 9\r\n", 0), 37)
				line, f := c.readSLP()
				if line != "MSNSLP/1.0 200 OK" || f["type"] != transResp || f["Bridge"] != "SBBridge" || f["Listening"] != "false" || f["Hashed-Nonce"] != emptyGUID || f["IPv4Internal-Addrs"] != "" {
					t.Fatal("did not negotiate relay only")
				}
			}
			if c.media.upload.Load() != 0 || c.media.reads.Load() != 0 {
				t.Fatal("file transferred at invitation time")
			}
			// Same board, separate avatar call. It must not satisfy the file's
			// ACK or replace the file data buffer.
			obj := fmt.Sprintf(`<msnobj Type="3" Creator="%s" SHA1D="%s"/>`, c.contact.Email, sha1b64(c.media.pic))
			body := "EUF-GUID: {A4268EEC-FEC5-49E5-95C3-F126696BDBF6}\r\nSessionID: 500\r\nAppID: 12\r\nContext: " + base64.StdEncoding.EncodeToString([]byte(obj)) + "\r\n"
			c.slp(c.makeSLP("INVITE MSNMSGR:"+c.contact.Email+" MSNSLP/1.0", newGUID(), inviteType, body, 0), 38)
			line, _ := c.readSLP()
			if line != "MSNSLP/1.0 200 OK" {
				t.Fatal("avatar declined during file transfer")
			}
			c.readPkt()
			avatar := c.readPkt()
			if avatar.session != 500 || avatar.app != 12 || !bytes.Equal(avatar.data, c.media.pic) {
				t.Fatal("avatar/file cross-talk")
			}
			c.writePkt(packet{id: 90, session: 500, flags: 2, ackID: avatar.id, ackUID: avatar.ackID, ackSize: avatar.total})
			c.media.fail.Store(true)
			last := c.sendData(sid, c.media.data)
			c.expectAbort(sid)
			c.writePkt(last)
			c.barrier()
			if c.media.upload.Load() != 1 || c.media.reads.Load() != 0 {
				t.Fatal("failed upload retried or marked read")
			}
			c.media.fail.Store(false)
			call = newGUID()
			c.invite(call, name, size, sid+1, "200 OK")
			last = c.sendData(sid+1, c.media.data)
			ack := c.readPkt()
			if ack.flags != 2 || ack.session != sid+1 || ack.ackID != last.id || ack.ackUID != last.ackID || ack.ackSize != last.total {
				t.Fatal("missing final upload ACK")
			}
			line, _ = c.readSLP()
			if line != "BYE MSNMSGR:"+c.cfg.Email+" MSNSLP/1.0" {
				t.Fatal("missing successful file close")
			}
			c.writePkt(last)
			c.invite(call, name, size, sid+1, "603 Decline")
			c.barrier()
			if c.media.upload.Load() != 2 || c.media.reads.Load() != 1 {
				t.Fatal("replay repeated upload or wrong read boundary")
			}
		})
	}
}

func TestNativeMediaContextLimits(t *testing.T) {
	c := mediaFixture(t, directPNG)
	const sid = 231
	for _, ext := range []string{".ogg", ".opus", ".mp3", ".m4a", ".aac", ".amr", ".mp4", ".3gp", ".3gpp"} {
		name := "file" + ext
		c.invite(newGUID(), name, 16<<20+1, sid, "603 Decline")
		c.invite(newGUID(), name, 16<<20, sid, "200 OK")
		c.writePkt(packet{session: sid, id: 32, flags: 0x40})
		offer := bridge.ImageOffer{Name: name, Size: 16 << 20}
		if encodeFileContext(offer) == "" {
			t.Fatalf("refused full-size %s offer", ext)
		}
		offer.Size++
		if encodeFileContext(offer) != "" {
			t.Fatalf("offered oversized %s file", ext)
		}
	}
	c.invite(newGUID(), "clip.mp4", ^uint64(0), sid, "603 Decline")
	c.invite(newGUID(), "clip.mp4.exe", 16, sid, "603 Decline")
}

func TestNativeMediaTypeMismatch(t *testing.T) {
	c := mediaFixture(t, directPNG)
	video := relayData(t, "video/mp4")
	for _, name := range []string{"audio.m4a", "video.3gp", "audio.ogg"} {
		c.invite(newGUID(), name, uint64(len(video)), 98, "200 OK")
		c.sendData(98, video)
		c.expectAbort(98)
	}
	if c.media.upload.Load() != 0 {
		t.Fatal("mislabeled media reached transport")
	}
}

func TestNativeFileCancelAndBounds(t *testing.T) {
	c := mediaFixture(t, directPNG)
	const sid = 321
	size := uint64(len(c.media.data))
	for _, name := range []string{"bad.exe", `C:\folder\image.png`, "../image.png"} {
		c.invite(newGUID(), name, size, sid, "603 Decline")
	}
	c.invite(newGUID(), "a.png", 0, sid, "603 Decline")
	c.invite(newGUID(), "a.png", 8<<20+1, sid, "603 Decline")
	for _, hdr := range []int{540, 574, 637, 638} {
		v := map[int]int{540: 0, 574: 2, 637: 3, 638: 3}[hdr]
		n, s, ok := decodeFileContext(wireContext("déjà🌅.jpeg", 8<<20, v, hdr))
		if !ok || n != "déjà🌅.jpeg" || s != 8<<20 {
			t.Fatal("supported boundary refused", hdr)
		}
	}
	call := newGUID()
	c.invite(call, "a.png", 8<<20, sid, "200 OK")
	c.writePkt(packet{session: sid, id: 32, flags: 0x40})
	c.barrier()
	call = newGUID()
	c.invite(call, "a.png", size, sid, "200 OK")
	p := packet{session: sid, id: 90, flags: 0x1000030, app: 2, total: size, data: c.media.data[:16]}
	c.writePkt(p)
	p.offset = 17
	c.writePkt(p)
	c.expectAbort(sid)
	call = newGUID()
	c.invite(call, "a.png", size, sid, "200 OK")
	c.slp(c.makeSLP("BYE MSNMSGR:"+c.contact.Email+" MSNSLP/1.0", call, closeBody, "", 0), 36)
	c.sendData(sid, c.media.data)
	c.barrier()
	if c.media.upload.Load() != 0 {
		t.Fatal("canceled or noncontiguous image uploaded")
	}
}

func TestNativeFileAcceptedDownloadCancel(t *testing.T) {
	c := mediaFixture(t, directPNG)
	c.incomingFile("cancel", "")
	call, sid := c.readOffer()
	fields := fmt.Sprintf("SessionID: %d\r\n", sid)
	accept := c.makeSLP("MSNSLP/1.0 200 OK", call, inviteType, fields, 1)
	c.slp(bytes.Replace(accept, []byte("To: <msnmsgr:"+c.contact.Email), []byte("To: <msnmsgr:wrong@invalid"), 1), 67)
	c.response("200 OK", newGUID(), sid)
	c.response("200 OK", call, sid+1)
	c.barrier()
	if c.media.fetch.Load() != 0 || c.filePending() != 1 {
		t.Fatal("unrelated SLP acceptance fetched an image")
	}
	c.media.holdFetch.Store(true)
	c.response("200 OK", call, sid)
	select {
	case <-c.media.fetchStarted:
	case <-time.After(time.Second):
		t.Fatal("download not started")
	}
	c.writePkt(packet{session: sid, id: 32, flags: 0x40})
	c.barrier()
	if c.filePending() != 1 || c.media.fetch.Load() != 1 || c.media.reads.Load() != 0 {
		t.Fatal("cancel drained or retried the durable offer")
	}
}

func TestNativeFileBoardIsolationAndCapacity(t *testing.T) {
	c := mediaFixture(t, directPNG)
	size := uint64(len(c.media.data))
	var boards []*fileClient
	for i := range 5 {
		client := *c
		if i > 0 {
			client.open()
		}
		boards = append(boards, &client)
		if i == 1 {
			// Even an authenticated second window for the exact same peer
			// cannot inject data into the first window's accepted call.
			client.sendData(98, c.media.data)
			client.barrier()
			if c.media.upload.Load() != 0 {
				t.Fatal("cross-board upload")
			}
		}
		status := "200 OK"
		if i == 4 {
			status = "603 Decline"
		}
		client.invite(newGUID(), "a.png", size, 98, status)
	}
	boards[0].writePkt(packet{session: 98, id: 176, flags: 0x40})
	boards[0].barrier()
	last := boards[4]
	last.invite(newGUID(), "a.jpg", size, 98, "200 OK")
	last.sendData(98, c.media.data) // actual PNG cannot be disguised as a JPEG
	last.expectAbort(98)
	if c.media.upload.Load() != 0 {
		t.Fatal("image extension/format mismatch reached transport")
	}
}

func TestNativeFileGroupWriteRevoked(t *testing.T) {
	c := mediaFixture(t, groupJPEG)
	size := uint64(len(c.media.data))
	c.invite(newGUID(), "fixture.jpg", size, 57, "200 OK")
	if err := c.h.SetGroupState(c.contact.ID, bridge.GroupState{Subject: "Room", Writable: false}, true); err != nil {
		t.Fatal(err)
	}
	c.sendData(57, c.media.data)
	c.expectAbort(57)
	c.invite(newGUID(), "fixture.jpg", size, 58, "603 Decline")
	if c.media.upload.Load() != 0 || c.media.reads.Load() != 0 {
		t.Fatal("lost group permission during transfer but sent anyway")
	}
	c.incomingFile("read-only-incoming", "")
	call, sid := c.readOffer()
	c.response("603 Decline", call, sid)
	c.barrier()
	if c.filePending() != 0 || c.media.fetch.Load() != 0 {
		t.Fatal("read-only room cannot independently decline its incoming file")
	}
}

func TestNativeFileLeftRoomCancelsOlderWindow(t *testing.T) {
	c := mediaFixture(t, groupJPEG)
	c.media.holdFetch.Store(true)
	c.media.fetchCanceled = make(chan struct{})
	c.incomingFile("older-window", "")
	call, sid := c.readOffer()
	c.response("200 OK", call, sid)
	select {
	case <-c.media.fetchStarted:
	case <-time.After(time.Second):
		t.Fatal("older window did not start its accepted download")
	}
	another := *c
	another.open()
	another.barrier()
	if err := c.h.SetGroup(c.contact.ID, "", false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.media.fetchCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("departing a room left an older file transfer authorized")
	}
	if c.media.reads.Load() != 0 || c.filePending() != 0 {
		t.Fatal("departed group leaked pending media or receipt")
	}
}

func TestNativeFileControlFragmentLimits(t *testing.T) {
	c := mediaFixture(t, directPNG)
	const sid = 147
	fields := fmt.Sprintf("EUF-GUID: %s\r\nSessionID: %d\r\nAppID: 2\r\nContext: %s\r\n", fileGUID, sid, wireContext("photo.png", uint64(len(c.media.data)), 3, 638))
	call := newGUID()
	// A large preview can practically fill the control message. Padding is
	// inert here: the peer must only look at the bounded file metadata.
	raw := func(padding int) []byte {
		return c.makeSLP("INVITE MSNMSGR:"+c.contact.Email+" MSNSLP/1.0", call, inviteType, fields+"Padding: "+strings.Repeat("p", padding)+"\r\n", 0)
	}
	const bound = 128 << 10
	probe := raw(bound)
	full := raw(bound - (len(probe) - bound))
	if len(full) != bound {
		t.Fatal("fixture must exercise exact control limit")
	}
	c.writePkt(packet{id: 73, flags: 0x1000000, total: bound + 1, data: full[:1202]})
	c.barrier()
	// If the oversized offer claimed this identifier, the real bounded
	// invite below cannot start. Interleave another partial SLP call too.
	avatar := c.makeSLP("INVITE MSNMSGR:"+c.contact.Email+" MSNSLP/1.0", newGUID(), inviteType, "EUF-GUID: {A4268EEC-FEC5-49E5-95C3-F126696BDBF6}\r\nSessionID: 148\r\nAppID: 12\r\nContext: AAAA\r\n", 0)
	c.writePkt(packet{id: 74, flags: 0x1000000, total: uint64(len(avatar)), data: avatar[:32]})
	c.slp(full, 73)
	line, f := c.readSLP()
	if line != "MSNSLP/1.0 200 OK" || f["call"] != call {
		t.Fatal("max-size fragmented invitation failed")
	}
	c.writePkt(packet{id: 74, flags: 0x1000000, ackID: 46, total: uint64(len(avatar)), offset: 32, data: avatar[32:]})
	ack := c.readPkt()
	if ack.flags != 2 || ack.ackID != 74 || ack.ackUID != 46 {
		t.Fatal("lost concurrent control assembly")
	}
	line, _ = c.readSLP()
	if line != "MSNSLP/1.0 603 Decline" {
		t.Fatal("invalid avatar altered file state")
	}
	c.writePkt(packet{session: sid, id: 75, flags: 0x1000030, app: 2, total: uint64(len(c.media.data)), data: c.media.data[:1203]})
	c.expectAbort(sid)
	if c.media.upload.Load() != 0 {
		t.Fatal("oversized relay chunk accepted")
	}
}
