// Package pairui serves the per-launch, loopback-only pairing window. No third-party
// service ever receives the WhatsApp pairing code or Messenger credentials.
package pairui

import (
	"crypto/subtle"
	"embed"
	"html/template"
	"net/http"
	"sync"

	qrcode "github.com/skip2/go-qrcode"
	"whatsmsn/internal/bridge"
)

type Page struct {
	host, path, email, pass string
	status                  func() string
	mu                      sync.RWMutex
	qr                      []byte
	history                 *archive
	recovery                *recoveryPage
}

func New(host, secret, email, password string, status func() string) *Page {
	return &Page{host: host, path: "/link/" + secret + "/", email: email, pass: password, status: status}
}
func (p *Page) URL() string { return "http://" + p.host + p.path }
func (p *Page) SetQR(code string) {
	var png []byte
	if code != "" {
		png, _ = qrcode.Encode(code, qrcode.Medium, 320)
	}
	p.mu.Lock()
	p.qr = png
	p.mu.Unlock()
}

//go:embed page.html logo-mark.svg
var pairingFiles embed.FS

var screen = template.Must(template.ParseFS(pairingFiles, "page.html", "logo-mark.svg"))

func (p *Page) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// same-origin, not no-referrer: with no-referrer, browsers send "Origin: null" on
	// form POSTs, which the origin check below would reject.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Host != p.host || (r.Method != "GET" && r.Method != "POST") {
		http.NotFound(w, r)
		return
	}
	match := func(s string) bool { return subtle.ConstantTimeCompare([]byte(r.URL.Path), []byte(s)) == 1 }
	if p.history != nil && match(p.path+"history") {
		p.history.serve(w, r)
		return
	}
	if p.recovery != nil && (match(p.path+"recovery") || match(p.path+"recovery.png")) {
		p.recovery.serve(w, r, match(p.path+"recovery.png"))
		return
	}
	if r.Method != "GET" {
		http.NotFound(w, r)
		return
	}
	p.mu.RLock()
	png := p.qr
	p.mu.RUnlock()
	switch {
	case p.history != nil && match(p.path+"self-photo.png"):
		pic, err := p.history.h.OwnPhoto(r.Context())
		if err != nil {
			http.Error(w, "WhatsApp profile photo unavailable", http.StatusServiceUnavailable)
			return
		}
		if len(pic) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pic)
	case match(p.path+"qr.png") && len(png) > 0:
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	case match(p.path):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = screen.Execute(w, struct {
			Status, Email, Password string
			HasQR, HasHistory       bool
			ActivityDays            int
		}{p.status(), p.email, p.pass, len(png) > 0, p.history != nil, bridge.ActivityDays})
	default:
		http.NotFound(w, r)
	}
}
