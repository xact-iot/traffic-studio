package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"traffic-studio/internal/store"
)

const (
	formatName    = "traffic-studio-backup"
	formatVersion = 1

	manifestEntry = "manifest.json"
	schemaEntry   = "database/schema.json"
	tablesPrefix  = "database/tables/"
	filesPrefix   = "files/"

	// safetyPrefix names the directories restore moves the previous data into.
	safetyPrefix = ".pre-restore-"
)

// tables are the service's tables in load order: parents before the tables
// that reference them. schema_migrations is not exported; the manifest
// records the schema version instead and restore rebuilds the schema.
var tables = []string{
	"networks", "network_versions", "intersections", "scenarios", "scenario_revisions",
	"jobs", "runs", "run_events", "mutation_results", "audit_log", "uploads", "adapters",
	"batches", "comparisons", "incident_templates", "promotions",
}

// Manifest describes a backup. It is the last entry of the archive.
type Manifest struct {
	Format         string         `json:"format"`
	FormatVersion  int            `json:"format_version"`
	AppVersion     string         `json:"app_version"`
	SchemaVersion  int            `json:"schema_version"`
	SourceDatabase string         `json:"source_database"`
	CreatedAt      time.Time      `json:"created_at"`
	Tables         map[string]int `json:"tables"`
	IncludesFiles  bool           `json:"includes_files"`
	Files          int            `json:"files"`
	FileBytes      int64          `json:"file_bytes"`
	// RunsWithoutOutputs counts unpinned runs whose raw outputs were left
	// out. After a restore they look like runs whose outputs were purged.
	RunsWithoutOutputs int      `json:"runs_without_outputs"`
	Warnings           []string `json:"warnings,omitempty"`
}

// Options configures Write.
type Options struct {
	DatabaseURL string
	// DataDir is the service data directory. Empty backs up the database only.
	DataDir    string
	AppVersion string
	// Exclude lists absolute paths below DataDir not to back up, such as
	// the directory the backup is written to.
	Exclude []string
}

type runRef struct {
	tenant, scope, network, id string
	pinned, ended              bool
}

type networkRef struct{ tenant, scope, id string }

// Write streams a backup to w. The database is read in one read-only
// transaction, then the data directory is copied. Files that disappear in
// between (a network deleted during the backup) are reported as warnings.
func Write(ctx context.Context, opts Options, w io.Writer) (*Manifest, error) {
	db, postgres, err := store.OpenRaw(ctx, opts.DatabaseURL)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	version, err := store.CurrentVersion(ctx, db, postgres)
	if err != nil {
		return nil, err
	}
	if version > store.SchemaVersion() {
		return nil, fmt.Errorf("database schema version %d is newer than this release (%d); use the matching release to back it up", version, store.SchemaVersion())
	}
	m := &Manifest{
		Format: formatName, FormatVersion: formatVersion, AppVersion: opts.AppVersion,
		SchemaVersion: version, SourceDatabase: "sqlite", CreatedAt: time.Now().UTC(),
		Tables: map[string]int{}, IncludesFiles: opts.DataDir != "",
	}
	if postgres {
		m.SourceDatabase = "postgres"
	}

	gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	tw := tar.NewWriter(gz)

	runs, networks, err := writeDatabase(ctx, db, postgres, tw, m)
	if err != nil {
		return nil, err
	}
	if opts.DataDir != "" {
		if err := writeFiles(tw, opts, runs, networks, m); err != nil {
			return nil, err
		}
	}
	if err := writeJSON(tw, manifestEntry, m); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return m, gz.Close()
}

func writeDatabase(ctx context.Context, db *sql.DB, postgres bool, tw *tar.Writer, m *Manifest) ([]runRef, []networkRef, error) {
	opts := &sql.TxOptions{}
	if postgres {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()

	existing, err := existingTables(ctx, tx, postgres)
	if err != nil {
		return nil, nil, err
	}
	schema := &Schema{Tables: map[string]Table{}}
	var order []string
	for _, name := range tables {
		if !existing[name] {
			continue
		}
		t, err := tableSchema(ctx, tx, postgres, name)
		if err != nil {
			return nil, nil, fmt.Errorf("table %s: %w", name, err)
		}
		schema.Tables[name] = t
		order = append(order, name)
	}
	if err := writeJSON(tw, schemaEntry, schema); err != nil {
		return nil, nil, err
	}
	for _, name := range order {
		if err := writeTable(ctx, tx, name, schema.Tables[name], tw, m); err != nil {
			return nil, nil, fmt.Errorf("table %s: %w", name, err)
		}
	}

	var runs []runRef
	var networks []networkRef
	if existing["runs"] {
		rows, err := tx.QueryContext(ctx, `SELECT tenant, scope, network_id, id, pinned, ended_at IS NOT NULL FROM runs`)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var r runRef
			var pinned int
			if err := rows.Scan(&r.tenant, &r.scope, &r.network, &r.id, &pinned, &r.ended); err != nil {
				rows.Close()
				return nil, nil, err
			}
			r.pinned = pinned != 0
			runs = append(runs, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	if existing["networks"] {
		rows, err := tx.QueryContext(ctx, `SELECT tenant, scope, id FROM networks`)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var n networkRef
			if err := rows.Scan(&n.tenant, &n.scope, &n.id); err != nil {
				rows.Close()
				return nil, nil, err
			}
			networks = append(networks, n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	return runs, networks, tx.Commit()
}

// writeTable spools the CSV to a temporary file, because a tar entry needs
// its size before the data.
func writeTable(ctx context.Context, tx *sql.Tx, name string, t Table, tw *tar.Writer, m *Manifest) error {
	quoted, err := quoteIdent(name)
	if err != nil {
		return err
	}
	query := "SELECT * FROM " + quoted
	if len(t.PrimaryKey) > 0 {
		keys := make([]string, len(t.PrimaryKey))
		for i, k := range t.PrimaryKey {
			if keys[i], err = quoteIdent(k); err != nil {
				return err
			}
		}
		query += " ORDER BY " + strings.Join(keys, ", ")
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	tmp, err := os.CreateTemp("", "traffic-backup-*.csv")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	n, err := writeCSV(rows, t, tmp)
	if err != nil {
		return err
	}
	m.Tables[name] = n
	size, err := tmp.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return writeStream(tw, tablesPrefix+name+".csv", tmp, size, time.Now())
}

func existingTables(ctx context.Context, tx *sql.Tx, postgres bool) (map[string]bool, error) {
	q := `SELECT name FROM sqlite_master WHERE type='table'`
	if postgres {
		q = `SELECT table_name FROM information_schema.tables WHERE table_schema=current_schema() AND table_type='BASE TABLE'`
	}
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

func tableSchema(ctx context.Context, tx *sql.Tx, postgres bool, name string) (Table, error) {
	var t Table
	if postgres {
		rows, err := tx.QueryContext(ctx, `SELECT column_name, data_type, is_nullable = 'YES' FROM information_schema.columns
			WHERE table_schema=current_schema() AND table_name=$1 ORDER BY ordinal_position`, name)
		if err != nil {
			return t, err
		}
		for rows.Next() {
			var c Column
			if err := rows.Scan(&c.Name, &c.Type, &c.Nullable); err != nil {
				rows.Close()
				return t, err
			}
			t.Columns = append(t.Columns, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return t, err
		}
		rows, err = tx.QueryContext(ctx, `SELECT a.attname FROM pg_index i
			JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
			WHERE i.indrelid = to_regclass(quote_ident($1)) AND i.indisprimary
			ORDER BY array_position(i.indkey, a.attnum)`, name)
		if err != nil {
			return t, err
		}
		defer rows.Close()
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				return t, err
			}
			t.PrimaryKey = append(t.PrimaryKey, c)
		}
		return t, rows.Err()
	}
	quoted, err := quoteIdent(name)
	if err != nil {
		return t, err
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(`+quoted+`)`)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	pk := map[int]string{}
	for rows.Next() {
		var (
			cid, notNull, pkPos int
			c                   Column
			dflt                sql.NullString
		)
		if err := rows.Scan(&cid, &c.Name, &c.Type, &notNull, &dflt, &pkPos); err != nil {
			return t, err
		}
		c.Nullable = notNull == 0 && pkPos == 0
		t.Columns = append(t.Columns, c)
		if pkPos > 0 {
			pk[pkPos] = c.Name
		}
	}
	for i := 1; i <= len(pk); i++ {
		t.PrimaryKey = append(t.PrimaryKey, pk[i])
	}
	return t, rows.Err()
}

// writeFiles copies the data directory, leaving out raw outputs of unpinned
// runs, export packages, temporary files and anything in opts.Exclude.
func writeFiles(tw *tar.Writer, opts Options, runs []runRef, networks []networkRef, m *Manifest) error {
	root, err := filepath.Abs(opts.DataDir)
	if err != nil {
		return err
	}
	exclude := map[string]bool{}
	for _, p := range opts.Exclude {
		if abs, err := filepath.Abs(p); err == nil {
			exclude[abs] = true
		}
	}
	pinned := map[string]bool{}
	for _, r := range runs {
		if r.pinned {
			pinned[r.id] = true
		} else {
			m.RunsWithoutOutputs++
		}
	}
	warn := func(format string, args ...any) { m.Warnings = append(m.Warnings, fmt.Sprintf(format, args...)) }

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				warn("%s disappeared during the backup", relSlash(root, path))
				return nil
			}
			return err
		}
		if path == root {
			return nil
		}
		if exclude[path] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel := relSlash(root, path)
		parts := strings.Split(rel, "/")
		if d.IsDir() {
			switch {
			case len(parts) == 1 && strings.HasPrefix(parts[0], safetyPrefix):
				return filepath.SkipDir
			case len(parts) == 3 && parts[2] == "packages":
				return filepath.SkipDir
			// <tenant>/<scope>/networks/<network>/runs/<run>/outputs
			case len(parts) == 7 && parts[2] == "networks" && parts[4] == "runs" && parts[6] == "outputs" && !pinned[parts[5]]:
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasSuffix(d.Name(), ".tmp") {
			return nil
		}
		return copyFile(tw, path, rel, m, warn)
	})
	if err != nil {
		return err
	}

	layoutDir := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	for _, n := range networks {
		if _, err := os.Stat(layoutDir(n.tenant, n.scope, "networks", n.id)); err != nil {
			warn("network %s has no files", n.id)
		}
	}
	for _, r := range runs {
		if r.pinned && r.ended {
			if _, err := os.Stat(layoutDir(r.tenant, r.scope, "networks", r.network, "runs", r.id, "outputs")); err != nil {
				warn("pinned run %s has no outputs", r.id)
			}
		}
	}
	return nil
}

func copyFile(tw *tar.Writer, path, rel string, m *Manifest, warn func(string, ...any)) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		warn("%s disappeared during the backup", rel)
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	// A file being appended to (a running simulation's log) is copied up to
	// the size it had when opened. Files are otherwise replaced by rename, so
	// the open handle keeps a complete version.
	if err := writeStream(tw, filesPrefix+rel, io.LimitReader(f, info.Size()), info.Size(), info.ModTime()); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	m.Files++
	m.FileBytes += info.Size()
	return nil
}

func relSlash(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

func writeJSON(tw *tar.Writer, name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeStream(tw, name, strings.NewReader(string(data)), int64(len(data)), time.Now())
}

func writeStream(tw *tar.Writer, name string, r io.Reader, size int64, mod time.Time) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: mod, Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	n, err := io.Copy(tw, r)
	if err == nil && n != size {
		err = fmt.Errorf("file shrank while being copied (%d of %d bytes)", n, size)
	}
	return err
}

// Prune removes the oldest backups in dir, keeping the newest keep. Backups
// are recognised by name, so other files in dir are left alone.
func Prune(dir string, keep int) ([]string, error) {
	if keep <= 0 {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && IsBackupName(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // names embed a sortable UTC timestamp
	var removed []string
	for len(names) > keep {
		p := filepath.Join(dir, names[0])
		if err := os.Remove(p); err != nil {
			return removed, err
		}
		os.Remove(p + ".sha256")
		removed = append(removed, p)
		names = names[1:]
	}
	return removed, nil
}

// FileName is the name of a backup taken at t.
func FileName(t time.Time) string {
	return "traffic-backup-" + t.UTC().Format("20060102T150405Z") + ".tar.gz"
}

// IsBackupName reports whether name was produced by FileName.
func IsBackupName(name string) bool {
	if !strings.HasPrefix(name, "traffic-backup-") || !strings.HasSuffix(name, ".tar.gz") {
		return false
	}
	_, err := time.Parse("20060102T150405Z", strings.TrimSuffix(strings.TrimPrefix(name, "traffic-backup-"), ".tar.gz"))
	return err == nil
}
