package bridge

import (
	"testing"
	"time"
)

func TestPendingCarriesWhatsAppTimestamp(t *testing.T) {
	h := openTest(t, t.TempDir())
	const room, person = "9@g.us", "31@lid"
	if err := h.SetGroups(map[string]string{room: "Room"}); err != nil {
		t.Fatal(err)
	}
	direct := time.UnixMilli(time.Now().Add(-2 * time.Hour).UnixMilli())
	group := time.UnixMilli(time.Now().Add(-time.Minute).UnixMilli())
	if err := h.Incoming("5511@s.whatsapp.net", "Ana", "d1", "old direct", direct); err != nil {
		t.Fatal(err)
	}
	if err := h.Incoming(room, "", GroupMessageID(person, "g1"), "U: fresh group", group); err != nil {
		t.Fatal(err)
	}
	q := h.Pending()
	if len(q) != 2 || !q[0].Sent.Equal(direct) || !q[1].Sent.Equal(group) {
		t.Fatalf("queued messages lost their WhatsApp timestamps: %+v", q)
	}
}
