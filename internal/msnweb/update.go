package msnweb

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"whatsmsn/internal/bridge"
)

// Change-list names do not always match their corresponding contactInfo elements.
var changeField = map[string]string{
	"DisplayName": "displayName", "ContactFirstName": "firstName", "ContactLastName": "lastName", "MiddleName": "MiddleName", "QuickName": "quickName", "Comment": "comment", "IsFavorite": "isFavorite", "HasSpace": "hasSpace", "Annotation": "annotations", "Annotations": "annotations", "Passport": "passportName", "ContactType": "contactType", "IsMessengerUser": "isMessengerUser", "MessengerMemberInfo": "MessengerMemberInfo",
}

// Only report schema vocabulary. Do not echo unrecognized element names,
// annotation keys, changed-list tokens or input values into diagnostic logs.
func traceUpdate(op *node, reason string) {
	if os.Getenv("WHATSMSN_TRACE") != "1" {
		return
	}
	labels := map[string]bool{}
	if cs := op.child("contacts"); cs != nil {
		for _, c := range cs.children {
			for _, p := range strings.Fields(c.value("propertiesChanged")) {
				if _, ok := changeField[p]; ok {
					labels[p] = true
					continue
				}
				switch p {
				case "ContactEmail", "ContactPhone", "ContactLocation", "ContactWebSite", "NetworkInfoList", "UserTileURL", "ContactPrimaryEmailType", "ContactAnnotation", "ContactDisplayName", "IsNotMobileVisible", "IsMobileIMEnabled", "GroupIds", "ContactGroupIds", "ContactQuickName", "Email", "ContactWebSiteType", "ContactComment", "ContactMiddleName":
					labels[p] = true
				default:
					labels["unknown"] = true
				}
			}
			if info := c.child("contactInfo"); info != nil {
				for _, n := range info.children {
					switch k := n.name.Local; k {
					case "annotations", "displayName", "contactType", "passportName", "firstName", "lastName", "MiddleName", "comment", "isFavorite", "isMessengerUser", "quickName", "hasSpace", "MessengerMemberInfo", "NetworkInfoList", "UserTileURL", "groupIds", "locations", "webSites", "emails", "phones", "isMobileIMEnabled", "IsNotMobileVisible", "birthdate", "CID":
						labels["element:"+k] = true
					default:
						labels["element:unknown"] = true
					}
				}
			}
		}
	}
	ks := make([]string, 0, len(labels))
	for k := range labels {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	log.Printf("msnweb ABContactUpdate detail=%s properties=%s", reason, strings.Join(ks, ","))
}
func safeAnnotation(key string) bool {
	if len(key) > 96 || !(strings.HasPrefix(key, "AB.") || strings.HasPrefix(key, "MSN.") || strings.HasPrefix(key, "Live.")) {
		return false
	}
	for _, r := range key {
		if !(r == '.' || r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}
func (s *server) updateBook(w http.ResponseWriter, op *node) {
	reject := func(reason string) {
		traceUpdate(op, reason)
		fault(w, soap11, "S:Client", "Invalid or unsupported address book change")
	}
	if id := op.value("abId"); id != "" && id != defaultBook {
		reject("book")
		return
	}
	cs := op.child("contacts")
	if cs == nil || len(cs.children) == 0 {
		reject("missing-contacts")
		return
	}
	self := s.self()
	selfID := guid(self.Email)
	var byID map[string]bridge.Contact
	var edits []bridge.BookField
	for _, c := range cs.children {
		info := c.child("contactInfo")
		if info == nil || c.name.Local != "Contact" {
			reject("missing-info")
			return
		}
		id := strings.ToLower(c.value("contactId"))
		if id == "" && info.value("contactType") == "Me" {
			id = selfID
		}
		peer := self
		if id != selfID {
			if byID == nil {
				byID = map[string]bridge.Contact{}
				for _, p := range s.h.Contacts() {
					byID[guid(p.Email)] = p
				}
			}
			var ok bool
			peer, ok = byID[id]
			if !ok {
				reject("unknown-contact")
				return
			}
		}
		changed := strings.Fields(c.value("propertiesChanged"))
		if len(changed) == 0 {
			reject("missing-properties")
			return
		}
		for _, p := range changed {
			key, ok := changeField[p]
			if !ok {
				reject("unsupported-property")
				return
			}
			n := info.child(key)
			if n == nil {
				reject("missing-field")
				return
			}
			val := n.text.String()
			if len(val) > 4096 {
				reject("field-size")
				return
			}
			switch key {
			case "annotations":
				if len(n.children) == 0 {
					reject("empty-annotations")
					return
				}
				for _, a := range n.children {
					name := a.value("Name")
					v := a.child("Value")
					if a.name.Local != "Annotation" || !safeAnnotation(name) || v == nil || len(v.children) > 0 || len(v.text.String()) > 4096 {
						reject("unsupported-annotation")
						return
					}
					edits = append(edits, bridge.BookField{Contact: id, Name: "anno:" + name, Value: v.text.String()})
				}
				continue
			case "MessengerMemberInfo":
				dn := n.child("DisplayName")
				if dn == nil || len(n.children) != 1 || len(dn.text.String()) > 4096 {
					reject("unsupported-member-info")
					return
				}
				val = dn.text.String()
			case "passportName":
				if !strings.EqualFold(val, peer.Email) {
					reject("immutable-passport")
					return
				}
				continue
			case "contactType":
				expected := "Regular"
				if id == selfID {
					expected = "Me"
				}
				if val != expected {
					reject("immutable-type")
					return
				}
				continue
			case "isMessengerUser":
				v, err := strconv.ParseBool(val)
				if err != nil || v != (id != selfID) {
					reject("immutable-membership")
					return
				}
				continue
			case "isFavorite", "hasSpace":
				v, err := strconv.ParseBool(val)
				if err != nil {
					reject("invalid-boolean")
					return
				}
				val = strconv.FormatBool(v)
			default:
				if len(n.children) > 0 {
					reject("unexpected-structure")
					return
				}
			}
			edits = append(edits, bridge.BookField{Contact: id, Name: key, Value: val})
		}
	}
	if err := s.h.SaveBookFields(edits); err != nil {
		fault(w, soap11, "S:Server", "Address book update failed")
		return
	}
	traceUpdate(op, "accepted")
	envelope(w, soap11, 200, "", `<ABContactUpdateResponse xmlns="`+ab+`"/>`)
}

func valueOr(fields map[string]string, key, otherwise string) string {
	if v, ok := fields[key]; ok {
		return v
	}
	return otherwise
}
// WLM reads this numeric property independently of the isFavorite flag.
const orderAnnotation = "Live.Favorite.Order"

func printAnnotations(b *strings.Builder, f map[string]string, rank int, baseName string) {
	var keys []string
	for k := range f {
		if strings.HasPrefix(k, "anno:") && !(rank > 0 && k == "anno:"+orderAnnotation) {
			keys = append(keys, k)
		}
	}
	if _, exists := f["anno:AB.NickName"]; rank > 0 && !exists {
		keys = append(keys, "anno:AB.NickName")
	}
	if len(keys) == 0 {
		return
	}
	sort.Strings(keys)
	b.WriteString("<annotations>")
	if rank > 0 {
		fmt.Fprintf(b, "<Annotation><Name>%s</Name><Value>%d</Value></Annotation>", orderAnnotation, rank)
	}
	for _, k := range keys {
		v := valueOr(f, k, baseName)
		fmt.Fprintf(b, "<Annotation><Name>%s</Name><Value>%s</Value></Annotation>", esc(strings.TrimPrefix(k, "anno:")), esc(v))
	}
	b.WriteString("</annotations>")
}
func printField(b *strings.Builder, key, v string) { fmt.Fprintf(b, "<%s>%s</%s>", key, esc(v), key) }
func printOptional(b *strings.Builder, f map[string]string, key string) {
	if v, ok := f[key]; ok {
		printField(b, key, v)
	}
}
