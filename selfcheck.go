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
	if l, e := net.DialTimeout("tcp4", addr, 200*time.Millisecond); e == nil {
		l.Close()
		return errors.New("本地入口仍在监听")
	}
	return nil
}
