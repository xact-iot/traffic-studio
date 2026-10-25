// Package fieldtest is the conformance suite every field adapter must pass
// (CTL-10). It drives an adapter only through the common interface, the way
// a control strategy would, so a new adapter (for example a real UG405
// outstation behind SNMP) is checked against the same expectations as the
// simulation.
package fieldtest

import (
	"testing"

	"traffic-studio/internal/field"
)

// Harness is an adapter under test and a way to move its clock. For a real
// controller, Advance would wait.
type Harness struct {
	Adapter field.Adapter
	Advance func(t float64)
	Start   float64
}

// Run runs every conformance check; newHarness must return a fresh adapter.
func Run(t *testing.T, newHarness func(t *testing.T) Harness) {
	t.Run("sites", func(t *testing.T) { sites(t, newHarness(t)) })
	t.Run("snapshot", func(t *testing.T) { snapshot(t, newHarness(t)) })
	t.Run("refusals", func(t *testing.T) { refusals(t, newHarness(t)) })
	t.Run("stage_control", func(t *testing.T) { stageControl(t, newHarness(t)) })
	t.Run("control_lapse", func(t *testing.T) { lapse(t, newHarness(t)) })
	t.Run("detectors", func(t *testing.T) { detectors(t, newHarness(t)) })
}

func sites(t *testing.T, h Harness) {
	list := h.Adapter.Sites()
	if len(list) == 0 {
		t.Fatal("adapter reports no sites")
	}
	seen := map[string]bool{}
	for _, s := range list {
		if s.ID == "" || seen[s.ID] {
			t.Fatalf("site ID empty or repeated: %q", s.ID)
		}
		seen[s.ID] = true
		if len(s.Stages) < 2 {
			t.Errorf("site %s has %d stages; at least 2 are needed", s.ID, len(s.Stages))
		}
		if s.Capabilities.Aspects && len(s.Stages) == 0 {
			t.Errorf("site %s: aspects without stages", s.ID)
		}
		if s.Capabilities.Hold && !s.Capabilities.StageControl {
			t.Errorf("site %s: hold without stage control", s.ID)
		}
	}
}

func snapshot(t *testing.T, h Harness) {
	sites := index(h.Adapter.Sites())
	prev := -1e18
	for i := 0; i < 20; i++ {
		h.Advance(h.Start + float64(i))
		snap := h.Adapter.Snapshot()
		if snap.Time < prev {
			t.Fatalf("snapshot time went back: %g after %g", snap.Time, prev)
		}
		prev = snap.Time
		got := map[string]bool{}
		for _, s := range snap.Signals {
			site, ok := sites[s.Site]
			if !ok || got[s.Site] {
				t.Fatalf("snapshot site %q unknown or repeated", s.Site)
			}
			got[s.Site] = true
			if !contains(site.Stages, s.Stage) {
				t.Fatalf("site %s reports unknown stage %q", s.Site, s.Stage)
			}
			if s.InTransition && s.NextStage != "" && !contains(site.Stages, s.NextStage) {
				t.Fatalf("site %s reports unknown next stage %q", s.Site, s.NextStage)
			}
		}
		if len(got) != len(sites) {
			t.Fatalf("snapshot has %d of %d sites", len(got), len(sites))
		}
	}
}

func refusals(t *testing.T, h Harness) {
	site := h.Adapter.Sites()[0]
	if r := h.Adapter.Command(field.Command{Site: "no-such-site", Action: field.Release}); r.Status != "rejected" {
		t.Errorf("unknown site accepted: %+v", r)
	}
	if site.Capabilities.StageControl {
		if r := h.Adapter.Command(field.Command{Site: site.ID, Action: field.GotoStage, Stage: "no-such-stage"}); r.Status != "rejected" {
			t.Errorf("unknown stage accepted: %+v", r)
		}
	}
	if r := h.Adapter.Command(field.Command{Site: site.ID, Action: "explode"}); r.Status != "rejected" {
		t.Errorf("unknown action accepted: %+v", r)
	}
	caps := site.Capabilities
	for action, ok := range map[string]bool{field.Hold: caps.Hold, field.Extend: caps.Extend, field.SetPlan: caps.PlanSelect, field.GotoStage: caps.StageControl} {
		if ok {
			continue
		}
		cmd := field.Command{Site: site.ID, Action: action, Stage: site.Stages[0], Seconds: 5}
		if len(site.Plans) > 0 {
			cmd.Plan = site.Plans[0]
		}
		if r := h.Adapter.Command(cmd); r.Status != "rejected" {
			t.Errorf("%s is not a declared capability but was %s", action, r.Status)
		}
	}
	for _, r := range []field.Result{h.Adapter.Command(field.Command{Site: site.ID, Action: field.Release})} {
		if r.Status == "rejected" {
			t.Errorf("release must always be accepted: %+v", r)
		}
	}
}

// drive repeats cmd at the refresh interval (or every 2 s) until done
// returns true or limit seconds pass; it returns the time taken.
func drive(h Harness, from float64, cmd field.Command, refresh, limit float64, done func(field.SignalState) bool) (float64, bool) {
	every := 2.0
	if refresh > 0 && refresh/2 < every {
		every = refresh / 2
	}
	next := from
	for tm := from; tm <= from+limit; tm += 0.5 {
		if cmd.Action != "" && tm >= next {
			h.Adapter.Command(cmd)
			next = tm + every
		}
		h.Advance(tm)
		if st, ok := state(h.Adapter.Snapshot(), cmd.Site); ok && done(st) {
			return tm - from, true
		}
	}
	return limit, false
}

func stageControl(t *testing.T, h Harness) {
	tm := h.Start
	for _, site := range h.Adapter.Sites() {
		if !site.Capabilities.StageControl {
			continue
		}
		caps := site.Capabilities
		cur, _ := state(h.Adapter.Snapshot(), site.ID)
		target := site.Stages[0]
		if target == cur.Stage {
			target = site.Stages[1]
		}
		// Any controller reaches a requested stage within its max green
		// (120 s default) plus intergreens and latency.
		cmd := field.Command{Site: site.ID, Action: field.GotoStage, Stage: target}
		took, ok := drive(h, tm, cmd, caps.CommandRefreshS, 200, func(s field.SignalState) bool {
			return s.Stage == target && !s.InTransition
		})
		if !ok {
			t.Fatalf("site %s never reached requested stage %s", site.ID, target)
		}
		tm += took + 0.5
		st, _ := state(h.Adapter.Snapshot(), site.ID)
		if st.Mode != "remote" {
			t.Errorf("site %s mode %q under stage control, want remote", site.ID, st.Mode)
		}
		// Kept in the stage while the command is repeated (up to max green).
		_, left := drive(h, tm, cmd, caps.CommandRefreshS, 30, func(s field.SignalState) bool { return s.Stage != target })
		if left {
			t.Errorf("site %s left %s while it was still requested", site.ID, target)
		}
		tm += 30.5
		h.Adapter.Command(field.Command{Site: site.ID, Action: field.Release})
		took, ok = drive(h, tm, field.Command{Site: site.ID}, 0, caps.LatencyS+5, func(s field.SignalState) bool {
			return s.Mode == "normal" || s.Mode == "fallback"
		})
		if !ok {
			t.Fatalf("site %s did not return to local control after release", site.ID)
		}
		tm += took + 0.5
	}
}

func lapse(t *testing.T, h Harness) {
	site := h.Adapter.Sites()[0]
	caps := site.Capabilities
	if !caps.StageControl || caps.CommandRefreshS <= 0 {
		t.Skip("adapter holds control without refresh")
	}
	st, _ := state(h.Adapter.Snapshot(), site.ID)
	h.Adapter.Command(field.Command{Site: site.ID, Action: field.GotoStage, Stage: st.Stage})
	took, ok := drive(h, h.Start, field.Command{Site: site.ID}, 0, caps.LatencyS+5, func(s field.SignalState) bool { return s.Mode == "remote" })
	if !ok {
		t.Fatal("a single command did not take control")
	}
	from := h.Start + took + 0.5
	took, ok = drive(h, from, field.Command{Site: site.ID}, 0, caps.CommandRefreshS+5, func(s field.SignalState) bool {
		return s.Mode == "fallback" || s.Mode == "normal"
	})
	if took < caps.CommandRefreshS-caps.LatencyS-1 || !ok {
		t.Fatalf("control must lapse after %.0f s without refresh (took %.1f s, lapsed %v)", caps.CommandRefreshS, took, ok)
	}
}

func detectors(t *testing.T, h Harness) {
	all := map[string]string{}
	for _, s := range h.Adapter.Sites() {
		for _, d := range s.Detectors {
			all[d] = s.ID
		}
	}
	last := map[string]int{}
	for i := 0; i < 60; i++ {
		h.Advance(h.Start + float64(i))
		for _, d := range h.Adapter.Snapshot().Detectors {
			site, ok := all[d.ID]
			if !ok || site != d.Site {
				t.Fatalf("detector %s (site %s) not declared by its site", d.ID, d.Site)
			}
			if d.Count < last[d.ID] {
				t.Fatalf("detector %s count fell from %d to %d", d.ID, last[d.ID], d.Count)
			}
			if d.Occupancy < 0 || d.Occupancy > 100 {
				t.Fatalf("detector %s occupancy %g out of range", d.ID, d.Occupancy)
			}
			last[d.ID] = d.Count
		}
	}
}

func index(sites []field.Site) map[string]field.Site {
	m := map[string]field.Site{}
	for _, s := range sites {
		m[s.ID] = s
	}
	return m
}

func state(snap field.Snapshot, site string) (field.SignalState, bool) {
	for _, s := range snap.Signals {
		if s.Site == site {
			return s, true
		}
	}
	return field.SignalState{}, false
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
