package msnweb

import (
	"strings"
	"testing"
)

func TestABContactUpdateLocalAtomicAndDurable(t *testing.T) {
	f := setup(t)
	tokens := f.login(t)
	url := f.c.WebURL + "/abservice/abservice.asmx"
	call := func(tok, op string) (int, string) {
		r := f.request("POST", url, "", soap(soap11, `<ABAuthHeader xmlns="`+ab+`"><TicketToken>`+esc(tok)+`</TicketToken></ABAuthHeader>`, op))
		return r.Code, r.Body.String()
	}
	peer := `<Contact><contactId>` + guid(f.peer.Email) + `</contactId><contactInfo><lastName>Private alias</lastName></contactInfo><propertiesChanged>ContactLastName</propertiesChanged></Contact>`
	self := `<Contact><contactInfo><contactType>Me</contactType><annotations><Annotation><Name>MSN.IM.MPOP</Name><Value>1</Value></Annotation></annotations></contactInfo><propertiesChanged>Annotation</propertiesChanged></Contact>`
	update := func(contacts string) string {
		return `<ABContactUpdate xmlns="` + ab + `"><abId>` + defaultBook + `</abId><contacts>` + contacts + `</contacts></ABContactUpdate>`
	}
	if c, _ := call(tokens["storage.msn.com"], update(peer)); c == 200 {
		t.Fatal("cross-audience edit accepted")
	}
	token := tokens["contacts.msn.com"]
	if c, _ := call(token, update(peer+strings.Replace(self, "Annotation</propertiesChanged>", "Unsupported</propertiesChanged>", 1))); c == 200 {
		t.Fatal("unsupported property accepted")
	}
	find := `<ABFindContactsPaged xmlns="` + ab + `"/>`
	if _, b := call(token, find); strings.Contains(b, "Private alias") {
		t.Fatal("invalid batch partially committed")
	}
	if c, b := call(token, update(peer+self)); c != 200 || !strings.Contains(b, "ABContactUpdateResponse") {
		t.Fatalf("address book update failed: %s", b)
	}
	f.restart(t)
	if c, b := call(token, find); c != 200 || !strings.Contains(b, "<lastName>Private alias</lastName>") || !strings.Contains(b, "<Name>MSN.IM.MPOP</Name><Value>1</Value>") {
		t.Fatal("local edits did not survive reconnect")
	}
	if p, ok := f.h.ByEmail(f.peer.Email); !ok || p.Name != f.peer.Name || p.ID != f.peer.ID || f.wa.calls != 0 {
		t.Fatal("contact edit changed underlying WhatsApp identity or used transport")
	}
}
