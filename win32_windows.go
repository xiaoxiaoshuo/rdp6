package main

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32        = windows.NewLazySystemDLL("user32.dll")
	gdi           = windows.NewLazySystemDLL("gdi32.dll")
	kernel32      = windows.NewLazySystemDLL("kernel32.dll")
	createWindow  = user32.NewProc("CreateWindowExW")
	send          = user32.NewProc("SendMessageW")
	showWindow    = user32.NewProc("ShowWindow")
	enableWindow  = user32.NewProc("EnableWindow")
	setWindowText = user32.NewProc("SetWindowTextW")
	getWindowText = user32.NewProc("GetWindowTextW")
	focus         = user32.NewProc("SetFocus")
	invalidate    = user32.NewProc("InvalidateRect")
	defProc       = user32.NewProc("DefWindowProcW")
	beginPaint    = user32.NewProc("BeginPaint")
	endPaint      = user32.NewProc("EndPaint")
	drawText      = user32.NewProc("DrawTextW")
	fillRect      = user32.NewProc("FillRect")
	drawFocus     = user32.NewProc("DrawFocusRect")
	msgBox        = user32.NewProc("MessageBoxW")
	selectObj     = gdi.NewProc("SelectObject")
	deleteObj     = gdi.NewProc("DeleteObject")
	setBkMode     = gdi.NewProc("SetBkMode")
	setBkColor    = gdi.NewProc("SetBkColor")
	setTextColor  = gdi.NewProc("SetTextColor")
	createBrush   = gdi.NewProc("CreateSolidBrush")
	roundRect     = gdi.NewProc("RoundRect")
	current       *window
	callback      = windows.NewCallback(wndProc)
)

type rect struct{ L, T, R, B int32 }
type message struct {
	Window  uintptr
	Message uint32
	W, L    uintptr
	Time    uint32
	X, Y    int32
	Private uint32
}
type winClass struct {
	Size, Style                 uint32
	Proc                        uintptr
	ExtraClass, ExtraWindow     int32
	Module, Icon, Cursor, Brush uintptr
	Menu, Name                  *uint16
	SmallIcon                   uintptr
}
type paintStruct struct {
	DC              uintptr
	Erase           int32
	R               rect
	Restore, Update int32
	Reserved        [32]byte
}
type drawItem struct {
	Type, ID, Item, Action, State uint32
	Window, DC                    uintptr
	R                             rect
	Data                          uintptr
}

const (
	mainStyle    = 0x02CA0000 // clip children, caption, system menu, minimize
	width        = 760
	height       = 532
	wmCommand    = 0x111
	wmDrawItem   = 0x2b
	wmTimer      = 0x113
	wmClose      = 0x10
	wmDestroy    = 2
	wmPaint      = 15
	wmEraseBkgnd = 20
	wmSetFont    = 0x30
	wmCopy       = 0x301
	wmPaste      = 0x302
	emSetSel     = 0xb1
	cbGetCurSel  = 0x147
	cbSetCurSel  = 0x14E
	cbReset      = 0x14b
	cbAdd        = 0x143
	ink          = 0x172D43
	navy         = 0x102A40
	muted        = 0x536A7E
	teal         = 0x006C60
	mint         = 0x69E3C2
	paper        = 0xFFFFFF
	canvas       = 0xF3F6FA
	line         = 0xD7E0E9
	pale         = 0xE0F5EF
	amber        = 0x8A470D
	red          = 0xAA3434
)

func ptr(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", ""))
	return p
}
func rgb(col int) uintptr { return uintptr((col&255)<<16 | (col & 0xff00) | (col>>16)&255) }
func msg(h uintptr, s string, kind uintptr) uintptr {
	ret, _, _ := msgBox.Call(h, uintptr(unsafe.Pointer(ptr(s))), uintptr(unsafe.Pointer(ptr("RDP6 · 家宽远程桌面"))), kind)
	return ret
}
func cmd(h, what, w, l uintptr) uintptr {
	ret, _, _ := send.Call(h, what, w, l)
	return ret
}
func setText(h uintptr, s string) { setWindowText.Call(h, uintptr(unsafe.Pointer(ptr(s)))) }
func getText(h uintptr) string {
	var a [520]uint16
	getWindowText.Call(h, uintptr(unsafe.Pointer(&a[0])), uintptr(len(a)))
	return windows.UTF16ToString(a[:])
}
func on(h uintptr, yes bool) {
	v := uintptr(0)
	if yes {
		v = 1
	}
	enableWindow.Call(h, v)
	invalidate.Call(h, 0, 0)
}
func (w *window) px(i int) int32 { return int32(float64(i)*w.scale + 0.5) }
func (w *window) box(x, y, dx, dy int) rect {
	return rect{w.px(x), w.px(y), w.px(x + dx), w.px(y + dy)}
}
func (w *window) brush(color int) uintptr {
	if h, ok := w.brushes[color]; ok {
		return h
	}
	h, _, _ := createBrush.Call(rgb(color))
	w.brushes[color] = h
	return h
}
func (w *window) font(sz int, bold, mono bool) uintptr {
	id := sz
	name := "Microsoft YaHei UI"
	weight := 400
	if bold {
		weight = 600
		id += 100
	}
	if mono {
		id += 200
		name = "Consolas"
	}
	if h, ok := w.fonts[id]; ok {
		return h
	}
	h, _, _ := gdi.NewProc("CreateFontW").Call(uintptr(-w.px(sz)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(ptr(name))))
	w.fonts[id] = h
	return h
}
func (w *window) fill(dc uintptr, r rect, bg int) {
	fillRect.Call(dc, uintptr(unsafe.Pointer(&r)), w.brush(bg))
}
func (w *window) round(dc uintptr, r rect, radius, bg int) {
	nullPen, _, _ := gdi.NewProc("GetStockObject").Call(8)
	oldPen, _, _ := selectObj.Call(dc, nullPen)
	oldBrush, _, _ := selectObj.Call(dc, w.brush(bg))
	d := uintptr(w.px(radius * 2))
	roundRect.Call(dc, uintptr(r.L), uintptr(r.T), uintptr(r.R+1), uintptr(r.B+1), d, d)
	selectObj.Call(dc, oldBrush)
	selectObj.Call(dc, oldPen)
}
func (w *window) text(dc uintptr, r rect, s string, font uintptr, fg int, flags uintptr) {
	old, _, _ := selectObj.Call(dc, font)
	setBkMode.Call(dc, 1)
	setTextColor.Call(dc, rgb(fg))
	drawText.Call(dc, uintptr(unsafe.Pointer(ptr(s))), ^uintptr(0), uintptr(unsafe.Pointer(&r)), flags|0x800)
	selectObj.Call(dc, old)
}
func (w *window) label(dc uintptr, x, y, dx, dy int, s string, size int, bold bool, fg int) {
	w.text(dc, w.box(x, y, dx, dy), s, w.font(size, bold, false), fg, 0x8024)
}
func (w *window) control(id int, class, name string, style uintptr, x, y, dx, dy, size int) uintptr {
	r := w.box(x, y, dx, dy)
	h, _, e := createWindow.Call(0, uintptr(unsafe.Pointer(ptr(class))), uintptr(unsafe.Pointer(ptr(name))), style|0x40010000, uintptr(r.L), uintptr(r.T), uintptr(r.R-r.L), uintptr(r.B-r.T), w.h, uintptr(id), uintptr(w.module), 0)
	if h == 0 {
		panic(fmt.Sprintf("创建控件失败 %s: %v", name, e))
	}
	cmd(h, wmSetFont, w.font(size, false, class == "EDIT"), 1)
	w.controls[id] = h
	return h
}
func (w *window) create() error {
	current = w
	w.controls = make(map[int]uintptr)
	w.brushes = make(map[int]uintptr)
	w.fonts = make(map[int]uintptr)
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &w.module); err != nil {
		return err
	}
	if p := user32.NewProc("SetThreadDpiAwarenessContext"); p.Find() == nil {
		p.Call(^uintptr(1))
	}
	w.scale = 1
	if p := user32.NewProc("GetDpiForSystem"); p.Find() == nil {
		dpi, _, _ := p.Call()
		if dpi > 0 {
			w.scale = float64(dpi) / 96
		}
	}
	var work rect
	user32.NewProc("SystemParametersInfoW").Call(0x30, 0, uintptr(unsafe.Pointer(&work)), 0)
	if work.B <= work.T {
		work = rect{0, 0, 1280, 720}
	}
	w.scale = min(w.scale, float64(work.B-work.T-60)/height, float64(work.R-work.L-24)/width)
	class := ptr("RDP6DirectWindow")
	cursor, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
	icon, _, _ := user32.NewProc("LoadIconW").Call(uintptr(w.module), 1)
	wc := winClass{Style: 3, Proc: callback, Module: uintptr(w.module), Icon: icon, Cursor: cursor, Name: class}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if rc, _, e := user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc))); rc == 0 && e != windows.ERROR_CLASS_ALREADY_EXISTS {
		return e
	}
	bounds := w.box(0, 0, width, height)
	user32.NewProc("AdjustWindowRectEx").Call(uintptr(unsafe.Pointer(&bounds)), mainStyle, 0, 0)
	dx, dy := bounds.R-bounds.L, bounds.B-bounds.T
	x, y := work.L+(work.R-work.L-dx)/2, work.T+(work.B-work.T-dy)/2
	h, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(ptr("RDP6 · 家宽远程桌面"))), mainStyle, uintptr(x), uintptr(y), uintptr(dx), uintptr(dy), 0, 0, uintptr(w.module), 0)
	if h == 0 {
		return err
	}
	w.h = h
	w.layout()
	w.refresh()
	w.setPage(homePage)
	if rc, _, _ := user32.NewProc("SetTimer").Call(h, 1, 250, 0); rc == 0 {
		return errors.New("无法启动界面定时器")
	}
	return nil
}
func (w *window) redraw() { invalidate.Call(w.h, 0, 0) }
func (w *window) paintTo(screen uintptr) {
	// Paint in memory so status and countdown updates don't flash.
	dc, _, _ := gdi.NewProc("CreateCompatibleDC").Call(screen)
	dx, dy := uintptr(w.px(width)), uintptr(w.px(height))
	bmp, _, _ := gdi.NewProc("CreateCompatibleBitmap").Call(screen, dx, dy)
	saved, _, _ := selectObj.Call(dc, bmp)
	w.paint(dc)
	gdi.NewProc("BitBlt").Call(screen, 0, 0, dx, dy, dc, 0, 0, 0x00CC0020)
	selectObj.Call(dc, saved)
	deleteObj.Call(bmp)
	gdi.NewProc("DeleteDC").Call(dc)
}
func wndProc(h, m, wp, lp uintptr) uintptr {
	w := current
	if w != nil && h == w.h {
		switch m {
		case wmPaint:
			var ps paintStruct
			dc, _, _ := beginPaint.Call(h, uintptr(unsafe.Pointer(&ps)))
			w.paintTo(dc)
			endPaint.Call(h, uintptr(unsafe.Pointer(&ps)))
			return 0
		case wmEraseBkgnd:
			return 1
		case wmDrawItem:
			var d drawItem
			// Copy the transient native DRAWITEMSTRUCT for this callback.
			kernel32.NewProc("RtlMoveMemory").Call(uintptr(unsafe.Pointer(&d)), lp, unsafe.Sizeof(d))
			w.drawButton(d)
			return 1
		case 0x133, 0x138: // WM_CTLCOLOREDIT, WM_CTLCOLORSTATIC
			setTextColor.Call(wp, rgb(ink))
			setBkColor.Call(wp, rgb(paper))
			return w.brush(paper)
		case wmCommand:
			w.command(int(wp&65535), int(wp>>16))
			return 0
		case wmTimer:
			w.tick()
			return 0
		case wmClose:
			w.release()
			user32.NewProc("DestroyWindow").Call(h)
			return 0
		case wmDestroy:
			for _, f := range w.fonts {
				deleteObj.Call(f)
			}
			for _, b := range w.brushes {
				deleteObj.Call(b)
			}
			user32.NewProc("PostQuitMessage").Call(0)
			return 0
		}
	}
	result, _, _ := defProc.Call(h, m, wp, lp)
	return result
}
func runWindow() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	w := &window{}
	if err := w.create(); err != nil {
		return err
	}
	showWindow.Call(w.h, 5)
	user32.NewProc("UpdateWindow").Call(w.h)
	var ev message

	next := user32.NewProc("GetMessageW")
	dialog := user32.NewProc("IsDialogMessageW")
	translate := user32.NewProc("TranslateMessage")
	dispatch := user32.NewProc("DispatchMessageW")
	for {
		n, _, err := next.Call(uintptr(unsafe.Pointer(&ev)), 0, 0, 0)
		if int32(n) < 0 {
			return err
		}
		if n == 0 {
			break
		}
		if ev.Message == 0x100 && ev.W == 13 {
			ctl, _, _ := user32.NewProc("GetFocus").Call()
			for id, b := range w.controls {
				if b == ctl && id != idInput && id != idOwn && id != idNet {
					cmd(b, 0xf5, 0, 0)
					break
				}
			}
			continue
		}
		if ok, _, _ := dialog.Call(w.h, uintptr(unsafe.Pointer(&ev))); ok == 0 {
			translate.Call(uintptr(unsafe.Pointer(&ev)))
			dispatch.Call(uintptr(unsafe.Pointer(&ev)))
		}
	}
	runtime.KeepAlive(&ev)
	return nil
}
