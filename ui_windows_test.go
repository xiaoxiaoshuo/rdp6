package main

import (
	"context"
	"image"
	"image/png"
	"net"
	"net/netip"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"
)

// Render just our own hidden test window; no screen or other windows are captured.
func renderExample(t *testing.T, w *window, name string, ids []int) {
	if os.Getenv("RDP6_PREVIEW") != "1" {
		return
	}
	a, b := w.px(width), w.px(height)
	dc, _, _ := user32.NewProc("GetDC").Call(w.h)
	mem, _, _ := gdi.NewProc("CreateCompatibleDC").Call(dc)
	bitmap, _, _ := gdi.NewProc("CreateCompatibleBitmap").Call(dc, uintptr(a), uintptr(b))
	old, _, _ := selectObj.Call(mem, bitmap)
	w.paint(mem)
	for _, id := range ids {
		h := w.controls[id]
		var r rect
		user32.NewProc("GetWindowRect").Call(h, uintptr(unsafe.Pointer(&r)))
		user32.NewProc("MapWindowPoints").Call(0, w.h, uintptr(unsafe.Pointer(&r)), 2)
		gdi.NewProc("SetViewportOrgEx").Call(mem, uintptr(r.L), uintptr(r.T), 0)
		cmd(h, 0x0317, mem, 0x1c)
		if id == idNet || id == idOwn || id == idInput {
			cmd(h, 0x0318, mem, 0x4)
		}
		gdi.NewProc("SetViewportOrgEx").Call(mem, 0, 0, 0)
	}
	selectObj.Call(mem, old)
	img := image.NewRGBA(image.Rect(0, 0, int(a), int(b)))
	var header = [12]int32{40, a, -b, 32<<16 | 1}
	lines, _, _ := gdi.NewProc("GetDIBits").Call(mem, bitmap, 0, uintptr(b), uintptr(unsafe.Pointer(&img.Pix[0])), uintptr(unsafe.Pointer(&header[0])), 0)
	if lines == 0 {
		t.Fatal("GetDIBits")
	}
	deleteObj.Call(bitmap)
	gdi.NewProc("DeleteDC").Call(mem)
	user32.NewProc("ReleaseDC").Call(w.h, dc)
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+2], img.Pix[i+3] = img.Pix[i+2], img.Pix[i], 255
	}
	f, err := os.Create(name + ".png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestWindow(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	w := &window{}
	if e := w.create(); e != nil {
		t.Fatal(e)
	}
	defer func() { cmd(w.h, wmClose, 0, 0); current = nil }()
	if w.page != homePage {
		t.Fatal("start page")
	}
	// Do not display actual adapter addresses in test screenshots.
	netBox := w.controls[idNet]
	cmd(netBox, cbReset, 0, 0)
	send.Call(netBox, cbAdd, 0, uintptr(unsafe.Pointer(ptr("WLAN    2001:db8:1:2::10"))))
	cmd(netBox, cbSetCurSel, 0, 0)
	if os.Getenv("RDP6_PREVIEW") == "1" {
		user32.NewProc("SetWindowLongPtrW").Call(w.h, ^uintptr(19), 0x08000080)
		user32.NewProc("SetWindowPos").Call(w.h, 0, ^uintptr(23999), ^uintptr(23999), 0, 0, 0x15)
		showWindow.Call(w.h, 4)
		user32.NewProc("UpdateWindow").Call(w.h)
	}
	renderExample(t, w, "home", []int{idNet, idViewer, idHost, idRefresh, idHelp, idTest})
	w.networks = []adapter{{ip: netip.IPv6Loopback(), name: "test"}}
	w.command(idViewer, 0)
	if w.local == nil || w.page != pairPage {
		t.Fatal("cannot generate invitation")
	}
	if getText(w.controls[idOwn]) != w.local.code() {
		t.Fatal("code not visible")
	}
	host, err := invite(netip.IPv6Loopback(), hostSide, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer host.socket.Close()
	setText(w.controls[idInput], w.local.code())
	if w.digits != "" {
		t.Error("accepted own invitation")
	}
	setText(w.controls[idInput], host.code())
	if w.digits != checkDigits(w.local.card, host.card) {
		t.Fatal("digits or input change notification")
	}
	renderExample(t, w, "pair", []int{idHelp, idCopy, idPaste, idOwn, idInput, idStart, idBack})
	w.command(idStart, 0)
	if w.page != waitingPage {
		t.Fatal("connection did not start")
	}
	if os.Getenv("RDP6_PREVIEW") == "1" {
		w.digits = "1234 5678"
		w.check = probeView{sent: 53, elapsed: 21, route: pathInfo{system: 3, bound: 17, via: 17}}
		w.notice = w.check.hint()
	}
	renderExample(t, w, "wait", []int{idHelp, idStop, idCopyStats})
	w.command(idStop, 0)
	if w.local != nil || w.page != homePage || getText(w.controls[idOwn]) != "" {
		t.Error("reset")
	}
	w.command(idTest, 0)
	end := time.Now().Add(10 * time.Second)
	for w.testing && time.Now().Before(end) {
		w.tick()
		time.Sleep(20 * time.Millisecond)
	}
	if w.testing || w.bad {
		t.Error("UI self check failed")
	}
	w.local = host
	w.setPage(onlinePage)
	w.stats = dashboard{udp: udpStats{mode: "TCP + UDP · 双向收发", sent: 930, received: 115}, elapsed: 1363 * time.Second, rtt: 23800 * time.Microsecond, minimum: 6500 * time.Microsecond, swing: 19 * time.Millisecond,
		up: 8.26, down: 0.35, sent: 2182 << 20, received: 64 << 20, pictureLoss: 24, controlLoss: 0,
		frames: graphics{300, 295, 64, 0, 0, 0}, active: true, remote: true,
		route: sampleRoute("240e:389::", "2409:8a1e::"),
		band:  latencyBand{count: 60, low: 6600 * time.Microsecond, high: 7200 * time.Microsecond, center: 6900 * time.Microsecond}}
	on(w.controls[idCopyStats], true)
	w.notice = "正在转发远程桌面数据"
	renderExample(t, w, "online", []int{idHelp, idStop, idCopyStats})
	w.entry = "127.0.0.2:53840"
	w.local.side = viewerSide
	w.setPage(onlinePage)
	on(w.controls[idCopyStats], true)
	w.stats.up, w.stats.down = w.stats.down, w.stats.up
	w.stats.sent, w.stats.received = w.stats.received, w.stats.sent
	w.stats.rtt = 8 * time.Millisecond
	w.stats.swing = 3200 * time.Microsecond
	w.stats.pictureLoss = 0
	w.stats.udp = udpStats{mode: "TCP · 未检测到 RDP-UDP"}
	w.stats.route = sampleRoute("240e:390::", "240e:389::")
	renderExample(t, w, "online-viewer", []int{idHelp, idStop, idCopyStats, idDesktop})
	w.local.side = hostSide
	w.events = make(chan event, 2)
	w.idleUntil = time.Now().Add(-time.Second)
	w.events <- event{status: status{stage: "active"}}
	w.tick()
	if w.page != onlinePage || !w.idleUntil.IsZero() {
		t.Error("active session was timed out")
	}
	w.events <- event{status: status{stage: "idle"}}
	w.tick()
	if time.Until(w.idleUntil) < 4*time.Minute {
		t.Error("reconnect timer")
	}
	w.idleUntil = time.Now().Add(-time.Second)
	w.tick()
	if w.page != homePage || w.local != nil {
		t.Error("idle session did not end")
	}
}

// Optional integration check for a machine where the user has already
// enabled RDP. Opens TCP to the local service, never submits credentials.
func TestWindowsService(t *testing.T) {
	if os.Getenv("RDP6_CHECK_LOCAL_WINDOWS") != "1" {
		t.Skip("local RDP integration check disabled")
	}
	p, e := localPair()
	if e != nil {
		t.Fatal(e)
	}
	defer p.close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	done := make(chan error, 2)
	ready := make(chan string, 1)
	connected := make(chan struct{}, 1)
	h := session{local: p.host, other: p.client.card, emit: func(st status) {
		if st.stage == "active" {
			connected <- struct{}{}
		}
	}}
	c := session{local: p.client, other: p.host.card, emit: func(st status) {
		if st.stage == "ready" {
			ready <- st.entry
		}
	}}
	go func() { done <- h.run(ctx) }()
	go func() { done <- c.run(ctx) }()
	select {
	case addr := <-ready:
		conn, er := net.DialTimeout("tcp4", addr, time.Second)
		if er != nil {
			t.Fatal(er)
		}
		defer conn.Close()
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal("timeout")
	}
	select {
	case <-connected:
		t.Log("authenticated QUIC to Windows 127.0.0.1:3389 TCP connect OK")
	case e := <-done:
		t.Fatal(e)
	case <-ctx.Done():
		t.Fatal("local Windows RDP service unavailable")
	}
	cancel()
	for range 2 {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("did not exit")
		}
	}
}

// Optional: real local adapter bindings on two addresses assigned to this PC.
// No third-party traffic; no TCP connections or remote desktop client.
func TestLocalAdapterPath(t *testing.T) {
	if os.Getenv("RDP6_CHECK_LOCAL_WINDOWS") != "1" {
		t.Skip("local adapter test disabled")
	}
	list, e := interfaces()
	if e != nil {
		t.Fatal(e)
	}
	if len(list) < 2 || list[0].index != list[1].index {
		t.Skip("requires two addresses on the same adapter")
	}
	a, b := list[0], list[1]
	host, e := invite(a.ip, hostSide, a.index)
	if e != nil {
		t.Fatal(e)
	}
	defer host.socket.Close()
	viewer, e := invite(b.ip, viewerSide, b.index)
	if e != nil {
		t.Fatal(e)
	}
	defer viewer.socket.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	done := make(chan error, 2)
	ready := make(chan bool, 2)
	emit := func(s status) {
		if s.stage == "ready" {
			ready <- true
		}
	}
	start := func(a, b *invitation) { done <- (session{local: a, other: b.card, emit: emit}).run(ctx) }
	go start(host, viewer)
	go start(viewer, host)
	for range 2 {
		select {
		case <-ready:
		case e := <-done:
			t.Fatal(e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	cancel()
	<-done
	<-done
}
