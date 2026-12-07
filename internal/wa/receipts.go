package wa

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"whatsmsn/internal/bridge"
)

type receiptConnection interface {
	TryFetchPrivacySettings(context.Context, bool) (*types.PrivacySettings, error)
	MarkRead(context.Context, []types.MessageID, time.Time, types.JID, types.JID, ...types.ReceiptType) error
}

var errReceiptUnavailable = errors.New("WhatsApp read receipt is not authorized for this session")

// ReadOwner pins a reply to the specific primary device and linking epoch. A
// new link with the same JID must never authorize an earlier reply's receipts.
func (c *Client) ReadOwner() (string, <-chan struct{}) {
	c.ownerMu.RLock()
	defer c.ownerMu.RUnlock()
	if c.primary == nil || c.owner.IsEmpty() || c.owner != c.wa.Store.GetJID() || !c.groupConn.IsLoggedIn() || !c.groupConn.IsConnected() {
		return "", nil
	}
	return c.owner.String(), c.ownerChanged
}

// Preserve the original PN/LID and server of each stanza. The canonical MSN
// buddy and our group-history composite key are not wire receipt coordinates.
func receiptUser(id string) types.JID {
	j, err := types.ParseJID(id)
	if err != nil || direct(j).IsEmpty() || j.ToNonAD().String() != id {
		return noJID
	}
	return j
}

func validReadID(id string) bool { return id != "" && !strings.ContainsRune(id, '\x00') }

func (c *Client) readAddress(t bridge.ReadTarget) (chat, sender types.JID, ok bool) {
	chat = groupJID(t.ChatID)
	if !chat.IsEmpty() {
		sender = receiptUser(t.SenderID)
		ok = !sender.IsEmpty() && !c.self(direct(sender))
	} else {
		chat = receiptUser(t.ChatID)
		ok = t.SenderID == "" && !chat.IsEmpty() && !c.self(direct(chat))
	}
	return
}

// Another linked device explicitly read these IDs. Retire only the named
// incoming stanzas locally; a remote reader normally refers to OUR outbound
// message, and a delivery ACK says nothing about whether anyone read it.
func (c *Client) phoneRead(e *events.Receipt) bool {
	if c.primary == nil || c.owner.IsEmpty() || c.owner != c.wa.Store.GetJID() || !c.self(direct(e.Sender)) {
		return true
	}
	switch e.Type {
	case types.ReceiptTypeRead, types.ReceiptTypeReadSelf, types.ReceiptTypePlayed, types.ReceiptTypePlayedSelf:
	default:
		return true
	}
	target := bridge.ReadTarget{OwnerID: c.owner.String(), ChatID: e.Chat.ToNonAD().String()}
	if e.IsGroup {
		if e.Chat.Server != types.GroupServer { return true }
		target.SenderID = e.MessageSender.ToNonAD().String()
	} else if !e.IsFromMe || e.Chat.Server == types.GroupServer {
		return true
	}
	if _, _, ok := c.readAddress(target); !ok { return true }
	targets := make([]bridge.ReadTarget, 0, len(e.MessageIDs))
	for _, id := range e.MessageIDs {
		if validReadID(id) {
			target.MessageID = id
			targets = append(targets, target)
		}
	}
	return len(targets) == 0 || c.primary.AlreadyRead(targets) == nil
}

// Called by the bridge only after its MSN reply succeeded, with a bounded
// batch selected at send cutoff. This sends message-ID receipts, not a
// chat-wide app-state mutation. A chat-wide read can acknowledge other IDs
// (including concurrent messages) and cannot express this privacy boundary.
func (c *Client) MarkRead(ctx context.Context, targets []bridge.ReadTarget) error {
	if len(targets) == 0 { return nil }
	if len(targets) > 100 { return errReceiptUnavailable }
	first := targets[0]
	owner, epoch := c.ReadOwner()
	if owner == "" || owner != first.OwnerID || epoch != first.OwnerSession { return errReceiptUnavailable }
	chat, sender, ok := c.readAddress(first)
	if !ok { return errReceiptUnavailable }
	ids := make([]types.MessageID, len(targets))
	for i, t := range targets {
		if t.ChatID != first.ChatID || t.SenderID != first.SenderID || t.OwnerID != owner || t.OwnerSession != epoch || !validReadID(t.MessageID) {
			return errReceiptUnavailable
		}
		ids[i] = t.MessageID
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var grant context.Context
	if chat.Server == types.GroupServer {
		var err error
		grant, err = c.groupGrant(chat, true)
		if err != nil { return err }
		var release func()
		ctx, release = withGrant(ctx, grant)
		defer release()
	}
	if err := ctx.Err(); err != nil { return err }
	// GetPrivacySettings inside upstream MarkRead hides a failed fetch as an
	// unset value. Fail closed; never interpret an unknown preference as all.
	settings, err := c.receipts.TryFetchPrivacySettings(ctx, false)
	if err != nil { return err }
	if settings == nil { return errReceiptUnavailable }
	var kind types.ReceiptType
	switch settings.ReadReceipts {
	case types.PrivacySettingAll:
		kind = types.ReceiptTypeRead
	case types.PrivacySettingNone:
		kind = types.ReceiptTypeReadSelf
	default:
		return errReceiptUnavailable
	}
	// The preference fetch above may wait on network I/O. Revalidate the
	// linking epoch and current room grant immediately before the socket
	// write, serialized with logout/leave. Native MarkRead uses the cache.
	c.eventsMu.Lock()
	defer c.eventsMu.Unlock()
	if err := ctx.Err(); err != nil { return err }
	if c.ownerChanged != epoch || c.owner.String() != owner || !c.authenticatedGroups() { return errReceiptUnavailable }
	if chat.Server == types.GroupServer {
		r, joined := c.rooms[chat]
		if !joined || r.grant != grant || !r.state().Writable { return errReceiptUnavailable }
	}
	return c.receipts.MarkRead(ctx, ids, time.Now(), chat, sender, kind)
}
