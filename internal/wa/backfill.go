package wa

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWa6"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"whatsmsn/internal/bridge"
)

var (
	ErrHistoryNoAnchor     = errors.New("no locally known WhatsApp message; request recent chats first")
	ErrHistoryThrottled    = errors.New("history was requested recently; wait before requesting again")
	ErrHistoryNotConnected = errors.New("connect the linked WhatsApp device before requesting history")
	ErrHistoryUnavailable  = errors.New("could not request WhatsApp history")
)

// A fresh registration can ask the primary device for recent/full history.
// The requested window is not a guarantee of phone history coverage.
// Don't change the library's global device properties or rewrite a login.
func setPairingHistory(w *whatsmeow.Client, label string) error {
	props := proto.CloneOf(store.DeviceProps)
	if label != "" {
		props.Os = &label
	}
	props.RequireFullSync = new(true)
	props.HistorySyncConfig.RecentSyncDaysLimit = new(uint32(bridge.ActivityDays))
	props.HistorySyncConfig.FullSyncDaysLimit = new(uint32(bridge.ActivityDays))
	encoded, err := proto.Marshal(props)
	if err != nil {
		return err
	}
	w.GetClientPayload = func() *waWa6.ClientPayload {
		payload := w.Store.GetClientPayload()
		if reg := payload.GetDevicePairingData(); reg != nil {
			reg.DeviceProps = encoded
		}
		return payload
	}
	return nil
}

// User-driven requests only. Bound wakeups across *all* chats as well as
// repeated requests for the same window. Reopening tabs cannot fan out a sync.
type requestLimits struct {
	mu     sync.Mutex
	next   time.Time
	byPeer map[string]time.Time
}

func (r *requestLimits) take(now time.Time, peer string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now.Before(r.next) || now.Before(r.byPeer[peer]) {
		return ErrHistoryThrottled
	}
	if r.byPeer == nil {
		r.byPeer = make(map[string]time.Time)
	}
	for k, expires := range r.byPeer {
		if !now.Before(expires) {
			delete(r.byPeer, k)
		}
	}
	wait := time.Minute
	if peer == "" {
		wait = 5 * time.Minute
	}
	r.next, r.byPeer[peer] = now.Add(15*time.Second), now.Add(wait)
	return nil
}

func (c *Client) RequestHistory(ctx context.Context, id string) error {
	j := groupJID(id)
	if !j.IsEmpty() {
		grant, err := c.groupGrant(j, false)
		if err != nil { return ErrHistoryUnavailable }
		var cancel func()
		ctx, cancel = withGrant(ctx, grant)
		defer cancel()
	} else {
		if !c.wa.IsLoggedIn() { return ErrHistoryNotConnected }
		target, err := c.target(id)
		if err != nil { return ErrHistoryUnavailable }
		j = target
	}
	m, err := c.primary.HistoryAnchor(id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrHistoryNoAnchor
	}
	if err != nil {
		return ErrHistoryUnavailable
	}
	return c.requestFromPhone(ctx, id, c.historyRequest(j, m))
}

func (c *Client) historyRequest(j types.JID, m bridge.HistoryEntry) *waE2E.Message {
	// For direct aliases retain the original DM cursor; a room cursor must
	// always address the room itself, never the historical participant.
	if j.Server != types.GroupServer {
		if original := parse(m.SourceID); !original.IsEmpty() && !c.self(original) {
			j = original
		}
	}
	info := &types.MessageInfo{MessageSource: types.MessageSource{Chat: j, IsGroup: j.Server == types.GroupServer, IsFromMe: m.Outbound}, ID: m.MessageID, Timestamp: m.Timestamp}
	return c.wa.BuildHistorySyncRequest(info, 50)
}

// RequestRecentHistory asks for a bounded snapshot *without* a message cursor.
// It is useful for an upgraded companion whose previous version retained no
// usable per-message timestamps. The primary device controls support/retention.
func (c *Client) RequestRecentHistory(ctx context.Context) error {
	if !c.wa.IsLoggedIn() {
		return ErrHistoryNotConnected
	}
	return c.requestFromPhone(ctx, "", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_PEER_DATA_OPERATION_REQUEST_MESSAGE.Enum(),
		PeerDataOperationRequestMessage: &waE2E.PeerDataOperationRequestMessage{
			PeerDataOperationRequestType:       waE2E.PeerDataOperationRequestType_RECENT_CONVERSATIONS_ON_DEMAND_REQUEST.Enum(),
			RecentConversationsOnDemandRequest: &waE2E.PeerDataOperationRequestMessage_RecentConversationsOnDemandRequest{ConversationCount: new(uint32(25)), MessagesPerConversation: new(uint32(20))},
		},
	}})
}

func (c *Client) requestFromPhone(ctx context.Context, peer string, msg *waE2E.Message) error {
	if err := c.historyRequests.take(time.Now(), peer); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// SendPeerMessage addresses only our own primary device. Responses arrive
	// asynchronously through HistorySync and never via the live Messenger inbox.
	if _, err := c.wa.SendPeerMessage(ctx, msg); err != nil {
		return ErrHistoryUnavailable
	}
	return nil
}
