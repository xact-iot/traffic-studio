package api

import (
	"context"
	"encoding/json"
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
// mismatched runs are flagged (RES-04).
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
	if len(got.Warnings) != 1 {
		t.Fatalf("warnings %v", got.Warnings)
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
