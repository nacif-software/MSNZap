package msnweb

import (
	"crypto/hmac"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"time"

	"whatsmsn/internal/bridge"
)

const ticketLifetime = 24 * time.Hour
const clearAudience = "messengerclear.live.com"

// An opaque compact value is the issuance second followed by a 256-bit MAC.
// Its fixed lifetime is shared with the RSTR Lifetime element. All verifiers
// reconstruct the signature using the expected account, purpose and audience.
func keyTag(c bridge.Config, audience string, stamp []byte) []byte {
	return mac(c, "whatsmsn:credential:v1\x00"+strings.ToLower(c.Email)+"\x00"+audience+"\x00"+string(stamp))
}

func issueKey(c bridge.Config, audience string, now time.Time) string {
	var payload [8 + 32]byte
	binary.BigEndian.PutUint64(payload[:8], uint64(now.Unix()))
	copy(payload[8:], keyTag(c, audience, payload[:8]))
	return base64.RawURLEncoding.EncodeToString(payload[:])
}

func validKey(c bridge.Config, audience, key string, now time.Time) bool {
	var payload [8 + 32]byte
	enc := base64.RawURLEncoding.Strict()
	if c.Ticket == "" || c.Email == "" || len(key) != enc.EncodedLen(len(payload)) {
		return false
	}
	n, err := enc.Decode(payload[:], []byte(key))
	if err != nil || n != len(payload) {
		return false
	}
	issued := int64(binary.BigEndian.Uint64(payload[:8]))
	return issued > now.Add(-ticketLifetime).Unix() && issued <= now.Unix() && hmac.Equal(payload[8:], keyTag(c, audience, payload[:8]))
}

func ticket(c bridge.Config, audience string, now time.Time) string {
	return "t=" + issueKey(c, audience, now) + "&p="
}

func validTicket(c bridge.Config, audience, token string, now time.Time) bool {
	key, prefix := strings.CutPrefix(token, "t=")
	key, suffix := strings.CutSuffix(key, "&p=")
	return prefix && suffix && validKey(c, audience, key, now)
}

func proofKey(c bridge.Config, token string) []byte {
	return mac(c, "whatsmsn:clear-proof:v1\x00"+token)[:24]
}

// OpenClearTicket returns the MSNP proof key for this particular unexpired
// clear ticket. It verifies the presented credential, not one minted now.
func OpenClearTicket(c bridge.Config, token string, now time.Time) ([]byte, bool) {
	if !validTicket(c, clearAudience, token, now) {
		return nil, false
	}
	return proofKey(c, token), true
}
