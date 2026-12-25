package msnweb

import (
	"encoding/xml"
	"fmt"
	"testing"
	"time"

	"whatsmsn/internal/bridge"
)

func TestCachedRosterPromotesNewActivityAtCapacity(t *testing.T) {
	f := setup(t)
	groups := make(map[string]string, bridge.MessengerRosterLimit)
	for i := 1; i <= bridge.MessengerRosterLimit; i++ {
		groups[fmt.Sprintf("%d@g.us", i)] = fmt.Sprintf("Room%04d", i)
	}
	if err := f.h.SetGroups(groups); err != nil { t.Fatal(err) }
	f.h.Upsert(f.peer.ID, "Zulu")
	// Full books and deltas are merged by the real client. Apply tombstones
	// in wire order, ensuring a promoted contact fits at the time it is read.
	cache := map[string]bool{}
	hdr := `<ABAuthHeader xmlns="` + ab + `"><TicketToken>` + esc(ticket(f.c, "contacts.msn.com", time.Now().Truncate(time.Second))) + `</TicketToken></ABAuthHeader>`
	readBook := func(delta bool) (first, last string) {
		t.Helper()
		b := fmt.Sprintf(`<ABFindContactsPaged xmlns="%s"><deltasOnly>%t</deltasOnly></ABFindContactsPaged>`, ab, delta)
		r := f.request("POST", f.c.WebURL+"/abservice/abservice.asmx", "", soap(soap11, hdr, b))
		var doc struct {
			Contacts []struct {
				ID string `xml:"contactId"`
				Type string `xml:"contactInfo>contactType"`
				Annotations []struct { Name, Value string } `xml:"contactInfo>annotations>Annotation"`
				Deleted bool `xml:"fDeleted"`
			} `xml:"Body>ABFindContactsPagedResponse>ABFindContactsPagedResult>Contacts>Contact"`
		}
		if r.Code != 200 { t.Fatalf("book failed: %d", r.Code) }
		if err := xml.Unmarshal(r.Body.Bytes(), &doc); err != nil { t.Fatal(err) }
		rank := 0
		for _, c := range doc.Contacts {
			if c.Type == "Me" { continue }
			if c.Deleted { delete(cache, c.ID); continue }
			rank++
			var orders []string
			for _, a := range c.Annotations {
				if a.Name == "Live.Favorite.Order" { orders = append(orders, a.Value) }
			}
			if len(orders) != 1 || orders[0] != fmt.Sprint(rank) {
				t.Fatalf("expected native sort rank %d, got %v", rank, orders)
			}
			if first == "" { first = c.ID }; last = c.ID
			cache[c.ID] = true
			if len(cache) > bridge.MessengerRosterLimit { t.Fatal("new contact inserted before space was available") }
		}
		if len(cache) != bridge.MessengerRosterLimit { t.Fatal("wrong native list size", len(cache)) }
		return first,last
	}
	_, previousLast := readBook(false)
	peerID := guid(f.peer.Email)
	if cache[peerID] { t.Fatal("inactive peer should initially be outside the window") }
	if err := f.h.Import(f.peer.ID, "", []bridge.HistoryEntry{{MessageID:"media", Timestamp:time.Unix(1000,0)}}); err != nil { t.Fatal(err) }
	first,_ := readBook(true)
	if first != peerID || cache[previousLast] { t.Fatal("delta failed to promote newly active peer and remove displaced room") }
	if all := f.h.Contacts(); len(all) != bridge.MessengerRosterLimit+1 { t.Fatal("projection removed a private directory entry") }
	m := f.request("POST", f.c.WebURL+"/abservice/SharingService.asmx", "", soap(soap11, hdr, `<FindMembership xmlns="`+ab+`"/>`))
	var memberships struct { Roles []struct { Members []struct { Email string `xml:"PassportName"`; Deleted bool `xml:"Deleted"` } `xml:"Members>Member"` } `xml:"Body>FindMembershipResponse>FindMembershipResult>Services>Service>Memberships>Membership"` }
	if err := xml.Unmarshal(m.Body.Bytes(), &memberships); err != nil || len(memberships.Roles) != 2 { t.Fatal("invalid membership snapshot",err) }
	for _,role := range memberships.Roles {
		active:=0
		for _,m := range role.Members {
			if !m.Deleted { active++ }
			if cache[guid(m.Email)] == m.Deleted { t.Fatal("membership disagrees with address book") }
		}
		if active!=bridge.MessengerRosterLimit { t.Fatal("wrong active membership count") }
	}
}
