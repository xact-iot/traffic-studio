package promote

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"traffic-studio/internal/editor"
	"traffic-studio/internal/files"
	"traffic-studio/internal/model"
	"traffic-studio/internal/store"
	"traffic-studio/internal/testenv"
)

// TestPromotion exports a scenario with its dependencies from one
// installation and applies it to another: dry run, apply, unchanged on a
// second dry run, a changed scenario, a conflict, all-or-nothing failure
// and rollback (PRM-01..07).
func TestPromotion(t *testing.T) {
	src := testenv.Import(t)
	ctx := context.Background()
	const ten, sc = "default", "default"
	// Source: an adapter used by the scenario and a template.
	a := &model.Adapter{ID: "scats-bridge", Tenant: ten, Name: "SCATS bridge", Enabled: true, KeyHint: "abcd"}
	if err := src.Store.SaveAdapter(ctx, a, "hash-of-secret-key"); err != nil {
		t.Fatal(err)
	}
	scen, _ := src.Store.GetScenario(ctx, ten, sc, src.Network.DefaultScenario)
	scen.Control.Default = "scats-bridge"
	if err := src.Store.UpdateScenario(ctx, scen, scen.Revision); err != nil {
		t.Fatal(err)
	}
	tpl := &model.IncidentTemplate{Tenant: ten, Scope: sc, Name: "Match day closure", Incident: model.Incident{Type: model.IncRoadClosure, DurationS: 3600}}
	if err := src.Store.SaveIncidentTemplate(ctx, tpl, 0); err != nil {
		t.Fatal(err)
	}
	srcP := &Promoter{Store: src.Store, Layout: src.Layout, Installation: "test", ServiceVersion: "1.0", SUMOVersion: "1.28.0"}

	// Target: an empty installation.
	dstDir := t.TempDir()
	dstStore, err := store.Open(ctx, "sqlite:"+filepath.Join(dstDir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dstStore.Close()
	dst := &Promoter{Store: dstStore, Layout: files.Layout{Root: filepath.Join(dstDir, "data")}, Installation: "prod", ServiceVersion: "1.0", SUMOVersion: "1.28.0"}

	export := func(name string) (*Manifest, string) {
		t.Helper()
		out := filepath.Join(t.TempDir(), name+".tspkg")
		m, err := srcP.Export(ctx, ten, sc, "admin", Selection{ScenarioIDs: []string{scen.ID}, AllTemplates: true}, out)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		got, err := Extract(out, dir, 1<<32)
		if err != nil {
			t.Fatal(err)
		}
		if got.Checksum != m.Checksum {
			t.Fatal("checksum changed")
		}
		return got, dir
	}
	newRec := func(m *Manifest) *model.Promotion {
		r := &model.Promotion{Tenant: ten, Scope: sc, Direction: "import", State: "uploaded", Checksum: m.Checksum, Installation: m.Installation}
		dstStore.SavePromotion(ctx, r)
		return r
	}
	statuses := func(r *Report) map[string]string {
		out := map[string]string{}
		for _, it := range r.Items {
			out[it.Kind+":"+it.Name] = it.Status
		}
		return out
	}

	m1, dir1 := export("p1")
	kinds := map[string]int{}
	for _, o := range m1.Objects {
		kinds[o.Kind]++
	}
	if kinds[KindNetwork] != 1 || kinds[KindVersion] != 1 || kinds[KindScenario] != 1 || kinds[KindTemplate] != 1 || kinds[KindProfile] != 1 || kinds[KindAdapter] != 1 {
		t.Fatalf("objects %v", kinds)
	}
	for name := range m1.Files {
		if raw, _ := os.ReadFile(filepath.Join(dir1, name)); len(raw) > 0 && filepath.Ext(name) == ".json" && contains(string(raw), "hash-of-secret-key") {
			t.Fatal("secret exported")
		}
	}
	rep, err := dst.DryRun(ctx, ten, sc, dir1, m1)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Counts[StatusNew] != 5 || rep.Counts[StatusUnchanged] != 1 || len(rep.MissingSecrets) != 1 || !rep.CanApply {
		t.Fatalf("first dry run %+v", rep)
	}
	if n, _ := dstStore.ListNetworks(ctx, ten, sc); len(n) != 0 {
		t.Fatal("dry run changed the target")
	}
	rec1 := newRec(m1)
	if _, err := dst.Apply(ctx, rec1, dir1, m1, "admin", false); err != nil {
		t.Fatal(err)
	}
	got, err := dstStore.GetScenario(ctx, ten, sc, scen.ID)
	if err != nil || got.VersionNumber != 1 {
		t.Fatalf("scenario %v %+v", err, got)
	}
	if p, err := dst.Layout.Resolve(ten, sc, got.NetworkID, got.Demand.RoutesFile); err != nil {
		t.Fatal(err)
	} else if _, err := os.Stat(p); err != nil {
		t.Fatal("routes file missing: ", err)
	}
	if ad, hash, err := dstStore.GetAdapter(ctx, ten, "scats-bridge"); err != nil || ad.Enabled || hash == "hash-of-secret-key" {
		t.Fatalf("adapter %+v %q %v", ad, hash, err)
	}
	rep, _ = dst.DryRun(ctx, ten, sc, dir1, m1)
	if rep.Counts[StatusUnchanged] != len(rep.Items) {
		t.Fatalf("second dry run %v", statuses(rep))
	}

	// Source changes: an intersection edit published as version 2 and a
	// scenario on it with a new description.
	ed := &editor.Editor{Store: src.Store, Layout: src.Layout, Tools: src.Tools, Log: src.Log}
	n, _ := src.Store.GetNetwork(ctx, ten, sc, src.Network.ID)
	v1, _ := src.Store.GetVersion(ctx, n.ID, 1)
	inters, _ := src.Store.ListIntersections(ctx, v1.ID)
	in := inters[0]
	in.Name = "Renamed for promotion"
	if _, err := ed.SaveIntersection(ctx, n, in, true, model.Profiles["za"].Timing); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ed.Publish(ctx, n, true); err != nil {
		t.Fatal(err)
	}
	scen, _ = src.Store.GetScenario(ctx, ten, sc, scen.ID)
	scen.Description = "Peak hour, promoted"
	src.Store.UpdateScenario(ctx, scen, scen.Revision)
	m2, dir2 := export("p2")
	rep, _ = dst.DryRun(ctx, ten, sc, dir2, m2)
	st := statuses(rep)
	if st[KindScenario+":"+scen.Name] != StatusChanged || st[KindVersion+":"+n.Name+" version 2"] != StatusNew {
		t.Fatalf("third dry run %v", st)
	}
	for _, it := range rep.Items {
		t.Logf("%s %s: %s %v %s", it.Kind, it.Name, it.Status, it.Diff, it.Note)
	}

	// A local change on the target makes the scenario a conflict.
	local, _ := dstStore.GetScenario(ctx, ten, sc, scen.ID)
	local.Description = "Edited in production"
	dstStore.UpdateScenario(ctx, local, local.Revision)
	rep, _ = dst.DryRun(ctx, ten, sc, dir2, m2)
	if statuses(rep)[KindScenario+":"+scen.Name] != StatusConflict || rep.CanApply {
		t.Fatalf("conflict not found %v", statuses(rep))
	}
	rec2 := newRec(m2)
	if _, err := dst.Apply(ctx, rec2, dir2, m2, "admin", false); !errors.Is(err, ErrConflicts) {
		t.Fatalf("applied with conflicts: %v", err)
	}
	// All or nothing: a blocked version directory fails the apply after
	// files were written, and nothing remains.
	blocker := dst.Layout.Version(ten, sc, n.ID, 2)
	os.MkdirAll(blocker, 0o750)
	if _, err := dst.Apply(ctx, rec2, dir2, m2, "admin", true); err == nil {
		t.Fatal("apply should fail")
	}
	os.RemoveAll(blocker)
	if tn, _ := dstStore.GetNetwork(ctx, ten, sc, n.ID); tn.ActiveVersion != 1 {
		t.Fatal("failed apply changed the network")
	}
	if cur, _ := dstStore.GetScenario(ctx, ten, sc, scen.ID); cur.Description != "Edited in production" {
		t.Fatal("failed apply changed the scenario")
	}
	if _, err := dst.Apply(ctx, rec2, dir2, m2, "admin", true); err != nil {
		t.Fatal(err)
	}
	cur, _ := dstStore.GetScenario(ctx, ten, sc, scen.ID)
	tn, _ := dstStore.GetNetwork(ctx, ten, sc, n.ID)
	if cur.Description != "Peak hour, promoted" || cur.VersionNumber != 2 || tn.ActiveVersion != 2 {
		t.Fatalf("after apply: %q v%d active %d", cur.Description, cur.VersionNumber, tn.ActiveVersion)
	}

	// Roll back the second, then the first promotion.
	if err := dst.Rollback(ctx, rec1, "admin"); err == nil {
		t.Fatal("rolled back under a later promotion")
	}
	if err := dst.Rollback(ctx, rec2, "admin"); err != nil {
		t.Fatal(err)
	}
	cur, _ = dstStore.GetScenario(ctx, ten, sc, scen.ID)
	tn, _ = dstStore.GetNetwork(ctx, ten, sc, n.ID)
	if cur.Description != "Edited in production" || cur.VersionNumber != 1 || tn.ActiveVersion != 1 {
		t.Fatalf("after rollback: %q v%d active %d", cur.Description, cur.VersionNumber, tn.ActiveVersion)
	}
	if err := dst.Rollback(ctx, rec1, "admin"); err != nil {
		t.Fatal(err)
	}
	if list, _ := dstStore.ListNetworks(ctx, ten, sc); len(list) != 0 {
		t.Fatal("network not removed")
	}
	if _, _, err := dstStore.GetAdapter(ctx, ten, "scats-bridge"); err == nil {
		t.Fatal("adapter not removed")
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

