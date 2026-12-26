package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

// R6U1 is opaque RDP-UDP inside authenticated QUIC DATAGRAMs. No address or
// port is accepted from the wire. Stream 0 is the pairing confirmation.
const (
	udpUnavailable = "TCP · UDP 入口不可用"
	udpService     = "rdp6-direct/2"
	udpHeader      = 24
	udpChunk       = 1136 // 1160 with header, below the limit with our 1200-byte QUIC path
	udpMaxSize     = 4096
	udpMaxFlows    = 8
	udpMaxPartial  = 64
	udpAssemblyTTL = 500 * time.Millisecond
	udpQueueTTL    = 200 * time.Millisecond
	udpWait        = 8 * time.Second
	udpQuiet       = 15 * time.Second
)

func protocols() []string {
	if os.Getenv("RDP6_TCP_ONLY") == "1" {
		return []string{service}
	}
	return []string{udpService, service}
}

type udpKey struct {
	stream uint64 // client-initiated bidirectional QUIC stream ID / 4
	flow   uint32 // allocated at the viewer, one per local UDP source
}

type udpID struct {
	udpKey
	seq uint32
}

type udpPart struct {
	udpID
	size, index int
	data        []byte
}

func udpFrame(id udpID, side byte, payload []byte, index int) []byte {
	off := index * udpChunk
	chunk := payload[off:min(off+udpChunk, len(payload))]
	p := make([]byte, udpHeader+len(chunk))
	copy(p, "R6U1")
	binary.BigEndian.PutUint64(p[4:], id.stream)
	binary.BigEndian.PutUint32(p[12:], id.flow)
	binary.BigEndian.PutUint32(p[16:], id.seq)
	binary.BigEndian.PutUint16(p[20:], uint16(len(payload)))
	p[22], p[23] = byte(index), side
	copy(p[udpHeader:], chunk)
	return p
}

func parseUDP(p []byte, from byte) (udpPart, bool) {
	if len(p) <= udpHeader || len(p) > udpHeader+udpChunk || string(p[:4]) != "R6U1" || p[23] != from {
		return udpPart{}, false
	}
	id := udpID{udpKey{binary.BigEndian.Uint64(p[4:]), binary.BigEndian.Uint32(p[12:])}, binary.BigEndian.Uint32(p[16:])}
	size, index := int(binary.BigEndian.Uint16(p[20:])), int(p[22])
	if id.stream == 0 || id.flow == 0 || id.seq == 0 || size < 1 || size > udpMaxSize || index*udpChunk >= size || len(p)-udpHeader != min(udpChunk, size-index*udpChunk) {
		return udpPart{}, false
	}
	return udpPart{id, size, index, p[udpHeader:]}, true
}

type partialUDP struct {
	at   time.Time
	buf  []byte
	mask byte
}
type udpAssembly map[udpID]*partialUDP

func (a udpAssembly) expire(now time.Time) (dropped uint64) {
	for id, v := range a {
		if now.Sub(v.at) >= udpAssemblyTTL {
			delete(a, id)
			dropped++
		}
	}
	return
}

// Fragment order is arbitrary. Nothing reaches a local socket until every
// fragment of one original datagram is present. Never retransmit or pad.
func (a udpAssembly) accept(p udpPart, now time.Time) ([]byte, uint64) {
	if p.size <= udpChunk {
		return p.data, 0
	}
	dropped := a.expire(now)
	v := a[p.udpID]
	if v == nil {
		if len(a) >= udpMaxPartial {
			return nil, dropped + 1
		}
		v = &partialUDP{at: now, buf: make([]byte, p.size)}
		a[p.udpID] = v
	}
	if len(v.buf) != p.size {
		return nil, dropped + 1
	}
	bit := byte(1 << p.index)
	if v.mask&bit == 0 {
		copy(v.buf[p.index*udpChunk:], p.data)
		v.mask |= bit
	}
	if int(v.mask) != (1<<((p.size+udpChunk-1)/udpChunk))-1 {
		return nil, dropped
	}
	delete(a, p.udpID)
	return v.buf, dropped
}

type udpStats struct {
	mode                    string
	sent, received, dropped uint64
}

func (s udpStats) label() string {
	if s.mode == "" {
		return "TCP · 等待桌面"
	}
	return s.mode
}
func (s udpStats) summary() string {
	return fmt.Sprintf("桌面传输  %s  |  UDP 发 %d 包  收 %d 包  本端丢弃 %d 次", s.label(), s.sent, s.received, s.dropped)
}

type udpFlow struct {
	addr           netip.AddrPort // viewer: exact local sender
	sock           *net.UDPConn   // host: connected only to the local RDP service
	lastTx, lastRx time.Time
	sent, received uint64
}

func (f *udpFlow) last() time.Time {
	if f.lastTx.After(f.lastRx) {
		return f.lastTx
	}
	return f.lastRx
}

type udpPacket struct {
	key  udpKey
	flow *udpFlow
	at   time.Time
	data []byte
}

// One relay per authenticated QUIC connection. No QUIC send holds mu: the
// library may block on congestion. An overloaded UDP path can only drop UDP.
type udpRelay struct {
	side, peer   byte
	target       *net.UDPAddr
	entry        *net.UDPConn
	disabled     string // immutable after construction
	reports      chan []byte
	outgoing     chan udpPacket
	readers      sync.WaitGroup
	mu           sync.Mutex
	streams      map[uint64]bool
	flows        map[udpKey]*udpFlow
	assembly     udpAssembly
	next         uint32
	entryFailed  bool
	since, first time.Time
	stats        udpStats
}

func newUDPRelay(host bool, state quic.ConnectionState, entry, target string) *udpRelay {
	r := &udpRelay{
		side: viewerSide, peer: hostSide,
		streams: make(map[uint64]bool), flows: make(map[udpKey]*udpFlow),
		assembly: make(udpAssembly), reports: make(chan []byte, 1), outgoing: make(chan udpPacket, 64),
	}
	if host {
		r.side, r.peer = hostSide, viewerSide
	}
	switch {
	case os.Getenv("RDP6_TCP_ONLY") == "1":
		r.disabled = "TCP · 已关闭 RDP-UDP"
	case state.TLS.NegotiatedProtocol != udpService || !state.SupportsDatagrams.Local || !state.SupportsDatagrams.Remote:
		r.disabled = "TCP · 未协商 UDP 转发"
	case host:
		dst, err := netip.ParseAddrPort(target)
		if err != nil || !dst.Addr().Is4() || !dst.Addr().IsLoopback() || dst.Port() == 0 {
			r.disabled = "TCP · UDP 目标不可用"
		} else {
			r.target = net.UDPAddrFromAddrPort(dst)
		}
	default:
		src, err := netip.ParseAddrPort(entry)
		if err == nil && src.Addr().Is4() && src.Addr().IsLoopback() && src.Port() != 0 {
			r.entry, _ = net.ListenUDP("udp4", net.UDPAddrFromAddrPort(src))
		}
		if r.entry == nil {
			r.disabled = udpUnavailable
		} else {
			r.readers.Go(func() { r.readLocal(r.entry, udpKey{}, nil) })
		}
	}
	return r
}

// TCP and UDP use separate ephemeral port allocators. If another program
// already holds the matching UDP port, try a fresh pair before falling back.
func openEntry(state quic.ConnectionState) (net.Listener, *udpRelay, error) {
	var fallback net.Listener
	var relay *udpRelay
	for range 3 {
		ln, err := net.Listen("tcp4", localEntry)
		if err != nil {
			if fallback != nil {
				break
			}
			return nil, nil, err
		}
		candidate := newUDPRelay(false, state, ln.Addr().String(), "")
		if fallback != nil {
			fallback.Close()
			relay.close()
		}
		fallback, relay = ln, candidate
		if relay.disabled != udpUnavailable {
			break
		}
	}
	return fallback, relay, nil
}

func (r *udpRelay) begin(stream uint64) {
	if stream == 0 || r.disabled != "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entryFailed {
		return
	}
	if len(r.streams) == 0 {
		r.since = time.Now()
		r.first = time.Time{}
		r.stats = udpStats{}
	}
	r.streams[stream] = true
}

func (r *udpRelay) remove(key udpKey) {
	if f := r.flows[key]; f != nil && f.sock != nil {
		f.sock.Close()
	}
	delete(r.flows, key)
	for id := range r.assembly {
		if id.udpKey == key {
			delete(r.assembly, id)
		}
	}
}

func (r *udpRelay) end(stream uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.streams, stream)
	for key := range r.flows {
		if key.stream == stream {
			r.remove(key)
		}
	}
	for id := range r.assembly {
		if id.stream == stream {
			delete(r.assembly, id)
		}
	}
}

// Called after monitor and all stream forwarders have returned.
func (r *udpRelay) close() {
	if r.entry != nil {
		r.entry.Close()
	}
	r.mu.Lock()
	clear(r.streams)
	for key := range r.flows {
		r.remove(key)
	}
	r.mu.Unlock()
	r.readers.Wait()
}

func (r *udpRelay) snapshot(now time.Time) udpStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stats.dropped += r.assembly.expire(now)
	s := r.stats
	switch {
	case r.disabled != "":
		s.mode = r.disabled
	case r.entryFailed:
		s.mode = udpUnavailable
	case len(r.streams) == 0:
		s.mode = "TCP · 等待桌面"
	case r.first.IsZero():
		s.mode = "TCP · 等待 RDP-UDP"
		if now.Sub(r.since) >= udpWait {
			s.mode = "TCP · 未检测到 RDP-UDP"
		}
	default:
		s.mode = "TCP · UDP 探测中"
		if now.Sub(r.first) >= udpWait {
			s.mode = "TCP · UDP 未确认"
		}
		for _, f := range r.flows {
			if f.sent >= 2 && f.received >= 2 {
				s.mode = "TCP · UDP 已静默"
				if now.Sub(f.lastTx) < udpQuiet && now.Sub(f.lastRx) < udpQuiet {
					s.mode = "TCP + UDP · 双向收发"
					break
				}
			}
		}
	}
	return s
}

func (r *udpRelay) room(now time.Time) bool {
	if len(r.flows) < udpMaxFlows {
		return true
	}
	// Prefer a stale mapping over refusing a later re-negotiation.
	for key, f := range r.flows {
		if now.Sub(f.last()) > 30*time.Second {
			r.remove(key)
			return true
		}
	}
	return false
}

func (r *udpRelay) source(addr netip.AddrPort, now time.Time) (udpKey, *udpFlow) {
	for key, f := range r.flows {
		if f.addr == addr {
			return key, f
		}
	}
	var sid uint64
	for s := range r.streams {
		sid = max(sid, s)
	}
	if sid == 0 || !r.room(now) {
		return udpKey{}, nil
	}
	r.next++
	if r.next == 0 {
		r.next++
	}
	key := udpKey{sid, r.next}
	f := &udpFlow{addr: addr, lastTx: now}
	r.flows[key] = f
	return key, f
}

func (r *udpRelay) readLocal(sock *net.UDPConn, key udpKey, flow *udpFlow) {
	buf := make([]byte, udpMaxSize+1)
	for {
		n, src, err := sock.ReadFromUDPAddrPort(buf)
		if err != nil && !packetTooLarge(err) {
			r.mu.Lock()
			if flow == nil {
				// A failed viewer socket cannot safely route any more replies.
				r.entryFailed = true
				clear(r.flows)
				clear(r.assembly)
			} else if r.flows[key] == flow {
				r.remove(key)
				r.stats.dropped++
			}
			r.mu.Unlock()
			return
		}
		r.mu.Lock()
		if len(r.streams) == 0 || flow != nil && r.flows[key] != flow {
			r.mu.Unlock()
			if flow != nil {
				return
			}
			continue
		}
		if err != nil || n <= 0 || n > udpMaxSize || !src.Addr().IsLoopback() || src.Port() == 0 {
			r.stats.dropped++
			r.mu.Unlock()
			continue
		}
		now := time.Now()
		k, f := key, flow
		if f == nil {
			k, f = r.source(src, now)
		}
		if f == nil {
			r.stats.dropped++
		} else {
			if r.first.IsZero() {
				r.first = now
			}
			select {
			case r.outgoing <- udpPacket{k, f, now, append([]byte(nil), buf[:n]...)}:
			default:
				r.stats.dropped++
			}
		}
		r.mu.Unlock()
	}
}

// Called by the sole QUIC DATAGRAM reader. Only open a host socket after a
// complete packet has arrived on a live, acknowledged RDP TCP stream.
func (r *udpRelay) receive(p []byte) {
	if r.disabled != "" {
		return
	}
	part, ok := parseUDP(p, r.peer)
	if !ok {
		return
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	key := part.udpKey
	if r.entryFailed || !r.streams[key.stream] {
		return
	}
	f := r.flows[key]
	if f == nil && r.side != hostSide {
		return
	}
	data, dropped := r.assembly.accept(part, now)
	r.stats.dropped += dropped
	if len(data) == 0 {
		return
	}
	if r.first.IsZero() {
		r.first = now
	}
	if f == nil {
		if !r.room(now) {
			r.stats.dropped++
			return
		}
		sock, err := net.DialUDP("udp4", nil, r.target)
		if err != nil {
			r.stats.dropped++
			return
		}
		f = &udpFlow{sock: sock}
		r.flows[key] = f
		r.readers.Go(func() { r.readLocal(sock, key, f) })
	}
	// This is loopback only. Bound OS backpressure, never wait on QUIC here.
	var err error
	if r.side == hostSide {
		f.sock.SetWriteDeadline(now.Add(10 * time.Millisecond))
		_, err = f.sock.Write(data)
	} else {
		r.entry.SetWriteDeadline(now.Add(10 * time.Millisecond))
		_, err = r.entry.WriteToUDPAddrPort(data, f.addr)
	}
	if err != nil {
		r.stats.dropped++
		return
	}
	f.lastRx = now
	f.received++
	r.stats.received++
}

func (r *udpRelay) report(b []byte) {
	select {
	case r.reports <- b:
	default:
	}
}

func (r *udpRelay) send(ctx context.Context, c *quic.Conn) {
	var seq uint32
	for ctx.Err() == nil {
		// Give the once-a-second diagnostic exchange priority over queued UDP.
		select {
		case b := <-r.reports:
			_ = c.SendDatagram(b)
			continue
		default:
		}
		select {
		case <-ctx.Done():
			return
		case b := <-r.reports:
			_ = c.SendDatagram(b)
		case p := <-r.outgoing:
			r.mu.Lock()
			valid := r.flows[p.key] == p.flow
			r.mu.Unlock()
			if !valid {
				continue
			}
			seq++
			if seq == 0 {
				seq++
			}
			sent := true
			for i := 0; i*udpChunk < len(p.data); i++ {
				if time.Since(p.at) > udpQueueTTL || c.SendDatagram(udpFrame(udpID{p.key, seq}, r.side, p.data, i)) != nil {
					sent = false
					break
				}
			}
			r.mu.Lock()
			if r.flows[p.key] == p.flow {
				if sent {
					p.flow.lastTx = time.Now()
					p.flow.sent++
					r.stats.sent++
				} else {
					r.stats.dropped++
				}
			}
			r.mu.Unlock()
		}
	}
}
