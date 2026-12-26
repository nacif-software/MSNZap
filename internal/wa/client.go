// Package wa connects a single local Messenger bridge to a linked WhatsApp device.
package wa

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	_ "modernc.org/sqlite"

	"whatsmsn/internal/bridge"
)

// The scratch importer has no capability to reset the active account, fetch
// its pictures or ask its primary device for messages.
type dataSink interface {
	Upsert(id, name string)
	Import(id, name string, entries []bridge.HistoryEntry) error
	Incoming(id, name, messageID, text string, timestamp time.Time) error
	Merge(fromID, toID string)
}

type Client struct {
	wa    *whatsmeow.Client
	store *sqlstore.Container
	sink dataSink
	primary bridge.Sink
	groupConn groupConnection
	receipts receiptConnection
	media imageConnection
	mediaSession context.Context // direct transfers; revoked on disconnect or relink
	stopMedia context.CancelFunc
	rooms map[types.JID]joinedRoom // authenticated snapshot; protected by eventsMu

	lifecycle       sync.Mutex
	cancel          context.CancelFunc
	workers         sync.WaitGroup
	closed          bool
	status          atomic.Value // string; contains no QR secrets
	historyRequests requestLimits

	// Serialize a logout against imports which are dispatched on separate goroutines.
	eventsMu  sync.Mutex
	localSends sync.Map // WhatsApp IDs in flight until the local receipt is archived
	loggedOut bool
	// Independent of message processing: starting recovery must not wait for
	// a potentially large history import on the primary client.
	ownerMu sync.RWMutex
	owner types.JID
	ownerChanged chan struct{}
}

func Open(ctx context.Context, dir string, sink bridge.Sink) (*Client, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(dir, "whatsapp.db"))
	if err != nil {
		return nil, err
	}
	// Use restrictive permissions on new databases, including when dir already exists.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // Windows drive-letter path in a file URI
	}
	u := url.URL{Scheme: "file", Path: p, RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=secure_delete(1)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	c, err := openStore(ctx, db, sink, "MSNZap") // device name shown under Linked devices on the phone (new links only)
	if err != nil { return nil, err }
	c.primary = sink
	if c.owner.IsEmpty() {
		// The device file may have been removed independently of the roster.
		sink.Reset()
	} else if err := c.savedContacts(ctx); err != nil {
		c.store.Close()
		return nil, fmt.Errorf("loading saved WhatsApp contacts: %w", err)
	}
	return c,nil
}

// openStore owns db. It never resets the roster or reads account data from a
// user store on behalf of another client.
func openStore(ctx context.Context, db *sql.DB, sink dataSink, label string) (*Client,error) {
	db.SetMaxOpenConns(1)
	container := sqlstore.NewWithDB(db, "sqlite3", nil)
	if err := container.Upgrade(ctx); err != nil {
		container.Close()
		return nil, fmt.Errorf("upgrading WhatsApp database: %w", err)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		container.Close()
		return nil, fmt.Errorf("loading WhatsApp device: %w", err)
	}
	w := whatsmeow.NewClient(device, nil)
	w.SetMediaHTTPClient(chatMediaHTTP())
	// Only ACK once the bridge has durably enqueued the text. Retain decrypted
	// events until handled so that a retry survives a consumed Signal ratchet.
	w.SynchronousAck = true
	w.EnableDecryptedEventBuffer = true
	c := &Client{wa:w, groupConn:w, receipts:w, media:w, store:container, sink:sink, owner:device.GetJID(), ownerChanged:make(chan struct{})}
	c.status.Store("Not connected")
	if device.ID == nil {
		if err := setPairingHistory(w, label); err != nil {
			container.Close()
			return nil, fmt.Errorf("preparing WhatsApp registration: %w", err)
		}
	}
	return c, nil
}

func (c *Client) Status() string { return c.status.Load().(string) }

func (c *Client) Start(ctx context.Context, qr func(string)) error {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()
	if c.closed || c.cancel != nil {
		return errors.New("WhatsApp client is already started or closed")
	}
	ctx, c.cancel = context.WithCancel(ctx)
	c.wa.BackgroundEventCtx = ctx
	c.wa.AddEventHandlerWithSuccessStatus(func(evt any) bool { return c.handle(ctx, evt) })
	c.status.Store("Connecting to WhatsApp")
	if c.wa.Store.ID == nil {
		codes, err := c.wa.GetQRChannel(ctx)
		if err != nil {
			c.cancel()
			c.status.Store("Pairing unavailable; restart the bridge")
			return err
		}
		c.workers.Add(1)
		go func() {
			defer c.workers.Done()
			defer qr("")
			for {
				select {
				case <-ctx.Done():
					return
				case item, ok := <-codes:
					if !ok {
						return
					}
					switch item.Event {
					case whatsmeow.QRChannelEventCode:
						c.status.Store("Scan the QR code in WhatsApp → Linked devices")
						qr(item.Code)
					case whatsmeow.QRChannelSuccess.Event:
						return // Connected is emitted after the post-pairing reconnect.
					case whatsmeow.QRChannelTimeout.Event:
						c.status.Store("Pairing expired; restart the bridge to pair again")
						return
					default:
						c.status.Store("Pairing failed; restart the bridge to pair again")
						return
					}
				}
			}
		}()
	}
	if err := c.wa.ConnectContext(ctx); err != nil {
		c.cancel()
		c.status.Store("Connection failed; restart the bridge to retry")
		return err
	}
	return nil
}

func (c *Client) Close() {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	if c.cancel != nil {
		c.cancel()
	}
	c.wa.Disconnect() // Never log out just because the process is stopping.
	c.wa.RemoveEventHandlers()
	c.eventsMu.Lock()
	c.changeOwner(types.EmptyJID)
	c.eventsMu.Unlock()
	c.workers.Wait()
	c.store.Close()
	c.status.Store("Stopped")
}

func (c *Client) handle(ctx context.Context, evt any) bool {
	c.eventsMu.Lock()
	defer c.eventsMu.Unlock()
	if _, logout := evt.(*events.LoggedOut); logout {
		if !c.loggedOut {
			c.loggedOut = true
			c.changeOwner(types.EmptyJID)
			c.primary.Reset()
		}
		c.status.Store("Device unlinked; restart the bridge to pair again")
		return true
	}
	if c.loggedOut || ctx.Err() != nil {
		return false
	}
	switch e := evt.(type) {
	case *events.Connected:
		c.dropGroupGrants()
		c.status.Store("Connected to WhatsApp")
		if err := c.refreshGroups(ctx); err != nil {
			c.status.Store("Connected; WhatsApp group roster unavailable")
			return false
		}
	case *events.JoinedGroup:
		// A delayed join notice (e.g. offline catch-up) is not a fresh grant.
		return c.refreshGroups(ctx) == nil
	case *events.GroupInfo:
		return c.groupChange(ctx, e)
	case *events.OfflineSyncCompleted:
		if c.rooms == nil { return c.refreshGroups(ctx) == nil }
	case *events.PairSuccess:
		c.changeOwner(e.ID)
		c.status.Store("Linked; connecting to WhatsApp")
	case *events.Disconnected:
		if c.wa.Store.ID != nil {
			c.status.Store("Disconnected; reconnecting to WhatsApp")
		}
		return c.invalidateGroups() == nil
	case events.PermanentDisconnect:
		c.status.Store("WhatsApp disconnected: " + e.PermanentDisconnectDescription())
		return c.invalidateGroups() == nil
	case *events.Message:
		return c.message(ctx, e)
	case *events.Receipt:
		return c.phoneRead(e)
	case *events.HistorySync:
		return c.history(ctx, e.Data)
	case *events.Contact:
		c.contact(ctx, e)
	case *events.AppStateSyncComplete:
		if e.Name == appstate.WAPatchCriticalUnblockLow {
			if err := c.savedContacts(ctx); err != nil {
				c.status.Store("Could not import saved contacts; restart the bridge")
				return false
			}
		}
	case *events.Picture:
		if e.JID.Server == types.GroupServer {
			if _, ok := c.rooms[e.JID]; ok && c.authenticatedGroups() {
				c.primary.PictureChanged(e.JID.String())
			}
			return true
		}
		if p := c.peer(ctx, e.JID, noJID); p.valid() {
			c.primary.PictureChanged(p.id.String())
		}
	}
	return true
}

// A linked-device echo can arrive before SendMessage returns its receipt.
// After the receipt commits, the history key suppresses any later echo.
func (c *Client) localSend() whatsmeow.SendRequestExtra {
	id := c.wa.GenerateMessageID()
	c.localSends.Store(id, struct{}{})
	return whatsmeow.SendRequestExtra{ID: id}
}

func (c *Client) Send(ctx context.Context, id, text string) error {
	if text == "" {
		return errors.New("empty WhatsApp message")
	}
	if j := groupJID(id); !j.IsEmpty() {
		return c.sendGroup(ctx, j, text)
	}
	jid, err := c.target(id)
	if err != nil {
		return err
	}
	req := c.localSend()
	defer c.localSends.Delete(req.ID)
	sent, err := c.wa.SendMessage(ctx, jid, &waE2E.Message{Conversation: &text}, req)
	if err != nil {
		return err
	}
	return c.confirmedSend(id, text, sent)
}

func (c *Client) confirmedSend(id, text string, sent whatsmeow.SendResponse) error {
	c.eventsMu.Lock()
	defer c.eventsMu.Unlock()
	if c.loggedOut {
		return errors.New("device unlinked while sending")
	}
	if sent.ID == "" || sent.Timestamp.IsZero() { return errors.New("WhatsApp direct send lacks a server receipt") }
	// Use the ID and timestamp of the server ACK. A later device echo or
	// history sync will carry the same key; a failed send never gets here.
	return c.sink.Import(id, "", []bridge.HistoryEntry{{MessageID: sent.ID, Text: text, Timestamp: sent.Timestamp, Outbound: true}})
}

// changeOwner invalidates outstanding recovery grants, even if the phone
// later assigns the exact same device JID again. Caller holds eventsMu.
func (c *Client) changeOwner(j types.JID) {
	_ = c.invalidateGroups()
	c.ownerMu.Lock()
	defer c.ownerMu.Unlock()
	close(c.ownerChanged)
	c.ownerChanged = make(chan struct{})
	c.owner = j
}
