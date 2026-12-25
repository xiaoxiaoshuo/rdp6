package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestExchange(t *testing.T) {
	p, e := localPair()
	if e != nil {
		t.Fatal(e)
	}
	defer p.close()
	a, b := p.host.card, p.client.card
	decoded, e := a.peer("  " + b.code()[:29] + "\r\n" + b.code()[29:] + " ")
	if e != nil || decoded != b {
		t.Fatal(e)
	}
	if checkDigits(a, b) != checkDigits(b, a) {
		t.Fatal("check digits mismatch")
	}
	if _, e = a.peer(a.code()); e == nil {
		t.Fatal("accepted self")
	}
	if _, e = a.peer(b.code() + "D"); e == nil {
		t.Fatal("trailing characters")
	}
	for _, mutate := range []func(*card){
		func(c *card) { c.side = hostSide },
		func(c *card) { c.expires = time.Now().Unix() - 2 },
		func(c *card) { c.expires = time.Now().Unix() + 7200 },
		func(c *card) { c.key = [32]byte{} },
		func(c *card) { c.udp = netip.MustParseAddrPort("[::1]:80") },
		func(c *card) { c.udp = netip.MustParseAddrPort("[fe80::2]:40000") },
		func(c *card) { c.udp = netip.MustParseAddrPort("[240e::a]:40000") },
	} {
		c := b
		mutate(&c)
		if _, e := a.peer(c.code()); e == nil {
			t.Error("invalid card")
		}
	}
	a.udp = netip.MustParseAddrPort("[240e::1]:40000")
	if _, e = a.peer(b.code()); e == nil {
		t.Error("production accepted self-test")
	}
	b.udp = netip.MustParseAddrPort("[2408::1]:41000")
	if _, e = a.peer(b.code()); e != nil {
		t.Error(e)
	}
	if _, e = a.peer(strings.Repeat("x", 1000)); e == nil {
		t.Error("oversize")
	}
}

func TestTLSBothPins(t *testing.T) {
	p, e := localPair()
	if e != nil {
		t.Fatal(e)
	}
	defer p.close()
	for _, pair := range [][2]*invitation{{p.host, p.client}, {p.client, p.host}} {
		self, peer := pair[0], pair[1]
		tlsCfg := self.tlsFor(peer.card)
		der, _ := x509.ParseCertificate(peer.cert.Certificate[0])
		other, _ := x509.ParseCertificate(self.cert.Certificate[0])
		state := tls.ConnectionState{PeerCertificates: []*x509.Certificate{der}}
		if e = tlsCfg.VerifyConnection(state); e != nil {
			t.Fatal(e)
		}
		if e = tlsCfg.VerifyConnection(tls.ConnectionState{}); e == nil {
			t.Fatal("missing cert accepted")
		}
		state.PeerCertificates[0] = other
		if e = tlsCfg.VerifyConnection(state); e == nil {
			t.Fatal("untrusted cert accepted")
		}
	}
}

func TestTunnel(t *testing.T) {
	if e := selfCheck(t.Context(), 2<<20, nil); e != nil {
		t.Fatal(e)
	}
}

type lossy struct {
	net.PacketConn
	packet atomic.Int64
	drops  *atomic.Int64
}

func (s *lossy) WriteTo(b []byte, a net.Addr) (int, error) {
	n := s.packet.Add(1)
	if n == 1 || n%41 == 0 {
		s.drops.Add(1)
		return len(b), nil
	}
	return s.PacketConn.WriteTo(b, a)
}
func TestTunnelLoss(t *testing.T) {
	var drops atomic.Int64
	e := selfCheck(t.Context(), 1<<20, func(p net.PacketConn) net.PacketConn { return &lossy{PacketConn: p, drops: &drops} })
	if e != nil {
		t.Fatal(e)
	}
	t.Log("dropped datagrams:", drops.Load())
	if drops.Load() < 20 {
		t.Fatal("loss test not exercised")
	}
}

func TestCancellation(t *testing.T) {
	for _, host := range []bool{true, false} {
		p, e := localPair()
		if e != nil {
			t.Fatal(e)
		}
		defer p.close()
		a, b := p.host, p.client
		if !host {
			a, b = b, a
		}
		s := session{local: a, other: b.card}
		ctx, cancel := context.WithTimeout(t.Context(), 350*time.Millisecond)
		done := make(chan error, 1)
		go func() { done <- s.run(ctx) }()
		select {
		case err := <-done:
			if err == nil {
				t.Error("expected cancellation")
			}
		case <-time.After(2 * time.Second):
			t.Error("cancel timed out")
		}
		cancel()
	}
}

func TestMismatchedCodes(t *testing.T) {
	for _, hostWrong := range []bool{true, false} {
		p, e := localPair()
		if e != nil {
			t.Fatal(e)
		}
		defer p.close()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		var ready atomic.Bool
		notify := func(s status) {
			if s.stage == "ready" {
				ready.Store(true)
			}
		}
		a := session{local: p.host, other: p.client.card, emit: notify}
		b := session{local: p.client, other: p.host.card, emit: notify}
		if hostWrong {
			a.other.key[0] ^= 1
		} else {
			b.other.key[0] ^= 1
		}
		results := make(chan error, 2)
		go func() { results <- a.run(ctx) }()
		go func() { results <- b.run(ctx) }()
		e = <-results
		cancel()
		<-results
		if ready.Load() || e == nil || errors.Is(e, io.EOF) {
			t.Fatal("improperly accepted mismatched keys")
		}
	}
}

func TestInterfaceBind(t *testing.T) {
	candidates, e := interfaces()
	if e != nil {
		t.Fatal(e)
	}
	if len(candidates) == 0 {
		t.Skip("no public IPv6 adapter")
	}
	t.Log("available IPv6 addresses:", len(candidates))
	for _, a := range candidates {
		inv, e := invite(a.ip, viewerSide, a.index)
		if e != nil {
			t.Fatal(e)
		}
		if inv.udp.Addr() != a.ip {
			t.Error("unexpected bind")
		}
		inv.socket.Close()
	}
}

// Household stateful filters block all incoming packets until this host
// has sent a packet from this exact UDP port to its configured peer.
type outboundFirst struct {
	net.PacketConn
	opened  *atomic.Bool
	other   *atomic.Bool
	dropped *atomic.Int64
}

func (s *outboundFirst) WriteTo(b []byte, a net.Addr) (int, error) {
	s.opened.Store(true)
	if !s.other.Load() {
		s.dropped.Add(1)
		return len(b), nil
	}
	return s.PacketConn.WriteTo(b, a)
}

func TestDelayedPairAndRDPReconnect(t *testing.T) {
	for _, hostFirst := range []bool{true, false} {
		label := "controller first"
		if hostFirst {
			label = "host first"
		}
		t.Run(label, func(t *testing.T) {
			p, e := localPair()
			if e != nil {
				t.Fatal(e)
			}
			defer p.close()
			echo, e := net.Listen("tcp4", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			defer echo.Close()
			go func() {
				for {
					c, e := echo.Accept()
					if e != nil {
						return
					}
					go func() { defer c.Close(); io.Copy(c, c) }()
				}
			}()
			ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
			defer stop()
			hc, stopHost := context.WithCancel(ctx)
			defer stopHost()
			ready := make(chan string, 1)
			done := make(chan error, 2)
			var hOpen, cOpen atomic.Bool
			var blocked atomic.Int64
			h := session{local: p.host, other: p.client.card, testTarget: echo.Addr().String(), wrap: func(c net.PacketConn) net.PacketConn {
				return &outboundFirst{c, &hOpen, &cOpen, &blocked}
			}}
			c := session{local: p.client, other: p.host.card, emit: func(s status) {
				if s.stage == "ready" {
					ready <- s.entry
				}
			}, wrap: func(c net.PacketConn) net.PacketConn {
				return &outboundFirst{c, &cOpen, &hOpen, &blocked}
			}}
			runH := func() { done <- h.run(hc) }
			runC := func() { done <- c.run(ctx) }
			if hostFirst {
				go runH()
				time.Sleep(600 * time.Millisecond)
				go runC()
			} else {
				go runC()
				time.Sleep(4600 * time.Millisecond) // force a handshake retry
				go runH()
			}
			var addr string
			select {
			case addr = <-ready:
			case err := <-done:
				t.Fatal(err)
			case <-ctx.Done():
				t.Fatal("no association")
			}
			if blocked.Load() < 1 {
				t.Fatal("simulated filter not exercised")
			}
			if !strings.HasPrefix(addr, "127.0.0.2:") {
				t.Fatal("listener exposed")
			}
			for j := 0; j < 6; j++ {
				conn, err := net.DialTimeout("tcp4", addr, time.Second)
				if err != nil {
					t.Fatal(err)
				}
				conn.SetDeadline(time.Now().Add(2 * time.Second))
				if _, err := conn.Write([]byte("screen-data")); err != nil {
					t.Fatal(err)
				}
				var result [11]byte
				if _, err = io.ReadFull(conn, result[:]); err != nil || string(result[:]) != "screen-data" {
					t.Fatal(err, string(result[:]))
				}
				if j == 5 {
					stopHost()
					if n, err := conn.Read(result[:]); n != 0 || err == nil {
						t.Fatal("active stream not closed")
					}
				}
				conn.Close()
				time.Sleep(35 * time.Millisecond)
			}
			for range 2 {
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("tunnel endpoints did not exit cleanly")
				}
			}
			t.Log("blocked pre-punch", blocked.Load(), "six consecutive desktop streams passed")
		})
	}
}
