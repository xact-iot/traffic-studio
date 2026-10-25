package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"traffic-studio/internal/config"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/session"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/testenv"
)

// TestDemandEditing: run-time flows, a custom vehicle type and rerouting
// are applied in a run; regenerating demand moves the time window (DEM-06,
// 07, 09, 10, 12).
func TestDemandEditing(t *testing.T) {
	e := testenv.Import(t)
	ctx := context.Background()
	sessions := session.NewManager(e.Store, e.Layout, e.Tools, stream.NewHub(), e.Log)
	t.Cleanup(func() { sessions.Shutdown(context.Background()) })
	svc := New(&Service{Cfg: config.Config{Scope: "default"}, Store: e.Store, Layout: e.Layout, Tools: e.Tools, Sessions: sessions, Log: e.Log,
		Importer: importer.New(e.Store, e.Layout, e.Tools, osm.Downloader{}, e.Log)})
	eng := Caller{UserID: "eng", Tenant: "default", Scope: "default", Permissions: map[string]bool{PermEngineer: true}}
	ok := func(op string, payload any) map[string]any {
		t.Helper()
		m, err := call(t, svc, eng, op, payload)
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		return m
	}
	sc := ok("get_scenario", map[string]any{"id": e.Network.DefaultScenario})
	v, _ := e.Store.GetVersion(ctx, e.Network.ID, 1)
	inters, _ := e.Store.ListIntersections(ctx, v.ID)
	in := inters[0]
	from, to := in.Links[0].FromEdge, in.Links[0].ToEdge

	// Regenerate for 08:00 with a peaked profile (no load test, for speed).
	job := ok("regenerate_demand", map[string]any{"scenario_id": sc["id"], "revision": sc["revision"], "start_time": "08:00",
		"profile": []float64{0.5, 1, 1.5, 1.5, 1}})
	deadline := time.Now().Add(3 * time.Minute)
	for {
		j := ok("get_job", map[string]any{"id": job["id"]})
		if j["state"] == "completed" {
			break
		}
		if j["state"] == "failed" || time.Now().After(deadline) {
			t.Fatalf("regenerate: %v", j)
		}
		time.Sleep(200 * time.Millisecond)
	}
	sc = ok("get_scenario", map[string]any{"id": e.Network.DefaultScenario})
	if sc["start_time"] != "08:00" || !strings.Contains(sc["demand"].(map[string]any)["routes_file"].(string), "demand/s") {
		t.Fatalf("scenario after regeneration: %v %v", sc["start_time"], sc["demand"])
	}

	// Run-time edits.
	sc = ok("update_scenario", map[string]any{"id": sc["id"], "revision": sc["revision"], "changes": map[string]any{
		"vehicle_types":   []map[string]any{{"id": "tuktuk", "class": "passenger", "length_m": 3, "width_m": 1.4, "max_speed_ms": 15, "accel": 1.5, "decel": 4, "sigma": 0.6}},
		"routes":          []map[string]any{{"name": "Test route", "edges": []string{from, to}, "type": "tuktuk", "vph": []float64{0, 200, 200, 200, 200}}},
		"entries":         []map[string]any{{"edge": from, "type": "passenger", "vph": []float64{0, 100, 100, 100, 100}}},
		"rerouting_share": 0.3, "demand_scale": 0.3}})
	if _, err := call(t, svc, eng, "update_scenario", map[string]any{"id": sc["id"], "revision": sc["revision"], "changes": map[string]any{
		"routes": []map[string]any{{"name": "Bad", "edges": []string{"nope", to}}}}}); err == nil {
		t.Fatal("unknown road must be refused")
	}
	run, err := sessions.Start(ctx, "default", "default", e.Network.DefaultScenario, "eng", session.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for {
		r, _ := e.Store.GetRun(ctx, "default", "default", run.ID)
		if r.State == model.RunCompleted || r.State == model.RunFailed {
			if r.State != model.RunCompleted {
				t.Fatalf("run %s", r.Error)
			}
			var m session.Manifest
			json.Unmarshal(r.Manifest, &m)
			if m.Scenario.StartTime != "08:00" {
				t.Fatal("run used the old window")
			}
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	dir := e.Layout.Run("default", "default", e.Network.ID, run.ID)
	flows, _ := os.ReadFile(filepath.Join(dir, "flows.rou.xml"))
	types, _ := os.ReadFile(filepath.Join(dir, "vtypes.add.xml"))
	cfg, _ := os.ReadFile(filepath.Join(dir, "run.sumocfg"))
	if !strings.Contains(string(flows), `type="tuktuk"`) || !strings.Contains(string(types), `id="tuktuk"`) || !strings.Contains(string(cfg), `device.rerouting.probability value="0.3"`) {
		t.Fatalf("run files:\n%s\n%s", flows, cfg)
	}
	trips, _ := os.ReadFile(filepath.Join(dir, "outputs", "tripinfo.xml.gz"))
	if len(trips) == 0 {
		t.Fatal("no trip output")
	}
}
