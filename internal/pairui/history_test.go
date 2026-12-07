package pairui

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"whatsmsn/internal/bridge"
	"whatsmsn/internal/wa"
)

func TestPrivateHistorySearchReadAndImport(t *testing.T) {
	h, err := bridge.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	const peer = "100@s.whatsapp.net"
	h.Upsert(peer, "Friend <Local>")
	if err := h.Incoming(peer, "Friend <Local>", "strict-id", "before <script> & after", time.Now()); err != nil {
		t.Fatal(err)
	}
	email := h.Contacts()[0].Email
	p := New("127.0.0.1:12345", "secret", "self@local", "private-password", func() string { return "Connected" })
	var older, recent int
	p.EnableHistory(h, func(ctx context.Context, id string) error {
		older++
		if id != peer {
			t.Fatalf("wrong phone chat: %s", id)
		}
		return wa.ErrHistoryNoAnchor
	}, func(context.Context) error { recent++; return nil })
	req := func(method, path, origin string, form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, p.URL()+path, strings.NewReader(form.Encode()))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w
	}
	h.Upsert("200@s.whatsapp.net", "No messages yet")
	if w := req("GET", "history", "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Friend &lt;Local&gt;") || strings.Contains(w.Body.String(), "No messages yet") {
		t.Fatal("recent history must show chats with saved text, not the whole roster")
	}
	if w := req("GET", "history?q=frIEnd", "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Friend &lt;Local&gt;") || strings.Contains(w.Body.String(), "private-password") {
		t.Fatal("did not safely find the requested contact")
	}
	if w := req("GET", "history?peer="+url.QueryEscape(email), "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "before &lt;script&gt; &amp; after") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("private text history missing or incorrectly escaped")
	}
	if req("GET", "history?peer=absent", "", nil).Code != 404 || req("GET", "history?peer="+email+"&before=-1", "", nil).Code != 400 {
		t.Fatal("invalid conversation/page accepted")
	}
	action := url.Values{"action": {"older"}, "peer": {email}}
	if rp := req("GET", "history", "", nil).Header().Get("Referrer-Policy"); rp != "same-origin" {
		t.Fatalf("Referrer-Policy %q: browsers send Origin: null on POST under no-referrer, breaking every form", rp)
	}
	if req("POST", "history", "null", action).Code != 403 || older != 0 {
		t.Fatal("opaque-origin import permitted")
	}
	if req("POST", "history", "https://elsewhere.invalid", action).Code != 403 || older != 0 {
		t.Fatal("cross-site import permitted")
	}
	if w := req("POST", "history", "http://"+p.host, action); w.Code != 303 || older != 1 || !strings.Contains(w.Header().Get("Location"), "notice=no-anchor") {
		t.Fatal("missing actionable anchor information")
	}
	if w := req("POST", "history", "http://"+p.host, url.Values{"action": {"recent"}}); w.Code != 303 || recent != 1 || !strings.Contains(w.Header().Get("Location"), "notice=requested") {
		t.Fatal("explicit recent import not acknowledged")
	}
}

func TestConversationPagesUseLastMessageInEitherDirection(t *testing.T) {
	h, err := bridge.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	t0 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 27 {
		id := fmt.Sprintf("%d@s.whatsapp.net", i+1)
		body := "hello"
		if i == 26 {
			body = ""
		} // Most recent is an incoming media entry.
		if err := h.Import(id, fmt.Sprintf("Chat%02d", i), []bridge.HistoryEntry{{MessageID: "msg", Text: body, Outbound: i%2 == 1, Timestamp: t0.Add(time.Duration(i) * time.Minute)}}); err != nil {
			t.Fatal(err)
		}
	}
	p := New("127.0.0.1:12345", "secret", "self@local", "pass", func() string { return "Connected" })
	p.EnableHistory(h, nil, nil)
	page := func(path string, status int) string {
		t.Helper()
		r := httptest.NewRequest("GET", p.URL()+path, nil)
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("page status: %d", w.Code)
		}
		return w.Body.String()
	}
	first := page("history", 200)
	if strings.Index(first, ">Chat26<") < 0 || strings.Index(first, ">Chat25<") < strings.Index(first, ">Chat26<") || strings.Contains(first, ">Chat01<") || !strings.Contains(first, "history?offset=25") {
		t.Fatal("first page lost chronological order or overflowed")
	}
	next := page("history?offset=25", 200)
	if !strings.Contains(next, ">Chat01<") || !strings.Contains(next, ">Chat00<") || strings.Contains(next, ">Chat02<") || !strings.Contains(next, "history?offset=0") {
		t.Fatal("second page overlaps or skips a conversation")
	}
	page("history?offset=-25", 400)
	page("history?offset=9999999999999999", 400)
}
