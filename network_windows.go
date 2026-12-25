package main

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type adapter struct {
	ip        netip.Addr
	index     uint32
	name      string
	rank      int
	temporary bool
}

func (a adapter) caption() string {
	extra := ""
	if a.temporary {
		extra = "  (临时地址)"
	}
	return a.name + "    " + a.ip.String() + extra
}
func interfaces() ([]adapter, error) {
	n := uint32(15000)
	var buf []byte
	var first *windows.IpAdapterAddresses
	for {
		buf = make([]byte, n)
		first = (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET6, windows.GAA_FLAG_INCLUDE_GATEWAYS, 0, first, &n)
		if err == windows.ERROR_BUFFER_OVERFLOW && n > uint32(len(buf)) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, nil
		}
		break
	}
	var list []adapter
	for nic := first; nic != nil; nic = nic.Next {
		if nic.OperStatus != windows.IfOperStatusUp || nic.Ipv6IfIndex == 0 {
			continue
		}
		for u := nic.FirstUnicastAddress; u != nil; u = u.Next {
			ip, ok := netip.AddrFromSlice(u.Address.IP())
			if !ok || !globalIPv6(ip) || u.DadState != windows.IpDadStatePreferred || u.PreferredLifetime < 120 {
				continue
			}
			row := windows.MibUnicastIpAddressRow{InterfaceIndex: nic.Ipv6IfIndex}
			row.Address.Family = windows.AF_INET6
			row.Address.Addr = ip.As16()
			if windows.GetUnicastIpAddressEntry(&row) == nil && row.SkipAsSource != 0 {
				continue
			}
			a := adapter{ip: ip, index: nic.Ipv6IfIndex, name: windows.UTF16PtrToString(nic.FriendlyName), rank: int(nic.Ipv6Metric), temporary: u.Flags&2 != 0 || u.SuffixOrigin == windows.IpSuffixOriginRandom}
			if nic.FirstGatewayAddress == nil {
				a.rank += 2000
			}
			if nic.IfType != windows.IF_TYPE_ETHERNET_CSMACD && nic.IfType != windows.IF_TYPE_IEEE80211 && nic.IfType != windows.IF_TYPE_PPP {
				a.rank += 500
			}
			if a.temporary {
				a.rank += 60
			}
			if u.PreferredLifetime < 1800 {
				a.rank += 200
			}
			list = append(list, a)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].rank < list[j].rank })
	return list, nil
}

// IPV6_UNICAST_IF is a host-byte-order interface index, not an IPv4 address.
func chooseInterface(conn *net.UDPConn, index uint32) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var inner error
	err = raw.Control(func(fd uintptr) {
		inner = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, 31, int(index))
	})
	return errors.Join(inner, err)
}
func packetTooLarge(err error) bool { return errors.Is(err, windows.WSAEMSGSIZE) }

func launchMSTSC(entry string) error {
	ap, err := netip.ParseAddrPort(entry)
	if err != nil || ap.Addr() != netip.MustParseAddr("127.0.0.2") || ap.Port() < 1024 {
		return errors.New("本机入口无效")
	}
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	path := filepath.Join(sys, "mstsc.exe")
	if _, err = os.Stat(path); err != nil {
		return errors.New("没有找到系统远程桌面客户端 mstsc.exe")
	}
	cmd := exec.Command(path, "/v:"+ap.String(), "/prompt")
	if err = cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func readReg(path, name string) (uint64, bool) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
	if err != nil {
		return 0, false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(name)
	return v, err == nil
}

func checkHost() (problem, warning string) {
	const key = `SYSTEM\CurrentControlSet\Control\Terminal Server`
	const listener = key + `\WinStations\RDP-Tcp`
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err == nil {
		edition, _, _ := k.GetStringValue("EditionID")
		k.Close()
		if strings.HasPrefix(edition, "Core") || strings.HasPrefix(edition, "Starter") {
			return "Windows 家庭版只能作为控制端。被控端需要支持远程桌面的专业版、企业版或教育版。", ""
		}
	}
	if v, ok := readReg(key, "fDenyTSConnections"); ok && v != 0 {
		return "未启用远程桌面，请先查看 Windows 设置 → 系统 → 远程桌面。", ""
	}
	if v, ok := readReg(listener, "PortNumber"); ok && v != 3389 {
		return fmt.Sprintf("系统配置的 RDP 端口为 %d，当前程序仅支持默认端口 3389。", v), ""
	}
	if v, ok := readReg(listener, "UserAuthentication"); ok && v == 0 {
		warning = "本机未强制 NLA，建议先在远程桌面设置中启用网络级别身份验证。"
	}
	return "", warning
}
