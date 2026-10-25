package kpi

import (
	"math"
	"testing"

	"traffic-studio/internal/live"
)

func TestStats(t *testing.T) {
	// t(0.975, 4) = 2.776; t(0.975, 30) = 2.042.
	if q := tQuantile975(4); math.Abs(q-2.776) > 0.001 {
		t.Fatalf("t quantile df=4: %f", q)
	}
	if q := tQuantile975(30); math.Abs(q-2.042) > 0.001 {
		t.Fatalf("t quantile df=30: %f", q)
	}
	m, h := MeanCI([]float64{10, 12, 11, 13, 9})
	if m != 11 || math.Abs(h-2.776*math.Sqrt(2.5)/math.Sqrt(5)) > 1e-3 {
		t.Fatalf("mean CI %f ± %f", m, h)
	}
	// Clearly different samples are significant, identical ones are not.
	if p := WelchP([]float64{10, 11, 10.5, 10.2}, []float64{14, 15, 14.5, 14.8}); p > 0.001 {
		t.Fatalf("p = %f", p)
	}
	if p := WelchP([]float64{10, 11, 12}, []float64{10, 11, 12}); p < 0.99 {
		t.Fatalf("p = %f", p)
	}
	if LOS(9, nil) != "A" || LOS(36, nil) != "D" || LOS(81, nil) != "F" {
		t.Fatal("LOS thresholds")
	}
}

// TestCollector drives a single approach: vehicles queue on red, are
// served on green; delay, stops, queue, volume and cycle failures follow.
func TestCollector(t *testing.T) {
	c := NewCollector(CollectorConfig{IntervalS: 60, BeginS: 0, MeasureFromS: 0,
		Edges:      []EdgeInfo{{ID: "in", LengthM: 200, VmaxMS: 10, Lanes: 1}, {ID: "out", LengthM: 200, VmaxMS: 10, Lanes: 1}},
		Approaches: []ApproachInfo{{Edge: 0, Intersection: "X", TL: "tl", Links: []int{0}}}})
	// 0-30 s red: 3 vehicles halted on "in". 30-60 s green: they leave.
	for s := 1; s <= 60; s++ {
		tm := float64(s)
		state := "r"
		if tm > 30 {
			state = "G"
		}
		var vs []live.Vehicle
		for k := 0; k < 3; k++ {
			if tm <= 30+float64(k)*5 {
				vs = append(vs, live.Vehicle{Key: k, Edge: 0, Speed: 0})
			} else {
				vs = append(vs, live.Vehicle{Key: k, Edge: 1, Speed: 10})
			}
		}
		c.Step(tm, 1, vs, map[string]string{"tl": state}, nil)
	}
	r := c.Finish(60)
	ap := r.Approach[0][0]
	if ap.MaxQueueVeh != 3 || ap.served != 3 || ap.StopsPerVeh != 1 || ap.VolumeVPH != 180 || ap.GreenS != 30 {
		t.Fatalf("approach point %+v", ap)
	}
	// Delay: vehicles halted 30, 35 and 40 s each (full delay) = 35 s mean.
	if math.Abs(ap.DelayS-35) > 0.5 {
		t.Fatalf("delay %f", ap.DelayS)
	}
	tot := r.Totals.Intersections["X"]
	if tot.Throughput != 3 || tot.LOS != "C" {
		t.Fatalf("intersection total %+v", tot)
	}
	if len(r.Totals.Links) != 2 {
		t.Fatalf("links %+v", r.Totals.Links)
	}
}

// TestCoordination: arrivals spread evenly over a 60 s cycle with 30 s
// green give 50% on green and a platoon ratio of 1.
func TestCoordination(t *testing.T) {
	c := NewCollector(CollectorConfig{IntervalS: 60, BeginS: 0, MeasureFromS: 0,
		Edges:      []EdgeInfo{{ID: "in", LengthM: 10, VmaxMS: 10, Lanes: 1}, {ID: "up", LengthM: 10, VmaxMS: 10, Lanes: 1}},
		Approaches: []ApproachInfo{{Edge: 0, Intersection: "X", TL: "tl", Links: []int{0}}}})
	key := 0
	for s := 1; s <= 600; s++ {
		tm := float64(s)
		state := "r"
		if int(tm)%60 >= 30 {
			state = "G"
		}
		var vs []live.Vehicle
		if s%6 == 0 { // a vehicle enters every 6 s and arrives 1 s later
			key++
			vs = append(vs, live.Vehicle{Key: key, Edge: 0, Speed: 10})
		}
		c.Step(tm, 1, vs, map[string]string{"tl": state}, nil)
	}
	r := c.Finish(600)
	a := r.Totals.Approaches[0]
	if a.Arrivals < 80 || a.PercentOnGreen < 40 || a.PercentOnGreen > 60 || a.PlatoonRatio < 0.8 || a.PlatoonRatio > 1.2 || len(r.PCD[0]) < 8 {
		t.Fatalf("coordination %+v, %d cycles", a, len(r.PCD[0]))
	}
}
