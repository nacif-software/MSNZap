package pairui

import (
	"context"
	_ "embed"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"whatsmsn/internal/bridge"
	"whatsmsn/internal/wa"
	"whatsmsn/internal/wlmhistory"
)

type archive struct {
	h      *bridge.Hub
	older  func(context.Context, string) error
	recent func(context.Context) error
}

// EnableHistory configures the private viewer before the local HTTP server starts.
func (p *Page) EnableHistory(h *bridge.Hub, older func(context.Context, string) error, recent func(context.Context) error) {
	p.history = &archive{h, older, recent}
}

//go:embed history.html
var historyHTML string
var historyView = template.Must(template.New("history").Parse(historyHTML))

func (a *archive) serve(w http.ResponseWriter, r *http.Request) {
	var view struct {
		Peer          bridge.Contact
		Entries       []bridge.HistoryEntry
		Matches       []bridge.Contact
		Recent        []bridge.Contact
		Query, Notice string
		Before        int64
		More          bool
		Prev, Next    int
		HasPrev       bool
	}
	q := r.URL.Query()
	if r.Method == http.MethodPost {
		if r.Header.Get("Origin") != "http://"+r.Host {
			http.Error(w, "Wrong origin", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2048)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid request", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		var err error
		target := url.Values{}
		exported := false
		switch r.PostForm.Get("action") {
		case "recent":
			err = a.recent(ctx)
		case "older":
			peer, ok := a.h.ByEmail(r.PostForm.Get("peer"))
			if !ok {
				http.NotFound(w, r)
				return
			}
			target.Set("peer", peer.Email)
			err = a.older(ctx, peer.ID)
		case "export":
			var id string
			if email := r.PostForm.Get("peer"); email != "" {
				peer, ok := a.h.ByEmail(email)
				if !ok {
					http.NotFound(w, r)
					return
				}
				id = peer.ID
				target.Set("peer", peer.Email)
			}
			_, err = wlmhistory.Export(a.h, id)
			exported = err == nil
		default:
			http.Error(w, "Unknown request", 400)
			return
		}
		notice := "requested"
		switch {
		case exported:
			notice = "exported"
		case errors.Is(err, wlmhistory.ErrRunning):
			notice = "exit-messenger"
		case errors.Is(err, wlmhistory.ErrDisabled):
			notice = "enable-history"
		case errors.Is(err, wlmhistory.ErrUnsupported):
			notice = "windows-only"
		case r.PostForm.Get("action") == "export" && err != nil:
			notice = "export-failed"
		case errors.Is(err, wa.ErrHistoryNoAnchor):
			notice = "no-anchor"
		case errors.Is(err, wa.ErrHistoryThrottled):
			notice = "recent-request"
		case errors.Is(err, wa.ErrHistoryNotConnected):
			notice = "disconnected"
		case err != nil:
			notice = "unavailable"
		}
		target.Set("notice", notice)
		http.Redirect(w, r, "history?"+target.Encode(), http.StatusSeeOther)
		return
	}
	switch q.Get("notice") {
	case "exported":
		view.Notice = "Saved history is up to date. Reopen Messenger and choose View message history in the conversation."
	case "exit-messenger":
		view.Notice = "Messenger is still running. Choose Exit from its notification-area icon, then update its history files."
	case "enable-history":
		view.Notice = "Turn on automatic conversation history for your WhatsMessenger account in Messenger’s Messages options, then exit Messenger."
	case "windows-only":
		view.Notice = "Native Messenger history is available only on Windows. You can still read the saved messages here."
	case "export-failed":
		view.Notice = "Messenger history could not be updated. Your saved WhatsMessenger history is still available here."
	case "requested":
		view.Notice = "Request sent to your phone. Refresh in a moment to see what WhatsApp returned."
	case "no-anchor":
		view.Notice = "WhatsApp needs a known message from this chat. Use Import recent chats from phone first."
	case "recent-request":
		view.Notice = "A request was sent recently. Give the phone time to sync before requesting more."
	case "disconnected":
		view.Notice = "WhatsApp is disconnected. Reconnect your linked device before importing."
	case "unavailable":
		view.Notice = "WhatsApp could not confirm this request. Existing history has not been changed."
	}
	if email := q.Get("peer"); email != "" {
		peer, ok := a.h.ByEmail(email)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if q.Get("photo") == "1" {
			pic, err := a.h.Photo(r.Context(), peer.ID)
			switch {
			case err != nil:
				http.Error(w, "Could not fetch the WhatsApp profile picture. Try again later.", http.StatusBadGateway)
			case len(pic) == 0:
				http.Error(w, "WhatsApp has no profile picture visible to your account for this contact.", http.StatusNotFound)
			default:
				a.h.ProfileViewed(peer.ID, pic)
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(pic)
			}
			return
		}
		view.Peer = peer
		var before int64
		var err error
		if v := q.Get("before"); v != "" {
			before, err = strconv.ParseInt(v, 10, 64)
			if err != nil || before <= 0 {
				http.Error(w, "Invalid page", 400)
				return
			}
		}
		view.Entries, err = a.h.History(peer.ID, before, 51)
		if err != nil {
			http.Error(w, "History unavailable", 500)
			return
		}
		if len(view.Entries) > 50 {
			view.Entries = view.Entries[:50]
			view.Before = view.Entries[49].Cursor
		}
		slices.Reverse(view.Entries)
	} else if needle := strings.TrimSpace(q.Get("q")); needle != "" {
		if len(needle) > 512 {
			http.Error(w, "Search too long", 400)
			return
		}
		view.Query = needle
		needle = strings.ToLower(needle)
		for _, c := range a.h.Contacts() {
			if strings.Contains(strings.ToLower(c.Name), needle) {
				if len(view.Matches) == 50 {
					view.More = true
					break
				}
				view.Matches = append(view.Matches, c)
			}
		}
	} else {
		const pageSize = 25
		offset := 0
		if raw := q.Get("offset"); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 32)
			if err != nil || n < 0 || n%pageSize != 0 {
				http.Error(w, "Invalid conversation page", http.StatusBadRequest)
				return
			}
			offset = int(n)
		}
		var err error
		view.Recent, err = a.h.ConversationPage(offset, pageSize+1)
		if err != nil {
			http.Error(w, "History unavailable", 500)
			return
		}
		if len(view.Recent) > pageSize {
			view.Recent = view.Recent[:pageSize]
			view.Next = offset + pageSize
		}
		view.HasPrev, view.Prev = offset > 0, offset-pageSize
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = historyView.Execute(w, view)
}
