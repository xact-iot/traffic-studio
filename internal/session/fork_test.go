package session

import (
	"context"
	"testing"

	"traffic-studio/internal/model"
	"traffic-studio/internal/testenv"
)

// TestSaveStateAndFork saves the state mid-run, then forks twice: with the
// same control the fork reproduces the original; with a lane closure it
// diverges (SIM-08).
func TestSaveStateAndFork(t *testing.T) {
	e := testenv.Import(t)
	m, _ := manager(t, e)
	ctx := context.Background()
	run, err := m.Start(ctx, "default", "default", e.Network.DefaultScenario, "tester", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	m.Control(ctx, "default", "default", run.ID, "pause", 0, "tester")
	st0, _ := m.Status("default", "default", run.ID)
	jumpTo := float64(st0.MeasureS) + 600
	if _, err := m.Control(ctx, "default", "default", run.ID, "jump", jumpTo, "tester"); err != nil {
		t.Fatal(err)
	}
	saved, err := m.SaveState(ctx, "default", "default", run.ID, "tester")
	if err != nil {
		t.Fatal(err)
	}
	m.Control(ctx, "default", "default", run.ID, "resume", 0, "tester")
	orig := waitState(t, e, run.ID, model.RunCompleted, model.RunFailed)
	if orig.State != model.RunCompleted || len(orig.States) != 1 {
		t.Fatalf("original: %s %v", orig.State, orig.States)
	}
	fork := func(extra []model.Incident) *model.Run {
		t.Helper()
		r, err := m.Start(ctx, "default", "default", e.Network.DefaultScenario, "tester", StartOptions{
			Fork: &model.ForkRef{RunID: run.ID, StateID: saved.ID, SimTime: saved.SimTime}, StateFile: m.StatePath(orig, saved), Incidents: extra})
		if err != nil {
			t.Fatal(err)
		}
		done := waitState(t, e, r.ID, model.RunCompleted, model.RunFailed)
		if done.State != model.RunCompleted {
			t.Fatalf("fork: %s %s", done.State, done.Error)
		}
		return done
	}
	same := fork(nil)
	again := fork(nil)
	v, _ := e.Store.GetVersion(ctx, e.Network.ID, 1)
	inters, _ := e.Store.ListIntersections(ctx, v.ID)
	lane := inters[0].Links[0].FromLane
	changed := fork([]model.Incident{{Type: model.IncLaneClosure, Lanes: []string{lane}, StartS: 600, DurationS: 1200}})
	a, b, c := again.Summary, same.Summary, changed.Summary
	t.Logf("fork %d trips, delay %.1f s; again %d, %.1f s; with closure %d, %.1f s", b.Trips, b.MeanDelayS, a.Trips, a.MeanDelayS, c.Trips, c.MeanDelayS)
	if same.ForkOf == nil || same.ForkOf.RunID != run.ID {
		t.Fatal("fork not recorded")
	}
	if a.Trips != b.Trips || a.MeanDelayS != b.MeanDelayS {
		t.Fatalf("two identical forks differ: %+v vs %+v", a, b)
	}
	if b.MeasureFromS < int(saved.SimTime) {
		t.Fatalf("fork measures from %d, before the fork at %.0f", b.MeasureFromS, saved.SimTime)
	}
	if b.Trips == c.Trips && b.MeanDelayS == c.MeanDelayS {
		t.Fatal("the lane closure had no effect")
	}
}
