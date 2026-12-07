package pairui

import (
	"bytes"
	"image/png"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPairingCodeIsPrivateAndExpires(t *testing.T) {
	p := New("127.0.0.1:9999", "nonpublic", "me@local.invalid", "<pass>", func() string { return "linking" })
	p.SetQR("device-link-fixture-not-an-account")
	get := func(path, host string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", p.URL()+path, nil)
		r.Host = host
		p.ServeHTTP(w, r)
		return w
	}
	const host = "127.0.0.1:9999"
	qr := get("qr.png", host)
	im, err := png.Decode(bytes.NewReader(qr.Body.Bytes()))
	if err != nil || im.Bounds().Dx() < 128 {
		t.Fatalf("invalid QR PNG: %v", err)
	}
	page := get("", host)
	if !strings.Contains(page.Body.String(), "Link your phone") || !strings.Contains(page.Body.String(), "&lt;pass&gt;") || strings.Contains(page.Body.String(), "device-link-fixture") || page.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("pairing page exposed raw data or omitted pairing instructions")
	}
	if get("", "foreign.example").Code != 404 {
		t.Fatal("foreign Host exposed credentials")
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest("GET", "http://"+host+"/", nil))
	if w.Code != 404 {
		t.Fatal("unguessable path not required")
	}
	p.SetQR("")
	if get("qr.png", host).Code != 404 || strings.Contains(get("", host).Body.String(), "Link your phone") {
		t.Fatal("expired QR still served")
	}
}
