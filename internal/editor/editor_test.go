package editor

import (
	"compress/gzip"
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
