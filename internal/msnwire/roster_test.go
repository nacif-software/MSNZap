package msnwire

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"whatsmsn/internal/bridge"
)

func TestOfflineIncomingRotatesFullNativeRoster(t *testing.T) {
	h, cfg := fixture(t)
	// One database transaction seeds the capacity boundary. Keep all but
	// the boundary room unverified to avoid fetching unrelated pictures.
	rooms := make(map[string]string, bridge.MessengerRosterLimit)
	for i := 0; i < bridge.MessengerRosterLimit-1; i++ {
		rooms[fmt.Sprintf("%d@g.us", i+1)] = "A"
	}
	const boundary = "900000@g.us"
	rooms[boundary] = "Z"
	if err := h.SetGroups(rooms); err != nil {
		t.Fatal(err)
	}
	if err := h.InvalidateGroupWrites(); err != nil {
		t.Fatal(err)
	}
	if err := h.SetGroup(boundary, "Z", true); err != nil {
		t.Fatal(err)
	}
	const direct = "900001@s.whatsapp.net"
	h.Upsert(direct, "Zelda")
	visible, excluded, err := h.MessengerBook()
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != bridge.MessengerRosterLimit || visible[len(visible)-1].ID != boundary || len(excluded) != 1 || excluded[0].ID != direct {
		t.Fatal("fixture did not fill the native roster to its boundary")
	}
	old, promoted := visible[len(visible)-1], excluded[0]
	local := func(email string) string { part, _, _ := strings.Cut(email, "@"); return part }
	_, domain, _ := strings.Cut(old.Email, "@")
	var list strings.Builder
	fmt.Fprintf(&list, `<ml><d n="%s">`, domain)
	for _, c := range visible {
		fmt.Fprintf(&list, `<c n="%s" l="3" t="1"/>`, local(c.Email))
	}
	// Include a stale cached FL bit for the overflow entry. NS must remove
	// only that bit, and not confuse its own RML with a user unsubscribe.
	fmt.Fprintf(&list, `<c n="%s" l="3" t="1"/></d></ml>`, local(promoted.Email))
	n := dial(t, cfg.MSNPAddr)
	n.login(h, cfg)
	n.tx("ADL 5", []byte(list.String()))
	n.expect("ADL 5 OK")
	n.tx("CHG 6 NLN 0:0 0")
	n.tx("PNG")
	delta := func(body []byte, c bridge.Contact) bool {
		return strings.Contains(string(body), `n="`+local(c.Email)+`" l="1"`)
	}
	var repaired, announced bool
	for {
		line, body := n.rx()
		if line == "QNG 45" {
			break
		}
		switch {
		case strings.HasPrefix(line, "RML 0 "):
			if !delta(body, promoted) {
				t.Fatal("removed an in-window subscription at login")
			}
			repaired = true
		case strings.HasPrefix(line, "NLN "):
			if !strings.HasPrefix(line, "NLN NLN 1:"+old.Email+" ") {
				t.Fatal("announced an offline or overflow contact")
			}
			announced = true
		case strings.HasPrefix(line, "ADL 0 "):
			t.Fatal("published additional forward subscriptions for a full client")
		}
	}
	if !repaired || !announced {
		t.Fatal("initial roster did not repair overflow and retain room presence")
	}
	if err := h.Incoming(direct, "Zelda", "incoming", "hello", time.Now()); err != nil {
		t.Fatal(err)
	}
	var offline, removed, added bool
	refreshes := 0
receiving:
	for {
		line, body := n.rx()
		switch {
		case line == "FLN 1:"+old.Email+" 0:0":
			offline = true
		case strings.HasPrefix(line, "RML 0 "):
			if !delta(body, old) {
				t.Fatal("evicted the wrong boundary contact")
			}
			removed = true
		case strings.HasPrefix(line, "ADL 0 "):
			if !removed || !delta(body, promoted) || !strings.Contains(string(body), `f="Zelda"`) {
				t.Fatal("promotion changed the name, principal, or exceeded capacity")
			}
			added = true
		case strings.HasPrefix(line, "NLN "):
			t.Fatal("incoming-only promotion must not set online presence")
		case strings.HasPrefix(line, "NOT "):
			refreshes++
		case strings.HasPrefix(line, "RNG "):
			if strings.Fields(line)[5] != promoted.Email || !offline || !removed || !added || refreshes != 1 {
				t.Fatal("slot rotation or message delivery targeted the wrong native roster")
			}
			break receiving
		}
	}
	// An outbound group message imported from linked-device history changes
	// neither room membership nor presence. It must still promote the room.
	if err := h.Import(old.ID, "", []bridge.HistoryEntry{{MessageID: "linked-out", Timestamp: time.Now(), Outbound: true, Text: "linked"}}); err != nil {
		t.Fatal(err)
	}
	removed, added, announced = false, false, false
	for {
		line, body := n.rx()
		switch {
		case strings.HasPrefix(line, "RML 0 "):
			removed = delta(body, visible[len(visible)-2])
		case strings.HasPrefix(line, "ADL 0 "):
			added = removed && delta(body, old)
		case strings.HasPrefix(line, "NLN "):
			announced = strings.HasPrefix(line, "NLN NLN 1:"+old.Email+" ")
		case strings.HasPrefix(line, "NOT "):
			if !added || !announced {
				t.Fatal("history-only outbound activity did not restore the verified room")
			}
			return
		case strings.HasPrefix(line, "RNG "):
			t.Fatal("history import rang a conversation")
		}
	}
}
