package main

import (
	"context"
	"errors"
	"golang.org/x/sys/windows"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

type sampleDatagram struct {
	endpoint netip.AddrPort
	data     string
}
type packetFixture struct {
	net.PacketConn
	queue    []sampleDatagram
	writeErr error
	writes   int
}

func (f *packetFixture) ReadFrom(b []byte) (int, net.Addr, error) {
	if len(f.queue) == 0 {
		return 0, nil, net.ErrClosed
	}
	packet := f.queue[0]
	f.queue = f.queue[1:]
	return copy(b, packet.data), net.UDPAddrFromAddrPort(packet.endpoint), nil
}
func (f *packetFixture) WriteTo(b []byte, a net.Addr) (int, error) {
	f.writes++
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return len(b), nil
}
func TestReadOnlyCounters(t *testing.T) {
	to := netip.MustParseAddrPort("[2001:db8::1]:50432")
	differentPort := netip.MustParseAddrPort("[2001:db8::1]:50433")
	otherIP := netip.MustParseAddrPort("[2001:db8::2]:50432")
	f := &packetFixture{queue: []sampleDatagram{
		{differentPort, probe}, {otherIP, probe}, {otherIP, "not a probe"},
		{differentPort, "random"}, {to, probe}, {to, "only this reaches QUIC"},
	}}
	p := &fixedPath{PacketConn: f, to: to}
	p.tracing.Store(true)
	var b [2048]byte
	n, a, e := p.ReadFrom(b[:])
	if e != nil || string(b[:n]) != "only this reaches QUIC" || a.(*net.UDPAddr).AddrPort() != to || f.writes != 0 {
		t.Fatal("filter or unexpected write")
	}
	v := p.counts.snapshot(pathInfo{}, 12)
	if v.matched != 1 || v.other != 1 || v.wrongIP != 1 || v.wrongPort != 1 {
		t.Fatal(v)
	}
	if _, e = p.WriteTo([]byte("data"), net.UDPAddrFromAddrPort(differentPort)); e == nil || f.writes != 0 {
		t.Fatal("unexpected destination")
	}
	if p.writeProbe(net.UDPAddrFromAddrPort(to)) != nil {
		t.Fatal("send")
	}
	f.writeErr = &net.OpError{Op: "write", Net: "udp6", Addr: net.UDPAddrFromAddrPort(to), Err: windows.WSAENETUNREACH}
	if e = p.writeProbe(net.UDPAddrFromAddrPort(to)); !errors.Is(e, windows.WSAENETUNREACH) {
		t.Fatal("missed error")
	}
	v = p.counts.snapshot(pathInfo{bound: 17, system: 3, via: 17}, 20)
	r := v.summary()
	if v.failed != 1 || v.sent != 1 || !strings.Contains(r, "10051") || !strings.Contains(r, "#17") || !strings.Contains(r, "#3") {
		t.Fatal(r)
	}
	for _, private := range []string{"2001:", "db8", "50432", "50433", "R6-", "only this reaches", "random"} {
		if strings.Contains(r, private) {
			t.Fatal("private value in report")
		}
	}
}
func TestDiagTimeoutLoopback(t *testing.T) {
	p, err := localPair()
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	ctx, cancel := context.WithTimeout(t.Context(), 1700*time.Millisecond)
	defer cancel()
	var latest probeView
	err = session{local: p.host, other: p.client.card, emit: func(st status) {
		if st.stage == "punch" {
			latest = st.check
		}
	}}.run(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || latest.sent < 2 || latest.matched != 0 || latest.other != 0 {
		t.Fatalf("bad timeout, %v, %v", latest, err)
	}
	for _, key := range []string{p.host.code(), p.client.code(), "::1", checkDigits(p.host.card, p.client.card)} {
		if strings.Contains(err.Error(), key) {
			t.Fatal("timeout report exposed address or pairing values")
		}
	}
	if !strings.Contains(err.Error(), "等待超时") {
		t.Fatal(err)
	}
}

type brokenProbe struct{ net.PacketConn }

func (b brokenProbe) WriteTo(data []byte, addr net.Addr) (int, error) {
	return 0, &net.OpError{Op: "write", Net: "udp6", Addr: addr, Err: windows.WSAEHOSTUNREACH}
}
func TestDiagWriteError(t *testing.T) {
	p, err := localPair()
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	err = session{local: p.host, other: p.client.card, wrap: func(pc net.PacketConn) net.PacketConn { return brokenProbe{pc} }}.run(t.Context())
	if !errors.Is(err, windows.WSAEHOSTUNREACH) || !strings.Contains(err.Error(), "10065") || strings.Contains(err.Error(), "::1") {
		t.Fatal("incorrect or unredacted send failure")
	}
}
func TestDiagRetransmit(t *testing.T) {
	p, err := localPair()
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	s := session{local: p.host, other: p.client.card, wrap: func(pc net.PacketConn) net.PacketConn { return &dropAfterFirst{PacketConn: pc} }}
	ctx, cancel := context.WithTimeout(t.Context(), 1100*time.Millisecond)
	defer cancel()
	var latest probeView
	s.emit = func(st status) {
		if st.stage == "punch" {
			latest = st.check
		}
	}
	err = s.run(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || latest.sent != 1 || latest.failed < 1 || latest.lastError != 10051 || !strings.Contains(err.Error(), "10051") {
		t.Fatal("retry errors not recorded", latest, err)
	}
}

type dropAfterFirst struct {
	net.PacketConn
	submitted bool
}

func (d *dropAfterFirst) WriteTo(data []byte, addr net.Addr) (int, error) {
	if !d.submitted {
		d.submitted = true
		return len(data), nil
	}
	return 0, windows.WSAENETUNREACH
}
func TestDiagBoundRoute(t *testing.T) {
	if os.Getenv("RDP6_CHECK_BOUND_IF") != "1" {
		t.Skip("optional read-only route check")
	}
	list, err := interfaces()
	if err != nil || len(list) == 0 {
		t.Fatal("no IPv6 candidates")
	}
	for num, n := range list {
		i, err := invite(n.ip, viewerSide, n.index)
		if err != nil {
			t.Fatal("bind error")
		}
		// Documentation address for a local route table query. No packets sent.
		route := inspectPath(i.socket, netip.MustParseAddr("2001:db8::9876"))
		i.socket.Close()
		t.Logf("candidate %d, temporary %t, %s", num+1, n.temporary, route.line())
		if route.stale || route.bound != n.index || route.via != n.index {
			t.Error("unexpected interface or local path", route)
		}
	}
}
