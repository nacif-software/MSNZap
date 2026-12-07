package msnwire

import (
	"bytes"
	"encoding/xml"
	"image"
	"image/png"
	"net/url"
	"strings"
	"testing"
	"time"

	"whatsmsn/internal/bridge"
)

// WLM does not understand WhatsApp participants: two equally named rooms
// must remain different wire principals even when an author's name is shared.
func TestExistingGroupConversation(t *testing.T) {
	h, cfg := fixture(t)
	tr := transport{sent: make(chan sent, 2)}
	h.SetTransport(tr)
	const first = "120363000000001@g.us"
	const second = "120363000000002@g.us"
	if err := h.SetGroups(map[string]string{first: "Equipe", second: "Equipe"}); err != nil {
		t.Fatal(err)
	}
	rooms := h.Contacts()
	if len(rooms) != 2 || rooms[0].Name != "[Grupo] Equipe" || rooms[1].Name != rooms[0].Name || rooms[0].Email == rooms[1].Email {
		t.Fatal("rooms must have distinct identities and group labels")
	}
	n := dial(t, cfg.MSNPAddr)
	n.login(h, cfg)
	n.tx("CHG 5 NLN 0:0 0")
	n.tx("XFR 6 SB")
	var cookie string
	for cookie == "" {
		line, _ := n.rx()
		if strings.HasPrefix(line, "XFR 6 SB ") {
			cookie = strings.Fields(line)[5]
		}
	}
	b := dial(t, cfg.MSNPAddr)
	b.tx("USR 1 " + cfg.Email + ";" + testEndpoint + " " + cookie)
	b.expect("USR 1 OK " + cfg.Email + ";" + testEndpoint + " WhatsMSN")
	room := rooms[1]
	b.tx("CAL 2 " + room.Email)
	b.expect("CAL 2 RINGING " + strings.SplitN(cookie, ".", 2)[0])
	b.expect("JOI " + room.Email + " " + display(room) + " " + capabilities)
	b.tx("CAL 3 " + rooms[0].Email)
	b.expect("215 3")
	b.tx("MSG 4 A", []byte(textHeaders+"para o grupo"))
	b.expect("ACK 4")
	if got := <-tr.sent; got != (sent{room.ID, "para o grupo"}) {
		t.Fatalf("reply addressed to wrong principal: %+v", got)
	}
	if err := h.Incoming(room.ID, "", "test-group-in", "Alice: olá", time.Now()); err != nil {
		t.Fatal(err)
	}
	line, data := b.rx()
	if !strings.HasPrefix(line, "MSG "+room.Email+" ") || string(data) != textHeaders+"Alice: olá" {
		t.Fatal("participant text did not arrive in its group window")
	}
	if err := h.SetGroup(room.ID, "", false); err != nil {
		t.Fatal(err)
	}
	if err := h.Send(t.Context(), room.ID, "não entregar"); err == nil {
		t.Fatal("departed room still routable")
	}
	select {
	case <-tr.sent:
		t.Fatal("routed text to a departed room")
	default:
	}
}

func TestReadOnlyRoomPresencePictureAndRouting(t *testing.T) {
	h, cfg := fixture(t)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewGray(image.Rect(0, 0, 96, 96))); err != nil {
		t.Fatal(err)
	}
	tr := transport{sent: make(chan sent, 1), pic: picture.Bytes()}
	h.SetTransport(tr)
	const id = "120363000000003@g.us"
	if err := h.SetGroupState(id, bridge.GroupState{Subject: "Avisos", Writable: false}, true); err != nil {
		t.Fatal(err)
	}
	room := h.Contacts()[0]
	n := dial(t, cfg.MSNPAddr)
	n.login(h, cfg)
	n.tx("CHG 5 NLN 0:0 0")
	for {
		line, _ := n.rx()
		a := strings.Fields(line)
		if len(a) != 6 || a[0] != "NLN" || a[2] != "1:"+room.Email || a[5] == emptyTile {
			continue
		}
		name, err := url.QueryUnescape(a[3])
		if err != nil || a[1] != "NLN" || name != "[Grupo] Avisos (somente leitura)" {
			t.Fatal("readable room is not advertised online with its read-only label")
		}
		raw, err := url.QueryUnescape(a[5])
		if err != nil {
			t.Fatal(err)
		}
		var tile struct {
			XMLName xml.Name `xml:"msnobj"`
			Type    string   `xml:"Type,attr"`
			Creator string   `xml:"Creator,attr"`
			Digest  string   `xml:"SHA1D,attr"`
			Size    int      `xml:"Size,attr"`
		}
		if err := xml.Unmarshal([]byte(raw), &tile); err != nil || tile.Type != "3" || tile.Creator != room.Email || tile.Size != picture.Len() || tile.Digest != sha1b64(tr.pic) {
			t.Fatal("NLN does not advertise this room's transport picture")
		}
		break
	}
	openBoard := func() (*testClient, string) {
		t.Helper()
		n.tx("XFR 6 SB")
		for {
			line, _ := n.rx()
			parts := strings.Fields(line)
			if len(parts) < 6 || !strings.HasPrefix(line, "XFR 6 SB ") {
				continue
			}
			b := dial(t, cfg.MSNPAddr)
			b.tx("USR 1 " + cfg.Email + ";" + testEndpoint + " " + parts[5])
			b.expect("USR 1 OK " + cfg.Email + ";" + testEndpoint + " WhatsMSN")
			return b, strings.SplitN(parts[5], ".", 2)[0]
		}
	}
	b, boardID := openBoard()
	b.tx("CAL 2 " + room.Email)
	b.expect("CAL 2 RINGING " + boardID)
	b.expect("JOI " + room.Email + " " + display(room) + " " + capabilities)
	if err := h.Incoming(id, "", "read-only-in", "Alice: aviso", time.Now()); err != nil {
		t.Fatal(err)
	}
	if line, data := b.rx(); !strings.HasPrefix(line, "MSG "+room.Email+" ") || string(data) != textHeaders+"Alice: aviso" {
		t.Fatal("read-only room lost its incoming message")
	}
	b.tx("MSG 3 A", []byte(textHeaders+"não enviar"))
	b.expect("NAK 3")
	select {
	case <-tr.sent:
		t.Fatal("read-only send reached WhatsApp transport")
	default:
	}
	if err := h.SetGroup(id, "", false); err != nil {
		t.Fatal(err)
	}
	for {
		line, _ := n.rx()
		if line == "FLN 1:"+room.Email+" 0:0" {
			break
		}
	}
	reopened, _ := openBoard()
	reopened.tx("CAL 2 " + room.Email)
	reopened.expect("208 2")
}
