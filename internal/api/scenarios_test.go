package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"traffic-studio/internal/config"
	"traffic-studio/internal/model"
	"traffic-studio/internal/session"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/testenv"
)

func call(t *testing.T, svc *Service, c Caller, op string, payload any) (map[string]any, error) {
	t.Helper()
	raw, _ := json.Marshal(payload)
	res, err := svc.Call(context.Background(), c, op, "", raw)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res)
	var out map[string]any
	json.Unmarshal(b, &out)
	return out, nil
}

// TestScenarioWorkflow covers duplicate, derive with inheritance and
// overrides, search, control validation, saving run incidents and delete
// rules (SCN-02, SCN-03, SCN-05, SCN-08, INC-06).
func TestScenarioWorkflow(t *testing.T) {
	e := testenv.Import(t)
	hub := stream.NewHub()
	sessions := session.NewManager(e.Store, e.Layout, e.Tools, hub, e.Log)
	svc := New(&Service{Cfg: config.Config{Scope: "default"}, Store: e.Store, Layout: e.Layout, Tools: e.Tools, Sessions: sessions, Log: e.Log})
	eng := Caller{UserID: "eng", Tenant: "default", Scope: "default", Permissions: map[string]bool{PermEngineer: true}}
	base := e.Network.DefaultScenario
	ok := func(op string, payload any) map[string]any {
		t.Helper()
		m, err := call(t, svc, eng, op, payload)
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		return m
	}

	dup := ok("create_scenario", map[string]any{"from": base, "name": "Copy", "tags": []string{"AM"}})
	if dup["parent_id"] != nil {
		t.Fatal("a duplicate is independent")
	}
	child := ok("create_scenario", map[string]any{"from": base, "derive": true, "name": "AM + roadworks", "tags": []string{"roadworks"}})
	childID := child["id"].(string)
	if inh := child["inherited"].([]any); len(inh) != len(model.ScenarioSections) {
		t.Fatalf("a new derived scenario inherits everything: %v", inh)
	}

	// Child overrides timing; parent changes seed; both show in the child.
	child = ok("update_scenario", map[string]any{"id": childID, "revision": child["revision"],
		"changes": map[string]any{"timing": map[string]any{"amber_s": 3, "all_red_min_s": 2, "min_green_s": 6, "ped_walk_min_s": 5, "ped_clearance_min_s": 5, "ped_walking_speed_mps": 1.2, "red_amber_s": 0}}})
	if ov := child["overrides"].([]any); len(ov) != 1 || ov[0] != "timing" {
		t.Fatalf("overrides %v", ov)
	}
	parent := ok("get_scenario", map[string]any{"id": base})
	ok("update_scenario", map[string]any{"id": base, "revision": parent["revision"], "changes": map[string]any{"seed": 77}})
	child = ok("get_scenario", map[string]any{"id": childID})
	eff := child["effective"].(map[string]any)
	if eff["sim"].(map[string]any)["seed"] != float64(77) || eff["timing"].(map[string]any)["amber_s"] != float64(3) {
		t.Fatalf("effective child: seed %v amber %v", eff["sim"], eff["timing"])
	}
	// Inherit timing again.
	child = ok("update_scenario", map[string]any{"id": childID, "revision": child["revision"], "changes": map[string]any{"inherit": []string{"timing"}}})
	if eff := child["effective"].(map[string]any); eff["timing"].(map[string]any)["amber_s"] == float64(3) {
		t.Fatal("inherited timing should come from the parent again")
	}

	// Control assignment is validated.
	if _, err := call(t, svc, eng, "update_scenario", map[string]any{"id": childID, "revision": child["revision"],
		"changes": map[string]any{"control": map[string]any{"default": "no_such_adapter"}}}); err == nil || !strings.Contains(err.Error(), "not a built-in") {
		t.Fatalf("unknown controller: %v", err)
	}

	// Search by tag and text.
	list := ok("list_scenarios", map[string]any{"network_id": e.Network.ID, "tag": "roadworks"})
	if n := len(list["scenarios"].([]any)); n != 1 {
		t.Fatalf("tag search found %d", n)
	}
	list = ok("list_scenarios", map[string]any{"network_id": e.Network.ID, "query": "copy"})
	if n := len(list["scenarios"].([]any)); n != 1 {
		t.Fatalf("text search found %d", n)
	}

	// Save a run's ad-hoc incidents as a derived scenario.
	run := &model.Run{Tenant: "default", Scope: "default", NetworkID: e.Network.ID, ScenarioID: childID, State: model.RunCompleted,
		Incidents: []model.Incident{{ID: "x", Type: model.IncWeather, Value: 0.8, StartS: 100, DurationS: 600, Source: "adhoc"}}}
	e.Store.SaveRun(context.Background(), run)
	saved := ok("save_run_incidents", map[string]any{"run_id": run.ID})
	if saved["parent_id"] != childID || len(saved["effective"].(map[string]any)["incidents"].([]any)) != 1 {
		t.Fatalf("saved incidents scenario: %v", saved)
	}

	// The parent cannot be deleted while derived scenarios exist; a
	// scenario with runs needs delete_runs.
	if _, err := call(t, svc, eng, "delete_scenario", map[string]any{"id": base}); err == nil {
		t.Fatal("parent with children must not be deleted")
	}
	ok("delete_scenario", map[string]any{"id": saved["id"]})
	if _, err := call(t, svc, eng, "delete_scenario", map[string]any{"id": childID}); err == nil || !strings.Contains(err.Error(), "runs use") {
		t.Fatalf("scenario with runs: %v", err)
	}
	res := ok("delete_scenario", map[string]any{"id": childID, "delete_runs": true})
	if res["runs_deleted"] != float64(1) {
		t.Fatalf("delete with runs: %v", res)
	}
}
