package wa

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"whatsmsn/internal/bridge"
)

// textContent distinguishes messages a person sent from protocol traffic
// (keys, edits, revocations, reactions, receipts). Media Messenger cannot
// render becomes a short Portuguese placeholder (the "[Foto]" convention), so
// it still notifies like text. Never persist media or replay a view-once
// caption: callers also blank the text for view-once wrapper messages.
func textContent(m *waE2E.Message) (text string, userMessage bool) {
	switch {
	case m.GetImageMessage() != nil:
		// Only the authenticated live photo path may expose an image caption.
		return "", true
	case m.GetConversation() != "":
		return m.GetConversation(), true
	case m.GetExtendedTextMessage() != nil:
		return m.GetExtendedTextMessage().GetText(), true
	case m.GetVideoMessage().GetViewOnce(), m.GetAudioMessage().GetViewOnce(),
		m.GetPtvMessage().GetViewOnce(), m.GetInstantVideoMessage().GetViewOnce(),
		secondCopy(m):
		return "", true
	case m.GetVideoMessage() != nil:
		return withCaption("[Vídeo"+openOnPhone+"]", m.GetVideoMessage().GetCaption()), true
	case m.GetDocumentMessage() != nil:
		d := m.GetDocumentMessage()
		label := "[Documento" + openOnPhone + "]"
		if name := oneLine(first(d.GetFileName(), d.GetTitle())); name != "" {
			label = "[Documento: " + name + openOnPhone + "]"
		}
		return withCaption(label, d.GetCaption()), true
	case m.GetAudioMessage() != nil:
		if m.GetAudioMessage().GetPTT() {
			return "[Mensagem de voz" + openOnPhone + "]", true
		}
		return "[Áudio" + openOnPhone + "]", true
	case m.GetPtvMessage() != nil, m.GetInstantVideoMessage() != nil:
		return "[Mensagem de vídeo" + openOnPhone + "]", true
	case m.GetStickerMessage() != nil:
		return "[Figurinha]", true
	case m.GetStickerPackMessage() != nil:
		return labeled("Pacote de figurinhas", m.GetStickerPackMessage().GetName()), true
	case m.GetContactMessage() != nil:
		return labeled("Contato", m.GetContactMessage().GetDisplayName()), true
	case m.GetContactsArrayMessage() != nil:
		a := m.GetContactsArrayMessage()
		names := make([]string, 0, len(a.GetContacts()))
		for _, c := range a.GetContacts() {
			if n := oneLine(c.GetDisplayName()); n != "" {
				names = append(names, n)
			}
		}
		if len(names) == 0 {
			names = append(names, a.GetDisplayName())
		}
		return labeled("Contatos", strings.Join(names, ", ")), true
	case m.GetLocationMessage() != nil:
		l := m.GetLocationMessage()
		label := labeled("Localização", first(l.GetName(), l.GetAddress()))
		return withLink(label, l.DegreesLatitude, l.DegreesLongitude), true
	case m.GetLiveLocationMessage() != nil:
		l := m.GetLiveLocationMessage()
		return withCaption(withLink("[Localização em tempo real]", l.DegreesLatitude, l.DegreesLongitude), l.GetCaption()), true
	case m.GetPollCreationMessage() != nil, m.GetPollCreationMessageV2() != nil, m.GetPollCreationMessageV3() != nil,
		m.GetPollCreationMessageV4() != nil, m.GetPollCreationMessageV5() != nil, m.GetPollCreationMessageV6() != nil:
		return labeled("Enquete", pollName(m)), true
	case m.GetEventMessage() != nil:
		return labeled("Evento", m.GetEventMessage().GetName()), true
	case m.GetGroupInviteMessage() != nil:
		return labeled("Convite para grupo", m.GetGroupInviteMessage().GetGroupName()), true
	case m.GetListMessage() != nil, m.GetButtonsMessage() != nil, m.GetTemplateMessage() != nil,
		m.GetInteractiveMessage() != nil, m.GetProductMessage() != nil, m.GetOrderMessage() != nil:
		return "[Mensagem" + openOnPhone + "]", true
	default:
		return "", false
	}
}

const openOnPhone = " — abra no celular"

// oneLine keeps a label on one line; names and file names are untrusted.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func labeled(kind, detail string) string {
	if detail = oneLine(detail); detail != "" {
		return "[" + kind + ": " + detail + "]"
	}
	return "[" + kind + "]"
}

func withCaption(label, caption string) string {
	if caption = strings.TrimSpace(caption); caption != "" {
		return label + "\n" + caption
	}
	return label
}

// withLink appends a map URL only for present, finite, in-range coordinates.
func withLink(label string, lat, long *float64) string {
	if lat == nil || long == nil || math.IsNaN(*lat) || math.IsNaN(*long) || math.Abs(*lat) > 90 || math.Abs(*long) > 180 {
		return label
	}
	return label + " https://maps.google.com/?q=" + strconv.FormatFloat(*lat, 'f', -1, 64) + "," + strconv.FormatFloat(*long, 'f', -1, 64)
}

func pollName(m *waE2E.Message) string {
	for _, p := range []*waE2E.PollCreationMessage{m.GetPollCreationMessage(), m.GetPollCreationMessageV2(), m.GetPollCreationMessageV3(),
		m.GetPollCreationMessageV5(), m.GetPollCreationMessageV6()} {
		if p.GetName() != "" {
			return p.GetName()
		}
	}
	if v4 := m.GetPollCreationMessageV4().GetMessage(); v4 != nil {
		return pollName(v4)
	}
	return ""
}

// secondCopy is another upload of media already announced by its parent
// message (HD/original quality, motion-photo video). Album items are distinct.
func secondCopy(m *waE2E.Message) bool {
	switch m.GetMessageContextInfo().GetMessageAssociation().GetAssociationType() {
	case waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD, waE2E.MessageAssociation_HEVC_VIDEO_DUAL_UPLOAD,
		waE2E.MessageAssociation_STREAMED_HD_VIDEO_DUAL_UPLOAD, waE2E.MessageAssociation_ORIGINAL_VIDEO_DUAL_UPLOAD,
		waE2E.MessageAssociation_MOTION_PHOTO:
		return m.GetVideoMessage() != nil || m.GetPtvMessage() != nil || m.GetDocumentMessage() != nil
	}
	return false
}

func (c *Client) message(ctx context.Context, e *events.Message) bool {
	i := &e.Info
	if e.IsEdit || i.Edit != types.EditAttributeEmpty {
		return true
	}
	text, isMessage := textContent(e.Message)
	if !isMessage {
		return true
	}
	id, name, mid := "", "", i.ID
	if e.IsViewOnce || e.IsViewOnceV2 || e.IsViewOnceV2Extension {
		text = ""
	}
	photo := e.Message.GetImageMessage()
	var ref []byte
	var photoTarget bridge.ReadTarget
	livePhoto := photo != nil && e.SourceWebMsg == nil && e.UnavailableRequestID == "" && regularImage(e) && c.authenticatedGroups()
	if livePhoto && i.IsFromMe {
		// A linked-device echo can beat SendMessage's return. Use the same
		// local marker as the ACK, never a caption or a second file offer.
		text = "[Foto]"
	}
	if livePhoto && !i.IsFromMe {
		if i.Chat.Server != types.GroupServer && i.Chat.ToNonAD() != direct(i.Chat) {
			return true
		}
		photoTarget = bridge.ReadTarget{OwnerID: c.owner.String(), ChatID: i.Chat.ToNonAD().String(), MessageID: i.ID}
		if i.Chat.Server == types.GroupServer {
			photoTarget.SenderID = i.Sender.ToNonAD().String()
		}
		if _, _, ok := c.readAddress(photoTarget); ok && validReadID(i.ID) {
			ref = imageRef(photo)
			if ref != nil {
				text = photo.GetCaption()
				if text == "" && i.Chat.Server == types.GroupServer {
					text = "[Foto]"
				}
			}
		}
	}
	if i.Chat.Server == types.GroupServer {
		if groupJID(i.Chat.String()) != i.Chat {
			return true
		}
		member, err := c.groupMember(ctx, i.Chat)
		if err != nil || !member {
			return err == nil
		}
		if photo != nil && c.rooms[i.Chat].disappearing {
			ref, text = nil, ""
		}
		if mid == "" {
			return false
		}
		id = i.Chat.String()
		mid, text = c.groupContent(ctx, mid, text, i.IsFromMe, i.Sender, i.SenderAlt, i.PushName)
	} else {
		if i.IsGroup {
			return true
		} // broadcast/status/unsupported chat, not a DM
		alt, hint := i.SenderAlt, i.PushName
		if i.IsFromMe {
			alt, hint = i.RecipientAlt, "" // The sender and its name belong to us.
		} else if direct(i.Sender) != direct(i.Chat) {
			return true
		}
		p := c.peer(ctx, i.Chat, alt)
		if !p.valid() {
			return true
		}
		id, name = direct(i.Chat).String(), c.displayName(ctx, p, hint)
	}
	if ref != nil {
		if !c.authenticatedGroups() {
			return false
		}
		return c.primary.IncomingImage(id, name, mid, text, i.Timestamp, photoTarget, ref, int64(photo.GetFileLength()), photo.GetMimetype()) == nil
	}
	// Only an actual live inbound stanza on the primary device establishes
	// a receipt target. Imports, phone sends, and recovery must not create one.
	if photo == nil && c.primary != nil && !i.IsFromMe && e.SourceWebMsg == nil && !c.owner.IsEmpty() && c.owner == c.wa.Store.GetJID() {
		target := bridge.ReadTarget{OwnerID: c.owner.String(), ChatID: i.Chat.ToNonAD().String(), MessageID: i.ID}
		if i.Chat.Server == types.GroupServer {
			target.SenderID = i.Sender.ToNonAD().String()
		}
		if _, _, ok := c.readAddress(target); ok && validReadID(i.ID) {
			return c.primary.IncomingWithReadTarget(id, name, mid, text, i.Timestamp, target) == nil
		}
	}
	if i.IsFromMe || text == "" {
		return c.sink.Import(id, name, []bridge.HistoryEntry{{MessageID: mid, Text: text, Timestamp: i.Timestamp, Outbound: i.IsFromMe}}) == nil
	}
	// The Hub retains delivered IDs too, so retransmissions are idempotent
	// even across shutdown, a delivery receipt or a later LID → PN merge.
	return mid != "" && c.sink.Incoming(id, name, mid, text, i.Timestamp) == nil
}

func (c *Client) history(ctx context.Context, data *waHistorySync.HistorySync) bool {
	for _, m := range data.GetPhoneNumberToLidMappings() {
		if ctx.Err() != nil {
			return false
		}
		pn, lid := parse(m.GetPnJID()), parse(m.GetLidJID())
		if pn.Server == types.DefaultUserServer && lid.Server == types.HiddenUserServer {
			c.peer(ctx, pn, lid)
		}
	}
	for _, n := range data.GetInlineContacts() {
		if ctx.Err() != nil {
			return false
		}
		j := parse(n.GetPnJID())
		if j.IsEmpty() {
			j = parse(n.GetLidJID())
		}
		if p := c.recordPeer(ctx, j, n.GetPnJID(), n.GetLidJID()); p.valid() {
			name := first(n.GetFullName(), n.GetFirstName(), n.GetUsername())
			if name != "" && c.wa.Store.Contacts != nil {
				// Inline contacts are not written to the contact store by whatsmeow.
				_ = c.wa.Store.Contacts.PutContactName(ctx, p.id, n.GetFirstName(), name)
			}
			c.sink.Upsert(p.id.String(), name)
		}
	}
	for _, conv := range data.GetConversations() {
		if ctx.Err() != nil {
			return false
		}
		source := groupJID(conv.GetID())
		group := !source.IsEmpty()
		var p peerID
		if group {
			member, err := c.groupMember(ctx, source)
			if err != nil {
				return false
			}
			if !member {
				continue
			}
		} else {
			source = parse(conv.GetID())
			p = c.recordPeer(ctx, source, conv.GetPnJID(), conv.GetLidJID())
			if !p.valid() {
				continue
			}
		}
		// A conversation alone establishes a contact, not the direction or
		// timestamp of the last message. Use individual WhatsApp message keys.
		var entries []bridge.HistoryEntry
		var push string
		var newestPush uint64
		for _, item := range conv.GetMessages() {
			m := item.GetMessage()
			k, ts := m.GetKey(), m.GetMessageTimestamp()
			if k.GetID() == "" || ts == 0 {
				continue
			}
			unwrapped := (&events.Message{RawMessage: m.GetMessage()}).UnwrapRaw()
			text, ok := textContent(unwrapped.Message)
			if !ok || unwrapped.IsEdit {
				continue
			}
			if unwrapped.IsViewOnce || unwrapped.IsViewOnceV2 || unwrapped.IsViewOnceV2Extension {
				text = ""
			}
			mid := k.GetID()
			if group {
				if remote := k.GetRemoteJID(); remote != "" && groupJID(remote) != source {
					continue
				}
				sender := parse(m.GetParticipant())
				if sender.IsEmpty() {
					sender = parse(k.GetParticipant())
				}
				mid, text = c.groupContent(ctx, mid, text, k.GetFromMe(), sender, noJID, m.GetPushName())
			} else if !k.GetFromMe() && m.GetPushName() != "" && ts >= newestPush {
				push, newestPush = m.GetPushName(), ts
			}
			entries = append(entries, bridge.HistoryEntry{MessageID: mid, Text: text, Outbound: k.GetFromMe(), Timestamp: time.Unix(int64(ts), 0)})
		}
		var name string
		if !group {
			name = c.displayName(ctx, p, first(conv.GetDisplayName(), conv.GetName(), push))
		}
		if err := c.sink.Import(source.String(), name, entries); err != nil {
			return false
		}
	}
	return true
}
