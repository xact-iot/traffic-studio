package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"traffic-studio/internal/config"
	"traffic-studio/internal/ids"
	"traffic-studio/internal/model"
	"traffic-studio/internal/session"
	"traffic-studio/internal/store"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/testenv"
)

// TestCompareRuns: runs of a batch group by variant across seeds; the
// table gives means, 95% CIs, differences and significance (RES-03), and
// mismatched runs are flagged (RES-04), as are groups whose averages leave
// out teleported or unserved traffic. Emission rows are left out when no
// run recorded emissions.
func TestCompareRuns(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite:"+t.TempDir()+"/t.db")
	if err != nil {
		t.Fatal(err)
	}
	e := &testenv.Env{Store: st, Log: testenv.Logger()}
	svc := New(&Service{Cfg: config.Config{Scope: "default"}, Store: st, Sessions: session.NewManager(st, e.Layout, nil, stream.NewHub(), e.Log), Log: e.Log})
	c := Caller{UserID: "u", Tenant: "default", Scope: "default", Permissions: map[string]bool{PermView: true}}
	net, scen := ids.New(), ids.New()
	b := &model.Batch{Tenant: "default", Scope: "default", NetworkID: net, ScenarioID: scen, State: "completed"}
	manifest, _ := json.Marshal(map[string]any{"scenario": map[string]any{"start_time": "07:00", "warmup_s": 900, "duration_s": 3600}})
	add := func(variant string, seed int64, delay float64, warm int) {
		m := manifest
		if warm != 900 {
			m, _ = json.Marshal(map[string]any{"scenario": map[string]any{"start_time": "07:00", "warmup_s": warm, "duration_s": 3600}})
		}
		r := &model.Run{Tenant: "default", Scope: "default", NetworkID: net, ScenarioID: scen, ScenarioName: "AM", State: model.RunCompleted,
			Seed: seed, Variant: variant, BatchID: "b", Manifest: m, Summary: &model.RunSummary{MeanDelayS: delay, MeanTravelTimeS: 200 + delay, Trips: 1000}}
		if variant == "adaptive" {
			r.Summary.Trips, r.Summary.Teleports, r.Summary.Waiting = 900, 5, 40
		}
		st.SaveRun(ctx, r)
		b.Items = append(b.Items, model.BatchItem{Variant: variant, Seed: seed, RunID: r.ID, State: model.RunCompleted})
	}
	for i, d := range []float64{100, 102, 98, 101} {
		add("fixed", int64(i), d, 900)
	}
	for i, d := range []float64{80, 82, 79, 81} {
		add("adaptive", int64(i), d, 900)
	}
	add("other", 9, 90, 600)
	st.SaveBatch(ctx, b)
	raw, _ := json.Marshal(map[string]any{"batch_id": b.ID})
	res, err := svc.Call(ctx, c, "compare_runs", "", raw)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(res)
	var got struct {
		Groups []struct {
			Key    string
			RunIDs []string `json:"run_ids"`
		}
		Warnings []string
		Table    []struct {
			Metric string
			Groups []struct {
				Mean, CI95, Diff, P float64
				Significant         bool
				DiffPct             float64 `json:"diff_pct"`
			}
		}
	}
	json.Unmarshal(out, &got)
	if len(got.Groups) != 3 || len(got.Groups[0].RunIDs) != 4 {
		t.Fatalf("groups %+v", got.Groups)
	}
	want := []string{"different warm-up", "AM · adaptive: 5 vehicles per run were teleported", "AM · adaptive completed 10% fewer trips than AM · fixed and left 40 vehicles waiting", "Emissions were not recorded"}
	if len(got.Warnings) != len(want) {
		t.Fatalf("warnings %q", got.Warnings)
	}
	for i, w := range want {
		if !strings.Contains(got.Warnings[i], w) {
			t.Errorf("warning %d is %q, want %q", i, got.Warnings[i], w)
		}
	}
	for _, row := range got.Table {
		if row.Metric == "co2_kg" || row.Metric == "fuel_l" {
			t.Errorf("%s shown with no emissions recorded", row.Metric)
		}
	}
	for _, row := range got.Table {
		if row.Metric != "mean_delay_s" {
			continue
		}
		base, ad := row.Groups[0], row.Groups[1]
		if base.Mean != 100.25 || base.CI95 == 0 || ad.Diff != -19.75 || !ad.Significant || ad.DiffPct > -19 {
			t.Fatalf("delay row %+v", row.Groups)
		}
		return
	}
	t.Fatal("no delay row")
}

// TestDeleteBatch: a finished batch is deleted with its runs; an active one
// must be cancelled first.
func TestDeleteBatch(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite:"+t.TempDir()+"/t.db")
	if err != nil {
		t.Fatal(err)
	}
	e := &testenv.Env{Store: st, Log: testenv.Logger()}
	svc := New(&Service{Cfg: config.Config{Scope: "default"}, Store: st, Sessions: session.NewManager(st, e.Layout, nil, stream.NewHub(), e.Log), Log: e.Log})
	c := Caller{UserID: "u", Tenant: "default", Scope: "default", Permissions: map[string]bool{PermView: true, PermOperate: true, PermEngineer: true}}
	net := ids.New()
	b := &model.Batch{Tenant: "default", Scope: "default", NetworkID: net, ScenarioID: ids.New(), State: session.BatchRunning, CreatedBy: "u"}
	var runs []string
	for seed := int64(1); seed <= 2; seed++ {
		r := &model.Run{Tenant: "default", Scope: "default", NetworkID: net, ScenarioID: b.ScenarioID, State: model.RunCompleted, Seed: seed, BatchID: "b", CreatedBy: "u"}
		st.SaveRun(ctx, r)
		runs = append(runs, r.ID)
		b.Items = append(b.Items, model.BatchItem{Seed: seed, RunID: r.ID, State: model.RunCompleted})
	}
	st.SaveBatch(ctx, b)
	raw, _ := json.Marshal(map[string]any{"id": b.ID})
	if _, err := svc.Call(ctx, c, "delete_batch", "", raw); err == nil || !strings.Contains(err.Error(), "Cancel") {
		t.Fatalf("deleting a running batch: %v", err)
	}
	b.State = session.BatchCompleted
	st.SaveBatch(ctx, b)
	if _, err := svc.Call(ctx, c, "delete_batch", "", raw); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetBatch(ctx, "default", "default", b.ID); err == nil {
		t.Error("the batch is still there")
	}
	for _, id := range runs {
		if _, err := st.GetRun(ctx, "default", "default", id); err == nil {
			t.Errorf("run %s is still there", id)
		}
	}
}
