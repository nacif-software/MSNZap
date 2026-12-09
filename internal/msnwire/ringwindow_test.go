package msnwire

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"whatsmsn/internal/bridge"
)

// Backlog older than RingWindow must not pop a window at sign-in, but must
// still arrive once the user opens a conversation with that contact.
func TestOldBacklogWaitsForConversation(t *testing.T) {
	h, cfg := fixture(t)
	h.SetTransport(transport{make(chan sent, 1), nil})
	peerID := "5511@s.whatsapp.net"
	h.Import(peerID, "Ana", []bridge.HistoryEntry{{MessageID: "sent-earlier", Outbound: true, Text: "hello", Timestamp: time.Now().Add(-2 * time.Hour)}})
	h.Incoming(peerID, "Ana", "wa:old", "while you were away", time.Now().Add(-time.Hour))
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
	n.expect("NLN NLN 1:" + peer.Email + " Ana " + capabilities + " " + emptyTile)
	if line, body := n.rx(); !strings.HasPrefix(line, "UBX 1:"+peer.Email+" ") || !bytes.Contains(body, []byte("<Data>")) {
		t.Fatal("missing companion presence")
	}
	n.tx("QRY 8 "+productID, []byte(productResponse(strings.Fields(chl)[2])))
	n.expect("QRY 8") // a RNG here would mean the stale message opened a window
	n.tx("XFR 9 SB")
	line, _ := n.rx()
	x := strings.Fields(line)
	if len(x) < 6 || x[0] != "XFR" {
		t.Fatal("stale backlog rang at sign-in:", line)
	}
	if len(h.Pending()) != 1 {
		t.Fatal("stale message dropped instead of kept queued")
	}
	out := dial(t, cfg.MSNPAddr)
	out.tx("USR 1 " + cfg.Email + ";" + testEndpoint + " " + x[5])
	out.expect("USR 1 OK " + cfg.Email + ";" + testEndpoint + " WhatsMSN")
	out.tx("CAL 2 " + peer.Email)
	out.expect("CAL 2 RINGING " + strings.SplitN(x[5], ".", 2)[0])
	out.expect("JOI " + peer.Email + " Ana " + capabilities)
	if _, data := out.rx(); string(data) != textHeaders+"while you were away" {
		t.Fatalf("queued message not delivered into the opened chat: %q", data)
	}
}
