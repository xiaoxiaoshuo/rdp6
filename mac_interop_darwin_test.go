package main

import (
	"errors"
	"net"
	"net/netip"
	"sync/atomic"
	"syscall"
)

// The standalone Go host fixture on Darwin is limited to loopback with
// ifIndex zero. All production macOS network operations are in macos/src.
func chooseInterface(_ *net.UDPConn, _ uint32) error {
	return errors.New("test fixture only supports loopback")
}
func packetTooLarge(e error) bool { return errors.Is(e, syscall.EMSGSIZE) }

// The Darwin fixture has no Windows adapter APIs or UI. Preserve send errors
// for the shared handshake while keeping all traffic on the test loopback.
type pathInfo struct{}
type probeCounters struct {
	sent, failed, matched, other atomic.Uint32
}
type probeView struct{ sent, failed uint32 }

func inspectPath(*net.UDPConn, netip.Addr) pathInfo            { return pathInfo{} }
func (*probeCounters) mismatch(netip.AddrPort, netip.AddrPort) {}
func (c *probeCounters) sentProbe(err error) {
	if err != nil {
		c.failed.Add(1)
		return
	}
	c.sent.Add(1)
}
func (c *probeCounters) snapshot(pathInfo, int) probeView {
	return probeView{sent: c.sent.Load(), failed: c.failed.Load()}
}
func (probeView) hint() string    { return "loopback interop test" }
func (probeView) summary() string { return "loopback interop test" }
