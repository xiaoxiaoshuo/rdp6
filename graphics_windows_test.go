package main

import (
	"os"
	"testing"
	"time"
)

func TestReadLocalRDPGraphics(t *testing.T) {
	if os.Getenv("RDP6_CHECK_LOCAL_WINDOWS") != "1" {
		t.Skip("explicit local counter check disabled")
	}
	if rdpStation() == "" {
		t.Skip("requires one active Windows remote session")
	}
	g := &winGraphics{}
	defer g.close()
	if g.read() != noGraphics {
		t.Fatal("first sample must be unavailable")
	}
	var valid bool
	for range 3 {
		time.Sleep(time.Second)
		f := g.read()
		if f[outputFPS] != unknown {
			valid = true
		}
		t.Logf("local RDP input %s, output %s FPS, encoder %s ms, skipped host/net/client %s / %s / %s", tenths(f[inputFPS]), tenths(f[outputFPS]), tenths(f[encodeMS]), tenths(f[skipHost]), tenths(f[skipNet]), tenths(f[skipClient]))
	}
	if !valid {
		t.Fatal("No native output frame sample for active RDP station")
	}
}
