package msnweb

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"testing"
	"time"

	"whatsmsn/internal/bridge"
)

func TestTicketLifetimeAndScope(t *testing.T) {
	issued := time.Unix(1760000000, 0)
	cfg := bridge.Config{Email: "me@whatsmsn.invalid", Ticket: "root for local installation"}
	other := cfg
	other.Ticket = "another installation"
	account := cfg
	account.Email = "someone@whatsmsn.invalid"
	for _, aud := range []string{clearAudience, "contacts.msn.com", "storage.msn.com", "messengersecure.live.com"} {
		token := ticket(cfg, aud, issued)
		if !validTicket(cfg, aud, token, issued.Add(ticketLifetime-time.Nanosecond)) {
			t.Fatalf("%s ticket rejected before expiry", aud)
		}
		if validTicket(cfg, aud, token, issued.Add(ticketLifetime)) || validTicket(cfg, aud, token, issued.Add(-time.Second)) {
			t.Fatalf("%s lifetime not enforced", aud)
		}
		if validTicket(cfg, "unrelated", token, issued) || validTicket(account, aud, token, issued) || validTicket(other, aud, token, issued) {
			t.Fatalf("%s credential accepted outside issuing scope", aud)
		}
		// Change just the timestamp to try to extend an already expired token.
		payload, err := base64.RawURLEncoding.DecodeString(token[2 : len(token)-3])
		if err != nil {
			t.Fatal(err)
		}
		binary.BigEndian.PutUint64(payload[:8], uint64(issued.Add(ticketLifetime).Unix()))
		forged := "t=" + base64.RawURLEncoding.EncodeToString(payload) + "&p="
		if validTicket(cfg, aud, forged, issued.Add(ticketLifetime)) {
			t.Fatal("unsigned lifetime extension allowed")
		}
	}
	clear := ticket(cfg, clearAudience, issued)
	proof, ok := OpenClearTicket(cfg, clear, issued.Add(time.Hour))
	if !ok {
		t.Fatal("cached clear ticket rejected")
	}
	renewal := ticket(cfg, clearAudience, issued.Add(time.Hour))
	fresh, ok := OpenClearTicket(cfg, renewal, issued.Add(time.Hour))
	if !ok || bytes.Equal(proof, fresh) {
		t.Fatal("clear proof not bound to the presented ticket")
	}
	if k, ok := OpenClearTicket(cfg, clear, issued.Add(ticketLifetime)); ok || k != nil {
		t.Fatal("expired credential still yields proof")
	}
}
