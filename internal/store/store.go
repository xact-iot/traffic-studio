// Package store persists configuration, jobs, runs and audit records in the
// application's own database (STO-01): SQLite by default, PostgreSQL for
// production. It never shares XACT's database. Documents are stored as JSON
// so the schema can grow without disruptive migrations.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"traffic-studio/internal/ids"
	"traffic-studio/internal/model"
)

// ErrNotFound is returned when an object does not exist in this tenant/scope.
var ErrNotFound = errors.New("not found")

// ErrInUse is returned when an object cannot be deleted while others use it.
var ErrInUse = errors.New("in use")

// ErrConflict is returned when a revision check fails.
var ErrConflict = errors.New("revision conflict")

type Store struct {
	db       dbtx    // the database, or the transaction of a WithTx store
	root     *sql.DB // the database
	tx       *sql.Tx // set inside WithTx
	postgres bool
}

// dbtx is what *sql.DB and *sql.Tx have in common.
type dbtx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Open connects and applies migrations.
func Open(ctx context.Context, dsn string) (*Store, error) {
	db, postgres, err := OpenRaw(ctx, dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, root: db, postgres: postgres}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// OpenRaw connects without applying migrations, for backup and restore. It
// reports whether the database is PostgreSQL.
func OpenRaw(ctx context.Context, dsn string) (*sql.DB, bool, error) {
	var (
		db       *sql.DB
		err      error
		postgres bool
	)
	switch {
	case strings.HasPrefix(dsn, "sqlite:"):
		path := strings.TrimPrefix(dsn, "sqlite:")
		if path != ":memory:" {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return nil, false, err
			}
		}
		db, err = sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)")
		if err == nil && path == ":memory:" {
			db.SetMaxOpenConns(1)
		}
	case strings.HasPrefix(dsn, "postgres://"), strings.HasPrefix(dsn, "postgresql://"):
		db, err = sql.Open("pgx", dsn)
		postgres = true
	default:
		return nil, false, errors.New("unsupported database URL")
	}
	if err != nil {
		return nil, false, err
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, false, fmt.Errorf("database unavailable: %w", err)
	}
	return db, postgres, nil
}

func (s *Store) Close() error { return s.root.Close() }

// Ping checks database reachability for /ready.
func (s *Store) Ping(ctx context.Context) error { return s.root.PingContext(ctx) }

// q rewrites ? placeholders to $n for PostgreSQL.
func (s *Store) q(query string) string {
	if !s.postgres {
		return query
	}
	var b strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Migrations are forward-only and applied in order at startup (NFR-11).
var migrations = []string{
	`CREATE TABLE IF NOT EXISTS networks(
		id TEXT PRIMARY KEY, tenant TEXT NOT NULL, scope TEXT NOT NULL, name TEXT NOT NULL,
		revision BIGINT NOT NULL, data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
	`CREATE INDEX IF NOT EXISTS networks_scope ON networks(tenant, scope)`,
	`CREATE TABLE IF NOT EXISTS network_versions(
		id TEXT PRIMARY KEY, network_id TEXT NOT NULL REFERENCES networks(id) ON DELETE CASCADE, number INTEGER NOT NULL,
		state TEXT NOT NULL, data TEXT NOT NULL, created_at TEXT NOT NULL, UNIQUE(network_id, number))`,
	`CREATE TABLE IF NOT EXISTS intersections(
		id TEXT PRIMARY KEY, version_id TEXT NOT NULL REFERENCES network_versions(id) ON DELETE CASCADE,
		tl_id TEXT NOT NULL, name TEXT NOT NULL, data TEXT NOT NULL, UNIQUE(version_id, tl_id))`,
	`CREATE TABLE IF NOT EXISTS scenarios(
		id TEXT PRIMARY KEY, tenant TEXT NOT NULL, scope TEXT NOT NULL, network_id TEXT NOT NULL REFERENCES networks(id) ON DELETE CASCADE,
		name TEXT NOT NULL, revision BIGINT NOT NULL, data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS scenario_revisions(
		scenario_id TEXT NOT NULL REFERENCES scenarios(id) ON DELETE CASCADE, revision BIGINT NOT NULL, data TEXT NOT NULL,
		created_at TEXT NOT NULL, PRIMARY KEY(scenario_id, revision))`,
	`CREATE TABLE IF NOT EXISTS jobs(
		id TEXT PRIMARY KEY, tenant TEXT NOT NULL, scope TEXT NOT NULL, network_id TEXT NOT NULL, kind TEXT NOT NULL,
		state TEXT NOT NULL, data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS runs(
		id TEXT PRIMARY KEY, tenant TEXT NOT NULL, scope TEXT NOT NULL, network_id TEXT NOT NULL, scenario_id TEXT NOT NULL,
		state TEXT NOT NULL, pid INTEGER NOT NULL DEFAULT 0, pinned INTEGER NOT NULL DEFAULT 0, data TEXT NOT NULL,
		created_at TEXT NOT NULL, ended_at TEXT)`,
	`CREATE INDEX IF NOT EXISTS runs_scope ON runs(tenant, scope, network_id)`,
	`CREATE TABLE IF NOT EXISTS run_events(
		run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE, seq BIGINT NOT NULL, data TEXT NOT NULL,
		PRIMARY KEY(run_id, seq))`,
	`CREATE TABLE IF NOT EXISTS mutation_results(
		actor TEXT NOT NULL, request_id TEXT NOT NULL, request_hash TEXT NOT NULL, result TEXT NOT NULL,
		created_at TEXT NOT NULL, PRIMARY KEY(actor, request_id))`,
	`CREATE TABLE IF NOT EXISTS audit_log(
		id TEXT PRIMARY KEY, tenant TEXT NOT NULL, scope TEXT NOT NULL, actor TEXT NOT NULL, operation TEXT NOT NULL,
		object_id TEXT NOT NULL, outcome TEXT NOT NULL, detail TEXT NOT NULL, created_at TEXT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS uploads(
		id TEXT PRIMARY KEY, tenant TEXT NOT NULL, scope TEXT NOT NULL, filename TEXT NOT NULL, path TEXT NOT NULL,
		size BIGINT NOT NULL, sha256 TEXT NOT NULL, created_by TEXT NOT NULL, created_at TEXT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS adapters(
		tenant TEXT NOT NULL, id TEXT NOT NULL, key_hash TEXT NOT NULL, data TEXT NOT NULL,
		created_at TEXT NOT NULL, PRIMARY KEY(tenant, id))`,
	`CREATE TABLE IF NOT EXISTS batches(
		id TEXT PRIMARY KEY, tenant TEXT NOT NULL, scope TEXT NOT NULL, network_id TEXT NOT NULL,
		state TEXT NOT NULL, data TEXT NOT NULL, created_at TEXT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS comparisons(
		id TEXT PRIMARY KEY, tenant TEXT NOT NULL, scope TEXT NOT NULL, network_id TEXT NOT NULL,
		data TEXT NOT NULL, created_at TEXT NOT NULL)`,
	// Intersection IDs stay the same across network versions, so they are
	// keyed by version and ID.
	`CREATE TABLE IF NOT EXISTS intersections2(
		id TEXT NOT NULL, version_id TEXT NOT NULL REFERENCES network_versions(id) ON DELETE CASCADE,
		tl_id TEXT NOT NULL, name TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(version_id, id), UNIQUE(version_id, tl_id))`,
	`INSERT INTO intersections2(id, version_id, tl_id, name, data) SELECT id, version_id, tl_id, name, data FROM intersections`,
	`DROP TABLE intersections`,
	`ALTER TABLE intersections2 RENAME TO intersections`,
	`CREATE TABLE IF NOT EXISTS incident_templates(
		tenant TEXT NOT NULL, scope TEXT NOT NULL, id TEXT NOT NULL, revision BIGINT NOT NULL, data TEXT NOT NULL,
		updated_at TEXT NOT NULL, PRIMARY KEY(tenant, scope, id))`,
	`CREATE TABLE IF NOT EXISTS promotions(
		id TEXT PRIMARY KEY, tenant TEXT NOT NULL, scope TEXT NOT NULL, state TEXT NOT NULL, data TEXT NOT NULL,
		created_at TEXT NOT NULL)`,
}

func (s *Store) migrate(ctx context.Context) error {
	return MigrateTo(ctx, s.root, s.postgres, len(migrations))
}

// SchemaVersion is the schema version this release migrates to.
func SchemaVersion() int { return len(migrations) }

// CurrentVersion returns the schema version of db, 0 for an empty database.
func CurrentVersion(ctx context.Context, db *sql.DB, postgres bool) (int, error) {
	var exists bool
	q := `SELECT COUNT(*) > 0 FROM sqlite_master WHERE type='table' AND name='schema_migrations'`
	if postgres {
		q = `SELECT COUNT(*) > 0 FROM information_schema.tables WHERE table_schema=current_schema() AND table_name='schema_migrations'`
	}
	if err := db.QueryRowContext(ctx, q).Scan(&exists); err != nil || !exists {
		return 0, err
	}
	var current int
	err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&current)
	return current, err
}

// MigrateTo applies migrations up to and including version target. Restore
// uses it to rebuild the schema a backup was taken with before loading data.
func MigrateTo(ctx context.Context, db *sql.DB, postgres bool, target int) error {
	if target < 0 || target > len(migrations) {
		return fmt.Errorf("database schema version %d is newer than this release (%d); upgrade the service", target, len(migrations))
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations(version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("create migrations table: %w", err)
	}
	var current int
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&current); err != nil {
		return err
	}
	if current > len(migrations) {
		return fmt.Errorf("database schema version %d is newer than this release (%d); upgrade the service", current, len(migrations))
	}
	insert := (&Store{postgres: postgres}).q(`INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`)
	for i := current; i < target; i++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, insert, i+1, now()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func encode(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

// Tx runs fn in a transaction; inside WithTx it joins the outer one.
func (s *Store) Tx(ctx context.Context, fn func(*sql.Tx) error) error {
	if s.tx != nil {
		return fn(s.tx)
	}
	tx, err := s.root.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// WithTx runs fn with a store whose every method works in one
// transaction, committed only when fn succeeds (PRM-06).
func (s *Store) WithTx(ctx context.Context, fn func(*Store) error) error {
	if s.tx != nil {
		return fn(s)
	}
	tx, err := s.root.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	inner := &Store{db: tx, root: s.root, tx: tx, postgres: s.postgres}
	if err := fn(inner); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ---- Networks ----

func (s *Store) CreateNetwork(ctx context.Context, n *model.Network) error {
	if n.ID == "" {
		n.ID = ids.New()
	}
	t := time.Now().UTC()
	n.CreatedAt, n.UpdatedAt, n.Revision = t, t, 1
	data, err := encode(n)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.q(`INSERT INTO networks(id, tenant, scope, name, revision, data, created_at, updated_at) VALUES(?,?,?,?,?,?,?,?)`),
		n.ID, n.Tenant, n.Scope, n.Name, n.Revision, data, t.Format(time.RFC3339Nano), t.Format(time.RFC3339Nano))
	return err
}

// UpdateNetwork saves n. When expectRevision > 0 it must match the stored revision.
func (s *Store) UpdateNetwork(ctx context.Context, n *model.Network, expectRevision int64) error {
	t := time.Now().UTC()
	prev := n.Revision
	n.Revision++
	n.UpdatedAt = t
	data, err := encode(n)
	if err != nil {
		return err
	}
	query := `UPDATE networks SET name=?, revision=?, data=?, updated_at=? WHERE id=? AND tenant=? AND scope=?`
	args := []any{n.Name, n.Revision, data, t.Format(time.RFC3339Nano), n.ID, n.Tenant, n.Scope}
	if expectRevision > 0 {
		query += ` AND revision=?`
		args = append(args, expectRevision)
	} else {
		query += ` AND revision=?`
		args = append(args, prev)
	}
	res, err := s.db.ExecContext(ctx, s.q(query), args...)
	if err != nil {
		return err
	}
	if c, _ := res.RowsAffected(); c == 0 {
		n.Revision = prev
		return ErrConflict
	}
	return nil
}

func (s *Store) GetNetwork(ctx context.Context, tenant, scope, id string) (*model.Network, error) {
	var data string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT data FROM networks WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var n model.Network
	if err := json.Unmarshal([]byte(data), &n); err != nil {
		return nil, err
	}
	n.Tenant, n.Scope = tenant, scope
	return &n, nil
}

func (s *Store) ListNetworks(ctx context.Context, tenant, scope string) ([]model.Network, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT data FROM networks WHERE tenant=? AND scope=? ORDER BY name`), tenant, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Network{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var n model.Network
		if err := json.Unmarshal([]byte(data), &n); err != nil {
			return nil, err
		}
		n.Tenant, n.Scope = tenant, scope
		out = append(out, n)
	}
	return out, rows.Err()
}

// NetworkNames returns all network device names in the tenant/scope.
func (s *Store) NetworkNames(ctx context.Context, tenant, scope string) (map[string]bool, error) {
	list, err := s.ListNetworks(ctx, tenant, scope)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, n := range list {
		out[n.DeviceName] = true
	}
	return out, nil
}

func (s *Store) DeleteNetwork(ctx context.Context, tenant, scope, id string) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM run_events WHERE run_id IN (SELECT id FROM runs WHERE network_id=? AND tenant=? AND scope=?)`,
			`DELETE FROM runs WHERE network_id=? AND tenant=? AND scope=?`,
			`DELETE FROM jobs WHERE network_id=? AND tenant=? AND scope=?`,
			`DELETE FROM scenario_revisions WHERE scenario_id IN (SELECT id FROM scenarios WHERE network_id=? AND tenant=? AND scope=?)`,
			`DELETE FROM scenarios WHERE network_id=? AND tenant=? AND scope=?`,
			`DELETE FROM intersections WHERE version_id IN (SELECT v.id FROM network_versions v JOIN networks n ON n.id=v.network_id WHERE n.id=? AND n.tenant=? AND n.scope=?)`,
			`DELETE FROM network_versions WHERE network_id IN (SELECT id FROM networks WHERE id=? AND tenant=? AND scope=?)`,
		} {
			if _, err := tx.ExecContext(ctx, s.q(q), id, tenant, scope); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, s.q(`DELETE FROM networks WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ---- Versions and intersections ----

// SaveVersion stores a version together with its intersections, replacing
// any intersections it had.
func (s *Store) SaveVersion(ctx context.Context, v *model.NetworkVersion, inters []model.Intersection) error {
	if v.ID == "" {
		v.ID = ids.New()
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = time.Now().UTC()
	}
	data, err := encode(v)
	if err != nil {
		return err
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		upsert := `INSERT INTO network_versions(id, network_id, number, state, data, created_at) VALUES(?,?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET state=excluded.state, data=excluded.data`
		if _, err := tx.ExecContext(ctx, s.q(upsert), v.ID, v.NetworkID, v.Number, v.State, data, v.CreatedAt.Format(time.RFC3339Nano)); err != nil {
			return err
		}
		if inters == nil {
			return nil
		}
		if _, err := tx.ExecContext(ctx, s.q(`DELETE FROM intersections WHERE version_id=?`), v.ID); err != nil {
			return err
		}
		for i := range inters {
			in := &inters[i]
			if in.ID == "" {
				in.ID = ids.New()
			}
			in.VersionID = v.ID
			raw, err := encode(in)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, s.q(`INSERT INTO intersections(id, version_id, tl_id, name, data) VALUES(?,?,?,?,?)`), in.ID, v.ID, in.TLID, in.Name, raw); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) GetVersion(ctx context.Context, networkID string, number int) (*model.NetworkVersion, error) {
	var data string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT data FROM network_versions WHERE network_id=? AND number=?`), networkID, number).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var v model.NetworkVersion
	return &v, json.Unmarshal([]byte(data), &v)
}

func (s *Store) ListVersions(ctx context.Context, networkID string) ([]model.NetworkVersion, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT data FROM network_versions WHERE network_id=? ORDER BY number`), networkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.NetworkVersion{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var v model.NetworkVersion
		if err := json.Unmarshal([]byte(data), &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) ListIntersections(ctx context.Context, versionID string) ([]model.Intersection, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT data FROM intersections WHERE version_id=? ORDER BY name`), versionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Intersection{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var in model.Intersection
		if err := json.Unmarshal([]byte(data), &in); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// ---- Scenarios ----

func (s *Store) CreateScenario(ctx context.Context, sc *model.Scenario) error {
	if sc.ID == "" {
		sc.ID = ids.New()
	}
	t := time.Now().UTC()
	sc.CreatedAt, sc.UpdatedAt, sc.Revision = t, t, 1
	data, err := encode(sc)
	if err != nil {
		return err
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, s.q(`INSERT INTO scenarios(id, tenant, scope, network_id, name, revision, data, created_at, updated_at) VALUES(?,?,?,?,?,?,?,?,?)`),
			sc.ID, sc.Tenant, sc.Scope, sc.NetworkID, sc.Name, sc.Revision, data, t.Format(time.RFC3339Nano), t.Format(time.RFC3339Nano)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, s.q(`INSERT INTO scenario_revisions(scenario_id, revision, data, created_at) VALUES(?,?,?,?)`), sc.ID, sc.Revision, data, t.Format(time.RFC3339Nano))
		return err
	})
}

// UpdateScenario stores a new revision (SCN-04). expectRevision must match.
func (s *Store) UpdateScenario(ctx context.Context, sc *model.Scenario, expectRevision int64) error {
	t := time.Now().UTC()
	sc.Revision = expectRevision + 1
	sc.UpdatedAt = t
	data, err := encode(sc)
	if err != nil {
		return err
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, s.q(`UPDATE scenarios SET name=?, revision=?, data=?, updated_at=? WHERE id=? AND tenant=? AND scope=? AND revision=?`),
			sc.Name, sc.Revision, data, t.Format(time.RFC3339Nano), sc.ID, sc.Tenant, sc.Scope, expectRevision)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return ErrConflict
		}
		_, err = tx.ExecContext(ctx, s.q(`INSERT INTO scenario_revisions(scenario_id, revision, data, created_at) VALUES(?,?,?,?)`), sc.ID, sc.Revision, data, t.Format(time.RFC3339Nano))
		return err
	})
}

func (s *Store) GetScenario(ctx context.Context, tenant, scope, id string) (*model.Scenario, error) {
	var data string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT data FROM scenarios WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var sc model.Scenario
	if err := json.Unmarshal([]byte(data), &sc); err != nil {
		return nil, err
	}
	sc.Tenant, sc.Scope = tenant, scope
	return &sc, nil
}

// GetScenarioRevision returns an exact past revision, used by runs.
func (s *Store) GetScenarioRevision(ctx context.Context, tenant, scope, id string, revision int64) (*model.Scenario, error) {
	if _, err := s.GetScenario(ctx, tenant, scope, id); err != nil {
		return nil, err
	}
	var data string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT data FROM scenario_revisions WHERE scenario_id=? AND revision=?`), id, revision).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var sc model.Scenario
	if err := json.Unmarshal([]byte(data), &sc); err != nil {
		return nil, err
	}
	sc.Tenant, sc.Scope = tenant, scope
	return &sc, nil
}

func (s *Store) ListScenarios(ctx context.Context, tenant, scope, networkID string) ([]model.Scenario, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT data FROM scenarios WHERE tenant=? AND scope=? AND network_id=? ORDER BY created_at`), tenant, scope, networkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Scenario{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var sc model.Scenario
		if err := json.Unmarshal([]byte(data), &sc); err != nil {
			return nil, err
		}
		sc.Tenant, sc.Scope = tenant, scope
		out = append(out, sc)
	}
	return out, rows.Err()
}

// ---- Jobs ----

func (s *Store) SaveJob(ctx context.Context, j *model.Job) error {
	if j.ID == "" {
		j.ID = ids.New()
	}
	t := time.Now().UTC()
	if j.CreatedAt.IsZero() {
		j.CreatedAt = t
	}
	j.UpdatedAt = t
	data, err := encode(j)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.q(`INSERT INTO jobs(id, tenant, scope, network_id, kind, state, data, created_at, updated_at) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state, data=excluded.data, updated_at=excluded.updated_at`),
		j.ID, j.Tenant, j.Scope, j.NetworkID, j.Kind, j.State, data, j.CreatedAt.Format(time.RFC3339Nano), t.Format(time.RFC3339Nano))
	return err
}

func (s *Store) GetJob(ctx context.Context, tenant, scope, id string) (*model.Job, error) {
	var data string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT data FROM jobs WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var j model.Job
	if err := json.Unmarshal([]byte(data), &j); err != nil {
		return nil, err
	}
	j.Tenant, j.Scope = tenant, scope
	return &j, nil
}

func (s *Store) ListJobs(ctx context.Context, tenant, scope, networkID string) ([]model.Job, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT data FROM jobs WHERE tenant=? AND scope=? AND network_id=? ORDER BY created_at DESC`), tenant, scope, networkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Job{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var j model.Job
		if err := json.Unmarshal([]byte(data), &j); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// InterruptJobs marks jobs left running by a previous process as failed.
func (s *Store) InterruptJobs(ctx context.Context) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tenant, scope, id FROM jobs WHERE state IN ('queued','running')`)
	if err != nil {
		return 0, err
	}
	type key struct{ t, s, id string }
	var keys []key
	for rows.Next() {
		var k key
		if err := rows.Scan(&k.t, &k.s, &k.id); err != nil {
			rows.Close()
			return 0, err
		}
		keys = append(keys, k)
	}
	rows.Close()
	for _, k := range keys {
		j, err := s.GetJob(ctx, k.t, k.s, k.id)
		if err != nil {
			continue
		}
		j.State, j.Error = "failed", "The service restarted while this job was running. Start the import again."
		for i := range j.Steps {
			if j.Steps[i].State == "running" {
				j.Steps[i].State = "failed"
			}
		}
		if err := s.SaveJob(ctx, j); err != nil {
			return 0, err
		}
	}
	return len(keys), nil
}

// ---- Runs ----

func (s *Store) SaveRun(ctx context.Context, r *model.Run) error {
	if r.ID == "" {
		r.ID = ids.New()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	data, err := encode(r)
	if err != nil {
		return err
	}
	var ended any
	if r.EndedAt != nil {
		ended = r.EndedAt.Format(time.RFC3339Nano)
	}
	_, err = s.db.ExecContext(ctx, s.q(`INSERT INTO runs(id, tenant, scope, network_id, scenario_id, state, pid, data, created_at, ended_at) VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state, pid=excluded.pid, data=excluded.data, ended_at=excluded.ended_at`),
		r.ID, r.Tenant, r.Scope, r.NetworkID, r.ScenarioID, r.State, r.PID, data, r.CreatedAt.Format(time.RFC3339Nano), ended)
	return err
}

func (s *Store) GetRun(ctx context.Context, tenant, scope, id string) (*model.Run, error) {
	var data string
	var pid int
	var pinned int
	err := s.db.QueryRowContext(ctx, s.q(`SELECT data, pid, pinned FROM runs WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope).Scan(&data, &pid, &pinned)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var r model.Run
	if err := json.Unmarshal([]byte(data), &r); err != nil {
		return nil, err
	}
	r.Tenant, r.Scope, r.PID, r.Pinned = tenant, scope, pid, pinned == 1
	return &r, nil
}

func (s *Store) ListRuns(ctx context.Context, tenant, scope, networkID string, limit int) ([]model.Run, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT data, pid, pinned FROM runs WHERE tenant=? AND scope=? AND network_id=? ORDER BY created_at DESC LIMIT ?`), tenant, scope, networkID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Run{}
	for rows.Next() {
		var data string
		var pid, pinned int
		if err := rows.Scan(&data, &pid, &pinned); err != nil {
			return nil, err
		}
		var r model.Run
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			return nil, err
		}
		r.Tenant, r.Scope, r.PID, r.Pinned = tenant, scope, pid, pinned == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

// ActiveRuns lists runs that a previous process left active, across tenants.
func (s *Store) ActiveRuns(ctx context.Context) ([]model.Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tenant, scope, data, pid FROM runs WHERE state IN ('queued','starting','running','paused')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Run
	for rows.Next() {
		var tenant, scope, data string
		var pid int
		if err := rows.Scan(&tenant, &scope, &data, &pid); err != nil {
			return nil, err
		}
		var r model.Run
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			return nil, err
		}
		r.Tenant, r.Scope, r.PID = tenant, scope, pid
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteRun(ctx context.Context, tenant, scope, id string) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, s.q(`DELETE FROM run_events WHERE run_id IN (SELECT id FROM runs WHERE id=? AND tenant=? AND scope=?)`), id, tenant, scope); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, s.q(`DELETE FROM runs WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ExpiredRuns lists unpinned finished runs that ended before cutoff (RES-08).
func (s *Store) ExpiredRuns(ctx context.Context, cutoff time.Time) ([]model.Run, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT tenant, scope, data FROM runs WHERE pinned=0 AND ended_at IS NOT NULL AND ended_at < ?`), cutoff.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Run
	for rows.Next() {
		var tenant, scope, data string
		if err := rows.Scan(&tenant, &scope, &data); err != nil {
			return nil, err
		}
		var r model.Run
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			return nil, err
		}
		r.Tenant, r.Scope = tenant, scope
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) AddRunEvent(ctx context.Context, runID string, e *model.RunEvent) error {
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, s.q(`SELECT COALESCE(MAX(seq),0)+1 FROM run_events WHERE run_id=?`), runID).Scan(&e.Seq); err != nil {
			return err
		}
		data, err := encode(e)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, s.q(`INSERT INTO run_events(run_id, seq, data) VALUES(?,?,?)`), runID, e.Seq, data)
		return err
	})
}

func (s *Store) ListRunEvents(ctx context.Context, runID string, limit int) ([]model.RunEvent, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT data FROM run_events WHERE run_id=? ORDER BY seq LIMIT ?`), runID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.RunEvent{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var e model.RunEvent
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---- Idempotency (API-04) ----

// MutationResult returns a stored result for (actor, requestID). found is
// false when the request has not been seen. A reused ID with different
// content is an error.
func (s *Store) MutationResult(ctx context.Context, actor, requestID, requestHash string) (result string, found bool, err error) {
	var hash string
	err = s.db.QueryRowContext(ctx, s.q(`SELECT request_hash, result FROM mutation_results WHERE actor=? AND request_id=?`), actor, requestID).Scan(&hash, &result)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if hash != requestHash {
		return "", false, errors.New("request_id reused with different content")
	}
	return result, true, nil
}

func (s *Store) SaveMutationResult(ctx context.Context, actor, requestID, requestHash, result string) error {
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO mutation_results(actor, request_id, request_hash, result, created_at) VALUES(?,?,?,?,?) ON CONFLICT(actor, request_id) DO NOTHING`),
		actor, requestID, requestHash, result, now())
	return err
}

// PruneMutationResults removes idempotency records older than cutoff.
func (s *Store) PruneMutationResults(ctx context.Context, cutoff time.Time) error {
	_, err := s.db.ExecContext(ctx, s.q(`DELETE FROM mutation_results WHERE created_at < ?`), cutoff.UTC().Format(time.RFC3339Nano))
	return err
}

// ---- Audit (NFR-24) ----

type AuditEntry struct {
	ID        string    `json:"id"`
	Actor     string    `json:"actor"`
	Operation string    `json:"operation"`
	ObjectID  string    `json:"object_id"`
	Outcome   string    `json:"outcome"`
	Detail    string    `json:"detail"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) Audit(ctx context.Context, tenant, scope, actor, operation, objectID, outcome, detail string) error {
	if len(detail) > 2000 {
		detail = detail[:2000]
	}
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO audit_log(id, tenant, scope, actor, operation, object_id, outcome, detail, created_at) VALUES(?,?,?,?,?,?,?,?,?)`),
		ids.New(), tenant, scope, actor, operation, objectID, outcome, detail, now())
	return err
}

func (s *Store) ListAudit(ctx context.Context, tenant, scope string, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT id, actor, operation, object_id, outcome, detail, created_at FROM audit_log WHERE tenant=? AND scope=? ORDER BY created_at DESC LIMIT ?`), tenant, scope, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var created string
		if err := rows.Scan(&e.ID, &e.Actor, &e.Operation, &e.ObjectID, &e.Outcome, &e.Detail, &created); err != nil {
			return nil, err
		}
		e.CreatedAt = parseTime(created)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---- Uploads ----

type Upload struct {
	ID        string
	Tenant    string
	Scope     string
	Filename  string
	Path      string
	Size      int64
	SHA256    string
	CreatedBy string
	CreatedAt time.Time
}

func (s *Store) SaveUpload(ctx context.Context, u *Upload) error {
	if u.ID == "" {
		u.ID = ids.New()
	}
	u.CreatedAt = time.Now().UTC()
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO uploads(id, tenant, scope, filename, path, size, sha256, created_by, created_at) VALUES(?,?,?,?,?,?,?,?,?)`),
		u.ID, u.Tenant, u.Scope, u.Filename, u.Path, u.Size, u.SHA256, u.CreatedBy, u.CreatedAt.Format(time.RFC3339Nano))
	return err
}

func (s *Store) GetUpload(ctx context.Context, tenant, scope, id string) (*Upload, error) {
	u := Upload{Tenant: tenant, Scope: scope}
	var created string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT id, filename, path, size, sha256, created_by, created_at FROM uploads WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope).
		Scan(&u.ID, &u.Filename, &u.Path, &u.Size, &u.SHA256, &u.CreatedBy, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	u.CreatedAt = parseTime(created)
	return &u, err
}

// ---- Control adapters ----

// SaveAdapter creates or updates an adapter. keyHash "" keeps the stored hash.
func (s *Store) SaveAdapter(ctx context.Context, a *model.Adapter, keyHash string) error {
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	a.UpdatedAt = now
	data, err := encode(a)
	if err != nil {
		return err
	}
	if keyHash == "" {
		res, err := s.db.ExecContext(ctx, s.q(`UPDATE adapters SET data=? WHERE tenant=? AND id=?`), data, a.Tenant, a.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	}
	_, err = s.db.ExecContext(ctx, s.q(`INSERT INTO adapters(tenant, id, key_hash, data, created_at) VALUES(?,?,?,?,?)
		ON CONFLICT(tenant, id) DO UPDATE SET key_hash=excluded.key_hash, data=excluded.data`),
		a.Tenant, a.ID, keyHash, data, a.CreatedAt.Format(time.RFC3339Nano))
	return err
}

// GetAdapter returns an adapter and its key hash.
func (s *Store) GetAdapter(ctx context.Context, tenant, id string) (*model.Adapter, string, error) {
	var data, hash string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT data, key_hash FROM adapters WHERE tenant=? AND id=?`), tenant, id).Scan(&data, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	var a model.Adapter
	if err := json.Unmarshal([]byte(data), &a); err != nil {
		return nil, "", err
	}
	a.Tenant = tenant
	return &a, hash, nil
}

func (s *Store) ListAdapters(ctx context.Context, tenant string) ([]model.Adapter, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT data FROM adapters WHERE tenant=? ORDER BY id`), tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Adapter{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var a model.Adapter
		if err := json.Unmarshal([]byte(data), &a); err != nil {
			return nil, err
		}
		a.Tenant = tenant
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAdapter(ctx context.Context, tenant, id string) error {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM adapters WHERE tenant=? AND id=?`), tenant, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteScenario removes a scenario and its revisions; with runs true it
// also deletes the scenario's runs, otherwise it refuses while runs exist.
func (s *Store) DeleteScenario(ctx context.Context, tenant, scope, id string, runs bool) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM runs WHERE scenario_id=? AND tenant=? AND scope=?`), id, tenant, scope).Scan(&n); err != nil {
			return err
		}
		if n > 0 && !runs {
			return fmt.Errorf("%w: %d runs use this scenario", ErrInUse, n)
		}
		if _, err := tx.ExecContext(ctx, s.q(`DELETE FROM runs WHERE scenario_id=? AND tenant=? AND scope=?`), id, tenant, scope); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, s.q(`DELETE FROM scenarios WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ScenarioRunIDs lists the runs of a scenario (for deleting their files).
func (s *Store) ScenarioRunIDs(ctx context.Context, tenant, scope, id string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT id FROM runs WHERE scenario_id=? AND tenant=? AND scope=?`), id, tenant, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ---- Batches ----

func (s *Store) SaveBatch(ctx context.Context, b *model.Batch) error {
	if b.ID == "" {
		b.ID = ids.New()
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now().UTC()
	}
	data, err := encode(b)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.q(`INSERT INTO batches(id, tenant, scope, network_id, state, data, created_at) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state, data=excluded.data`),
		b.ID, b.Tenant, b.Scope, b.NetworkID, b.State, data, b.CreatedAt.Format(time.RFC3339Nano))
	return err
}

func (s *Store) GetBatch(ctx context.Context, tenant, scope, id string) (*model.Batch, error) {
	var data string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT data FROM batches WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var b model.Batch
	if err := json.Unmarshal([]byte(data), &b); err != nil {
		return nil, err
	}
	b.Tenant, b.Scope = tenant, scope
	return &b, nil
}

// DeleteBatch removes a batch record (not its runs).
func (s *Store) DeleteBatch(ctx context.Context, tenant, scope, id string) error {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM batches WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope)
	if err != nil {
		return err
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return ErrNotFound
	}
	return nil
}

// ListBatches lists a network's batches, newest first; networkID "" lists
// unfinished batches of all tenants (for recovery at startup).
func (s *Store) ListBatches(ctx context.Context, tenant, scope, networkID string) ([]model.Batch, error) {
	q, args := `SELECT tenant, scope, data FROM batches WHERE tenant=? AND scope=? AND network_id=? ORDER BY created_at DESC LIMIT 100`, []any{tenant, scope, networkID}
	if networkID == "" {
		q, args = `SELECT tenant, scope, data FROM batches WHERE state IN ('queued','running') ORDER BY created_at`, nil
	}
	rows, err := s.db.QueryContext(ctx, s.q(q), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Batch{}
	for rows.Next() {
		var t, sc, data string
		if err := rows.Scan(&t, &sc, &data); err != nil {
			return nil, err
		}
		var b model.Batch
		if err := json.Unmarshal([]byte(data), &b); err != nil {
			return nil, err
		}
		b.Tenant, b.Scope = t, sc
		out = append(out, b)
	}
	return out, rows.Err()
}

// ---- Comparisons and pinning ----

func (s *Store) SaveComparison(ctx context.Context, c *model.Comparison) error {
	data, err := encode(c)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.q(`INSERT INTO comparisons(id, tenant, scope, network_id, data, created_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET data=excluded.data`), c.ID, c.Tenant, c.Scope, c.NetworkID, data, now())
	return err
}

func (s *Store) ListComparisons(ctx context.Context, tenant, scope, networkID string) ([]model.Comparison, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT data FROM comparisons WHERE tenant=? AND scope=? AND network_id=? ORDER BY created_at DESC`), tenant, scope, networkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Comparison{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var c model.Comparison
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) DeleteComparison(ctx context.Context, tenant, scope, id string) error {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM comparisons WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PinRun keeps a run beyond the retention period (RES-08).
func (s *Store) PinRun(ctx context.Context, tenant, scope, id string, pinned bool) error {
	v := 0
	if pinned {
		v = 1
	}
	res, err := s.db.ExecContext(ctx, s.q(`UPDATE runs SET pinned=? WHERE id=? AND tenant=? AND scope=?`), v, id, tenant, scope)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteVersion removes a network version (discarding a draft).
func (s *Store) DeleteVersion(ctx context.Context, versionID string) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, s.q(`DELETE FROM intersections WHERE version_id=?`), versionID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, s.q(`DELETE FROM network_versions WHERE id=?`), versionID)
		return err
	})
}
