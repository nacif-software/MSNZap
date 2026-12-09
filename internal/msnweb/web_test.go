package msnweb

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"whatsmsn/internal/bridge"
)

type fakeWA struct {
	calls      int
	to, text   string
	err        error
	pic        []byte
	photoErr   error
	photoCalls int
	ownerPic   []byte
	ownerErr   error
	ownerCalls int
}

func (f *fakeWA) Send(_ context.Context, to, text string) error {
	f.calls++
	f.to, f.text = to, text
	return f.err
}
func (f *fakeWA) Photo(context.Context, string) ([]byte, error) {
	f.photoCalls++
	return f.pic, f.photoErr
}
func (f *fakeWA) OwnPhoto(context.Context) ([]byte, error) {
	f.ownerCalls++
	return f.ownerPic, f.ownerErr
}

type fixture struct {
	http.Handler
	c    bridge.Config
	peer bridge.Contact
	wa   *fakeWA
	h    *bridge.Hub
	dir  string
}

func TestUnknownOperationTraceOmitsRequestData(t *testing.T) {
	f := setup(t)
	t.Setenv("WHATSMSN_TRACE", "1")
	var captured bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&captured)
	t.Cleanup(func() { log.SetOutput(previous) })
	const element = "PrivateUnknownOperation"
	f.request("POST", "https://127.0.0.1/abservice/abservice.asmx?secret-query",
		"secret-header", `<s:Envelope xmlns:s="`+soap11+`"><s:Header/><s:Body><`+element+` xmlns="`+ab+`">secret-body</`+element+`></s:Body></s:Envelope>`)
	line := captured.String()
	if !strings.Contains(line, "operation=unknown-sha256:") || strings.Contains(line, element) || strings.Contains(line, "secret-") {
		t.Fatal("trace must identify the unknown operation without any raw request data")
	}
}

func TestPassportFaultDistinguishesCredentialsFromInvalidRequest(t *testing.T) {
	f := setup(t)
	t.Setenv("WHATSMSN_TRACE", "1")
	var captured bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&captured)
	t.Cleanup(func() { log.SetOutput(previous) })
	const attempted = "private-attempt"
	for _, tc := range []struct {
		name, password, trace, subcode, authState, reqStatus, detail string
	}{
		{"wrong password", attempted, "credentials-password", "wst:FailedAuthentication", "0x80048800", "0x80048821", "0x80048821"},
		{"empty collection", f.c.Password, "request-count", "wst:InvalidRequest", "", "", "0x80048820"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captured.Reset()
			h := `<Security><UsernameToken><Username>` + f.c.Email + `</Username><Password>` + esc(tc.password) + `</Password></UsernameToken></Security>`
			res := f.request("POST", f.c.WebURL+"/RST2.srf", "", soap(soap12, h, `<RequestMultipleSecurityTokens xmlns="`+pp+`"/>`))
			var fault struct {
				State   string `xml:"Header>pp>authstate"`
				Status  string `xml:"Header>pp>reqstatus"`
				Subcode string `xml:"Body>Fault>Code>Subcode>Value"`
				Detail  string `xml:"Body>Fault>Detail>error>value"`
			}
			if err := xml.Unmarshal(res.Body.Bytes(), &fault); err != nil {
				t.Fatal(err)
			}
			if res.Code != http.StatusOK || fault.State != tc.authState || fault.Status != tc.reqStatus || fault.Subcode != tc.subcode || fault.Detail != tc.detail {
				t.Fatalf("unexpected Passport fault: HTTP %d, %+v", res.Code, fault)
			}
			if strings.Contains(res.Body.String(), "RequestedSecurityToken") || strings.Contains(res.Body.String(), tc.trace) {
				t.Fatal("Passport issued a token or disclosed an internal check in a fault")
			}
			line := captured.String()
			if !strings.Contains(line, "Passport rejected: "+tc.trace) || strings.Contains(line, attempted) || strings.Contains(line, f.c.Email) || strings.Contains(line, f.c.Password) {
				t.Fatal("trace must identify the failed check without including credentials")
			}
		})
	}
}

func setup(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	h, e := bridge.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { h.Close() })
	c := bridge.Config{Email: "me@whatsmsn.invalid", Password: "local-<&-password", Ticket: "local-root-secret-123", WebURL: "https://127.0.0.1"}
	var b bytes.Buffer
	if e := png.Encode(&b, image.NewGray(image.Rect(0, 0, 96, 96))); e != nil {
		t.Fatal(e)
	}
	f := &fakeWA{pic: b.Bytes()}
	h.SetTransport(f)
	h.Upsert("12345@s.whatsapp.net", "A & B")
	return &fixture{New(h, c), c, h.Contacts()[0], f, h, dir}
}
func (f *fixture) restart(t *testing.T) {
	t.Helper()
	if err := f.h.Close(); err != nil {
		t.Fatal(err)
	}
	h, err := bridge.Open(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	h.SetTransport(f.wa)
	f.Handler = New(h, f.c)
	f.h = h
}
func (f *fixture) request(method, url, action, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:12345"
	r.Header.Set("SOAPAction", action)
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	return w
}
func soap(ns, h, b string) string {
	return `<s:Envelope xmlns:s="` + ns + `"><s:Header>` + h + `</s:Header><s:Body>` + b + `</s:Body></s:Envelope>`
}

// Request each credential via Passport instead of constructing a bearer in the test.
func (f *fixture) login(t *testing.T) map[string]string {
	t.Helper()
	var req strings.Builder
	req.WriteString(`<p:RequestMultipleSecurityTokens xmlns:p="` + pp + `" xmlns:t="` + trust + `" xmlns:a="http://www.w3.org/2005/08/addressing" xmlns:w="http://schemas.xmlsoap.org/ws/2004/09/policy">`)
	for _, aud := range []string{"http://Passport.NET/tb", "messengerclear.live.com", "contacts.msn.com", "storage.msn.com", "messengersecure.live.com"} {
		fmt.Fprintf(&req, `<t:RequestSecurityToken><t:RequestType>%s/Issue</t:RequestType><w:AppliesTo><a:EndpointReference><a:Address>%s</a:Address></a:EndpointReference></w:AppliesTo></t:RequestSecurityToken>`, trust, aud)
	}
	req.WriteString(`</p:RequestMultipleSecurityTokens>`)
	creds := `<Security xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"><UsernameToken><Username>` + f.c.Email + `</Username><Password>` + esc(f.c.Password) + `</Password></UsernameToken></Security>`
	body := soap(soap12, creds, req.String())
	u := f.c.WebURL + "//RST2.srf"
	res := f.request("POST", u, "", body)
	if res.Code != 200 {
		t.Fatalf("RST: %d %s", res.Code, res.Body)
	}
	var properties struct {
		Ext []struct {
			Name string `xml:"Name,attr"`
			Value string `xml:",chardata"`
		} `xml:"Header>pp>extProperties>extProperty"`
	}
	if err := xml.Unmarshal(res.Body.Bytes(), &properties); err != nil {
		t.Fatal(err)
	}
	var url, stamp string
	for _, p := range properties.Ext {
		switch p.Name {
		case "UserTileUrl":
			url = p.Value
		case "IDTileTimestamp":
			stamp = p.Value
		}
	}
	if f.wa.ownerErr == nil && len(f.wa.ownerPic) > 0 {
		if _, err := time.Parse(time.RFC3339, stamp); err != nil || !strings.HasPrefix(url, f.c.WebURL+"/tiles/") {
			t.Fatal("missing roaming owner metadata")
		}
		if got := f.request("GET", url, "", ""); got.Code != 200 || !bytes.Equal(got.Body.Bytes(), f.wa.ownerPic) {
			t.Fatal("Passport advertised an incorrect owner tile")
		}
	} else if url != "" || stamp != "" {
		t.Fatal("Passport advertised a missing owner tile")
	}
	var result struct {
		Tokens []struct {
			Aud    string `xml:"AppliesTo>EndpointReference>Address"`
			Token  string `xml:"RequestedSecurityToken>BinarySecurityToken"`
			Proof  string `xml:"RequestedProofToken>BinarySecret"`
			Cipher string `xml:"RequestedSecurityToken>EncryptedData>CipherData>CipherValue"`
		} `xml:"Body>RequestSecurityTokenResponseCollection>RequestSecurityTokenResponse"`
	}
	if err := xml.Unmarshal(res.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, tok := range result.Tokens {
		out[tok.Aud] = tok.Token
		if tok.Aud == clearAudience {
			key, ok := OpenClearTicket(f.c, tok.Token, time.Now())
			if !ok || tok.Proof != base64.StdEncoding.EncodeToString(key) {
				t.Fatal("clear ticket/proof mismatch")
			}
		}
		if tok.Aud == "http://Passport.NET/tb" && tok.Cipher == "" {
			t.Fatal("legacy token is not encrypted")
		}
	}
	if len(out) != 5 || strings.Contains(res.Body.String(), f.c.Ticket) {
		t.Fatal("missing tokens or exposed root secret")
	}
	if res := f.request("POST", strings.Replace(u, "https:", "http:", 1), "", body); res.Code != 403 {
		t.Fatal("cleartext login accepted")
	}
	return out
}
func TestPassportRosterAndProfile(t *testing.T) {
	f := setup(t)
	tickets := f.login(t)
	f.restart(t)
	hdr := func(token string) string {
		return `<ABAuthHeader xmlns="` + ab + `"><TicketToken>` + esc(token) + `</TicketToken></ABAuthHeader>`
	}
	find := `<ABFindContactsPaged xmlns="` + ab + `"><abView>Full</abView></ABFindContactsPaged>`
	u := f.c.WebURL + "/abservice/abservice.asmx"
	res := f.request("POST", u, "", soap(soap11, hdr(tickets["contacts.msn.com"]), find))
	var book struct {
		Contacts []struct {
			Email   string `xml:"contactInfo>passportName"`
			Name    string `xml:"contactInfo>displayName"`
			NickKey string `xml:"contactInfo>annotations>Annotation>Name"`
			Nick    string `xml:"contactInfo>annotations>Annotation>Value"`
			First   string `xml:"contactInfo>firstName"`
			URL     string `xml:"contactInfo>NetworkInfoList>NetworkInfo>UserTileURL"`
		} `xml:"Body>ABFindContactsPagedResponse>ABFindContactsPagedResult>Contacts>Contact"`
	}
	if e := xml.Unmarshal(res.Body.Bytes(), &book); e != nil || len(book.Contacts) != 2 || book.Contacts[1].Email != f.peer.Email || book.Contacts[1].Name != "A & B" {
		t.Fatalf("bad roster: %s", res.Body)
	}
	checkNames := func() {
		t.Helper()
		c := book.Contacts[1]
		if c.NickKey != "AB.NickName" || c.Nick != "A & B" || c.First != "A & B" {
			t.Fatalf("contact is missing the offline Messenger name: %+v", c)
		}
	}
	checkNames()
	book.Contacts = nil
	delta := strings.Replace(find, "<abView>", "<deltasOnly>true</deltasOnly><abView>", 1)
	res = f.request("POST", u, "", soap(soap11, hdr(tickets["contacts.msn.com"]), delta))
	if err := xml.Unmarshal(res.Body.Bytes(), &book); err != nil || res.Code != 200 || len(book.Contacts) != 2 || book.Contacts[1].Email != f.peer.Email {
		t.Fatal("incremental sync lost existing contact identity")
	}
	checkNames()
	if b := f.request("POST", u, "", soap(soap11, hdr(tickets["storage.msn.com"]), find)); b.Code == 200 || strings.Contains(b.Body.String(), f.peer.Email) {
		t.Fatal("cross-service ticket revealed contacts")
	}
	ms := f.request("POST", f.c.WebURL+"/abservice/SharingService.asmx", "", soap(soap11, hdr(tickets["contacts.msn.com"]), `<FindMembership xmlns="`+ab+`"/>`))
	if !strings.Contains(ms.Body.String(), "<MemberRole>Allow</MemberRole>") || !strings.Contains(ms.Body.String(), "<PassportName>"+f.peer.Email+"</PassportName>") {
		t.Fatal("missing membership")
	}
	if f.wa.photoCalls != 0 {
		t.Fatal("directory sync enumerated WhatsApp photos")
	}
	profile := func() *httptest.ResponseRecorder {
		return f.request("POST", f.c.WebURL+"/storageservice/SchematizedStore.asmx", "", soap(soap11, `<StorageUserHeader xmlns="`+storage+`"><TicketToken>`+esc(tickets["storage.msn.com"])+`</TicketToken></StorageUserHeader>`, fmt.Sprintf(`<GetProfile xmlns="%s"><profileHandle><Alias><Name>%d</Name><NameSpace>MyCidStuff</NameSpace></Alias></profileHandle><profileAttributes><ExpressionProfileAttributes><Photo>true</Photo></ExpressionProfileAttributes></profileAttributes></GetProfile>`, storage, CID(f.peer.Email))))
	}
	p := profile()
	if !strings.Contains(p.Body.String(), `<PreAuthURL>`+esc(book.Contacts[1].URL)+`</PreAuthURL>`) {
		t.Fatal("profile/photo lookup failed", p.Body)
	}
	sum := sha1.Sum(f.wa.pic)
	if !strings.Contains(p.Body.String(), `<SHA1Hash>`+base64.StdEncoding.EncodeToString(sum[:])+`</SHA1Hash>`) {
		t.Fatal("storage digest does not match tile")
	}
	if got := f.request("GET", book.Contacts[1].URL+"?t=appended-by-storage-client", "", ""); got.Code != 200 || !bytes.Equal(got.Body.Bytes(), f.wa.pic) {
		t.Fatal("tile not served")
	}
	if got := f.request("GET", f.c.WebURL+"/tiles/invalid/"+f.peer.Email+".png", "", ""); got.Code != 404 {
		t.Fatal("unsigned tile visible")
	}
	f.wa.pic = nil
	if got := profile(); got.Code != 200 || strings.Contains(got.Body.String(), "<Photo>") {
		t.Fatal("advertised unavailable photo")
	}
	if got := f.request("GET", book.Contacts[1].URL, "", ""); got.Code != 404 {
		t.Fatal("private/unset photo did not return not found")
	}
	f.wa.photoErr = errors.New("transient")
	if got := f.request("GET", book.Contacts[1].URL, "", ""); got.Code != 503 {
		t.Fatal("transient failure incorrectly removed photo")
	}
}

func TestOwnerRoamingTile(t *testing.T) {
	f := setup(t)
	// Use different PNGs for the peer and the linked account.
	var ownerPNG bytes.Buffer
	if err := png.Encode(&ownerPNG, image.NewRGBA(image.Rect(0, 0, 96, 96))); err != nil {
		t.Fatal(err)
	}
	f.wa.ownerPic = ownerPNG.Bytes()
	token := f.login(t)["storage.msn.com"]
	getProfile := func(cid uint64, resource string) *httptest.ResponseRecorder {
		header := `<StorageUserHeader xmlns="` + storage + `"><TicketToken>` + esc(token) + `</TicketToken></StorageUserHeader>`
		body := fmt.Sprintf(`<GetProfile xmlns="%s"><profileHandle><Alias><Name>%d</Name><NameSpace>MyCidStuff</NameSpace></Alias><RelationshipName>MyProfile</RelationshipName><ResourceID>%s</ResourceID></profileHandle><profileAttributes><ResourceID>true</ResourceID><DateModified>true</DateModified><ExpressionProfileAttributes><DisplayNameLastModified>true</DisplayNameLastModified><PersonalStatusLastModified>true</PersonalStatusLastModified><StaticUserTilePublicURL>1</StaticUserTilePublicURL><Photo>1</Photo></ExpressionProfileAttributes></profileAttributes></GetProfile>`, storage, cid, resource)
		return f.request("POST", f.c.WebURL+"/storageservice/SchematizedStore.asmx", "", soap(soap11, header, body))
	}
	res := getProfile(CID(f.c.Email), "")
	n, err := parse(res.Body)
	if err != nil { t.Fatal(err) }
	profile := n.child("Body", "GetProfileResponse", "GetProfileResult", "ExpressionProfile")
	// GetProfileResultType in the Storage 2008 schema requires both last-modified
	// elements even when the personal status is empty.
	for _, name := range []string{"PersonalStatusLastModified", "DisplayNameLastModified"} {
		if _, err := time.Parse(time.RFC3339, profile.value(name)); err != nil {
			t.Fatalf("missing or invalid %s: %v", name, err)
		}
	}
	url := profile.value("StaticUserTilePublicURL")
	if url == "" || profile.value("Photo", "DocumentStreams", "DocumentStream", "PreAuthURL") != url {
		t.Fatal("storage did not advertise the owner stream")
	}
	if got := f.request("GET", url+"?t=storage-ticket", "", ""); got.Code != 200 || !bytes.Equal(got.Body.Bytes(), f.wa.ownerPic) || f.wa.photoCalls != 0 {
		t.Fatal("owner tile unexpectedly used the peer directory")
	}
	if got := getProfile(CID(f.peer.Email), guid(f.c.Email)); got.Code == 200 {
		t.Fatal("mismatched profile resource selected owner")
	}
	name := ownerTileName(f.wa.ownerPic)
	old := time.Now().Add(-ticketLifetime)
	for _, denied := range []string{
		ownerTileURL(f.c, f.wa.ownerPic, old),
		TileURL(f.c, name),
		strings.Replace(url, "/"+name+".png", "/"+f.peer.Email+".png", 1),
	} {
		if got := f.request("GET", denied, "", ""); got.Code != 404 { t.Fatal("expired/cross-scope picture credential accepted") }
	}
	f.wa.ownerPic = f.wa.pic
	if got := f.request("GET", url, "", ""); got.Code != 404 {
		t.Fatal("old account URL disclosed a different owner's photo")
	}
	f.wa.ownerErr = errors.New("unavailable")
	f.login(t)
	if got := getProfile(CID(f.c.Email), ""); got.Code != 200 || strings.Contains(got.Body.String(), "<Photo>") {
		t.Fatal("unavailable owner photo blocked profile or advertised false data")
	}
}
func TestStore2OfflineReplayAndFailure(t *testing.T) {
	f := setup(t)
	if f.peer.Online(time.Now()) {
		t.Fatal("fixture not offline")
	}
	tickets := f.login(t)
	send := func(to, token, seq, text string) *httptest.ResponseRecorder {
		h := fmt.Sprintf(`<From xmlns="%s" memberName="%s"/><To xmlns="%s" memberName="%s"/><Ticket xmlns="%s" passport="%s" appid="test" lockkey=""/><Sequence xmlns="%s"><Identifier xmlns="http://schemas.xmlsoap.org/ws/2002/07/utility">http://messenger.msn.com</Identifier><MessageNumber>%s</MessageNumber></Sequence>`, oim, f.c.Email, oim, to, oim, esc(token), rm, seq)
		b := `<MessageType xmlns="` + oim + `">text</MessageType><Content xmlns="` + oim + `">MIME-Version: 1.0
Content-Type: text/plain; charset=UTF-8
Content-Transfer-Encoding: base64
X-OIM-Message-Type: OfflineMessage
X-OIM-Run-Id: {12345678-1234-1234-1234-0123456789AB}
X-OIM-Sequence-Num: ` + seq + "\r\n\r\n" + base64.StdEncoding.EncodeToString([]byte(text)) + `</Content>`
		return f.request("POST", f.c.WebURL+"/OimWS/oim.asmx", `"http://messenger.live.com/ws/2006/09/oim/Store2"`, soap(soap11, h, b))
	}
	token := tickets["messengersecure.live.com"]
	if send(f.peer.Email, tickets["contacts.msn.com"], "1", "not allowed").Code == 200 || send("unknown@whatsmsn.invalid", token, "1", "not allowed").Code == 200 || f.wa.calls != 0 {
		t.Fatal("sent unauthorized/off-roster message")
	}
	text := "hi & <hola> 🌍\r\nline two"
	for i := range 2 {
		if i == 1 {
			f.restart(t)
		}
		r := send(f.peer.Email, token, "1", text)
		if r.Code != 200 || !strings.Contains(r.Body.String(), `AcknowledgmentRange Lower="1" Upper="1"`) {
			t.Fatalf("send failed: %s", r.Body)
		}
	}
	if f.wa.calls != 1 || f.wa.to != f.peer.ID || f.wa.text != text {
		t.Fatal("incorrect delivery or duplicate")
	}
	if send(f.peer.Email, token, "1", "conflict").Code == 200 || f.wa.calls != 1 {
		t.Fatal("conflicting replay accepted")
	}
	f.wa.err = errors.New("transport disconnected")
	for i := range 2 {
		if i == 1 {
			f.restart(t)
		}
		if b := send(f.peer.Email, token, "2", "second"); b.Code != 500 || strings.Contains(b.Body.String(), "AcknowledgmentRange") {
			t.Fatal("failure acknowledged")
		}
	}
	if f.wa.calls != 2 {
		t.Fatal("ambiguous failure retransmitted")
	}
}
