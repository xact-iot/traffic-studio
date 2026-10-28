package editor

import (
	"os"
	"strings"
	"testing"

	"traffic-studio/internal/geo"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/model"
)

func reviewFixture(t *testing.T) (*model.Network, []model.Intersection) {
	area := model.Area{Type: "bbox", Ring: []geo.LonLat{{Lon: 18.462, Lat: -33.968}, {Lon: 18.480, Lat: -33.955}}}
	if err := area.Normalize(); err != nil {
		t.Fatal(err)
	}
	return &model.Network{Name: "Rondebosch", Area: area, DrivingSide: "left", Region: "za"}, importer.BuildIntersections(fixture(t))
}

func codes(fs []Finding) map[string]int {
	out := map[string]int{}
	for _, f := range fs {
		out[f.Code]++
	}
	return out
}

func TestReviewFindsBoundaryAndSignalProblems(t *testing.T) {
	net := fixture(t)
	n, inters := reviewFixture(t)
	// One signal with a short intergreen and without detectors.
	var target *model.Intersection
	for i := range inters {
		if inters[i].Controllable && len(inters[i].SignalGroups) >= 2 && len(inters[i].Detectors) > 0 {
			target = &inters[i]
			break
		}
	}
	a, b := target.SignalGroups[0].ID, target.SignalGroups[1].ID
	target.Intergreens = map[string]map[string]float64{a: {b: 2}}
	target.Detectors = nil
	fs := Review(net, n, model.HealthReport{}, inters, za, ReviewOptions{})
	c := codes(fs)
	t.Logf("%v", c)
	for _, want := range []string{"signal_near_boundary", "unverified", "no_detectors", "intergreen_below_clearance"} {
		if c[want] == 0 {
			t.Errorf("no %s finding", want)
		}
	}
	if c["unverified"] != len(inters) {
		t.Errorf("unverified %d of %d", c["unverified"], len(inters))
	}
	for i, f := range fs {
		if i > 0 && map[string]int{"error": 0, "warning": 1, "info": 2}[f.Severity] < map[string]int{"error": 0, "warning": 1, "info": 2}[fs[i-1].Severity] {
			t.Fatalf("findings not ordered by severity at %d", i)
		}
		if f.Intersection != target.ID {
			continue
		}
		switch f.Code {
		case "intergreen_below_clearance":
			if !strings.Contains(f.Message, a+"→"+b+" 2.0 s < 5.0 s") {
				t.Errorf("intergreen message: %s", f.Message)
			}
		case "no_detectors":
			if f.Fix == nil || len(f.Fix.Detectors) == 0 {
				t.Fatalf("no detector fix: %+v", f)
			}
			// The suggested detectors make a valid intersection.
			cp := *target
			cp.Intergreens = nil
			cp.Detectors = f.Fix.Detectors
			cp.Name = "X"
			if p := Validate(net, &cp, za); len(p) > 0 {
				t.Errorf("suggested detectors invalid: %v", p)
			}
		}
	}
	// A larger review distance reports more signals near the boundary; a
	// tiny area margin none.
	far := codes(Review(net, n, model.HealthReport{}, inters, za, ReviewOptions{NearBoundaryM: 400}))
	near := codes(Review(net, n, model.HealthReport{}, inters, za, ReviewOptions{NearBoundaryM: 1}))
	if far["signal_near_boundary"] <= c["signal_near_boundary"] || near["signal_near_boundary"] != 0 {
		t.Errorf("near boundary: 1 m %d, 100 m %d, 400 m %d", near["signal_near_boundary"], c["signal_near_boundary"], far["signal_near_boundary"])
	}
}

func TestReviewFlagsCloseSignalsAndTimingOverrides(t *testing.T) {
	net := fixture(t)
	n, inters := reviewFixture(t)
	inters[0].Timing = &model.TimingDefaults{AmberS: 3}
	// Move the second signal next to the first.
	inters[1].Lon, inters[1].Lat = inters[0].Lon+0.0001, inters[0].Lat
	fs := Review(net, n, model.HealthReport{}, inters, za, ReviewOptions{})
	var close *Finding
	for i := range fs {
		if fs[i].Code == "signals_close" && fs[i].Intersection == inters[0].ID {
			close = &fs[i]
		}
	}
	if close == nil || close.Fix == nil || close.Fix.Patch == nil || len(close.Fix.Patch.Junctions) < 2 || close.Fix.Patch.Junctions[0].TLCluster != inters[0].TLID {
		t.Fatalf("close signals: %+v", close)
	}
	if codes(fs)["timing_below_minimum"] != 1 {
		t.Errorf("timing override below minimum not reported")
	}
}

func TestApproaches(t *testing.T) {
	net := fixture(t)
	_, inters := reviewFixture(t)
	for _, in := range inters {
		if !in.Controllable {
			continue
		}
		aps := Approaches(net, &in)
		links := 0
		for _, a := range aps {
			if a.Edge == "" || len(a.Lanes) == 0 || len(a.Bound) != 2 {
				t.Fatalf("%s: approach %+v", in.Name, a)
			}
			for i, l := range a.Lanes {
				if l.FromKerb != l.Index+1 || len(l.Turns) == 0 || len(l.Groups) == 0 || (i > 0 && l.Index <= a.Lanes[i-1].Index) {
					t.Fatalf("%s: lane %+v", in.Name, l)
				}
				links += len(l.Links)
			}
		}
		if links != len(in.Links) {
			t.Fatalf("%s: %d of %d links in approaches", in.Name, links, len(in.Links))
		}
	}
}

func TestPatchDeletesEdges(t *testing.T) {
	p := MergePatch(&model.NetworkPatch{Edges: []model.EdgePatch{{ID: "a", NumLanes: 2}}}, model.NetworkPatch{Edges: []model.EdgePatch{{ID: "a", Delete: true}, {ID: "b", Delete: true}}})
	if len(p.Edges) != 2 || !p.Edges[0].Delete || !p.Edges[1].Delete {
		t.Fatalf("merge: %+v", p.Edges)
	}
	dir := t.TempDir()
	edg, _, _, err := writePatchFiles(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(edg)
	if !strings.Contains(string(raw), `<delete id="a"/>`) || strings.Contains(string(raw), `<edge id="a"`) {
		t.Fatalf("edge file:\n%s", raw)
	}
	if d := describePatch(model.NetworkPatch{Edges: []model.EdgePatch{{ID: "b", Delete: true}}}); len(d) != 1 || d[0] != "Edge b: removed" {
		t.Fatalf("describe: %v", d)
	}
}
