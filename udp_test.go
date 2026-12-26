package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestUDPWire(t *testing.T) {
	id := udpID{udpKey{0x0102030405060708, 0x11223344}, 0x55667788}
	wire := udpFrame(id, viewerSide, []byte{0xde, 0xad}, 0)
	if hex.EncodeToString(wire) != "523655310102030405060708112233445566778800020043dead" {
		t.Fatalf("wire %x", wire)
	}
	if _, ok := parseReport(wire, false); ok {
		t.Fatal("mistook UDP for diagnostics")
	}
	if _, ok := parseUDP(wire, hostSide); ok {
		t.Fatal("wrong direction")
	}
	if _, ok := parseUDP(report{seq: 1}.packet(false), viewerSide); ok {
		t.Fatal("mistook diagnostics for UDP")
	}
	for i := 0; i < len(wire); i++ {
		if _, ok := parseUDP(wire[:i], viewerSide); ok {
			t.Fatalf("accepted truncated packet %d", i)
		}
	}
	for _, span := range [][2]int{{0, 4}, {4, 12}, {12, 16}, {16, 20}, {20, 22}, {23, 24}} {
		b := bytes.Clone(wire)
		clear(b[span[0]:span[1]])
		if _, ok := parseUDP(b, viewerSide); ok {
			t.Fatalf("accepted invalid field %v", span)
		}
	}
	for _, pair := range [][2]byte{{20, 0x11}, {21, 3}, {22, 255}, {22, 1}} {
		b := bytes.Clone(wire)
		b[pair[0]] = pair[1]
		if _, ok := parseUDP(b, viewerSide); ok {
			t.Fatalf("accepted invalid packet %v", pair)
		}
	}
	for _, size := range []int{1, 1132, 1136, 1137, 1232, 1400, 2272, 2273, 3408, 4096} {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(i*7 + size)
		}
		a := make(udpAssembly)
		now := time.Now()
		for i := (len(data) - 1) / udpChunk; i >= 0; i-- {
			b := udpFrame(id, hostSide, data, i)
			p, ok := parseUDP(b, hostSide)
			if !ok || p.udpID != id || len(b) > 1160 {
				t.Fatalf("bad part %d of %d", i, size)
			}
			out, drops := a.accept(p, now)
			if drops != 0 {
				t.Fatal("unexpected drop")
			}
			if i == 0 {
				if !bytes.Equal(data, out) || len(a) != 0 {
					t.Fatalf("bad reassembly %d", size)
				}
			} else {
				if out != nil {
					t.Fatal("early delivery")
				}
				if dup, _ := a.accept(p, now); dup != nil {
					t.Fatal("duplicate fragment completed packet")
				}
			}
		}
	}
}

func TestUDPIncompleteBounded(t *testing.T) {
	a := make(udpAssembly)
	now := time.Now()
	k := udpKey{1, 3}
	partial := func(seq uint32, i int) udpPart {
		p, ok := parseUDP(udpFrame(udpID{k, seq}, hostSide, make([]byte, 1232), i), hostSide)
		if !ok {
			t.Fatal("test frame invalid")
		}
		return p
	}
	for seq := 1; seq <= udpMaxPartial; seq++ {
		if out, n := a.accept(partial(uint32(seq), 1), now); out != nil || n != 0 {
			t.Fatal("partial packet was forwarded or dropped")
		}
	}
	if out, n := a.accept(partial(2000, 0), now); n != 1 || out != nil || len(a) != udpMaxPartial {
		t.Fatal("buffer cap")
	}
	if out, n := a.accept(partial(1, 0), now.Add(udpAssemblyTTL)); n != udpMaxPartial || out != nil || len(a) != 1 {
		t.Fatal("expired fragment re-used")
	}
	mismatch := partial(1, 1)
	mismatch.size++
	if out, n := a.accept(mismatch, now.Add(udpAssemblyTTL)); out != nil || n != 1 {
		t.Fatal("conflicting lengths accepted")
	}
	if n := a.expire(now.Add(2 * udpAssemblyTTL)); n != 1 || len(a) != 0 {
		t.Fatal("expiry")
	}
}

func udpState() quic.ConnectionState {
	var s quic.ConnectionState
	s.TLS.NegotiatedProtocol = udpService
	s.SupportsDatagrams.Local = true
	s.SupportsDatagrams.Remote = true
	return s
}

func TestUDPOptInAndFallback(t *testing.T) {
	t.Setenv("RDP6_TCP_ONLY", "")
	state := udpState()
	busy, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	entry := busy.LocalAddr().String()
	check := func(host bool, s quic.ConnectionState, addr, target, reason string) {
		t.Helper()
		r := newUDPRelay(host, s, addr, target)
		defer r.close()
		r.begin(1)
		if r.entry != nil || r.target != nil || len(r.streams) > 0 || !strings.Contains(r.snapshot(time.Now()).mode, reason) {
			t.Fatalf("incorrect fallback: %+v", r.snapshot(time.Now()))
		}
	}
	check(false, state, entry, localTarget, "入口不可用")
	check(false, state, "192.0.2.1:1234", localTarget, "入口不可用")
	check(true, state, "", "192.0.2.1:1234", "目标不可用")
	state.TLS.NegotiatedProtocol = service
	check(false, state, entry, localTarget, "未协商")
	check(true, state, "", localTarget, "未协商")
	state = udpState()
	state.SupportsDatagrams.Remote = false
	check(true, state, "", localTarget, "未协商")
	state = udpState()
	state.SupportsDatagrams.Local = false
	check(false, state, entry, localTarget, "未协商")
	t.Setenv("RDP6_TCP_ONLY", "1")
	if p := protocols(); len(p) != 1 || p[0] != service {
		t.Fatal("did not restrict ALPN")
	}
	check(true, udpState(), "", localTarget, "已关闭")
}

func TestUDPStatusIsolationAndCleanup(t *testing.T) {
	t.Setenv("RDP6_TCP_ONLY", "")
	r := newUDPRelay(true, udpState(), "", localTarget)
	defer r.close()
	k := udpKey{1, 1}
	part := udpFrame(udpID{k, 1}, viewerSide, make([]byte, 1232), 0)
	r.receive(part)
	r.begin(0)
	r.receive(part)
	if len(r.assembly) != 0 || len(r.flows) > 0 {
		t.Fatal("UDP without active TCP")
	}
	r.begin(1)
	now := time.Now()
	if mode := r.snapshot(now.Add(udpWait)).mode; !strings.Contains(mode, "未检测到") {
		t.Fatal(mode)
	}
	r.receive(part)
	if len(r.assembly) != 1 || len(r.flows) != 0 {
		t.Fatal("incomplete packet opened socket")
	}
	r.first = now
	f := &udpFlow{lastTx: now, sent: 4}
	r.flows[k] = f
	r.flows[udpKey{1, 2}] = &udpFlow{lastRx: now, received: 5}
	check := func(after time.Duration, want string) {
		t.Helper()
		s := r.snapshot(now.Add(after))
		if !strings.Contains(s.mode, want) {
			t.Fatalf("got %s, want %s", s.mode, want)
		}
	}
	check(0, "探测中")
	check(udpWait, "未确认")
	f.received = 1
	f.lastRx = now
	check(udpWait, "未确认")
	f.received = 2
	check(udpWait, "双向收发")
	check(udpQuiet, "静默")
	r.end(1)
	r.begin(2)
	r.receive(part)
	if len(r.assembly)+len(r.flows) != 0 || r.snapshot(time.Now()).sent != 0 {
		t.Fatal("stale data after TCP reconnect")
	}
	for i := 1; i <= udpMaxFlows; i++ {
		addr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(3000+i))
		key, flow := r.source(addr, now)
		if key.stream != 2 || flow == nil {
			t.Fatal("source mapping")
		}
		flow.lastTx = now
	}
	extra := netip.MustParseAddrPort("127.0.0.1:4000")
	if _, flow := r.source(extra, now); flow != nil {
		t.Fatal("flow cap")
	}
	if _, flow := r.source(extra, now.Add(time.Minute)); flow == nil || len(r.flows) > udpMaxFlows {
		t.Fatal("idle slot recovery")
	}
	r.end(2)
}

// Two actual RDP6 sessions over IPv6 loopback, with local echo sockets in
// place of RDP. No credentials, external addresses or system changes.
type udpFixture struct {
	entry        string
	viewer, host chan status
	from         chan netip.AddrPort
	service      *net.UDPConn
}

func loopbackSession(t *testing.T, reply bool) *udpFixture {
	t.Helper()
	return loopbackWithPath(t, reply, nil)
}

func loopbackWithPath(t *testing.T, reply bool, wrap func(net.PacketConn) net.PacketConn) *udpFixture {
	t.Helper()
	pair, err := localPair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pair.close)
	listen, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listen.Close() })
	dst := netip.MustParseAddrPort(listen.Addr().String())
	sock, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(dst))
	if err != nil {
		t.Fatal(err)
	}
	f := &udpFixture{viewer: make(chan status, 64), host: make(chan status, 64), from: make(chan netip.AddrPort, 64), service: sock}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	var wg sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		sock.Close()
		listen.Close()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Fatal("relay shutdown blocked")
		}
		if f.entry != "" {
			test, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort(f.entry)))
			if err != nil {
				t.Fatal("UDP listener leaked", err)
			}
			test.Close()
		}
	})
	wg.Go(func() {
		for {
			c, err := listen.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer c.Close()
				stop := context.AfterFunc(ctx, func() { c.Close() })
				defer stop()
				io.Copy(c, c)
			})
		}
	})
	wg.Go(func() {
		data := make([]byte, 8192)
		for {
			n, addr, err := sock.ReadFromUDPAddrPort(data)
			if err != nil {
				return
			}
			if !addr.Addr().IsLoopback() {
				t.Error("unexpected non-local source")
				return
			}
			select {
			case f.from <- addr:
			default:
			}
			if reply {
				_, _ = sock.WriteToUDPAddrPort(data[:n], addr)
			}
		}
	})
	start := func(s session, events chan status) {
		s.wrap = wrap
		s.emit = func(st status) {
			select {
			case events <- st:
			case <-ctx.Done():
			}
		}
		wg.Go(func() {
			if err := s.run(ctx); err != nil && ctx.Err() == nil {
				t.Errorf("early disconnect: %v", err)
			}
		})
	}
	start(session{local: pair.host, other: pair.client.card, testTarget: listen.Addr().String()}, f.host)
	start(session{local: pair.client, other: pair.host.card}, f.viewer)
	f.entry = udpWaitStatus(t, f.viewer, "ready", nil).entry
	return f
}

func udpWaitStatus(t *testing.T, ch <-chan status, stage string, accept func(dashboard) bool) status {
	t.Helper()
	timer := time.NewTimer(7 * time.Second)
	defer timer.Stop()
	var last status
	for {
		select {
		case s := <-ch:
			last = s
			if s.stage == stage && (accept == nil || accept(s.stats)) {
				return s
			}
		case <-timer.C:
			t.Fatalf("no %s event; last %s (%s)", stage, last.stage, last.stats.udp.summary())
		}
	}
}

func (f *udpFixture) tcp(t *testing.T) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp4", f.entry, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	tcpProbe(t, c)
	return c
}
func tcpProbe(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write([]byte("tcp")); err != nil {
		t.Fatal(err)
	}
	var b [3]byte
	if _, err := io.ReadFull(c, b[:]); err != nil || string(b[:]) != "tcp" {
		t.Fatalf("main stream failed: %v", err)
	}
	_ = c.SetDeadline(time.Time{})
}
func (f *udpFixture) udp(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.MustParseAddrPort(f.entry)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}
func noReply(t *testing.T, c *net.UDPConn) {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
	var b [8192]byte
	if _, err := c.Read(b[:]); err == nil {
		t.Fatal("unexpected local UDP delivery")
	}
}
func roundTripUDP(t *testing.T, c *net.UDPConn, data []byte) {
	t.Helper()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write(data); err != nil {
		t.Fatal(err)
	}
	var b [8192]byte
	n, err := c.Read(b[:])
	if err != nil || !bytes.Equal(b[:n], data) {
		t.Fatalf("UDP want %d bytes got %d: %v", len(data), n, err)
	}
}
func TestUDPFullTunnelAndReconnect(t *testing.T) {
	t.Setenv("RDP6_TCP_ONLY", "")
	f := loopbackSession(t, true)
	a, b := f.udp(t), f.udp(t)
	_, _ = a.Write([]byte("before desktop"))
	noReply(t, a)
	select {
	case <-f.from:
		t.Fatal("sent before TCP")
	default:
	}
	c := f.tcp(t)
	_, _ = a.Write(make([]byte, udpMaxSize+1))
	noReply(t, a)
	var source [2]netip.AddrPort
	for _, size := range []int{1, 23, 1132, 1136, 1137, 1232, 1400, 4096} {
		for i, conn := range []*net.UDPConn{a, b} {
			data := bytes.Repeat([]byte{byte(i + 1)}, size)
			if size == 23 {
				copy(data, "R6D1H")
			}
			roundTripUDP(t, conn, data)
			from := <-f.from
			if source[i].IsValid() && from != source[i] {
				t.Fatal("host changed local UDP source")
			}
			source[i] = from
		}
	}
	if source[0] == source[1] {
		t.Fatal("two clients shared a UDP mapping")
	}
	for _, ch := range []chan status{f.viewer, f.host} {
		d := udpWaitStatus(t, ch, "stats", func(d dashboard) bool { return d.active && d.remote && d.udp.sent == 16 && d.udp.received == 16 }).stats
		if !strings.Contains(d.udp.mode, "双向收发") || !strings.Contains(d.summary(), "UDP 发 16 包") || strings.Contains(d.summary(), "127.0.") {
			t.Fatal("inaccurate transport summary", d.udp)
		}
	}
	tcpProbe(t, c)
	c.Close()
	udpWaitStatus(t, f.viewer, "idle", nil)
	udpWaitStatus(t, f.host, "idle", nil)
	_, _ = a.Write([]byte("after closing TCP"))
	noReply(t, a)
	select {
	case <-f.from:
		t.Fatal("sent after TCP close")
	default:
	}
	next := f.tcp(t)
	_, _ = f.service.WriteToUDPAddrPort([]byte("stale data"), source[0])
	noReply(t, a)
	roundTripUDP(t, a, []byte("after reconnect"))
	tcpProbe(t, next)
}

func TestUDPNoAnswerKeepsTCP(t *testing.T) {
	t.Setenv("RDP6_TCP_ONLY", "")
	f := loopbackSession(t, false)
	c := f.tcp(t)
	a := f.udp(t)
	if _, err := a.Write([]byte("attempt")); err != nil {
		t.Fatal(err)
	}
	noReply(t, a)
	_ = udpWaitStatus(t, f.viewer, "stats", func(d dashboard) bool {
		return d.udp.sent == 1 && d.udp.received == 0 && !strings.Contains(d.udp.mode, "双向")
	})
	tcpProbe(t, c)
	f.service.Close()
	_, _ = a.Write([]byte("unavailable"))
	noReply(t, a)
	tcpProbe(t, c)
}

func TestUDPTCPOnlySession(t *testing.T) {
	t.Setenv("RDP6_TCP_ONLY", "1")
	f := loopbackSession(t, true)
	c := f.tcp(t)
	alt, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort(f.entry)))
	if err != nil {
		t.Fatal("TCP-only session opened UDP")
	}
	defer alt.Close()
	udpWaitStatus(t, f.viewer, "stats", func(d dashboard) bool { return d.active && d.remote && strings.Contains(d.udp.mode, "已关闭") })
	tcpProbe(t, c)
}

// A lossy path can discard whole UDP packets. It must never leak a fragment
// into the local app, mix packet boundaries, or take the TCP stream down.
func TestUDPPressureAndLoss(t *testing.T) {
	t.Setenv("RDP6_TCP_ONLY", "")
	var drops atomic.Int64
	f := loopbackWithPath(t, true, func(p net.PacketConn) net.PacketConn {
		return &lossy{PacketConn: p, drops: &drops}
	})
	tcp := f.tcp(t)
	udp := f.udp(t)
	const count = 2048
	replies := make(chan int, 1)
	go func() {
		var buf [udpMaxSize + 1]byte
		seen := 0
		defer func() { replies <- seen }()
		for {
			n, err := udp.Read(buf[:])
			if err != nil {
				return
			}
			if (n != 1232 && n != 4096) || !bytes.Equal(buf[:n], bytes.Repeat(buf[:1], n)) {
				t.Errorf("partial or mixed UDP packet, length %d", n)
				return
			}
			seen++
		}
	}()
	for i := range count {
		size := 1232
		if i%4 == 0 {
			size = 4096
		}
		if _, err := udp.Write(bytes.Repeat([]byte{byte(i)}, size)); err != nil {
			t.Fatal(err)
		}
		if i%128 == 0 {
			tcpProbe(t, tcp)
		}
		if i%16 == 0 {
			time.Sleep(time.Millisecond)
		}
	}
	udp.SetReadDeadline(time.Now().Add(600 * time.Millisecond))
	got := <-replies
	if got == 0 || got > count || drops.Load() < 5 {
		t.Fatalf("traffic not exercised: %d replies, %d injected drops", got, drops.Load())
	}
	t.Logf("burst under synthetic loss: %d/%d intact UDP replies, %d injected QUIC drops", got, count, drops.Load())
	tcpProbe(t, tcp)
}
