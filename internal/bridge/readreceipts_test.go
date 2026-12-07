package bridge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

type readRecorder struct {
	delivery
	owner string
	changed chan struct{}
	onSend func()
	mark func([]ReadTarget) error
	batches [][]ReadTarget
}

func (r *readRecorder) ReadOwner() (string, <-chan struct{}) { return r.owner, r.changed }
func (r *readRecorder) Send(ctx context.Context, id, text string) error {
	if r.onSend != nil { r.onSend() }
	return r.delivery.Send(ctx, id, text)
}
func (r *readRecorder) MarkRead(ctx context.Context, v []ReadTarget) error {
	if err := ctx.Err(); err != nil { return err }
	r.batches = append(r.batches, slices.Clone(v))
	if r.mark != nil { return r.mark(v) }
	return nil
}
func readFixture(t *testing.T, h *Hub) *readRecorder {
	t.Helper()
	r := &readRecorder{owner:"fixture:1@s.whatsapp.net", changed:make(chan struct{})}
	h.SetTransport(r)
	return r
}
func receive(t *testing.T, h *Hub, owner, chat, sender, key, mid, body string) {
	t.Helper()
	err := h.IncomingWithReadTarget(chat, "", key, body, time.Unix(100,0), ReadTarget{OwnerID:owner,ChatID:chat,SenderID:sender,MessageID:mid})
	if err != nil { t.Fatal(err) }
}
func readIDs(r *readRecorder) []string {
	var ids []string
	for _, v := range r.batches { for _, t := range v { ids = append(ids,t.MessageID) } }
	return ids
}

func TestReplyReadOnlyAfterConfirmedMSNReply(t *testing.T) {
	h := openTest(t,t.TempDir())
	r := readFixture(t,h)
	const a,b = "1@s.whatsapp.net","2@lid"
	receive(t,h,r.owner,a,"","first","first","hello")
	receive(t,h,r.owner,a,"","media","media","")
	receive(t,h,r.owner,b,"","other","other","elsewhere")
	if err := h.Import(a,"",[]HistoryEntry{{MessageID:"archive",Text:"history",Timestamp:time.Now()},{MessageID:"phone",Text:"echo",Outbound:true,Timestamp:time.Now()}}); err != nil { t.Fatal(err) }
	h.Delivered("first")
	h.ByEmail(emailFor(a))
	h.History(a,0,20)
	h.Photo(t.Context(),a)
	if len(r.batches) != 0 { t.Fatal("non-reply action produced a read receipt") }
	r.failure = errors.New("send rejected")
	if err:=h.Send(t.Context(),a,"answer"); err==nil || len(r.batches)!=0 { t.Fatal("unconfirmed send authorized reads") }
	r.failure=nil
	// The arrival has the same WA timestamp but crosses the local cutoff.
	entered, resume := make(chan struct{}), make(chan struct{})
	r.onSend=func(){close(entered); <-resume}
	sent:=make(chan error,1)
	go func(){ sent<-h.Send(t.Context(),a,"answer") }()
	<-entered
	receive(t,h,r.owner,a,"","late","late","late")
	close(resume)
	if err:=<-sent; err!=nil {t.Fatal(err)}
	r.onSend=nil
	if !slices.Equal(readIDs(r),[]string{"first","media"}) { t.Fatal("read set included history, another chat, or an arrival during send") }
	for _, target:=range r.batches[0] { if target.ChatID!=a || target.SenderID!="" || target.OwnerID!=r.owner || target.OwnerSession!=r.changed {t.Fatal("lost authenticated receipt identity")} }
	// Retransmission after a receipt must not enqueue it again.
	receive(t,h,r.owner,a,"","first","first","hello")
	if err:=h.Send(t.Context(),a,"again");err!=nil{t.Fatal(err)}
	if !slices.Equal(readIDs(r),[]string{"first","media","late"}){t.Fatal("acknowledged receipt replayed or later reply missed new arrival")}
}

func TestReplyReadOriginalAliasAndGroupAuthor(t *testing.T) {
	h:=openTest(t,t.TempDir()); r:=readFixture(t,h)
	const lid,pn,room="7@lid","70@s.whatsapp.net","88@g.us"
	receive(t,h,r.owner,lid,"","m","m","one")
	h.Merge(lid,pn)
	receive(t,h,r.owner,pn,"","n","n","two")
	if err:=h.SetGroup(room,"Room",true);err!=nil{t.Fatal(err)}
	for _, s:=range []struct{canonical,wire string}{{"7@lid",pn},{"9@lid","9@lid"}} {
		receive(t,h,r.owner,room,s.wire,GroupMessageID(s.canonical,"m"),"m","message")
	}
	if err:=h.Send(t.Context(),lid,"direct");err!=nil{t.Fatal(err)}
	if len(r.batches)!=2 || r.batches[0][0].ChatID!=lid && r.batches[1][0].ChatID!=lid || r.batches[0][0].ChatID!=pn && r.batches[1][0].ChatID!=pn {t.Fatal("merge lost exact PN/LID stanza destinations")}
	r.batches=nil
	if err:=h.Send(t.Context(),room,"group");err!=nil{t.Fatal(err)}
	if len(r.batches)!=2 {t.Fatal("group participants with colliding stanza IDs not separated")}
	for i,s:=range []string{pn,"9@lid"} {
		v:=r.batches[i]; if len(v)!=1 || v[0].ChatID!=room || v[0].SenderID!=s || v[0].MessageID!="m" {t.Fatal("group receipt rewrote its raw participant, chat or stanza ID")}
	}
}

func TestReplyReadPartialFailureRestartAndOfflineRetry(t *testing.T) {
	dir:=t.TempDir(); h:=openTest(t,dir);r:=readFixture(t,h)
	const peer="123@lid"
	for i:=range 101 { mid:=fmt.Sprint(i); receive(t,h,r.owner,peer,"",mid,mid,"") }
	r.mark=func(v []ReadTarget)error{ if len(v)==1{return errors.New("read failed")};return nil }
	var first [32]byte
	expires:=time.Now().Add(time.Hour)
	if err:=h.SendOnce(t.Context(),peer,"offline answer",first,expires);err!=nil{t.Fatal("failed receipt incorrectly rejected confirmed reply",err)}
	if len(r.batches)!=2 || len(r.batches[0])!=100 || len(r.batches[1])!=1 {t.Fatal("receipt calls not bounded at the service batch size")}
	if err:=h.Close();err!=nil{t.Fatal(err)}
	h=openTest(t,dir);r=readFixture(t,h)
	if err:=h.SendOnce(t.Context(),peer,"offline answer",first,expires);err!=nil{t.Fatal(err)}
	if len(r.batches)!=0{t.Fatal("restart or duplicate OIM triggered receipts")}
	if err:=h.Send(t.Context(),peer,"new answer");err!=nil{t.Fatal(err)}
	if !slices.Equal(readIDs(r),[]string{"100"}){t.Fatal("retry missed failed receipt or replayed acknowledged batch")}
}

func TestReplyReadOwnerAndResetIsolation(t *testing.T) {
	for _, action:=range []string{"same-device-relink","reset","transport-replaced"}{
		t.Run(action,func(t *testing.T){
			h:=openTest(t,t.TempDir());r:=readFixture(t,h)
			const peer="1@lid"
			receive(t,h,r.owner,peer,"","before","before","hello")
			r.onSend=func(){switch action {case "reset":h.Reset();case "transport-replaced":h.SetTransport(&delivery{});case "same-device-relink":close(r.changed);r.changed=make(chan struct{})}}
			if err:=h.Send(t.Context(),peer,"answer");err!=nil{t.Fatal(err)}
			if len(r.batches)!=0{t.Fatal("reply authorized receipts in a different session")}
			r.onSend=nil
			if action=="reset"{h.Upsert(peer,"");if err:=h.Send(t.Context(),peer,"new account");err!=nil||len(r.batches)!=0{t.Fatal("reset inherited old account receipt")}}
		})
	}
	h:=openTest(t,t.TempDir());r:=readFixture(t,h)
	const peer="1@lid"
	receive(t,h,"old:1@s.whatsapp.net",peer,"","old","old","hello")
	receive(t,h,r.owner,peer,"","current","current","hi")
	if err:=h.Send(t.Context(),peer,"answer"); err!=nil||!slices.Equal(readIDs(r),[]string{"current"}) {t.Fatal("reply marked another account's chat",err)}
}

func TestReplyReadSkipsKnownReadExactTargets(t *testing.T) {
	dir := t.TempDir()
	h := openTest(t, dir)
	r := readFixture(t, h)
	const room, a, b = "991@g.us", "91@lid", "92@lid"
	if err := h.SetGroup(room, "Room", true); err != nil {
		t.Fatal(err)
	}
	ingress := func(sender, id string) {
		receive(t, h, r.owner, room, sender, GroupMessageID(sender, id), id, "hello")
	}
	ingress(a, "after")
	if err := h.AlreadyRead([]ReadTarget{
		{OwnerID: r.owner, ChatID: room, SenderID: a, MessageID: "after"},
		{OwnerID: r.owner, ChatID: room, SenderID: a, MessageID: "before"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = openTest(t, dir)
	r = readFixture(t, h)
	if err := h.SetGroup(room, "Room", true); err != nil {
		t.Fatal(err)
	}
	ingress(a, "before")
	ingress(b, "before")
	if err := h.Send(t.Context(), room, "answer"); err != nil {
		t.Fatal(err)
	}
	if len(r.batches) != 1 || len(r.batches[0]) != 1 || r.batches[0][0].SenderID != b || r.batches[0][0].MessageID != "before" {
		t.Fatal("own-device reads did not retire only exact author/ID including out-of-order receipts")
	}
}

func TestReplyReadRevokedRoomDuringSend(t *testing.T) {
	h := openTest(t, t.TempDir())
	r := readFixture(t, h)
	const room, author = "991@g.us", "91@lid"
	if err := h.SetGroup(room, "Room", true); err != nil {
		t.Fatal(err)
	}
	receive(t, h, r.owner, room, author, GroupMessageID(author, "message"), "message", "hello")
	r.onSend = func() {
		if err := h.InvalidateGroupWrites(); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.Send(t.Context(), room, "answer"); err != nil || len(r.batches) != 0 {
		t.Fatal("confirmed reply to a no-longer-verified room granted read access", err)
	}
}
