package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	homePage = iota
	pairPage
	waitingPage
	onlinePage
)
const (
	idNet = 100 + iota
	idRefresh
	idViewer
	idHost
	idTest
	idHelp
	idCopy
	idOwn
	idInput
	idPaste
	idStart
	idBack
	idStop
	idDesktop
	idCopyStats
	idStatsText
)

type event struct {
	status
	err error
}
type window struct {
	module                   windows.Handle
	h                        uintptr
	scale                    float64
	controls, fonts, brushes map[int]uintptr
	page                     int
	networks                 []adapter
	local                    *invitation
	remote                   card
	notice                   string
	bad                      bool
	events                   chan event
	cancel                   context.CancelFunc
	digits, countdown, entry string
	stats                    dashboard
	check                    probeView
	testing                  bool
	stopped                  chan struct{}
	idleUntil                time.Time
	active                   int
}

const helpText = "直连诊断版仅在连接时统计收发情况。「探测提交」表示系统接受了发送请求，不代表数据已到达。不同来源的标记不参与连接。路由来自本机查询，不是抓包。排查结果不含 IP、连接码或核对数字。\n\n1. 两台电脑都要有公网 IPv6。控制端负责操作，被控端需已启用 Windows 远程桌面（TCP 3389）。家庭版只能做控制端。\n\n2. 两边打开程序，选好网卡与角色。私下交换连接码，另用语音核对 8 位数字。双方确认一致后都点连接。\n\n3. 在控制端弹出的 Windows 远程桌面中，输入被控端 Windows 账户及密码。如出现证书提示，先核对被控电脑身份。不要向他人发送密码。\n\n4. 两边须保持程序运行。结束时点「断开连接」，同时结束隧道。仅关闭远程桌面后，5 分钟内仍可再次连接。\n\n两端 v1.3.0 可自动转发原生 RDP-UDP，未成功时保留 TCP。看到「双向收发」表示观察到了 UDP 往返，实际协商由微软客户端和系统完成。复制诊断可查看 UDP 包数。\n\n诊断面板每秒刷新。两端按 IPv6 在本机离线识别地区和运营商。距离按城市或省级数据粗估，可能有误。稳定基线取近 60 秒低延迟样本中较集中的一组。波动是近 10 秒往返的最大减最小值。主机输出帧率来自 Windows，静止时低帧常见。上、下行是本次连接的实时用量。「复制诊断」包含运营商和估距，不含地区名或 IP。\n\nIP Geolocation by DB-IP（https://db-ip.com）\n地名与网段数据来自 GeoNames、ip2region 等，详见随包声明。\n\n不要向公网转发 3389，不要关闭防火墙。若双方都点了连接但仍超时，请核对 IPv6 路由与 UDP 策略。本工具不提供中继。"

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--self-test" || os.Args[1] == "--diagnose") {
		if os.Args[1] == "--diagnose" {
			nets, err := interfaces()
			if err != nil {
				fmt.Println(err)
				os.Exit(1)
			}
			fmt.Printf("IPv6 candidates: %d\n", len(nets))
			for _, n := range nets {
				i, e := invite(n.ip, viewerSide, n.index)
				if e == nil {
					i.socket.Close()
				}
				fmt.Printf("%s / temporary=%t / bind=%t\n", n.name, n.temporary, e == nil)
			}
			reason, warning := checkHost()
			fmt.Printf("RDP setting: %q %q\n", reason, warning)
			return
		}
		if err := selfCheck(context.Background(), 2<<20, nil); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println("PASS IPv6 loopback, mutually pinned TLS 1.3, QUIC, bidirectional 2 MiB, cleanup")
		if os.Getenv("RDP6_TCP_ONLY") != "1" {
			fmt.Println("PASS loopback UDP relay, 1132 and 1232 bytes")
		}
		return
	}
	if err := runWindow(); err != nil {
		msg(0, "无法启动窗口。\n"+err.Error(), 0x10)
	}
}

func (w *window) layout() {
	button := func(id int, title string, x, y, width, height int) {
		w.control(id, "BUTTON", title, 0xb, x, y, width, height, 16)
	}
	w.control(idNet, "COMBOBOX", "", 0x00200203, 48, 178, 555, 190, 16)
	button(idRefresh, "刷新网络", 615, 173, 98, 36)
	button(idViewer, "控制端", 48, 268, 323, 116)
	button(idHost, "被控端", 389, 268, 323, 116)
	button(idTest, "本机自检", 48, 435, 114, 40)
	button(idHelp, "使用说明", 606, 22, 106, 34)
	button(idCopy, "复制本机码", 583, 98, 129, 35)
	own := w.control(idOwn, "EDIT", "", 0x880, 49, 149, 661, 24, 13)
	cmd(own, 0xc5, 512, 0)
	button(idPaste, "粘贴对方码", 583, 196, 129, 35)
	input := w.control(idInput, "EDIT", "", 0x80, 49, 247, 661, 24, 13)
	cmd(input, 0xc5, 512, 0)
	button(idBack, "返回重选", 48, 432, 130, 44)
	button(idStart, "数字一致，连接", 451, 432, 261, 44)
	button(idDesktop, "打开远程桌面", 427, 438, 285, 46)
	button(idStop, "断开连接", 48, 438, 155, 46)
	button(idCopyStats, "复制诊断", 215, 438, 154, 46)
	// Hidden text control keeps the diagnostic clipboard separate from pairing.
	w.control(idStatsText, "EDIT", "", 0x884, 0, 0, 1, 1, 13)
}
func (w *window) setPage(page int) {
	w.page = page
	visible := map[int]bool{idHelp: true}
	var ids []int
	switch page {
	case homePage:
		ids = []int{idNet, idRefresh, idViewer, idHost, idTest}
	case pairPage:
		ids = []int{idCopy, idOwn, idPaste, idInput, idStart, idBack}
	case waitingPage:
		setText(w.controls[idStop], "取消连接")
		ids = []int{idStop, idCopyStats}
		setText(w.controls[idCopyStats], "复制排查结果")
		on(w.controls[idCopyStats], true)
	case onlinePage:
		setText(w.controls[idCopyStats], "复制诊断")
		setText(w.controls[idStop], "断开连接")
		ids = []int{idStop, idCopyStats}
		on(w.controls[idCopyStats], false)
		if w.local.side == viewerSide {
			ids = append(ids, idDesktop)
		}
	}
	for _, id := range ids {
		visible[id] = true
	}
	for id, h := range w.controls {
		if visible[id] {
			showWindow.Call(h, 5)
		} else {
			showWindow.Call(h, 0)
		}
	}
	if page == pairPage {
		setText(w.controls[idOwn], w.local.code())
		setText(w.controls[idInput], "")
		setText(w.controls[idCopy], "复制本机码")
		if w.local.side == hostSide {
			setText(w.controls[idStart], "数字一致，允许对方连接")
		} else {
			setText(w.controls[idStart], "数字一致，连接对方")
		}
		w.validate()
		w.tick()
		focus.Call(w.controls[idInput])
	} else if page == homePage {
		focus.Call(w.controls[idNet])
	} else {
		focus.Call(w.controls[idHelp])
	}
	w.redraw()
}
func (w *window) say(s string, bad bool) {
	w.notice = s
	w.bad = bad
	w.redraw()
}
func (w *window) refresh() {
	nic := w.controls[idNet]
	cmd(nic, cbReset, 0, 0)
	var err error
	w.networks, err = interfaces()
	for _, a := range w.networks {
		send.Call(nic, cbAdd, 0, uintptr(unsafe.Pointer(ptr(a.caption()))))
	}
	available := len(w.networks) > 0
	if !available {
		send.Call(nic, cbAdd, 0, uintptr(unsafe.Pointer(ptr("没有检测到可用的公网 IPv6 地址"))))
	}
	cmd(nic, cbSetCurSel, 0, 0)
	on(nic, available)
	on(w.controls[idViewer], available)
	on(w.controls[idHost], available)
	switch {
	case err != nil:
		w.say("读取网卡失败，请检查网络后点击刷新。", true)
	case !available:
		w.say("请确认宽带、光猫与路由器已开启 IPv6，然后刷新。", true)
	default:
		w.say("已检测到公网 IPv6。自检仅验证本机转发，不测试外网。", false)
	}
}
func (w *window) start(side byte) {
	id := int(cmd(w.controls[idNet], cbGetCurSel, 0, 0))
	if id < 0 || id >= len(w.networks) {
		return
	}
	if side == hostSide {
		problem, _ := checkHost()
		if problem != "" {
			msg(w.h, problem, 0x30)
			return
		}
	}
	n := w.networks[id]
	invite, err := invite(n.ip, side, n.index)
	if err != nil {
		msg(w.h, err.Error(), 0x30)
		return
	}
	w.release()
	w.local = invite
	w.setPage(pairPage)
}
func (w *window) validate() {
	if w.page != pairPage || w.local == nil {
		return
	}
	raw := getText(w.controls[idInput])
	other, err := w.local.peer(raw)
	on(w.controls[idStart], err == nil)
	w.remote = other
	w.digits = ""
	if err == nil {
		w.digits = checkDigits(w.local.card, other)
		w.say("请用电话核对数字。两边一致后，双方都点击连接按钮。", false)
	} else if strings.TrimSpace(raw) != "" {
		w.say(err.Error(), true)
	} else {
		w.say("连接码包含本机公网 IPv6 和临时公钥，请只私发给可信的人。", false)
	}
}
func (w *window) release() {
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
		if w.stopped != nil {
			select {
			case <-w.stopped:
			case <-time.After(700 * time.Millisecond):
			}
			w.stopped = nil
		}
	}
	if w.local != nil {
		w.local.socket.Close()
		w.local = nil
	}
	w.remote = card{}
	w.events = nil
	w.entry = ""
	w.digits = ""
	w.stats = emptyDashboard()
	w.check = probeView{}
	w.countdown = ""
	w.active = 0
	w.idleUntil = time.Time{}
	if w.testing {
		w.testing = false
		on(w.controls[idTest], true)
	}
}
func (w *window) back() {
	w.release()
	w.setPage(homePage)
	setText(w.controls[idOwn], "")
	setText(w.controls[idInput], "")
	w.say("已结束，旧连接码已失效。再次连接需要交换新码。", false)
}
func (w *window) begin() {
	if w.page != pairPage {
		return
	}
	w.validate()
	if w.digits == "" {
		return
	}
	if w.local.side == hostSide {
		problem, warning := checkHost()
		if problem != "" {
			msg(w.h, problem, 0x30)
			return
		}
		info := "仅当你认识对方且双方核对数字一致时，才允许连接。\n\n核对数字    " + w.digits + "\n\n对方仍需通过 Windows 登录。远程登录可能锁定本机屏幕。"
		if warning != "" {
			info += "\n\n" + warning
		}
		if msg(w.h, info+"\n\n允许本次连接吗？", 0x134) != 6 {
			return
		}
	}
	if w.page != pairPage || w.local == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	events := make(chan event, 64)
	w.events, w.cancel = events, cancel
	done := make(chan struct{})
	w.stopped = done
	s := session{local: w.local, other: w.remote, emit: func(st status) {
		select {
		case events <- event{status: st}:
		case <-ctx.Done():
		}
	}}
	if w.local.side == hostSide {
		s.graphics = &winGraphics{}
	}
	w.setPage(waitingPage)
	w.say("正在连接，请提醒另一端也点击连接。", false)
	go func() {
		err := s.run(ctx)
		close(done)
		select {
		case events <- event{status: status{stage: "done"}, err: err}:
		case <-ctx.Done():
		}
	}()
}
func (w *window) test() {
	if w.testing {
		return
	}
	w.testing = true
	on(w.controls[idTest], false)
	ctx, cancel := context.WithCancel(context.Background())
	events := make(chan event, 1)
	w.events, w.cancel = events, cancel
	done := make(chan struct{})
	w.stopped = done
	w.say("正在本机测试双向验证、UDP 传输和端口释放…", false)
	go func() {
		defer close(done)
		events <- event{status: status{stage: "test"}, err: selfCheck(ctx, 2<<20, nil)}
	}()
}
func (w *window) desktop() {
	if w.page != onlinePage || w.entry == "" {
		return
	}
	if e := launchMSTSC(w.entry); e != nil {
		msg(w.h, "请手动打开 Windows 远程桌面，连接 "+w.entry+"\n\n"+e.Error(), 0x30)
	}
}
func (w *window) command(id, notification int) {
	if id == idInput && notification == 0x300 {
		w.validate()
		return
	}
	if notification != 0 {
		return
	}
	switch id {
	case idHelp:
		msg(w.h, helpText, 0x40)
	case idRefresh:
		w.refresh()
	case idViewer:
		w.start(viewerSide)
	case idHost:
		w.start(hostSide)
	case idTest:
		w.test()
	case idCopy:
		h := w.controls[idOwn]
		cmd(h, emSetSel, 0, ^uintptr(0))
		serial := user32.NewProc("GetClipboardSequenceNumber")
		before, _, _ := serial.Call()
		cmd(h, wmCopy, 0, 0)
		after, _, _ := serial.Call()
		cmd(h, emSetSel, 0, 0)
		if after != before {
			setText(w.controls[idCopy], "已复制")
			invalidate.Call(w.controls[idCopy], 0, 0)
		} else {
			w.say("复制失败，请选中本机码后按 Ctrl+C。", true)
		}
	case idPaste:
		h := w.controls[idInput]
		focus.Call(h)
		cmd(h, emSetSel, 0, ^uintptr(0))
		cmd(h, wmPaste, 0, 0)
		cmd(h, emSetSel, 0, 0)
		w.validate()
	case idBack, idStop:
		w.back()
	case idStart:
		w.begin()
	case idDesktop:
		w.desktop()
	case idCopyStats:
		var report string
		switch {
		case w.page == waitingPage:
			role := "控制端"
			if w.local != nil && w.local.side == hostSide {
				role = "被控端"
			}
			report = role + "  " + w.check.summary()
		case w.page == onlinePage && w.stats.elapsed > 0:
			report = w.stats.summary()
		default:
			return
		}
		h := w.controls[idStatsText]
		setText(h, report)
		cmd(h, emSetSel, 0, ^uintptr(0))
		serial := user32.NewProc("GetClipboardSequenceNumber")
		before, _, _ := serial.Call()
		cmd(h, wmCopy, 0, 0)
		after, _, _ := serial.Call()
		setText(h, "")
		if before != after {
			w.say("已复制诊断摘要，不含 IP 地址、连接码和账户信息。", false)
		} else {
			w.say("复制失败，请稍后重试。", true)
		}
	}
}
func (w *window) tick() {
	if w.page == pairPage && w.local != nil {
		until := w.local.expires
		if w.remote.expires > 0 {
			until = min(until, w.remote.expires)
		}
		left := max(0, until-time.Now().Unix())
		countdown := fmt.Sprintf("剩余 %02d:%02d", left/60, left%60)
		if countdown != w.countdown {
			w.countdown = countdown
			if left == 0 {
				on(w.controls[idStart], false)
				w.say("连接码已过期。请返回重选并再次交换连接码。", true)
			}
			w.redraw()
		}
	}
	if w.page == onlinePage && len(w.events) == 0 && !w.idleUntil.IsZero() && time.Now().After(w.idleUntil) {
		w.back()
		w.say("5 分钟内没有远程桌面连接，隧道已自动关闭。", false)
		return
	}
	for w.events != nil {
		select {
		case e := <-w.events:
			switch e.stage {
			case "test":
				w.release()
				if os.Getenv("RDP6_TCP_ONLY") == "1" {
					w.say("本机 TCP 自检通过。已关闭 RDP-UDP。", false)
				} else {
					w.say("本机 TCP 和 UDP 转发自检通过。跨宽带仍需实际连接验证。", false)
				}
				if e.err != nil {
					w.say("本机自检未通过，请查看具体提示。", true)
					msg(w.h, e.err.Error(), 0x30)
				}
			case "punch":
				w.check = e.check
				w.say(e.note, false)
			case "ready":
				w.entry = e.entry
				w.stats = e.stats
				w.idleUntil = time.Now().Add(5 * time.Minute)
				w.setPage(onlinePage)
				w.say("等待远程桌面连接，5 分钟后自动结束。", false)
				if e.entry != "" {
					w.desktop()
				}
			case "active":
				w.active++
				w.idleUntil = time.Time{}
				w.say(e.note, false)
			case "idle":
				w.active = max(0, w.active-1)
				if w.active == 0 {
					w.idleUntil = time.Now().Add(5 * time.Minute)
					w.say(e.note, false)
				}
			case "warn":
				w.say(e.note, true)
			case "stats":
				w.stats = e.stats
				on(w.controls[idCopyStats], true)
				w.redraw()
			case "done":
				wasOnline := w.page == onlinePage
				w.back()
				if e.err != nil && !errors.Is(e.err, context.Canceled) {
					w.say("会话已结束。重新选择角色即可生成新码。", !wasOnline)
					if !wasOnline {
						msg(w.h, e.err.Error(), 0x30)
					}
				}
			}
		default:
			return
		}
	}
}
