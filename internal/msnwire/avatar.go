package msnwire

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"html"
	"log"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"whatsmsn/internal/bridge"
)

func sha1b64(data []byte) string { h := sha1.Sum(data); return base64.StdEncoding.EncodeToString(h[:]) }

func traceTile(stage string) {
	if traceEnabled {
		log.Print("MSNP display picture: ", stage)
	}
}

// A buddy picture is a hash-addressed P2P MSNObject. WLM 8117 selects
// HTTP if Url is present, then rejects that transport for buddy tiles.
// Signed HTTP URLs belong in address-book/storage metadata, not here.
func descriptor(c bridge.Contact, data []byte) string {
	digest := sha1b64(data)
	size := strconv.Itoa(len(data))
	sum := sha1b64([]byte("Creator" + c.Email + "Size" + size + "Type3Location0FriendlyAAA=SHA1D" + digest))
	return escape(fmt.Sprintf(`<msnobj Creator="%s" Size="%s" Type="3" Location="0" Friendly="AAA=" SHA1D="%s" SHA1C="%s"/>`, html.EscapeString(c.Email), size, digest, sum))
}

// A display picture (MSNObject) and a file offer are distinct applications
// using the same P2Pv1 framing and switchboard.
// https://ninawiki.preloading.dev/wiki/Protocols/MSNP/MSNC/Display_pictures
const p2pType = "application/x-msnmsgrp2p"
const inviteType = "application/x-msnmsgr-sessionreqbody"

// P2Pv1 has two generations of SLP: MSN 6 used normal control frames;
// MSN 7.5 and later mark them with the high SLP bit and use footer 12 for
// display pictures. Neither uses the P2Pv2 header.
const slpInfo = 0x01000000

type packet struct {
	session, id          uint32
	offset, total        uint64
	flags, ackID, ackUID uint32
	ackSize              uint64
	app                  uint32
	data                 []byte
}

var le = binary.LittleEndian

func unpack(p []byte) (packet, error) {
	if len(p) < 52 || uint64(le.Uint32(p[24:])) != uint64(len(p)-52) {
		return packet{}, errFrame
	}
	return packet{le.Uint32(p), le.Uint32(p[4:]), le.Uint64(p[8:]), le.Uint64(p[16:]), le.Uint32(p[28:]), le.Uint32(p[32:]), le.Uint32(p[36:]), le.Uint64(p[40:]), binary.BigEndian.Uint32(p[len(p)-4:]), p[48 : len(p)-4]}, nil
}
func (p packet) encode(prefix string) []byte {
	buf := make([]byte, len(prefix)+52+len(p.data))
	copy(buf, prefix)
	b := buf[len(prefix):]
	le.PutUint32(b, p.session)
	le.PutUint32(b[4:], p.id)
	le.PutUint64(b[8:], p.offset)
	le.PutUint64(b[16:], p.total)
	le.PutUint32(b[24:], uint32(len(p.data)))
	le.PutUint32(b[28:], p.flags)
	le.PutUint32(b[32:], p.ackID)
	le.PutUint32(b[36:], p.ackUID)
	le.PutUint64(b[40:], p.ackSize)
	copy(b[48:], p.data)
	binary.BigEndian.PutUint32(b[len(b)-4:], p.app)
	return buf
}
func random32() uint32 { var b [4]byte; rand.Read(b[:]); return le.Uint32(b[:])>>1 | 1 }

type avatarTransfer struct {
	seq      uint32
	awaiting packet // final data fragment awaiting the receiver's end-to-end ACK
	call     string
}

func (b *board) nextID() uint32 {
	t := &b.transfer
	if t.seq == 0 {
		t.seq = random32()
	}
	t.seq++
	return t.seq
}
func (b *board) sendPacket(p packet) error {
	return b.payload(p.encode("MIME-Version: 1.0\r\nContent-Type: " + p2pType + "\r\nP2P-Dest: " + b.ns.cfg.Email + "\r\n\r\n"))
}
func (b *board) p2p(h textproto.MIMEHeader, body []byte) error {
	if !strings.EqualFold(h.Get("P2P-Dest"), b.peer.Email) {
		return errFrame
	}
	p, err := unpack(body)
	if err != nil {
		return err
	}
	t := &b.transfer
	if b.file != nil && p.session == b.file.sid {
		return b.filePacket(p)
	}
	if p.flags == 2 {
		a := t.awaiting
		if a.id != 0 && p.ackID == a.id && p.ackUID == a.ackID && p.ackSize == a.total && p.session == a.session {
			t.awaiting = packet{}
			traceTile("P2P transfer acknowledged")
		}
		return nil
	}
	if (p.flags == 0x40 || p.flags == 0x80) && p.session != 0 && p.session == t.awaiting.session {
		t.awaiting = packet{}
		return nil
	}
	p, complete, err := b.controlFragment(p)
	if err != nil || !complete {
		return err
	}
	if err = b.ack(p); err != nil {
		return err
	}
	line, msg, ok := bytes.Cut(p.data, []byte("\r\n"))
	if !ok {
		return errFrame
	}
	sh, content, err := splitMIME(msg)
	if err != nil {
		return err
	}
	to := "<msnmsgr:" + b.peer.Email + ">"
	from := "<msnmsgr:" + b.ns.cfg.Email + ">"
	if !strings.EqualFold(sh.Get("To"), to) || !strings.EqualFold(sh.Get("From"), from) {
		return errFrame
	}
	cf := make(map[string]string)
	for l := range strings.SplitSeq(strings.TrimRight(string(content), "\x00\r\n"), "\r\n") {
		k, v, found := strings.Cut(l, ":")
		if found {
			cf[strings.ToLower(k)] = strings.TrimSpace(v)
		}
	}
	if handled, err := b.fileSLP(string(line), sh, cf, p.flags, len(content)); handled {
		return err
	}
	if strings.EqualFold(string(line), "BYE MSNMSGR:"+b.peer.Email+" MSNSLP/1.0") && sh.Get("Call-ID") == t.call {
		t.awaiting = packet{}
		t.call = ""
		return nil
	}
	if !strings.EqualFold(string(line), "INVITE MSNMSGR:"+b.peer.Email+" MSNSLP/1.0") || sh.Get("Content-Type") != inviteType {
		return errFrame
	}
	sid, err := strconv.ParseUint(cf["sessionid"], 10, 32)
	if err != nil || sid == 0 {
		return errFrame
	}
	seq, err := strconv.ParseUint(sh.Get("CSeq"), 10, 31)
	if err != nil {
		return errFrame
	}
	app, _ := strconv.ParseUint(cf["appid"], 10, 32)
	status := "603 Decline"
	var picture []byte
	if t.awaiting.id == 0 && (b.file == nil || b.file.sid != uint32(sid) && !strings.EqualFold(b.file.call, sh.Get("Call-ID"))) && (app == 1 || app == 12) && strings.EqualFold(cf["euf-guid"], "{A4268EEC-FEC5-49E5-95C3-F126696BDBF6}") {
		traceTile("P2P requested")
		obj, e := base64.StdEncoding.DecodeString(cf["context"])
		var o struct {
			XMLName xml.Name `xml:"msnobj"`
			Type    string   `xml:"Type,attr"`
			Creator string   `xml:"Creator,attr"`
			Digest  string   `xml:"SHA1D,attr"`
			URL     string   `xml:"Url,attr"`
			URL1    string   `xml:"Url1,attr"`
		}
		if e == nil && xml.Unmarshal(bytes.TrimRight(obj, "\r\n\x00"), &o) == nil && o.Type == "3" && o.URL == "" && o.URL1 == "" && o.Digest != "" && strings.EqualFold(o.Creator, b.peer.Email) {
			pic := b.ns.cachedPhoto(b.peer.ID)
			if pic == nil {
				ctx, cancel := context.WithTimeout(b.ns.ctx, 10*time.Second)
				pic, e = b.ns.hub.Photo(ctx, b.peer.ID)
				cancel()
			}
			if e == nil && len(pic) > 0 && o.Digest == sha1b64(pic) {
				status = "200 OK"
				picture = pic
			}
		}
	}
	bodyText := fmt.Sprintf("SessionID: %d\r\n\r\n\x00", sid)
	answer := []byte(fmt.Sprintf("MSNSLP/1.0 %s\r\nTo: %s\r\nFrom: %s\r\nVia: %s\r\nCSeq: %d\r\nCall-ID: %s\r\nMax-Forwards: 0\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s", status, from, to, sh.Get("Via"), seq+1, sh.Get("Call-ID"), inviteType, len(bodyText), bodyText))
	response := packet{id: b.nextID(), flags: p.flags, total: uint64(len(answer)), ackID: random32(), data: answer}
	if err := b.sendPacket(response); err != nil {
		return err
	}
	if picture == nil {
		traceTile("P2P declined")
		return nil
	}
	t.call = sh.Get("Call-ID")
	prep := packet{id: b.nextID(), session: uint32(sid), app: uint32(app), total: 4, ackID: response.ackID, data: []byte{0, 0, 0, 0}}
	if err := b.sendPacket(prep); err != nil {
		return err
	}
	// The prep frame is not a request for a client readiness handshake.
	// WLM may acknowledge only the completed data packet. Do not wait
	// for either a prep ACK or a direct connection before streaming.
	data := packet{id: b.nextID(), session: prep.session, app: prep.app, total: uint64(len(picture)), flags: p.flags | 0x20, ackID: response.ackID}
	for {
		n := min(len(picture), 1202)
		data.data = picture[:n]
		if err := b.sendPacket(data); err != nil {
			return err
		}
		picture = picture[n:]
		if len(picture) == 0 {
			break
		}
		data.offset += uint64(n)
		data.ackID++
	}
	data.data = nil
	t.awaiting = data
	traceTile("P2P bytes sent")
	return nil
}
