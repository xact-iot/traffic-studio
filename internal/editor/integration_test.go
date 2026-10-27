package editor

import (
	"context"
	"strings"
	"testing"

	"traffic-studio/internal/model"
	"traffic-studio/internal/testenv"
)

// TestDraftWorkflow edits an intersection and the roads in a draft,
// regenerates with netconvert, checks IDs and edits survive, publishes,
// and builds a corridor.
func TestDraftWorkflow(t *testing.T) {
	e := testenv.Import(t)
	ctx := context.Background()
	ed := &Editor{Store: e.Store, Layout: e.Layout, Tools: e.Tools, Log: e.Log}
	n, _ := e.Store.GetNetwork(ctx, "default", "default", e.Network.ID)
	v1, _ := e.Store.GetVersion(ctx, n.ID, 1)
	inters, _ := e.Store.ListIntersections(ctx, v1.ID)
	var target, other model.Intersection
	for _, in := range inters {
		if in.Controllable && len(in.Stages) >= 3 && target.ID == "" {
			target = in
		} else if in.Controllable && other.ID == "" {
			other = in
		}
	}
	// Edit: rename, external ref, demand-dependent stage with a detector.
	ed1 := target
	ed1.Name, ed1.ExternalRef = "Main Rd / Station Rd", "SCN-J0042"
	ed1.Stages = append([]model.Stage(nil), target.Stages...)
	ed1.Stages[1].DemandDependent = true
	ed1.Stages[1].DemandDetectors = []string{target.Detectors[0].ID}
	saved, err := ed.SaveIntersection(ctx, n, ed1, true, model.Profiles["za"].Timing)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Verified || n.DraftVersion != 2 {
		t.Fatalf("verified %v draft %d", saved.Verified, n.DraftVersion)
	}
	// Several intersections save as one change: one invalid edit refuses
	// them all, so the valid one is not saved either.
	ok2 := other
	ok2.Name = "Saved only with its partner"
	broken := ed1
	broken.Stages = append([]model.Stage(nil), ed1.Stages...)
	broken.Stages[0].Groups = nil
	if _, err := ed.SaveIntersections(ctx, n, []model.Intersection{ok2, broken}, model.Profiles["za"].Timing); err == nil || !strings.Contains(err.Error(), "no signal groups") {
		t.Fatalf("batch with an invalid edit: %v", err)
	}
	dv, _ := e.Store.GetVersion(ctx, n.ID, n.DraftVersion)
	dints, _ := e.Store.ListIntersections(ctx, dv.ID)
	for _, in := range dints {
		if in.Name == ok2.Name {
			t.Fatal("part of a refused batch was saved")
		}
	}
	// An invalid edit is refused with reasons.
	bad := ed1
	bad.Stages = append([]model.Stage(nil), ed1.Stages...)
	bad.Stages[0].Groups = nil
	if _, err := ed.SaveIntersection(ctx, n, bad, false, model.Profiles["za"].Timing); err == nil || !strings.Contains(err.Error(), "no signal groups") {
		t.Fatalf("invalid edit: %v", err)
	}
	// The published version is untouched.
	if in1, _ := e.Store.ListIntersections(ctx, v1.ID); in1[0].Name == "Main Rd / Station Rd" || func() bool {
		for _, in := range in1 {
			if in.Name == "Main Rd / Station Rd" {
				return true
			}
		}
		return false
	}() {
		t.Fatal("published version changed")
	}

	// Road edits: one approach edge gets a lower speed; the other
	// intersection's junction becomes unsignalized.
	edge := target.Links[0].FromEdge
	patch := model.NetworkPatch{Edges: []model.EdgePatch{{ID: edge, SpeedMS: 8.33}}}
	for _, j := range other.Junctions {
		patch.Junctions = append(patch.Junctions, model.JunctionPatch{ID: j, Type: "priority"})
	}
	var steps []string
	res, logTail, err := ed.ApplyPatch(ctx, n, patch, func(name, state, detail string) { steps = append(steps, name+":"+state) })
	if err != nil {
		t.Fatalf("%v\n%s", err, logTail)
	}
	diff := strings.Join(res.Diff, "\n")
	if !strings.Contains(diff, edge+": ") || !strings.Contains(diff, other.Name+" was removed") {
		t.Fatalf("diff:\n%s", diff)
	}
	draft, _ := e.Store.GetVersion(ctx, n.ID, n.DraftVersion)
	dInters, _ := e.Store.ListIntersections(ctx, draft.ID)
	found := false
	for _, in := range dInters {
		if in.ID == target.ID {
			found = true
			if in.Name != "Main Rd / Station Rd" || !in.Stages[1].DemandDependent {
				t.Fatalf("intersection edits lost on regeneration: %+v", in.Stages[1])
			}
		}
		if in.TLID == other.TLID {
			t.Fatal("unsignalized junction still has a signal")
		}
	}
	if !found {
		t.Fatal("intersection ID not stable across regeneration")
	}
	if len(dInters) != len(inters)-1 || len(draft.Changes) < 2 {
		t.Fatalf("%d intersections, changes %v", len(dInters), draft.Changes)
	}

	// Publish and move scenarios.
	v, moved, err := ed.Publish(ctx, n, true)
	if err != nil || v.State != "published" || moved != 1 || n.ActiveVersion != 2 || n.DraftVersion != 0 {
		t.Fatalf("publish: %v moved %d active %d draft %d", err, moved, n.ActiveVersion, n.DraftVersion)
	}

	// Corridor through two intersections.
	var a, b model.Intersection
	for _, in := range dInters {
		if in.Controllable {
			if a.ID == "" {
				a = in
			} else if b.ID == "" {
				b = in
			}
		}
	}
	net, _ := ed.readNet(n, 2)
	cor, err := Corridor(net, dInters, []string{a.ID, b.ID})
	if err != nil || len(cor.Edges) == 0 || cor.LengthM <= 0 || cor.FreeFlowS <= 0 {
		t.Fatalf("corridor %+v %v", cor, err)
	}
	t.Logf("steps %v; diff:\n%s\ncorridor %d edges %.0f m %.0f s", steps, diff, len(cor.Edges), cor.LengthM, cor.FreeFlowS)
}
