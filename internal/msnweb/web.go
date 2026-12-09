// Package msnweb implements the local Passport, address-book, storage and OIM services.
package msnweb

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"whatsmsn/internal/bridge"
)

const (
	soap11   = "http://schemas.xmlsoap.org/soap/envelope/"
	soap12   = "http://www.w3.org/2003/05/soap-envelope"
	ab       = "http://www.msn.com/webservices/AddressBook"
	storage  = "http://www.msn.com/webservices/storage/2008"
	configNS = "http://www.msn.com/webservices/Messenger/Client"
	oim      = "http://messenger.msn.com/ws/2004/09/oim/"
	rm       = "http://schemas.xmlsoap.org/ws/2003/03/rm"
	trust    = "http://schemas.xmlsoap.org/ws/2005/02/trust"
	pp       = "http://schemas.microsoft.com/Passport/SoapServices/PPCRL"
)

type server struct {
	h   *bridge.Hub
	cfg bridge.Config
}

func New(h *bridge.Hub, c bridge.Config) http.Handler {
	return &server{h: h, cfg: c}
}
func mac(c bridge.Config, s string) []byte {
	m := hmac.New(sha256.New, []byte(c.Ticket))
	io.WriteString(m, s)
	return m.Sum(nil)
}
func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func esc(s string) string    { var b strings.Builder; xml.EscapeText(&b, []byte(s)); return b.String() }

type node struct {
	name     xml.Name
	attrs    []xml.Attr
	text     strings.Builder
	children []*node
}

func (n *node) child(names ...string) *node {
	for _, name := range names {
		if n == nil {
			return nil
		}
		var found *node
		for _, c := range n.children {
			if c.name.Local == name {
				if found != nil {
					return nil
				}
				found = c
			}
		}
		n = found
	}
	return n
}
func (n *node) value(names ...string) string {
	c := n.child(names...)
	if c == nil {
		return ""
	}
	return c.text.String()
}
func (n *node) attr(name string) string {
	if n != nil {
		for _, a := range n.attrs {
			if a.Name.Local == name && a.Name.Space == "" {
				return a.Value
			}
		}
	}
	return ""
}
func parse(r io.Reader) (*node, error) {
	d := xml.NewDecoder(r)
	var stack []*node
	var root *node
	count := 0
	for {
		t, e := d.Token()
		if e == io.EOF && root != nil && len(stack) == 0 {
			return root, nil
		}
		if e != nil {
			return nil, e
		}
		switch v := t.(type) {
		case xml.StartElement:
			count++
			if len(stack) >= 32 || count > 4096 {
				return nil, errors.New("oversize XML")
			}
			n := &node{name: v.Name, attrs: v.Attr}
			if len(stack) == 0 {
				if root != nil {
					return nil, errors.New("multiple roots")
				}
				root = n
			} else {
				p := stack[len(stack)-1]
				p.children = append(p.children, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(v)
			} else if strings.TrimSpace(string(v)) != "" {
				return nil, errors.New("unexpected text")
			}
		case xml.Directive:
			return nil, errors.New("XML directives not supported")
		}
	}
}

func envelope(w http.ResponseWriter, ns string, status int, header, body string) error {
	typ := "text/xml"
	if ns == soap12 {
		typ = "application/soap+xml"
	}
	w.Header().Set("Content-Type", typ+"; charset=utf-8")
	w.WriteHeader(status)
	_, err := fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?><S:Envelope xmlns:S="%s" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:wst="%s" xmlns:wsp="http://schemas.xmlsoap.org/ws/2004/09/policy" xmlns:wsa="http://www.w3.org/2005/08/addressing" xmlns:wsu="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd" xmlns:wsse="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd" xmlns:psf="http://schemas.microsoft.com/Passport/SoapServices/SOAPFault" xmlns:o="%s"><S:Header>%s</S:Header><S:Body>%s</S:Body></S:Envelope>`, ns, trust, oim, header, body)
	return err
}
func fault(w http.ResponseWriter, ns, code, msg string) {
	if ns == soap12 {
		// RST2 delivers a processed request's failure in the SOAP envelope.
		// An HTTP transport failure instead surfaces as a generic server error.
		// https://gitlab.com/escargot-chat/server/-/blob/master/front/msn/tmpl/RST/RST2.authfailed.xml
		status, header := "0x80048820", ""
		if code == "wst:FailedAuthentication" {
			status = "0x80048821"
			header = `<psf:pp><psf:serverVersion>1</psf:serverVersion><psf:authstate>0x80048800</psf:authstate><psf:reqstatus>` + status + `</psf:reqstatus><psf:cookies/><psf:response/></psf:pp>`
		}
		envelope(w, ns, http.StatusOK, header, `<S:Fault><S:Code><S:Value>S:Sender</S:Value><S:Subcode><S:Value>`+code+`</S:Value></S:Subcode></S:Code><S:Reason><S:Text xml:lang="en">`+msg+`</S:Text></S:Reason><S:Detail><psf:error><psf:value>`+status+`</psf:value></psf:error></S:Detail></S:Fault>`)
		return
	}
	envelope(w, ns, 500, "", `<S:Fault><faultcode>`+code+`</faultcode><faultstring>`+msg+`</faultstring></S:Fault>`)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
func endpointLabel(uri string) string {
	switch uri {
	case "rst2.srf", "ppsecure/rst2.srf":
		return "Passport"
	case "abservice/abservice.asmx", "abservice/abservice2.asmx":
		return "AddressBook"
	case "abservice/sharingservice.asmx":
		return "Sharing"
	case "config/msgrconfig.asmx", "config/msgrconfig.asmx/getclientconfig":
		return "Config"
	case "storageservice/schematizedstore.asmx":
		return "Storage"
	case "oimws/oim.asmx":
		return "OIM"
	case "rsi/rsi.asmx":
		return "RSI"
	}
	if strings.HasPrefix(uri, "tiles/") {
		return "Tile"
	}
	return "unknown"
}
func operationLabel(op string) string {
	switch op {
	case "RequestSecurityToken", "RequestMultipleSecurityTokens", "GetClientConfig", "ABFindContactsPaged", "ABFindAll", "FindMembership", "GetProfile", "GetMetadata", "GetMessage", "DeleteMessages", "UpdateProfile", "CreateProfile", "ABFind", "ABAdd", "ABContactUpdate", "AddMember", "DeleteMember", "GetDocuments", "FindDocuments":
		return op
	case "ABFindByContacts","FindContact","CreateContact","ABContactAdd","ABContactDelete","ABDelete","ABGroupAdd","ABGroupUpdate","ABGroupDelete","ABGroupContactAdd","ABGroupContactDelete","AddDynamicItem","UpdateDynamicItem","AddService","BreakConnection","CircleUpdateInverseInfo","CreateCircle","DeleteCircle","DeleteInverseService","FindInverseService","ManageWLConnection","UpdateCircle","UpdateMember":
		return op
	case "MessageType":
		return "Store2"
	}
	// No XML, header or URL values. An unrecognized operation can later be
	// compared against known schema names without recording its input text.
	sum:=sha256.Sum256([]byte(op))
	return fmt.Sprintf("unknown-sha256:%x",sum[:16])
}
func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	uri := strings.ToLower(strings.TrimLeft(r.URL.Path, "/"))
	opLabel := "-"
	trace:=os.Getenv("WHATSMSN_TRACE")=="1"
	if trace {
		tw := &statusWriter{w, 200}
		w = tw
		defer func() {
			log.Printf("msnweb endpoint=%s operation=%s tls=%t status=%d", endpointLabel(uri), opLabel, r.TLS != nil, tw.status)
		}()
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	host, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil || !net.ParseIP(host).IsLoopback() || r.Header.Get("Origin") != "" || s.cfg.Ticket == "" || s.cfg.Email == "" || s.cfg.Password == "" {
		http.Error(w, "Forbidden", 403)
		return
	}
	config := uri == "config/msgrconfig.asmx" || uri == "config/msgrconfig.asmx/getclientconfig"
	if config && r.Method == "GET" && (strings.EqualFold(r.URL.Query().Get("op"), "GetClientConfig") || strings.HasSuffix(uri, "/getclientconfig")) {
		w.Header().Set("Content-Type", "text/xml; charset=utf-8")
		io.WriteString(w, s.configXML())
		return
	}
	if !config && r.TLS == nil {
		http.Error(w, "TLS required", 403)
		return
	}
	if strings.HasPrefix(uri, "tiles/") && (r.Method == "GET" || r.Method == "HEAD") {
		s.tile(w, r)
		return
	}
	if r.Method != "POST" {
		http.NotFound(w, r)
		return
	}
	root, e := parse(http.MaxBytesReader(w, r.Body, 256<<10))
	if e != nil || root.name.Local != "Envelope" || (root.name.Space != soap11 && root.name.Space != soap12) {
		http.Error(w, "Invalid envelope", 400)
		return
	}
	ns := root.name.Space
	header, body := root.child("Header"), root.child("Body")
	if body == nil || body.name.Space != ns || len(body.children) == 0 {
		http.Error(w, "Invalid envelope", 400)
		return
	}
	op := body.children[0]
	if trace { opLabel=operationLabel(op.name.Local) }
	if config && ns == soap11 && op.name == (xml.Name{Space: configNS, Local: "GetClientConfig"}) {
		envelope(w, ns, 200, "", `<GetClientConfigResponse xmlns="`+configNS+`"><GetClientConfigResult>`+esc(s.configXML())+`</GetClientConfigResult></GetClientConfigResponse>`)
		return
	}
	if header == nil || header.name.Space != ns || config {
		http.Error(w, "Invalid header", 400)
		return
	}
	authFail := func() { fault(w, ns, "o:AuthenticationFailed", "Authentication failed") }
	switch {
	case (uri == "rst2.srf" || uri == "ppsecure/rst2.srf") && ns == soap12 && len(body.children) == 1 && (op.name == (xml.Name{Space: pp, Local: "RequestMultipleSecurityTokens"}) || op.name == (xml.Name{Space: trust, Local: "RequestSecurityToken"})):
		s.rst(r.Context(), w, header, op)
	case uri == "oimws/oim.asmx" && ns == soap11 && strings.Trim(r.Header.Get("SOAPAction"), `"`) == "http://messenger.live.com/ws/2006/09/oim/Store2":
		s.store(w, r, header, body)
	case ns == soap11 && len(body.children) == 1 && op.name.Space == ab && ((strings.HasPrefix(uri, "abservice/") && (path.Base(uri) == "abservice.asmx" || path.Base(uri) == "abservice2.asmx") && (op.name.Local == "ABFindAll" || op.name.Local == "ABFindContactsPaged" || op.name.Local == "ABContactUpdate")) || (uri == "abservice/sharingservice.asmx" && op.name.Local == "FindMembership")):
		if !validTicket(s.cfg, "contacts.msn.com", header.value("ABAuthHeader", "TicketToken"), time.Now()) {
			authFail()
			return
		}
		if op.name.Local == "ABContactUpdate" {
			s.updateBook(w, op)
			return
		}
		s.book(w, op)
	case ns == soap11 && op.name.Local == "GetProfile" && (op.name.Space == storage || op.name.Space == "http://www.msn.com/webservices/storage/w10") && uri == "storageservice/schematizedstore.asmx":
		if !validTicket(s.cfg, "storage.msn.com", header.value("StorageUserHeader", "TicketToken"), time.Now()) {
			authFail()
			return
		}
		s.profile(r.Context(), w, op)
	default:
		http.NotFound(w, r)
	}
}
func (s *server) configXML() string {
	// WLM 14's CUserTile::get_DefaultMaxDelay otherwise defaults to ten
	// minutes. Zero lets the client fetch a requested tile immediately.
	return `<MsgrConfig><Simple><Config><ExpiresInDays>1</ExpiresInDays></Config><ServerRates><UserTileDelayInterval>0</UserTileDelayInterval></ServerRates></Simple><AbchCfg><abchconfig><url>` + esc(strings.TrimRight(s.cfg.WebURL, "/")) + `/abservice/abservice.asmx</url><refresh>0</refresh><percent>0.0</percent></abchconfig></AbchCfg></MsgrConfig>`
}
