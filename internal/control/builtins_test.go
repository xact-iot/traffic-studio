package control

import (
	"context"
	"testing"

	"traffic-studio/sdk/go/cap"
)

// site describes a two-stage intersection: S1 serves group A on lane a_0,
// S2 serves group B on lane b_0. Lanes listed in detected have a stop-line
// detector.
func site(detected ...string) *cap.Describe {
	in := cap.IntersectionDesc{ID: "X",
		SignalGroups: []cap.GroupDesc{{ID: "A", Type: "traffic", Approach: "a", Lanes: []string{"a_0"}}, {ID: "B", Type: "traffic", Approach: "b", Lanes: []string{"b_0"}}},
		Stages: []cap.StageDesc{{ID: "S1", Groups: []string{"A"}, MinGreenS: 5, MaxGreenS: 60}, {ID: "S2", Groups: []string{"B"}, MinGreenS: 5, MaxGreenS: 60}},
		PlanDetails: []cap.PlanDesc{{ID: "P1", CycleS: 60, Stages: []cap.PlanStage{{Stage: "S1", GreenS: 25, InterstageS: 5}, {Stage: "S2", GreenS: 25, InterstageS: 5}}}}}
	group := map[string]string{"a_0": "A", "b_0": "B"}
	for _, l := range detected {
		in.Detectors = append(in.Detectors, cap.DetectorDesc{ID: "SL_" + l, Type: "e2", Lane: l, Purpose: "stop_line", Groups: []string{group[l]}})
	}
	return &cap.Describe{IntervalS: 1, Intersections: []cap.IntersectionDesc{in}}
}

// run feeds a tick a second with the given detector readings, starting
// with the given stage green at t=0, and returns when and to which stage
// the strategy first moves.
func run(t *testing.T, kind string, d *cap.Describe, stage string, seconds int, read func(now float64) []cap.DetectorTick) (switchAt float64, to string) {
	t.Helper()
	b := Builtins[kind]()
	if err := b.Start(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	since := 0.0
	for k := 0; k <= seconds; k++ {
		now := float64(k)
		it := cap.IntersectionTick{ID: "X", Stage: stage, StageElapsedS: now - since, Mode: "adapter", Detectors: read(now)}
		cmds, err := b.Tick(context.Background(), &cap.Tick{SimTime: now, Intersections: []cap.IntersectionTick{it}})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cmds {
			if c.Action == cap.GotoStage && c.Stage != stage {
				return now, c.Stage
			}
		}
	}
	return -1, ""
}

// An undetected movement is on recall: actuated control still serves it
// and does not cut its stage short of the plan green.
func TestActuatedRecallsUndetectedMovements(t *testing.T) {
	// Only A is detected, and nothing is on its detector: S1 gaps out,
	// and S2 (undetected B) must be called.
	at, to := run(t, "actuated", site("a_0"), "S1", 120, func(float64) []cap.DetectorTick {
		return []cap.DetectorTick{{ID: "SL_a_0"}}
	})
	if to != "S2" {
		t.Fatalf("actuated never moved to the undetected stage (got %q at %v)", to, at)
	}
	// In S2, nothing extends the green, but it lasts the plan green
	// (25 s) even with a car waiting on A.
	at, to = run(t, "actuated", site("a_0"), "S2", 120, func(float64) []cap.DetectorTick {
		return []cap.DetectorTick{{ID: "SL_a_0", Presence: true, Occupancy: 1}}
	})
	if to != "S1" || at < 25 {
		t.Fatalf("undetected stage ended at %v s (to %q), before its 25 s plan green", at, to)
	}
}

// Max-pressure moves on at maximum green even when the current stage still
// has the most traffic, so a light approach next to a busy one is served.
func TestMaxPressureEnforcesMaxGreen(t *testing.T) {
	at, to := run(t, "max_pressure", site("a_0", "b_0"), "S1", 200, func(float64) []cap.DetectorTick {
		return []cap.DetectorTick{{ID: "SL_a_0", Presence: true, Occupancy: 1, Count: 1}, {ID: "SL_b_0", Presence: true, Occupancy: 0.3}}
	})
	if to != "S2" || at > 60 {
		t.Fatalf("max-pressure kept the busy stage until %v s (to %q); maximum green is 60 s", at, to)
	}
}
