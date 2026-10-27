package editor

import (
	"compress/gzip"
	"math"
	"os"
	"strings"
	"testing"

	"traffic-studio/internal/model"
	"traffic-studio/internal/signal"
	"traffic-studio/internal/sumonet"
)

func fixture(t testing.TB) *sumonet.Network {
	t.Helper()
	f, err := os.Open("../../testdata/networks/rondebosch/network.net.xml.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, _ := gzip.NewReader(f)
	n, err := sumonet.Read(gz)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

var za = model.TimingDefaults{AmberS: 4, AllRedMinS: 1, MinGreenS: 5, PedWalkMinS: 1, PedClearanceMinS: 5, PedWalkingSpeedMPS: 1.2}

func TestImportedIntersectionsValidate(t *testing.T) {
	net := fixture(t)
	checked := 0
	for _, id := range net.TLOrder {
		in, err := signal.Convert(net, id)
		if err != nil {
			continue
		}
		in.Name = "X"
		if errs := Validate(net, &in, za); len(errs) > 0 {
			t.Errorf("%s: %v", id, errs)
		}
		// Recomputed green states keep the protected/permissive split
		// valid (no conflicting protected movements).
		GreenStates(net, &in, true)
		if errs := StageConflicts(net, &in); len(errs) > 0 {
			t.Errorf("%s recomputed: %v", id, errs)
		}
		checked++
	}
	if checked < 5 {
		t.Fatalf("only %d intersections checked", checked)
	}
}

func TestValidateCatchesErrors(t *testing.T) {
	net := fixture(t)
	in, _ := signal.Convert(net, "21320956")
	in.Name = "Main / 2nd"
	// Put every group in one stage: conflicting through movements.
	var all []string
	for _, g := range in.SignalGroups {
		all = append(all, g.ID)
	}
	in.Stages = append(in.Stages, model.Stage{ID: "SX", Groups: all, MinGreenS: 2, DemandDependent: true})
	GreenStates(net, &in, true)
	in.SignalGroups[0].Links = in.SignalGroups[0].Links[1:] // orphan a movement
	in.Detectors = append(in.Detectors, model.Detector{ID: "bad", Type: "e1", Purpose: "stop_line", Lane: "nope"})
	in.Plans[0].Stages = append(in.Plans[0].Stages, model.PlanStage{Stage: "S9", GreenS: 10})
	errs := strings.Join(Validate(net, &in, za), "\n")
	for _, want := range []string{"conflicting movements", "belongs to no signal group", "below the region minimum", "needs at least one demand detector", "does not exist", "unknown stage S9"} {
		if !strings.Contains(errs, want) {
			t.Errorf("missing %q in:\n%s", want, errs)
		}
	}
}

func TestMergePatchKeepsEarlierRoadEdits(t *testing.T) {
	name := "Bree Street"
	base := &model.NetworkPatch{Edges: []model.EdgePatch{{ID: "e1", NumLanes: 2, Name: &name, Lanes: []model.LanePatch{{Index: 0, WidthM: 3.2}}}}}
	got := MergePatch(base, model.NetworkPatch{Edges: []model.EdgePatch{{ID: "e1", SpeedMS: 11.11, Lanes: []model.LanePatch{{Index: 0, Allow: []string{"bus"}}, {Index: 1, WidthM: 3.2}}}}})
	e := got.Edges[0]
	if len(got.Edges) != 1 || e.NumLanes != 2 || e.SpeedMS != 11.11 || e.Name == nil || *e.Name != name {
		t.Fatalf("road fields not merged: %+v", e)
	}
	if len(e.Lanes) != 2 || e.Lanes[0].WidthM != 3.2 || strings.Join(e.Lanes[0].Allow, " ") != "bus" || e.Lanes[1].WidthM != 3.2 {
		t.Fatalf("lane edits not merged: %+v", e.Lanes)
	}
	if base.Edges[0].SpeedMS != 0 || len(base.Edges[0].Lanes) != 1 {
		t.Fatalf("base patch was modified: %+v", base.Edges[0])
	}
	// Reducing the lane count drops edits of lanes that no longer exist.
	got = MergePatch(got, model.NetworkPatch{Edges: []model.EdgePatch{{ID: "e1", NumLanes: 1}}})
	if e := got.Edges[0]; e.NumLanes != 1 || len(e.Lanes) != 1 || e.Lanes[0].Index != 0 {
		t.Fatalf("lane edits beyond the lane count kept: %+v", e)
	}
}

func TestFitDetectorsKeepsDetectorsOnTheirLane(t *testing.T) {
	net := fixture(t)
	var lane *sumonet.Lane
	for _, l := range net.Lanes {
		if !strings.HasPrefix(l.ID, ":") && l.Length > 30 {
			lane = l
			break
		}
	}
	dets := []model.Detector{
		{ID: "fits", Lane: lane.ID, PosM: 5, LengthM: 10},
		{ID: "overhangs", Lane: lane.ID, PosM: lane.Length - 15, LengthM: 20},
		{ID: "loop past the end", Lane: lane.ID, PosM: lane.Length + 2},
		{ID: "longer than the lane", Lane: lane.ID, PosM: 0, LengthM: lane.Length + 5},
	}
	got := fitDetectors(net, dets)
	if got[0] != dets[0] {
		t.Fatalf("a detector that fits was changed: %+v", got[0])
	}
	for _, d := range got[1:] {
		if d.PosM < 0 || d.PosM+d.LengthM > lane.Length+0.01 {
			t.Fatalf("%s still does not fit on a %.1f m lane: pos %.1f length %.1f", d.ID, lane.Length, d.PosM, d.LengthM)
		}
	}
	if got[1].LengthM != 20 || math.Abs(got[1].PosM+got[1].LengthM-(lane.Length-0.5)) > 0.06 {
		t.Fatalf("an overhanging stop-line zone should keep its length and end 0.5 m before the lane end: %+v", got[1])
	}
}
