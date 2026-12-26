package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"testing"
	"time"
)

// Synthetic counters for a loopback echo session only. No OS data is queried.
type fixtureGraphics struct{}

func (fixtureGraphics) read() graphics { return graphics{300, 275, 64, 0, 0, 0} }
func (fixtureGraphics) close()         {}

// TestMacInteropPeer is an opt-in local v1 host for macos/tests/go_v1.rs.
// It only accepts ::1 cards. A temporary echo server replaces Windows RDP.
func TestMacInteropPeer(t *testing.T) {
	if os.Getenv("RDP6_LOCAL_INTEROP") != "1" {
		t.Skip("run from the Mac client's integration test")
	}
	h, err := invite(netip.IPv6Loopback(), hostSide, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer h.socket.Close()
	fmt.Println("INVITE", h.code())
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() {
		t.Fatal("missing local controller code")
	}
	other, err := h.peer(scanner.Text())
	if err != nil || !other.udp.Addr().IsLoopback() {
		t.Fatal("invalid controller card", err)
	}
	fmt.Println("CHECK", checkDigits(h.card, other))
	echo, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	if os.Getenv("RDP6_INTEROP_DELAY") == "1" {
		time.Sleep(5500 * time.Millisecond)
	}
	s := session{local: h, other: other, testTarget: echo.Addr().String()}
	if runtime.GOOS == "windows" && os.Getenv("RDP6_CHECK_LOCAL_WINDOWS") == "1" {
		// Use the exact hard-coded host target. No address is accepted from the environment.
		s.testTarget = ""
	} else if os.Getenv("RDP6_INTEROP_METRICS") == "1" {
		s.graphics = fixtureGraphics{}
	}
	if s.testTarget != "" && os.Getenv("RDP6_INTEROP_UDP") == "1" {
		target, err := net.ResolveUDPAddr("udp4", s.testTarget)
		if err != nil {
			t.Fatal(err)
		}
		udp, err := net.ListenUDP("udp4", target)
		if err != nil {
			t.Fatal(err)
		}
		defer udp.Close()
		go func() {
			b := make([]byte, 8192)
			for {
				n, addr, err := udp.ReadFromUDP(b)
				if err != nil {
					return
				}
				if addr.IP.IsLoopback() {
					_, _ = udp.WriteToUDP(b[:n], addr)
				}
			}
		}()
	}
	err = s.run(ctx)
	if ctx.Err() != nil {
		t.Fatal("peer timeout")
	}
	if err != nil {
		t.Log(err)
	}
}
