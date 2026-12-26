package wa

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"whatsmsn/internal/bridge"
)

var errImage = errors.New("WhatsApp media transfer unavailable")

const maxImagePath = 4096

type imageConnection interface {
	Download(context.Context, whatsmeow.DownloadableMessage) ([]byte, error)
	Upload(context.Context, []byte, whatsmeow.MediaType) (whatsmeow.UploadResponse, error)
}

// The SDK selects the host from its authenticated media connection, checks the
// encrypted hash/HMAC, decrypts, then checks the plaintext hash. Bound its
// underlying ReadAll as well: a sender's asserted plaintext length is not a
// response limit. Unrelated history downloads do not inherit this limit.
type imageBodyLimit struct{}
type mediaTransport struct{ http.RoundTripper }

func (t mediaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.RoundTripper.RoundTrip(req)
	if n, ok := req.Context().Value(imageBodyLimit{}).(int64); ok && err == nil {
		if res.ContentLength > n {
			res.Body.Close()
			return nil, errImage
		}
		res.Body = http.MaxBytesReader(nil, res.Body, n)
	}
	return res, err
}

func chatMediaHTTP() *http.Client {
	return &http.Client{Transport: mediaTransport{http.DefaultTransport}, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.Context().Value(imageBodyLimit{}) != nil || len(via) >= 10 {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

type mediaPart interface {
	whatsmeow.DownloadableMessage
	GetFileLength() uint64
	GetMimetype() string
	GetViewOnce() bool
	GetContextInfo() *waE2E.ContextInfo
}

type attachment struct {
	part    mediaPart
	field   protoreflect.Name
	label   string
	caption string
}

func chatMedia(m *waE2E.Message) attachment {
	switch {
	case m.GetImageMessage() != nil:
		return attachment{m.ImageMessage, "imageMessage", "Foto", m.ImageMessage.GetCaption()}
	case m.GetAudioMessage() != nil:
		label := "Áudio"
		if m.AudioMessage.GetPTT() {
			label = "Mensagem de voz"
		}
		return attachment{m.AudioMessage, "audioMessage", label, ""}
	case m.GetVideoMessage() != nil:
		return attachment{m.VideoMessage, "videoMessage", "Vídeo", m.VideoMessage.GetCaption()}
	case m.GetPtvMessage() != nil:
		return attachment{m.PtvMessage, "ptvMessage", "Mensagem de vídeo", m.PtvMessage.GetCaption()}
	case m.GetInstantVideoMessage() != nil:
		return attachment{m.InstantVideoMessage, "instantVideoMessage", "Mensagem de vídeo", m.InstantVideoMessage.GetCaption()}
	}
	return attachment{}
}

// Accept exactly one content field; the proto isn't a oneof. Never interpret a
// nested attachment (control, edit, reaction, private wrapper) as a send.
func (a attachment) regular(e *events.Message) bool {
	if (!e.Info.IsFromMe && e.Info.DeviceSentMeta != nil) || e.Info.Category != "" || (e.Info.StanzaTag != "" && e.Info.StanzaTag != "message") || e.Info.Multicast || e.NewsletterMeta != nil || e.IsEdit || e.IsViewOnce || e.IsViewOnceV2 || e.IsViewOnceV2Extension || e.IsSpoiler || e.IsBotInvoke || e.IsLottieSticker || e.IsAudioSticker || e.IsGroupMentioned || e.IsDocumentWithCaption {
		return false
	}
	raw := e.RawMessage
	if e.Info.IsFromMe && raw.GetDeviceSentMessage() != nil {
		raw = raw.GetDeviceSentMessage().GetMessage()
	}
	if raw != nil && raw != e.Message && !(e.IsEphemeral && raw.GetEphemeralMessage().GetMessage() == e.Message) {
		return false
	}
	if mc := e.Message.GetMessageContextInfo(); mc.GetMessageAddOnDurationInSecs() != 0 || mc.GetMessageAssociation() != nil || mc.GetLimitSharing() != nil || mc.GetLimitSharingV2() != nil {
		return false
	}
	msg := e.Message.ProtoReflect()
	plain := !a.part.GetViewOnce() && len(msg.GetUnknown()) == 0
	msg.Range(func(f protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		plain = plain && (f.Name() == a.field || f.Name() == "messageContextInfo")
		return plain
	})
	return plain
}

func (a attachment) disappearing(e *events.Message) bool {
	ci := a.part.GetContextInfo()
	return e.IsEphemeral || ci.GetExpiration() != 0 || ci.GetEphemeralSettingTimestamp() != 0 || len(ci.GetEphemeralSharedSecret()) != 0 || ci.GetDisappearingMode() != nil
}

func mediaType(m string) whatsmeow.MediaType {
	switch {
	case strings.HasPrefix(m, "image/"):
		return whatsmeow.MediaImage
	case strings.HasPrefix(m, "audio/"):
		return whatsmeow.MediaAudio
	case strings.HasPrefix(m, "video/"):
		return whatsmeow.MediaVideo
	}
	return ""
}

func validMediaLocator(m *waE2E.ImageMessage) bool {
	if m.GetFileLength() == 0 || m.GetFileLength() > uint64(bridge.MediaLimit(m.GetMimetype())) || len(m.MediaKey) != 32 || len(m.FileSHA256) != sha256.Size || len(m.FileEncSHA256) != sha256.Size || bytes.Equal(m.FileSHA256, m.FileEncSHA256) {
		return false
	}
	s := m.GetDirectPath()
	if len(s) > maxImagePath || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\\#\r\n") {
		return false
	}
	u, err := url.ParseRequestURI(s)
	return err == nil && u.Host == "" && u.Path != "/" && path.Clean(u.Path) == u.Path && !strings.ContainsRune(u.Path, '\\')
}

// Keep the existing image-ref wire format for all media. Only these six
// fields survive storage; the canonical MIME selects the SDK decryption key
// family. Never retain the original message, URL, caption, quote or thumbnail.
func mediaRef(p mediaPart) ([]byte, string) {
	if len(p.GetMimetype()) > 256 {
		return nil, ""
	}
	kind, params, err := mime.ParseMediaType(p.GetMimetype())
	if err != nil || mediaType(kind) != whatsmeow.GetMediaType(p) {
		return nil, ""
	}
	if codec := params["codecs"]; kind == "audio/ogg" && codec != "" && !strings.EqualFold(codec, "opus") {
		return nil, ""
	}
	m := &waE2E.ImageMessage{
		Mimetype: &kind, DirectPath: new(p.GetDirectPath()), FileLength: new(p.GetFileLength()),
		MediaKey: p.GetMediaKey(), FileSHA256: p.GetFileSHA256(), FileEncSHA256: p.GetFileEncSHA256(),
	}
	if !validMediaLocator(m) {
		return nil, ""
	}
	b, err := proto.Marshal(m)
	if err != nil {
		return nil, ""
	}
	return b, kind
}

// Reconstruct from the allowlist even for previously stored refs. Downloads
// must use DirectPath, and whatsmeow derives the keys from the concrete type.
func typedMedia(m *waE2E.ImageMessage) mediaPart {
	switch mediaType(m.GetMimetype()) {
	case whatsmeow.MediaAudio:
		return &waE2E.AudioMessage{
			Mimetype: m.Mimetype, DirectPath: m.DirectPath, FileLength: m.FileLength,
			MediaKey: m.MediaKey, FileSHA256: m.FileSHA256, FileEncSHA256: m.FileEncSHA256,
		}
	case whatsmeow.MediaVideo:
		return &waE2E.VideoMessage{
			Mimetype: m.Mimetype, DirectPath: m.DirectPath, FileLength: m.FileLength,
			MediaKey: m.MediaKey, FileSHA256: m.FileSHA256, FileEncSHA256: m.FileEncSHA256,
		}
	default:
		return &waE2E.ImageMessage{
			Mimetype: m.Mimetype, DirectPath: m.DirectPath, FileLength: m.FileLength,
			MediaKey: m.MediaKey, FileSHA256: m.FileSHA256, FileEncSHA256: m.FileEncSHA256,
		}
	}
}

type imageGrant struct {
	peer  types.JID
	owner string
	epoch <-chan struct{}
	grant context.Context
}

// Caller holds eventsMu. Resolve a canonical target without creating buddies
// or granting group rights from media metadata. A read-only room can receive.
func (c *Client) imageGrant(id string, write bool) (imageGrant, error) {
	if !c.authenticatedGroups() {
		return imageGrant{}, errImage
	}
	j := groupJID(id)
	var grant context.Context
	if j.IsEmpty() {
		j = parse(id)
		if j.IsEmpty() || j.String() != id || c.self(j) {
			return imageGrant{}, errImage
		}
		if c.mediaSession == nil {
			c.mediaSession, c.stopMedia = context.WithCancel(context.Background())
		}
		grant = c.mediaSession
	} else {
		r, ok := c.rooms[j]
		if !ok || r.disappearing || (write && !r.state().Writable) {
			return imageGrant{}, errImage
		}
		grant = r.grant
	}
	return imageGrant{peer: j, owner: c.owner.String(), epoch: c.ownerChanged, grant: grant}, nil
}

func (c *Client) startImage(id string, write bool) (imageGrant, error) {
	c.eventsMu.Lock()
	defer c.eventsMu.Unlock()
	return c.imageGrant(id, write)
}

func (c *Client) DownloadImage(ctx context.Context, ownerID, peerID string, ref []byte) ([]byte, error) {
	g, err := c.startImage(peerID, false)
	if err != nil || g.owner != ownerID || len(ref) > maxImagePath+256 {
		return nil, errImage
	}
	var m waE2E.ImageMessage
	if proto.Unmarshal(ref, &m) != nil || !validMediaLocator(&m) {
		return nil, errImage
	}
	ctx, cancel := withGrant(ctx, g.grant)
	defer cancel()
	ctx, deadline := context.WithTimeout(ctx, 45*time.Second)
	defer deadline()
	// AES-CBC (PKCS#7) plus the ten-byte authentication tag.
	n := int64(m.GetFileLength())
	ctx = context.WithValue(ctx, imageBodyLimit{}, (n/16+1)*16+10)
	if ctx.Err() != nil {
		return nil, errImage
	}
	b, err := c.media.Download(ctx, typedMedia(&m))
	if err != nil || ctx.Err() != nil || int64(len(b)) != n || sha256.Sum256(b) != *(*[32]byte)(m.FileSHA256) || bridge.MediaMIME(b) != m.GetMimetype() {
		return nil, errImage
	}
	c.eventsMu.Lock()
	defer c.eventsMu.Unlock()
	if now, err := c.imageGrant(peerID, false); err != nil || now != g || ctx.Err() != nil {
		return nil, errImage
	}
	return b, nil
}

func (c *Client) SendImage(ctx context.Context, id string, data []byte) error {
	g, err := c.startImage(id, true)
	if err != nil {
		return err
	}
	if !bridge.ReplyOwnerMatches(ctx, g.owner, g.epoch) {
		return errImage
	}
	ctx, cancel := withGrant(ctx, g.grant)
	defer cancel()
	ctx, deadline := context.WithTimeout(ctx, time.Minute)
	defer deadline()
	kind := bridge.MediaMIME(data)
	if kind == "" {
		return errImage
	}
	typ := mediaType(kind)
	var width, height uint32
	if typ == whatsmeow.MediaImage {
		// Hub.SendImage already validated all pixels. Read only the header.
		cfg, _, err := bridge.ChatImageConfig(data)
		if err != nil {
			return err
		}
		width, height = uint32(cfg.Width), uint32(cfg.Height)
	}
	if now, err := c.startImage(id, true); err != nil || now != g || ctx.Err() != nil {
		return errImage
	}
	u, err := c.media.Upload(ctx, data, typ)
	if err != nil {
		return errImage
	}
	m := &waE2E.ImageMessage{Mimetype: &kind, DirectPath: &u.DirectPath, MediaKey: u.MediaKey, FileLength: &u.FileLength, FileSHA256: u.FileSHA256, FileEncSHA256: u.FileEncSHA256}
	if !validMediaLocator(m) || u.FileLength != uint64(len(data)) || sha256.Sum256(data) != *(*[32]byte)(u.FileSHA256) {
		return errImage
	}
	msg := &waE2E.Message{}
	switch p := typedMedia(m).(type) {
	case *waE2E.ImageMessage:
		p.URL, p.Width, p.Height = &u.URL, &width, &height
		msg.ImageMessage = p
	case *waE2E.AudioMessage:
		p.URL = &u.URL
		if kind == "audio/ogg" {
			p.Mimetype, p.PTT = new("audio/ogg; codecs=opus"), new(true)
		}
		msg.AudioMessage = p
	case *waE2E.VideoMessage:
		p.URL = &u.URL
		msg.VideoMessage = p
	}
	if now, err := c.startImage(id, true); err != nil || now != g || ctx.Err() != nil {
		return errImage
	}
	req := c.localSend()
	defer c.localSends.Delete(req.ID)
	req.CheckPermissions = g.peer.Server == types.GroupServer
	sent, err := c.groupConn.SendMessage(ctx, g.peer, msg, req)
	if err != nil || sent.ID == "" || sent.Timestamp.IsZero() {
		return errImage
	}
	c.eventsMu.Lock()
	defer c.eventsMu.Unlock()
	if now, err := c.imageGrant(id, true); err != nil || now != g {
		return errImage
	}
	mid := sent.ID
	if g.peer.Server == types.GroupServer {
		mid = bridge.GroupMessageID("", mid)
	}
	return c.sink.Import(id, "", []bridge.HistoryEntry{{MessageID: mid, Text: labeled(chatMedia(msg).label, ""), Timestamp: sent.Timestamp, Outbound: true}})
}
