package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"traffic-studio/internal/config"
	"traffic-studio/internal/model"
	"traffic-studio/internal/session"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/sumonet"
	"traffic-studio/internal/testenv"
)

// TestReviewAndBulkEdits covers the operations for setting a network up
// from agency records: the network review, bulk intersection edits with a
// dry run that creates no draft, lookup by the agency reference, and road
// edits that remove an edge.
func TestReviewAndBulkEdits(t *testing.T) {
	e := testenv.Import(t)
	ctx := context.Background()
	sessions := session.NewManager(e.Store, e.Layout, e.Tools, stream.NewHub(), e.Log)
	t.Cleanup(func() { sessions.Shutdown(context.Background()) })
	svc := New(&Service{Cfg: config.Config{Scope: "default"}, Store: e.Store, Layout: e.Layout, Tools: e.Tools, Sessions: sessions, Log: e.Log})
	eng := Caller{UserID: "eng", Tenant: "default", Scope: "default", Permissions: map[string]bool{PermEngineer: true}}
	viewer := Caller{UserID: "v", Tenant: "default", Scope: "default", Permissions: map[string]bool{PermView: true}}
	ok := func(c Caller, op string, payload any) map[string]any {
		t.Helper()
		m, err := call(t, svc, c, op, payload)
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		return m
	}
	nid := e.Network.ID

	rev := ok(viewer, "review_network", map[string]any{"network_id": nid})
	if rev["version"].(float64) != 1 || len(rev["findings"].([]any)) == 0 || rev["counts"].(map[string]any)["unverified"] == nil {
		t.Fatalf("review: %v", rev["counts"])
	}
	errs := ok(viewer, "review_network", map[string]any{"network_id": nid, "severity": "warning", "codes": []string{"signal_near_boundary", "unverified"}})
	for _, f := range errs["findings"].([]any) {
		if c := f.(map[string]any)["code"]; c != "signal_near_boundary" {
			t.Fatalf("filtered review returned %v", c)
		}
	}
	if _, err := call(t, svc, viewer, "edit_intersections", map[string]any{"network_id": nid, "intersections": []any{}}); err == nil {
		t.Fatal("viewer could edit")
	}

	v, _ := e.Store.GetVersion(ctx, nid, 1)
	inters, _ := e.Store.ListIntersections(ctx, v.ID)
	var a, b model.Intersection
	for _, in := range inters {
		if in.Controllable && len(in.Stages) >= 2 && len(in.Detectors) > 0 {
			if a.ID == "" {
				a = in
			} else if b.ID == "" {
				b = in
			}
		}
	}
	a.Name, a.ExternalRef = "Agency A", "CT-101"
	a.Stages[0].Name = "Main road"
	a.Detectors[0].Name = "CT101_D1"
	b.Name, b.ExternalRef = "Agency B", "CT-102"
	bad := b
	bad.Plans = []model.Plan{{ID: "P1", Stages: []model.PlanStage{{Stage: "NOPE", GreenS: 20}}}}

	dry := ok(eng, "edit_intersections", map[string]any{"network_id": nid, "dry_run": true, "intersections": []model.Intersection{a, bad}})
	if dry["valid"] != false {
		t.Fatalf("dry run with an invalid edit is valid: %v", dry)
	}
	pv := dry["previews"].([]any)
	changes := pv[0].(map[string]any)["changes"].([]any)
	joined := ""
	for _, c := range changes {
		joined += c.(string) + "\n"
	}
	if !strings.Contains(joined, `Name "`) || !strings.Contains(joined, "External reference") || !strings.Contains(joined, "Stage "+a.Stages[0].ID) || !strings.Contains(joined, "renamed") {
		t.Fatalf("changes:\n%s", joined)
	}
	if p := pv[1].(map[string]any)["problems"].([]any); len(p) == 0 || !strings.Contains(p[0].(string), "NOPE") {
		t.Fatalf("problems: %v", p)
	}
	if n, _ := e.Store.GetNetwork(ctx, "default", "default", nid); n.DraftVersion != 0 {
		t.Fatal("a dry run created a draft")
	}
	if _, err := call(t, svc, eng, "edit_intersections", map[string]any{"network_id": nid, "intersections": []model.Intersection{a, bad}}); err == nil || !strings.Contains(err.Error(), "NOPE") {
		t.Fatalf("invalid bulk edit: %v", err)
	}
	if n, _ := e.Store.GetNetwork(ctx, "default", "default", nid); n.DraftVersion != 0 {
		t.Fatal("a refused edit created a draft")
	}
	saved := ok(eng, "edit_intersections", map[string]any{"network_id": nid, "intersections": []model.Intersection{a, b}})
	if saved["draft_version"].(float64) != 2 || len(saved["intersections"].([]any)) != 2 {
		t.Fatalf("saved: %v", saved["draft_version"])
	}
	got := ok(viewer, "get_intersection", map[string]any{"network_id": nid, "version": 2, "id": "CT-101"})
	if got["name"] != "Agency A" {
		t.Fatalf("lookup by external_ref: %v", got["name"])
	}
	// The review follows the draft.
	if r := ok(viewer, "review_network", map[string]any{"network_id": nid}); r["version"].(float64) != 2 || r["state"] != "draft" {
		t.Fatalf("review version %v %v", r["version"], r["state"])
	}
	det := ok(viewer, "intersection_details", map[string]any{"network_id": nid, "version": 2, "id": a.TLID})
	aps, _ := det["approaches"].([]any)
	if len(aps) == 0 {
		t.Fatalf("no approaches: %v", det["approaches"])
	}

	// Remove an edge that has a reverse direction.
	net, _ := sumonet.ReadFile(filepath.Join(e.Layout.Version("default", "default", nid, 2), "network.net.xml"))
	pairs := map[[2]string]string{}
	for _, ed := range net.NormalEdges() {
		pairs[[2]string{ed.From, ed.To}] = ed.ID
	}
	var victim string
	for _, ed := range net.NormalEdges() {
		if r := pairs[[2]string{ed.To, ed.From}]; r != "" && net.Junctions[ed.To].Type != "traffic_light" && net.Junctions[ed.From].Type != "traffic_light" && ed.Priority < 5 {
			victim = ed.ID
			break
		}
	}
	job := ok(eng, "patch_network", map[string]any{"network_id": nid, "patch": map[string]any{"edges": []any{map[string]any{"id": victim, "delete": true}}}})
	deadline := time.Now().Add(3 * time.Minute)
	for {
		j := ok(viewer, "get_job", map[string]any{"id": job["id"]})
		if j["state"] == "completed" {
			break
		}
		if j["state"] == "failed" || time.Now().After(deadline) {
			raw, _ := json.Marshal(j)
			t.Fatalf("patch job: %s", raw)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if _, err := call(t, svc, viewer, "get_edge", map[string]any{"network_id": nid, "version": 2, "id": victim}); err == nil {
		t.Fatalf("edge %s still exists", victim)
	}
	vs := ok(viewer, "list_versions", map[string]any{"network_id": nid})
	found := false
	for _, x := range vs["versions"].([]any) {
		list, _ := x.(map[string]any)["changes"].([]any)
		for _, c := range list {
			found = found || c == "Edge "+victim+": removed"
		}
	}
	if !found {
		t.Fatal("removal not listed in the draft's changes")
	}
	// The renamed intersections survived the regeneration.
	if got := ok(viewer, "get_intersection", map[string]any{"network_id": nid, "version": 2, "id": "CT-102"}); got["name"] != "Agency B" {
		t.Fatalf("after patch: %v", got["name"])
	}
}
