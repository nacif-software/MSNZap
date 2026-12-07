package msnwire

import (
	"crypto/rand"
	"fmt"
	"time"
)

// P2Pv1 uses one identifier across all switchboard chunks of a message.
// The receipt references the final chunk's ACK token, not its starting token.
// https://ninawiki.preloading.dev/wiki/Protocols/MSNP/MSNC/P2Pv1_Headers
const relayChunk = 1202
const maxSLP = 128 << 10 // includes base64-encoded, deliberately ignored file previews

func (b *board) ack(p packet) error {
	return b.sendPacket(packet{id: b.nextID(), session: p.session, flags: 2, ackID: p.id, ackUID: p.ackID, ackSize: p.total})
}

func (b *board) clearPartials() {
	for i, q := range b.partials {
		if q.id != 0 {
			b.partials[i] = packet{}
			<-b.ns.slpSlots
		}
	}
	if b.slpTimer != nil {
		b.slpTimer.Stop()
		b.slpTimer = nil
	}
}

func (b *board) controlFragment(p packet) (packet, bool, error) {
	n := uint64(len(p.data))
	if p.id == 0 || p.session != 0 || p.app != 0 || (p.flags != 0 && p.flags != slpInfo) || n == 0 || n > relayChunk || p.total > maxSLP || p.offset > p.total || n > p.total-p.offset {
		return packet{}, false, errFrame
	}
	var free *packet
	for i := range b.partials {
		q := &b.partials[i]
		if q.id == 0 {
			free = q
			continue
		}
		if q.id != p.id {
			continue
		}
		if q.total != p.total || q.flags != p.flags || uint64(len(q.data)) != p.offset {
			return packet{}, false, errFrame
		}
		q.data = append(q.data, p.data...)
		if uint64(len(q.data)) < q.total {
			return packet{}, false, nil
		}
		p.data = q.data
		*q = packet{}
		<-b.ns.slpSlots
		if b.partials[0].id == 0 && b.partials[1].id == 0 {
			b.slpTimer.Stop()
			b.slpTimer = nil
		}
		return p, true, nil
	}
	if p.offset != 0 {
		return packet{}, false, errFrame
	}
	if n == p.total {
		return p, true, nil
	}
	if free == nil {
		return packet{}, false, errFrame
	}
	select {
	case b.ns.slpSlots <- struct{}{}:
	default:
		return packet{}, false, errFrame
	}
	*free = p
	free.data = make([]byte, len(p.data), int(p.total))
	copy(free.data, p.data)
	if b.slpTimer == nil {
		b.slpTimer = time.NewTimer(30 * time.Second)
	}
	return packet{}, false, nil
}

func newGUID() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("{%X-%X-%X-%X-%X}", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func slpVia() string { return "MSNSLP/1.0/TLP ;branch=" + newGUID() }

func (b *board) sendSLP(line, via, call string, seq uint64, typ, body string, flags uint32) error {
	raw := []byte(fmt.Sprintf("%s\r\nTo: <msnmsgr:%s>\r\nFrom: <msnmsgr:%s>\r\nVia: %s\r\nCSeq: %d\r\nCall-ID: %s\r\nMax-Forwards: 0\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s", line, b.ns.cfg.Email, b.peer.Email, via, seq, call, typ, len(body), body))
	p := packet{id: b.nextID(), ackID: random32(), total: uint64(len(raw)), flags: flags}
	for len(raw) > 0 {
		n := min(len(raw), relayChunk)
		p.data = raw[:n]
		if err := b.sendPacket(p); err != nil {
			return err
		}
		raw = raw[n:]
		p.offset += uint64(n)
		p.ackID++
	}
	return nil
}
