package main

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Only counters and interface numbers are kept. Never log packet contents,
// endpoint addresses, keys or the verification code.
type probeCounters struct {
	sent, failed, matched, other, wrongPort, wrongIP atomic.Uint32
	lastError                                        atomic.Uint32
}

type probeView struct {
	sent, failed, matched, other, wrongPort, wrongIP uint32
	lastError                                        uint32
	route                                            pathInfo
	elapsed                                          int
}

func (c *probeCounters) snapshot(route pathInfo, elapsed int) probeView {
	return probeView{
		sent: c.sent.Load(), failed: c.failed.Load(),
		matched: c.matched.Load(), other: c.other.Load(),
		wrongPort: c.wrongPort.Load(), wrongIP: c.wrongIP.Load(),
		lastError: c.lastError.Load(), route: route, elapsed: elapsed,
	}
}
func (c *probeCounters) sentProbe(err error) {
	if err == nil {
		c.sent.Add(1)
		return
	}
	var n syscall.Errno
	errors.As(err, &n)
	c.lastError.Store(uint32(n))
	c.failed.Add(1)
}

// Count only literal RDP6 markers from unexpected sources. They are
// unauthenticated, are never returned to QUIC and never elicit responses.
func (c *probeCounters) mismatch(from, to netip.AddrPort) {
	if from.Addr() == to.Addr() {
		c.wrongPort.Add(1)
	} else {
		c.wrongIP.Add(1)
	}
}

type pathInfo struct {
	system, bound, via uint32
	routeError         uint32
	stale              bool
}

var getBestRoute = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetBestRoute2")

// Read-only local lookups. A default route through a different interface
// does not imply that the bound UDP socket sent via that interface.
func inspectPath(c *net.UDPConn, dst netip.Addr) (p pathInfo) {
	if !dst.Is6() || dst.IsLoopback() {
		return
	}
	local, ok := c.LocalAddr().(*net.UDPAddr)
	if !ok || !local.AddrPort().Addr().Is6() {
		return
	}
	src := windows.RawSockaddrInet6{Family: windows.AF_INET6, Addr: local.AddrPort().Addr().As16()}
	dest := windows.RawSockaddrInet6{Family: windows.AF_INET6, Addr: dst.As16()}
	_ = windows.GetBestInterfaceEx(&windows.SockaddrInet6{Addr: dest.Addr}, &p.system)
	raw, err := c.SyscallConn()
	if err != nil {
		return
	}
	_ = raw.Control(func(fd uintptr) {
		val, e := windows.GetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, 31)
		if e == nil && val > 0 {
			p.bound = uint32(val)
		}
	})
	if p.bound == 0 {
		return
	}
	row := windows.MibUnicastIpAddressRow{InterfaceIndex: p.bound, Address: src}
	if e := windows.GetUnicastIpAddressEntry(&row); e == nil {
		p.stale = row.DadState != windows.IpDadStatePreferred || row.PreferredLifetime == 0
	} else if errors.Is(e, windows.ERROR_NOT_FOUND) {
		p.stale = true
	}
	if getBestRoute.Find() != nil {
		return
	}
	var route windows.MibIpForwardRow2
	var best windows.RawSockaddrInet6
	rc, _, _ := getBestRoute.Call(0, uintptr(p.bound), uintptr(unsafe.Pointer(&src)),
		uintptr(unsafe.Pointer(&dest)), 0, uintptr(unsafe.Pointer(&route)), uintptr(unsafe.Pointer(&best)))
	if rc == 0 {
		p.via = route.InterfaceIndex
	} else {
		p.routeError = uint32(rc)
	}
	return
}

func idx(n uint32) string {
	if n == 0 {
		return "未知"
	}
	return fmt.Sprintf("#%d", n)
}

func (p pathInfo) line() string {
	via := idx(p.via)
	if p.routeError != 0 {
		via = fmt.Sprintf("查询失败 (%d)", p.routeError)
	}
	return fmt.Sprintf("套接字绑定 %s    所选网卡到对方的路由 %s    系统默认选择 %s", idx(p.bound), via, idx(p.system))
}
func (v probeView) primary() string {
	s := fmt.Sprintf("探测提交 %d     发送失败 %d     匹配探测 %d     同来源其他包 %d", v.sent, v.failed, v.matched, v.other)
	if v.lastError != 0 {
		s += fmt.Sprintf("    错误 %d", v.lastError)
	}
	return s
}
func (v probeView) secondary() string {
	return fmt.Sprintf("已丢弃的探测标记     同地址异端口 %d     不同地址 %d", v.wrongPort, v.wrongIP)
}
func (v probeView) hint() string {
	switch {
	case v.route.stale:
		return "绑定的 IPv6 地址已变化或不再首选。请刷新网卡并重新换码。"
	case v.matched > 0:
		return "已收到匹配的探测包，仍需完成 QUIC 双向身份验证。"
	case v.other > 0:
		return "收到了配对地址和端口的数据，尚未收到匹配的探测标记。"
	case v.wrongPort+v.wrongIP > 0:
		return "有来源不符的探测标记，不能确认发送者。请核对网卡并重新换码。"
	case v.failed > 0:
		return "本机提交探测时出错。请先检查当前网络、网卡和 IPv6 路由。"
	case v.route.routeError != 0:
		return "所选网卡的路由查询失败。请检查地址是否仍然有效。"
	case v.elapsed < 10:
		return "等待两边都点击连接，被控端还需在确认框中允许本次连接。"
	default:
		return "暂未收到匹配数据。核对双方数字一致，确认使用同一轮连接码。"
	}
}
func (v probeView) summary() string {
	return fmt.Sprintf("RDP6 直连排查 · %d 秒\r\n%s\r\n%s\r\n%s\r\n%s", v.elapsed, v.primary(), v.secondary(), v.route.line(), v.hint())
}
