// Package wlmhistory imports available direct-chat text as read history, not as
// notification/switchboard deliveries. It targets English WLM 14.0.8117.0416.
package wlmhistory

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"whatsmsn/internal/bridge"
)

const account = "me@whatsmsn.invalid"

var (
	ErrDisabled    = errors.New("enable both message history options in Messenger for the local bridge account first")
	ErrRunning     = errors.New("exit Messenger, including its notification-area icon, before importing history")
	ErrUnsupported = errors.New("native Messenger history is available on Windows only")
)

const localName = "WhatsMSN"

// The WLM 14.0.8117 filename builder appends an unsigned decimal Passport
// hash of the complete lowercase address to its local part (not its PUID).
func passportID(email string) uint32 {
	var h uint32
	for _, c := range strings.ToLower(email) {
		h = h*101 + uint32(c)
	} // Bridge identities are ASCII.
	return h
}
func filename(email string) (string, error) {
	local, domain, ok := strings.Cut(email, "@")
	if !ok || domain != "wa.invalid" || len(local) != 32 {
		return "", errors.New("unexpected bridge contact alias")
	}
	if _, err := hex.DecodeString(local); err != nil {
		return "", errors.New("invalid bridge contact alias")
	}
	return local + strconv.FormatUint(uint64(passportID(email)), 10) + ".xml", nil
}

const newLog = "<?xml version=\"1.0\"?>\r\n<?xml-stylesheet type=\"text/xsl\" href=\"MessageLog.xsl\"?>\r\n<Log FirstSessionID=\"1\" LastSessionID=\"1\"></Log>"
const stampLayout = "2006-01-02T15:04:05.000Z"

type person struct {
	Name string `xml:"FriendlyName,attr"`
}
type party struct {
	User person `xml:"User"`
}
type body struct {
	Style string `xml:"Style,attr,omitempty"`
	Text  string `xml:",chardata"`
}
type message struct {
	XMLName xml.Name `xml:"Message"`
	Date    string   `xml:"Date,attr"`
	Time    string   `xml:"Time,attr"`
	Stamp   string   `xml:"DateTime,attr"`
	Session int      `xml:"SessionID,attr"`
	ID      string   `xml:"WhatsMSNID,attr,omitempty"`
	From    party
	To      party
	Text    body
}

func attr(s xml.StartElement, key string) string {
	for _, a := range s.Attr {
		if a.Name.Space == "" && a.Name.Local == key {
			return a.Value
		}
	}
	return ""
}

// Decode only UTF-8 and the BOM-marked UTF-16 formats written by MSXML. Keep
// the original encoding and every pre-existing element, including file events,
// original fonts, unrecognized attributes, and comments; don't round-trip a
// user's existing history through a lossy XML struct.
func unpack(b []byte) ([]byte, func([]byte) []byte, error) {
	var order binary.ByteOrder
	if bytes.HasPrefix(b, []byte{0xff, 0xfe}) {
		order = binary.LittleEndian
	} else if bytes.HasPrefix(b, []byte{0xfe, 0xff}) {
		order = binary.BigEndian
	}
	if order == nil {
		if !utf8.Valid(b) {
			return nil, nil, errors.New("unrecognized native history encoding")
		}
		return b, func(p []byte) []byte { return p }, nil
	}
	if len(b)%2 != 0 {
		return nil, nil, errors.New("incomplete UTF-16 history")
	}
	u := make([]uint16, (len(b)-2)/2)
	for i := range u {
		u[i] = order.Uint16(b[2+2*i:])
	}
	r := utf16.Decode(u)
	if !slices.Equal(utf16.Encode(r), u) {
		return nil, nil, errors.New("invalid UTF-16 history")
	}
	return []byte(string(r)), func(p []byte) []byte {
		v := utf16.Encode([]rune(string(p)))
		o := make([]byte, 2+len(v)*2)
		order.PutUint16(o, 0xfeff)
		for i, c := range v {
			order.PutUint16(o[2+i*2:], c)
		}
		return o
	}, nil
}

type anchor struct {
	at      int
	when    time.Time
	session int
}
type key struct {
	second int64
	text   string
	out    bool
}

func exportedID(e bridge.HistoryEntry) string {
	prefix := "in:"
	if e.Outbound {
		prefix = "out:"
	}
	sum := sha256.Sum256([]byte(prefix + e.MessageID))
	return hex.EncodeToString(sum[:16])
}

// merge returns nil when no new messages exist. Equal stored IDs are skipped;
// if WLM rewrites an XML document and drops our extra attribute, match native
// messages by text, direction and whole second (WhatsApp timestamp precision), counting multiplicity.
func merge(raw []byte, peer bridge.Contact, entries []bridge.HistoryEntry) ([]byte, int, error) {
	if raw == nil {
		raw = []byte(newLog)
	}
	src, pack, err := unpack(raw)
	if err != nil {
		return nil, 0, err
	}
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.CharsetReader = func(label string, r io.Reader) (io.Reader, error) {
		if strings.EqualFold(label, "utf-16") || strings.EqualFold(label, "utf-16le") || strings.EqualFold(label, "utf-16be") {
			return r, nil
		}
		return nil, fmt.Errorf("unsupported XML encoding %q", label)
	}
	var anchors []anchor
	seen := map[string]bool{}
	originals := map[key]int{}
	rootStart, rootEnd, closing := -1, -1, -1
	first, last := 0, 0
	for {
		at := int(dec.InputOffset())
		t, e := dec.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, 0, fmt.Errorf("invalid native history XML: %w", e)
		}
		switch v := t.(type) {
		case xml.Directive:
			return nil, 0, errors.New("unsupported XML directive in native history")
		case xml.CharData:
			if (rootStart < 0 || closing >= 0) && len(bytes.TrimSpace(bytes.TrimPrefix(v, []byte{0xef, 0xbb, 0xbf}))) > 0 {
				return nil, 0, errors.New("unexpected text outside history root")
			}
		case xml.StartElement:
			if rootStart < 0 {
				if v.Name.Space != "" || v.Name.Local != "Log" {
					return nil, 0, errors.New("not a WLM history file")
				}
				var a, b error
				first, a = strconv.Atoi(attr(v, "FirstSessionID"))
				last, b = strconv.Atoi(attr(v, "LastSessionID"))
				if a != nil || b != nil || first < 1 || last < 0 {
					return nil, 0, errors.New("invalid native history session range")
				}
				rootStart = at
				rootEnd = int(dec.InputOffset())
				continue
			}
			if closing >= 0 {
				return nil, 0, errors.New("multiple history roots")
			}
			sid, _ := strconv.Atoi(attr(v, "SessionID"))
			ts, parseErr := time.Parse(time.RFC3339Nano, attr(v, "DateTime"))
			if sid > 0 && parseErr == nil {
				anchors = append(anchors, anchor{at, ts, sid})
			}
			if v.Name.Space != "" || v.Name.Local != "Message" {
				if e = dec.Skip(); e != nil {
					return nil, 0, e
				}
				continue
			}
			var m message
			if e = dec.DecodeElement(&m, &v); e != nil {
				return nil, 0, e
			}
			if m.ID != "" {
				seen[m.ID] = true
				continue
			}
			if parseErr != nil {
				continue
			}
			from, to := m.From.User.Name, m.To.User.Name
			if from == to {
				continue
			} // A display-name collision cannot establish direction.
			var out bool
			switch {
			case from == account || from == localName:
				out = true
			case to == account || to == localName:
			case to == peer.Email || (peer.Name != "" && to == peer.Name):
				out = true
			case from == peer.Email || (peer.Name != "" && from == peer.Name):
			default:
				continue
			}
			originals[key{ts.Unix(), m.Text.Text, out}]++
		case xml.EndElement:
			closing = at
		}
	}
	if closing < 0 {
		return nil, 0, errors.New("incomplete WLM history")
	}
	// Hub pages arrive newest first. Stable ordering also handles ties and a
	// backfill that arrived out of order relative to existing native sessions.
	slices.SortStableFunc(entries, func(a, b bridge.HistoryEntry) int {
		if c := a.Timestamp.Compare(b.Timestamp); c != 0 {
			return c
		}
		if a.Cursor < b.Cursor {
			return -1
		}
		if a.Cursor > b.Cursor {
			return 1
		}
		return 0
	})
	var dst bytes.Buffer
	copied := 0
	index, n := 0, 0
	emptyTag := bytes.HasSuffix(src[rootStart:rootEnd], []byte("/>"))
	headerChanged := last < first || emptyTag
	for _, e := range entries {
		if e.Text == "" || e.MessageID == "" || e.Timestamp.IsZero() {
			continue
		}
		id := exportedID(e)
		if seen[id] {
			continue
		}
		seen[id] = true
		k := key{e.Timestamp.Unix(), e.Text, e.Outbound}
		if originals[k] > 0 {
			originals[k]--
			continue
		}
		if n == 0 && headerChanged { // Only edit the root tag for an empty native log.
			if len(anchors) > 0 || last > first {
				return nil, 0, errors.New("inconsistent native session range")
			}
			if last < first {
				last = first
			}
			dec2 := xml.NewDecoder(bytes.NewReader(src[rootStart:rootEnd]))
			tok, ex := dec2.Token()
			if ex != nil {
				return nil, 0, ex
			}
			root := tok.(xml.StartElement)
			for i, a := range root.Attr {
				if a.Name.Local == "LastSessionID" {
					root.Attr[i].Value = strconv.Itoa(last)
				}
			}
			dst.Write(src[:rootStart])
			enc := xml.NewEncoder(&dst)
			if ex = enc.EncodeToken(root); ex != nil {
				return nil, 0, ex
			}
			if ex = enc.Flush(); ex != nil {
				return nil, 0, ex
			}
			copied = rootEnd
		}
		for index < len(anchors) && !anchors[index].when.After(e.Timestamp) {
			index++
		}
		at, sid := closing, last
		if index < len(anchors) {
			at, sid = anchors[index].at, anchors[index].session
		}
		dst.Write(src[copied:at])
		copied = at
		name := peer.Name
		if name == "" {
			name = peer.Email
		}
		from, to := name, localName
		if e.Outbound {
			from, to = to, from
		}
		l := e.Timestamp.Local()
		m := message{Date: l.Format("1/2/2006"), Time: l.Format("3:04:05 PM"), Stamp: e.Timestamp.UTC().Format(stampLayout), Session: sid, ID: id, From: party{person{from}}, To: party{person{to}}, Text: body{Style: "font-family:Segoe UI; color:#000000;", Text: e.Text}}
		if ex := xml.NewEncoder(&dst).Encode(m); ex != nil {
			return nil, 0, ex
		}
		n++
	}
	if n == 0 {
		return nil, 0, nil
	}
	if emptyTag {
		dst.WriteString("</Log>")
	}
	dst.Write(src[copied:])
	return pack(dst.Bytes()), n, nil
}
