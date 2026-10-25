package api

import (
	"context"
	"testing"
	"time"

	"traffic-studio/internal/config"
	"traffic-studio/internal/model"
	"traffic-studio/internal/session"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/testenv"
)

// TestCorridorTools: a corridor gets a green-wave analysis and optimised
// offsets written to the draft, and a run records its time-space data and
// Purdue diagram cycles (UI-14, UI-15, UI-17).
func TestCorridorTools(t *testing.T) {
	e := testenv.Import(t)
	ctx := context.Background()
	sessions := session.NewManager(e.Store, e.Layout, e.Tools, stream.NewHub(), e.Log)
	t.Cleanup(func() { sessions.Shutdown(context.Background()) })
	svc := New(&Service{Cfg: config.Config{Scope: "default"}, Store: e.Store, Layout: e.Layout, Tools: e.Tools, Sessions: sessions, Log: e.Log})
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
	var main []string
	for _, in := range inters {
		if in.Controllable && len(main) < 3 && (in.Name >= "Main Road" && in.Name < "Main Roae") {
			main = append(main, in.ID)
		}
	}
	if len(main) < 2 {
		t.Skip("fixture has too few Main Road signals")
	}
	cor := ok("create_corridor", map[string]any{"network_id": e.Network.ID, "name": "Main Road", "intersections": main})
	gw := ok("green_wave", map[string]any{"network_id": e.Network.ID, "corridor_id": cor["id"], "speed_kmh": 40, "optimize": true})
	opt := gw["optimized"].(map[string]any)
	before := gw["outbound"].(map[string]any)["width_s"].(float64) + gw["inbound"].(map[string]any)["width_s"].(float64)
	after := opt["outbound"].(map[string]any)["width_s"].(float64) + opt["inbound"].(map[string]any)["width_s"].(float64)
	t.Logf("bandwidth %.1f s -> %.1f s; warnings %v", before, after, gw["warnings"])
	if after < before {
		t.Fatalf("optimisation made bandwidth worse: %v -> %v", before, after)
	}
	offs := map[string]float64{}
	for i, st := range gw["stops"].([]any) {
		offs[st.(map[string]any)["id"].(string)] = opt["offsets"].([]any)[i].(float64)
	}
	res := ok("apply_offsets", map[string]any{"network_id": e.Network.ID, "offsets": offs})
	if res["changed"].(float64) < 2 {
		t.Fatalf("apply offsets: %v", res)
	}

	// A run records the corridor.
	run, err := sessions.Start(ctx, "default", "default", e.Network.DefaultScenario, "eng", session.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for {
		r, _ := e.Store.GetRun(ctx, "default", "default", run.ID)
		if r.State == model.RunCompleted || r.State == model.RunFailed {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	ts := ok("get_results", map[string]any{"run_id": run.ID, "object": "corridor", "id": cor["id"]})
	traj := ts["trajectories"].([]any)
	if len(traj) < 50 || len(ts["greens"].([]any)) != len(main) {
		t.Fatalf("time-space: %d trajectories, %d green lists", len(traj), len(ts["greens"].([]any)))
	}
	ov := ok("get_results", map[string]any{"run_id": run.ID})
	edge := ov["approaches"].([]any)[0].(map[string]any)["edge"].(string)
	pcd := ok("get_results", map[string]any{"run_id": run.ID, "object": "pcd", "id": edge})
	if len(pcd["cycles"].([]any)) == 0 {
		t.Fatal("no PCD cycles")
	}
}
