package wa

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"whatsmsn/internal/bridge"
)

const recoveryLifetime = 15 * time.Minute

var errRecoveryStopped = errors.New("temporary history recovery is no longer authorized")

// Recovery never replaces the active transport. The scratch client's keys,
// databases and QR exist only in this process; after a crash the phone can
// still show a linked device, which must be removed from Linked devices.
type Recovery struct {
	active *Client
	hub *bridge.Hub
	mu sync.Mutex
	current *recoveryRun
	state, code string
	closed bool
}

type recoveryRun struct {
	*Recovery
	started time.Time
	owner types.JID // immutable original AD-JID, *including* its device number
	ownerChanged <-chan struct{}
	stop, done, settled chan struct{}
	authenticated chan struct{}
	cancel context.CancelFunc // scratch connection only
	// Below: protected by Recovery.mu.
	approved types.JID // verified in PrePairCallback, before pairing completes
	paired, pairingSettled, revoked, stopping bool
	processed int
	reason string
	result error
}

func NewRecovery(active *Client, h *bridge.Hub) *Recovery {
	return &Recovery{active:active,hub:h,state:"No temporary recovery is running."}
}

func (r *Recovery) Snapshot() (state,code string) {
	r.mu.Lock(); defer r.mu.Unlock()
	return r.state,r.code
}

func (r *Recovery) begin(now time.Time) (*recoveryRun,error) {
	r.active.ownerMu.RLock(); defer r.active.ownerMu.RUnlock()
	r.mu.Lock(); defer r.mu.Unlock()
	if r.closed { return nil,errors.New("recovery is closed") }
	if s:=r.current;s!=nil {
		select {case <-s.done: if s.result!=nil {return nil,s.result}; default: return nil,errors.New("a recovery is already running")}
	}
	id:=r.active.owner
	if direct(id).Server!=types.DefaultUserServer || id.Device==0 {return nil,errors.New("link the main WhatsApp device first")}
	s:=&recoveryRun{Recovery:r,started:now,owner:id,ownerChanged:r.active.ownerChanged,stop:make(chan struct{}),done:make(chan struct{}),settled:make(chan struct{}),authenticated:make(chan struct{},1)}
	r.current,r.state,r.code=s,"Preparing a separate temporary device…",""
	return s,nil
}

// parent is the application lifetime context, not the HTTP request context.
func (r *Recovery) Start(parent context.Context) error {
	if err:=parent.Err(); err!=nil{return err}
	if !r.active.wa.IsLoggedIn() { return errors.New("wait for the main WhatsApp device to connect before starting recovery") }
	s,err:=r.begin(time.Now());if err!=nil{return err}
	go s.run(parent)
	return nil
}

func (s *recoveryRun) stopLocked(reason string) {
	if s.stopping {return}
	s.stopping,s.reason=true,reason
	s.state,s.code="Finishing temporary recovery…",""
	close(s.stop)
	// Before a scan there are no credentials to revoke. Interrupt even a
	// stalled initial network connection. After approval keep it up for Logout.
	if s.approved.IsEmpty() && s.cancel!=nil{s.cancel()}
}
func (s *recoveryRun) stopWith(reason string){s.mu.Lock(); defer s.mu.Unlock(); s.stopLocked(reason)}

func (r *Recovery) Finish(ctx context.Context) error {
	r.mu.Lock();s:=r.current
	if s==nil{r.mu.Unlock();return nil}
	s.stopLocked("Recovery finished.");r.mu.Unlock()
	select{case <-s.done:return s.result;case <-ctx.Done():return ctx.Err()}
}
func (r *Recovery) Close() {
	r.mu.Lock();r.closed=true;r.mu.Unlock()
	ctx,cancel:=context.WithTimeout(context.Background(),20*time.Second);defer cancel()
	_ = r.Finish(ctx)
}

func (s *recoveryRun) label() string {return "WhatsMSN Recovery "+s.started.Local().Format("2006-01-02 15:04:05")}
func (s *recoveryRun) manualRemoval() error {
	return fmt.Errorf("temporary-device removal was not confirmed. On your phone, open Linked devices and remove only %s (or the device added at that scan time). If unsure, do not remove either device. Leave the original Messenger link in place. Restart the bridge after manual removal to start another recovery",s.label())
}

// Call only while holding active.ownerMu and Recovery.mu in that order.
func (s *recoveryRun) activeLocked() bool {
	return s.current==s && !s.stopping && s.active.ownerChanged==s.ownerChanged && s.active.owner==s.owner
}
func (s *recoveryRun) matchingCompanion(j types.JID) bool {
	return j.Device!=0 && j.Device!=s.owner.Device && direct(j)==direct(s.owner)
}

// whatsmeow calls this after checking the phone's signature and HMAC, before
// saving the device ID, confirming the pairing or starting any history sync.
func (s *recoveryRun) prePair(j types.JID, _, _ string) bool {
	s.active.ownerMu.RLock();defer s.active.ownerMu.RUnlock()
	s.mu.Lock();defer s.mu.Unlock()
	if !s.activeLocked() || !s.approved.IsEmpty() || !s.matchingCompanion(j) {
		if !s.stopping{s.reason="Pairing rejected: scan using the same WhatsApp account as the main link.";s.state,s.code=s.reason,""}
		return false
	}
	s.approved=j
	s.state,s.code="Matching account; completing temporary pairing…",""
	return true
}
func (s *recoveryRun) settleLocked() {if !s.pairingSettled{s.pairingSettled=true;close(s.settled)}}
func (s *recoveryRun) confirm(j types.JID) {
	s.mu.Lock();defer s.mu.Unlock()
	s.settleLocked()
	if s.approved!=j || !s.matchingCompanion(j) {s.stopLocked("Temporary identity could not be verified.");return}
	s.paired=true
	if !s.stopping {s.state,s.code="Temporary device linked. Waiting for history from the phone…",""}
}

// Serialize every write with main-account unlink, and with Finish. Checking
// only at scan time would let an in-flight sync repopulate a cleared account.
func (s *recoveryRun) guarded(fn func() error) error {
	s.active.ownerMu.RLock();defer s.active.ownerMu.RUnlock()
	s.mu.Lock();defer s.mu.Unlock()
	if !s.activeLocked(){s.stopLocked("Recovery stopped because the active link changed.");return errRecoveryStopped}
	if !s.paired{return errRecoveryStopped}
	if fn!=nil{return fn()};return nil
}
func (s *recoveryRun) Upsert(id,name string) { _=s.guarded(func()error{s.hub.Upsert(id,name);return nil}) }
func (s *recoveryRun) Merge(from,to string){ _=s.guarded(func()error{s.hub.Merge(from,to);return nil}) }
func (s *recoveryRun) Import(id,name string,entries []bridge.HistoryEntry) error {
	// The active socket owns all new inbound delivery. If temporary history
	// wins the race, an entry in history would suppress that real notification.
	// The call owns its input slice; timestamps on the wire are whole seconds.
	cut:=s.started.Truncate(time.Second)
	entries=slices.DeleteFunc(entries,func(m bridge.HistoryEntry)bool{return !m.Outbound && !m.Timestamp.Before(cut)})
	return s.guarded(func()error{
		if err:=s.hub.Import(id,name,entries);err!=nil{return err}
		s.processed+=len(entries)
		s.state=fmt.Sprintf("Temporary recovery: %d message records processed (including duplicates). Finish when ready; the phone controls available history.",s.processed)
		return nil
	})
}
func (s *recoveryRun) Incoming(id,name,mid,text string,ts time.Time) error {
	// Old off-device messages are archive records, never new unread messages.
	return s.Import(id,name,[]bridge.HistoryEntry{{MessageID:mid,Text:text,Timestamp:ts}})
}

func (s *recoveryRun) event(ctx context.Context,c *Client,e any) bool {
	switch v:=e.(type){
	case *events.PairSuccess:
		s.confirm(v.ID)
	case *events.Connected:
		s.confirm(c.wa.Store.GetJID())
		select{case s.authenticated<-struct{}{}:default:}
	case *events.PairError:
		s.mu.Lock();s.settleLocked();reason:=s.reason;if reason==""{reason="Temporary pairing failed."};s.stopLocked(reason);s.mu.Unlock()
	case *events.LoggedOut:
		s.mu.Lock();s.revoked=true;s.stopLocked("Temporary device was unlinked.");s.mu.Unlock()
		select{case s.authenticated<-struct{}{}:default:}
	case events.PermanentDisconnect:
		s.stopWith("Temporary connection ended.")
	case *events.HistorySync,*events.Message,*events.Contact,*events.AppStateSyncComplete:
		// Do not even traverse contacts/messages until both identities match.
		if err:=s.guarded(nil);err!=nil{return false}
		c.eventsMu.Lock();defer c.eventsMu.Unlock()
		switch data:=v.(type){
		case *events.HistorySync:return c.history(ctx,data.Data)
		case *events.Message:return c.message(ctx,data)
		case *events.Contact:c.contact(ctx,data)
		case *events.AppStateSyncComplete:if data.Name==appstate.WAPatchCriticalUnblockLow{return c.savedContacts(ctx)==nil}
		}
	}
	return true
}

func (s *recoveryRun) scratch(ctx context.Context) (*Client,error) {
	db,err:=sql.Open("sqlite","file:wa-history-recovery?mode=memory&cache=private&_pragma=foreign_keys(1)&_pragma=temp_store(MEMORY)&_pragma=secure_delete(1)")
	if err!=nil { return nil,err }
	return openStore(ctx,db,s,s.label())
}

func (s *recoveryRun) run(parent context.Context) {
	// Keep the scratch socket alive for bounded revocation after the parent ends.
	connCtx,cancel:=context.WithTimeout(context.Background(),recoveryLifetime+15*time.Second)
	s.mu.Lock();s.cancel=cancel;if s.stopping{cancel()};s.mu.Unlock()
	lifetime,stopLife:=context.WithTimeout(parent,recoveryLifetime)
	watch:=context.AfterFunc(lifetime,func(){s.stopWith("Temporary recovery session ended.")})
	var c *Client
	defer func(){
		watch();stopLife()
		s.stopWith("Temporary recovery ended.")
		var revokeErr error
		if c!=nil {revokeErr=s.revoke(c);cancel();c.Close()} else {cancel()}
		s.mu.Lock();defer s.mu.Unlock()
		s.code="";s.result=revokeErr
		if revokeErr!=nil {
			s.state=revokeErr.Error()
		} else {
			linkStatus:="No temporary link was saved."
			if s.paired || s.revoked {linkStatus="The temporary device is unlinked."}
			s.state=fmt.Sprintf("%s %s %d message records processed. The original link was not changed.",s.reason,linkStatus,s.processed)
		}
		close(s.done)
	}()
	var err error
	c,err=s.scratch(connCtx)
	if err!=nil{s.stopWith("Could not open the private in-memory recovery store.");return}
	c.wa.BackgroundEventCtx=connCtx;c.wa.PrePairCallback=s.prePair
	c.wa.AddEventHandlerWithSuccessStatus(func(e any)bool{return s.event(lifetime,c,e)})
	codes,err:=c.wa.GetQRChannel(connCtx)
	if err==nil {err=c.wa.ConnectContext(connCtx)}
	if err!=nil {s.stopWith("Could not connect the temporary device.");return}
	for {
		select {
		case <-s.ownerChanged:s.stopWith("Recovery stopped because the active link changed.");return
		case <-s.stop:return
		case q,ok:=<-codes:
			if !ok {
				codes=nil
				s.mu.Lock()
				if s.approved.IsEmpty() {s.stopLocked("Temporary pairing ended.")}
				s.mu.Unlock()
				continue
			}
			s.mu.Lock()
			if !s.stopping {
				switch q.Event {
				case whatsmeow.QRChannelEventCode:if s.approved.IsEmpty() && s.reason=="" {s.code=q.Code;s.state="Scan this temporary QR with the already linked account."}
				case whatsmeow.QRChannelSuccess.Event:s.code=""
				case whatsmeow.QRChannelTimeout.Event:s.stopLocked("Temporary QR expired.")
				default: reason:=s.reason;if reason==""{reason="Temporary pairing failed."};s.stopLocked(reason)
				}
			}
			s.mu.Unlock()
		}
	}
}

// Only the isolated client's own AD-JID may be revoked. Failure destroys the
// memory database anyway and gives the user narrowly scoped phone instructions.
func (s *recoveryRun) revoke(c *Client) error {
	s.mu.Lock(); approved,revoked:=s.approved,s.revoked;s.mu.Unlock()
	if approved.IsEmpty() || revoked{return nil}
	select{case <-s.settled:case <-time.After(3*time.Second):return s.manualRemoval()}
	s.mu.Lock();paired,revoked:=s.paired,s.revoked;s.mu.Unlock()
	if revoked{return nil}
	if c==s.active || !paired || !s.matchingCompanion(approved) || c.wa.Store.GetJID()!=approved{return s.manualRemoval()}
	s.active.ownerMu.RLock()
	activeNow:=s.active.owner
	s.active.ownerMu.RUnlock()
	if direct(activeNow)==direct(approved) && activeNow.Device==approved.Device{return s.manualRemoval()}
	ctx,cancel:=context.WithTimeout(context.Background(),8*time.Second);defer cancel()
	// PairSuccess precedes the authenticated reconnect. If the user clicks
	// Finish immediately after scanning, wait briefly for that socket rather
	// than sending an unlink on the pre-login connection.
	for !c.wa.IsLoggedIn() {
		select {case <-s.authenticated: case <-ctx.Done():return s.manualRemoval()}
		s.mu.Lock()
		revoked=s.revoked
		s.mu.Unlock()
		if revoked {return nil}
	}
	if err:=c.wa.Logout(ctx);err!=nil{return s.manualRemoval()}
	return nil
}
