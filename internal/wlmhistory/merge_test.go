package wlmhistory

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"whatsmsn/internal/bridge"
)

func TestMixedHistoryIsChronologicalWithoutRewritingNativeContent(t *testing.T) {
	const join = `<Join DateTime="2025-01-02T10:00:00Z" SessionID="7"><User FriendlyName="Existing"/></Join>`
	const native = `<Message DateTime="2025-01-02T10:00:00.000Z" SessionID="7" Extra="keep"><From><User FriendlyName="Peer"/></From><To><User FriendlyName="Me"/></To><Text Style="color:red">same</Text></Message>`
	old := []byte(`<?xml version="1.0"?><Log FirstSessionID="3" LastSessionID="7"><!--preserve-->` + join + native + `</Log>`)
	ts := time.Date(2025, 1, 2, 10, 0, 0, 0, time.UTC)
	c := bridge.Contact{Name: "Peer", Email: "peer@example.test"}
	entries := []bridge.HistoryEntry{
		{MessageID: "later", Text: "later\n<&", Outbound: true, Timestamp: ts.Add(time.Hour)},
		{MessageID: "existing", Text: "same", Timestamp: ts},
		{MessageID: "another", Text: "same", Timestamp: ts},
		{MessageID: "before", Text: "earlier", Timestamp: ts.Add(-time.Hour)},
	}
	out, n, e := merge(old, c, entries)
	if e != nil || n != 3 {
		t.Fatalf("merge: %d %v", n, e)
	}
	if !bytes.Contains(out, []byte(join+native)) || !bytes.Contains(out, []byte("<!--preserve-->")) {
		t.Fatal("native record or comment changed")
	}
	var log struct {
		Messages []message `xml:"Message"`
	}
	if e = xml.Unmarshal(out, &log); e != nil {
		t.Fatal(e)
	}
	if len(log.Messages) != 4 || log.Messages[0].Text.Text != "earlier" || log.Messages[3].Text.Text != "later\n<&" || log.Messages[3].From.User.Name != localName || log.Messages[0].From.User.Name != "Peer" {
		t.Fatal("incorrect chronology, escaping or direction")
	}
	for _, m := range log.Messages {
		if m.Session != 7 {
			t.Fatal("lost native session association")
		}
	}
	again, added, e := merge(out, c, entries)
	if e != nil || added != 0 || again != nil {
		t.Fatalf("duplicate import: %d %v", added, e)
	}
}

func TestNativeUTF16EmptyLog(t *testing.T) {
	u := utf16.Encode([]rune(`<?xml version="1.0" encoding="utf-16"?><Log FirstSessionID="1" LastSessionID="0"/>`))
	old := make([]byte, 2+len(u)*2)
	binary.LittleEndian.PutUint16(old, 0xfeff)
	for i, v := range u {
		binary.LittleEndian.PutUint16(old[2+i*2:], v)
	}
	rows := []bridge.HistoryEntry{{MessageID: "1", Text: "weekend ☀", Timestamp: time.Unix(12345, 0)}}
	out, added, e := merge(old, bridge.Contact{Name: "P"}, rows)
	if e != nil || added != 1 {
		t.Fatalf("merge: %d %v", added, e)
	}
	if !bytes.HasPrefix(out, []byte{0xff, 0xfe}) {
		t.Fatal("changed file encoding")
	}
	raw, _, e := unpack(out)
	if e != nil || !strings.Contains(string(raw), `LastSessionID="1"`) || !strings.Contains(string(raw), `</Message></Log>`) {
		t.Fatalf("unusable empty log: %v", e)
	}
	if _, added, e := merge(out, bridge.Contact{Name: "P"}, rows); e != nil || added != 0 {
		t.Fatalf("idempotency: %d %v", added, e)
	}
}

func TestUnexpectedNativeFileIsNotOverwritten(t *testing.T) {
	rows := []bridge.HistoryEntry{{MessageID: "1", Text: "hi", Timestamp: time.Now()}}
	for _, s := range []string{`<UserData/>`, `<Log FirstSessionID="1" LastSessionID="1"><Message>`, `<Log FirstSessionID="1" LastSessionID="z"/>`} {
		if out, _, e := merge([]byte(s), bridge.Contact{}, rows); e == nil || out != nil {
			t.Fatal("replaced incompatible file")
		}
	}
	if passportID("me@whatsmsn.invalid") != 3650592240 || passportID("A@A.COM") != 4092527251 {
		t.Fatal("not WLM's Passport hash")
	}
	if _, e := filename(`..\other@wa.invalid`); e == nil {
		t.Fatal("accepted unsafe alias")
	}
}
