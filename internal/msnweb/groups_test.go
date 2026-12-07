package msnweb

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestGroupAddressBookDepartureAndRejoin(t *testing.T) {
	f := setup(t)
	ticket := f.login(t)["contacts.msn.com"]
	const id = "120363000001111@g.us"
	set := func(name string, on bool) {
		t.Helper()
		if err := f.h.SetGroup(id, name, on); err != nil {
			t.Fatal(err)
		}
	}
	set("A & B", true)
	var room string
	for _, c := range f.h.Contacts() {
		if c.ID == id {
			room = guid(c.Email)
		}
	}
	if room == "" {
		t.Fatal("missing group contact")
	}
	read := func(name string, departed bool) {
		t.Helper()
		hdr := `<ABAuthHeader xmlns="` + ab + `"><TicketToken>` + esc(ticket) + `</TicketToken></ABAuthHeader>`
		res := f.request("POST", f.c.WebURL+"/abservice/abservice.asmx", "", soap(soap11, hdr, `<ABFindContactsPaged xmlns="`+ab+`"><deltasOnly>true</deltasOnly></ABFindContactsPaged>`))
		var book struct {
			C []struct {
				ID      string `xml:"contactId"`
				Name    string `xml:"contactInfo>displayName"`
				Deleted bool   `xml:"fDeleted"`
			} `xml:"Body>ABFindContactsPagedResponse>ABFindContactsPagedResult>Contacts>Contact"`
		}
		if res.Code != 200 || xml.Unmarshal(res.Body.Bytes(), &book) != nil {
			t.Fatal("invalid SOAP response")
		}
		found := 0
		for _, c := range book.C {
			if c.ID == room {
				found++
				if c.Deleted != departed || c.Name != name {
					t.Fatalf("wrong group update: %+v", c)
				}
			}
		}
		if found != 1 || strings.Contains(res.Body.String(), id) {
			t.Fatal("duplicate/missing room or exposed WhatsApp JID")
		}
	}
	read("[Grupo] A & B", false)
	set("Novo", true)
	read("[Grupo] Novo", false)
	set("", false)
	read("", true)
	set("Reaberto", true)
	read("[Grupo] Reaberto", false)
}
