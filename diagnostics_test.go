package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReportWire(t *testing.T) {
	r := report{0x01020304, 125, graphics{300, 275, 64, 0, 1, unknown}}
	for _, tc := range []struct {
		host   bool
		golden string
	}{
		{true, "523644314801020304007d012c0113004000000001ffff"},
		{false, "523644314301020304007dffffffffffffffffffffffff"},
	} {
		b := r.packet(tc.host)
		if got := hex.EncodeToString(b); got != tc.golden {
			t.Fatalf("wire: %s", got)
		}
		v, ok := parseReport(b, tc.host)
		expected := r
		if !tc.host {
			expected.frames = noGraphics
		}
		if !ok || v != expected {
			t.Fatal("report", v, ok)
		}
		for i := 0; i < len(b); i++ {
			if _, ok := parseReport(b[:i], tc.host); ok {
				t.Fatal("truncated", i)
			}
		}
		if _, ok := parseReport(b, !tc.host); ok {
			t.Fatal("reflected packet")
		}
		if _, ok := parseReport(append(b, 0), tc.host); ok {
			t.Fatal("trailing bytes")
		}
		b[0] = 'T'
		if _, ok := parseReport(b, tc.host); ok {
			t.Fatal("wrong header")
		}
	}
	for _, bad := range []report{{seq: 0}, {seq: 1, loss: 10001}} {
		if _, ok := parseReport(bad.packet(true), true); ok {
			t.Fatal("invalid values")
		}
	}
	b := r.packet(false)
	b[15] = 0
	if _, ok := parseReport(b, false); ok {
		t.Fatal("client injected graphics")
	}
	r.loss = unknown
	if v, ok := parseReport(r.packet(true), true); !ok || v.loss != unknown {
		t.Fatal("lost NA status")
	}
}

func TestWindowedStats(t *testing.T) {
	h := history{}
	t0 := time.Now()
	sample := func(at int, ms int, packets, lost uint64) (dashboard, uint16) {
		return h.add(reading{at: t0.Add(time.Duration(at) * time.Second), rtt: time.Duration(ms) * time.Millisecond, minimum: 5 * time.Millisecond, tx: uint64(at) * 125000, rx: uint64(at) * 500000, packets: packets, lost: lost})
	}
	d, l := sample(0, 24, 10, 2)
	if l != unknown || d.swing >= 0 || d.up >= 0 {
		t.Fatal("new sample", d, l)
	}
	d, l = sample(2, 5, 29, 2)
	if l != unknown || d.swing != 19*time.Millisecond || d.up != 1 || d.down != 4 {
		t.Fatal("rates", d, l)
	}
	d, l = sample(3, 7, 110, 4)
	if l != 200 || d.extra() != 2*time.Millisecond || percent(l) != "2.00%" {
		t.Fatal("loss", d, l)
	}
	_, l = sample(4, 8, 130, 1)
	if l != 0 {
		t.Fatal("late ack should not underflow", l)
	}
	for i := 5; i <= 14; i++ {
		d, l = sample(i, 8, uint64(i*100), 1)
	}
	if len(h) != 11 || d.swing != 0 || l != 0 {
		t.Fatal("old peak retained", d, l, len(h))
	}
	d, l = sample(19, 15, 1600, 4)
	if d.up >= 0 || d.swing >= 0 || l != unknown {
		t.Fatal("resume", d, l)
	}
	_, l = sample(20, 16, 1620, 80)
	if l != 10000 {
		t.Fatal("upper bound", l)
	}
	d, l = sample(21, 16, 1, 0)
	if d.down >= 0 || l != unknown || len(h) != 1 {
		t.Fatal("counter reset", d, l)
	}
}

func TestDiagnosis(t *testing.T) {
	base := dashboard{elapsed: 90 * time.Second, active: true, remote: true, rtt: 9 * time.Millisecond, minimum: 6 * time.Millisecond, frames: graphics{300, 295, 64}}
	for _, tc := range []struct {
		name   string
		km     int
		change func(*dashboard)
	}{
		{"未见明显瓶颈", 50, func(d *dashboard) {}},
		{"等待桌面连接", 50, func(d *dashboard) { d.active = false; d.pictureLoss = 200 }},
		{"画面方向有丢包", 50, func(d *dashboard) { d.pictureLoss = 100; d.controlLoss = unknown }},
		{"操作方向有丢包", 50, func(d *dashboard) { d.pictureLoss = unknown; d.controlLoss = 101 }},
		{"主机图形处理偏慢", 50, func(d *dashboard) { d.frames[encodeMS] = 330 }},
		{"主机图形处理偏慢", 50, func(d *dashboard) { d.frames[skipHost] = 10 }},
		{"网络导致跳帧", 50, func(d *dashboard) { d.frames[skipNet] = 10 }},
		{"控制端处理偏慢", 50, func(d *dashboard) { d.frames[skipClient] = 10 }},
		{"延迟有波动", 50, func(d *dashboard) { d.rtt = 23800 * time.Microsecond }},
		{"延迟有波动", 0, func(d *dashboard) { d.swing = 15 * time.Millisecond }},
		{"同城基线偏高", 50, func(d *dashboard) { d.rtt = 23800 * time.Microsecond; d.minimum = 21 * time.Millisecond }},
		{"未见明显瓶颈", 0, func(d *dashboard) { d.rtt = 23800 * time.Microsecond; d.minimum = 21 * time.Millisecond }},
		{"往返延迟偏高", 1200, func(d *dashboard) { d.rtt = 98 * time.Millisecond; d.minimum = 90 * time.Millisecond }},
		{"画面更新较少", 50, func(d *dashboard) { d.frames = graphics{} }},
		{"仅有本端统计", 50, func(d *dashboard) {
			d.remote = false
			d.frames = noGraphics
			d.controlLoss = unknown
			d.pictureLoss = unknown
		}},
		{"正在观察链路", 0, func(d *dashboard) { d.frames = noGraphics }},
	} {
		d := base
		tc.change(&d)
		if title, hint, _ := d.advice(tc.km); title != tc.name || hint == "" {
			t.Errorf("want %s got %s", tc.name, title)
		}
	}
	if km, s := reference(" 50 "); km != 50 || !strings.Contains(s, "0.50 ms") {
		t.Fatal("propagation time", km, s)
	}
	for _, bad := range []string{"", "-1", "0", "20001", "R6-private", "127.0.0.1:50000", "账号\n文本"} {
		km, _ := reference(bad)
		if km != 0 {
			t.Fatal("invalid reference", bad)
		}
		summary := base.summary(bad)
		if !strings.Contains(summary, "参考距离  未设") || strings.Contains(summary, "R6-") || strings.Contains(summary, "127.0.") || strings.Contains(summary, "账号") {
			t.Fatal("clipboard should only have aggregate counters")
		}
	}
	if percent(unknown) != "—" || percent(0) != "0.00%" || tenths(unknown) != "—" || base.duration() != "00:01:30" {
		t.Fatal("unavailable vs zero")
	}
}

// Exercise both native roles on the real encrypted loopback transport. Drop
// packets on the host side only, then confirm the sender's report at the viewer.
func TestDiagnosticExchange(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p, err := localPair()
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	echo, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		c, e := echo.Accept()
		if e == nil {
			defer c.Close()
			_, _ = io.Copy(c, c)
		}
	}()
	ch := make(chan status, 64)
	emit := func(s status) {
		select {
		case ch <- s:
		case <-ctx.Done():
		}
	}
	var drops atomic.Int64
	var confirmed atomic.Bool
	hostUpdate := func(s status) {
		if s.stage == "stats" && s.stats.active && s.stats.remote && s.stats.controlLoss != unknown {
			confirmed.Store(true)
		}
	}
	host := session{local: p.host, other: p.client.card, graphics: fixtureGraphics{}, testTarget: echo.Addr().String(), emit: hostUpdate,
		wrap: func(c net.PacketConn) net.PacketConn { return &lossy{PacketConn: c, drops: &drops} }}
	viewer := session{local: p.client, other: p.host.card, emit: emit}
	done := make(chan error, 2)
	go func() { done <- host.run(ctx) }()
	go func() { done <- viewer.run(ctx) }()
	var addr string
	for addr == "" {
		select {
		case s := <-ch:
			addr = s.entry
		case err := <-done:
			t.Fatal("handshake", err)
		case <-ctx.Done():
			t.Fatal("handshake timeout")
		}
	}
	conn, err := net.DialTimeout("tcp4", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(6 * time.Second))
	data := bytes.Repeat([]byte("a"), 256<<10)
	if _, err = conn.Write(data); err != nil {
		t.Fatal(err)
	}
	back := make([]byte, len(data))
	if _, err = io.ReadFull(conn, back); err != nil || !bytes.Equal(data, back) {
		t.Fatal("echo", err)
	}
	for {
		select {
		case s := <-ch:
			if s.stage != "stats" || !s.stats.active || !s.stats.remote || s.stats.frames != (fixtureGraphics{}).read() {
				continue
			}
			// The host emits one update as soon as it sees the viewer. The
			// following update on the viewer must include those same counters.
			if !confirmed.Load() || s.stats.pictureLoss == unknown || s.stats.pictureLoss == 0 || s.stats.controlLoss == unknown {
				continue
			}
			if drops.Load() == 0 {
				t.Fatal("packet drop fixture was not exercised")
			}
			if s.stats.received < uint64(len(data)) || s.stats.sent < uint64(len(data)) {
				t.Fatal("traffic counters")
			}
			if !strings.Contains(s.stats.summary("50"), "27.5 FPS") {
				t.Fatal("reported FPS")
			}
			cancel()
			for range 2 {
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("close blocked")
				}
			}
			return
		case e := <-done:
			t.Fatal("early end", e)
		case <-ctx.Done():
			t.Fatal("timed out waiting for loss and FPS")
		}
	}
}
