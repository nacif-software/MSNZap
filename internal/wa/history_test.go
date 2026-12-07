package wa

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"google.golang.org/protobuf/proto"
)

func TestFreshPairHistoryWindowDoesNotReRegisterPairedDevice(t *testing.T) {
	c, _, _ := openTest(t)
	reg := c.wa.GetClientPayload().GetDevicePairingData()
	var props waCompanionReg.DeviceProps
	if err := proto.Unmarshal(reg.GetDeviceProps(), &props); err != nil {
		t.Fatal(err)
	}
	if !props.GetRequireFullSync() || props.GetHistorySyncConfig().GetFullSyncDaysLimit() != 60 || props.GetHistorySyncConfig().GetRecentSyncDaysLimit() != 60 {
		t.Fatal("registration did not request the 60-day window")
	}
	saveTestDevice(t, c)
	login := c.wa.GetClientPayload()
	if login.GetDevicePairingData() != nil || login.GetUsername() != c.wa.Store.GetJID().UserInt() {
		t.Fatal("history window changed paired-device login")
	}
}

// Simulate only the WA network ACK; the real OIM replay guard, transcript,
// canonicalization and from-me message paths all run against SQLite.
type acknowledgingTransport struct {
	*Client
	ack   whatsmeow.SendResponse
	sends int
}

func (t *acknowledgingTransport) Send(_ context.Context, id, text string) error {
	t.sends++
	return t.confirmedSend(id, text, t.ack)
}

func TestOfflineSendAndEchoShareWhatsAppIdentity(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	id := "123@s.whatsapp.net"
	h.Upsert(id, "Peer")
	stamp := time.Now().Truncate(time.Second)
	tr := &acknowledgingTransport{Client: c, ack: whatsmeow.SendResponse{ID: "real-wa-id", Timestamp: stamp}}
	h.SetTransport(tr)
	ref := [32]byte{1, 2, 3}
	for range 2 {
		if err := h.SendOnce(t.Context(), id, "offline reply", ref, stamp.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	e := event(id, tr.ack.ID, "offline reply", stamp)
	e.Info.IsFromMe = true
	e.Info.Sender = c.wa.Store.GetJID()
	c.handle(t.Context(), e)
	rows, err := h.History(id, 0, 10)
	if err != nil || tr.sends != 1 || len(rows) != 1 || rows[0].MessageID != "real-wa-id" || !rows[0].Timestamp.Equal(stamp) || !rows[0].Outbound || rows[0].Text != "offline reply" || len(h.Pending()) != 0 {
		t.Fatalf("WA sends=%d, history=%+v, pending=%+v, err=%v", tr.sends, rows, h.Pending(), err)
	}
	if p := h.Contacts()[0]; !p.LastOutbound.Equal(stamp) || !p.Online(stamp) {
		t.Fatal(p)
	}
}

func TestBackfillRateLimitsAcrossChats(t *testing.T) {
	var r requestLimits
	now := time.Unix(1800000000, 0)
	if err := r.take(now, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.take(now, "other"); !errors.Is(err, ErrHistoryThrottled) {
		t.Fatal("rapid cross-chat wakeup", err)
	}
	if err := r.take(now.Add(16*time.Second), "other"); err != nil {
		t.Fatal(err)
	}
	if err := r.take(now.Add(35*time.Second), "other"); !errors.Is(err, ErrHistoryThrottled) {
		t.Fatal("repeat request for same window", err)
	}
	if err := r.take(now.Add(time.Minute), ""); !errors.Is(err, ErrHistoryThrottled) {
		t.Fatal("repeated global sync", err)
	}
	if err := r.take(now.Add(5*time.Minute), ""); err != nil {
		t.Fatal(err)
	}
}
