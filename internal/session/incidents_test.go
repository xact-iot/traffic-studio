package session

import (
	"context"
	"strings"
	"testing"
	"time"

	"traffic-studio/internal/model"
	"traffic-studio/internal/testenv"
	"traffic-studio/internal/traci"
)

// TestIncidents applies every incident type to a running simulation and
// checks each takes effect, can be cleared or extended, and is undone.
func TestIncidents(t *testing.T) {
	e := testenv.Import(t)
	m, _ := manager(t, e)
	ctx := context.Background()
	v, _ := e.Store.GetVersion(ctx, e.Network.ID, 1)
	inters, _ := e.Store.ListIntersections(ctx, v.ID)
	var ctl *model.Intersection
	for i := range inters {
		if inters[i].Controllable && len(inters[i].Detectors) > 0 {
			ctl = &inters[i]
			break
		}
	}
	lane := ctl.Links[0].FromLane
	edge := ctl.Links[0].FromEdge
	exit := ctl.Links[len(ctl.Links)-1].ToEdge

	// A planned incident in the scenario, during warm-up.
	sc, _ := e.Store.GetScenario(ctx, "default", "default", e.Network.DefaultScenario)
	sc.Incidents = []model.Incident{{Type: model.IncSpeedLimit, Name: "Planned roadworks", StartS: -float64(sc.WarmupS) + 30, DurationS: 120, Edges: []string{edge}, SpeedMS: 5}}
	if err := e.Store.UpdateScenario(ctx, sc, sc.Revision); err != nil {
		t.Fatal(err)
	}
	run, err := m.Start(ctx, "default", "default", sc.ID, "tester", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Control(ctx, "default", "default", run.ID, "pause", 0, "tester"); err != nil {
		t.Fatal(err)
	}
	s, _ := m.get("default", "default", run.ID)
	step := func(n int) {
		for i := 0; i < n; i++ {
			m.Control(ctx, "default", "default", run.ID, "step", 0, "tester")
		}
	}
	add := func(inc model.Incident) model.Incident {
		t.Helper()
		got, err := m.Incident(ctx, "default", "default", run.ID, "add", "tester", inc)
		if err != nil {
			events, _ := e.Store.ListRunEvents(ctx, run.ID, 0)
			for _, ev := range events {
				if ev.Kind == "incident_failed" {
					t.Log(ev.Message)
				}
			}
			t.Fatalf("%s: %v", inc.Type, err)
		}
		return got
	}
	if _, err := m.Incident(ctx, "default", "default", run.ID, "add", "tester", model.Incident{Type: model.IncLaneClosure, Lanes: []string{"nope"}}); err == nil {
		t.Fatal("an unknown lane must be refused")
	}
	closure := add(model.Incident{Type: model.IncLaneClosure, Lanes: []string{lane}, DurationS: 600})
	acc := add(model.Incident{Type: model.IncAccident, Lanes: []string{lane}, PosM: 5, DurationS: 60, SpeedMS: 4})
	add(model.Incident{Type: model.IncSignalFailure, Intersection: ctl.ID, Mode: "flashing", DurationS: 30})
	add(model.Incident{Type: model.IncDetectorFault, Detector: ctl.Detectors[0].ID, Mode: "stuck_on", DurationS: 30})
	add(model.Incident{Type: model.IncCommsFailure, Intersection: ctl.ID, DurationS: 30})
	add(model.Incident{Type: model.IncWeather, Value: 0.8, HeadwayFactor: 1.3, DurationS: 30})
	add(model.Incident{Type: model.IncDemandSurge, Edges: []string{edge}, ToEdge: exit, VehPerHour: 1800, DurationS: 60})
	add(model.Incident{Type: model.IncEmergency, Edges: []string{edge, exit}})

	allowed, err := s.conn.Get(traci.DomLane, traci.LaneAllowed, lane)
	if err != nil || len(allowed.Strs) != 2 || allowed.Strs[0] != "emergency" && allowed.Strs[1] != "emergency" {
		t.Fatalf("closed lane allows %v (%v)", allowed.Strs, err)
	}
	step(3)
	f := m.Hub.Latest(run.ID)
	if sg := f.Signals[ctl.TLID]; sg.Mode != "off" || !strings.Contains(sg.State, "o") {
		t.Fatalf("flashing signal failure: %+v", sg)
	}
	active := 0
	for _, inc := range f.Incidents {
		if inc.State == "active" {
			active++
		}
		if inc.Lon == 0 || inc.Lat == 0 {
			t.Errorf("incident %s has no map position", inc.Type)
		}
	}
	if active < 8 {
		t.Fatalf("expected 8 active incidents, frame has %d: %+v", active, f.Incidents)
	}
	snap := s.sup.Snapshot()
	for _, sg := range snap.Signals {
		if sg.Site == ctl.ID && sg.Comms {
			t.Fatal("comms failure must show in the field layer")
		}
	}

	// Extend the accident, clear the closure early.
	if _, err := m.Incident(ctx, "default", "default", run.ID, "extend", "tester", model.Incident{ID: acc.ID, DurationS: 60}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Incident(ctx, "default", "default", run.ID, "clear", "tester", model.Incident{ID: closure.ID}); err != nil {
		t.Fatal(err)
	}
	if allowed, _ := s.conn.Get(traci.DomLane, traci.LaneAllowed, lane); len(allowed.Strs) < 2 {
		t.Fatalf("cleared lane should allow traffic again: %v", allowed.Strs)
	}
	step(40)
	if sg := m.Hub.Latest(run.ID).Signals[ctl.TLID]; sg.Mode == "off" {
		t.Fatal("signal failure should have ended after 30 s")
	}
	m.Control(ctx, "default", "default", run.ID, "speed", 0, "tester")
	m.Control(ctx, "default", "default", run.ID, "resume", 0, "tester")
	done := waitState(t, e, run.ID, model.RunCompleted, model.RunFailed)
	if done.State != model.RunCompleted {
		t.Fatalf("run with incidents %s: %s", done.State, done.Error)
	}
	if len(done.Incidents) != 8 {
		t.Fatalf("run should keep its 8 ad-hoc incidents, has %d", len(done.Incidents))
	}
	events, _ := e.Store.ListRunEvents(ctx, run.ID, 0)
	count := map[string]int{}
	for _, ev := range events {
		count[ev.Kind]++
		if ev.Kind == "incident_failed" {
			t.Errorf("incident failed: %s", ev.Message)
		}
	}
	if count["incident_started"] != 9 || count["incident_extended"] != 1 || count["incident_ended"] < 8 {
		t.Fatalf("incident events %v", count)
	}
	_ = time.Second
}
