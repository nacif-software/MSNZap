package pairui

import (
	"context"
	"html/template"
	"net/http"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

type recoverySession interface {
	Start(context.Context) error
	Snapshot() (string, string)
	Finish(context.Context) error
}
type recoveryPage struct {
	ctx     context.Context
	session recoverySession
}

// EnableRecovery must be called before serving. Only a same-origin POST starts pairing.
func (p *Page) EnableRecovery(ctx context.Context, s recoverySession) {
	p.recovery = &recoveryPage{ctx, s}
}

var recoveryScreen = template.Must(template.New("recovery").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta http-equiv="refresh" content="6"><title>WhatsMessenger · Temporary history recovery</title><style>body{font:16px/1.5 system-ui,sans-serif;background:#f2f6fa;color:#162331;margin:0}main{max-width:36rem;margin:3vh auto;padding:1.5rem;background:white;border:1px solid #ced9e3;border-radius:1rem}h1{font-size:1.5rem}button{font:inherit;padding:.4em .7em}img{width:min(100%,320px);height:auto;display:block}form{margin:.7rem 0}</style></head><body><main><a href="history">Conversation history</a><h1>Recover recent WhatsApp chats</h1><p role="status"><strong>{{.State}}</strong></p>{{if .Notice}}<p>{{.Notice}}</p>{{end}}<p>This temporary linked device imports the history your phone offers. Your usual WhatsMessenger device stays linked and continues handling messages.</p>{{if .QR}}<p>On the <b>same WhatsApp account</b>, open <b>Linked devices → Link a device</b> and scan below. Do not share this code.</p><img src="recovery.png" width="320" height="320" alt="Temporary WhatsApp history recovery QR">{{else}}<form method="post" action="recovery"><button name="action" value="start">Start temporary recovery</button></form>{{end}}<form method="post" action="recovery"><button name="action" value="finish">Finish and remove temporary device</button></form><small>Leave the phone connected during import. This page refreshes automatically. If removal cannot be confirmed, remove only the temporary recovery device in WhatsApp’s Linked devices list.</small></main></body></html>`))

func (p *recoveryPage) serve(w http.ResponseWriter, r *http.Request, image bool) {
	if image {
		if r.Method != "GET" {
			http.NotFound(w, r)
			return
		}
		_, code := p.session.Snapshot()
		if code == "" {
			http.NotFound(w, r)
			return
		}
		data, err := qrcode.Encode(code, qrcode.Medium, 320)
		if err != nil {
			http.Error(w, "QR unavailable", 500)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
		return
	}
	if r.Method == "POST" {
		if r.Header.Get("Origin") != "http://"+r.Host {
			http.Error(w, "Wrong origin", 403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid request", 400)
			return
		}
		var err error
		switch r.PostForm.Get("action") {
		case "start":
			err = p.session.Start(p.ctx)
		case "finish":
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			defer cancel()
			err = p.session.Finish(ctx)
		default:
			http.Error(w, "Invalid action", 400)
			return
		}
		next := "recovery"
		if err != nil {
			next += "?notice=failed"
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	state, code := p.session.Snapshot()
	notice := ""
	if r.URL.Query().Get("notice") == "failed" {
		notice = "The action was not confirmed. Check the recovery status above. Your usual linked device has not been removed."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = recoveryScreen.Execute(w, struct {
		State, Notice string
		QR            bool
	}{state, notice, code != ""})
}
