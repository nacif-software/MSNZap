package msnweb

import (
	"context"
	"crypto/cipher"
	"crypto/des"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"whatsmsn/internal/bridge"
)

// PPCRL keeps the legacy token as an opaque encrypted XML element. No API here
// accepts it as a substitute for the user's password or a service credential.
func legacyToken(c bridge.Config, expires time.Time) string {
	b, err := des.NewTripleDESCipher(mac(c, "passport-legacy-encryption")[:24])
	if err != nil {
		panic(err)
	}
	p := []byte(c.Email + "\x00" + expires.Format(time.RFC3339))
	pad := b.BlockSize() - len(p)%b.BlockSize()
	dst := make([]byte, b.BlockSize()+len(p)+pad)
	iv := dst[:b.BlockSize()]
	rand.Read(iv)
	plain := dst[b.BlockSize():]
	copy(plain, p)
	for i := len(p); i < len(plain); i++ {
		plain[i] = byte(pad)
	}
	cipher.NewCBCEncrypter(b, iv).CryptBlocks(plain, plain)
	return base64.StdEncoding.EncodeToString(dst)
}

func (s *server) rst(ctx context.Context, w http.ResponseWriter, h, op *node) {
	// Keep request data out of diagnostics. IDCRL reports the same sign-in
	// error for several failures; trace only which validation step failed.
	reject := func(reason, code, message string) {
		if os.Getenv("WHATSMSN_TRACE") == "1" {
			log.Printf("Passport rejected: %s", reason)
		}
		fault(w, soap12, code, message)
	}
	cred := h.child("Security", "UsernameToken")
	if cred == nil {
		reject("missing-security-token", "wst:InvalidRequest", "Invalid ticket request")
		return
	}
	if !strings.EqualFold(cred.value("Username"), s.cfg.Email) {
		reject("credentials-username", "wst:FailedAuthentication", "Authentication failed")
		return
	}
	if !equal(cred.value("Password"), s.cfg.Password) {
		reject("credentials-password", "wst:FailedAuthentication", "Authentication failed")
		return
	}
	now := time.Now().UTC().Truncate(time.Second)
	end := now.Add(ticketLifetime)
	created := now.Format(time.RFC3339)
	life := `<wsu:Created>` + created + `</wsu:Created><wsu:Expires>` + end.Format(time.RFC3339) + `</wsu:Expires>`
	owner := fmt.Sprintf("%016X", CID(s.cfg.Email))
	reqs := op.children
	if op.name.Local == "RequestSecurityToken" {
		reqs = []*node{op}
	}
	if len(reqs) == 0 || len(reqs) > 32 {
		reject("request-count", "wst:InvalidRequest", "Invalid ticket request")
		return
	}
	var out strings.Builder
	out.WriteString(`<wst:RequestSecurityTokenResponseCollection>`)
	for i, r := range reqs {
		ep := r.child("AppliesTo", "EndpointReference")
		addr := ep.value("Address")
		if r.name.Space != trust || r.name.Local != "RequestSecurityToken" || addr == "" || len(addr) > 128 {
			reject("request-shape", "wst:InvalidRequest", "Unsupported ticket request")
			return
		}
		aud := strings.ToLower(addr)
		tt := "compact"
		id := fmt.Sprintf("Compact%d", i)
		proof := ""
		var tokenXML string
		switch aud {
		case "http://passport.net/tb":
			tt = "legacy"
			id = fmt.Sprintf("BinaryDAToken%d", i)
			tokenXML = `<EncryptedData xmlns="http://www.w3.org/2001/04/xmlenc#" Id="` + id + `" Type="http://www.w3.org/2001/04/xmlenc#Element"><EncryptionMethod Algorithm="http://www.w3.org/2001/04/xmlenc#tripledes-cbc"/><KeyInfo xmlns="http://www.w3.org/2000/09/xmldsig#"><KeyName>http://Passport.NET/STS</KeyName></KeyInfo><CipherData><CipherValue>` + legacyToken(s.cfg, end) + `</CipherValue></CipherData></EncryptedData>`
			proof = base64.StdEncoding.EncodeToString(mac(s.cfg, "legacy-proof-v2\x00"+tokenXML)[:24])
		case "messengerclear.msn.com", "messengerclear.live.com":
			aud = clearAudience
		case "storage.live.com":
			aud = "storage.msn.com"
		case "messenger.msn.com", "contacts.msn.com", "messengersecure.live.com", "spaces.msn.com", "spaces.live.com", "storage.msn.com", "livecontacts.live.com", "sup.live.com":
		default:
			reject("audience", "wst:InvalidRequest", "Unsupported token audience")
			return
		}
		if tokenXML == "" {
			compact := ticket(s.cfg, aud, now)
			tokenXML = `<wsse:BinarySecurityToken Id="` + id + `">` + esc(compact) + `</wsse:BinarySecurityToken>`
			if aud == clearAudience {
				proof = base64.StdEncoding.EncodeToString(proofKey(s.cfg, compact))
			}
		}
		ref := `<wsse:SecurityTokenReference><wsse:Reference URI="#` + id + `"/></wsse:SecurityTokenReference>`
		fmt.Fprintf(&out, `<wst:RequestSecurityTokenResponse><wst:TokenType>urn:passport:%s</wst:TokenType><wsp:AppliesTo><wsa:EndpointReference><wsa:Address>%s</wsa:Address></wsa:EndpointReference></wsp:AppliesTo><wst:Lifetime>%s</wst:Lifetime><wst:RequestedSecurityToken>%s</wst:RequestedSecurityToken><wst:RequestedAttachedReference>%s</wst:RequestedAttachedReference><wst:RequestedUnattachedReference>%s</wst:RequestedUnattachedReference>`, tt, esc(addr), life, tokenXML, ref, ref)
		if proof != "" {
			fmt.Fprintf(&out, `<wst:RequestedProofToken><wst:BinarySecret>%s</wst:BinarySecret></wst:RequestedProofToken>`, proof)
		}
		out.WriteString(`</wst:RequestSecurityTokenResponse>`)
	}
	out.WriteString(`</wst:RequestSecurityTokenResponseCollection>`)
	ext := `<psf:extProperty Name="CID">` + owner + `</psf:extProperty>`
	if img := s.optionalOwnerPhoto(ctx); len(img) != 0 {
		// CIdentity::GetRoamingUserTileUrl reads these two IDCRL extended
		// properties on the selected sign-in identity (not on roster entries).
		ext += `<psf:extProperty Name="UserTileUrl">` + esc(ownerTileURL(s.cfg, img, now)) + `</psf:extProperty><psf:extProperty Name="IDTileTimestamp">` + created + `</psf:extProperty>`
	}
	header := `<wsa:Action S:mustUnderstand="1">` + trust + `/RSTR/Issue</wsa:Action><wsa:To S:mustUnderstand="1">http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous</wsa:To><wsse:Security><wsu:Timestamp wsu:Id="TS"><wsu:Created>` + created + `</wsu:Created><wsu:Expires>` + now.Add(5*time.Minute).Format(time.RFC3339) + `</wsu:Expires></wsu:Timestamp></wsse:Security><psf:pp><psf:serverVersion>1</psf:serverVersion><psf:PUID>` + owner + `</psf:PUID><psf:configVersion>3.0.0.0</psf:configVersion><psf:uiVersion>3.0.0.0</psf:uiVersion><psf:authstate>0x48803</psf:authstate><psf:reqstatus>0x0</psf:reqstatus><psf:serverInfo ServerTime="` + created + `">Local Passport</psf:serverInfo><psf:cookies/><psf:browserCookies/><psf:credProperties><psf:credProperty Name="CID">` + owner + `</psf:credProperty></psf:credProperties><psf:extProperties>` + ext + `</psf:extProperties><psf:response/></psf:pp>`
	envelope(w, soap12, 200, header, out.String())
}
