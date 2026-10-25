package session

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"traffic-studio/internal/control"
	"traffic-studio/internal/kpi"
	"traffic-studio/internal/model"
	"traffic-studio/internal/testenv"
	"traffic-studio/sdk/go/cap"
)

// passive is a strategy that never commands anything.
type passive struct{}

func (passive) Start(context.Context, *cap.Describe) error { return nil }
func (passive) Tick(context.Context, *cap.Tick) ([]cap.Command, error) {
	return nil, nil
}
func (passive) End(context.Context, *cap.End) {}

// TestBatch runs two variants over two seeds. A strategy that never acts
// leaves the fixed-time plans in charge, so with common random numbers
// each seed gives identical results for both variants, and different
// seeds give different results.
func TestBatch(t *testing.T) {
	control.Builtins["test_passive"] = func() control.Strategy { return passive{} }
	defer delete(control.Builtins, "test_passive")
	e := testenv.Import(t)
	m, _ := manager(t, e)
	ctx := context.Background()
	if err := m.StartBatches(ctx, 2); err != nil {
		t.Fatal(err)
	}
	sc, _ := e.Store.GetScenario(ctx, "default", "default", e.Network.DefaultScenario)
	sc.Variants = []model.Variant{{Name: "fixed", Control: model.ControlSettings{Default: "fixed_time"}}, {Name: "passive", Control: model.ControlSettings{Default: "test_passive"}}}
	if err := e.Store.UpdateScenario(ctx, sc, sc.Revision); err != nil {
		t.Fatal(err)
	}
	b := &model.Batch{Tenant: "default", Scope: "default", NetworkID: e.Network.ID, ScenarioID: sc.ID, Name: "compare", CreatedBy: "tester"}
	for _, v := range []string{"fixed", "passive"} {
		for _, seed := range []int64{1, 2} {
			b.Items = append(b.Items, model.BatchItem{Variant: v, Seed: seed})
		}
	}
	if err := m.QueueBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	// While it runs, an interactive session can still start (separate pool).
	time.Sleep(2 * time.Second)
	got, _ := e.Store.GetBatch(ctx, "default", "default", b.ID)
	m.BatchView(got)
	running := 0
	for _, it := range got.Items {
		if it.State == model.RunRunning {
			running++
		}
	}
	if running != 2 {
		t.Fatalf("expected 2 runs in parallel, got %d: %+v", running, got.Items)
	}
	deadline := time.Now().Add(5 * time.Minute)
	for {
		got, _ = e.Store.GetBatch(ctx, "default", "default", b.ID)
		if got.State == BatchCompleted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("batch did not finish: %+v", got)
		}
		time.Sleep(200 * time.Millisecond)
	}
	results := map[string]*model.RunSummary{}
	for _, it := range got.Items {
		if it.State != model.RunCompleted {
			t.Fatalf("item %+v", it)
		}
		r, _ := e.Store.GetRun(ctx, "default", "default", it.RunID)
		if r.Mode != "batch" || r.Variant != it.Variant || r.Seed != it.Seed {
			t.Fatalf("run %+v does not match item %+v", r, it)
		}
		results[it.Variant+string(rune('0'+it.Seed))] = r.Summary
	}
	// Measures were recorded (KPI-02..05).
	r0, _ := e.Store.GetRun(ctx, "default", "default", got.Items[0].RunID)
	f, err := os.Open(filepath.Join(m.runDir(r0), "results.json.gz"))
	if err != nil {
		t.Fatal(err)
	}
	gz, _ := gzip.NewReader(f)
	var res kpi.Results
	if err := json.NewDecoder(gz).Decode(&res); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if len(res.Network) < 70 || len(res.Totals.Intersections) == 0 || res.Trips == nil || res.Trips.All.N != r0.Summary.Trips {
		t.Fatalf("results: %d intervals, %d intersections, trips %+v (summary %d)", len(res.Network), len(res.Totals.Intersections), res.Trips, r0.Summary.Trips)
	}
	served := 0
	for id, it := range res.Totals.Intersections {
		served += it.Throughput
		if it.LOS == "" || it.DelayS < 0 || it.DelayS > 600 {
			t.Fatalf("intersection %s: %+v", id, it)
		}
	}
	if served < r0.Summary.Trips/2 {
		t.Fatalf("intersections served %d vehicles for %d trips", served, r0.Summary.Trips)
	}
	t.Logf("results: %d intersections, %d approaches, %d links, trips p95 %.0f s", len(res.Totals.Intersections), len(res.Totals.Approaches), len(res.Totals.Links), res.Trips.All.P95Travel)

	if a, b := results["fixed1"], results["passive1"]; a.Trips != b.Trips || a.MeanTravelTimeS != b.MeanTravelTimeS {
		t.Fatalf("same seed, equivalent control: results differ\n%+v\n%+v", a, b)
	}
	if a, b := results["fixed1"], results["fixed2"]; a.Trips == b.Trips && a.MeanTravelTimeS == b.MeanTravelTimeS {
		t.Fatal("different seeds should give different results")
	}

	// Cancel: queued items are cancelled and running ones stopped.
	b2 := &model.Batch{Tenant: "default", Scope: "default", NetworkID: e.Network.ID, ScenarioID: sc.ID, Name: "cancel me", CreatedBy: "tester",
		Items: []model.BatchItem{{Seed: 5}, {Seed: 6}, {Seed: 7}}}
	m.QueueBatch(ctx, b2)
	time.Sleep(1500 * time.Millisecond)
	if _, err := m.CancelBatch(ctx, "default", "default", b2.ID, "tester"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(time.Minute)
	for {
		got, _ = e.Store.GetBatch(ctx, "default", "default", b2.ID)
		busy := false
		for _, it := range got.Items {
			if it.State == model.RunRunning || it.State == BatchQueued {
				busy = true
			}
		}
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cancel did not finish: %+v", got.Items)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got.State != BatchCancelled || got.Items[2].State != BatchCancelled {
		t.Fatalf("cancelled batch: %s %+v", got.State, got.Items)
	}
}
