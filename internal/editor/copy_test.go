package editor

import (
	"testing"

	"traffic-studio/internal/importer"
)

// TestCopyDefinitions copies an intersection onto itself (identity) and
// onto every other intersection of the sample, reporting the mapping.
func TestCopyDefinitions(t *testing.T) {
	net := fixture(t)
	inters := importer.BuildIntersections(net)
	var src = -1
	for i, in := range inters {
		if in.Controllable && len(in.Stages) >= 3 && src < 0 {
			src = i
		}
	}
	if src < 0 {
		t.Skip("no multi-stage intersection")
	}
	self := CopyDefinitions(net, net, inters[src], inters[src], CopyOptions{}, true, za)
	if len(self.Problems) > 0 || len(self.Warnings) > 0 {
		t.Fatalf("identity copy: problems %v warnings %v", self.Problems, self.Warnings)
	}
	for i, g := range self.Intersection.SignalGroups {
		if len(g.Links) != len(inters[src].SignalGroups[i].Links) {
			t.Fatalf("group %s links %v vs %v", g.ID, g.Links, inters[src].SignalGroups[i].Links)
		}
	}
	clean := 0
	for i, in := range inters {
		if i == src || !in.Controllable {
			continue
		}
		r := CopyDefinitions(net, net, inters[src], in, CopyOptions{}, true, za)
		matched := 0
		for _, m := range r.Movements {
			if m.Group != "" {
				matched++
			}
		}
		if len(r.Problems) == 0 {
			clean++
		}
		t.Logf("%s -> %s: %d/%d movements matched, %d groups, %d stages, %d warnings, %d problems", inters[src].Name, in.Name, matched, len(in.Links), len(r.Intersection.SignalGroups), len(r.Intersection.Stages), len(r.Warnings), len(r.Problems))
	}
	// Rotating by 90° maps a 4-arm source onto itself rotated; the copy
	// stays valid when the target is symmetric enough, otherwise it
	// reports problems rather than producing an invalid model silently.
	rot := CopyDefinitions(net, net, inters[src], inters[src], CopyOptions{RotateDeg: 90}, true, za)
	t.Logf("rotated self copy: %d warnings, %d problems; %d clean copies", len(rot.Warnings), len(rot.Problems), clean)
}
