package main

import (
	_ "embed"
	"encoding/binary"
	"fmt"
	"math"
	"net/netip"
	"unicode/utf8"
)

//go:embed data/ipv6.bin
var networkDatabase []byte

// The table is built once with tools/build_ipv6.py. Neither the lower 64
// address bits nor any runtime address is stored in a label or sent to a service.
type endpointInfo struct {
	carrier, area       string
	asn                 uint32
	brand               uint16
	latitude, longitude int16
	span                uint16
	tier                byte // 1 province, 2 city with local samples, 3 centroid only
}
type routeInfo struct{ here, there endpointInfo }

func lookupRecord(db []byte, key uint64, places bool) []byte {
	be := binary.BigEndian
	if len(db) < 16 || string(db[:4]) != "R6G1" {
		return nil
	}
	if uint64(be.Uint32(db[4:]))+uint64(be.Uint32(db[8:])) > uint64((len(db)-16)/20) {
		return nil
	}
	n, m := int(be.Uint32(db[4:])), int(be.Uint32(db[8:]))
	base := 16 + 20*(n+m)
	i, j := 0, n
	if places {
		i, j = n, n+m
	}
	for i < j {
		k := (i + j) / 2
		entry := db[16+20*k:]
		if key < be.Uint64(entry) {
			j = k
			continue
		}
		if key > be.Uint64(entry[8:]) {
			i = k + 1
			continue
		}
		offset := int(be.Uint32(entry[16:]))
		if offset < base || offset > len(db)-8 {
			return nil
		}
		last := offset + 8 + int(db[offset+7])
		if last > len(db) || !utf8.Valid(db[offset+8:last]) {
			return nil
		}
		return db[offset:last]
	}
	return nil
}

func identify(ip netip.Addr) endpointInfo {
	var e endpointInfo
	if !globalIPv6(ip) {
		return e
	}
	a := ip.As16()
	be := binary.BigEndian
	key := be.Uint64(a[:])
	if b := lookupRecord(networkDatabase, key, false); b != nil {
		e.asn = be.Uint32(b)
		e.brand = be.Uint16(b[4:])
		e.carrier = string(b[8:])
	}
	if b := lookupRecord(networkDatabase, key, true); b != nil {
		e.latitude = int16(be.Uint16(b))
		e.longitude = int16(be.Uint16(b[2:]))
		e.span = be.Uint16(b[4:])
		e.tier = b[6]
		e.area = string(b[8:])
		if e.tier == 3 && e.asn == 0 {
			e.tier = 0
			e.area = ""
		}
	}
	return e
}
func (e endpointInfo) network() string {
	if e.brand != 0 && e.carrier != "" {
		return e.carrier
	}
	if e.asn != 0 {
		return fmt.Sprintf("AS%d", e.asn)
	}
	return "运营商未知"
}
func (e endpointInfo) caption() string {
	where := e.area
	if e.tier == 0 || where == "" {
		where = "地区未知"
	} else if e.tier == 1 {
		where += "（省级）"
	}
	carrier := e.carrier
	if carrier == "" {
		carrier = e.network()
	}
	return shorten(where, 8) + " · " + shorten(carrier, 12)
}
func shorten(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
func (p routeInfo) relation() string {
	a, b := p.here, p.there
	if a.brand != 0 && b.brand != 0 {
		if a.brand == b.brand {
			return "同运营商"
		}
		return "跨运营商"
	}
	if a.asn != 0 && b.asn != 0 {
		if a.asn == b.asn {
			return "同一 AS"
		}
		return "不同 AS"
	}
	return "归属待定"
}
func (p routeInfo) sameCity() bool {
	a, b := p.here, p.there
	return a.tier == 2 && b.tier == 2 && a.area == b.area && a.latitude == b.latitude && a.longitude == b.longitude
}

func centerKM(a, b endpointInfo) float64 {
	const rad = math.Pi / 18000
	x, y := float64(a.latitude)*rad, float64(b.latitude)*rad
	u := math.Sin((x - y) / 2)
	v := math.Sin((float64(a.longitude) - float64(b.longitude)) * rad / 2)
	return 12742 * math.Asin(math.Sqrt(min(1, max(0, u*u+math.Cos(x)*math.Cos(y)*v*v))))
}

func (p routeInfo) distance(band latencyBand) string {
	a, b := p.here, p.there
	if a.tier == 0 || b.tier == 0 {
		return "地理距离未知"
	}
	d := centerKM(a, b)
	// RTT limits plausibility only. Do not convert access and queueing
	// delay into extra kilometers, or guess coordinates from latency.
	spread := (int(a.span) + int(b.span)) / 2
	if band.stable() && d-float64(spread) > (band.high.Seconds()*1000+0.5)*100 {
		return "距离与时延不符"
	}
	if p.sameCity() && a.span > 0 {
		return fmt.Sprintf("同城约 0–%d km", a.span)
	}
	if a.tier == 1 || b.tier == 1 {
		low := max(0, int(math.Floor((d-float64(spread))/10))*10)
		high := int(math.Ceil((d+float64(spread))/10)) * 10
		return fmt.Sprintf("省级约 %d–%d km", low, high)
	}
	if d < 5 {
		return "同区域 · 距离未知"
	}
	return fmt.Sprintf("城际约 %d km", int(math.Floor(d/10+0.5))*10)
}

func (p routeInfo) summary(b latencyBand) string {
	// Never include city names, coordinates, or arbitrary organization text.
	return fmt.Sprintf("本机 %s  对端 %s  %s  预估 %s", p.here.network(), p.there.network(), p.relation(), p.distance(b))
}
