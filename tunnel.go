package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	probe       = "\x00RDP6/1/PUNCH"
	localTarget = "127.0.0.1:3389"
	localEntry  = "127.0.0.2:0"
	punchLimit  = 2 * time.Minute
)

type status struct {
	stage, note, entry string
	stats              dashboard
	check              probeView
}

// One source and destination for the entire session, including all probes.
// Do not embed *net.UDPConn directly: optimized ReadMsgUDP paths could
// otherwise bypass ReadFrom's source filter.
type fixedPath struct {
	net.PacketConn
	to      netip.AddrPort
	counts  probeCounters
	tracing atomic.Bool
}

func (p *fixedPath) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		n, addr, err := p.PacketConn.ReadFrom(b)
		if err != nil {
			if packetTooLarge(err) {
				continue
			}
			return 0, nil, err
		}
		u, ok := addr.(*net.UDPAddr)
		if !ok || u.AddrPort() != p.to {
			if ok && p.tracing.Load() && string(b[:n]) == probe {
				p.counts.mismatch(u.AddrPort(), p.to)
			}
			continue
		}
		if string(b[:n]) == probe {
			p.counts.matched.Add(1)
			continue
		}
		if p.tracing.Load() {
			p.counts.other.Add(1)
		}
		return n, addr, nil
	}
}

func (p *fixedPath) WriteTo(b []byte, a net.Addr) (int, error) {
	u, ok := a.(*net.UDPAddr)
	if !ok || u.AddrPort() != p.to {
		return 0, errors.New("拒绝非配对端点")
	}
	return p.PacketConn.WriteTo(b, a)
}
func (p *fixedPath) writeProbe(addr *net.UDPAddr) error {
	n, err := p.WriteTo([]byte(probe), addr)
	if err == nil && n != len(probe) {
		err = io.ErrShortWrite
	}
	p.counts.sentProbe(err)
	return err
}
func (p *fixedPath) SetReadBuffer(n int) error {
	if c, ok := p.PacketConn.(interface{ SetReadBuffer(int) error }); ok {
		return c.SetReadBuffer(n)
	}
	return nil
}
func (p *fixedPath) SetWriteBuffer(n int) error {
	if c, ok := p.PacketConn.(interface{ SetWriteBuffer(int) error }); ok {
		return c.SetWriteBuffer(n)
	}
	return nil
}

func quicConfig() *quic.Config {
	return &quic.Config{
		HandshakeIdleTimeout: 4 * time.Second,
		MaxIdleTimeout:       25 * time.Second,
		KeepAlivePeriod:      6 * time.Second,
		MaxIncomingStreams:   4, MaxIncomingUniStreams: -1,
		InitialPacketSize: 1200,
		// Leave headroom for home PPPoE and IPv6 tunnels.
		DisablePathMTUDiscovery: true,
		EnableDatagrams:         true,
	}
}

func (i *invitation) handshake(ctx context.Context, peer card, path *fixedPath, transport *quic.Transport, emit func(status)) (*quic.Conn, error) {
	deadline := min(time.Now().Add(punchLimit).Unix(), min(i.expires, peer.expires))
	dialing, cancel := context.WithDeadline(ctx, time.Unix(deadline, 0))
	defer cancel()
	addr := net.UDPAddrFromAddrPort(peer.udp)
	if err := path.writeProbe(addr); err != nil {
		return nil, err
	}
	// Both sides actively create outbound state in their respective firewalls.
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	go func() {
		defer close(done)
		ticker := time.NewTicker(400 * time.Millisecond)
		defer ticker.Stop()
		start := time.Now()
		route := inspectPath(i.socket, peer.udp.Addr())
		for count := 0; ; count++ {
			select {
			case <-dialing.Done():
				return
			case <-ticker.C:
				_ = path.writeProbe(addr)
				if count%3 == 0 {
					if count > 0 && count%15 == 0 {
						route = inspectPath(i.socket, peer.udp.Addr())
					}
					v := path.counts.snapshot(route, int(time.Since(start).Seconds()))
					emit(status{stage: "punch", note: v.hint(), check: v})
				}
			}
		}
	}()
	cfg := i.tlsFor(peer)
	if i.side == hostSide {
		listener, err := transport.Listen(cfg, quicConfig())
		if err != nil {
			return nil, err
		}
		defer listener.Close()
		return listener.Accept(dialing)
	}
	for {
		conn, err := transport.Dial(dialing, addr, cfg, quicConfig())
		if err == nil {
			return conn, nil
		}
		if dialing.Err() != nil {
			return nil, dialing.Err()
		}
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			return nil, fmt.Errorf("无法验证对端，请确认双方连接码与系统时间。%w", err)
		}
		select {
		case <-dialing.Done():
			return nil, dialing.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// The control exchange ensures the host has accepted the client's TLS
// certificate before the controller creates any TCP listening socket.
func confirm(ctx context.Context, c *quic.Conn, host bool) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var s *quic.Stream
	var err error
	if host {
		s, err = c.AcceptStream(ctx)
	} else {
		s, err = c.OpenStreamSync(ctx)
	}
	if err != nil {
		return err
	}
	defer s.CancelRead(0)
	defer s.Close()
	s.SetDeadline(time.Now().Add(8 * time.Second))
	if !host {
		if _, err = s.Write([]byte{1}); err != nil {
			return err
		}
	}
	var op [1]byte
	if _, err = io.ReadFull(s, op[:]); err != nil {
		return err
	}
	if op[0] != 1 {
		return errors.New("协议版本不匹配")
	}
	if host {
		_, err = s.Write(op[:])
	}
	return err
}

type linkError struct {
	text  string
	cause error
}

func (e *linkError) Error() string { return e.text }
func (e *linkError) Unwrap() error { return e.cause }

type session struct {
	local    *invitation
	other    card
	emit     func(status)
	graphics graphicsSource
	// Set only for the built-in loopback tests. Production target is fixed.
	testTarget string
	wrap       func(net.PacketConn) net.PacketConn
}

func (r session) run(ctx context.Context) error {
	i := r.local
	defer i.socket.Close()
	if _, err := i.peer(r.other.code()); err != nil {
		return err
	}
	var socket net.PacketConn = i.socket
	if r.wrap != nil {
		socket = r.wrap(socket)
	}
	path := &fixedPath{PacketConn: socket, to: r.other.udp}
	transport := &quic.Transport{Conn: path}
	defer transport.Close()
	emit := r.emit
	if emit == nil {
		emit = func(status) {}
	}
	var forwarding atomic.Int32
	forwardStatus := func(st status) {
		switch st.stage {
		case "active":
			forwarding.Add(1)
		case "idle":
			forwarding.Add(-1)
		}
		emit(st)
	}
	started := time.Now()
	path.tracing.Store(true)
	first := path.counts.snapshot(inspectPath(i.socket, r.other.udp.Addr()), 0)
	emit(status{stage: "punch", note: first.hint(), check: first})
	c, err := i.handshake(ctx, r.other, path, transport, emit)
	path.tracing.Store(false)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		v := path.counts.snapshot(inspectPath(i.socket, r.other.udp.Addr()), int(time.Since(started).Seconds()))
		head := "未能完成 QUIC 验证。请核对双方连接码与系统时间。"
		switch {
		case v.sent == 0 && v.failed > 0:
			head = "本机未能发出 IPv6 探测包。"
		case errors.Is(err, context.DeadlineExceeded):
			head = "等待超时，尚未建立直连。"
		}
		return &linkError{text: head + "\r\n\r\n" + v.summary(), cause: err}
	}
	defer c.CloseWithError(0, "session closed")
	life, cancel := context.WithCancel(c.Context())
	defer cancel()
	stop := context.AfterFunc(ctx, func() { cancel(); c.CloseWithError(0, "stopped") })
	defer stop()
	host := i.side == hostSide
	if err = confirm(life, c, host); err != nil {
		return fmt.Errorf("对端未确认配对，请核对连接码。%w", err)
	}
	var ln net.Listener
	entry := ""
	target := localTarget
	if r.testTarget != "" {
		ta, e := netip.ParseAddrPort(r.testTarget)
		if e != nil || !ta.Addr().IsLoopback() || !i.udp.Addr().IsLoopback() {
			return errors.New("自检限本机")
		}
		target = r.testTarget
	}
	var relay *udpRelay
	if host {
		relay = newUDPRelay(true, c.ConnectionState(), "", target)
	} else {
		ln, relay, err = openEntry(c.ConnectionState())
		if err != nil {
			return fmt.Errorf("创建本机远程桌面入口失败。%w", err)
		}
		defer ln.Close()
		entry = ln.Addr().String()
		closeListener := context.AfterFunc(life, func() { ln.Close() })
		defer closeListener()
	}
	defer relay.close()
	initial := emptyDashboard()
	initial.udp = relay.snapshot(time.Now())
	initial.route = routeInfo{identify(i.udp.Addr()), identify(r.other.udp.Addr())}
	emit(status{stage: "ready", entry: entry, note: "已通过双向验证", stats: initial})
	var wg sync.WaitGroup
	// On return all stream forwarders, including blocked TCP reads, must stop.
	defer func() {
		cancel()
		c.CloseWithError(0, "done")
		wg.Wait()
	}()
	wg.Go(func() { relay.send(life, c) })
	wg.Go(func() { monitor(life, c, host, &forwarding, r.graphics, initial.route, relay, emit) })
	active := make(chan struct{}, 3)
	for {
		var stream *quic.Stream
		var tcp net.Conn
		if host {
			stream, err = c.AcceptStream(life)
		} else {
			tcp, err = ln.Accept()
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if life.Err() != nil {
				return errors.New("对端已断开或网络超时，本次连接已结束")
			}
			return err
		}
		select {
		case active <- struct{}{}:
		default:
			if host {
				stream.CancelRead(1)
				stream.CancelWrite(1)
			} else {
				tcp.Close()
			}
			continue
		}
		wg.Go(func() {
			defer func() { <-active }()
			if host {
				serveRDP(life, stream, target, relay, forwardStatus)
			} else {
				openRDP(life, c, tcp, relay, forwardStatus)
			}
		})
	}
}

func serveRDP(ctx context.Context, s *quic.Stream, target string, relay *udpRelay, emit func(status)) {
	s.SetDeadline(time.Now().Add(8 * time.Second))
	var op [1]byte
	if _, err := io.ReadFull(s, op[:]); err != nil || op[0] != 2 {
		s.CancelRead(1)
		s.CancelWrite(1)
		return
	}
	tcp, err := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "tcp4", target)
	if err != nil {
		s.Write([]byte{0})
		s.Close()
		s.CancelRead(0)
		emit(status{stage: "warn", note: "本机远程桌面服务没有响应，请检查系统设置和 3389 端口"})
		return
	}
	id := uint64(s.StreamID()) / 4
	relay.begin(id)
	defer relay.end(id)
	if _, err = s.Write([]byte{1}); err != nil {
		tcp.Close()
		s.CancelRead(1)
		s.CancelWrite(1)
		return
	}
	bridge(ctx, tcp, s, emit)
}

func openRDP(ctx context.Context, c *quic.Conn, tcp net.Conn, relay *udpRelay, emit func(status)) {
	defer tcp.Close()
	start, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	s, err := c.OpenStreamSync(start)
	if err != nil {
		return
	}
	s.SetDeadline(time.Now().Add(8 * time.Second))
	var reply [1]byte
	if _, err = s.Write([]byte{2}); err == nil {
		_, err = io.ReadFull(s, reply[:])
	}
	if err != nil || reply[0] != 1 {
		s.CancelRead(1)
		s.CancelWrite(1)
		emit(status{stage: "warn", note: "隧道已连接，但被控端的远程桌面服务没有响应"})
		return
	}
	id := uint64(s.StreamID()) / 4
	relay.begin(id)
	defer relay.end(id)
	bridge(ctx, tcp, s, emit)
}

func bridge(ctx context.Context, tcp net.Conn, s *quic.Stream, emit func(status)) {
	defer tcp.Close()
	defer s.CancelRead(0)
	s.SetDeadline(time.Time{})
	emit(status{stage: "active", note: "正在转发远程桌面数据"})
	stop := context.AfterFunc(ctx, func() { tcp.Close(); s.CancelRead(1); s.CancelWrite(1) })
	defer stop()
	var copies sync.WaitGroup
	copies.Go(func() {
		_, err := io.Copy(s, tcp)
		if err != nil {
			s.CancelWrite(1)
			s.CancelRead(1)
		} else {
			s.Close()
			// Bound the lifetime of half-closed connections while allowing
			// the peer to finish writing its response.
			s.SetReadDeadline(time.Now().Add(30 * time.Second))
		}
	})
	copies.Go(func() {
		_, err := io.Copy(tcp, s)
		if err != nil {
			tcp.Close()
		} else if t, ok := tcp.(*net.TCPConn); ok {
			t.CloseWrite()
			t.SetReadDeadline(time.Now().Add(30 * time.Second))
		}
	})
	copies.Wait()
	emit(status{stage: "idle", note: "远程桌面已断开，5 分钟内可重新连接"})
}
