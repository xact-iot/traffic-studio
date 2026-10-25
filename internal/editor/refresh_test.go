package editor

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/testenv"
)

// TestRefreshFromOSM edits two roads, removes one of them from a new OSM
// snapshot, and checks the refresh keeps the other edit and reports the
// conflict (NET-07).
func TestRefreshFromOSM(t *testing.T) {
	e := testenv.Import(t)
	ctx := context.Background()
	ed := &Editor{Store: e.Store, Layout: e.Layout, Tools: e.Tools, Log: e.Log}
	n, _ := e.Store.GetNetwork(ctx, "default", "default", e.Network.ID)
	net, err := ed.readNet(n, 1)
	if err != nil {
		t.Fatal(err)
	}
	v1, _ := e.Store.GetVersion(ctx, n.ID, 1)
	inters, _ := e.Store.ListIntersections(ctx, v1.ID)
	signal := map[string]bool{}
	for _, in := range inters {
		for _, l := range in.Links {
			signal[l.FromEdge], signal[l.ToEdge] = true, true
		}
	}
	// Keep: an edge on a signal approach. Drop: a minor edge away from
	// signals, whose OSM way we delete.
	var keep, drop string
	wayOf := func(id string) string { return strings.TrimPrefix(strings.SplitN(id, "#", 2)[0], "-") }
	for _, edge := range net.NormalEdges() {
		if !regexp.MustCompile(`^-?\d+(#\d+)?$`).MatchString(edge.ID) {
			continue
		}
		if signal[edge.ID] && keep == "" {
			keep = edge.ID
		}
		if !signal[edge.ID] && drop == "" && len(edge.Lanes) == 1 && edge.Length() > 60 {
			drop = edge.ID
		}
	}
	if keep == "" || drop == "" || wayOf(keep) == wayOf(drop) {
		t.Fatalf("no suitable edges: %q %q", keep, drop)
	}
	patch := model.NetworkPatch{Edges: []model.EdgePatch{{ID: keep, SpeedMS: 8.33}, {ID: drop, SpeedMS: 5.5}}}
	if _, logTail, err := ed.ApplyPatch(ctx, n, patch, func(string, string, string) {}); err != nil {
		t.Fatalf("%v\n%s", err, logTail)
	}

	raw, err := os.ReadFile(testenv.SampleOSM(t))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?s)<way id="` + wayOf(drop) + `".*?</way>\n`)
	if !re.Match(raw) {
		t.Fatalf("way %s not in the sample", wayOf(drop))
	}
	snap := filepath.Join(t.TempDir(), "new.osm.xml")
	os.WriteFile(snap, re.ReplaceAll(raw, nil), 0o644)
	sum, size, _ := osm.Hash(snap)
	prov := osm.Provenance{Source: "upload", RetrievedAt: time.Now().UTC(), SHA256: sum, Bytes: size}
	var steps []string
	res, logTail, err := ed.Refresh(ctx, n, snap, prov, func(name, state, detail string) { steps = append(steps, name+":"+state+" "+detail) })
	if err != nil {
		t.Fatalf("%v\n%s", err, logTail)
	}
	if len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0], drop) || res.Reapplied != 1 {
		t.Fatalf("conflicts %v reapplied %d", res.Conflicts, res.Reapplied)
	}
	after, _ := ed.readNet(n, res.Version.Number)
	if after.Edges[drop] != nil {
		t.Fatal("removed road still present")
	}
	if got := after.Edges[keep].Lanes[0].Speed; got < 8.3 || got > 8.4 {
		t.Fatalf("kept edit lost: speed %.2f", got)
	}
	if !strings.Contains(strings.Join(res.Diff, "\n"), drop) || res.Version.SourceFile == "" {
		t.Fatalf("diff %v source %q", res.Diff, res.Version.SourceFile)
	}
	// A later road edit applies to the refreshed base, not the original.
	if _, logTail, err := ed.ApplyPatch(ctx, n, model.NetworkPatch{Edges: []model.EdgePatch{{ID: keep, SpeedMS: 11.1}}}, func(string, string, string) {}); err != nil {
		t.Fatalf("%v\n%s", err, logTail)
	}
	if again, _ := ed.readNet(n, res.Version.Number); again.Edges[drop] != nil {
		t.Fatal("patch after refresh used the original base")
	}
	t.Logf("steps %v\nconflicts %v\ndiff %d lines", steps, res.Conflicts, len(res.Diff))
}
