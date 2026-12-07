package wa

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"whatsmsn/internal/bridge"
)

// Use separate real SQLite stores and explicit pairing/events. No test contacts
// WhatsApp, issues a pairing request or logs out a real linked device.
func recoveryFixture(t *testing.T) (*recoveryRun,*Client,types.JID) {
	t.Helper()
	active,h,_:=openTest(t)
	saveTestDevice(t,active)
	mainID:=active.wa.Store.GetJID()
	active.handle(t.Context(),&events.PairSuccess{ID:mainID})
	r:=NewRecovery(active,h)
	s,err:=r.begin(time.Unix(1800000000,200000000));if err!=nil{t.Fatal(err)}
	tmp,err:=s.scratch(t.Context());if err!=nil{t.Fatal(err)}
	t.Cleanup(tmp.Close)
	other:=mainID;other.Device++
	return s,tmp,other
}

func TestRecoveryRejectsDifferentAccountBeforeContent(t *testing.T){
	s,tmp,secondary:=recoveryFixture(t)
	s.hub.Upsert("19@lid","existing")
	wrong:=secondary;wrong.User="199999"
	for _,bad:=range []types.JID{s.owner,s.owner.ToNonAD(),wrong,types.NewJID(s.owner.User,types.HiddenUserServer)} {
		if s.prePair(bad,"",""){t.Fatalf("accepted invalid companion %v",bad)}
	}
	msg:=event("77@lid","untrusted","not ours",s.started.Add(-time.Hour))
	if s.event(t.Context(),tmp,msg){t.Fatal("accepted unverified account event")}
	s.Upsert("77@lid","unknown");s.Merge("19@lid","77@s.whatsapp.net")
	if c:=s.hub.Contacts();len(c)!=1||c[0].ID!="19@lid"||c[0].Name!="existing"{t.Fatalf("unverified write changed main roster: %+v",c)}
	if !tmp.wa.Store.GetJID().IsEmpty()||s.active.wa.Store.GetJID()!=s.owner{t.Fatal("scratch acquired or changed the primary device identity")}
	var props waCompanionReg.DeviceProps
	if err:=proto.Unmarshal(tmp.wa.GetClientPayload().GetDevicePairingData().GetDeviceProps(),&props);err!=nil{t.Fatal(err)}
	if props.GetOs()!=s.label()||!props.GetRequireFullSync(){t.Fatal("temporary registration missing unique label or history request")}
}

func TestRecoveryArchivesOnlyAndLeavesPrimaryLiveDelivery(t *testing.T){
	s,tmp,secondary:=recoveryFixture(t)
	if !s.prePair(secondary,"",""){t.Fatal("rejected same account's distinct companion")}
	if err:=s.Incoming("77@lid","","too-early","before proof",s.started.Add(-time.Minute));!errors.Is(err,errRecoveryStopped){t.Fatal("preapproval alone allowed import",err)}
	s.confirm(secondary)
	stamp:=s.started.Add(-time.Hour).Truncate(time.Second)
	id:="77@lid"
	syncData:=&events.HistorySync{Data:&waHistorySync.HistorySync{Conversations:[]*waHistorySync.Conversation{{ID:&id,Messages:[]*waHistorySync.HistorySyncMsg{
		hist(uint64(stamp.Unix()),true,&waE2E.Message{Conversation:new("my older message")}),
		hist(uint64(stamp.Unix()+1),false,&waE2E.Message{Conversation:new("their older message")}),
	}}}}}
	for range 2 {if !s.event(t.Context(),tmp,syncData){t.Fatal("verified history import failed")}}
	m:=event(id,"current","arrived during recovery",s.started.Truncate(time.Second))
	if !s.event(t.Context(),tmp,m){t.Fatal("unexpected recovery handling failure")}
	if p:=s.hub.Pending();len(p)!=0{t.Fatal("replayed recovered history to Messenger",p)}
	if !s.active.handle(t.Context(),m){t.Fatal("active delivery failed")}
	if p:=s.hub.Pending();len(p)!=1||p[0].MessageID!="current"{t.Fatal("recovery consumed active notification",p)}
	h,err:=s.hub.History(id,0,20);if err!=nil||len(h)!=3||!h[2].Outbound||!h[2].Timestamp.Equal(stamp){t.Fatal("missing or duplicated recovery entries",h,err)}
	if contact:=s.hub.Contacts()[0];!contact.LastOutbound.Equal(stamp){t.Fatal("wrong recovered outbound clock",contact.LastOutbound)}
	ctx,cancel:=context.WithCancel(context.Background());cancel()
	if err:=s.Recovery.Finish(ctx);!errors.Is(err,context.Canceled){t.Fatal(err)}
	if err:=s.Import(id,"should not overwrite",[]bridge.HistoryEntry{{MessageID:"later",Timestamp:stamp,Text:"later"}});!errors.Is(err,errRecoveryStopped){t.Fatal("accepted writes after finish",err)}
	if err:=s.revoke(s.active);err==nil||!strings.Contains(err.Error(),s.label()){t.Fatal("failed to fence primary-device revocation",err)}
	if got:=s.active.wa.Store.GetJID();got!=s.owner{t.Fatal("finish changed primary identity",got)}
}

func TestRecoveryCannotRepopulateAnUnlinkedOrReusedAccount(t *testing.T){
	s,tmp,secondary:=recoveryFixture(t)
	if !s.prePair(secondary,"",""){t.Fatal("pair rejected")};s.confirm(secondary)
	s.Upsert("11@lid","before unlink")
	s.active.handle(t.Context(),&events.LoggedOut{})
	// A fresh grant would be required even if the exact same PN/AD-JID were
	// assigned again. Simulate the owner transition under the same lock.
	s.active.eventsMu.Lock();s.active.loggedOut=false;s.active.changeOwner(s.owner);s.active.eventsMu.Unlock()
	select{case <-s.ownerChanged:default:t.Fatal("owner change did not wake recovery")}
	if s.event(t.Context(),tmp,event("11@lid","stale","late",s.started.Add(-time.Hour))){t.Fatal("stale grant survived unlink and relink")}
	if len(s.hub.Contacts())!=0||len(s.hub.Pending())!=0{t.Fatal("in-flight recovery repopulated unlinked account")}
}
