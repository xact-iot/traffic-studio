package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"traffic-studio/internal/model"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), "sqlite:"+filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestMigrationsIdempotent(t *testing.T) {
	dir := t.TempDir()
	dsn := "sqlite:" + filepath.Join(dir, "t.db")
	for i := 0; i < 2; i++ {
		s, err := Open(context.Background(), dsn)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		s.Close()
	}
}

func TestTenantIsolation(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	n := &model.Network{Tenant: "a", Scope: "default", Name: "Net"}
	if err := s.CreateNetwork(ctx, n); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetNetwork(ctx, "b", "default", n.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other tenant must not see the network: %v", err)
	}
	if _, err := s.GetNetwork(ctx, "a", "other", n.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other scope must not see the network: %v", err)
	}
	if list, _ := s.ListNetworks(ctx, "b", "default"); len(list) != 0 {
		t.Fatal("list leaked across tenants")
	}
	if err := s.DeleteNetwork(ctx, "b", "default", n.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other tenant must not delete: %v", err)
	}
	sc := &model.Scenario{Tenant: "a", Scope: "default", NetworkID: n.ID, Name: "S"}
	if err := s.CreateScenario(ctx, sc); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetScenario(ctx, "b", "default", sc.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("scenario leaked across tenants")
	}
	r := &model.Run{Tenant: "a", Scope: "default", NetworkID: n.ID, ScenarioID: sc.ID, State: model.RunRunning}
	if err := s.SaveRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRun(ctx, "b", "default", r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("run leaked across tenants")
	}
}

func TestNetworkRevisionConflict(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	n := &model.Network{Tenant: "t", Scope: "s", Name: "A"}
	if err := s.CreateNetwork(ctx, n); err != nil {
		t.Fatal(err)
	}
	stale := *n
	n.Name = "B"
	if err := s.UpdateNetwork(ctx, n, 1); err != nil {
		t.Fatal(err)
	}
	stale.Name = "C"
	if err := s.UpdateNetwork(ctx, &stale, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update must conflict: %v", err)
	}
	got, _ := s.GetNetwork(ctx, "t", "s", n.ID)
	if got.Name != "B" || got.Revision != 2 {
		t.Fatalf("got %+v", got)
	}
}

func TestScenarioRevisions(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	n := &model.Network{Tenant: "t", Scope: "s", Name: "N"}
	s.CreateNetwork(ctx, n)
	sc := &model.Scenario{Tenant: "t", Scope: "s", NetworkID: n.ID, Name: "AM", DurationS: 3600}
	if err := s.CreateScenario(ctx, sc); err != nil {
		t.Fatal(err)
	}
	sc.DurationS = 7200
	if err := s.UpdateScenario(ctx, sc, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateScenario(ctx, sc, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	old, err := s.GetScenarioRevision(ctx, "t", "s", sc.ID, 1)
	if err != nil || old.DurationS != 3600 {
		t.Fatalf("revision 1 must be preserved: %+v %v", old, err)
	}
	cur, _ := s.GetScenario(ctx, "t", "s", sc.ID)
	if cur.Revision != 2 || cur.DurationS != 7200 {
		t.Fatalf("current: %+v", cur)
	}
}

func TestVersionsAndIntersections(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	n := &model.Network{Tenant: "t", Scope: "s", Name: "N"}
	s.CreateNetwork(ctx, n)
	v := &model.NetworkVersion{NetworkID: n.ID, Number: 1, State: "published"}
	in := []model.Intersection{{TLID: "j1", Name: "A"}, {TLID: "j2", Name: "B"}}
	if err := s.SaveVersion(ctx, v, in); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListIntersections(ctx, v.ID)
	if err != nil || len(got) != 2 || got[0].VersionID != v.ID {
		t.Fatalf("%v %v", got, err)
	}
	v.State = "archived"
	if err := s.SaveVersion(ctx, v, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ListIntersections(ctx, v.ID); len(got) != 2 {
		t.Fatal("saving without intersections must keep them")
	}
	if err := s.DeleteNetwork(ctx, "t", "s", n.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ListIntersections(ctx, v.ID); len(got) != 0 {
		t.Fatal("intersections must be deleted with the network")
	}
}

func TestIdempotency(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, found, err := s.MutationResult(ctx, "u1", "r1", "h1"); found || err != nil {
		t.Fatal("unexpected stored result")
	}
	if err := s.SaveMutationResult(ctx, "u1", "r1", "h1", `{"ok":true}`); err != nil {
		t.Fatal(err)
	}
	res, found, err := s.MutationResult(ctx, "u1", "r1", "h1")
	if !found || err != nil || res != `{"ok":true}` {
		t.Fatal("stored result not returned")
	}
	if _, _, err := s.MutationResult(ctx, "u1", "r1", "different"); err == nil {
		t.Fatal("reused request ID with different content must fail")
	}
	if _, found, _ := s.MutationResult(ctx, "u2", "r1", "h1"); found {
		t.Fatal("request IDs are per actor")
	}
}

func TestRunEventsAndRetention(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	end := time.Now().Add(-100 * 24 * time.Hour)
	r := &model.Run{Tenant: "t", Scope: "s", NetworkID: "n", ScenarioID: "sc", State: model.RunCompleted, EndedAt: &end}
	if err := s.SaveRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := s.AddRunEvent(ctx, r.ID, &model.RunEvent{Kind: "info", Message: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	ev, _ := s.ListRunEvents(ctx, r.ID, 0)
	if len(ev) != 3 || ev[2].Seq != 3 {
		t.Fatalf("events %+v", ev)
	}
	expired, err := s.ExpiredRuns(ctx, time.Now().Add(-90*24*time.Hour))
	if err != nil || len(expired) != 1 {
		t.Fatalf("expired %v %v", expired, err)
	}
}

func TestPostgresPlaceholders(t *testing.T) {
	s := &Store{postgres: true}
	if got := s.q("SELECT ? , ?"); got != "SELECT $1 , $2" {
		t.Fatal(got)
	}
}
