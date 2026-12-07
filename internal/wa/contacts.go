package wa

import (
	"context"
	"errors"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

var noJID = types.EmptyJID

// Normalize hosted, legacy and device-specific addresses before comparing them.
// A numeric LID is not a phone number: don't synthesize a PN for an unknown LID.
func direct(j types.JID) types.JID {
	switch j.Server {
	case types.HostedServer, types.LegacyUserServer:
		j.Server = types.DefaultUserServer
	case types.HostedLIDServer:
		j.Server = types.HiddenUserServer
	case types.DefaultUserServer, types.HiddenUserServer:
	default:
		return noJID
	}
	if j.User == "" || j.User == "0" || j.Integrator != 0 {
		return noJID
	}
	for i := range len(j.User) {
		if j.User[i] < '0' || j.User[i] > '9' {
			return noJID
		}
	}
	return j.ToNonAD()
}

func parse(s string) types.JID {
	// ParseJID accepts inputs with trailing @segments. Network-facing identifiers
	// must name exactly one JID, not merely start with something that looks like one.
	if strings.Count(s, "@") != 1 {
		return noJID
	}
	j, err := types.ParseJID(s)
	if err != nil {
		return noJID
	}
	return direct(j)
}

func (c *Client) self(j types.JID) bool {
	return !j.IsEmpty() && (j == direct(c.wa.Store.GetJID()) || j == direct(c.wa.Store.GetLID()))
}

func (c *Client) target(id string) (types.JID, error) {
	j := parse(id)
	if j.IsEmpty() || c.self(j) {
		return noJID, errors.New("not a direct WhatsApp contact")
	}
	if !c.wa.IsLoggedIn() {
		return noJID, whatsmeow.ErrNotLoggedIn
	}
	return j, nil
}

type peerID struct{ id, alt types.JID }

func (p peerID) valid() bool { return !p.id.IsEmpty() }

func (c *Client) peer(ctx context.Context, j, alt types.JID) peerID {
	j, alt = direct(j), direct(alt)
	if j.IsEmpty() || c.self(j) || c.self(alt) {
		return peerID{}
	}
	if alt.IsEmpty() || alt.Server == j.Server {
		if j.Server == types.HiddenUserServer {
			alt, _ = c.store.LIDMap.GetPNForLID(ctx, j)
		} else {
			alt, _ = c.store.LIDMap.GetLIDForPN(ctx, j)
		}
	}
	if alt.IsEmpty() {
		return peerID{id: j}
	}
	if c.self(alt) {
		return peerID{}
	}
	if j.Server == types.HiddenUserServer {
		j, alt = alt, j
	}
	// The device-store cache avoids writing mappings that are already known.
	// Store explicit history/contact aliases too: whatsmeow's own async
	// history storage can race the HistorySync event.
	_ = c.store.LIDMap.PutLIDMapping(ctx, alt, j)
	c.sink.Merge(alt.String(), j.String())
	return peerID{id: j, alt: alt}
}

func (c *Client) recordPeer(ctx context.Context, primary types.JID, pn, lid string) peerID {
	if direct(primary).Server == types.HiddenUserServer {
		return c.peer(ctx, primary, parse(pn))
	}
	return c.peer(ctx, primary, parse(lid))
}

func first(values ...string) string {
	for _, s := range values {
		if v := strings.TrimSpace(s); v != "" {
			return v
		}
	}
	return ""
}

func (c *Client) displayName(ctx context.Context, p peerID, hint string) string {
	// The phone owner's address book wins over a sender-controlled push name,
	// including when the name and the message were indexed by different JIDs.
	var secondary string
	if s := c.wa.Store.Contacts; s != nil {
		for _, j := range [...]types.JID{p.id, p.alt} {
			if j.IsEmpty() {
				continue
			}
			n, err := s.GetContact(ctx, j)
			if err != nil {
				continue
			}
			if name := first(n.FullName, n.FirstName); name != "" {
				return name
			}
			secondary = first(secondary, n.BusinessName, n.PushName)
		}
	}
	return first(hint, secondary)
}

func (c *Client) savedContacts(ctx context.Context) error {
	all, err := c.wa.Store.Contacts.GetAllContacts(ctx)
	if err != nil {
		return err
	}
	for j, info := range all {
		// GetAllContacts also has push names learned in groups. They don't
		// establish a direct chat and must not become Messenger buddies.
		if name := first(info.FullName, info.FirstName); name != "" {
			if p := c.peer(ctx, j, noJID); p.valid() {
				c.sink.Upsert(p.id.String(), name)
			}
		}
	}
	return nil
}

func (c *Client) contact(ctx context.Context, e *events.Contact) {
	if e.Action == nil {
		// Unsaving doesn't mean the direct chat was deleted.
		return
	}
	if p := c.recordPeer(ctx, e.JID, e.Action.GetPnJID(), e.Action.GetLidJID()); p.valid() {
		c.sink.Upsert(p.id.String(), first(e.Action.GetFullName(), e.Action.GetFirstName(), e.Action.GetUsername()))
	}
}
