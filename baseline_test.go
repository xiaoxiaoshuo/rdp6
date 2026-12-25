package main

import (
	"testing"
	"time"
)

func TestLatencyBand(t *testing.T) {
	var w latencyWindow
	var b latencyBand
	t0 := time.Now()
	// Isolated 2ms measurement, five measurements around 11ms, and bursts.
	samples := []int{2000, 10000, 11000, 11100, 11200, 11300, 11400, 12600, 13200, 14300, 15000, 15200, 15500, 16100, 17100, 17900, 19500, 20000, 40000, 150000}
	for i, n := range samples {
		b = w.update(t0.Add(time.Duration(i)*time.Second), time.Duration(n)*time.Microsecond, true)
		if i < 9 && b.stable() {
			t.Fatal("premature baseline")
		}
	}
	if !b.stable() || b.count != 20 || b.low != 11*time.Millisecond || b.high != 11300*time.Microsecond || b.center != 11150*time.Microsecond {
		t.Fatal(b.description())
	}
	for i := 20; i < 80; i++ {
		b = w.update(t0.Add(time.Duration(i)*time.Second), 30*time.Millisecond, true)
	}
	if b.count != 60 || b.center != 30*time.Millisecond {
		t.Fatal("stale window", b)
	}
	b = w.update(t0.Add(80*time.Second), 5*time.Millisecond, false)
	if b.count != 59 || b.center != 30*time.Millisecond {
		t.Fatal("reused measurement", b)
	}
	b = w.update(t0.Add(84*time.Second), 5*time.Millisecond, false)
	if b.count != 0 || b.stable() {
		t.Fatal("stale after inactivity", b)
	}
	for i := 0; i < 10; i++ {
		b = w.update(t0.Add(time.Duration(i)*time.Second), time.Duration(i+1)*10*time.Millisecond, true)
	}
	if b.stable() || b.label() != "波动较大" {
		t.Fatal("unstable sample set", b)
	}
	b = w.update(t0, 0, true)
	if b.count != 0 || b.label() != "采样 0/10" {
		t.Fatal("clock rollback", b)
	}
}

func TestFreshMeasurementsOnly(t *testing.T) {
	t0 := time.Now()
	h := history{{at: t0}}
	var w latencyWindow
	var d dashboard
	for i := 1; i <= 12; i++ {
		d, _ = h.observe(&w, reading{at: t0.Add(time.Duration(i) * time.Second), rx: uint64(i), tx: uint64(i), rtt: 10 * time.Millisecond})
	}
	if !d.band.stable() || d.band.count != 12 {
		t.Fatal(d.band)
	}
	d, _ = h.observe(&w, reading{at: t0.Add(13 * time.Second), rx: 12, tx: 13, rtt: 13 * time.Millisecond})
	if d.band.count != 12 {
		t.Fatal("no received data", d.band)
	}
	d, _ = h.observe(&w, reading{at: t0.Add(14 * time.Second), rx: 13, tx: 13, rtt: 13 * time.Millisecond})
	if d.band.count != 12 {
		t.Fatal("no outgoing data", d.band)
	}
	d, _ = h.observe(&w, reading{at: t0.Add(15 * time.Second), rx: 1, tx: 1, rtt: 8 * time.Millisecond})
	if d.band.count != 0 || d.aboveBaseline() != "—" {
		t.Fatal("counter rollback", d.band)
	}
}

func TestLatencyLowerHalf(t *testing.T) {
	var w latencyWindow
	var b latencyBand
	t0 := time.Now()
	for i := 0; i < 60; i++ {
		// Uniform 10 through 20 ms, with no privileged minimum sample.
		rtt := time.Duration(10+i%11) * time.Millisecond
		b = w.update(t0.Add(time.Duration(i)*time.Second), rtt, true)
	}
	if !b.stable() || b.low < 10*time.Millisecond || b.high > 15*time.Millisecond || b.center != 10500*time.Microsecond {
		t.Fatal(b)
	}
}
