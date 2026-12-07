// Package pairui serves the per-launch, loopback-only pairing window. No third-party
// service ever receives the WhatsApp pairing code or Messenger credentials.
package pairui

import (
	"crypto/subtle"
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

var screen = template.Must(template.New("link").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta http-equiv="refresh" content="8"><title>WhatsMessenger · Link Messenger</title><style>body{font:16px/1.55 system-ui,sans-serif;background:#f2f6fa;color:#162331;margin:0}main{box-sizing:border-box;max-width:36rem;margin:4vh auto;padding:2rem;background:white;border:1px solid #ced9e3;border-radius:1rem}h1{font-size:1.6rem;margin:0}h2{font-size:1.15rem}small{color:#536679}code{user-select:all;overflow-wrap:anywhere}img{width:min(100%, 320px);height:auto;display:block;margin:auto}dt{color:#536679}dd{margin:0 0 .5em}footer{margin-top:1.5rem}</style></head><body><main><h1>WhatsMessenger</h1><p>WhatsApp: <strong>{{.Status}}</strong></p>{{if .HasQR}}<h2>Link your phone</h2><p>In WhatsApp, open <b>Linked devices → Link a device</b> and scan this code.</p><img width="320" height="320" src="qr.png" alt="WhatsApp device linking QR code">{{end}}<h2>Sign in to Messenger 2009</h2><p>Use these local credentials in the configured Messenger client. Do not use your Microsoft or WhatsApp password.</p><dl><dt>Messenger ID</dt><dd><code>{{.Email}}</code></dd><dt>Local password</dt><dd><code>{{.Password}}</code></dd></dl>{{if .HasHistory}}<p><a href="history">Browse conversation history</a></p>{{end}}<footer><small>Keep WhatsMessenger running while using Messenger. “Online” means you messaged the contact in the last {{.ActivityDays}} days.</small></footer></main></body></html>`))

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
