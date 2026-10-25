package api

import (
	"testing"

	"traffic-studio/internal/config"
	"traffic-studio/internal/session"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/testenv"
)

// TestTemplatesAndCopy saves an incident template, applies it to a
// scenario (INC-05) and copies an intersection's definitions onto another
// in the draft (INT-10).
func TestTemplatesAndCopy(t *testing.T) {
	e := testenv.Import(t)
	hub := stream.NewHub()
	sessions := session.NewManager(e.Store, e.Layout, e.Tools, hub, e.Log)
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
	list := ok("list_incident_templates", map[string]any{})["templates"].([]any)
	builtins := len(list)
	tpl := ok("save_incident_template", map[string]any{"template": map[string]any{"name": "Rugby match closure", "category": "Events",
		"incident": map[string]any{"type": "road_closure", "duration_s": 5400, "edges": []string{"ignored"}}}})
	if tpl["incident"].(map[string]any)["edges"] != nil {
		t.Fatal("template kept a location")
	}
	if n := len(ok("list_incident_templates", map[string]any{})["templates"].([]any)); n != builtins+1 {
		t.Fatalf("%d templates", n)
	}
	if _, err := call(t, svc, eng, "save_incident_template", map[string]any{"template": map[string]any{"id": "builtin-crash-lane", "name": "x", "incident": map[string]any{"type": "accident"}}}); err == nil {
		t.Fatal("built-in template changed")
	}

	ints := ok("list_intersections", map[string]any{"network_id": e.Network.ID})["intersections"].([]any)
	_ = ints
	got, _ := svc.Store.ListIntersections(t.Context(), mustVersion(t, svc, e.Network.ID))
	// The source is the intersection with the most movements.
	var ids []string
	src := 0
	for i, in := range got {
		if in.Controllable && len(in.Links) > len(got[src].Links) {
			src = i
		}
	}
	ids = append(ids, got[src].ID)
	for i, in := range got {
		if in.Controllable && i != src {
			ids = append(ids, in.ID)
		}
	}
	var edge string
	for _, in := range got {
		if len(in.Links) > 0 {
			edge = in.Links[0].FromEdge
			break
		}
	}
	sc := ok("apply_incident_template", map[string]any{"scenario_id": e.Network.DefaultScenario, "template_id": tpl["id"], "start_s": 600, "edges": []string{edge}})
	incs := sc["incidents"].([]any)
	if len(incs) != 1 || incs[0].(map[string]any)["name"] != "Rugby match closure" {
		t.Fatalf("incidents %v", incs)
	}
	if _, err := call(t, svc, eng, "apply_incident_template", map[string]any{"scenario_id": e.Network.DefaultScenario, "template_id": "builtin-signal-dark"}); err == nil {
		t.Fatal("placement not checked")
	}

	res := ok("copy_intersection", map[string]any{"network_id": e.Network.ID, "source_id": ids[0], "target_ids": ids[1:], "apply": true})
	applied := 0
	for _, r := range res["results"].([]any) {
		m := r.(map[string]any)
		if m["applied"] == true {
			applied++
		}
		t.Logf("%s: applied %v, rotate %v, matched %v, warnings %d, problems %d", m["name"], m["applied"], m["rotate_deg"], m["matched"], len(m["warnings"].([]any)), len(m["problems"].([]any)))
	}
	if applied == 0 || res["draft_version"].(float64) != 2 {
		t.Fatalf("applied %d draft %v", applied, res["draft_version"])
	}
}

func mustVersion(t *testing.T, svc *Service, networkID string) string {
	t.Helper()
	n, _ := svc.Store.GetNetwork(t.Context(), "default", "default", networkID)
	v, err := svc.Store.GetVersion(t.Context(), n.ID, n.ActiveVersion)
	if err != nil {
		t.Fatal(err)
	}
	return v.ID
}
