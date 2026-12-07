package pairui

import (
	"bytes"
	"context"
	"image/png"
	"net/http/httptest"
	"strings"
	"testing"
)

type localRecovery struct {
	code              string
	started, finished int
}

func (s *localRecovery) Start(context.Context) error {
	s.started++
	s.code = "only-local-test-qr"
	return nil
}
func (s *localRecovery) Finish(context.Context) error { s.finished++; s.code = ""; return nil }
func (s *localRecovery) Snapshot() (string, string)   { return "Temporary test device", s.code }
func TestTemporaryRecoveryRequiresExplicitAction(t *testing.T) {
	p := New("127.0.0.1:54321", "local", "self", "pwd", func() string { return "connected" })
	s := &localRecovery{}
	p.EnableRecovery(context.Background(), s)
	call := func(method, path, origin, action string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, p.URL()+path, strings.NewReader("action="+action))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "recovery", "", "start"); w.Code != 200 || s.started != 0 || strings.Contains(w.Body.String(), "<img") {
		t.Fatal("visiting page must not start or show a QR")
	}
	if call("POST", "recovery", "https://foreign.invalid", "start").Code != 403 || s.started != 0 {
		t.Fatal("foreign origin linked a device")
	}
	origin := "http://" + p.host
	if call("POST", "recovery", origin, "start").Code != 303 || s.started != 1 {
		t.Fatal("same-origin pairing failed")
	}
	w := call("GET", "recovery", "", "")
	if !strings.Contains(w.Body.String(), "recovery.png") || strings.Contains(w.Body.String(), s.code) {
		t.Fatal("missing QR image or leaked raw code")
	}
	pic := call("GET", "recovery.png", "", "")
	if _, err := png.Decode(bytes.NewReader(pic.Body.Bytes())); err != nil || pic.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("not a private QR image")
	}
	if call("POST", "recovery", origin, "finish").Code != 303 || s.finished != 1 || call("GET", "recovery.png", "", "").Code != 404 {
		t.Fatal("stale recovery QR after temporary-device removal")
	}
}
