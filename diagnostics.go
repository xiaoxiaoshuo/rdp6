package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

// The only telemetry on the wire is a fixed-size, authenticated QUIC datagram.
// No machine name, session identifier, address, distance or text is included.
// Unknown is distinct from a measured zero. Values are tenths except loss (bp).
const unknown uint16 = 0xffff
const (
	inputFPS = iota
	outputFPS
	encodeMS
	skipHost
	skipNet
	skipClient
	graphicCount
)

type graphics [graphicCount]uint16

var noGraphics = graphics{unknown, unknown, unknown, unknown, unknown, unknown}

type graphicsSource interface {
	read() graphics
	close()
}

type report struct {
	seq    uint32
	loss   uint16
	frames graphics
}

func (r report) packet(host bool) []byte {
	b := make([]byte, 23)
	copy(b, "R6D1C")
	if host {
		b[4] = 'H'
	} else {
		r.frames = noGraphics
	}
	binary.BigEndian.PutUint32(b[5:], r.seq)
	binary.BigEndian.PutUint16(b[9:], r.loss)
	for j, v := range r.frames {
		binary.BigEndian.PutUint16(b[11+2*j:], v)
	}
	return b
}
func parseReport(b []byte, fromHost bool) (report, bool) {
	var r report
	if len(b) != 23 || string(b[:4]) != "R6D1" || (fromHost && b[4] != 'H') || (!fromHost && b[4] != 'C') {
		return r, false
	}
	r.seq = binary.BigEndian.Uint32(b[5:])
	r.loss = binary.BigEndian.Uint16(b[9:])
	if r.seq == 0 || (r.loss != unknown && r.loss > 10000) {
		return report{}, false
	}
	for j := range r.frames {
		r.frames[j] = binary.BigEndian.Uint16(b[11+2*j:])
		if !fromHost && r.frames[j] != unknown {
			return report{}, false
		}
	}
	return r, true
}

type reading struct {
	at                    time.Time
	rtt, minimum          time.Duration
	tx, rx, packets, lost uint64
}

func sample(c *quic.Conn) reading {
	s := c.ConnectionStats()
	return reading{time.Now(), s.SmoothedRTT, s.MinRTT, s.BytesSent, s.BytesReceived, s.PacketsSent, s.PacketsLost}
}

type dashboard struct {
	udp                          udpStats
	band                         latencyBand
	route                        routeInfo
	elapsed, rtt, minimum, swing time.Duration
	sent, received               uint64
	up, down                     float64
	pictureLoss, controlLoss     uint16
	frames                       graphics
	active, remote               bool
}

func emptyDashboard() dashboard {
	return dashboard{up: -1, down: -1, swing: -1, pictureLoss: unknown, controlLoss: unknown, frames: noGraphics}
}

type history []reading

func (h *history) add(now reading) (dashboard, uint16) {
	d := emptyDashboard()
	d.rtt, d.minimum, d.sent, d.received = now.rtt, now.minimum, now.tx, now.rx
	// Adjacent, monotonic-clock snapshots give actual tunnel throughput.
	if n := len(*h); n > 0 {
		last := (*h)[n-1]
		dt := now.at.Sub(last.at).Seconds()
		if dt <= 0 || dt > 4 || now.tx < last.tx || now.rx < last.rx || now.packets < last.packets {
			*h = nil
		} else {
			d.up = float64(now.tx-last.tx) * 8 / 1e6 / dt
			d.down = float64(now.rx-last.rx) * 8 / 1e6 / dt
		}
	}
	// Keep ~10 s, with a little scheduler slack for one-second samples.
	for len(*h) > 0 && (now.at.Sub((*h)[0].at) > 10500*time.Millisecond || len(*h) >= 11) {
		*h = (*h)[1:]
	}
	*h = append(*h, now)
	first := (*h)[0]
	lo, hi := now.rtt, now.rtt
	for _, v := range *h {
		lo = min(lo, v.rtt)
		hi = max(hi, v.rtt)
	}
	if len(*h) >= 2 {
		d.swing = hi - lo
	}
	count := now.packets - first.packets
	if count < 20 {
		return d, unknown
	}
	// quic-go may retract loss declarations on late ACKs.
	lost := now.lost - min(now.lost, first.lost)
	return d, uint16(math.Round(10000 * float64(min(count, lost)) / float64(count)))
}

type timedReport struct {
	report
	at time.Time
}

// A one-second snapshot is useful only while both QUIC counters advance.
// Never pad a quiet or disconnected interval with stale RTT measurements.
func (h *history) observe(w *latencyWindow, now reading) (dashboard, uint16) {
	n := len(*h)
	fresh := n > 0 && now.rx > (*h)[n-1].rx && now.tx > (*h)[n-1].tx
	d, loss := h.add(now)
	if len(*h) == 1 {
		*w = nil
		fresh = false
	}
	d.band = w.update(now.at, now.rtt, fresh)
	return d, loss
}

func monitor(ctx context.Context, c *quic.Conn, host bool, active *atomic.Int32, src graphicsSource, route routeInfo, relay *udpRelay, emit func(status)) {
	if src != nil {
		defer src.close()
	}
	start := time.Now()
	h := history{sample(c)}
	var latency latencyWindow
	enabled := c.ConnectionState().SupportsDatagrams
	exchange := enabled.Local && enabled.Remote
	var latest atomic.Pointer[timedReport]
	if exchange {
		// Exactly one reader. It cannot delay accepting or forwarding desktop streams.
		done := make(chan struct{})
		defer func() { <-done }()
		go func() {
			defer close(done)
			var seq uint32
			for {
				b, err := c.ReceiveDatagram(ctx)
				if err != nil {
					return
				}
				if len(b) >= 4 && string(b[:4]) == "R6U1" {
					relay.receive(b)
					continue
				}
				r, ok := parseReport(b, !host)
				if !ok || r.seq <= seq {
					continue
				}
				seq = r.seq
				latest.Store(&timedReport{r, time.Now()})
			}
		}()
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var seq uint32
	var sampling bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := sample(c)
			d, loss := h.observe(&latency, now)
			d.route = route
			d.udp = relay.snapshot(now.at)
			d.elapsed = now.at.Sub(start)
			d.active = active.Load() > 0
			peer := latest.Load()
			d.remote = peer != nil && now.at.Sub(peer.at) < 4*time.Second
			if host {
				d.pictureLoss = loss
				if src != nil && d.active {
					d.frames = src.read()
					sampling = true
				} else if sampling {
					// Start with fresh PDH samples after an RDP reconnect.
					src.close()
					sampling = false
				}
				if d.remote {
					d.controlLoss = peer.loss
				}
			} else {
				d.controlLoss = loss
				if d.remote {
					d.pictureLoss = peer.loss
					if d.active {
						d.frames = peer.frames
					}
				}
			}
			// A v1.1 Mac may support DATAGRAM at the transport layer but never
			// requests diagnostics. Keep the host silent until an opt-in arrives.
			if exchange && (!host || d.remote) {
				seq++
				relay.report(report{seq, loss, d.frames}.packet(host))
			}
			emit(status{stage: "stats", stats: d})
		}
	}
}

func tenths(v uint16) string {
	if v == unknown {
		return "—"
	}
	return fmt.Sprintf("%.1f", float64(v)/10)
}
func percent(v uint16) string {
	if v == unknown {
		return "—"
	}
	return fmt.Sprintf("%.2f%%", float64(v)/100)
}
func ms(v time.Duration) string {
	if v < 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f ms", float64(v)/float64(time.Millisecond))
}
func mbps(rate float64) string {
	if rate < 0 {
		return "—"
	}
	return fmt.Sprintf("%.2f Mbps", rate)
}
func (d dashboard) duration() string {
	sec := int(d.elapsed.Seconds())
	return fmt.Sprintf("%02d:%02d:%02d", sec/3600, sec/60%60, sec%60)
}
func (d dashboard) extra() time.Duration { return max(0, d.rtt-d.minimum) }

func (d dashboard) aboveBaseline() string {
	if !d.band.stable() {
		return "—"
	}
	return "+" + ms(max(0, d.rtt-d.band.center))
}

func (d dashboard) advice() (string, string, bool) {
	f := d.frames
	if d.elapsed == 0 {
		return "正在采样", "每秒更新一次。样本不足的项目显示为横线。", false
	}
	if !d.active {
		return "等待桌面连接", "连接桌面后可查看主机帧率。空闲 5 分钟后自动断开。", false
	}
	if d.pictureLoss != unknown && d.pictureLoss >= 100 || d.controlLoss != unknown && d.controlLoss >= 100 {
		if d.pictureLoss != unknown && (d.controlLoss == unknown || d.pictureLoss >= d.controlLoss) {
			return "画面方向有丢包", "检查被控端上行和控制端 Wi-Fi，暂停上传后再比较。", true
		}
		return "操作方向有丢包", "检查控制端上行和被控端网络，换网线对比输入延迟。", true
	}
	extra := d.extra()
	if d.band.stable() {
		extra = max(0, d.rtt-d.band.center)
	}
	local := d.route.sameCity()
	positive := func(n uint16) bool { return n != unknown && n > 0 }
	switch {
	case positive(f[skipNet]):
		return "网络导致跳帧", "Windows 报告传输受限。先降低桌面分辨率，检查上行占用。", true
	case positive(f[skipHost]) || (f[encodeMS] != unknown && f[encodeMS] >= 330 && positive(f[inputFPS])):
		return "主机图形处理偏慢", "检查被控端 CPU 和 GPU 负载，尝试降低桌面分辨率。", true
	case positive(f[skipClient]):
		return "控制端处理偏慢", "Windows 报告客户端资源不足。检查控制端负载或减少显示器。", true
	case d.swing >= 15*time.Millisecond || extra >= 15*time.Millisecond:
		return "延迟有波动", "暂停下载或上传，改用网线再测。若恢复，优先检查排队和 Wi-Fi。", true
	case local && d.band.stable() && d.band.center >= 20*time.Millisecond:
		if d.route.relation() == "跨运营商" {
			return "同城基线偏高", "两端运营商不同。先用网线空载复测，再换同运营商网络对比。", true
		}
		return "同城基线偏高", "先用网线空载复测。若延迟仍高，检查宽带接入或运营商绕路。", true
	case d.rtt >= 80*time.Millisecond:
		return "往返延迟偏高", "两端用网线空载复测，再换网络对比基础延迟。", true
	case !d.remote && d.elapsed >= 5*time.Second:
		return "仅有本端统计", "对端数据暂不可用，请确认两端均为 v1.2.0 或更高版本。", false
	case f[outputFPS] == unknown:
		return "正在观察链路", "主机帧率暂不可用。请确认已登录且仅有一个活动远程会话。", false
	case f[outputFPS] < 100 && f[inputFPS] != unknown && f[inputFPS] < 100:
		return "画面更新较少", "静止画面低帧常见。拖动窗口，观察帧率与网络波动。", false
	case local && d.rtt >= 20*time.Millisecond:
		return "同城延迟略高", "对比空闲和操作时的往返时间，再检查两端 Wi-Fi 与带宽占用。", false
	default:
		return "未见明显瓶颈", "如果仍卡顿，拖动窗口时对比帧率、编码耗时和两个方向的丢包。", false
	}
}

// Only derived distance, network labels and aggregate counters go to the clipboard.
func (d dashboard) summary() string {
	title, hint, _ := d.advice()
	f := d.frames
	return strings.Join([]string{
		"RDP6 v1.3.0 测试版 · IPv6 直连 · " + d.duration(),
		d.udp.summary(),
		d.route.summary(d.band),
		"稳定基线  " + d.band.description() + "  高于基线 " + d.aboveBaseline(),
		"往返  " + ms(d.rtt) + "  最低  " + ms(d.minimum) + "  增量  " + ms(d.extra()) + "  近 10 秒波动  " + ms(d.swing),
		fmt.Sprintf("上行  %s  下行  %s  发送 %.2f MiB  接收 %.2f MiB", mbps(d.up), mbps(d.down), float64(d.sent)/(1<<20), float64(d.received)/(1<<20)),
		"近 10 秒 QUIC 丢包  画面方向 " + percent(d.pictureLoss) + "  操作方向 " + percent(d.controlLoss),
		"主机输入 " + tenths(f[inputFPS]) + " FPS  输出 " + tenths(f[outputFPS]) + " FPS  编码 " + tenths(f[encodeMS]) + " ms",
		"每秒跳帧  主机 " + tenths(f[skipHost]) + "  网络 " + tenths(f[skipNet]) + "  控制端 " + tenths(f[skipClient]),
		title + "  " + hint,
	}, "\r\n")
}
