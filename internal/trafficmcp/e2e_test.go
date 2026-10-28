package trafficmcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"traffic-studio/internal/model"
	"traffic-studio/internal/testenv"
)

const sample = "testdata/capetown-cbd/normalised/"

// TestAgencySetupEndToEnd sets the Cape Town CBD network up from the sample
// agency files through the MCP server, as an LLM would: review, road fixes,
// renaming intersections and detectors, signal groups, stages and timing,
// and timing plans, each previewed before it is applied to the draft.
func TestAgencySetupEndToEnd(t *testing.T) {
	e, cs := capeTown(t)
	ctx := context.Background()
	nid := e.Network.ID
	with := func(path string) map[string]any {
		m := readJSON(t, sample+path)
		m["network_id"] = nid
		return m
	}

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
		if tl.InputSchema == nil || tl.Description == "" {
			t.Errorf("tool %s has no schema or description", tl.Name)
		}
	}
	for _, n := range []string{"review_network", "match_intersections", "rename_intersections", "rename_detectors", "update_signal_settings", "import_timing_plans", "patch_roads", "publish_draft"} {
		if !names[n] {
			t.Fatalf("tool %s missing", n)
		}
	}

	// 1. Review.
	var rev struct {
		Version  int            `json:"version"`
		Counts   map[string]int `json:"counts"`
		Findings []struct {
			Code             string `json:"code"`
			Edge             string `json:"edge"`
			IntersectionName string `json:"intersection_name"`
			Fix              *struct {
				Patch *model.NetworkPatch `json:"patch"`
			} `json:"fix"`
		} `json:"findings"`
	}
	callTool(t, cs, "review_network", map[string]any{"network_id": nid}, &rev)
	t.Logf("review: %v", rev.Counts)
	for _, c := range []string{"signal_near_boundary", "approach_cut", "one_way_suspect", "missing_detectors", "signal_not_converted", "unverified"} {
		if rev.Counts[c] == 0 {
			t.Errorf("review found no %s", c)
		}
	}
	var oneWay *model.NetworkPatch
	for _, f := range rev.Findings {
		if f.Code == "one_way_suspect" && f.Fix != nil && strings.Contains(f.Edge, "423708728") {
			oneWay = f.Fix.Patch
		}
	}
	if oneWay == nil {
		t.Fatal("no fix for the Lower Breë Street contra-flow edge")
	}

	// 2. Lanes and turns from the agency, with the one-way fix.
	var lanes struct {
		Comparisons []LaneComparison   `json:"comparisons"`
		Patch       model.NetworkPatch `json:"patch"`
	}
	callTool(t, cs, "compare_lanes", with("compare_lanes.json"), &lanes)
	for _, c := range lanes.Comparisons {
		if c.Error != "" || c.Matches {
			t.Fatalf("lane comparison: %+v", c)
		}
		t.Logf("%s %s: %v", c.Intersection, c.Approach, c.Differences)
	}
	if len(lanes.Patch.Connections) != 2 {
		t.Fatalf("lane patch: %+v", lanes.Patch)
	}
	patch := lanes.Patch
	patch.Edges = append(patch.Edges, oneWay.Edges...)
	var pv map[string]any
	callTool(t, cs, "patch_roads", map[string]any{"network_id": nid, "patch": patch}, &pv)
	if pv["applied"] != false || pv["problems"] != nil {
		t.Fatalf("patch preview: %v", pv)
	}
	assertNoDraft(t, e, nid)
	var applied struct {
		Applied bool     `json:"applied"`
		Draft   int      `json:"draft_version"`
		Changes []string `json:"changes"`
		Diff    []string `json:"diff"`
		Error   string   `json:"error"`
	}
	callTool(t, cs, "patch_roads", map[string]any{"network_id": nid, "patch": patch, "apply": true}, &applied)
	if !applied.Applied || applied.Draft != 2 {
		t.Fatalf("patch: %+v", applied)
	}
	t.Logf("road changes: %v; diff: %v", applied.Changes, applied.Diff)
	callTool(t, cs, "compare_lanes", with("compare_lanes.json"), &lanes)
	for _, c := range lanes.Comparisons {
		if !c.Matches {
			t.Fatalf("after the patch: %+v", c)
		}
	}

	// 3. Intersection names and agency IDs.
	var match struct {
		Report MatchReport `json:"report"`
	}
	callTool(t, cs, "match_intersections", with("rename_intersections.json"), &match)
	status := map[string]string{}
	for _, m := range match.Report.Matched {
		status[m.Row.AgencyID] = "matched:" + m.Intersection.Name + ":" + m.Method
	}
	for _, u := range match.Report.Ambiguous {
		status[u.Row.AgencyID] = "ambiguous"
	}
	for _, u := range match.Report.Unmatched {
		status[u.Row.AgencyID] = "unmatched"
	}
	want := map[string]string{
		"CT101": "matched:Adderley Street / Hout Street:name",
		"CT103": "matched:Adderley Street / Darling Street:name",
		"CT106": "matched:Wale Street / Long Street:name",
		"CT108": "matched:Riebeek Street / Saint George's Mall:name",
		"CT110": "matched:Buitenkant Street / Albertus Street:name",
		"CT111": "matched:Heerengracht Boulevard:name+location",
		"CT112": "ambiguous", "CT113": "ambiguous", "CT114": "ambiguous",
		"CT115": "unmatched", "CT116": "unmatched", "CT117": "unmatched",
	}
	for id, w := range want {
		got := strings.ReplaceAll(status[id], "&apos;", "'")
		if got != w {
			t.Errorf("%s: %s, want %s", id, status[id], w)
		}
	}
	if len(match.Report.Matched) != 11 {
		t.Errorf("%d matched: %v", len(match.Report.Matched), status)
	}
	var ren CommitResult
	callTool(t, cs, "rename_intersections", with("rename_intersections.json"), &ren)
	if ren.Applied || !ren.Valid || len(ren.Intersections) != 11 || len(ren.Skipped) != 6 {
		t.Fatalf("rename preview: applied %v valid %v %d changes %d skipped", ren.Applied, ren.Valid, len(ren.Intersections), len(ren.Skipped))
	}
	args := with("rename_intersections.json")
	args["apply"] = true
	callTool(t, cs, "rename_intersections", args, &ren)
	if !ren.Applied || ren.DraftVersion != 2 {
		t.Fatalf("rename: %+v", ren)
	}
	var got struct {
		Intersection model.Intersection `json:"intersection"`
	}
	callTool(t, cs, "get_intersection", map[string]any{"network_id": nid, "intersection": "CT101"}, &got)
	if got.Intersection.Name != "Adderley St / Hout St" || got.Intersection.ExternalRef != "CT101" {
		t.Fatalf("renamed: %q %q", got.Intersection.Name, got.Intersection.ExternalRef)
	}
	// Running it again changes nothing.
	callTool(t, cs, "rename_intersections", with("rename_intersections.json"), &ren)
	if len(ren.Intersections) != 0 || len(ren.Unchanged) != 11 {
		t.Fatalf("rename again: %d changes, %d unchanged", len(ren.Intersections), len(ren.Unchanged))
	}

	// 4. Detectors.
	var dets CommitResult
	args = with("rename_detectors.json")
	args["apply"] = true
	callTool(t, cs, "rename_detectors", args, &dets)
	if !dets.Applied || len(dets.Skipped) != 1 || !strings.Contains(asJSON(dets.Skipped), "CT104_D09") {
		t.Fatalf("detectors: %s", asJSON(dets))
	}
	callTool(t, cs, "get_intersection", map[string]any{"network_id": nid, "intersection": "CT101"}, &got)
	byName := map[string]model.Detector{}
	for _, d := range got.Intersection.Detectors {
		byName[d.Name] = d
	}
	if d := byName["CT101_D4"]; d.Purpose != "advance" || !strings.HasSuffix(d.Lane, "_0") || byName["CT101_D2"].Lane == "" || !strings.HasSuffix(byName["CT101_D2"].Lane, "_1") {
		t.Fatalf("detector names: %v", byName)
	}

	// 5. Signal groups, stages and timing.
	var sig CommitResult
	callTool(t, cs, "update_signal_settings", with("update_signal_settings.json"), &sig)
	t.Logf("signal settings preview: %s", asJSON(sig))
	if !sig.Valid || len(sig.Skipped) != 0 || len(sig.Intersections) != 2 {
		t.Fatalf("signal settings preview: %s", asJSON(sig))
	}
	if !strings.Contains(asJSON(sig.Intersections), "intergreen 3→2 5.0 s is shorter") {
		t.Errorf("no warning for the short intergreen: %s", asJSON(sig.Intersections))
	}
	args = with("update_signal_settings.json")
	args["apply"] = true
	callTool(t, cs, "update_signal_settings", args, &sig)
	if !sig.Applied {
		t.Fatalf("signal settings: %s", asJSON(sig))
	}
	callTool(t, cs, "get_intersection", map[string]any{"network_id": nid, "intersection": "CT104"}, &got)
	ct104 := got.Intersection
	if len(ct104.SignalGroups) != 3 || ct104.SignalGroups[0].ID != "1" || len(ct104.Stages) != 3 || ct104.Stages[1].ID != "B" || ct104.Intergreens["2"]["3"] != 7 || ct104.Timing == nil || ct104.Timing.AllRedMinS != 2 || ct104.Timing.PedClearanceMinS != 10 {
		t.Fatalf("CT104: groups %+v stages %+v intergreens %v timing %+v", ct104.SignalGroups, ct104.Stages, ct104.Intergreens, ct104.Timing)
	}
	got.Intersection = model.Intersection{}
	callTool(t, cs, "get_intersection", map[string]any{"network_id": nid, "intersection": "CT101"}, &got)
	if p := got.Intersection.Plans[0].Stages; p[0].Stage != "2" || p[1].Stage != "1" {
		t.Fatalf("CT101 plan stages not renamed with the stages: %+v", p)
	}

	// 6. Timing plans and schedule.
	var plans CommitResult
	callTool(t, cs, "import_timing_plans", with("import_timing_plans.json"), &plans)
	t.Logf("plans preview: %s", asJSON(plans))
	w := asJSON(plans.Intersections)
	if !plans.Valid || !strings.Contains(w, "below its minimum green") || !strings.Contains(w, "agency cycle is 90 s") {
		t.Fatalf("plans preview: %s", asJSON(plans))
	}
	args = with("import_timing_plans.json")
	args["apply"] = true
	callTool(t, cs, "import_timing_plans", args, &plans)
	if !plans.Applied {
		t.Fatalf("plans: %s", asJSON(plans))
	}
	var full struct {
		Intersection model.Intersection `json:"intersection"`
		Plans        []map[string]any   `json:"plans"`
	}
	callTool(t, cs, "get_intersection", map[string]any{"network_id": nid, "intersection": "CT104"}, &full)
	am := full.Intersection.PlanByID("AM")
	if am == nil || am.OffsetS != 12 || am.Stages[0].GreenS != 40 || am.Stages[1].GreenS != 6 || am.Stages[2].GreenS != 25 {
		t.Fatalf("CT104 AM: %+v", am)
	}
	for _, p := range full.Plans {
		if p["id"] == "AM" && p["cycle_s"].(float64) != 90 {
			t.Fatalf("CT104 AM cycle: %v", p)
		}
	}
	if len(full.Intersection.Schedule) != 4 || full.Intersection.Schedule[1].Start != "00:00" {
		t.Fatalf("CT104 schedule: %+v", full.Intersection.Schedule)
	}
	full.Intersection = model.Intersection{}
	callTool(t, cs, "get_intersection", map[string]any{"network_id": nid, "intersection": "CT106"}, &full)
	if am := full.Intersection.PlanByID("AM"); am == nil || am.OffsetS != 18 || len(full.Intersection.Plans) != 1 || len(full.Intersection.Schedule) != 1 {
		t.Fatalf("CT106: %+v %+v", full.Intersection.Plans, full.Intersection.Schedule)
	}

	// 7. Missing detectors, review flags, status; publishing needs confirm.
	// Remove a detector with the raw edit tool; add_missing_detectors puts
	// one back.
	var cur struct {
		Intersection map[string]any `json:"intersection"`
	}
	callTool(t, cs, "get_intersection", map[string]any{"network_id": nid, "intersection": "CT101"}, &cur)
	raw := cur.Intersection
	var keep []any
	for _, d := range raw["detectors"].([]any) {
		if n := d.(map[string]any)["name"]; n != "CT101_D3" {
			keep = append(keep, d)
		}
	}
	raw["detectors"] = keep
	var ed CommitResult
	callTool(t, cs, "edit_intersection", map[string]any{"network_id": nid, "intersection": raw, "apply": true}, &ed)
	if !ed.Applied || !strings.Contains(asJSON(ed.Intersections), "removed") {
		t.Fatalf("raw edit: %s", asJSON(ed))
	}
	var add CommitResult
	callTool(t, cs, "add_missing_detectors", map[string]any{"network_id": nid, "intersections": []string{"CT101"}, "apply": true}, &add)
	if !add.Applied || len(add.Intersections) != 1 {
		t.Fatalf("add detectors: %s", asJSON(add))
	}
	var rv CommitResult
	callTool(t, cs, "set_reviewed", map[string]any{"network_id": nid, "intersections": []string{"CT101", "CT104"}, "reviewed": true, "apply": true}, &rv)
	callTool(t, cs, "review_network", map[string]any{"network_id": nid, "codes": []string{"unverified", "missing_detectors"}}, &rev)
	for _, f := range rev.Findings {
		if (f.Code == "unverified" && f.IntersectionName == "Adderley St / Hout St") || (f.Code == "missing_detectors" && f.IntersectionName == "Adderley St / Hout St") {
			t.Fatalf("still reported: %+v", f)
		}
	}
	var st struct {
		Network  map[string]any `json:"network"`
		Versions []struct {
			Number  int      `json:"number"`
			Changes []string `json:"changes"`
		} `json:"versions"`
	}
	callTool(t, cs, "network_status", map[string]any{"network_id": nid}, &st)
	if st.Network["draft_version"].(float64) != 2 || st.Network["active_version"].(float64) != 1 {
		t.Fatalf("status: %v", st.Network)
	}
	var pub map[string]any
	callTool(t, cs, "publish_draft", map[string]any{"network_id": nid, "confirm": false}, &pub)
	if pub["published"] != false || len(pub["changes"].([]any)) == 0 {
		t.Fatalf("publish without confirm: %v", pub)
	}
	if n, _ := e.Store.GetNetwork(ctx, "default", "default", nid); n.ActiveVersion != 1 || n.DraftVersion != 2 {
		t.Fatalf("published without confirm: %+v", n)
	}
	// The published version was never touched.
	v1, _ := e.Store.GetVersion(ctx, nid, 1)
	inters, _ := e.Store.ListIntersections(ctx, v1.ID)
	for _, in := range inters {
		if in.ExternalRef != "" || in.Verified {
			t.Fatalf("published version changed: %s %s", in.Name, in.ExternalRef)
		}
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "publish_draft", Arguments: map[string]any{"network_id": nid, "confirm": true}})
	if err != nil || res.IsError {
		t.Fatalf("publish: %v %v", err, res)
	}
	if n, _ := e.Store.GetNetwork(ctx, "default", "default", nid); n.ActiveVersion != 2 || n.DraftVersion != 0 {
		t.Fatalf("after publish: %+v", n)
	}
}

func assertNoDraft(t *testing.T, e *testenv.Env, nid string) {
	t.Helper()
	if n, _ := e.Store.GetNetwork(context.Background(), "default", "default", nid); n.DraftVersion != 0 {
		t.Fatalf("a preview created draft version %d", n.DraftVersion)
	}
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
