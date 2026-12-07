package msnwire

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"

	"whatsmsn/internal/bridge"
)

// A WhatsApp push name or group subject is arbitrary input from other users.
const hostileName = "A\x01B\x00C\xff\xfe<&\"'>￾￿\x1fé\tZ"
const cleanName = "ABC�<&\"'>é\tZ"

func decodeAll(t *testing.T, payload []byte) {
	t.Helper()
	d := xml.NewDecoder(bytes.NewReader(payload))
	for {
		if _, err := d.Token(); err == io.EOF {
			return
		} else if err != nil {
			t.Fatalf("not well-formed XML: %v\n%q", err, payload)
		}
	}
}

func TestForwardADLNameIsWellFormedXML(t *testing.T) {
	payload := forwardADL("abc@wa.invalid", hostileName)
	decodeAll(t, payload)
	var ml struct {
		D struct {
			N string `xml:"n,attr"`
			C struct {
				N string `xml:"n,attr"`
				F string `xml:"f,attr"`
			} `xml:"c"`
		} `xml:"d"`
	}
	if err := xml.Unmarshal(payload, &ml); err != nil {
		t.Fatal(err)
	}
	if ml.D.N != "wa.invalid" || ml.D.C.N != "abc" || ml.D.C.F != cleanName {
		t.Fatalf("decoded ADL = %+v, want f=%q", ml, cleanName)
	}
}

func TestPublicPresenceNameIsWellFormedXML(t *testing.T) {
	payload := publicPresence(hostileName, emptyTile)
	decodeAll(t, payload)
	var data struct {
		FriendlyName, PSM string
	}
	if err := xml.Unmarshal(payload, &data); err != nil {
		t.Fatal(err)
	}
	if data.FriendlyName != cleanName || data.PSM != "" {
		t.Fatalf("decoded UBX = %+v, want %q", data, cleanName)
	}
}

func TestDisplayNameDropsInvalidXMLCharacters(t *testing.T) {
	got := display(bridge.Contact{Email: "abc@wa.invalid", Name: hostileName})
	for _, bad := range []string{"%00", "%01", "%1F", "%FF", "%EF%BF%BE", "%EF%BF%BF"} {
		if strings.Contains(got, bad) {
			t.Fatalf("display name %q still carries %s", got, bad)
		}
	}
	if got := display(bridge.Contact{Email: "abc@wa.invalid", Name: "\x01\x02"}); got != "abc@wa.invalid" {
		t.Fatalf("empty sanitized name should fall back to the email, got %q", got)
	}
}
