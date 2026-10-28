package session

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"traffic-studio/internal/field"
	"traffic-studio/internal/geo"
	"traffic-studio/internal/model"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/sumotools"
	"traffic-studio/internal/testenv"
)

type fakePublisher struct {
	mu      sync.Mutex
	devices map[string]map[string]map[string]any
}

func (f *fakePublisher) PublishDevice(_ context.Context, path, name string, groups map[string]map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.devices == nil {
		f.devices = map[string]map[string]map[string]any{}
	}
	f.devices[path+"."+name] = groups
	return nil
}

func manager(t *testing.T, e *testenv.Env) (*Manager, *fakePublisher) {
	hub := stream.NewHub()
	m := NewManager(e.Store, e.Layout, e.Tools, hub, e.Log)
	pub := &fakePublisher{}
	m.Publisher = pub
	m.Version = "test"
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		m.Shutdown(ctx)
	})
	return m, pub
}

func waitState(t *testing.T, e *testenv.Env, runID string, want ...string) *model.Run {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		r, err := e.Store.GetRun(context.Background(), "default", "default", runID)
		if err == nil {
			for _, w := range want {
				if r.State == w {
					return r
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	r, _ := e.Store.GetRun(context.Background(), "default", "default", runID)
	t.Fatalf("run did not reach %v (state %s, error %q)", want, r.State, r.Error)
	return nil
}

// TestSessionLifecycle covers start, frames, controls, RTDB publishing,
// completion with a summary, and reproducibility with the same seed.
func TestSessionLifecycle(t *testing.T) {
	e := testenv.Import(t)
	m, pub := manager(t, e)
	ctx := context.Background()
	run, err := m.Start(ctx, "default", "default", e.Network.DefaultScenario, "tester", StartOptions{Speed: 0})
	if err != nil {
		t.Fatal(err)
	}
	// Frames arrive with vehicles inside the network and signals for every intersection.
	v, _ := e.Store.GetVersion(ctx, e.Network.ID, 1)
	inters, _ := e.Store.ListIntersections(ctx, v.ID)
	bbox := v.BBox.Expand(0.1)
	deadline := time.Now().Add(60 * time.Second)
	for {
		f := m.Hub.Latest(run.ID)
		if f != nil && len(f.Vehicles) > 20 {
			for _, veh := range f.Vehicles {
				if !bbox.Contains(geo.LonLat{Lon: veh.Lon, Lat: veh.Lat}) {
					t.Fatalf("vehicle outside network: %+v", veh)
				}
				if id, _ := f.Names.Get(veh.Key); id == "" {
					t.Fatal("vehicle key without name")
				}
			}
			if len(f.Signals) != len(inters) {
				t.Fatalf("signals for %d of %d intersections", len(f.Signals), len(inters))
			}
			for tl, sg := range f.Signals {
				if sg.State == "" || (sg.Mode == "normal" && sg.Stage == "") {
					t.Fatalf("signal %s: %+v", tl, sg)
				}
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no frame with vehicles; status %+v", m.Hub.Latest(run.ID))
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Pause, step one control interval, change speed, resume.
	st, err := m.Control(ctx, "default", "default", run.ID, "pause", 0, "tester")
	if err != nil || st.State != model.RunPaused {
		t.Fatalf("pause: %+v %v", st, err)
	}
	before := st.SimTime
	st, err = m.Control(ctx, "default", "default", run.ID, "step", 0, "tester")
	if err != nil || st.SimTime-before < 0.99 || st.SimTime-before > 1.01 {
		t.Fatalf("step advanced %.2f s: %v", st.SimTime-before, err)
	}
	// Manual control of one intersection (CTL-08): stage commands go through
	// the controller's safety rules; strategies are refused while a user
	// holds it.
	var ctl *model.Intersection
	for i := range inters {
		if inters[i].Controllable && len(inters[i].Stages) > 1 {
			ctl = &inters[i]
			break
		}
	}
	target := ctl.Stages[len(ctl.Stages)-1].ID
	r, err := m.Signal(ctx, "default", "default", run.ID, "tester", true, field.Command{Site: ctl.ID, Action: field.GotoStage, Stage: target})
	if err != nil || r.Status == "rejected" {
		t.Fatalf("manual command: %+v %v", r, err)
	}
	if r, _ := m.Signal(ctx, "default", "default", run.ID, "strategy", false, field.Command{Site: ctl.ID, Action: field.Release}); r.Reason != "manual_control" {
		t.Fatalf("a strategy must not release manual control: %+v", r)
	}
	for i := 0; i < 130 && m.Hub.Latest(run.ID).Signals[ctl.TLID].Stage != target; i++ {
		m.Control(ctx, "default", "default", run.ID, "step", 0, "tester")
	}
	if sg := m.Hub.Latest(run.ID).Signals[ctl.TLID]; sg.Stage != target || sg.Mode != "manual" {
		t.Fatalf("manual stage not reached: %+v", sg)
	}
	if r, _ := m.Signal(ctx, "default", "default", run.ID, "tester", true, field.Command{Site: ctl.ID, Action: field.Release}); r.Status != "accepted" {
		t.Fatalf("release: %+v", r)
	}
	// Step N seconds and jump to a time (SIM-03).
	before = m.Hub.Latest(run.ID).Status.SimTime
	if st, err := m.Control(ctx, "default", "default", run.ID, "step", 10, "tester"); err != nil || st.SimTime-before < 9.99 || st.SimTime-before > 10.01 {
		t.Fatalf("step 10 s advanced %.2f: %v", st.SimTime-before, err)
	}
	// A jump answers at once (a long one outlasts the request) and pauses
	// when it gets there.
	if _, err := m.Control(ctx, "default", "default", run.ID, "jump", before+300, "tester"); err != nil {
		t.Fatalf("jump: %v", err)
	}
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if st, _ := m.Status("default", "default", run.ID); st.SimTime >= before+300-0.01 && st.State == model.RunPaused {
			break
		}
		if time.Now().After(deadline) {
			st, _ := m.Status("default", "default", run.ID)
			t.Fatalf("jump did not arrive: %+v", st)
		}
	}
	if _, err := m.Control(ctx, "default", "default", run.ID, "speed", 0, "tester"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Control(ctx, "default", "default", run.ID, "resume", 0, "tester"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Control(ctx, "other", "default", run.ID, "pause", 0, "intruder"); err != ErrNotActive {
		t.Fatalf("another tenant must not control the run: %v", err)
	}
	done := waitState(t, e, run.ID, model.RunCompleted, model.RunFailed)
	if done.State != model.RunCompleted || done.Summary == nil {
		t.Fatalf("run %s: %s", done.State, done.Error)
	}
	s := done.Summary
	t.Logf("summary: trips %d, mean travel %.0fs, delay %.0fs, speed %.1f km/h, VKT %.0f, teleports %d, wall %.1fs (%.0f× real time)",
		s.Trips, s.MeanTravelTimeS, s.MeanDelayS, s.MeanSpeedKMH, s.VKT, s.Teleports, s.WallS, s.MeanRealTime)
	if s.Trips < 100 || s.MeanTravelTimeS <= 0 || s.Partial || s.Inserted == 0 {
		t.Fatalf("summary %+v", s)
	}
	pub.mu.Lock()
	status := pub.devices["TRAFFIC.RONDEBOSCH.STATUS"]
	nInter := 0
	for k := range pub.devices {
		if strings.HasPrefix(k, "TRAFFIC.RONDEBOSCH.INTERSECTIONS.") {
			nInter++
		}
	}
	pub.mu.Unlock()
	if status == nil || status["status"]["state"] != "idle" || nInter != len(inters) {
		t.Fatalf("RTDB status %v, %d intersections published", status, nInter)
	}
	events, _ := e.Store.ListRunEvents(ctx, run.ID, 0)
	kinds := map[string]bool{}
	for _, ev := range events {
		kinds[ev.Kind] = true
	}
	for _, k := range []string{"started", "paused", "resumed", "speed", "completed", "manual_control"} {
		if !kinds[k] {
			t.Errorf("missing run event %s", k)
		}
	}

	// Same scenario and seed: identical results (NFR-40).
	run2, err := m.Start(ctx, "default", "default", e.Network.DefaultScenario, "tester", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	done2 := waitState(t, e, run2.ID, model.RunCompleted, model.RunFailed)
	// The first run had manual control, so compare two untouched runs.
	run3, err := m.Start(ctx, "default", "default", e.Network.DefaultScenario, "tester", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	done3 := waitState(t, e, run3.ID, model.RunCompleted, model.RunFailed)
	a, b := *done2.Summary, *done3.Summary
	if a.Trips != b.Trips || a.MeanTravelTimeS != b.MeanTravelTimeS || a.VKT != b.VKT || a.Teleports != b.Teleports {
		t.Fatalf("same seed gave different results:\n%+v\n%+v", a, b)
	}
}

// TestSessionFailureAndRecovery kills SUMO mid-run and checks the run fails
// with a reason, then checks orphan recovery after a restart.
func TestSessionFailureAndRecovery(t *testing.T) {
	e := testenv.Import(t)
	m, _ := manager(t, e)
	ctx := context.Background()
	run, err := m.Start(ctx, "default", "default", e.Network.DefaultScenario, "tester", StartOptions{Speed: 1})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	r, _ := e.Store.GetRun(ctx, "default", "default", run.ID)
	if r.PID == 0 || !sumotools.Alive(r.PID) {
		t.Fatalf("expected a live SUMO process, pid %d", r.PID)
	}
	sumotools.KillPID(r.PID)
	failed := waitState(t, e, run.ID, model.RunFailed)
	if !strings.Contains(failed.Error, "SUMO") {
		t.Fatalf("failure reason should mention SUMO: %q", failed.Error)
	}

	// A run left "running" by a crashed service is marked interrupted.
	stale := &model.Run{Tenant: "default", Scope: "default", NetworkID: e.Network.ID, ScenarioID: e.Network.DefaultScenario, State: model.RunRunning, PID: 0}
	if err := e.Store.SaveRun(ctx, stale); err != nil {
		t.Fatal(err)
	}
	m2 := NewManager(e.Store, e.Layout, e.Tools, stream.NewHub(), e.Log)
	if err := m2.RecoverOrphans(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := e.Store.GetRun(ctx, "default", "default", stale.ID)
	if got.State != model.RunInterrupted {
		t.Fatalf("stale run state %s", got.State)
	}
	if _, err := filepath.Abs(e.Dir); err != nil {
		t.Fatal(err)
	}
}

func TestSessionLimit(t *testing.T) {
	e := testenv.Import(t)
	m, _ := manager(t, e)
	m.MaxSessions = 1
	ctx := context.Background()
	if _, err := m.Start(ctx, "default", "default", e.Network.DefaultScenario, "a", StartOptions{Speed: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(ctx, "default", "default", e.Network.DefaultScenario, "b", StartOptions{Speed: 1}); err != ErrTooMany {
		t.Fatalf("expected ErrTooMany, got %v", err)
	}
}
