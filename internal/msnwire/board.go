package msnwire

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"log"
	"mime"
	"net/textproto"
	"strings"
	"time"
	"unicode/utf8"

	"whatsmsn/internal/bridge"
)

type board struct {
	*socket
	ns        *session
	ownerCaps string
	id        string
	peer      bridge.Contact
	transfer  avatarTransfer
	ctx       context.Context
	offers    chan bridge.ImageOffer
	file      *fileTransfer
	retired   [32]string // recently closed native calls; ignore delayed/replayed invites
	nextCall  int
	partials  [2]packet
	slpTimer  *time.Timer
}

func (s *server) switchboard(p *socket, f frame) {
	a := f.args
	ans := a[0] == "ANS"
	if (!ans && len(a) != 4) || (ans && len(a) != 5) {
		p.line("911 %s", f.trid())
		return
	}
	s.mu.Lock()
	n := s.owner
	s.mu.Unlock()
	if n == nil {
		p.line("911 %s", f.trid())
		return
	}
	email, ep, hasEP := strings.Cut(a[2], ";")
	if !strings.EqualFold(email, s.cfg.Email) || hasEP && !strings.EqualFold(ep, n.endpoint) {
		p.line("911 %s", f.trid())
		return
	}
	n.mu.Lock()
	i, ok := n.invites[a[3]]
	valid := ok && time.Now().Before(i.expires) && n.ctx.Err() == nil && (ans == (i.peer.ID != "")) && (!ans || a[4] == i.id)
	ownerCaps := n.ownerCaps
	if valid {
		delete(n.invites, a[3])
	}
	n.mu.Unlock()
	if !valid {
		p.line("911 %s", f.trid())
		return
	}
	stop := context.AfterFunc(n.ctx, func() { p.Close() })
	defer stop()
	p.SetReadDeadline(time.Time{})
	ctx, cancel := context.WithCancel(n.ctx)
	defer cancel()
	b := &board{socket: p, ns: n, id: i.id, peer: i.peer, ownerCaps: ownerCaps, ctx: ctx, offers: make(chan bridge.ImageOffer, 1)}
	defer b.leave()
	if ans {
		if p.line("IRO %s 1 1 %s %s %s", f.trid(), i.peer.Email, display(i.peer), capabilities) != nil || p.line("ANS %s OK", f.trid()) != nil || b.ownerJoined() != nil {
			return
		}
		b.join()
	} else if p.line("USR %s OK %s WhatsMSN", f.trid(), a[2]) != nil {
		return
	}
	// One reader, one state-machine owner. In particular, offer notifications,
	// cancellation and ACKs can be processed while a media operation is pending.
	frames := make(chan frame)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer cancel()
		for {
			f, err := p.read()
			if err != nil {
				return
			}
			select {
			case frames <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	defer func() {
		cancel()
		p.Close()
		b.dropFile()
		b.clearPartials()
		<-readDone
	}()
	for {
		var offer <-chan bridge.ImageOffer
		var result <-chan fileResult
		var expired <-chan struct{}
		var stream <-chan struct{}
		var partialTimeout <-chan time.Time
		if b.file == nil {
			offer = b.offers
		} else {
			expired, result = b.file.ctx.Done(), b.file.result
			if b.file.phase == fileStreaming {
				stream = streamReady
			}
		}
		if b.slpTimer != nil {
			partialTimeout = b.slpTimer.C
		}
		select {
		case <-ctx.Done():
			return
		case o := <-offer:
			if b.offerFile(o) != nil {
				return
			}
			continue
		case <-expired:
			if b.abortFile() != nil {
				return
			}
			continue
		case r := <-result:
			if b.fileResult(r) != nil {
				return
			}
			continue
		case <-stream:
			if b.sendFileChunk() != nil {
				return
			}
			continue
		case <-partialTimeout:
			b.clearPartials()
			continue
		case f = <-frames:
		}
		a = f.args
		switch a[0] {
		case "OUT":
			return
		case "CAL":
			if len(a) != 3 {
				return
			}
			if strings.EqualFold(a[2], s.cfg.Email) {
				// A native 14.x client rings itself first and waits for its
				// primary (bare-address) join before opening the send queue.
				if p.line("CAL %s RINGING %s", f.trid(), b.id) != nil || b.ownerJoined() != nil {
					return
				}
				continue
			}
			if b.peer.ID != "" {
				p.line("215 %s", f.trid())
				continue
			}
			c, ok := s.hub.ByEmail(a[2])
			if !ok {
				p.line("208 %s", f.trid())
				continue
			}
			b.peer = c
			if p.line("CAL %s RINGING %s", f.trid(), b.id) != nil || p.line("JOI %s %s %s", c.Email, display(c), capabilities) != nil {
				return
			}
			b.join()
		case "MSG":
			if len(a) != 4 || b.peer.ID == "" {
				p.line("NAK %s", f.trid())
				continue
			}
			if !b.message(f) {
				return
			}
		default:
			p.line("500 %s", f.trid())
		}
	}
}
func (b *board) ownerJoined() error { return b.line("JOI %s WhatsMSN %s", b.ns.cfg.Email, b.ownerCaps) }
func (b *board) join() {
	n := b.ns
	group := strings.HasSuffix(b.peer.ID, "@g.us")
	n.mu.Lock()
	n.boards[b.peer.ID] = b
	if group {
		if n.roomBoards == nil {
			n.roomBoards = make(map[*board]struct{})
		}
		n.roomBoards[b] = struct{}{}
	}
	n.mu.Unlock()
	if group {
		select {
		case n.roomOpened <- b.peer:
		case <-n.ctx.Done():
		}
	}
	n.signal()
}
func (b *board) leave() {
	n := b.ns
	n.mu.Lock()
	if n.boards[b.peer.ID] == b {
		delete(n.boards, b.peer.ID)
	}
	delete(n.roomBoards, b)
	n.mu.Unlock()
	n.signal()
}
func (b *board) payload(data []byte) error {
	return b.send("MSG "+b.peer.Email+" "+display(b.peer), data)
}

const textHeaders = "MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n"

func (b *board) sendText(sender, name, text string) error {
	header := "MSG " + sender + " " + name
	// 1664-byte switchboard payload limit. Older clients handle a series of
	// ordinary messages; never cut a UTF-8 code point between frames.
	for {
		n := min(len(text), 1664-len(textHeaders))
		for n < len(text) && n > 0 && !utf8.RuneStart(text[n]) {
			n--
		}
		if n == 0 && len(text) > 0 {
			return errFrame
		}
		if err := b.send(header, []byte(textHeaders+text[:n])); err != nil {
			return err
		}
		text = text[n:]
		if len(text) == 0 {
			return nil
		}
	}
}
func splitMIME(data []byte) (textproto.MIMEHeader, []byte, error) {
	i := bytes.Index(data, []byte("\r\n\r\n"))
	if i < 0 || i > 16<<10 {
		return nil, nil, errFrame
	}
	h, err := textproto.NewReader(bufio.NewReader(bytes.NewReader(data[:i+4]))).ReadMIMEHeader()
	return h, data[i+4:], err
}
func (b *board) message(f frame) bool {
	h, body, err := splitMIME(f.body)
	mode := f.args[2]
	if err == nil {
		media, params, e := mime.ParseMediaType(h.Get("Content-Type"))
		err = e
		if err == nil {
			switch media {
			case "text/plain":
				if (params["charset"] != "" && !strings.EqualFold(params["charset"], "UTF-8")) || !utf8.Valid(body) || len(body) == 0 || h.Get("Chunks") != "" || h.Get("Chunk") != "" {
					err = errFrame
					break
				}
				ctx, cancel := context.WithTimeout(b.ns.ctx, 30*time.Second)
				err = b.ns.hub.Send(ctx, b.peer.ID, string(body))
				cancel()
				if traceEnabled {
					switch {
					case err == nil:
						log.Print("MSNP outgoing text accepted by WhatsApp")
					case errors.Is(err, context.DeadlineExceeded):
						log.Print("MSNP outgoing text failed: transport timeout")
					case errors.Is(err, context.Canceled):
						log.Print("MSNP outgoing text failed: session canceled")
					default:
						log.Print("MSNP outgoing text failed: transport rejected")
					}
				}
			case "application/x-msnmsgrp2p":
				// D requests a switchboard delivery ACK, independent of the
				// peer's P2P acknowledgement and MSNSLP application response.
				if (mode == "A" || mode == "D" || mode == "S") && b.line("ACK %s", f.trid()) != nil {
					return false
				}
				if e := b.p2p(h, body); e != nil {
					if traceEnabled {
						log.Print("MSNP switchboard P2P frame rejected")
					}
					return errors.Is(e, errFrame)
				}
				return true
			case "text/x-msmsgscontrol", "text/x-clientcaps": // Typing/capability notices are local and do not create WA messages.
				if traceEnabled {
					log.Print("MSNP switchboard notice (not a text send)")
				}
			default:
				err = errors.New("unsupported message type")
			}
		}
	}
	if err != nil {
		if mode != "U" {
			return b.line("NAK %s", f.trid()) == nil
		}
		return true
	}
	if mode == "A" || mode == "D" || mode == "S" {
		return b.line("ACK %s", f.trid()) == nil
	}
	return true
}
