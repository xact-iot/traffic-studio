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

// TestOptimizeFindsABandFromNothing uses Strand Street, Cape Town: eight
// one-way stops with short through greens, where no single offset change
// from all-zero offsets opens a band. With every offset free, the band can
// be as wide as the shortest green (15 s), less up to the 1 s offset step.
func TestOptimizeFindsABandFromNothing(t *testing.T) {
	w := func(ws ...[2]float64) [][2]float64 { return ws }
	stops := []Stop{
		{DistM: 0, Out: w([2]float64{35, 55})}, {DistM: 80, Out: w([2]float64{0, 20})},
		{DistM: 146, Out: w([2]float64{20, 35})}, {DistM: 206, Out: w([2]float64{0, 15})},
		{DistM: 367, Out: w([2]float64{30, 55})}, {DistM: 646, Out: w([2]float64{0, 20})},
		{DistM: 770, Out: w([2]float64{0, 20}, [2]float64{25, 45})}, {DistM: 960, Out: w([2]float64{0, 15}, [2]float64{20, 35}, [2]float64{40, 55})},
	}
	speed := 50 / 3.6
	if b := Bandwidth(stops, make([]float64, len(stops)), 60, speed, true); b.WidthS != 0 {
		t.Fatalf("expected no band at zero offsets, got %v", b)
	}
	off := Optimize(stops, 60, speed)
	if b := Bandwidth(stops, off, 60, speed, true); b.WidthS < 14 {
		t.Fatalf("optimised offsets %v give only %v", off, b)
	}
}
