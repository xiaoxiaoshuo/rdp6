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
	label(282, 23, 90, 33, "v1.2.0", 14, false, 0xB5D3E5)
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
		label(48, 129, 666, 46, "正在建立 IPv6 直连", 26, true, ink)
		label(48, 185, 665, 37, role+"   /   核对数字    "+w.digits, 17, true, teal)
		slab(48, 246, 664, 76, 9, canvas)
		label(62, 259, 634, 50, w.notice, 16, false, ink)
		label(48, 344, 663, 34, "最长等待 2 分钟。两边都需要点击连接，期间请不要关闭程序。", 15, false, muted)
		return
	}
	d := w.stats
	label(48, 98, 245, 36, role+"已直连", 22, true, teal)
	label(224, 102, 110, 32, d.duration(), 15, false, muted)
	endpoint := "本机桌面  127.0.0.1:3389"
	if w.entry != "" {
		endpoint = "本机入口  " + w.entry
	}
	w.text(dc, w.box(333, 102, 379, 32), endpoint, w.font(15, true, false), ink, 0x26)
	label(48, 136, 664, 24, w.notice, 14, false, noticeColor)
	slab(48, 168, 664, 75, 10, canvas)
	headline := [4]string{"当前往返", "本次最低", "近 10 秒波动", "主机输出"}
	values := [4]string{ms(d.rtt), ms(d.minimum), ms(d.swing), tenths(d.frames[outputFPS]) + " FPS"}
	if d.elapsed == 0 {
		values = [4]string{"—", "—", "—", "—"}
	}
	for i, v := range values {
		x := 48 + i*166
		if i > 0 {
			w.fill(dc, w.box(x, 184, 1, 42), line)
		}
		label(x+16, 176, 148, 23, headline[i], 13, false, muted)
		col := ink
		if i == 0 {
			col = teal
		}
		if i == 2 && d.swing >= 15*time.Millisecond {
			col = amber
		}
		label(x+16, 199, 148, 34, v, 20, true, col)
	}
	label(48, 251, 170, 24, "上行  "+mbps(d.up), 14, false, ink)
	label(224, 251, 170, 24, "下行  "+mbps(d.down), 14, false, ink)
	label(400, 251, 158, 24, fmt.Sprintf("发送  %.2f MiB", float64(d.sent)/(1<<20)), 14, false, ink)
	label(564, 251, 154, 24, fmt.Sprintf("接收  %.2f MiB", float64(d.received)/(1<<20)), 14, false, ink)
	label(48, 277, 170, 24, "画面丢包  "+percent(d.pictureLoss), 14, false, ink)
	label(224, 277, 170, 24, "操作丢包  "+percent(d.controlLoss), 14, false, ink)
	label(400, 277, 158, 24, "编码  "+tenths(d.frames[encodeMS])+" ms", 14, false, ink)
	extra := "—"
	if d.elapsed > 0 {
		extra = "+" + ms(d.extra())
	}
	label(564, 277, 154, 24, "较最低  "+extra, 14, false, ink)
	w.fill(dc, w.box(48, 306, 664, 1), line)
	label(48, 314, 78, 26, "参考距离", 14, false, muted)
	slab(124, 314, 64, 28, 5, line)
	slab(125, 315, 62, 26, 4, paper)
	km, ref := reference(getText(w.controls[idDistance]))
	if d.frames != noGraphics {
		label(196, 314, 224, 26, "km   "+ref, 13, false, muted)
		f := d.frames
		skips := fmt.Sprintf("跳帧/秒   主机 %s   网络 %s   控制端 %s", tenths(f[skipHost]), tenths(f[skipNet]), tenths(f[skipClient]))
		w.text(dc, w.box(423, 314, 289, 26), skips, w.font(13, false, false), muted, 0x26)
	} else {
		label(196, 314, 502, 26, "km      "+ref, 14, false, muted)
	}
	title, detail, alert := d.advice(km)
	bg, accent := pale, teal
	if alert {
		bg, accent = 0xFFF5E8, amber
	}
	slab(48, 354, 664, 69, 9, bg)
	label(64, 360, 632, 24, title, 15, true, accent)
	label(64, 385, 632, 29, detail, 14, false, ink)
}
