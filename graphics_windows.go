package main

import (
	"math"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Use the native Windows counters, without PowerShell, WMI, a monitoring
// service or a driver. A missing or ambiguous session has no FPS reading.
var (
	pdh        = windows.NewLazySystemDLL("pdh.dll")
	pdhOpen    = pdh.NewProc("PdhOpenQueryW")
	pdhAdd     = pdh.NewProc("PdhAddEnglishCounterW")
	pdhCollect = pdh.NewProc("PdhCollectQueryData")
	pdhGet     = pdh.NewProc("PdhGetFormattedCounterValue")
	pdhClose   = pdh.NewProc("PdhCloseQuery")
)
var counterNames = [graphicCount]string{
	"Input Frames/Second", "Output Frames/Second", "Average Encoding Time",
	"Frames Skipped/Second - Insufficient Server Resources",
	"Frames Skipped/Second - Insufficient Network Resources",
	"Frames Skipped/Second - Insufficient Client Resources",
}

func rdpStation() string {
	var list *windows.WTS_SESSION_INFO
	var count uint32
	if windows.WTSEnumerateSessions(0, 0, 1, &list, &count) != nil || list == nil {
		return ""
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(list)))
	station := ""
	for _, s := range unsafe.Slice(list, count) {
		if s.State != windows.WTSActive || s.WindowStationName == nil {
			continue
		}
		name := windows.UTF16PtrToString(s.WindowStationName)
		if !strings.HasPrefix(strings.ToLower(name), "rdp-tcp#") {
			continue
		}
		if station != "" || len(name) <= 8 || strings.Trim(name[8:], "0123456789") != "" {
			return ""
		}
		station = strings.Replace(name, "#", " ", 1)
	}
	return station
}

type winGraphics struct {
	query   uintptr
	handles [graphicCount]uintptr
	station string
	ready   bool
}

func (g *winGraphics) close() {
	if g.query != 0 {
		pdhClose.Call(g.query)
	}
	*g = winGraphics{}
}
func (g *winGraphics) open(name string) bool {
	if name == "" {
		return false
	}
	for _, fn := range []*windows.LazyProc{pdhOpen, pdhAdd, pdhCollect, pdhGet, pdhClose} {
		if fn.Find() != nil {
			return false
		}
	}
	result, _, _ := pdhOpen.Call(0, 0, uintptr(unsafe.Pointer(&g.query)))
	if result != 0 {
		return false
	}
	g.station = name
	for i, counter := range counterNames {
		path := ptr("\\RemoteFX Graphics(" + name + ")\\" + counter)
		r, _, _ := pdhAdd.Call(g.query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&g.handles[i])))
		if r != 0 {
			g.handles[i] = 0
		}
	}
	if g.handles[outputFPS] == 0 {
		g.close()
		return false
	}
	return true
}
func (g *winGraphics) read() graphics {
	station := rdpStation()
	if station != g.station {
		g.close()
	}
	if g.query == 0 && !g.open(station) {
		return noGraphics
	}
	r, _, _ := pdhCollect.Call(g.query)
	if r != 0 {
		g.close()
		return noGraphics
	}
	if !g.ready {
		g.ready = true
		return noGraphics
	}
	result := noGraphics
	for i, h := range g.handles {
		if h == 0 {
			continue
		}
		var v struct {
			status, padding uint32
			value           float64
		}
		const formatDoubleNoCap = 0x200 | 0x8000
		r, _, _ := pdhGet.Call(h, formatDoubleNoCap, 0, uintptr(unsafe.Pointer(&v)))
		if r == 0 && v.status <= 1 && v.value >= 0 && v.value < 6553 {
			result[i] = uint16(math.Round(10 * v.value))
		}
	}
	return result
}
