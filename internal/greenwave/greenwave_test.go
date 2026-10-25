package greenwave

import "testing"

func TestBandwidth(t *testing.T) {
	// Three stops 300 m apart, 60 s cycle, 30 s green both ways, 10 m/s.
	mk := func(d float64) Stop {
		return Stop{DistM: d, CycleS: 60, Out: [][2]float64{{0, 30}}, In: [][2]float64{{0, 30}}}
	}
	stops := []Stop{mk(0), mk(300), mk(600)}
	// Offsets matching travel time give the full outbound green.
	b := Bandwidth(stops, []float64{0, 30, 60}, 60, 10, true)
	if b.WidthS != 30 {
		t.Fatalf("outbound band %v", b)
	}
	// Simultaneous offsets: outbound vehicles take 30 s per block, so the
	// band is the full green only if travel time is a multiple of 60.
	if b := Bandwidth(stops, []float64{0, 0, 0}, 60, 10, true); b.WidthS != 0 {
		t.Fatalf("simultaneous band %v", b)
	}
	off := Optimize(stops, 60, 10)
	out, in := Bandwidth(stops, off, 60, 10, true), Bandwidth(stops, off, 60, 10, false)
	if out.WidthS+in.WidthS < 30 {
		t.Fatalf("optimised offsets %v give %v + %v", off, out, in)
	}
}
