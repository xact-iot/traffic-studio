package field_test

import (
	"compress/gzip"
	"os"
	"testing"

	"traffic-studio/internal/field"
	"traffic-studio/internal/field/fieldtest"
	"traffic-studio/internal/model"
	"traffic-studio/internal/signal"
	"traffic-studio/internal/sumonet"
)

var timing = signal.Timing{AmberS: 4, AllRedS: 1, MinGreenS: 5}

func intersections(t testing.TB) []model.Intersection {
	t.Helper()
	f, err := os.Open("../../testdata/networks/rondebosch/network.net.xml.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, _ := gzip.NewReader(f)
	net, err := sumonet.Read(gz)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Intersection
	for _, id := range net.TLOrder {
		in, err := signal.Convert(net, id)
		if err != nil || len(in.Stages) < 2 {
			continue
		}
		in.ID = "int-" + id
		in.Controllable = true
		in.Detectors = []model.Detector{{ID: "det-" + id, Type: "e1"}}
		out = append(out, in)
	}
	if len(out) < 3 {
		t.Fatalf("fixture has %d usable intersections", len(out))
	}
	return out[:4]
}

// simHarness builds the simulation adapter over virtual controllers, with a
// synthetic detector that counts one vehicle every 2 s.
func simHarness(t testing.TB) (*field.Sim, func(float64)) {
	inters := intersections(t)
	ctrls := map[string]*signal.Controller{}
	for i := range inters {
		c, err := signal.NewController(&inters[i], timing, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ctrls[inters[i].TLID] = c
	}
	now := 0.0
	det := func() []field.DetectorReading {
		var out []field.DetectorReading
		for _, in := range inters {
			out = append(out, field.DetectorReading{ID: in.Detectors[0].ID, Site: in.ID, Count: int(now / 2), Occupancy: 20, SpeedMS: 8})
		}
		return out
	}
	sim := field.NewSim(inters, ctrls, func() float64 { return now }, det)
	advance := func(t float64) {
		now = t
		for _, c := range ctrls {
			c.Advance(t)
		}
	}
	return sim, advance
}

func TestConformanceSim(t *testing.T) {
	fieldtest.Run(t, func(t *testing.T) fieldtest.Harness {
		sim, adv := simHarness(t)
		return fieldtest.Harness{Adapter: sim, Advance: adv}
	})
}

func TestConformanceUG405(t *testing.T) {
	fieldtest.Run(t, func(t *testing.T) fieldtest.Harness {
		u, err := field.NewUG405(intersections(t), timing, 0)
		if err != nil {
			t.Fatal(err)
		}
		return fieldtest.Harness{Adapter: u, Advance: u.Advance}
	})
}

func TestConformanceSupervisedAndFaultFree(t *testing.T) {
	fieldtest.Run(t, func(t *testing.T) fieldtest.Harness {
		sim, adv := simHarness(t)
		return fieldtest.Harness{Adapter: field.NewSupervisor(field.NewFaulty(sim, nil, 1)), Advance: adv}
	})
}

func TestDetectorFaults(t *testing.T) {
	sim, adv := simHarness(t)
	ids := sim.Sites()
	d0, d1, d2, d3 := "det-"+ids[0].ID[4:], "det-"+ids[1].ID[4:], "det-"+ids[2].ID[4:], "det-"+ids[3].ID[4:]
	f := field.NewFaulty(sim, []field.Fault{
		{Kind: field.FaultStuckOn, Target: d0, FromS: 100, ToS: 200},
		{Kind: field.FaultBias, Target: d1, FromS: 0, Value: 0.5},
		{Kind: field.FaultIntermittent, Target: d2, FromS: 0, Value: 0.5},
		{Kind: field.FaultCommsLoss, Target: ids[3].ID, FromS: 50, ToS: 60},
	}, 3)
	byID := func(s field.Snapshot) map[string]field.DetectorReading {
		m := map[string]field.DetectorReading{}
		for _, d := range s.Detectors {
			m[d.ID] = d
		}
		return m
	}
	present, missing := 0, 0
	var at150, at300 field.DetectorReading
	for tm := 1.0; tm <= 300; tm++ {
		adv(tm)
		snap := f.Snapshot()
		m := byID(snap)
		if _, ok := m[d2]; ok {
			present++
		} else {
			missing++
		}
		if tm == 150 {
			at150 = m[d0]
			if !at150.Present || at150.Occupancy != 100 {
				t.Fatalf("stuck-on detector should report presence: %+v", at150)
			}
		}
		if tm == 55 {
			if _, ok := m[d3]; ok {
				t.Fatal("detectors of an unreachable site must not report")
			}
			for _, s := range snap.Signals {
				if s.Site == ids[3].ID && s.Comms {
					t.Fatal("site under comms loss must report comms false")
				}
			}
			if r := f.Command(field.Command{Site: ids[3].ID, Action: field.Release}); r.Reason != "comms_loss" {
				t.Fatalf("commands to an unreachable site must fail: %+v", r)
			}
		}
		if tm == 65 {
			for _, s := range snap.Signals {
				if s.Site == ids[3].ID && !s.Comms {
					t.Fatal("site must recover after the comms loss ends")
				}
			}
			if r := f.Command(field.Command{Site: ids[3].ID, Action: field.Release}); r.Status == "rejected" {
				t.Fatalf("commands must work again after recovery: %+v", r)
			}
			if _, ok := m[d3]; !ok {
				t.Fatal("detectors must report again after recovery")
			}
		}
		if tm == 300 {
			at300 = m[d0]
			// Bias 0.5 halves the true 150 counts.
			if c := m[d1].Count; c < 70 || c > 80 {
				t.Fatalf("bias 0.5 count %d, want about 75", c)
			}
		}
	}
	// Stuck-on lost the 50 counts during [100, 200); counting resumed after.
	if at300.Count != 150-50 {
		t.Fatalf("stuck-on count after recovery %d, want 100", at300.Count)
	}
	if missing < 100 || present < 100 {
		t.Fatalf("intermittent detector should drop about half: present %d missing %d", present, missing)
	}
}

func TestSupervisorRules(t *testing.T) {
	sim, adv := simHarness(t)
	sup := field.NewSupervisor(sim)
	site := sim.Sites()[0]
	adv(10)
	sup.Snapshot()
	if r := sup.CommandFrom("strategy", field.Command{Site: site.ID, Action: field.GotoStage, Stage: "S9"}); r.Reason != "unknown_stage" {
		t.Fatalf("unknown stage: %+v", r)
	}
	if r := sup.CommandFrom("strategy", field.Command{Site: site.ID, Action: field.Hold}); r.Status != "accepted" {
		t.Fatalf("hold: %+v", r)
	}
	if r := sup.CommandFrom("strategy", field.Command{Site: site.ID, Action: field.Hold}); r.Reason != "rate_limited" {
		t.Fatalf("second command within a second must be rate limited: %+v", r)
	}
	if sup.Controlled()[site.ID] != "strategy" {
		t.Fatal("control not recorded")
	}
	// The strategy goes silent: the watchdog returns the site to its plan.
	for tm := 11.0; tm < 30; tm++ {
		adv(tm)
		sup.Snapshot()
	}
	if len(sup.Controlled()) != 0 || sup.Refusals()["strategy_timeout"] != 1 {
		t.Fatalf("watchdog: %v %v", sup.Controlled(), sup.Refusals())
	}
	if m := sim.Controller(site.ID).Mode(); m != signal.ModeFallback {
		t.Fatalf("mode after strategy timeout %s, want fallback", m)
	}
	if n := len(sup.Audit()); n != 4 {
		t.Fatalf("audit should hold 3 commands and the watchdog action, has %d", n)
	}
}
