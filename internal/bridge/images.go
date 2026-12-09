package bridge

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"time"
)

const MaxChatImageBytes = 8 << 20
const offerLifetime = 7 * 24 * time.Hour
const imageSchema = `CREATE TABLE IF NOT EXISTS image_offers(key TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(16)))),owner TEXT NOT NULL,peer TEXT NOT NULL,ref BLOB NOT NULL,size INTEGER NOT NULL,mime TEXT NOT NULL,expires INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS image_peer ON image_offers(peer);CREATE INDEX IF NOT EXISTS image_expiry ON image_offers(expires);`

type ImageOffer struct {
	Key, Name string
	Size      int64
}
type incomingImage struct {
	ref     []byte
	size    int64
	mime    string
	expires int64
}

func imageExt(m string) string {
	switch m {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	}
	return ""
}

// ChatImageConfig checks the byte and pixel budgets before decoder allocation.
func ChatImageConfig(data []byte) (image.Config, string, error) {
	if len(data) == 0 || len(data) > MaxChatImageBytes {
		return image.Config{}, "", errors.New("image must be at most 8 MiB")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	mime := "image/" + format
	if err != nil || imageExt(mime) == "" || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > 24_000_000 {
		return image.Config{}, "", errors.New("unsupported image format or dimensions")
	}
	return cfg, mime, nil
}

// Decode as well as checking the header: a truncated image is not a successful transfer.
func ValidateChatImage(data []byte) (string, error) {
	_, mime, err := ChatImageConfig(data)
	if err != nil {
		return "", err
	}
	if _, _, err = image.Decode(bytes.NewReader(data)); err != nil {
		return "", errors.New("incomplete or damaged image")
	}
	return mime, nil
}

func (h *Hub) IncomingImage(id, name, mid, text string, stamp time.Time, target ReadTarget, ref []byte, size int64, mime string) error {
	if len(ref) == 0 || len(ref) > 16<<10 || size <= 0 || size > MaxChatImageBytes || imageExt(mime) == "" || target.OwnerID == "" || target.ChatID != id || target.MessageID == "" {
		return errors.New("invalid incoming image offer")
	}
	now := time.Now()
	expires := stamp.Add(offerLifetime)
	if !expires.After(now) {
		return h.IncomingWithReadTarget(id, name, mid, text, stamp, target)
	}
	if stamp.After(now) {
		expires = now.Add(offerLifetime)
	}
	return h.ingest(id, name, []HistoryEntry{{MessageID: mid, Text: text, Timestamp: stamp}}, &target, &incomingImage{ref, size, mime, expires.Unix()})
}

func storeImage(tx *sql.Tx, peer, owner string, img *incomingImage) error {
	_, err := tx.Exec(`INSERT INTO image_offers(owner,peer,ref,size,mime,expires) VALUES(?,?,?,?,?,?)`, owner, peer, img.ref, img.size, img.mime, img.expires)
	return err
}

// Called with hub.mu held and no open rows on the single SQL connection.
func (h *Hub) pendingImages(events []Event) []Event {
	rows, err := h.db.Query(`SELECT r.id,r.email,r.name,r.last_outbound,r.group_grant,i.key,i.size,i.mime,i.expires FROM image_offers i JOIN roster r ON r.id=i.peer WHERE i.expires>? AND (r.id NOT GLOB '*@g.us' OR r.group_grant<>0) ORDER BY i.rowid`, time.Now().Unix())
	if err != nil {
		h.fail(err)
		return events
	}
	defer rows.Close()
	for rows.Next() {
		e := Event{Kind: "image"}
		var ms int64
		var grant groupGrant
		var mime string
		var expires int64
		if err := rows.Scan(&e.Contact.ID, &e.Contact.Email, &e.Contact.Name, &ms, &grant, &e.Image.Key, &e.Image.Size, &mime, &expires); err != nil {
			h.fail(err)
			return events
		}
		e.Sent = time.Unix(expires, 0).Add(-offerLifetime) // expires = WhatsApp timestamp + offerLifetime
		if ms != 0 {
			e.Contact.LastOutbound = time.UnixMilli(ms)
		}
		e.Contact.applyGroupGrant(grant)
		e.Image.Name = "WhatsApp-" + e.Image.Key + imageExt(mime)
		e.MessageID = e.Image.Key
		events = append(events, e)
	}
	h.fail(rows.Err())
	return events
}

type imageDownloader interface {
	DownloadImage(context.Context, string, string, []byte) ([]byte, error)
}

func (h *Hub) FetchImage(ctx context.Context, id, key string) ([]byte, error) {
	h.mu.Lock()
	tr, peer, err := h.routeLocked(id, false)
	session := h.readSession
	var owner, mime string
	var ref []byte
	var size int64
	if err == nil {
		err = h.db.QueryRowContext(ctx, `SELECT owner,mime,ref,size FROM image_offers WHERE peer=? AND key=? AND expires>?`, peer, key, time.Now().Unix()).Scan(&owner, &mime, &ref, &size)
	}
	h.mu.Unlock()
	if err != nil {
		return nil, err
	}
	provider, ok := tr.(imageDownloader)
	if !ok {
		return nil, errors.New("image transport unavailable")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(session, cancel)
	defer stop()
	data, err := provider.DownloadImage(ctx, owner, peer, ref)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != size {
		return nil, errors.New("unexpected image size")
	}
	actual, err := ValidateChatImage(data)
	if err != nil || actual != mime {
		return nil, errors.New("invalid WhatsApp image")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || session.Err() != nil || ctx.Err() != nil {
		return nil, errors.New("image session ended")
	}
	var exists bool
	if err = h.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM image_offers WHERE key=? AND peer=? AND expires>?)`, key, peer, time.Now().Unix()).Scan(&exists); err != nil || !exists {
		return nil, errors.New("image offer is no longer active")
	}
	return data, nil
}
func (h *Hub) FinishImage(id, key string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := h.db.Exec(`DELETE FROM image_offers WHERE peer=`+canonical+` AND key=?2`, id, key)
	return err
}

func (h *Hub) SendImage(ctx context.Context, id string, data []byte) error {
	if _, err := ValidateChatImage(data); err != nil {
		return err
	}
	return h.sendReply(ctx, id, func(ctx context.Context, tr Transport, peer string) error {
		p, ok := tr.(interface {
			SendImage(context.Context, string, []byte) error
		})
		if !ok {
			return errors.New("image transport unavailable")
		}
		return p.SendImage(ctx, peer, data)
	})
}
