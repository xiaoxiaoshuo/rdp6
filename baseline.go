package main

import (
	"fmt"
	"slices"
	"time"
)

// Use the tightest group of measurements within the lower half of a
// one-minute window. A lone fast sample and transient queueing should not
// decide the reference. This is a latency estimate, not a location fix.
type latencyBand struct {
	count             int
	low, high, center time.Duration
}

type latencyPoint struct {
	at  time.Time
	rtt time.Duration
}

type latencyWindow []latencyPoint

func (w *latencyWindow) update(at time.Time, rtt time.Duration, fresh bool) latencyBand {
	if n := len(*w); n > 0 {
		gap := at.Sub((*w)[n-1].at)
		if gap <= 0 || gap > 4*time.Second {
			*w = nil
		}
	}
	for len(*w) > 0 && at.Sub((*w)[0].at) >= 60*time.Second {
		*w = (*w)[1:]
	}
	if fresh && rtt > 0 {
		if len(*w) == 60 {
			*w = (*w)[1:]
		}
		*w = append(*w, latencyPoint{at, rtt})
	}
	n := len(*w)
	band := latencyBand{count: n}
	if n < 10 {
		return band
	}
	var values [60]time.Duration
	for i, s := range *w {
		values[i] = s.rtt
	}
	slices.Sort(values[:n])
	// Keep 20% of all samples, minimum 4. Ties favor the lower band.
	k := max(4, (n+4)/5)
	index := 0
	for i := 1; i+k <= n/2; i++ {
		if values[i+k-1]-values[i] < values[index+k-1]-values[index] {
			index = i
		}
	}
	core := values[index : index+k]
	band.low, band.high = core[0], core[k-1]
	left := core[(k-1)/2]
	band.center = left + (core[k/2]-left)/2
	return band
}

func (b latencyBand) stable() bool {
	return b.count >= 10 && b.center > 0 && b.high-b.low <= max(2*time.Millisecond, b.center/5)
}

func (b latencyBand) label() string {
	if b.count < 10 {
		return fmt.Sprintf("采样 %d/10", b.count)
	}
	if !b.stable() {
		return "波动较大"
	}
	return ms(b.center)
}

func (b latencyBand) description() string {
	if b.count < 10 {
		return b.label()
	}
	return fmt.Sprintf("%s  取样区间 %.1f–%.1f ms（%d 个有效样本）", b.label(), b.low.Seconds()*1000, b.high.Seconds()*1000, b.count)
}
