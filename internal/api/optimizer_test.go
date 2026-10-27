package api

import (
	"bytes"
	"math"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"traffic-studio/internal/config"
	"traffic-studio/internal/model"
	"traffic-studio/internal/session"
	"traffic-studio/internal/signal"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/testenv"
)

// TestOptimizer sweeps two cycle lengths for every signal, ranks the
// variants and applies the best one to the draft (UI-20).
func TestOptimizer(t *testing.T) {
	e := testenv.Import(t)
	ctx := context.Background()
	sessions := session.NewManager(e.Store, e.Layout, e.Tools, stream.NewHub(), e.Log)
	t.Cleanup(func() { sessions.Shutdown(context.Background()) })
	if err := sessions.StartBatches(ctx, 3); err != nil {
		t.Fatal(err)
	}
	svc := New(&Service{Cfg: config.Config{Scope: "default", BatchWorkers: 3}, Store: e.Store, Layout: e.Layout, Tools: e.Tools, Sessions: sessions, Log: e.Log})
	eng := Caller{UserID: "eng", Tenant: "default", Scope: "default", Permissions: map[string]bool{PermEngineer: true}}
	ok := func(op string, payload any) map[string]any {
		t.Helper()
		m, err := call(t, svc, eng, op, payload)
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		return m
	}
	v, _ := e.Store.GetVersion(ctx, e.Network.ID, 1)
	inters, _ := e.Store.ListIntersections(ctx, v.ID)
	var ids []string
	for _, in := range inters {
		if in.Controllable {
			ids = append(ids, in.ID)
		}
	}
	// No intersections given: the sweep covers every controllable one, as
	// the widget's "all controllable intersections" asks.
	b := ok("start_optimizer", map[string]any{"scenario_id": e.Network.DefaultScenario, "cycles": []float64{60, 120}, "seeds": []int64{1}})
	deadline := time.Now().Add(6 * time.Minute)
	for {
		got, _ := e.Store.GetBatch(ctx, "default", "default", b["id"].(string))
		if got.State == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("optimizer batch did not finish: %+v", got.Items)
		}
		time.Sleep(500 * time.Millisecond)
	}
	// PDF reports (RES-07) for one run and the comparison.
	batch, _ := e.Store.GetBatch(ctx, "default", "default", b["id"].(string))
	runPDF, _, err := svc.runReportPDF(ctx, eng, batch.Items[0].RunID)
	if err != nil || !bytes.HasPrefix(runPDF, []byte("%PDF")) {
		t.Fatalf("run report: %v", err)
	}
	cmpPDF, _, err := svc.comparisonReportPDF(ctx, eng, nil, batch.ID, "")
	if err != nil || !bytes.HasPrefix(cmpPDF, []byte("%PDF")) {
		t.Fatalf("comparison report: %v", err)
	}
	if dir := os.Getenv("TRAFFIC_TEST_OUT"); dir != "" {
		os.WriteFile(filepath.Join(dir, "run-report.pdf"), runPDF, 0o644)
		os.WriteFile(filepath.Join(dir, "comparison-report.pdf"), cmpPDF, 0o644)
	}
	t.Logf("reports: run %d KB, comparison %d KB", len(runPDF)>>10, len(cmpPDF)>>10)

	res := ok("optimizer_results", map[string]any{"batch_id": b["id"]})
	rows := res["rows"].([]any)
	if len(rows) != 3 {
		t.Fatalf("rows %v", rows)
	}
	means := map[string]float64{}
	for _, r := range rows {
		m := r.(map[string]any)
		means[m["variant"].(string)] = m["mean"].(float64)
		t.Logf("%-12s %-50s delay %.1f s", m["variant"], m["params"], m["mean"])
	}
	if means["C60 S+0 O+0"] == means["C120 S+0 O+0"] {
		t.Fatal("cycle length had no effect")
	}
	best := rows[0].(map[string]any)["variant"].(string)
	if best == "base" {
		best = rows[1].(map[string]any)["variant"].(string)
	}
	ap := ok("apply_optimizer", map[string]any{"batch_id": b["id"], "variant": best})
	if ap["changed"].(float64) != float64(len(ids)) {
		t.Fatalf("apply: %v", ap)
	}
	n, _ := e.Store.GetNetwork(ctx, "default", "default", e.Network.ID)
	dv, _ := e.Store.GetVersion(ctx, n.ID, n.DraftVersion)
	dints, _ := e.Store.ListIntersections(ctx, dv.ID)
	for _, in := range dints {
		if in.Controllable && in.Plans[0].Source != "optimizer" {
			t.Fatalf("%s plan not replaced: %+v", in.Name, in.Plans[0])
		}
	}
}

// TestSweepPlanHitsTheCycle checks that rescaled plans run exactly the swept
// cycle, so intersections in one sweep share it (needed for coordination).
func TestSweepPlanHitsTheCycle(t *testing.T) {
	e := testenv.Import(t)
	ctx := context.Background()
	v, _ := e.Store.GetVersion(ctx, e.Network.ID, 1)
	inters, _ := e.Store.ListIntersections(ctx, v.ID)
	timing := model.Profiles["za"].Timing
	checked := 0
	for i := range inters {
		in := &inters[i]
		if !in.Controllable || len(in.Plans) == 0 {
			continue
		}
		for _, cycle := range []float64{45, 60, 90} {
			for _, shift := range []float64{0, 7} {
				pl, err := sweepPlan(in, in.Plans[0], timing, cycle, shift, 0)
				if err != nil {
					t.Fatal(err)
				}
				cp := *in
				cp.Schedule, cp.Plans = nil, []model.Plan{pl}
				ctrl, err := signal.NewController(&cp, signal.ResolveTiming(timing, in.Timing), nil, 0)
				if err != nil {
					t.Fatal(err)
				}
				total, minTotal := 0.0, 0.0
				for k, ps := range pl.Stages {
					a, _ := ctrl.StageIndex(ps.Stage)
					b, _ := ctrl.StageIndex(pl.Stages[(k+1)%len(pl.Stages)].Stage)
					inter := ctrl.Interstage(a, b)
					minG, _, _ := ctrl.StageLimits(ps.Stage)
					total += inter + ps.GreenS
					minTotal += inter + minG
				}
				if minTotal <= cycle && math.Abs(total-cycle) >= 0.5 {
					t.Fatalf("%s: cycle %g shift %g gives a %.1f s plan: %+v", in.Name, cycle, shift, total, pl.Stages)
				}
				checked++
			}
		}
	}
	if checked == 0 {
		t.Fatal("no plans checked")
	}
}
