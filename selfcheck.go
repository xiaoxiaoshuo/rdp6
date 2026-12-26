package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"
)

type bothEnds struct {
	host, client *invitation
}

func localPair() (bothEnds, error) {
	h, err := invite(netip.IPv6Loopback(), hostSide, 0)
	if err != nil {
		return bothEnds{}, err
	}
	c, err := invite(netip.IPv6Loopback(), viewerSide, 0)
	if err != nil {
		h.socket.Close()
		return bothEnds{}, err
	}
	return bothEnds{h, c}, nil
}

func (p bothEnds) close() {
	p.host.socket.Close()
	p.client.socket.Close()
}

// Local self-check starts the actual tunnel twice on ::1, with a temporary
// echo server in place of Windows Remote Desktop. It does not touch RDP.
func selfCheck(parent context.Context, size int, wrap func(net.PacketConn) net.PacketConn) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	p, err := localPair()
	if err != nil {
		return err
	}
	defer p.close()
	echo, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer echo.Close()
	var workers sync.WaitGroup
	defer func() { cancel(); echo.Close(); workers.Wait() }()
	workers.Go(func() {
		c, e := echo.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		stop := context.AfterFunc(ctx, func() { c.Close() })
		defer stop()
		io.Copy(c, c)
	})
	// Only the loopback fixture listens on the temporary echo target.
	// Loss injection tests intentionally exercise reliable stream recovery.
	testUDP := wrap == nil && os.Getenv("RDP6_TCP_ONLY") != "1"
	if testUDP {
		u, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort(echo.Addr().String())))
		if err != nil {
			return fmt.Errorf("本机 UDP 回环端口不可用。%w", err)
		}
		defer u.Close()
		workers.Go(func() {
			buf := make([]byte, udpMaxSize+1)
			for {
				n, src, err := u.ReadFromUDPAddrPort(buf)
				if err != nil {
					return
				}
				if src.Addr().IsLoopback() && n > 0 && n <= udpMaxSize {
					_, _ = u.WriteToUDPAddrPort(buf[:n], src)
				}
			}
		})
	}
	results := make(chan error, 2)
	ready := make(chan string, 1)
	report := func(s status) {
		if s.stage == "ready" && s.entry != "" {
			ready <- s.entry
		}
	}
	host := session{local: p.host, other: p.client.card, testTarget: echo.Addr().String(), emit: report, wrap: wrap}
	client := session{local: p.client, other: p.host.card, emit: report, wrap: wrap}
	workers.Go(func() { results <- host.run(ctx) })
	workers.Go(func() { results <- client.run(ctx) })
	var addr string
	select {
	case err = <-results:
		return fmt.Errorf("握手未完成：%v", err)
	case <-ctx.Done():
		return errors.New("本机 IPv6 自检超时")
	case addr = <-ready:
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if testUDP {
		// A TCP round trip makes sure the host has accepted this stream.
		if _, err = c.Write([]byte{1}); err != nil {
			return err
		}
		var ack [1]byte
		if _, err = io.ReadFull(c, ack[:]); err != nil || ack[0] != 1 {
			return errors.New("主连接自检失败")
		}
		if err = checkDatagrams(ctx, addr); err != nil {
			return err
		}
	}
	data := make([]byte, size)
	rand.Read(data)
	back := make([]byte, len(data))
	written := make(chan error, 1)
	workers.Go(func() {
		_, e := c.Write(data)
		if e == nil {
			e = c.(*net.TCPConn).CloseWrite()
		}
		written <- e
	})
	if _, err = io.ReadFull(c, back); err != nil {
		return fmt.Errorf("返回数据不完整：%w", err)
	}
	if err = <-written; err != nil {
		return err
	}
	if !bytes.Equal(data, back) {
		return errors.New("自检数据不匹配")
	}
	cancel()
	for range 2 {
		select {
		case <-results:
		case <-time.After(3 * time.Second):
			return errors.New("会话清理超时")
		}
	}
	if testUDP {
		u, e := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort(addr)))
		if e != nil {
			return errors.New("本地 UDP 入口仍在监听")
		}
		u.Close()
	}
	if l, e := net.DialTimeout("tcp4", addr, 200*time.Millisecond); e == nil {
		l.Close()
		return errors.New("本地入口仍在监听")
	}
	return nil
}

// Exercise both unfragmented and split packets without touching TermService.
func checkDatagrams(ctx context.Context, entry string) error {
	c, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.MustParseAddrPort(entry)))
	if err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	var reply [udpMaxSize + 1]byte
	for _, n := range []int{1132, 1232} {
		data := make([]byte, n)
		rand.Read(data)
		c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write(data); err != nil {
			return err
		}
		got, err := c.Read(reply[:])
		if err != nil || !bytes.Equal(reply[:got], data) {
			return fmt.Errorf("本机 UDP 转发自检失败（%d 字节）", n)
		}
	}
	return nil
}
