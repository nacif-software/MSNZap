package msnweb

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"whatsmsn/internal/bridge"
)

// Store2 is a document/literal SOAP binding with two sibling body elements;
// the operation name exists in SOAPAction, not as a wrapper around Content.
func (s *server) store(w http.ResponseWriter, r *http.Request, h, body *node) {
	now := time.Now()
	if !validTicket(s.cfg, "messengersecure.live.com", h.child("Ticket").attr("passport"), now) || !strings.EqualFold(h.child("From").attr("memberName"), s.cfg.Email) {
		fault(w, soap11, "o:AuthenticationFailed", "Authentication failed")
		return
	}
	to, ok := s.h.ByEmail(h.child("To").attr("memberName"))
	if !ok {
		fault(w, soap11, "o:InvalidRecipient", "Unknown recipient")
		return
	}
	bad := func() { fault(w, soap11, "S:Client", "Invalid offline message") }
	seq := h.child("Sequence")
	identifier := seq.value("Identifier")
	num, e := strconv.ParseUint(seq.value("MessageNumber"), 10, 63)
	if e != nil || num == 0 || seq.name.Space != rm || identifier != "http://messenger.msn.com" || len(body.children) != 2 || body.children[0].name.Space != oim || body.children[1].name.Space != oim || body.value("MessageType") != "text" {
		bad()
		return
	}
	br := bufio.NewReader(strings.NewReader(body.value("Content")))
	mh, e := textproto.NewReader(br).ReadMIMEHeader()
	if e != nil {
		bad()
		return
	}
	mt, params, e := mime.ParseMediaType(mh.Get("Content-Type"))
	if e != nil || mt != "text/plain" || (!strings.EqualFold(params["charset"], "UTF-8") && !strings.EqualFold(params["charset"], "us-ascii")) || !strings.EqualFold(mh.Get("Content-Transfer-Encoding"), "base64") || mh.Get("X-OIM-Message-Type") != "OfflineMessage" {
		bad()
		return
	}
	run := strings.ToLower(mh.Get("X-Oim-Run-Id"))
	if !validRun(run) || mh.Get("X-OIM-Sequence-Num") != strconv.FormatUint(num, 10) {
		bad()
		return
	}
	text, e := io.ReadAll(io.LimitReader(base64.NewDecoder(base64.StdEncoding, br), (64<<10)+1))
	if e != nil || len(text) == 0 || len(text) > 64<<10 || !utf8.Valid(text) {
		bad()
		return
	}
	run = strings.Trim(run, "{}")
	// Scope the original sequence to the recipient supplied on the wire; a
	// contact's WhatsApp ID may be merged while WLM is retrying its request.
	ref := sha256.Sum256([]byte(strings.ToLower(h.child("To").attr("memberName")) + "\x00" + run + "\x00" + strconv.FormatUint(num, 10)))
	err := s.h.SendOnce(r.Context(), to.ID, string(text), ref, now.Add(ticketLifetime))
	if errors.Is(err, bridge.ErrSequenceConflict) {
		fault(w, soap11, "S:Client", "Sequence number already used")
		return
	}
	if err != nil {
		fault(w, soap11, "o:SystemUnavailable", "Message delivery could not be confirmed")
		return
	}
	header := fmt.Sprintf(`<SequenceAcknowledgment xmlns="%s"><Identifier xmlns="http://schemas.xmlsoap.org/ws/2002/07/utility">http://messenger.msn.com</Identifier><AcknowledgmentRange Lower="%d" Upper="%d"/></SequenceAcknowledgment>`, rm, num, num)
	envelope(w, soap11, 200, header, `<StoreResponse xmlns="`+oim+`"><PointsConsumed>0</PointsConsumed></StoreResponse>`)
}
func validRun(v string) bool {
	if len(v) == 38 && v[0] == '{' && v[37] == '}' {
		v = v[1:37]
	}
	if len(v) != 36 {
		return false
	}
	for i, c := range v {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
	}
	return true
}
