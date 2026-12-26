package main

import (
	"fmt"
	"time"
	"unsafe"
)

func (w *window) drawButton(d drawItem) {
	id := int(d.ID)
	dc, r := d.DC, d.R
	disabled, down, focused := d.State&4 != 0, d.State&1 != 0, d.State&16 != 0
	outer, bg, fg := paper, canvas, ink
	switch id {
	case idHelp:
		outer, bg, fg = navy, 0x23435E, paper
	case idStart, idDesktop, idViewer:
		bg, fg = teal, paper
	case idHost:
		bg, fg = pale, teal
	case idStop:
		bg, fg = 0xFFF0EC, red
	case idCopy, idPaste, idCopyStats:
		bg, fg = pale, teal
	}
	if down {
		bg, fg = navy, paper
	}
	if disabled {
		bg, fg = 0xE6ECF2, 0x657685
	}
	w.fill(dc, r, outer)
	w.round(dc, r, 8, bg)
	title := getText(d.Window)
	if id == idViewer || id == idHost {
		sub := "我要操作另一台电脑"
		if id == idHost {
			sub = "允许对方连接这台电脑"
		}
		loc := func(x, y, width, height int) rect {
			rr := w.box(x, y, width, height)
			return rect{rr.L + r.L, rr.T + r.T, rr.R + r.L, rr.B + r.T}
		}
		w.text(dc, loc(22, 21, 215, 36), title, w.font(22, true, false), fg, 0x24)
		w.text(dc, loc(22, 62, 290, 28), sub, w.font(15, false, false), fg, 0x24)
		w.text(dc, loc(266, 22, 38, 36), "→", w.font(24, false, false), fg, 0x25)
	} else {
		size := 15
		if id == idStart || id == idDesktop {
			size = 17
		}
		w.text(dc, r, title, w.font(size, true, false), fg, 0x25)
	}
	if focused && !disabled {
		q := w.px(5)
		f := rect{r.L + q, r.T + q, r.R - q, r.B - q}
		drawFocus.Call(dc, uintptr(unsafe.Pointer(&f)))
	}
}

func (w *window) paint(dc uintptr) {
	label := func(x, y, dx, dy int, s string, sz int, bold bool, col int) {
		w.label(dc, x, y, dx, dy, s, sz, bold, col)
	}
	slab := func(x, y, dx, dy, radius, col int) { w.round(dc, w.box(x, y, dx, dy), radius, col) }
	w.fill(dc, w.box(0, 0, width, height), canvas)
	w.fill(dc, w.box(0, 0, width, 78), navy)
	slab(34, 19, 64, 40, 9, mint)
	w.text(dc, w.box(34, 19, 64, 40), "RDP6", w.font(20, true, true), navy, 0x25)
	label(114, 17, 196, 44, "家宽远程桌面", 23, true, paper)
	label(282, 23, 112, 33, "v1.3.0 诊断版", 14, false, 0xB5D3E5)
	label(396, 24, 206, 30, "IPv6   /   QUIC   /   TLS 1.3", 14, false, 0xB5D3E5)
	slab(24, 88, 712, 423, 14, paper)
	noticeColor := muted
	if w.bad {
		noticeColor = red
	}
	if w.page == homePage {
		label(48, 105, 650, 37, "选择这台电脑的角色", 23, true, ink)
		label(48, 142, 650, 27, "先确认本机的 IPv6 网络。优先选正在使用的无线或有线网卡。", 15, false, muted)
		label(48, 220, 670, 29, "两边各选一个角色，通过可信渠道私下交换连接码。", 16, true, ink)
		w.fill(dc, w.box(48, 411, 664, 1), line)
		label(178, 426, 535, 58, w.notice, 14, false, noticeColor)
		return
	}
	role := "控制端"
	if w.local != nil && w.local.side == hostSide {
		role = "被控端"
	}
	if w.page == pairPage {
		label(48, 97, 410, 35, "1    将本机连接码发给对方    ·    "+role, 17, true, ink)
		label(466, 100, 116, 29, w.countdown, 14, false, teal)
		label(48, 197, 440, 33, "2    输入另一台电脑的连接码", 17, true, ink)
		for _, y := range []int{139, 237} {
			slab(40, y, 680, 42, 6, line)
			slab(41, y+1, 678, 40, 5, paper)
		}
		slab(40, 299, 680, 70, 9, pale)
		label(58, 314, 230, 40, "3    双方核对数字", 17, true, teal)
		digits := w.digits
		if digits == "" {
			digits = "---- ----"
		}
		w.text(dc, w.box(393, 302, 301, 64), digits, w.font(31, true, true), teal, 0x26)
		label(48, 375, 664, 41, w.notice, 15, false, noticeColor)
		return
	}
	if w.page == waitingPage {
		v := w.check
		label(48, 102, 480, 44, "正在建立 IPv6 直连", 25, true, ink)
		w.text(dc, w.box(514, 106, 198, 36), fmt.Sprintf("%d 秒  /  最长 120 秒", v.elapsed), w.font(15, false, false), muted, 0x26)
		label(48, 151, 665, 32, role+"   /   核对数字    "+w.digits, 17, true, teal)
		slab(48, 195, 664, 119, 9, canvas)
		label(64, 203, 632, 30, v.primary(), 16, true, ink)
		label(64, 239, 632, 26, v.secondary(), 15, false, muted)
		label(64, 273, 632, 28, v.route.line(), 14, false, muted)
		label(48, 327, 664, 33, w.notice, 15, true, noticeColor)
		label(48, 366, 664, 26, "提交成功只表示系统接受了发送请求。路由查询不代表数据实际经过的网卡。", 14, false, muted)
		label(48, 394, 664, 24, "排查结果仅含角色、计数和本机网卡编号，可复制给对方核对。", 14, false, muted)
		return
	}
	d := w.stats
	label(48, 94, 173, 34, role+"已直连", 22, true, teal)
	label(224, 96, 110, 32, d.duration(), 15, false, muted)
	endpoint := "本机桌面  127.0.0.1:3389"
	if w.entry != "" {
		endpoint = "本机入口  " + w.entry
	}
	w.text(dc, w.box(333, 96, 379, 32), endpoint, w.font(15, true, false), ink, 0x26)
	w.text(dc, w.box(48, 127, 410, 23), w.notice, w.font(14, false, false), noticeColor, 0x8024)
	w.text(dc, w.box(460, 127, 252, 23), d.udp.label(), w.font(14, true, false), teal, 0x26)
	label(48, 153, 196, 26, "本机  "+d.route.here.caption(), 14, true, ink)
	label(247, 153, 197, 26, "对端  "+d.route.there.caption(), 14, true, ink)
	slab(448, 153, 80, 26, 6, pale)
	w.text(dc, w.box(448, 153, 80, 26), d.route.relation(), w.font(13, true, false), teal, 0x25)
	w.text(dc, w.box(531, 153, 181, 26), "估距  "+d.route.distance(d.band), w.font(14, true, false), ink, 0x8026)
	slab(48, 189, 664, 69, 10, canvas)
	headline := [4]string{"当前往返", "稳定基线", "近 10 秒波动", "主机输出"}
	values := [4]string{ms(d.rtt), d.band.label(), ms(d.swing), tenths(d.frames[outputFPS]) + " FPS"}
	if d.elapsed == 0 {
		values = [4]string{"—", "—", "—", "—"}
	}
	for i, v := range values {
		x := 48 + i*166
		if i > 0 {
			w.fill(dc, w.box(x, 202, 1, 42), line)
		}
		label(x+16, 195, 148, 23, headline[i], 13, false, muted)
		col := ink
		if i == 0 {
			col = teal
		}
		if i == 2 && d.swing >= 15*time.Millisecond {
			col = amber
		}
		label(x+16, 217, 148, 34, v, 20, true, col)
	}
	label(48, 262, 170, 24, "上行  "+mbps(d.up), 14, false, ink)
	label(224, 262, 170, 24, "下行  "+mbps(d.down), 14, false, ink)
	label(400, 262, 158, 24, fmt.Sprintf("发送  %.2f MiB", float64(d.sent)/(1<<20)), 14, false, ink)
	label(564, 262, 154, 24, fmt.Sprintf("接收  %.2f MiB", float64(d.received)/(1<<20)), 14, false, ink)
	label(48, 286, 170, 24, "画面丢包  "+percent(d.pictureLoss), 14, false, ink)
	label(224, 286, 170, 24, "操作丢包  "+percent(d.controlLoss), 14, false, ink)
	label(400, 286, 158, 24, "编码  "+tenths(d.frames[encodeMS])+" ms", 14, false, ink)
	label(564, 286, 154, 24, "高于基线  "+d.aboveBaseline(), 14, false, ink)
	minimum, interval := "—", "—"
	if d.elapsed > 0 {
		minimum = ms(d.minimum)
	}
	if d.band.count >= 10 {
		interval = fmt.Sprintf("%.1f–%.1f ms", d.band.low.Seconds()*1000, d.band.high.Seconds()*1000)
	}
	w.fill(dc, w.box(48, 314, 664, 1), line)
	label(48, 319, 345, 25, "最低  "+minimum+"     低延迟区间  "+interval, 13, false, muted)
	skips := "主机帧率来自 Windows，横线表示暂无数据"
	if d.frames != noGraphics {
		f := d.frames
		skips = fmt.Sprintf("跳帧/秒   主机 %s   网络 %s   控制端 %s", tenths(f[skipHost]), tenths(f[skipNet]), tenths(f[skipClient]))
	}
	w.text(dc, w.box(395, 319, 317, 25), skips, w.font(13, false, false), muted, 0x8026)
	title, detail, alert := d.advice()
	bg, accent := pale, teal
	if alert {
		bg, accent = 0xFFF5E8, amber
	}
	slab(48, 354, 664, 69, 9, bg)
	label(64, 360, 632, 24, title, 15, true, accent)
	label(64, 385, 632, 29, detail, 14, false, ink)
}
