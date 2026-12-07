package wa

import (
	"slices"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"whatsmsn/internal/bridge"
)

func TestUnrenderableMediaBecomesPlaceholder(t *testing.T) {
	for name, tc := range map[string]struct {
		m    *waE2E.Message
		want string
		user bool
	}{
		"voice":           {&waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: new(true)}}, "[Mensagem de voz — abra no celular]", true},
		"audio":           {&waE2E.Message{AudioMessage: &waE2E.AudioMessage{}}, "[Áudio — abra no celular]", true},
		"video note":      {&waE2E.Message{PtvMessage: &waE2E.VideoMessage{}}, "[Mensagem de vídeo — abra no celular]", true},
		"sticker":         {&waE2E.Message{StickerMessage: &waE2E.StickerMessage{}}, "[Figurinha]", true},
		"location":        {&waE2E.Message{LocationMessage: &waE2E.LocationMessage{DegreesLatitude: new(-23.5505), DegreesLongitude: new(-46.6333), Name: new("Praça\nda Sé")}}, "[Localização: Praça da Sé] https://maps.google.com/?q=-23.5505,-46.6333", true},
		"bare location":   {&waE2E.Message{LocationMessage: &waE2E.LocationMessage{}}, "[Localização]", true},
		"live location":   {&waE2E.Message{LiveLocationMessage: &waE2E.LiveLocationMessage{DegreesLatitude: new(1.5), DegreesLongitude: new(2.0)}}, "[Localização em tempo real] https://maps.google.com/?q=1.5,2", true},
		"contact":         {&waE2E.Message{ContactMessage: &waE2E.ContactMessage{DisplayName: new("Maria Silva")}}, "[Contato: Maria Silva]", true},
		"contacts":        {&waE2E.Message{ContactsArrayMessage: &waE2E.ContactsArrayMessage{Contacts: []*waE2E.ContactMessage{{DisplayName: new("Ana")}, {DisplayName: new("Bia")}}}}, "[Contatos: Ana, Bia]", true},
		"poll":            {&waE2E.Message{PollCreationMessageV3: &waE2E.PollCreationMessage{Name: new("Pizza ou churrasco?")}}, "[Enquete: Pizza ou churrasco?]", true},
		"video":           {&waE2E.Message{VideoMessage: &waE2E.VideoMessage{}}, "[Vídeo — abra no celular]", true},
		"video caption":   {&waE2E.Message{VideoMessage: &waE2E.VideoMessage{Caption: new("olha isso")}}, "[Vídeo — abra no celular]\nolha isso", true},
		"document":        {&waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: new("boleto.pdf"), Caption: new("segue")}}, "[Documento: boleto.pdf — abra no celular]\nsegue", true},
		"no file name":    {&waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{}}, "[Documento — abra no celular]", true},
		"view-once video": {&waE2E.Message{VideoMessage: &waE2E.VideoMessage{ViewOnce: new(true), Caption: new("private")}}, "", true},
		"view-once audio": {&waE2E.Message{AudioMessage: &waE2E.AudioMessage{ViewOnce: new(true), PTT: new(true)}}, "", true},
		"image":           {&waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: new("private")}}, "", true},
		"reaction":        {&waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: new("👍")}}, "", false},
		"revoke":          {&waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum()}}, "", false},
		"ephemeral":       {&waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_EPHEMERAL_SETTING.Enum()}}, "", false},
		"key":             {&waE2E.Message{SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{}}, "", false},
		"poll vote":       {&waE2E.Message{PollUpdateMessage: &waE2E.PollUpdateMessage{}}, "", false},
		"poll v4":         {&waE2E.Message{PollCreationMessageV4: &waE2E.FutureProofMessage{Message: &waE2E.Message{PollCreationMessageV2: &waE2E.PollCreationMessage{Name: new("Quando?")}}}}, "[Enquete: Quando?]", true},
		"hd second copy":  {&waE2E.Message{VideoMessage: &waE2E.VideoMessage{}, MessageContextInfo: association(waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD)}, "", true},
		"album video":     {&waE2E.Message{VideoMessage: &waE2E.VideoMessage{}, MessageContextInfo: association(waE2E.MessageAssociation_MEDIA_ALBUM)}, "[Vídeo — abra no celular]", true},
	} {
		got, user := textContent(tc.m)
		if got != tc.want || user != tc.user {
			t.Errorf("%s: got %q, %v; want %q, %v", name, got, user, tc.want, tc.user)
		}
	}
}

func association(kind waE2E.MessageAssociation_AssociationType) *waE2E.MessageContextInfo {
	return &waE2E.MessageContextInfo{MessageAssociation: &waE2E.MessageAssociation{AssociationType: kind.Enum()}}
}

func TestLiveVoiceNoteNotifiesAndIsReadCandidate(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	room := fixtureRoom("8702", "Família")
	connectRooms(t, c, room)
	sink := &readIngress{Sink: h}
	c.primary = sink
	owner, _ := c.ReadOwner()
	stamp := time.Unix(1800000000, 0)
	peer := parse("702@lid")
	voice := event(peer.String(), "V1", "", stamp)
	voice.Message = &waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: new(true)}}
	video := groupEvent(room.JID, peer, "V2", "Ana", "", stamp, false)
	video.Message = &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Caption: new("festa")}}
	for _, e := range []*events.Message{voice, video} {
		if !c.handle(t.Context(), e) {
			t.Fatal("media placeholder not accepted")
		}
	}
	var texts []string
	for _, p := range h.Pending() {
		texts = append(texts, p.Text)
	}
	want := []string{"[Mensagem de voz — abra no celular]", "Ana: [Vídeo — abra no celular]\nfesta"}
	if !slices.Equal(texts, want) {
		t.Fatalf("pending = %q, want %q", texts, want)
	}
	targets := []bridge.ReadTarget{
		{OwnerID: owner, ChatID: peer.String(), MessageID: "V1"},
		{OwnerID: owner, ChatID: room.JID.String(), SenderID: peer.String(), MessageID: "V2"},
	}
	if !slices.Equal(sink.targets, targets) {
		t.Fatalf("placeholder read targets = %+v", sink.targets)
	}
	page, err := h.History(peer.String(), 0, 10)
	if err != nil || len(page) != 1 || page[0].Text != want[0] || page[0].Outbound {
		t.Fatalf("voice note not archived: %+v, %v", page, err)
	}
}

func TestViewOnceAndProtocolMediaStaySilent(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	stamp := time.Unix(1800000000, 0)
	id := "703@lid"
	wrapped := event(id, "VO1", "", stamp)
	wrapped.Message = &waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: new(true)}}
	wrapped.IsViewOnce, wrapped.IsViewOnceV2 = true, true
	inner := event(id, "VO2", "", stamp)
	inner.Message = &waE2E.Message{VideoMessage: &waE2E.VideoMessage{ViewOnce: new(true), Caption: new("private")}}
	reaction := event(id, "R1", "", stamp)
	reaction.Message = &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: new("❤")}}
	for _, e := range []*events.Message{wrapped, inner, reaction} {
		if !c.handle(t.Context(), e) {
			t.Fatal("fixture not accepted")
		}
	}
	page, err := h.History(id, 0, 10)
	if err != nil || len(page) != 0 || len(h.Pending()) != 0 {
		t.Fatalf("view-once or reaction became visible: %+v, %+v, %v", page, h.Pending(), err)
	}
}

func TestHistoryImportsPlaceholdersButNotViewOnce(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	const now = uint64(1800000000)
	voice := &waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: new(true)}}
	viewOnce := &waE2E.Message{ViewOnceMessageV2: &waE2E.FutureProofMessage{Message: &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Caption: new("private")}}}}
	doc := &waE2E.Message{DocumentWithCaptionMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: new("nota.pdf"), Caption: new("anexo")}}}}
	sent := &waE2E.Message{StickerMessage: &waE2E.StickerMessage{}}
	id := "704@lid"
	if !c.handle(t.Context(), &events.HistorySync{Data: &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{{ID: new(id), Messages: []*waHistorySync.HistorySyncMsg{
		hist(now-3, false, voice), hist(now-2, false, viewOnce), hist(now-1, false, doc), hist(now, true, sent),
	}}}}}) {
		t.Fatal("history not accepted")
	}
	page, err := h.History(id, 0, 10)
	if err != nil || len(h.Pending()) != 0 {
		t.Fatalf("history queued live work: %+v, %v", h.Pending(), err)
	}
	var texts []string
	for _, e := range page {
		texts = append(texts, e.Text)
	}
	want := []string{"[Figurinha]", "[Documento: nota.pdf — abra no celular]\nanexo", "[Mensagem de voz — abra no celular]"}
	if !slices.Equal(texts, want) || !page[0].Outbound || page[2].Outbound {
		t.Fatalf("history = %+v, want %q", page, want)
	}
}

func TestRepliedVoiceNoteIsMarkedRead(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	connectRooms(t, c)
	wire := &receiptWire{privacy: types.PrivacySettingAll}
	c.receipts = wire
	tr := &acknowledgingTransport{Client: c}
	h.SetTransport(tr)
	peer := parse("705@lid")
	stamp := time.Now().Truncate(time.Second)
	voice := event(peer.String(), "V1", "", stamp)
	voice.Message = &waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: new(true)}}
	if !c.handle(t.Context(), voice) || len(h.Pending()) != 1 {
		t.Fatal("voice note did not notify")
	}
	tr.ack = whatsmeow.SendResponse{ID: "reply", Timestamp: stamp}
	if err := h.Send(t.Context(), peer.String(), "ouvi"); err != nil {
		t.Fatal(err)
	}
	if wire.calls != 1 || wire.chat != peer || !slices.Equal(wire.ids, []string{"V1"}) {
		t.Fatalf("reply did not mark the voice note read: %d %v %v", wire.calls, wire.chat, wire.ids)
	}
}

// Text and video captions already flow in disappearing chats; a placeholder
// carries no media, so it follows text rather than the photo exclusion.
func TestDisappearingChatsStillGetPlaceholders(t *testing.T) {
	room := fixtureRoom("8703", "Sumindo")
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	connectRooms(t, c, room)
	if !c.handle(t.Context(), &events.GroupInfo{JID: room.JID, Ephemeral: &types.GroupEphemeral{IsEphemeral: true, DisappearingTimer: 60}}) {
		t.Fatal("privacy update rejected")
	}
	stamp := time.Unix(1800000000, 0)
	dm := event("706@lid", "E1", "", stamp)
	dm.Message = &waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: new(true)}}
	dm.IsEphemeral = true
	group := groupEvent(room.JID, parse("706@lid"), "E2", "Ana", "", stamp, false)
	group.Message = &waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: new(true)}}
	for _, e := range []*events.Message{dm, group} {
		if !c.handle(t.Context(), e) {
			t.Fatal("fixture not accepted")
		}
	}
	var texts []string
	for _, p := range h.Pending() {
		texts = append(texts, p.Text)
	}
	if want := []string{"[Mensagem de voz — abra no celular]", "Ana: [Mensagem de voz — abra no celular]"}; !slices.Equal(texts, want) {
		t.Fatalf("pending = %q, want %q", texts, want)
	}
}
