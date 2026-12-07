package wa

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

const maxPhotoBytes = 2 << 20

// There is no need to send app cookies or authentication headers to the CDN.
// Do not follow redirects out of the WhatsApp-returned URL's trust boundary.
var photoHTTP = &http.Client{
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
}

func photoURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err == nil && u.Scheme == "https" && u.User == nil && u.Opaque == "" && u.Port() == "" {
		host := strings.ToLower(u.Hostname())
		if strings.HasSuffix(host, ".whatsapp.net") || strings.HasSuffix(host, ".fbcdn.net") {
			return u, nil
		}
	}
	return nil, errors.New("untrusted WhatsApp photo URL")
}

func (c *Client) Photo(ctx context.Context, id string) ([]byte, error) {
	if j := groupJID(id); !j.IsEmpty() {
		grant, err := c.groupGrant(j, false)
		if err != nil {
			return nil, err
		}
		ctx, cancel := withGrant(ctx, grant)
		defer cancel()
		data, err := c.profilePhoto(ctx, j)
		if current, currentErr := c.groupGrant(j, false); currentErr != nil || current != grant {
			return nil, errGroupUnavailable
		}
		return data, err
	}
	jid, err := c.target(id)
	if err != nil {
		return nil, err
	}
	return c.profilePhoto(ctx, jid)
}

// OwnPhoto does not accept an address: only the authenticated main session
// can resolve its own user tile. This never adds a contact or enables self-chat.
func (c *Client) OwnPhoto(ctx context.Context) ([]byte, error) {
	return c.withPhotoOwner(ctx, func() bool {
		return c.wa.IsLoggedIn() && c.wa.IsConnected()
	}, c.profilePhoto)
}

func (c *Client) withPhotoOwner(ctx context.Context, authenticated func() bool, fetch func(context.Context, types.JID) ([]byte, error)) ([]byte, error) {
	if c.primary == nil || !authenticated() {
		return nil, whatsmeow.ErrNotLoggedIn
	}
	c.ownerMu.RLock()
	owner, generation := direct(c.owner), c.ownerChanged
	c.ownerMu.RUnlock()
	if owner.Server != types.DefaultUserServer {
		return nil, whatsmeow.ErrNotLoggedIn
	}
	data, err := fetch(ctx, owner)
	// The signed CDN fetch can outlive its WhatsApp connection. Never
	// publish bytes from a previous link, even if the same number re-paired.
	if !authenticated() {
		return nil, whatsmeow.ErrNotLoggedIn
	}
	c.ownerMu.RLock()
	defer c.ownerMu.RUnlock()
	if c.ownerChanged != generation {
		return nil, whatsmeow.ErrNotLoggedIn
	}
	return data, err
}

func (c *Client) profilePhoto(ctx context.Context, jid types.JID) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	params := whatsmeow.GetProfilePictureParams{Preview: true}
	if jid.Server == types.GroupServer {
		c.eventsMu.Lock()
		params.IsCommunity = c.rooms[jid].parent
		c.eventsMu.Unlock()
	}
	info, err := c.wa.GetProfilePictureInfo(ctx, jid, &params)
	if errors.Is(err, whatsmeow.ErrProfilePictureNotSet) || errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized) {
		return nil, nil // Authoritatively absent/private; wait for a picture change.
	}
	if err != nil {
		return nil, err
	}
	if info == nil {
		return nil, nil
	}
	u, err := photoURL(info.URL)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("invalid WhatsApp photo request")
	}
	res, err := photoHTTP.Do(req)
	if err != nil {
		// Don't expose the signed CDN URL in a client-visible error.
		return nil, errors.New("could not download WhatsApp photo")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("WhatsApp photo response: HTTP %d", res.StatusCode)
	}
	if res.ContentLength > maxPhotoBytes {
		return nil, errors.New("WhatsApp photo exceeds size limit")
	}
	return readPhoto(res.Body)
}

func readPhoto(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxPhotoBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxPhotoBytes {
		return nil, errors.New("WhatsApp photo exceeds size limit")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || (format != "jpeg" && format != "png") || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 1024 || cfg.Height > 1024 {
		return nil, errors.New("unsupported WhatsApp preview image")
	}
	// MSNP type 3 is a static PNG user tile. Re-encode decoded pixels, never
	// hand a remote image container or its metadata to the legacy client.
	pixels, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, errors.New("damaged WhatsApp preview image")
	}
	var safe bytes.Buffer
	if err := png.Encode(&safe, userTile(pixels)); err != nil {
		return nil, err
	}
	return safe.Bytes(), nil
}

// Center crop without stretching a rectangular WhatsApp preview. Area
// averaging avoids discarding all but one source pixel when downsampling.
func userTile(src image.Image) image.Image {
	const size = 96
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	x0, y0 := b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		top := y0 + y*side/size
		bottom := max(top+1, y0+(y+1)*side/size)
		for x := range size {
			left := x0 + x*side/size
			right := max(left+1, x0+(x+1)*side/size)
			var red, green, blue uint32
			for sy := top; sy < bottom; sy++ {
				for sx := left; sx < right; sx++ {
					r, g, b, a := src.At(sx, sy).RGBA()
					// RGBA returns premultiplied components. Composite on white so
					// even a noisy transparent image fits in a 96x96 RGB8 tile.
					white := 0xffff - a
					red += r + white
					green += g + white
					blue += b + white
				}
			}
			div := uint32((right-left)*(bottom-top)) * 257
			dst.SetRGBA(x, y, color.RGBA{R: uint8(red / div), G: uint8(green / div), B: uint8(blue / div), A: 255})
		}
	}
	return dst
}
