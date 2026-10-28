package session

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"traffic-studio/internal/kpi"
	"traffic-studio/internal/model"
	"traffic-studio/internal/testenv"
)

// TestBuiltinStrategies runs every built-in strategy and SUMO's own logic
// as batch variants with emissions enabled, and checks each completes
// without falling back and changes the traffic compared with fixed time.
// The SCOOT-style strategy, which coordinates with its neighbours, runs
// twice: the same seed must give the same result.
func TestBuiltinStrategies(t *testing.T) {
	e := testenv.Import(t)
	m, _ := manager(t, e)
	ctx := context.Background()
	if err := m.StartBatches(ctx, 4); err != nil {
		t.Fatal(err)
	}
	sc, _ := e.Store.GetScenario(ctx, "default", "default", e.Network.DefaultScenario)
	names := []string{"fixed_time", "actuated", "max_pressure", "ds_split", "cyclic_optimizer", "sumo_actuated", "sumo_delay_based"}
	sc.Variants = nil
	for _, n := range names {
		sc.Variants = append(sc.Variants, model.Variant{Name: n, Control: model.ControlSettings{Default: n}})
	}
	sc.Sim.Emissions = true
	if err := e.Store.UpdateScenario(ctx, sc, sc.Revision); err != nil {
		t.Fatal(err)
	}
	b := &model.Batch{Tenant: "default", Scope: "default", NetworkID: e.Network.ID, ScenarioID: sc.ID, Name: "strategies", CreatedBy: "tester"}
	for _, n := range names {
		b.Items = append(b.Items, model.BatchItem{Variant: n, Seed: 1})
	}
	b.Items = append(b.Items, model.BatchItem{Variant: "cyclic_optimizer", Seed: 1})
	if err := m.QueueBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Minute)
	var got *model.Batch
	for {
		got, _ = e.Store.GetBatch(ctx, "default", "default", b.ID)
		if got.State == BatchCompleted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("batch did not finish: %+v", got.Items)
		}
		time.Sleep(500 * time.Millisecond)
	}
	results := map[string]*model.RunSummary{}
	for _, it := range got.Items {
		r, _ := e.Store.GetRun(ctx, "default", "default", it.RunID)
		if it.State != model.RunCompleted {
			t.Fatalf("%s: %s %s", it.Variant, it.State, it.Error)
		}
		events, _ := e.Store.ListRunEvents(ctx, r.ID, 0)
		for _, ev := range events {
			if ev.Kind == "adapter_fallback" || ev.Kind == "adapter_error" {
				t.Fatalf("%s: %s", it.Variant, ev.Message)
			}
		}
		if prev := results[it.Variant]; prev != nil {
			if prev.Trips != r.Summary.Trips || prev.MeanDelayS != r.Summary.MeanDelayS {
				t.Errorf("%s is not reproducible: %d trips, %.2f s delay, then %d trips, %.2f s", it.Variant, prev.Trips, prev.MeanDelayS, r.Summary.Trips, r.Summary.MeanDelayS)
			}
			continue
		}
		results[it.Variant] = r.Summary
		t.Logf("%-17s trips %4d  delay %5.1f s  travel %5.1f s  teleports %3d  CO2 %6.1f kg  fuel %5.1f l",
			it.Variant, r.Summary.Trips, r.Summary.MeanDelayS, r.Summary.MeanTravelTimeS, r.Summary.Teleports, r.Summary.CO2Kg, r.Summary.FuelL)
		if r.Summary.CO2Kg <= 0 || r.Summary.FuelL <= 0 {
			t.Errorf("%s: no emissions", it.Variant)
		}
		if it.Variant == "fixed_time" {
			f, _ := os.Open(filepath.Join(m.runDir(r), "results.json.gz"))
			gz, _ := gzip.NewReader(f)
			var res kpi.Results
			json.NewDecoder(gz).Decode(&res)
			f.Close()
			arr, pcd := 0, 0
			for _, a := range res.Totals.Approaches {
				arr += a.Arrivals
			}
			for _, c := range res.PCD {
				pcd += len(c)
			}
			if arr == 0 || pcd == 0 {
				t.Errorf("no coordination measures: %d arrivals, %d cycles", arr, pcd)
			}
		}
	}
	base := results["fixed_time"]
	for _, n := range names[1:] {
		r := results[n]
		if r.Trips == base.Trips && r.MeanTravelTimeS == base.MeanTravelTimeS {
			t.Errorf("%s gave exactly the fixed-time result; it does not seem to control anything", n)
		}
		if r.Trips < base.Trips/2 {
			t.Errorf("%s: only %d trips against %d with fixed time", n, r.Trips, base.Trips)
		}
	}
}
