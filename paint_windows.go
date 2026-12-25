package main

import "unsafe"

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
	case idCopy, idPaste:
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
	label(114, 17, 290, 44, "家宽远程桌面", 23, true, paper)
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
	label(48, 110, 650, 50, role+"已直连", 26, true, teal)
	label(48, 162, 670, 34, w.notice, 16, false, noticeColor)
	slab(48, 213, 664, 101, 10, canvas)
	if w.entry != "" {
		label(66, 222, 635, 45, "本机远程桌面入口     "+w.entry, 19, true, ink)
		label(48, 329, 665, 32, "在系统窗口中输入被控端的 Windows 账户与密码。", 16, false, ink)
		label(48, 363, 662, 28, "关闭桌面后 5 分钟内可重连。用完请点击「断开连接」。", 15, false, muted)
	} else {
		label(66, 222, 635, 45, "仅转发本机远程桌面    127.0.0.1:3389", 19, true, ink)
		label(48, 329, 665, 32, "请保持程序运行，等待对方完成 Windows 登录。", 16, false, ink)
		label(48, 363, 665, 28, "远程登录可能锁屏。桌面断开 5 分钟后，隧道自动关闭。", 15, false, muted)
	}
	label(66, 263, 636, 37, w.stats, 15, false, muted)
}
