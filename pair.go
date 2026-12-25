package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math/big"
	"net"
	"net/netip"
	"strings"
	"time"
	"unicode"
)

const (
	inviteLife = 15 * time.Minute
	service    = "rdp6-direct/1"
	hostSide   = byte('H')
	viewerSide = byte('C')
	inviteSize = 59
)

type card struct {
	side    byte
	udp     netip.AddrPort
	expires int64
	key     [ed25519.PublicKeySize]byte
}
type invitation struct {
	card
	cert   tls.Certificate
	socket *net.UDPConn
}

func globalIPv6(ip netip.Addr) bool {
	if !ip.Is6() || ip.Zone() != "" || ip.As16()[0]>>5 != 1 {
		return false
	}
	// Reserved documentation, transition and benchmarking prefixes are not
	// usable endpoints for this native IPv6 application.
	for _, p := range []string{"2001:db8::/32", "3fff::/20", "2002::/16", "2001::/32", "2001:2::/48", "2001:10::/28", "2001:20::/28"} {
		if netip.MustParsePrefix(p).Contains(ip) {
			return false
		}
	}
	return true
}

func invite(ip netip.Addr, side byte, ifIndex uint32) (*invitation, error) {
	if side != hostSide && side != viewerSide {
		return nil, errors.New("请选择本机角色")
	}
	if !globalIPv6(ip) && ip != netip.IPv6Loopback() {
		return nil, errors.New("所选网卡没有可用的公网 IPv6 地址")
	}
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	leaf := &x509.Certificate{
		SerialNumber: new(big.Int).SetBytes(pub[:16]),
		Subject:      pkix.Name{CommonName: "RDP6 ephemeral identity"},
		NotBefore:    now.Add(-5 * time.Minute), NotAfter: now.Add(inviteLife + time.Minute),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, pub, private)
	if err != nil {
		return nil, err
	}
	sock, err := net.ListenUDP("udp6", net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 0)))
	if err != nil {
		return nil, fmt.Errorf("绑定 IPv6 失败，请刷新网卡。%w", err)
	}
	if ifIndex != 0 {
		if err = chooseInterface(sock, ifIndex); err != nil {
			sock.Close()
			return nil, fmt.Errorf("无法使用这张网卡。%w", err)
		}
	}
	info := card{side, sock.LocalAddr().(*net.UDPAddr).AddrPort(), now.Add(inviteLife).Unix(), [32]byte(pub)}
	return &invitation{info, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: private}, sock}, nil
}

func (c card) code() string {
	var b [inviteSize]byte
	b[0] = c.side
	copy(b[1:17], c.udp.Addr().AsSlice())
	binary.BigEndian.PutUint16(b[17:19], c.udp.Port())
	binary.BigEndian.PutUint32(b[19:23], uint32(c.expires))
	copy(b[23:55], c.key[:])
	binary.BigEndian.PutUint32(b[55:], crc32.ChecksumIEEE(b[:55]))
	return "R6-" + base64.RawURLEncoding.EncodeToString(b[:])
}

// Loopback is only permitted in a locally created self-test pair.
// No data in a code can redirect a TCP connection or select a service.
func (c card) peer(text string) (card, error) {
	var o card
	if len(text) > 512 {
		return o, errors.New("连接码过长，请只粘贴对方的连接码")
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, text)
	raw, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(text, "R6-"))
	if err != nil || !strings.HasPrefix(text, "R6-") || len(raw) != inviteSize || crc32.ChecksumIEEE(raw[:55]) != binary.BigEndian.Uint32(raw[55:]) {
		return o, errors.New("连接码不完整或已损坏，请重新复制")
	}
	o.side = raw[0]
	ip := netip.AddrFrom16([16]byte(raw[1:17]))
	o.udp = netip.AddrPortFrom(ip, binary.BigEndian.Uint16(raw[17:19]))
	o.expires = int64(binary.BigEndian.Uint32(raw[19:23]))
	copy(o.key[:], raw[23:55])
	now := time.Now().Unix()
	switch {
	case c.key == o.key || c.udp == o.udp:
		return card{}, errors.New("这是本机的连接码，请粘贴另一台电脑的码")
	case o.side != hostSide && o.side != viewerSide || o.side == c.side:
		return card{}, errors.New("两端需要分别选择「被控端」和「控制端」")
	case o.expires <= now || c.expires <= now:
		return card{}, errors.New("连接码已过期，请重新生成并交换")
	case o.expires > now+int64((inviteLife+3*time.Minute)/time.Second):
		return card{}, errors.New("两台电脑的时间相差过大，请同步系统时间")
	case o.udp.Port() < 1024 || o.key == [32]byte{}:
		return card{}, errors.New("无效的对端端口或公钥")
	case c.udp.Addr().IsLoopback() && ip != netip.IPv6Loopback():
		return card{}, errors.New("本机自检不允许外部地址")
	case !c.udp.Addr().IsLoopback() && !globalIPv6(ip):
		return card{}, errors.New("对端没有有效的公网 IPv6 地址")
	}
	return o, nil
}

func checkDigits(a, b card) string {
	if a.side == viewerSide {
		a, b = b, a
	}
	hash := sha256.Sum256([]byte(a.code() + b.code()))
	return fmt.Sprintf("%04d %04d", binary.BigEndian.Uint32(hash[:4])%10000, binary.BigEndian.Uint32(hash[4:8])%10000)
}

func (i *invitation) tlsFor(peer card) *tls.Config {
	t := &tls.Config{
		Certificates: []tls.Certificate{i.cert}, MinVersion: tls.VersionTLS13,
		NextProtos: []string{service}, SessionTicketsDisabled: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) != 1 {
				return errors.New("对端未提供唯一的身份凭据")
			}
			leaf := cs.PeerCertificates[0]
			k, ok := leaf.PublicKey.(ed25519.PublicKey)
			if !ok || !bytes.Equal(k, peer.key[:]) {
				return errors.New("对端身份与连接码不符")
			}
			now := time.Now()
			if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) || now.Unix() >= min(peer.expires, i.expires) {
				return errors.New("凭据过期或两端时间不同步")
			}
			return nil
		},
	}
	if i.side == hostSide {
		t.ClientAuth = tls.RequireAnyClientCert
	} else {
		// No public CA or DNS name. VerifyConnection above always checks the
		// out-of-band public key, and TLS 1.3 verifies proof of possession.
		t.InsecureSkipVerify = true
	}
	return t
}
