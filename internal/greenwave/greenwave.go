// Package greenwave computes progression bandwidth along a corridor and
// searches offsets that maximise it in both directions (UI-15).
package greenwave

import "math"

// Stop is one signalized intersection on a corridor.
type Stop struct {
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	DistM   float64      `json:"dist_m"`
	CycleS  float64      `json:"cycle_s"`
	OffsetS float64      `json:"offset_s"`
	Out     [][2]float64 `json:"out"` // green windows for the outbound through movement, s from cycle start
	In      [][2]float64 `json:"in"`  // inbound (reverse direction), if the road is two-way
}

const step = 0.25

func green(windows [][2]float64, t, cycle float64) bool {
	t = math.Mod(t, cycle)
	if t < 0 {
		t += cycle
	}
	for _, w := range windows {
		if t >= w[0] && t < w[1] {
			return true
		}
	}
	return false
}

// Band is the progression band in one direction.
type Band struct {
	WidthS float64 `json:"width_s"`
	StartS float64 `json:"start_s"` // departure time at the first stop (cycle-relative)
	Valid  bool    `json:"valid"`   // false when a stop has no green for this direction
}

// Bandwidth returns the widest band of departures that pass every stop on
// green at the given speed. outbound runs from the first stop to the last.
func Bandwidth(stops []Stop, offsets []float64, cycle, speed float64, outbound bool) Band {
	if len(stops) == 0 || cycle <= 0 || speed <= 0 {
		return Band{}
	}
	first, last := stops[0].DistM, stops[len(stops)-1].DistM
	for _, s := range stops {
		w := s.Out
		if !outbound {
			w = s.In
		}
		if len(w) == 0 {
			return Band{}
		}
	}
	n := int(cycle / step)
	ok := make([]bool, n)
	for k := 0; k < n; k++ {
		tau := float64(k) * step
		pass := true
		for i, s := range stops {
			var tt float64
			w := s.Out
			if outbound {
				tt = (s.DistM - first) / speed
			} else {
				tt, w = (last-s.DistM)/speed, s.In
			}
			if !green(w, tau+tt-offsets[i], cycle) {
				pass = false
				break
			}
		}
		ok[k] = pass
	}
	// Longest circular run.
	best, bestStart := 0, 0
	for k := 0; k < n; k++ {
		if !ok[k] || ok[(k-1+n)%n] && k != 0 {
			continue
		}
		run := 0
		for run < n && ok[(k+run)%n] {
			run++
		}
		if run > best {
			best, bestStart = run, k
		}
	}
	if best == 0 && ok[0] { // every departure passes
		best = n
	}
	return Band{WidthS: float64(best) * step, StartS: float64(bestStart) * step, Valid: true}
}

// Optimize searches offsets (the first stop's stays fixed) that maximise
// the sum of both directions' bandwidths, in 1 s steps. Changing one offset
// at a time cannot open a band that every other stop still blocks, so it
// first builds one stop by stop, choosing each offset for the widest band
// over the stops placed so far, then refines that by coordinate descent.
// The current offsets are kept if they are better.
func Optimize(stops []Stop, cycle, speed float64) []float64 {
	score := func(st []Stop, off []float64) float64 {
		return Bandwidth(st, off, cycle, speed, true).WidthS + Bandwidth(st, off, cycle, speed, false).WidthS
	}
	current := make([]float64, len(stops))
	for i, s := range stops {
		current[i] = s.OffsetS
	}
	off := append([]float64(nil), current...)
	for i := 1; i < len(stops); i++ {
		bestV, bestO := -1.0, off[i]
		for o := 0.0; o < cycle; o++ {
			off[i] = o
			if v := score(stops[:i+1], off[:i+1]); v > bestV+1e-9 {
				bestV, bestO = v, o
			}
		}
		off[i] = bestO
	}
	best := score(stops, off)
	for pass := 0; pass < 4; pass++ {
		improved := false
		for i := 1; i < len(stops); i++ {
			keep := off[i]
			for o := 0.0; o < cycle; o++ {
				off[i] = o
				if v := score(stops, off); v > best+1e-9 {
					best, keep, improved = v, o, true
				}
			}
			off[i] = keep
		}
		if !improved {
			break
		}
	}
	if score(stops, current) >= best {
		return current
	}
	return off
}
