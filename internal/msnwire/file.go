package msnwire

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"whatsmsn/internal/bridge"
)

// https://ninawiki.preloading.dev/wiki/Protocols/MSNP/MSNC/File_transfer
// AppID 2 is a user-selected file, not an MSNObject or a direct socket.
const (
	fileGUID  = "{5D3E02AB-6190-11D3-BBBB-00C04F795683}"
	fileData  = slpInfo | 0x30
	transReq  = "application/x-msnmsgr-transreqbody"
	transResp = "application/x-msnmsgr-transrespbody"
	closeBody = "application/x-msnmsgr-sessionclosebody"
	emptyGUID = "{00000000-0000-0000-0000-000000000000}"
)

// Call only with fixed protocol-stage literals; never pass a field or error.
func traceFile(stage string) {
	if traceEnabled {
		log.Print("MSNP chat media: ", stage)
	}
}

type offerVisit struct {
	board string
	done  <-chan struct{}
	pass  uint64
	rang  bool
}

func channelClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// The native context has no MIME field. Only accept known extensions and
// require the completed payload to match before relaying in either direction.
func fileMIME(name string) string {
	if name == "" || !utf8.ValidString(name) || strings.ContainsAny(name, `\/:*?"<>|`) || strings.IndexFunc(name, unicode.IsControl) != -1 {
		return ""
	}
	i := strings.LastIndexByte(name, '.')
	if i < 1 {
		return ""
	}
	switch strings.ToLower(name[i+1:]) {
	case "jpg", "jpeg":
		return "image/jpeg"
	case "png":
		return "image/png"
	case "ogg", "opus":
		return "audio/ogg"
	case "mp3":
		return "audio/mpeg"
	case "m4a":
		return "audio/mp4"
	case "aac":
		return "audio/aac"
	case "amr":
		return "audio/amr"
	case "mp4":
		return "video/mp4"
	case "3gp", "3gpp":
		return "video/3gpp"
	}
	return ""
}

// Versions 2 and 3 extend the original 540-byte layout. The header length
// does not include an optional thumbnail. Different v3 writers use either
// 637 or 638 bytes. The name is a fixed 260-WCHAR field, never a local path.
func decodeFileContext(s string) (name string, size int64, ok bool) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(raw) < 540 {
		return "", 0, false
	}
	hdr := le.Uint32(raw)
	version := le.Uint32(raw[4:])
	if uint64(hdr) > uint64(len(raw)) || !(version == 0 && hdr == 540 || version == 2 && hdr == 574 || version == 3 && (hdr == 637 || hdr == 638)) {
		return "", 0, false
	}
	n := le.Uint64(raw[8:])
	if n == 0 || le.Uint32(raw[16:]) > 1 {
		return "", 0, false
	}
	var u [260]uint16
	l := 0
	for ; l < len(u); l++ {
		u[l] = le.Uint16(raw[20+2*l:])
		if u[l] == 0 {
			break
		}
	}
	name = string(utf16.Decode(u[:l]))
	if l == len(u) || strings.ContainsRune(name, utf8.RuneError) || n > uint64(bridge.MediaLimit(fileMIME(name))) {
		return "", 0, false
	}
	return name, int64(n), true
}

func encodeFileContext(o bridge.ImageOffer) string {
	if o.Size < 1 || o.Size > bridge.MediaLimit(fileMIME(o.Name)) {
		return ""
	}
	u := utf16.Encode([]rune(o.Name))
	if len(u) >= 260 {
		return ""
	}
	var raw [574]byte // v2, no thumbnail: the offer discloses no media bytes
	le.PutUint32(raw[:], uint32(len(raw)))
	le.PutUint32(raw[4:], 2)
	le.PutUint64(raw[8:], uint64(o.Size))
	le.PutUint32(raw[16:], 1)
	for i, w := range u {
		le.PutUint16(raw[20+2*i:], w)
	}
	le.PutUint32(raw[570:], 0xffffffff)
	return base64.StdEncoding.EncodeToString(raw[:])
}

type filePhase int

const (
	fileOffered filePhase = iota // WA -> WLM: wait for the native accept UI
	fileFetching
	fileStreaming
	fileWaitACK
	fileReceiving // WLM -> WA: assemble only this call's declared file
	fileUploading
)

type fileResult struct {
	data []byte
	err  error
}

type fileTransfer struct {
	ctx        context.Context
	cancel     context.CancelFunc
	phase      filePhase
	sid, flags uint32
	call       string
	offer      bridge.ImageOffer
	slot       bool
	data       []byte
	last       packet // metadata only, including the final ACK token
	result     chan fileResult
}

// Readiness, not a timer: one write per board-loop iteration, leaving the
// reader able to process cancel, text, and interleaved picture control traffic.
var streamReady = func() <-chan struct{} { ch := make(chan struct{}); close(ch); return ch }()

func (b *board) beginFile(phase filePhase, sid, flags uint32, call string, o bridge.ImageOffer) *fileTransfer {
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Minute)
	b.file = &fileTransfer{ctx: ctx, cancel: cancel, phase: phase, sid: sid, flags: flags, call: call, offer: o}
	return b.file
}

func (b *board) dropFile() {
	f := b.file
	if f == nil {
		return
	}
	f.cancel()
	if f.result != nil {
		<-f.result // worker has its own shorter deadline; owns data until return
	}
	if f.slot {
		<-b.ns.fileSlots
	}
	b.retired[b.nextCall] = f.call
	b.nextCall = (b.nextCall + 1) % len(b.retired)
	b.file = nil
	b.ns.signal()
}

func (b *board) fileSlot() bool {
	select {
	case b.ns.fileSlots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (b *board) bye(f *fileTransfer) error {
	return b.sendSLP("BYE MSNMSGR:"+b.ns.cfg.Email+" MSNSLP/1.0", slpVia(), f.call, 0, closeBody, "\r\n\x00", f.flags)
}

func (b *board) abortFile() error {
	f := b.file
	defer b.dropFile()
	if f.offer.Key == "" {
		traceFile("WLM upload aborted")
	} else {
		traceFile("WLM download aborted")
	}
	// A transport error, not the receipt for a successful file transfer.
	if err := b.sendPacket(packet{session: f.sid, id: b.nextID(), flags: 0x80, ackID: f.last.id}); err != nil {
		return err
	}
	return b.bye(f)
}

func (b *board) offerFile(o bridge.ImageOffer) error {
	meta := encodeFileContext(o)
	if meta == "" || o.Key == "" {
		return errFrame
	}
	sid := random32()
	for sid == b.transfer.awaiting.session {
		sid = random32()
	}
	f := b.beginFile(fileOffered, sid, slpInfo, newGUID(), o)
	body := fmt.Sprintf("EUF-GUID: %s\r\nSessionID: %d\r\nAppID: 2\r\nRequestFlags: 16\r\nContext: %s\r\n\r\n\x00", fileGUID, sid, meta)
	err := b.sendSLP("INVITE MSNMSGR:"+b.ns.cfg.Email+" MSNSLP/1.0", slpVia(), f.call, 0, inviteType, body, slpInfo)
	if err == nil {
		traceFile("WA to WLM invitation sent")
	}
	return err
}

func (b *board) fileSLP(line string, h textproto.MIMEHeader, fields map[string]string, flags uint32, contentLen int) (bool, error) {
	typ, call := h.Get("Content-Type"), strings.ToUpper(h.Get("Call-ID"))
	f := b.file
	matched := f != nil && call == f.call
	isInvite := strings.EqualFold(line, "INVITE MSNMSGR:"+b.peer.Email+" MSNSLP/1.0")
	isFile := typ == inviteType && isInvite && (fields["appid"] == "2" || strings.EqualFold(fields["euf-guid"], fileGUID))
	if !isFile && !matched {
		return false, nil
	}
	length, err := strconv.Atoi(h.Get("Content-Length"))
	seq, seqErr := strconv.ParseUint(h.Get("CSeq"), 10, 31)
	if !guid.MatchString(call) || h.Get("Via") == "" || err != nil || (length != contentLen && length+1 != contentLen) || seqErr != nil {
		return true, errFrame
	}
	s, err := strconv.ParseUint(fields["sessionid"], 10, 32)
	sid := uint32(s)
	sessionBody := fmt.Sprintf("SessionID: %d\r\n\r\n\x00", sid)
	answer := func(status, typ, body string) error {
		return b.sendSLP("MSNSLP/1.0 "+status, h.Get("Via"), call, seq+1, typ, body, flags)
	}
	if isFile {
		traceFile("WLM to WA invitation received")
		if err != nil || sid == 0 {
			return true, errFrame
		}
		name, size, valid := decodeFileContext(fields["context"])
		if !valid {
			traceFile("invalid file context")
		}
		canReceive := valid && seq == 0 && fields["appid"] == "2" && strings.EqualFold(fields["euf-guid"], fileGUID)
		if matched && canReceive && f.phase == fileReceiving && sid == f.sid && size == f.offer.Size && name == f.offer.Name {
			return true, answer("200 OK", typ, sessionBody) // retransmission, not a new upload
		}
		if f != nil || !canReceive || sid == b.transfer.awaiting.session || strings.EqualFold(call, b.transfer.call) || slices.Contains(b.retired[:], call) || !b.writablePeer() || !b.fileSlot() {
			traceFile("WLM upload declined")
			return true, answer("603 Decline", typ, sessionBody)
		}
		f = b.beginFile(fileReceiving, sid, flags, call, bridge.ImageOffer{Name: name, Size: size})
		f.slot = true
		traceFile("WLM upload accepted")
		return true, answer("200 OK", typ, sessionBody)
	}
	if typ == closeBody && strings.EqualFold(line, "BYE MSNMSGR:"+b.peer.Email+" MSNSLP/1.0") {
		// BYE alone is not a receipt, even if the last data was written.
		b.dropFile()
		return true, nil
	}
	if isInvite && (typ == transReq || typ == transResp) {
		// Never parse, open, or echo a peer-proposed endpoint. A client which
		// attempts direct negotiation can immediately fall back to this SB.
		nonceField := "Nonce"
		if _, hashed := fields["hashed-nonce"]; hashed {
			nonceField = "Hashed-Nonce"
		}
		bridgeName := "TCPv1"
		if slices.Contains(strings.Fields(fields["bridges"]), "SBBridge") {
			bridgeName = "SBBridge"
		}
		return true, answer("200 OK", transResp, "Bridge: "+bridgeName+"\r\nListening: false\r\n"+nonceField+": "+emptyGUID+"\r\n\r\n\x00")
	}
	if f.phase != fileOffered || typ != inviteType || err != nil || sid != f.sid || seq != 1 {
		return true, errFrame
	}
	switch line {
	case "MSNSLP/1.0 603 Decline":
		traceFile("WLM download declined")
		err := b.ns.hub.FinishImage(b.peer.ID, f.offer.Key)
		b.dropFile()
		return true, err
	case "MSNSLP/1.0 200 OK":
		if !b.fileSlot() {
			return true, b.abortFile()
		}
		f.slot = true
		traceFile("WLM download accepted")
		b.mediaJob(fileFetching)
		return true, nil
	default:
		return true, b.abortFile()
	}
}

func (b *board) writablePeer() bool {
	c, ok := b.ns.hub.ByEmail(b.peer.Email)
	return ok && c.ID == b.peer.ID && (!strings.HasSuffix(c.ID, "@g.us") || c.GroupWritable)
}

func (b *board) filePacket(p packet) error {
	f := b.file
	switch p.flags {
	case 0x40, 0x80, 0x08, 0x01:
		if len(p.data) != 0 {
			return errFrame
		}
		b.dropFile() // cancellation/error is not an explicit decline or a final ACK
		return nil
	case 2:
		if f.phase != fileWaitACK || len(p.data) != 0 || (p.app != 0 && p.app != 2) || p.offset != 0 || p.ackID != f.last.id || p.ackUID != f.last.ackID || p.ackSize != f.last.total {
			return nil
		}
		traceFile("WLM download acknowledged")
		err := b.ns.hub.FinishImage(b.peer.ID, f.offer.Key)
		b.dropFile()
		return err
	case fileData:
		if f.phase != fileReceiving {
			return errFrame
		}
	default:
		return errFrame
	}
	if p.id == 0 || p.app != 2 || p.total != uint64(f.offer.Size) || p.offset != uint64(len(f.data)) || len(p.data) == 0 || len(p.data) > relayChunk || uint64(len(p.data)) > p.total-p.offset || f.last.id != 0 && p.id != f.last.id {
		return b.abortFile()
	}
	if f.data == nil {
		f.data = make([]byte, 0, int(f.offer.Size))
	}
	f.data = append(f.data, p.data...)
	p.data = nil
	f.last = p
	if uint64(len(f.data)) == p.total {
		if bridge.MediaMIME(f.data) != fileMIME(f.offer.Name) {
			return b.abortFile()
		}
		// The hub validates the media and authorizes the exact
		// recipient. Do not ACK the last data until the WA send succeeds.
		b.mediaJob(fileUploading)
	}
	return nil
}

func (b *board) mediaJob(phase filePhase) {
	f := b.file
	r := make(chan fileResult, 1)
	f.phase, f.result = phase, r
	data := f.data
	f.data = nil
	go func() {
		ctx, cancel := context.WithTimeout(f.ctx, 45*time.Second)
		defer cancel()
		var out fileResult
		if phase == fileFetching {
			out.data, out.err = b.ns.hub.FetchImage(ctx, b.peer.ID, f.offer.Key)
		} else {
			out.err = b.ns.hub.SendImage(ctx, b.peer.ID, data)
		}
		r <- out
	}()
}

func (b *board) fileResult(r fileResult) error {
	f := b.file
	f.result = nil
	if r.err != nil || f.ctx.Err() != nil {
		return b.abortFile()
	}
	if f.phase == fileUploading {
		defer b.dropFile()
		if err := b.ack(f.last); err != nil {
			return err
		}
		traceFile("WLM upload acknowledged")
		return b.bye(f)
	}
	if int64(len(r.data)) != f.offer.Size || bridge.MediaMIME(r.data) != fileMIME(f.offer.Name) {
		return b.abortFile()
	}
	f.phase, f.data = fileStreaming, r.data
	f.last = packet{id: b.nextID(), session: f.sid, app: 2, flags: fileData, total: uint64(len(r.data)), ackID: random32()}
	return nil
}

func (b *board) sendFileChunk() error {
	f := b.file
	n := min(len(f.data), relayChunk)
	p := f.last
	p.data = f.data[:n]
	if err := b.sendPacket(p); err != nil {
		return err
	}
	f.data = f.data[n:]
	if len(f.data) == 0 {
		f.data = nil
		f.phase = fileWaitACK
	} else {
		f.last.offset += uint64(n)
		// The transfer is one P2P message. Reassembly may retain the first
		// fragment's ACK token, so all fragments must carry the same token.
	}
	return nil
}
