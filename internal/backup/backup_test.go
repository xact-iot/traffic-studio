package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"traffic-studio/internal/model"
	"traffic-studio/internal/store"
)

// Cross-database tests need an empty PostgreSQL database that the tests may
// drop and recreate tables in, for example
// TRAFFIC_TEST_POSTGRES_URL=postgres://user:pass@localhost:5432/traffic_backup_test
func postgresURL(t *testing.T) string {
	u := os.Getenv("TRAFFIC_TEST_POSTGRES_URL")
	if u == "" {
		t.Skip("TRAFFIC_TEST_POSTGRES_URL not set")
	}
	db, postgres, err := store.OpenRaw(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := clearDatabase(context.Background(), db, postgres); err != nil {
		t.Fatal(err)
	}
	return u
}

func sqliteURL(t *testing.T) string {
	return "sqlite:" + filepath.Join(t.TempDir(), "traffic.db")
}

type fixture struct {
	network, pinnedRun, unpinnedRun string
}

const tenant, scope = "default", "default"

// seed creates a network with a version, a scenario, a pinned and an
// unpinned run, and the files the service would have written for them.
func seed(t *testing.T, dsn, dataDir string) fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	n := &model.Network{Tenant: tenant, Scope: scope, Name: "Harbour, \"north\"\nside", Description: "multi-line\ndescription"}
	must(t, st.CreateNetwork(ctx, n))
	v := &model.NetworkVersion{NetworkID: n.ID, Number: 1, State: "ready"}
	must(t, st.SaveVersion(ctx, v, []model.Intersection{{ID: "j1", TLID: "tl1", Name: "Main & 1st"}}))
	sc := &model.Scenario{Tenant: tenant, Scope: scope, NetworkID: n.ID, Name: "AM peak", VersionNumber: 1}
	must(t, st.CreateScenario(ctx, sc))
	end := time.Now().UTC()
	pinned := &model.Run{Tenant: tenant, Scope: scope, NetworkID: n.ID, ScenarioID: sc.ID, State: "completed", EndedAt: &end}
	unpinned := &model.Run{Tenant: tenant, Scope: scope, NetworkID: n.ID, ScenarioID: sc.ID, State: "completed", EndedAt: &end}
	running := &model.Run{Tenant: tenant, Scope: scope, NetworkID: n.ID, ScenarioID: sc.ID, State: "running"}
	for _, r := range []*model.Run{pinned, unpinned, running} {
		must(t, st.SaveRun(ctx, r))
	}
	must(t, st.PinRun(ctx, tenant, scope, pinned.ID, true))
	must(t, st.AddRunEvent(ctx, pinned.ID, &model.RunEvent{Kind: "info", Message: "started"}))
	must(t, st.Audit(ctx, tenant, scope, "alice", "create_network", n.ID, "ok", ""))
	must(t, st.SaveAdapter(ctx, &model.Adapter{ID: "ctl", Tenant: tenant, Name: "Controller", Enabled: true}, "hash"))

	files := map[string]string{
		"networks/" + n.ID + "/source/source.osm.xml":                            "<osm/>",
		"networks/" + n.ID + "/versions/1/network.net.xml":                       "<net/>",
		"networks/" + n.ID + "/runs/" + pinned.ID + "/run.json":                  "{}",
		"networks/" + n.ID + "/runs/" + pinned.ID + "/outputs/tripinfo.xml.gz":   "pinned output",
		"networks/" + n.ID + "/runs/" + unpinned.ID + "/run.json":                "{}",
		"networks/" + n.ID + "/runs/" + unpinned.ID + "/outputs/tripinfo.xml.gz": "unpinned output",
		"networks/" + n.ID + "/runs/" + unpinned.ID + "/outputs/statistics.xml":  "unpinned stats",
		"networks/" + n.ID + "/runs/" + running.ID + "/sumo.log":                 "log",
		"networks/" + n.ID + "/versions/1/geometry.json.gz.tmp":                  "partial write",
		"packages/p1.tspkg.d/manifest.json":                                      "{}",
		"uploads/counts.csv":                                                     "a,b\n1,2\n",
	}
	for rel, content := range files {
		p := filepath.Join(dataDir, tenant, scope, filepath.FromSlash(rel))
		must(t, os.MkdirAll(filepath.Dir(p), 0o750))
		must(t, os.WriteFile(p, []byte(content), 0o640))
	}
	return fixture{network: n.ID, pinnedRun: pinned.ID, unpinnedRun: unpinned.ID}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// dump returns every row of the service's tables, normalised for comparison
// across database types.
func dump(t *testing.T, dsn string) map[string][]string {
	t.Helper()
	ctx := context.Background()
	db, _, err := store.OpenRaw(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	out := map[string][]string{}
	for _, table := range tables {
		rows, err := db.QueryContext(ctx, `SELECT * FROM "`+table+`"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			must(t, rows.Scan(ptrs...))
			parts := make([]string, len(cols))
			for i, v := range vals {
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				parts[i] = fmt.Sprintf("%s=%v", cols[i], v)
			}
			out[table] = append(out[table], strings.Join(parts, "|"))
		}
		rows.Close()
		sort.Strings(out[table])
	}
	return out
}

func writeArchive(t *testing.T, opts Options) (string, *Manifest) {
	t.Helper()
	p := filepath.Join(t.TempDir(), FileName(time.Now()))
	f, err := os.Create(p)
	must(t, err)
	m, err := Write(context.Background(), opts, f)
	must(t, err)
	must(t, f.Close())
	return p, m
}

func restore(t *testing.T, dsn, dataDir, archive string) *RestoreResult {
	t.Helper()
	res, err := Restore(context.Background(), RestoreOptions{DatabaseURL: dsn, DataDir: dataDir, Keep: sqliteKeep(dsn)}, archive)
	must(t, err)
	return res
}

func sqliteKeep(dsn string) []string {
	p, ok := strings.CutPrefix(dsn, "sqlite:")
	if !ok {
		return nil
	}
	return []string{p, p + "-wal", p + "-shm"}
}

func checkFiles(t *testing.T, dataDir string, f fixture) {
	t.Helper()
	base := filepath.Join(dataDir, tenant, scope, "networks", f.network)
	for rel, want := range map[string]bool{
		"source/source.osm.xml":                              true,
		"versions/1/network.net.xml":                         true,
		"runs/" + f.pinnedRun + "/outputs/tripinfo.xml.gz":   true,
		"runs/" + f.unpinnedRun + "/run.json":                true,
		"runs/" + f.unpinnedRun + "/outputs/tripinfo.xml.gz": false,
		"versions/1/geometry.json.gz.tmp":                    false,
		"../../packages/p1.tspkg.d/manifest.json":            false,
		"../../uploads/counts.csv":                           true,
	} {
		_, err := os.Stat(filepath.Join(base, filepath.FromSlash(rel)))
		if got := err == nil; got != want {
			t.Errorf("%s present = %v, want %v", rel, got, want)
		}
	}
}

func roundTrip(t *testing.T, srcDSN, dstDSN string) {
	srcDir, dstDir := t.TempDir(), t.TempDir()
	f := seed(t, srcDSN, srcDir)
	archive, m := writeArchive(t, Options{DatabaseURL: srcDSN, DataDir: srcDir, AppVersion: "test", Exclude: sqliteKeep(srcDSN)})
	if len(m.Warnings) > 0 {
		t.Fatalf("unexpected warnings: %v", m.Warnings)
	}
	if m.RunsWithoutOutputs != 2 || m.Tables["runs"] != 3 || m.SchemaVersion != store.SchemaVersion() {
		t.Fatalf("manifest = %+v", m)
	}
	restore(t, dstDSN, dstDir, archive)
	want, got := dump(t, srcDSN), dump(t, dstDSN)
	for _, table := range tables {
		if strings.Join(want[table], "\n") != strings.Join(got[table], "\n") {
			t.Errorf("table %s differs:\nwant %q\ngot  %q", table, want[table], got[table])
		}
	}
	checkFiles(t, dstDir, f)

	// The restored database works with the service's own store.
	st, err := store.Open(context.Background(), dstDSN)
	must(t, err)
	defer st.Close()
	r, err := st.GetRun(context.Background(), tenant, scope, f.pinnedRun)
	must(t, err)
	if !r.Pinned || r.EndedAt == nil {
		t.Errorf("restored run = %+v", r)
	}
}

func TestRoundTripSQLite(t *testing.T) {
	roundTrip(t, sqliteURL(t), sqliteURL(t))
}

func TestSQLiteToPostgres(t *testing.T) {
	roundTrip(t, sqliteURL(t), postgresURL(t))
}

func TestPostgresToSQLite(t *testing.T) {
	roundTrip(t, postgresURL(t), sqliteURL(t))
}

// The default layout keeps the SQLite database inside the data directory.
func TestDatabaseInsideDataDir(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	srcDSN, dstDSN := "sqlite:"+filepath.Join(src, "traffic.db"), "sqlite:"+filepath.Join(dst, "traffic.db")
	f := seed(t, srcDSN, src)
	archive, _ := writeArchive(t, Options{DatabaseURL: srcDSN, DataDir: src, Exclude: sqliteKeep(srcDSN)})
	_, err := os.Stat(dst)
	must(t, err)
	seed(t, dstDSN, dst) // something to replace
	res := restore(t, dstDSN, dst, archive)
	checkFiles(t, dst, f)
	if want, got := dump(t, srcDSN), dump(t, dstDSN); fmt.Sprint(want) != fmt.Sprint(got) {
		t.Error("restored database differs from the source")
	}
	// The previous state is kept: the database as a backup, files moved.
	if _, _, err := Inspect(filepath.Join(res.SafetyDir, "database.tar.gz")); err != nil {
		t.Errorf("safety database backup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(res.SafetyDir, "files", tenant)); err != nil {
		t.Errorf("previous files not kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(res.SafetyDir, "files", "traffic.db")); err == nil {
		t.Error("the live database file was moved aside")
	}
	// A later backup leaves the safety directory out.
	_, m := writeArchive(t, Options{DatabaseURL: dstDSN, DataDir: dst, Exclude: sqliteKeep(dstDSN)})
	_, m2 := writeArchive(t, Options{DatabaseURL: srcDSN, DataDir: src, Exclude: sqliteKeep(srcDSN)})
	if m.Files != m2.Files {
		t.Errorf("backup after restore has %d files, want %d", m.Files, m2.Files)
	}
}

func TestDatabaseOnly(t *testing.T) {
	srcDSN, dstDSN, dstDir := sqliteURL(t), sqliteURL(t), t.TempDir()
	seed(t, srcDSN, t.TempDir())
	must(t, os.WriteFile(filepath.Join(dstDir, "keep.txt"), []byte("x"), 0o640))
	archive, m := writeArchive(t, Options{DatabaseURL: srcDSN})
	if m.IncludesFiles || m.Files != 0 {
		t.Fatalf("manifest = %+v", m)
	}
	if res := restore(t, dstDSN, dstDir, archive); res.SafetyDir != "" {
		t.Errorf("restore into an empty database kept %s", res.SafetyDir)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "keep.txt")); err != nil {
		t.Error("database-only restore touched the data directory")
	}
}

// A backup from an older release is restored with its own schema and then
// migrated, so data written before a migration is converted as usual.
func TestRestoreOlderSchema(t *testing.T) {
	ctx := context.Background()
	srcDSN, dstDSN := sqliteURL(t), sqliteURL(t)
	db, _, err := store.OpenRaw(ctx, srcDSN)
	must(t, err)
	must(t, store.MigrateTo(ctx, db, false, 16)) // before intersections were re-keyed
	for _, q := range []string{
		`INSERT INTO networks VALUES('n1','default','default','Old',1,'{}','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO network_versions VALUES('v1','n1',1,'ready','{}','2026-01-01T00:00:00Z')`,
		`INSERT INTO intersections VALUES('i1','v1','tl1','Main','{}')`,
	} {
		_, err := db.ExecContext(ctx, q)
		must(t, err)
	}
	db.Close()
	archive, m := writeArchive(t, Options{DatabaseURL: srcDSN})
	if m.SchemaVersion != 16 {
		t.Fatalf("schema version %d", m.SchemaVersion)
	}
	restore(t, dstDSN, t.TempDir(), archive)
	db, _, err = store.OpenRaw(ctx, dstDSN)
	must(t, err)
	defer db.Close()
	v, err := store.CurrentVersion(ctx, db, false)
	must(t, err)
	var name string
	must(t, db.QueryRowContext(ctx, `SELECT name FROM intersections WHERE version_id='v1' AND id='i1'`).Scan(&name))
	if v != store.SchemaVersion() || name != "Main" {
		t.Errorf("version %d, intersection %q", v, name)
	}
}

func TestDeletedDuringBackupWarns(t *testing.T) {
	dsn, dir := sqliteURL(t), t.TempDir()
	f := seed(t, dsn, dir)
	must(t, os.RemoveAll(filepath.Join(dir, tenant, scope, "networks", f.network)))
	_, m := writeArchive(t, Options{DatabaseURL: dsn, DataDir: dir})
	want := []string{"network " + f.network + " has no files", "pinned run " + f.pinnedRun + " has no outputs"}
	if fmt.Sprint(m.Warnings) != fmt.Sprint(want) {
		t.Errorf("warnings = %q, want %q", m.Warnings, want)
	}
}

func TestEmptyStringInNullableColumnRefused(t *testing.T) {
	ctx := context.Background()
	dsn := sqliteURL(t)
	seed(t, dsn, t.TempDir())
	db, _, err := store.OpenRaw(ctx, dsn)
	must(t, err)
	_, err = db.ExecContext(ctx, `UPDATE runs SET ended_at=''`)
	must(t, err)
	db.Close()
	_, err = Write(ctx, Options{DatabaseURL: dsn}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "empty string") {
		t.Fatalf("err = %v", err)
	}
}

// tables must list every table of the current schema, parents first.
func TestTablesMatchSchema(t *testing.T) {
	ctx := context.Background()
	db, _, err := store.OpenRaw(ctx, sqliteURL(t))
	must(t, err)
	defer db.Close()
	must(t, store.MigrateTo(ctx, db, false, store.SchemaVersion()))
	tx, err := db.BeginTx(ctx, nil)
	must(t, err)
	defer tx.Rollback()
	existing, err := existingTables(ctx, tx, false)
	must(t, err)
	delete(existing, "schema_migrations")
	pos := map[string]int{}
	for i, name := range tables {
		pos[name] = i
		if !existing[name] {
			t.Errorf("table %q is listed but not in the schema", name)
		}
		delete(existing, name)
	}
	for name := range existing {
		t.Errorf("table %q is missing from the backup table list", name)
	}
	for _, name := range tables {
		rows, err := tx.QueryContext(ctx, `SELECT "table" FROM pragma_foreign_key_list(?)`, name)
		must(t, err)
		for rows.Next() {
			var parent string
			must(t, rows.Scan(&parent))
			if pos[parent] >= pos[name] {
				t.Errorf("%s references %s, which must come first", name, parent)
			}
		}
		rows.Close()
	}
}

func archiveOf(t *testing.T, entries map[string]string, order ...string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range order {
		body := entries[name]
		must(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg}))
		_, err := tw.Write([]byte(body))
		must(t, err)
	}
	must(t, tw.Close())
	must(t, gz.Close())
	p := filepath.Join(t.TempDir(), "a.tar.gz")
	must(t, os.WriteFile(p, buf.Bytes(), 0o600))
	return p
}

func TestInspectRejects(t *testing.T) {
	manifest := func(schema int) string {
		b, _ := json.Marshal(Manifest{Format: formatName, FormatVersion: formatVersion, SchemaVersion: schema})
		return string(b)
	}
	schema := `{"tables":{"networks":{"columns":[{"name":"id","type":"TEXT"}]}}}`
	ok := map[string]string{schemaEntry: schema, tablesPrefix + "networks.csv": "id\nn1\n", manifestEntry: manifest(1)}
	if _, _, err := Inspect(archiveOf(t, ok, schemaEntry, tablesPrefix+"networks.csv", manifestEntry)); err != nil {
		t.Fatalf("valid archive rejected: %v", err)
	}
	cases := map[string]struct {
		entries map[string]string
		order   []string
		want    string
	}{
		"escaping path": {map[string]string{"files/../../etc/passwd": "x"}, []string{"files/../../etc/passwd"}, "unsafe path"},
		"safety dir":    {map[string]string{"files/.pre-restore-1/x": "x"}, []string{"files/.pre-restore-1/x"}, "unsafe path"},
		"unknown entry": {map[string]string{"evil.sh": "x"}, []string{"evil.sh"}, "unexpected entry"},
		"no manifest":   {ok, []string{schemaEntry, tablesPrefix + "networks.csv"}, "no manifest"},
		"newer schema": {map[string]string{schemaEntry: schema, tablesPrefix + "networks.csv": "id\n", manifestEntry: manifest(store.SchemaVersion() + 1)},
			[]string{schemaEntry, tablesPrefix + "networks.csv", manifestEntry}, "newer than this release"},
		"unknown table": {map[string]string{schemaEntry: `{"tables":{"users":{"columns":[{"name":"id","type":"TEXT"}]}}}`, tablesPrefix + "users.csv": "id\n", manifestEntry: manifest(1)},
			[]string{schemaEntry, tablesPrefix + "users.csv", manifestEntry}, "unknown table"},
		"missing table data": {map[string]string{schemaEntry: schema, manifestEntry: manifest(1)}, []string{schemaEntry, manifestEntry}, "no data for table"},
		"not a backup":       {map[string]string{manifestEntry: `{"format":"other"}`}, []string{manifestEntry}, "not a Traffic Studio backup"},
	}
	for name, c := range cases {
		_, _, err := Inspect(archiveOf(t, c.entries, c.order...))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}

// testdata/xact holds schema.json and a table CSV written by XACT's own
// backup code from a SQLite table with the same column types as this
// service. It checks that the two stay readable by each other.
func TestReadsXACTFormat(t *testing.T) {
	raw, err := os.ReadFile("testdata/xact/schema.json")
	must(t, err)
	var schema Schema
	must(t, json.Unmarshal(raw, &schema))
	must(t, validateSchema(&schema))
	ctx := context.Background()
	db, _, err := store.OpenRaw(ctx, sqliteURL(t))
	must(t, err)
	defer db.Close()
	must(t, store.MigrateTo(ctx, db, false, store.SchemaVersion()))
	tx, err := db.BeginTx(ctx, nil)
	must(t, err)
	defer tx.Rollback()
	must(t, loadTable(ctx, tx, false, "runs", schema.Tables["runs"], "testdata/xact/tables/runs.csv"))
	var ended sql.NullString
	var pinned int
	must(t, tx.QueryRowContext(ctx, `SELECT ended_at, pinned FROM runs WHERE id='r2'`).Scan(&ended, &pinned))
	if ended.Valid || pinned != 1 {
		t.Errorf("ended_at = %v, pinned = %d", ended, pinned)
	}
	// And what this package writes, XACT's schema rules accept.
	rows, err := tx.QueryContext(ctx, `SELECT * FROM runs ORDER BY id`)
	must(t, err)
	var buf bytes.Buffer
	_, err = writeCSV(rows, schema.Tables["runs"], &buf)
	rows.Close()
	must(t, err)
	want, err := os.ReadFile("testdata/xact/tables/runs.csv")
	must(t, err)
	if buf.String() != string(want) {
		t.Errorf("CSV differs from XACT's:\n%s\nwant\n%s", buf.String(), want)
	}
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		name := FileName(base.AddDate(0, 0, i))
		must(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
		must(t, os.WriteFile(filepath.Join(dir, name+".sha256"), nil, 0o600))
	}
	must(t, os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o600))
	removed, err := Prune(dir, 3)
	must(t, err)
	if len(removed) != 2 || !strings.Contains(removed[0], "20261001") || !strings.Contains(removed[1], "20261002") {
		t.Errorf("removed %v", removed)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 7 { // 3 backups, 3 checksums, notes.txt
		t.Errorf("%d entries left", len(entries))
	}
}
