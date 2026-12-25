package main

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func sampleRoute(a, b string) routeInfo {
	return routeInfo{identify(netip.MustParseAddr(a)), identify(netip.MustParseAddr(b))}
}
func stableTestBand(center time.Duration) latencyBand {
	return latencyBand{count: 60, low: center, high: center, center: center}
}

func TestOfflineNetworkAndDistance(t *testing.T) {
	b := stableTestBand(23800 * time.Microsecond)
	for _, tc := range []struct{ from, to, network, relation, distance string }{
		{"240e:389::", "2409:8a1e::", "中国电信", "跨运营商", "同城约 0–60 km"},
		{"2408:820c::", "240e:389::", "中国联通", "跨运营商", "同城约 0–60 km"},
		{"2409:8a1e::", "2409:8a01::", "中国移动", "同运营商", "城际约 1070 km"},
		{"240e:390::", "240e:389::", "中国电信", "同运营商", "城际约 160 km"},
		{"240e:900::", "2409:8a1e::", "中国电信", "跨运营商", "地理距离未知"},
		{"240e:328::", "240e:328::ffff", "中国电信", "同运营商", "同城约 0–40 km"},
		{"240e:3a0::", "240e:3a0::1", "中国电信", "同运营商", "省级约 0–330 km"},
		{"240e:314::", "2408:8460::", "中国电信", "跨运营商", "省级约 0–310 km"},
		{"::1", "::1", "运营商未知", "归属待定", "地理距离未知"},
	} {
		route := sampleRoute(tc.from, tc.to)
		if route.here.network() != tc.network || route.relation() != tc.relation || route.distance(b) != tc.distance {
			t.Errorf("%s / %s: %s", tc.from, tc.to, route.summary(b))
		}
		reverse := routeInfo{route.there, route.here}
		if route.distance(b) != reverse.distance(b) || route.relation() != reverse.relation() {
			t.Fatal("direction matters")
		}
	}
	far := sampleRoute("2409:8a01::", "240e:389::")
	if far.distance(stableTestBand(2*time.Millisecond)) != "距离与时延不符" {
		t.Fatal("failed RTT plausibility check")
	}
	if !strings.HasPrefix(far.distance(latencyBand{}), "城际约") {
		t.Fatal("an absent RTT should not invalidate geodata")
	}
	near := sampleRoute("240e:389::", "2409:8a1e::")
	if !near.sameCity() || near.here.caption() != "上海 · 中国电信" || near.distance(stableTestBand(80*time.Millisecond)) != near.distance(b) {
		t.Fatal("RTT inflation or missing label")
	}
	prov := sampleRoute("240e:3a0::", "240e:3a0::1")
	if prov.sameCity() || !strings.Contains(prov.here.caption(), "省级") {
		t.Fatal("provincial precision overstated")
	}
	for _, addr := range []string{"::1", "fe80::1", "2001:db8::1", "fc00::a", "192.0.2.1", "::ffff:192.0.2.1"} {
		if got := identify(netip.MustParseAddr(addr)); got != (endpointInfo{}) {
			t.Fatal("unexpected identification of a reserved IP", addr)
		}
	}
}

func TestOnlyDerivedRouteDataOnClipboard(t *testing.T) {
	d := emptyDashboard()
	d.route = sampleRoute("240e:389::", "2409:8a1e::")
	d.band = stableTestBand(22 * time.Millisecond)
	d.active = true
	d.rtt = 23800 * time.Microsecond
	d.elapsed = time.Minute
	d.minimum = 2 * time.Millisecond
	d.remote = true
	title, hint, _ := d.advice()
	if title != "同城基线偏高" || !strings.Contains(hint, "运营商不同") {
		t.Fatal(title, hint)
	}
	text := d.summary()
	for _, expected := range []string{"中国电信", "中国移动", "跨运营商", "同城约 0–60 km", "22.0 ms", "+1.8 ms"} {
		if !strings.Contains(text, expected) {
			t.Fatal("missing", expected)
		}
	}
	for _, private := range []string{"上海", "240e:", "2409:", "121.46", "127.0.", "R6-", "手动参考"} {
		if strings.Contains(text, private) {
			t.Fatal("unexpected clipboard field", private)
		}
	}
	d.route.there = d.route.here
	_, hint, _ = d.advice()
	if strings.Contains(hint, "运营商不同") {
		t.Fatal("blamed an ISP change on a single network")
	}
	d.route.here = endpointInfo{carrier: "private org", asn: 65000}
	d.route.there = endpointInfo{asn: 65001}
	if d.route.relation() != "不同 AS" || strings.Contains(d.summary(), "private org") || !strings.Contains(d.summary(), "AS65000") {
		t.Fatal("unknown brand must stay anonymous")
	}
	d.route.there.asn = 65000
	if d.route.relation() != "同一 AS" {
		t.Fatal("unknown brand != same brand")
	}
}

func TestDatabaseIntegrity(t *testing.T) {
	db := networkDatabase
	be := binary.BigEndian
	if len(db) < 16 || string(db[:4]) != "R6G1" || be.Uint32(db[12:]) != 202612 {
		t.Fatal("snapshot version")
	}
	n, m := int(be.Uint32(db[4:])), int(be.Uint32(db[8:]))
	if n < 50000 || m < 100000 || (n+m) > (len(db)-16)/20 {
		t.Fatal("incomplete index")
	}
	for _, places := range []bool{false, true} {
		start, end := 0, n
		if places {
			start, end = n, n+m
		}
		var prev uint64
		for i := start; i < end; i++ {
			row := db[16+20*i:]
			lo, hi := be.Uint64(row), be.Uint64(row[8:])
			if lo > hi || (i > start && lo <= prev) {
				t.Fatal("overlap", i)
			}
			prev = hi
			off := int(be.Uint32(row[16:]))
			for _, key := range []uint64{lo, hi} {
				data := lookupRecord(db, key, places)
				if len(data) <= 8 || &data[0] != &db[off] {
					t.Fatal("misrouted or empty", i)
				}
				if places {
					lat, lon := int16(be.Uint16(data)), int16(be.Uint16(data[2:]))
					if lat < -9000 || lat > 9000 || lon < -18000 || lon > 18000 || data[6] < 1 || data[6] > 3 {
						t.Fatal("invalid coordinates", i)
					}
				} else if be.Uint16(data[4:]) > 7 || data[6] != 0 {
					t.Fatal("invalid carrier", i)
				}
			}
		}
	}
	for _, length := range []int{0, 1, 15, 16, 36, 1000, len(db) / 2} {
		if lookupRecord(db[:length], be.Uint64(db[16:]), false) != nil {
			t.Fatal("accepted truncated index")
		}
	}
	bad := make([]byte, 44)
	copy(bad, "R6G1")
	be.PutUint32(bad[4:], 1)
	be.PutUint32(bad[32:], 36)
	bad[43] = 255
	if lookupRecord(bad, 0, false) != nil {
		t.Fatal("truncated UTF-8 payload")
	}
	be.PutUint32(bad[4:], ^uint32(0))
	if lookupRecord(bad, 0, false) != nil {
		t.Fatal("overflow")
	}
}
