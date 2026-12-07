package bridge

import (
	"context"
	"testing"
)

// The regular Transport remains independently usable for contact photos.
type ownerPhotoTransport struct {
	delivery
	read func() []byte
}

func (t *ownerPhotoTransport) OwnPhoto(context.Context) ([]byte, error) { return t.read(), nil }

func TestOwnPhotoDoesNotRouteViaContactsOrReleaseStaleBytes(t *testing.T) {
	h := openTest(t, t.TempDir())
	plain := &delivery{}
	h.SetTransport(plain)
	if data, err := h.OwnPhoto(t.Context()); err == nil || data != nil || plain.id != "" {
		t.Fatal("fell back to contact routing without an owner-photo provider")
	}
	provider := &ownerPhotoTransport{read: func() []byte { return []byte("owner") }}
	h.SetTransport(provider)
	if data, err := h.OwnPhoto(t.Context()); err != nil || string(data) != "owner" || len(h.Contacts()) != 0 {
		t.Fatal("owner retrieval required or created a contact", err)
	}
	for _, change := range []func(){h.Reset, func() { h.SetTransport(plain) }} {
		provider.read = func() []byte { change(); return []byte("stale") }
		if data, err := h.OwnPhoto(t.Context()); err == nil || data != nil {
			t.Fatal("previous session's tile escaped a reset/transport switch")
		}
	}
}
