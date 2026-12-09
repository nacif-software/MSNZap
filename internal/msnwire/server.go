// Package msnwire serves a single local WLM 2009 account over MSNP18.
package msnwire

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"whatsmsn/internal/bridge"
	"whatsmsn/internal/msnweb"
)

const maxBody = 1 << 20

var errFrame = errors.New("invalid MSNP frame")
var guid = regexp.MustCompile(`(?i)^\{[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\}$`)

var traceEnabled = os.Getenv("WHATSMSN_TRACE") == "1"

func trace(direction, verb string) {
	if !traceEnabled {
		return
	}
	switch verb {
	case "VER", "CVR", "USR", "ANS", "ADL", "RML", "UUX", "MSG", "QRY", "UUN", "SDG", "PUT", "DEL", "FQY", "UUM", "PNG", "QNG", "CHG", "CHL", "XFR", "CAL", "JOI", "IRO", "OUT", "BLP", "PRP", "ACK", "NAK", "SBS", "UBX", "NLN", "FLN", "RNG", "NOT", "208", "215", "241", "500", "540", "600", "911", "928":
	default:
		verb = "unrecognized"
	}
	log.Printf("MSNP %s %s", direction, verb)
}

type frame struct {
	args []string
	body []byte
}
type socket struct {
	net.Conn
	r       *bufio.Reader
	writeMu sync.Mutex
}

func (p *socket) read() (frame, error) {
	line, err := p.r.ReadSlice('\n')
	if err != nil {
		return frame{}, err
	}
	if !bytes.HasSuffix(line, []byte("\r\n")) {
		return frame{}, errFrame
	}
	for _, b := range line[:len(line)-2] {
		if b < ' ' || b == 127 {
			return frame{}, errFrame
		}
	}
	a := strings.Fields(string(line))
	if len(a) == 0 {
		return frame{}, errFrame
	}
	trace("received", a[0])
	f := frame{args: a}
	switch a[0] {
	case "ADL", "RML", "UUX", "MSG", "QRY", "UUN", "SDG", "PUT", "DEL", "FQY", "UUM":
		if len(a) < 3 {
			return frame{}, errFrame
		}
		n, err := strconv.ParseUint(a[len(a)-1], 10, 32)
		if err != nil || n > maxBody {
			return frame{}, errFrame
		}
		f.body = make([]byte, int(n))
		_, err = io.ReadFull(p.r, f.body)
		if err != nil {
			return frame{}, err
		}
	}
	return f, nil
}
func (p *socket) send(line string, body []byte) error {
	if traceEnabled {
		verb, _, _ := strings.Cut(line, " ")
		trace("sent", verb)
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if body != nil {
		line += " " + strconv.Itoa(len(body))
	}
	p.SetWriteDeadline(time.Now().Add(10 * time.Second))
	v := net.Buffers{[]byte(line + "\r\n")}
	if len(body) > 0 {
		v = append(v, body)
	}
	_, err := v.WriteTo(p.Conn)
	if err != nil {
		p.Close()
	}
	return err
}
func (p *socket) line(s string, args ...any) error { return p.send(fmt.Sprintf(s, args...), nil) }
func (f frame) trid() string {
	if len(f.args) < 2 {
		return "0"
	}
	if _, err := strconv.ParseUint(f.args[1], 10, 31); err != nil {
		return "0"
	}
	return f.args[1]
}

type server struct {
	hub       *bridge.Hub
	cfg       bridge.Config
	signedIn  func(context.Context)
	mu        sync.Mutex
	owner     *session
	fileSlots chan struct{} // bounded across all authenticated switchboards
	slpSlots  chan struct{}
}

// Serve closes ln and its connections on cancellation and waits for their
// handlers to return. NS and SB are distinguished by their first command.
func Serve(ctx context.Context, ln net.Listener, h *bridge.Hub, c bridge.Config, signedIn func(context.Context)) error {
	if c.Ticket == "" || c.Email == "" {
		return errors.New("MSNP credentials not configured")
	}
	s := server{hub: h, cfg: c, signedIn: signedIn, fileSlots: make(chan struct{}, 4), slpSlots: make(chan struct{}, 8)}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer func() { cancel(); ln.Close(); stop(); wg.Wait() }()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if remote, ok := conn.RemoteAddr().(*net.TCPAddr); ok && !remote.IP.IsLoopback() {
			conn.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer conn.Close()
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			defer stop()
			p := &socket{Conn: conn, r: bufio.NewReaderSize(conn, 16<<10)}
			conn.SetReadDeadline(time.Now().Add(90 * time.Second))
			f, err := p.read()
			if err != nil {
				return
			}
			switch f.args[0] {
			case "VER":
				s.notification(ctx, p, f)
			case "USR", "ANS":
				s.switchboard(p, f)
			default:
				p.line("911 %s", f.trid())
			}
		}()
	}
}

// Wire order: https://ninawiki.preloading.dev/wiki/Protocols/MSNP/Clients/Logs/WLM_2009
func (s *server) notification(ctx context.Context, p *socket, ver frame) {
	if len(ver.args) < 3 || !slices.Contains(ver.args[2:], "MSNP18") {
		p.line("VER %s 0", ver.trid())
		return
	}
	if p.line("VER %s MSNP18", ver.trid()) != nil {
		return
	}
	f, err := p.read()
	if err != nil || len(f.args) < 9 || f.args[0] != "CVR" {
		return
	}
	if p.line("CVR %s %s %s %s %s %s", f.trid(), f.args[7], f.args[7], f.args[7], s.cfg.WebURL, s.cfg.WebURL) != nil {
		return
	}
	f, err = p.read()
	if err != nil {
		return
	}
	a := f.args
	if len(a) != 5 || a[0] != "USR" || a[2] != "SSO" || a[3] != "I" || !strings.EqualFold(a[4], s.cfg.Email) {
		p.line("911 %s", f.trid())
		return
	}
	challenge := nonce(48)
	if p.line("USR %s SSO S MBI_KEY_OLD %s", f.trid(), challenge) != nil {
		return
	}
	f, err = p.read()
	if err != nil {
		return
	}
	a = f.args
	var reason string
	switch {
	case len(a) != 7 || a[0] != "USR" || a[2] != "SSO" || a[3] != "S" || !guid.MatchString(a[6]):
		reason = "invalid SSO frame"
	default:
		secret, ok := msnweb.OpenClearTicket(s.cfg, a[4], time.Now())
		if !ok {
			reason = "invalid service ticket"
		} else if !validProof(secret, challenge, a[5]) {
			reason = "invalid nonce proof"
		}
	}
	if reason != "" {
		if traceEnabled {
			log.Printf("MSNP rejected: %s", reason)
		}
		p.line("911 %s", f.trid())
		return
	}
	n := newSession(ctx, s, p, a[6])
	defer n.cancel()
	s.mu.Lock()
	if s.owner != nil {
		s.mu.Unlock()
		p.line("928 %s", f.trid())
		return
	}
	s.owner = n
	s.mu.Unlock()
	defer func() { n.cancel(); s.mu.Lock(); s.owner = nil; s.mu.Unlock() }()
	p.SetReadDeadline(time.Time{})
	if p.line("USR %s OK %s 1 0", f.trid(), s.cfg.Email) != nil {
		return
	}
	if p.line("SBS 0 null") != nil {
		return
	}
	cid := msnweb.CID(s.cfg.Email)
	profile := fmt.Sprintf("MIME-Version: 1.0\r\nContent-Type: text/x-msmsgsprofile; charset=UTF-8\r\nLoginTime: %d\r\nEmailEnabled: 0\r\nMemberIdHigh: %d\r\nMemberIdLow: %d\r\nABCHMigrated: 1\r\nMPOPEnabled: 0\r\nNickname: WhatsMSN\r\nClientIP: 127.0.0.1\r\nClientPort: 0\r\n\r\n", time.Now().Unix(), int32(cid>>32), int32(cid))
	if p.send("MSG Hotmail Hotmail", []byte(profile)) != nil || p.send("UBX 1:"+s.cfg.Email, []byte{}) != nil {
		return
	}
	n.run()
}
