package wa

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"whatsmsn/internal/bridge"
)

// Only the primary companion may publish a roster or send. History, whether
// from the primary or recovery companion, is never evidence of membership.
type groupConnection interface {
	IsLoggedIn() bool
	IsConnected() bool
	GetJoinedGroups(context.Context) ([]*types.GroupInfo, error)
	SendMessage(context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error)
}

var errGroupUnavailable = errors.New("WhatsApp group membership is not verified")

// WhatsApp uses numeric group IDs, or <creator>-<timestamp> on older groups.
// Don't let ParseJID normalize a device suffix or ignore a second @segment.
func groupJID(s string) types.JID {
	user, ok := strings.CutSuffix(s, "@"+types.GroupServer)
	if !ok || user == "" {
		return noJID
	}
	dash := false
	for i := range len(user) {
		if user[i] == '-' && !dash && i > 0 && i < len(user)-1 {
			dash = true
		} else if user[i] < '0' || user[i] > '9' {
			return noJID
		}
	}
	return types.NewJID(user, types.GroupServer)
}

type roomPolicy struct {
	subject string
	announce, admin, suspended, parent, disappearing bool
}

func (r roomPolicy) state() bridge.GroupState {
	return bridge.GroupState{Subject: r.subject, Writable: !r.parent && !r.suspended && (!r.announce || r.admin)}
}

type joinedRoom struct {
	roomPolicy
	// Revocation cancels any in-flight operation (including native retries
	// on reconnect). The context identity also guards late receipts/photos.
	grant context.Context
	revoke context.CancelFunc
}

// These methods run under eventsMu. A linked device file by itself does not
// authorize any operation, nor does a snapshot from a previous connection.
func (c *Client) authenticatedGroups() bool {
	return c.primary != nil && !c.loggedOut && !c.owner.IsEmpty() && c.owner == c.wa.Store.GetJID() && c.groupConn.IsLoggedIn() && c.groupConn.IsConnected()
}

func (c *Client) dropGroupGrants() {
	if c.stopMedia != nil {
		c.stopMedia()
		c.mediaSession, c.stopMedia = nil, nil
	}
	for _, r := range c.rooms {
		r.revoke()
	}
	c.rooms = nil
}

func (c *Client) invalidateGroups() error {
	c.dropGroupGrants()
	if c.primary != nil {
		return c.primary.InvalidateGroupWrites()
	}
	return nil
}

func (c *Client) putRoom(j types.JID, p roomPolicy) {
	r, ok := c.rooms[j]
	if !ok || r.state().Writable != p.state().Writable || r.disappearing != p.disappearing {
		if ok { r.revoke() }
		r.grant, r.revoke = context.WithCancel(context.Background())
	}
	r.roomPolicy = p
	c.rooms[j] = r
}

func (c *Client) refreshGroups(ctx context.Context) error {
	if !c.authenticatedGroups() {
		_ = c.invalidateGroups()
		return errGroupUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	infos, err := c.groupConn.GetJoinedGroups(ctx)
	if err != nil || ctx.Err() != nil || !c.authenticatedGroups() {
		_ = c.invalidateGroups()
		return errGroupUnavailable
	}
	states := make(map[string]bridge.GroupState, len(infos))
	if c.rooms == nil { c.rooms = make(map[types.JID]joinedRoom, len(infos)) }
	for _, g := range infos {
		if g == nil || g.JID.Server != types.GroupServer { continue }
		id := g.JID.String()
		if groupJID(id) != g.JID { continue }
		p := roomPolicy{subject: g.Name, announce: g.IsAnnounce, suspended: g.Suspended, parent: g.IsParent}
		p.disappearing = g.IsEphemeral || g.DisappearingTimer != 0
		// The list endpoint, not the presence of any participant row, proves
		// membership. Only look for *our* role; never create participant buddies.
		for _, member := range g.Participants {
			if (member.IsAdmin || member.IsSuperAdmin) && (c.self(direct(member.JID)) || c.self(direct(member.PhoneNumber)) || c.self(direct(member.LID))) {
				p.admin = true
				break
			}
		}
		c.putRoom(g.JID, p)
		states[id] = p.state()
	}
	for j, r := range c.rooms {
		if _, joined := states[j.String()]; !joined { r.revoke(); delete(c.rooms, j) }
	}
	if err := c.primary.SetGroupStates(states); err != nil {
		_ = c.invalidateGroups()
		return err
	}
	return nil
}

func (c *Client) includesSelf(jids []types.JID) bool {
	for _, jid := range jids {
		if c.self(direct(jid)) { return true }
	}
	return false
}

func (c *Client) groupChange(ctx context.Context, e *events.GroupInfo) bool {
	id := e.JID.String()
	if e.JID.Server != types.GroupServer || groupJID(id) != e.JID { return true }
	if !c.authenticatedGroups() { return false }
	r, joined := c.rooms[e.JID]
	if (e.Delete != nil && e.Delete.Deleted) || c.includesSelf(e.Leave) {
		if joined { r.revoke(); delete(c.rooms, e.JID) }
		return c.primary.SetGroupState(id, bridge.GroupState{}, false) == nil
	}
	if c.includesSelf(e.Join) { return c.refreshGroups(ctx) == nil }
	// Metadata for an unknown/departed chat must never restore membership.
	if !joined { return true }
	p := r.roomPolicy
	if e.Name != nil { p.subject = e.Name.Name }
	if e.Announce != nil { p.announce = e.Announce.IsAnnounce }
	if e.Suspended { p.suspended = true } else if e.Unsuspended { p.suspended = false }
	if c.includesSelf(e.Demote) { p.admin = false } else if c.includesSelf(e.Promote) { p.admin = true }
	if e.Ephemeral != nil { p.disappearing = e.Ephemeral.IsEphemeral || e.Ephemeral.DisappearingTimer != 0 }
	if p == r.roomPolicy { return true }
	if (!r.admin && p.admin) || (!r.state().Writable && p.state().Writable) || (r.disappearing && !p.disappearing) {
		// An older queued notification cannot grant write access after a newer
		// authoritative snapshot. Check the current service state before enabling.
		return c.refreshGroups(ctx) == nil
	}
	c.putRoom(e.JID, p)
	if err := c.primary.SetGroupState(id, p.state(), true); err != nil {
		_ = c.invalidateGroups()
		return false
	}
	return true
}

// The caller holds the receiving client's eventsMu. Scratch imports may only
// consult the active roster; they must never fetch or publish a replacement.
func (c *Client) groupMember(ctx context.Context, j types.JID) (bool, error) {
	if c.primary == nil {
		s, ok := c.sink.(*recoveryRun)
		if !ok { return false, nil }
		active := s.active
		active.eventsMu.Lock()
		defer active.eventsMu.Unlock()
		_, ok = active.rooms[j]
		return ok && active.authenticatedGroups(), nil
	}
	if !c.authenticatedGroups() { return false, nil }
	// The first sync/message can arrive before whatsmeow dispatches Connected.
	if c.rooms == nil {
		if err := c.refreshGroups(ctx); err != nil { return false, err }
	}
	_, ok := c.rooms[j]
	return ok, nil
}

func (c *Client) groupGrant(j types.JID, write bool) (context.Context, error) {
	c.eventsMu.Lock()
	defer c.eventsMu.Unlock()
	r, ok := c.rooms[j]
	if !ok || !c.authenticatedGroups() { return nil, errGroupUnavailable }
	if write && !r.state().Writable { return nil, whatsmeow.ErrNoPermissionInGroup }
	return r.grant, nil
}

func withGrant(ctx, grant context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(grant, cancel)
	if grant.Err() != nil { cancel() }
	return ctx, func() { stop(); cancel() }
}

func (c *Client) sendGroup(ctx context.Context, j types.JID, text string) error {
	grant, err := c.groupGrant(j, true)
	if err != nil { return err }
	ctx, cancel := withGrant(ctx, grant)
	defer cancel()
	if err := ctx.Err(); err != nil { return err }
	req := c.localSend()
	defer c.localSends.Delete(req.ID)
	req.CheckPermissions = true
	sent, err := c.groupConn.SendMessage(ctx, j, &waE2E.Message{Conversation: &text}, req)
	if err != nil { return err }
	c.eventsMu.Lock()
	defer c.eventsMu.Unlock()
	if grant.Err() != nil || !c.authenticatedGroups() { return errGroupUnavailable }
	if sent.ID == "" || sent.Timestamp.IsZero() { return errors.New("WhatsApp group send lacks a server receipt") }
	return c.sink.Import(j.String(), "", []bridge.HistoryEntry{{MessageID: bridge.GroupMessageID("", sent.ID), Text: text, Timestamp: sent.Timestamp, Outbound: true}})
}

// Resolve an author's display name without calling peer/Upsert/Merge: even
// a successful PN/LID correlation here is not evidence of a direct chat.
func (c *Client) groupContent(ctx context.Context, mid, text string, outbound bool, sender, alt types.JID, push string) (string, string) {
	if outbound {
		return bridge.GroupMessageID("", mid), text
	}
	sender, alt = direct(sender), direct(alt)
	if sender.IsEmpty() { sender, alt = alt, noJID }
	if !sender.IsEmpty() && (alt.IsEmpty() || alt.Server == sender.Server) {
		if sender.Server == types.DefaultUserServer {
			alt, _ = c.store.LIDMap.GetLIDForPN(ctx, sender)
		} else {
			alt, _ = c.store.LIDMap.GetPNForLID(ctx, sender)
		}
	} else if !sender.IsEmpty() && !alt.IsEmpty() {
		lid, pn := sender, alt
		if pn.Server == types.HiddenUserServer { lid, pn = pn, lid }
		// The receipt/history on the phone may carry only the other alias.
		// Record the mapping in WA's identity store, not the MSN roster.
		_ = c.store.LIDMap.PutLIDMapping(ctx, lid, pn)
	}
	// Prefer the same LID whether the live stanza/phone history uses PN or
	// LID addressing. Names are display data and must never be used as keys.
	if alt.Server == types.HiddenUserServer { sender, alt = alt, sender }
	if text != "" {
		name := first(c.displayName(ctx, peerID{id: sender, alt: alt}, push), "Participante")
		if strings.ContainsAny(name, "\r\n\t") { name = strings.Join(strings.Fields(name), " ") }
		text = name + ": " + text
	}
	return bridge.GroupMessageID(sender.String(), mid), text
}
