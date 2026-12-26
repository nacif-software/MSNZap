package msnwire

import (
	"bufio"
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/des"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"whatsmsn/internal/bridge"
	"whatsmsn/internal/msnweb"
)

const testEndpoint = "{11223344-5566-7788-99aa-bbccddeeff00}"

type testClient struct {
	*testing.T
	net.Conn
	r *bufio.Reader
}

func dial(t *testing.T, addr string) *testClient {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &testClient{t, c, bufio.NewReader(c)}
}
func (c *testClient) tx(s string, body ...[]byte) {
	c.Helper()
	var b []byte
	if len(body) > 0 {
		b = body[0]
		s += " " + strconv.Itoa(len(b))
	}
	if _, err := c.Write(append([]byte(s+"\r\n"), b...)); err != nil {
		c.Fatal(err)
	}
}
func (c *testClient) rx() (string, []byte) {
	c.Helper()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	s, err := c.r.ReadString('\n')
	if err != nil {
		c.Fatal(err)
	}
	s = strings.TrimSuffix(s, "\r\n")
	a := strings.Fields(s)
	switch a[0] {
	case "MSG", "UBX", "NOT", "GCF", "ADL", "RML":
		if a[len(a)-1] != "OK" {
			n, e := strconv.Atoi(a[len(a)-1])
			if e != nil || n < 0 || n > 1<<20 {
				c.Fatalf("bad length %s", s)
			}
			b := make([]byte, n)
			if _, err := io.ReadFull(c.r, b); err != nil {
				c.Fatal(err)
			}
			return s, b
		}
	}
	return s, nil
}
func (c *testClient) expect(s string) {
	c.Helper()
	got, _ := c.rx()
	if got != s {
		c.Fatalf("want %s, got %s", s, got)
	}
}
func (c *testClient) challenge(cfg bridge.Config) string {
	c.Helper()
	c.tx("VER 1 MSNP18 MSNP17 CVR0")
	c.expect("VER 1 MSNP18")
	c.tx("CVR 2 0x0409 winnt 6.1 i386 MSNMSGR 14.0.8117.0416 msmsgs " + cfg.Email)
	line, _ := c.rx()
	if !strings.HasPrefix(line, "CVR 2 14.0.8117.0416 ") {
		c.Fatal(line)
	}
	c.tx("USR 3 SSO I " + cfg.Email)
	line, _ = c.rx()
	if !strings.HasPrefix(line, "USR 3 SSO S MBI_KEY_OLD ") {
		c.Fatal(line)
	}
	return strings.Fields(line)[5]
}
func makeProof(secret []byte, challenge string) string {
	b := make([]byte, 128)
	for i, n := range [...]uint32{28, 1, 0x6603, 0x8004, 8, 20, 72} {
		binary.LittleEndian.PutUint32(b[4*i:], n)
	}
	copy(b[28:36], "12345678")
	copy(b[36:], mac(mbiKey(secret, "HASH"), []byte(challenge)))
	copy(b[56:], challenge)
	copy(b[120:], bytes.Repeat([]byte{8}, 8))
	block, _ := des.NewTripleDESCipher(mbiKey(secret, "ENCRYPTION"))
	cipher.NewCBCEncrypter(block, b[28:36]).CryptBlocks(b[56:], b[56:])
	return base64.StdEncoding.EncodeToString(b)
}
func (c *testClient) complete(cfg bridge.Config, ticket, proof string) {
	c.tx("USR 4 SSO S " + ticket + " " + proof + " " + testEndpoint)
}

func TestCachedPassportReconnect(t *testing.T) {
	var ticket string
	var key []byte
	t.Run("issue", func(t *testing.T) {
		h, cfg := fixture(t)
		ticket, key = passport(t, h, cfg, "messengerclear.live.com")
	})
	t.Run("reconnect", func(t *testing.T) {
		_, cfg := fixture(t)
		client := dial(t, cfg.MSNPAddr)
		challenge := client.challenge(cfg)
		client.complete(cfg, ticket, makeProof(key, challenge))
		client.expect("USR 4 OK " + cfg.Email + " 1 0")
	})
}

// The HTTP issuer and notification server share only configuration, as they
// would if WLM had cached an RST response before a service restart.
func passport(t *testing.T, h *bridge.Hub, cfg bridge.Config, audience string) (string, []byte) {
	t.Helper()
	xmlRequest := `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Header><Security xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"><UsernameToken><Username>` + cfg.Email + `</Username><Password>` + cfg.Password + `</Password></UsernameToken></Security></s:Header><s:Body><RequestSecurityToken xmlns="http://schemas.xmlsoap.org/ws/2005/02/trust"><AppliesTo xmlns="http://schemas.xmlsoap.org/ws/2004/09/policy"><EndpointReference xmlns="http://www.w3.org/2005/08/addressing"><Address>` + audience + `</Address></EndpointReference></AppliesTo></RequestSecurityToken></s:Body></s:Envelope>`
	r := httptest.NewRequest("POST", cfg.WebURL+"/RST2.srf", strings.NewReader(xmlRequest))
	r.RemoteAddr = "127.0.0.1:12345"
	w := httptest.NewRecorder()
	msnweb.New(h, cfg).ServeHTTP(w, r)
	var result struct {
		Ticket string `xml:"Body>RequestSecurityTokenResponseCollection>RequestSecurityTokenResponse>RequestedSecurityToken>BinarySecurityToken"`
		Proof  string `xml:"Body>RequestSecurityTokenResponseCollection>RequestSecurityTokenResponse>RequestedProofToken>BinarySecret"`
	}
	if err := xml.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.Ticket == "" {
		t.Fatal("Passport did not issue a ticket", err)
	}
	key, err := base64.StdEncoding.DecodeString(result.Proof)
	if err != nil || (audience == "messengerclear.live.com" && len(key) != 24) {
		t.Fatal("invalid Passport proof key")
	}
	return result.Ticket, key
}
func (c *testClient) login(h *bridge.Hub, cfg bridge.Config) {
	c.Helper()
	n := c.challenge(cfg)
	ticket, secret := passport(c.T, h, cfg, "messengerclear.live.com")
	c.complete(cfg, ticket, makeProof(secret, n))
	c.expect("USR 4 OK " + cfg.Email + " 1 0")
	c.expect("SBS 0 null")
	_, msg := c.rx()
	if !bytes.Contains(msg, []byte("ABCHMigrated: 1\r\n")) {
		c.Fatal("missing address book migration marker")
	}
	c.expect("UBX 1:" + cfg.Email + " 0")
}
func fixture(t *testing.T) (*bridge.Hub, bridge.Config) {
	t.Helper()
	hub, err := bridge.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hub.Close() })
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := bridge.Config{Email: "me@whatsmsn.invalid", Password: "fixture-pass", Ticket: "only-for-this-test", WebURL: "https://localhost", MSNPAddr: ln.Addr().String()}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, ln, hub, cfg, nil) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("Serve did not release connections")
		}
	})
	return hub, cfg
}

type sent struct{ id, text string }
type transport struct {
	sent chan sent
	pic  []byte
}

func (tr transport) Send(_ context.Context, id, text string) error {
	if text == "fail" {
		return errors.New("not connected")
	}
	tr.sent <- sent{id, text}
	return nil
}
func (tr transport) Photo(_ context.Context, id string) ([]byte, error) { return tr.pic, nil }

func TestAuthenticatesBothTicketAndProof(t *testing.T) {
	h, cfg := fixture(t)
	client := dial(t, cfg.MSNPAddr)
	challenge := client.challenge(cfg)
	ticket, key := passport(t, h, cfg, "messengerclear.live.com")
	proof := makeProof(key, challenge)
	client.complete(cfg, "arbitrary", proof)
	client.expect("911 4")
	other := dial(t, cfg.MSNPAddr)
	other.challenge(cfg)
	other.complete(cfg, ticket, proof)
	other.expect("911 4")
	valid := dial(t, cfg.MSNPAddr)
	valid.login(h, cfg)
}
func TestProductChallengeCapture(t *testing.T) { // Captured WLM 14.0.8089 exchange; see NINA MSNP18 Example Session.
	if got := productResponse("1766274447654047879670284003"); got != "2e6f78eb8a6f7188363715278a61a6b7" {
		t.Fatalf("unexpected product challenge response %s", got)
	}
}

func TestNotificationAndSwitchboardConversation(t *testing.T) {
	h, cfg := fixture(t)
	tr := transport{make(chan sent, 1), nil}
	h.SetTransport(tr)
	peerID := "5511@s.whatsapp.net"
	h.Import(peerID, "A & B", []bridge.HistoryEntry{{MessageID: "sent-earlier", Outbound: true, Text: "hello", Timestamp: time.Now().Add(-time.Hour)}})
	h.Incoming(peerID, "A & B", "wa:1", "before login", time.Now())
	peer := h.Contacts()[0]
	n := dial(t, cfg.MSNPAddr)
	n.login(h, cfg)
	local, domain, _ := strings.Cut(peer.Email, "@")
	n.tx("ADL 5", []byte(fmt.Sprintf(`<ml l="1"><d n="%s"><c n="%s" l="3" t="1"/></d></ml>`, domain, local)))
	n.expect("ADL 5 OK")
	n.tx("UUX 6", []byte("<EndpointData><Capabilities>2788999228:48</Capabilities></EndpointData>"))
	n.expect("UUX 6 0")
	n.tx("CHG 7 NLN 2788999228:48 0")
	n.expect("CHG 7 NLN 2788999228:48 0")
	chl, _ := n.rx()
	if !strings.HasPrefix(chl, "CHL 0 ") {
		t.Fatal(chl)
	}
	n.expect("NLN NLN 1:" + peer.Email + " A%20%26%20B " + capabilities + " " + emptyTile)
	if line, body := n.rx(); !strings.HasPrefix(line, "UBX 1:"+peer.Email+" ") || !bytes.Contains(body, []byte("<Data>")) {
		t.Fatal("missing companion presence")
	}
	ring, _ := n.rx()
	r := strings.Fields(ring)
	if len(r) < 7 || r[0] != "RNG" || r[5] != peer.Email {
		t.Fatal(ring)
	}
	n.tx("QRY 8 "+productID, []byte(productResponse(strings.Fields(chl)[2])))
	n.expect("QRY 8")
	if len(h.Pending()) != 1 {
		t.Fatal("invite removed undelivered message")
	}
	bad := dial(t, cfg.MSNPAddr)
	bad.tx("ANS 1 " + cfg.Email + " invalid " + r[1])
	bad.expect("911 1")
	b := dial(t, cfg.MSNPAddr)
	b.tx("ANS 1 " + cfg.Email + ";" + testEndpoint + " " + r[4] + " " + r[1])
	b.expect("IRO 1 1 1 " + peer.Email + " A%20%26%20B " + capabilities)
	b.expect("ANS 1 OK")
	b.expect("JOI " + cfg.Email + " WhatsMSN 2788999228:48")
	line, data := b.rx()
	if !strings.HasPrefix(line, "MSG "+peer.Email+" ") || string(data) != textHeaders+"before login" {
		t.Fatalf("inbound %s %s", line, data)
	}
	replay := dial(t, cfg.MSNPAddr)
	replay.tx("ANS 2 " + cfg.Email + " " + r[4] + " " + r[1])
	replay.expect("911 2")
	b.tx("MSG 2 A", []byte(textHeaders+"reply café"))
	b.expect("ACK 2")
	if got := <-tr.sent; got != (sent{peerID, "reply café"}) {
		t.Fatal(got)
	}
	if len(h.Pending()) != 0 {
		t.Fatal("socket-delivered message still pending")
	}
	b.tx("MSG 3 A", []byte(textHeaders+"fail"))
	b.expect("NAK 3")
	// A separate client-initiated switchboard must not inherit a previous peer.
	n.tx("XFR 9 SB")
	line, _ = n.rx()
	x := strings.Fields(line)
	if len(x) < 6 || x[0] != "XFR" {
		t.Fatal(line)
	}
	out := dial(t, cfg.MSNPAddr)
	out.tx("USR 1 " + cfg.Email + ";" + testEndpoint + " " + x[5])
	out.expect("USR 1 OK " + cfg.Email + ";" + testEndpoint + " WhatsMSN")
	out.tx("CAL 10 " + cfg.Email)
	out.expect("CAL 10 RINGING " + strings.SplitN(x[5], ".", 2)[0])
	out.expect("JOI " + cfg.Email + " WhatsMSN 2788999228:48")
	out.tx("CAL 2 nowhere@invalid")
	out.expect("208 2")
	out.tx("CAL 3 " + peer.Email)
	out.expect("CAL 3 RINGING " + strings.SplitN(x[5], ".", 2)[0])
	out.expect("JOI " + peer.Email + " A%20%26%20B " + capabilities)
	out.tx("MSG 4 A", []byte(textHeaders+"client-initiated conversation"))
	out.expect("ACK 4")
	if got := <-tr.sent; got != (sent{peerID, "client-initiated conversation"}) {
		t.Fatal("client-initiated text misrouted")
	}
	h.Incoming(peerID, "", "wa:2", "after join", time.Now())
	_, data = out.rx()
	if string(data) != textHeaders+"after join" {
		t.Fatal("live message routed incorrectly")
	}

	// Only live sends to the joined peer should arrive, under the owner
	// handle. The final message fences out retransmissions and imports.
	now := time.Now()
	if err := h.LinkedMessage("999@s.whatsapp.net", "Closed", "other", "not this chat", now); err != nil {
		t.Fatal(err)
	}
	if err := h.Import(peerID, "", []bridge.HistoryEntry{{MessageID: "older", Outbound: true, Text: "history", Timestamp: now.Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("á", 1000)
	for range 2 {
		if err := h.LinkedMessage(peerID, "", "mobile", long, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.LinkedMessage(peerID, "", "next", "next phone message", now); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{long, "next phone message"} {
		var got strings.Builder
		for got.Len() < len(want) {
			line, data := out.rx()
			if !strings.HasPrefix(line, "MSG "+cfg.Email+" WhatsMSN ") || len(data) > 1664 || !bytes.HasPrefix(data, []byte(textHeaders)) || !utf8.Valid(data) {
				t.Fatalf("invalid own-message frame: %s", line)
			}
			got.Write(data[len(textHeaders):])
		}
		if got.String() != want {
			t.Fatalf("wrong mirror: %q", got.String())
		}
	}
	if len(h.Pending()) != 0 || len(tr.sent) != 0 {
		t.Fatal("phone message queued for delivery or sent back to WhatsApp")
	}
}

func TestSelectedPictureRefreshRespectsOfflineState(t *testing.T) {
	h, cfg := fixture(t)
	h.Upsert("1@s.whatsapp.net", "Offline")
	off := h.Contacts()[0]
	if err := h.Import("2@s.whatsapp.net", "Online", []bridge.HistoryEntry{{MessageID: "sent", Outbound: true, Text: "sent", Timestamp: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	var c bridge.Contact
	for _, peer := range h.Contacts() {
		if peer.ID != off.ID {
			c = peer
		}
	}
	n := dial(t, cfg.MSNPAddr)
	n.login(h, cfg)
	n.tx("CHG 5 NLN 0:0 0")
	n.tx("PNG")
	for {
		line, _ := n.rx()
		if strings.HasPrefix(line, "NLN ") && !strings.Contains(line, " 1:"+c.Email+" ") {
			t.Fatal("unsolicited offline contact announcement")
		}
		if strings.HasPrefix(line, "QNG ") {
			break
		}
	}
	// No photo transport is installed. Reuse the chosen profile's original
	// bytes rather than requesting a second copy or marking any peer online.
	pic := []byte("selected picture")
	h.ProfileViewed(off.ID, pic)
	h.ProfileViewed(c.ID, pic)
	line, _ := n.rx()
	a := strings.Fields(line)
	if len(a) != 6 || a[0] != "NLN" || a[1] != "NLN" || a[2] != "1:"+c.Email {
		t.Fatal("refreshed an offline peer or changed its state")
	}
	raw, err := url.QueryUnescape(a[5])
	if err != nil {
		t.Fatal(err)
	}
	var obj struct {
		XMLName  xml.Name `xml:"msnobj"`
		Type     string   `xml:"Type,attr"`
		Creator  string   `xml:"Creator,attr"`
		URL      string   `xml:"Url,attr"`
		URL1     string   `xml:"Url1,attr"`
		Size     int      `xml:"Size,attr"`
		Digest   string   `xml:"SHA1D,attr"`
		Checksum string   `xml:"SHA1C,attr"`
	}
	if err := xml.Unmarshal([]byte(raw), &obj); err != nil || obj.Type != "3" || obj.Creator != c.Email || obj.Size != len(pic) || obj.Digest != sha1b64(pic) || obj.Checksum == "" || obj.URL != "" || obj.URL1 != "" {
		t.Fatal("expected a hash-addressed P2P picture, not a web object")
	}
	got, _ := h.ByEmail(off.Email)
	if got.Online(time.Now()) {
		t.Fatal("reading a profile changed WhatsApp presence")
	}
}

func TestAvatarTransfer(t *testing.T) {
	for _, v := range []struct {
		name       string
		flags, app uint32
	}{{"MSN6", 0, 1}, {"WLM2009", 0x01000000, 12}} {
		t.Run(v.name, func(t *testing.T) { testAvatarTransfer(t, v.flags, v.app) })
	}
}

func testAvatarTransfer(t *testing.T, info, app uint32) {
	h, cfg := fixture(t)
	pic := bytes.Repeat([]byte("image"), 400)
	h.SetTransport(transport{nil, pic})
	h.Import("1@s.whatsapp.net", "Image", []bridge.HistoryEntry{{MessageID: "sent", Outbound: true, Text: "hi", Timestamp: time.Now()}})
	c := h.Contacts()[0]
	n := dial(t, cfg.MSNPAddr)
	n.login(h, cfg)
	n.tx("CHG 5 NLN 0:0 0")
	var descriptorXML string
	for descriptorXML == "" {
		line, _ := n.rx()
		a := strings.Fields(line)
		if a[0] == "NLN" && a[len(a)-1] != emptyTile {
			descriptorXML, _ = url.QueryUnescape(a[len(a)-1])
		}
	}
	if !strings.Contains(descriptorXML, sha1b64(pic)) {
		t.Fatal("wrong advertised image digest")
	}
	_, ubx := n.rx()
	var presence struct {
		Tile string `xml:"UserTileLocation"`
	}
	if err := xml.Unmarshal(ubx, &presence); err != nil {
		t.Fatal(err)
	}
	if tile, err := url.QueryUnescape(presence.Tile); err != nil || tile != descriptorXML {
		t.Fatal("UBX removed or changed the NLN picture")
	}
	n.tx("XFR 6 SB")
	line, _ := n.rx()
	x := strings.Fields(line)
	b := dial(t, cfg.MSNPAddr)
	b.tx("USR 1 " + cfg.Email + " " + x[5])
	b.rx()
	b.tx("CAL 2 " + c.Email)
	b.rx()
	b.rx()
	invite := func(object string) string {
		content := fmt.Sprintf("EUF-GUID: {A4268EEC-FEC5-49E5-95C3-F126696BDBF6}\r\nSessionID: 1234\r\nAppID: %d\r\nContext: %s\r\n\r\n\x00", app, base64.StdEncoding.EncodeToString([]byte(object)))
		return fmt.Sprintf("INVITE MSNMSGR:%s MSNSLP/1.0\r\nTo: <msnmsgr:%s>\r\nFrom: <msnmsgr:%s>\r\nVia: MSNSLP/1.0/TLP ;branch={test}\r\nCSeq: 0\r\nCall-ID: {call}\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s", c.Email, c.Email, cfg.Email, inviteType, len(content), content)
	}
	slp := invite(descriptorXML)
	prefix := "MIME-Version: 1.0\r\nContent-Type: " + p2pType + "\r\nP2P-Dest: " + c.Email + "\r\n\r\n"
	write := func(p packet) { b.tx("MSG 7 D", p.encode(prefix)) }
	read := func() packet {
		t.Helper()
		for {
			l, body := b.rx()
			if strings.HasPrefix(l, "ACK ") {
				continue
			}
			_, p, e := splitMIME(body)
			if e != nil {
				t.Fatal(e)
			}
			v, e := unpack(p)
			if e != nil {
				t.Fatal(e)
			}
			return v
		}
	}
	raw := []byte(slp)
	// WLM can split the invitation itself. A switchboard ACK applies to
	// each MSG, but the P2P ACK references only the completed invitation.
	cut := len(raw) / 2
	write(packet{id: 99, flags: info, ackID: 2, data: raw[:cut], total: uint64(len(raw))})
	b.expect("ACK 7")
	write(packet{id: 99, flags: info, ackID: 3, data: raw[cut:], offset: uint64(cut), total: uint64(len(raw))})
	b.expect("ACK 7")
	if p := read(); p.flags != 2 || p.ackID != 99 || p.ackUID != 3 || p.total != 0 || p.ackSize != uint64(len(raw)) {
		t.Fatal("invite not acknowledged")
	}
	accepted := read()
	if accepted.flags != info || !bytes.HasPrefix(accepted.data, []byte("MSNSLP/1.0 200 OK")) {
		t.Fatal("valid object refused")
	}
	prep := read()
	if prep.session != 1234 || prep.app != app || !bytes.Equal(prep.data, []byte{0, 0, 0, 0}) {
		t.Fatal("invalid preparation frame")
	}
	var result []byte
	var last packet
	for len(result) < len(pic) {
		p := read()
		if p.flags != info|0x20 || p.offset != uint64(len(result)) || p.total != uint64(len(pic)) || p.session != 1234 || p.app != app {
			t.Fatal("invalid picture fragment")
		}
		result = append(result, p.data...)
		last = p
	}
	if !bytes.Equal(result, pic) {
		t.Fatal("reassembled image differs")
	}
	write(packet{id: 55, session: last.session, flags: 2, ackID: last.id, ackUID: last.ackID, ackSize: last.total})
	b.expect("ACK 7")
	// An authenticated participant cannot select a remote URL, even with
	// a matching digest, or request different bytes from the cached tile.
	for i, obj := range []string{
		strings.Replace(descriptorXML, sha1b64(pic), sha1b64([]byte("other picture")), 1),
		strings.Replace(descriptorXML, "/>", ` Url="https://example.invalid/tile"/>`, 1),
		strings.Replace(descriptorXML, "/>", ` Url1="https://example.invalid/tile"/>`, 1),
	} {
		request := invite(obj)
		write(packet{id: uint32(100 + i), flags: info, ackID: 22, data: []byte(request), total: uint64(len(request))})
		b.expect("ACK 7")
		read() // P2P receipt, not object acceptance.
		if p := read(); !bytes.HasPrefix(p.data, []byte("MSNSLP/1.0 603 Decline")) {
			t.Fatal("served an object other than the advertised P2P picture")
		}
	}
}

// Independent DES-EDE3-CBC / TLS P_SHA1 fixture: secret bytes 00..17,
// ASCII nonce, PKCS#7 padding, IV deadbeef02030405.
func TestMBIProofFixture(t *testing.T) {
	const vector = "HAAAAAEAAAADZgAABIAAAAgAAAAUAAAASAAAAN6tvu8CAwQFHdN/bPQbjuZN9OPKBxx9qqGXBxaZT3T4192xRKDtz3WRTnlHpfAa9ueHoGh7hspo/9w20tO3uo3bnehqpjoPML4Q5WdS9GWnVdOmXbNCe+9e174qUxV2VI7q4qU="
	secret := make([]byte, 24)
	for i := range secret {
		secret[i] = byte(i)
	}
	challenge := strings.Repeat("0123456789abcdef", 4)
	if !validProof(secret, challenge, vector) {
		t.Fatal("interoperable proof rejected")
	}
	for _, i := range []int{0, 28, 36, 120} {
		p, _ := base64.StdEncoding.DecodeString(vector)
		p[i] ^= 1
		if validProof(secret, challenge, base64.StdEncoding.EncodeToString(p)) {
			t.Fatalf("corrupted field at %d accepted", i)
		}
	}
}

func TestForwardReconciliationAndAliasBlocks(t *testing.T) {
	h, cfg := fixture(t)
	const lid, pn = "77@lid", "55@s.whatsapp.net"
	h.Upsert(lid, "Peer")
	alias := h.Contacts()[0].Email
	if err := h.Import(pn, "Peer", []bridge.HistoryEntry{{MessageID: "out", Outbound: true, Text: "sent", Timestamp: time.Now().Add(-59 * 24 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	h.Merge(lid, pn)
	c := h.Contacts()[0]
	n := dial(t, cfg.MSNPAddr)
	n.login(h, cfg)
	list := func(command, email string, mask int) {
		t.Helper()
		name, domain, _ := strings.Cut(email, "@")
		n.tx(command+" 5", []byte(fmt.Sprintf(`<ml><d n="%s"><c n="%s" l="%d" t="1"/></d></ml>`, domain, name, mask)))
		n.expect(command + " 5 OK")
	}
	online := func() {
		t.Helper()
		n.expect("NLN NLN 1:" + c.Email + " Peer " + capabilities + " " + emptyTile)
		if line, _ := n.rx(); !strings.HasPrefix(line, "UBX 1:"+c.Email+" ") {
			t.Fatal("wrong subscription recipient")
		}
	}
	barrier := func() { t.Helper(); n.tx("PNG"); n.expect("QNG 45") }
	list("ADL", c.Email, 2) // AL alone has no presence subscription
	n.tx("CHG 6 NLN 0:0 0")
	n.expect("CHG 6 NLN 0:0 0")
	n.rx() // challenge
	line, payload := n.rx()
	if !strings.HasPrefix(line, "ADL 0 ") || !bytes.Contains(payload, []byte(`l="1"`)) {
		t.Fatalf("did not restore only FL: %s %s", line, payload)
	}
	online()
	n.rx()                  // address book refresh
	list("ADL", c.Email, 1) // WLM has now actually installed its subscription
	online()
	list("RML", c.Email, 1)
	n.expect("FLN 1:" + c.Email + " 0:0")
	list("ADL", c.Email, 2) // no implicit re-add after explicit FL removal
	barrier()
	list("ADL", alias, 4)
	list("ADL", c.Email, 1) // canonical FL must not defeat the old alias's BL
	barrier()
	list("RML", alias, 4)
	online()
	list("ADL", alias, 4) // a new alias block must also retract active presence
	n.expect("FLN 1:" + c.Email + " 0:0")
	list("RML", c.Email, 4) // removing a different spelling is not an unblock
	barrier()

	// A new WhatsApp contact may arrive after CHG, before WLM has read
	// its AB entry. The subsequent real subscription gets another NLN.
	const late = "88@s.whatsapp.net"
	if err := h.Import(late, "Later", []bridge.HistoryEntry{{MessageID: "later", Outbound: true, Text: "sent", Timestamp: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	var email string
	for _, peer := range h.Contacts() {
		if peer.ID == late {
			email = peer.Email
		}
	}
	line, payload = n.rx()
	if !strings.HasPrefix(line, "ADL 0 ") || !bytes.Contains(payload, []byte(`l="1"`)) {
		t.Fatal("late contact did not receive forward-only roster update")
	}
	presence := "NLN NLN 1:" + email + " Later " + capabilities + " " + emptyTile
	n.expect(presence)
	n.rx() // UBX
	n.rx() // address book refresh
	list("ADL", email, 1)
	n.expect(presence)
}

func TestPostAddressBookReplay(t *testing.T) {
	h, cfg := fixture(t)
	for _, id := range []string{"1@s.whatsapp.net", "2@s.whatsapp.net"} {
		if err := h.Import(id, id, []bridge.HistoryEntry{{MessageID: id, Outbound: true, Text: "sent", Timestamp: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	peers := h.Contacts()
	n := dial(t, cfg.MSNPAddr)
	n.login(h, cfg)
	n.tx("CHG 5 NLN 0:0 0")
	n.tx("PNG")
	for {
		if line, _ := n.rx(); line == "QNG 45" {
			break
		}
	}

	handler := msnweb.New(h, cfg)
	ticket, _ := passport(t, h, cfg, "contacts.msn.com")
	readBook := func(operation, token string) int {
		const ab = "http://www.msn.com/webservices/AddressBook"
		path := "/abservice/abservice.asmx"
		if operation == "FindMembership" {
			path = "/abservice/sharingservice.asmx"
		}
		body := `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Header><ABAuthHeader xmlns="` + ab + `"><TicketToken>` + strings.ReplaceAll(token, "&", "&amp;") + `</TicketToken></ABAuthHeader></s:Header><s:Body><` + operation + ` xmlns="` + ab + `"/></s:Body></s:Envelope>`
		r := httptest.NewRequest("POST", cfg.WebURL+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:12345"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	if readBook("ABFindAll", "invalid") == 200 || readBook("FindMembership", ticket) != 200 {
		t.Fatal("wrong SOAP fixture status")
	}
	ping := func() { t.Helper(); n.tx("PNG"); n.expect("QNG 45") }
	ping()
	ping() // neither operation can schedule presence
	if readBook("ABFindAll", ticket) != 200 || readBook("ABFindContactsPaged", ticket) != 200 {
		t.Fatal("authenticated roster read failed")
	}
	// The first subsequent client command unsubscribes one peer. Apply the
	// removal before replay, coalescing the two HTTP reads into one burst.
	local, domain, _ := strings.Cut(peers[0].Email, "@")
	n.tx("RML 7", []byte(fmt.Sprintf(`<ml><d n="%s"><c n="%s" l="1" t="1"/></d></ml>`, domain, local)))
	n.expect("RML 7 OK")
	n.expect("FLN 1:" + peers[0].Email + " 0:0")
	online := func() {
		t.Helper()
		n.expect("NLN NLN 1:" + peers[1].Email + " " + display(peers[1]) + " " + capabilities + " " + emptyTile)
		if line, _ := n.rx(); !strings.HasPrefix(line, "UBX 1:"+peers[1].Email+" ") {
			t.Fatal("wrong replay target")
		}
	}
	online()
	ping()
	ping() // no timer/loop or subscription repair, even with the RML
	if readBook("ABFindContactsPaged", ticket) != 200 {
		t.Fatal("second roster refresh failed")
	}
	ping()
	online()
	ping()
}

func TestExpiredContactEmitsOffline(t *testing.T) {
	client, serverEnd := net.Pipe()
	defer client.Close()
	defer serverEnd.Close()
	c := bridge.Contact{ID: "42", Email: "peer@whatsmsn.invalid", Name: "Friend", LastOutbound: time.Now()}
	n := newSession(context.Background(), &server{}, &socket{Conn: serverEnd}, testEndpoint)
	defer n.cancel()
	n.lists[c.Email] = 3
	go func() {
		n.presence(c, false)
		// The Hub sends the contact again when our last message expires.
		c.LastOutbound = time.Now().Add(-60 * 24 * time.Hour)
		n.presence(c, false)
	}()
	p := &testClient{t, client, bufio.NewReader(client)}
	p.expect("NLN NLN 1:peer@whatsmsn.invalid Friend " + capabilities + " " + emptyTile)
	p.rx() // UBX for the online transition
	p.expect("FLN 1:peer@whatsmsn.invalid 0:0")
}
