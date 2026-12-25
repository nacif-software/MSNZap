package msnweb

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"whatsmsn/internal/bridge"
)

const defaultBook = "00000000-0000-0000-0000-000000000000"

// CID returns the stable positive Passport identity used in the book and MSNP profile.
func CID(email string) uint64 {
	b := sha256.Sum256([]byte(strings.ToLower(email)))
	return binary.BigEndian.Uint64(b[:8]) >> 1
}
func guid(email string) string {
	b := sha256.Sum256([]byte(strings.ToLower(email)))
	b[6] = b[6]&15 | 0x80
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
func (s *server) self() bridge.Contact { return bridge.Contact{Email: s.cfg.Email, Name: "WhatsApp"} }
func (s *server) book(w http.ResponseWriter, op *node) {
	method := op.name.Local
	// Return a mergeable snapshot for both initial and incremental reads. WLM's
	// existing local contact store must receive renamed contacts on reconnect.
	// Multiple rank changes can be delivered in the same second.
	stamp := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	contacts, excluded, err := s.h.MessengerBook()
	if err != nil {
		fault(w, soap11, "S:Server", "Address book unavailable")
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<%[1]sResponse xmlns="%[2]s"><%[1]sResult>`, method, ab)
	if method == "FindMembership" {
		b.WriteString(`<Services><Service><Memberships>`)
		for _, role := range []string{"Allow", "Reverse"} {
			fmt.Fprintf(&b, `<Membership><MemberRole>%s</MemberRole><Members>`, role)
			for _, c := range excluded {
				id := CID(c.Email)
				fmt.Fprintf(&b, `<Member xsi:type="PassportMember"><MembershipId>%d</MembershipId><Type>Passport</Type><State>Accepted</State><Deleted>true</Deleted><LastChanged>%s</LastChanged><PassportName>%s</PassportName><CID>%d</CID></Member>`, id, stamp, esc(c.Email), id)
			}
			for _, c := range contacts {
				id := CID(c.Email)
				fmt.Fprintf(&b, `<Member xsi:type="PassportMember"><MembershipId>%d</MembershipId><Type>Passport</Type><State>Accepted</State><Deleted>false</Deleted><LastChanged>%s</LastChanged><PassportName>%s</PassportName><IsPassportNameHidden>false</IsPassportNameHidden><PassportId>0</PassportId><CID>%d</CID></Member>`, id, stamp, esc(c.Email), id)
			}
			b.WriteString(`</Members><MembershipIsComplete>true</MembershipIsComplete></Membership>`)
		}
		fmt.Fprintf(&b, `</Memberships><Info><Handle><Id>0</Id><Type>Messenger</Type><ForeignId/></Handle><InverseRequired>false</InverseRequired><IsBot>false</IsBot></Info><Changes/><LastChange>%s</LastChange><Deleted>false</Deleted></Service></Services><OwnerNamespace><Info><Handle><Id>%s</Id><IsPassportNameHidden>false</IsPassportNameHidden><CID>0</CID></Handle><CreatorPuid>0</CreatorPuid><CreatorCID>%d</CreatorCID><CreatorPassportName>%s</CreatorPassportName><MessengerApplicationServiceCreated>true</MessengerApplicationServiceCreated></Info><Changes/><CreateDate>%s</CreateDate><LastChange>%s</LastChange></OwnerNamespace>`, stamp, defaultBook, CID(s.cfg.Email), esc(s.cfg.Email), stamp, stamp)
	} else {
		local, err := s.h.BookFields()
		if err != nil {
			fault(w, soap11, "S:Server", "Address book unavailable")
			return
		}
		groups, cs, book := "groups", "contacts", "ab"
		if method == "ABFindContactsPaged" {
			groups, cs, book = "Groups", "Contacts", "Ab"
		}
		fmt.Fprintf(&b, `<%s/><%s>`, groups, cs)
		contact := func(c bridge.Contact, kind string, rank int) {
			id := guid(c.Email)
			fields := local[id]
			name := esc(valueOr(fields, "displayName", c.Name))
			fmt.Fprintf(&b, `<Contact><contactId>%s</contactId><contactInfo>`, id)
			printAnnotations(&b, fields, rank, c.Name)
			fmt.Fprintf(&b, `<contactType>%s</contactType>`, kind)
			printField(&b, "quickName", valueOr(fields, "quickName", c.Name))
			if kind == "Regular" {
				printField(&b, "firstName", valueOr(fields, "firstName", c.Name))
			} else {
				printOptional(&b, fields, "firstName")
			}
			printOptional(&b, fields, "MiddleName")
			printOptional(&b, fields, "lastName")
			fmt.Fprintf(&b, `<passportName>%s</passportName><IsPassportNameHidden>false</IsPassportNameHidden><displayName>%s</displayName><puid>0</puid><CID>%d</CID>`, esc(c.Email), name, CID(c.Email))
			printOptional(&b, fields, "comment")
			fmt.Fprintf(&b, `<isMessengerUser>%t</isMessengerUser>`, kind == "Regular")
			printOptional(&b, fields, "isFavorite")
			printOptional(&b, fields, "hasSpace")
			if kind == "Regular" {
				fmt.Fprintf(&b, `<NetworkInfoList><NetworkInfo><DomainId>1</DomainId><DisplayName>%s</DisplayName><UserTileURL>%s</UserTileURL></NetworkInfo></NetworkInfoList>`, name, esc(TileURL(s.cfg, c.Email)))
			}
			if v, ok := fields["MessengerMemberInfo"]; ok {
				fmt.Fprintf(&b, `<MessengerMemberInfo><DisplayName>%s</DisplayName></MessengerMemberInfo>`, esc(v))
			}
			fmt.Fprintf(&b, `</contactInfo><propertiesChanged/><fDeleted>false</fDeleted><lastChange>%s</lastChange></Contact>`, stamp)
		}
		contact(s.self(), "Me", 0)
		// Free slots before introducing promoted contacts. Omission is not a
		// deletion for cached WLM stores, even on a full address book read.
		for _, c := range excluded {
			fmt.Fprintf(&b, `<Contact><contactId>%s</contactId><fDeleted>true</fDeleted><lastChange>%s</lastChange></Contact>`, guid(c.Email), stamp)
		}
		for i, c := range contacts {
			contact(c, "Regular", i+1)
		}
		fmt.Fprintf(&b, `</%s><CircleResult><CircleTicket/></CircleResult><%s><abId>%s</abId><abInfo><ownerPuid>0</ownerPuid><OwnerCID>%d</OwnerCID><ownerEmail>%s</ownerEmail><fDefault>true</fDefault><AddressBookType>Individual</AddressBookType><MessengerApplicationServiceCreated>true</MessengerApplicationServiceCreated></abInfo><lastChange>%s</lastChange><DynamicItemLastChanged>%s</DynamicItemLastChanged><RecentActivityItemLastChanged>%s</RecentActivityItemLastChanged><createDate>%s</createDate><propertiesChanged/></%s>`, cs, book, defaultBook, CID(s.cfg.Email), esc(s.cfg.Email), stamp, stamp, stamp, stamp, book)
	}
	fmt.Fprintf(&b, `</%[1]sResult></%[1]sResponse>`, method)
	err = envelope(w, soap11, 200, `<ServiceHeader xmlns="`+ab+`"><Version>14.0.0.0</Version><CacheKeyChanged>false</CacheKeyChanged></ServiceHeader>`, b.String())
	if err == nil && (method == "ABFindAll" || method == "ABFindContactsPaged") {
		s.h.AddressBookRead()
	}
}

// TileURL is a capability for precisely one contact's image, not a directory or account ticket.
func TileURL(c bridge.Config, email string) string {
	key := issueKey(c, "tile:"+email, time.Now().Truncate(time.Hour))
	// WLM's storage client appends its own query string to PreAuthURL.
	// Keep our contact capability in the path, independent of that query.
	return strings.TrimRight(c.WebURL, "/") + "/tiles/" + key + "/" + url.PathEscape(email) + ".png"
}

// Bind the owner capability to the actual bytes, not just the local Messenger
// address: a URL retained across a WhatsApp relink cannot reveal a new photo.
func ownerTileName(img []byte) string {
	return fmt.Sprintf("owner-%x", sha256.Sum256(img))
}

func ownerTileURL(c bridge.Config, img []byte, now time.Time) string {
	name := ownerTileName(img)
	key := issueKey(c, "self-tile:"+name, now.Truncate(time.Hour))
	return strings.TrimRight(c.WebURL, "/") + "/tiles/" + key + "/" + name + ".png"
}

// A failed/slow WhatsApp photo lookup must not fail a Passport or Storage login.
func (s *server) optionalOwnerPhoto(ctx context.Context) []byte {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	img, err := s.h.OwnPhoto(ctx)
	if err != nil || http.DetectContentType(img) != "image/png" {
		return nil
	}
	return img
}

func (s *server) tile(w http.ResponseWriter, r *http.Request) {
	key, name, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/tiles/"), "/")
	email, png := strings.CutSuffix(name, ".png")
	if !ok || !png || email == "" || strings.Contains(email, "/") {
		http.NotFound(w, r)
		return
	}
	var img []byte
	var e error
	if len(email) == len("owner-")+sha256.Size*2 && strings.HasPrefix(email, "owner-") {
		if !validKey(s.cfg, "self-tile:"+email, key, time.Now()) {
			http.NotFound(w, r)
			return
		}
		img, e = s.h.OwnPhoto(r.Context())
		if e == nil && (len(img) == 0 || ownerTileName(img) != email) {
			http.NotFound(w, r)
			return
		}
	} else if validKey(s.cfg, "tile:"+email, key, time.Now()) {
		c, found := s.h.ByEmail(email)
		if !found {
			http.NotFound(w, r)
			return
		}
		img, e = s.h.Photo(r.Context(), c.ID)
	} else {
		http.NotFound(w, r)
		return
	}
	if e != nil {
		http.Error(w, "Photo service unavailable", http.StatusServiceUnavailable)
		return
	}
	if len(img) == 0 || http.DetectContentType(img) != "image/png" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(img)))
	if r.Method != "HEAD" {
		w.Write(img)
	}
}
func (s *server) profile(ctx context.Context, w http.ResponseWriter, op *node) {
	alias := op.value("profileHandle", "Alias", "Name")
	res := op.value("profileHandle", "ResourceID")
	matches := func(c bridge.Contact) bool {
		return (alias != "" || res != "") &&
			(alias == "" || strings.EqualFold(alias, c.Email) || alias == strconv.FormatUint(CID(c.Email), 10)) &&
			(res == "" || res == guid(c.Email))
	}
	c := s.self()
	own := matches(c)
	if !own {
		found := false
		for _, contact := range s.h.Contacts() {
			if matches(contact) {
				c = contact
				found = true
				break
			}
		}
		if !found {
			fault(w, soap11, "S:Client", "Profile does not exist")
			return
		}
	}
	stamp := time.Now().UTC().Format(time.RFC3339)
	photo, u := "", ""
	attrs := op.child("profileAttributes", "ExpressionProfileAttributes")
	// Storage declares both selectors as xsd:boolean: "1" and "true" are equivalent.
	selected := func(name string) bool {
		v := strings.Trim(attrs.value(name), " \t\r\n")
		return v == "true" || v == "1"
	}
	if attrs == nil || selected("Photo") || selected("StaticUserTilePublicURL") {
		var img []byte
		if own {
			img = s.optionalOwnerPhoto(ctx)
			if len(img) != 0 {
				u = esc(ownerTileURL(s.cfg, img, time.Now()))
			}
		} else {
			var err error
			img, err = s.h.Photo(ctx, c.ID)
			if err != nil {
				fault(w, soap11, "S:Server", "Photo service unavailable")
				return
			}
			if len(img) != 0 && http.DetectContentType(img) == "image/png" {
				u = esc(TileURL(s.cfg, c.Email))
			}
		}
		if u != "" {
			digest := sha1.Sum(img) // SHA1Hash is mandated by the storage stream schema.
			photo = fmt.Sprintf(`<Photo><ResourceID>%s</ResourceID><Name>UserTile</Name><ItemType>Photo</ItemType><DateModified>%s</DateModified><DocumentStreams><DocumentStream xsi:type="PhotoStream"><DocumentStreamName>UserTileStatic</DocumentStreamName><MimeType>image/png</MimeType><DataSize>%d</DataSize><PreAuthURL>%s</PreAuthURL><DocumentStreamType>UserTileStatic</DocumentStreamType><SHA1Hash>%s</SHA1Hash><SizeX>96</SizeX><SizeY>96</SizeY></DocumentStream></DocumentStreams></Photo>`, guid("photo:"+c.Email), stamp, len(img), u, base64.StdEncoding.EncodeToString(digest[:]))
		}
	}
	body := fmt.Sprintf(`<GetProfileResponse xmlns="%s"><GetProfileResult><ResourceID>%s</ResourceID><DateModified>%s</DateModified><ExpressionProfile><ResourceID>%s</ResourceID><DateModified>%s</DateModified><Version>1</Version><Flags>0</Flags>%s<PersonalStatus/><PersonalStatusLastModified>%s</PersonalStatusLastModified><DisplayName>%s</DisplayName><DisplayNameLastModified>%s</DisplayNameLastModified><StaticUserTilePublicURL>%s</StaticUserTilePublicURL></ExpressionProfile></GetProfileResult></GetProfileResponse>`, op.name.Space, guid(c.Email), stamp, guid("exp:"+c.Email), stamp, photo, stamp, esc(c.Name), stamp, u)
	envelope(w, soap11, 200, "", body)
}
