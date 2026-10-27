package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"traffic-studio/internal/store"
)

// RestoreOptions configures Restore.
type RestoreOptions struct {
	DatabaseURL string
	DataDir     string
	AppVersion  string
	// Keep lists absolute paths below DataDir that restore must not move
	// aside or overwrite, such as the SQLite database files.
	Keep []string
}

// RestoreResult reports what Restore did.
type RestoreResult struct {
	Manifest *Manifest
	// SafetyDir holds the previous database (as a backup archive) and the
	// previous contents of the data directory. It is empty when there was
	// nothing to keep.
	SafetyDir string
}

// FileSHA256 returns the hex SHA-256 of the file at p.
func FileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Inspect reads the whole archive, checks every entry and returns the
// manifest. Restore calls it before changing anything.
func Inspect(archive string) (*Manifest, *Schema, error) {
	var (
		m      *Manifest
		schema *Schema
		seen   = map[string]bool{}
	)
	err := walkArchive(archive, func(name string, hdr *tar.Header, r io.Reader) error {
		switch {
		case name == manifestEntry:
			m = &Manifest{}
			return json.NewDecoder(r).Decode(m)
		case name == schemaEntry:
			schema = &Schema{}
			if err := json.NewDecoder(r).Decode(schema); err != nil {
				return fmt.Errorf("parsing schema.json: %w", err)
			}
			return validateSchema(schema)
		case strings.HasPrefix(name, tablesPrefix):
			table, err := tableEntry(name)
			if err != nil {
				return err
			}
			if schema == nil {
				return fmt.Errorf("table data for %q comes before schema.json", table)
			}
			if _, ok := schema.Tables[table]; !ok {
				return fmt.Errorf("backup contains data for table %q not present in schema", table)
			}
			if seen[table] {
				return fmt.Errorf("backup contains duplicate table data for %q", table)
			}
			seen[table] = true
		case strings.HasPrefix(name, filesPrefix):
			_, err := filePath(name)
			return err
		default:
			return fmt.Errorf("backup contains unexpected entry %q", hdr.Name)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	switch {
	case m == nil:
		return nil, nil, errors.New("backup has no manifest; it is incomplete or not a Traffic Studio backup")
	case m.Format != formatName:
		return nil, nil, fmt.Errorf("not a Traffic Studio backup (format %q)", m.Format)
	case m.FormatVersion > formatVersion:
		return nil, nil, fmt.Errorf("backup format version %d is newer than this release supports (%d); upgrade the service", m.FormatVersion, formatVersion)
	case m.SchemaVersion > store.SchemaVersion():
		return nil, nil, fmt.Errorf("backup was taken with database schema version %d, newer than this release (%d); upgrade the service first", m.SchemaVersion, store.SchemaVersion())
	case schema == nil:
		return nil, nil, errors.New("backup has no database/schema.json")
	}
	known := map[string]bool{}
	for _, t := range tables {
		known[t] = true
	}
	for name := range schema.Tables {
		if !known[name] {
			return nil, nil, fmt.Errorf("backup contains unknown table %q", name)
		}
		if !seen[name] {
			return nil, nil, fmt.Errorf("backup has no data for table %q", name)
		}
	}
	return m, schema, nil
}

// Restore replaces the database and data directory with the archive. The
// service must be stopped. The previous database is saved as a backup
// archive and the previous data directory contents are moved, both into a
// .pre-restore-<time> directory inside the data directory.
func Restore(ctx context.Context, opts RestoreOptions, archive string) (*RestoreResult, error) {
	m, schema, err := Inspect(archive)
	if err != nil {
		return nil, err
	}
	root, err := filepath.Abs(opts.DataDir)
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	for _, p := range opts.Keep {
		if abs, err := filepath.Abs(p); err == nil {
			keep[abs] = true
		}
	}
	res := &RestoreResult{Manifest: m, SafetyDir: filepath.Join(root, safetyPrefix+time.Now().UTC().Format("20060102T150405Z"))}
	if err := os.MkdirAll(res.SafetyDir, 0o750); err != nil {
		return nil, err
	}

	db, postgres, err := store.OpenRaw(ctx, opts.DatabaseURL)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	// Save the current database before touching it.
	if v, err := store.CurrentVersion(ctx, db, postgres); err != nil {
		return nil, err
	} else if v > 0 {
		if err := saveDatabase(ctx, opts, res.SafetyDir); err != nil {
			return nil, fmt.Errorf("saving the current database: %w", err)
		}
	}
	if m.IncludesFiles {
		if err := moveAside(root, res.SafetyDir, keep); err != nil {
			return nil, fmt.Errorf("moving the current data aside: %w", err)
		}
	}

	if err := clearDatabase(ctx, db, postgres); err != nil {
		return nil, fmt.Errorf("clearing the database: %w", err)
	}
	// Rebuild the schema the backup was taken with, load it, then bring it
	// up to this release.
	if err := store.MigrateTo(ctx, db, postgres, m.SchemaVersion); err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	files := 0
	spool := map[string]string{}
	defer func() {
		for _, p := range spool {
			os.Remove(p)
		}
	}()
	loaded := false
	load := func() error {
		if loaded {
			return nil
		}
		loaded = true
		for _, t := range tables {
			p, ok := spool[t]
			if !ok {
				continue
			}
			if err := loadTable(ctx, tx, postgres, t, schema.Tables[t], p); err != nil {
				return fmt.Errorf("table %s: %w", t, err)
			}
		}
		return tx.Commit()
	}
	err = walkArchive(archive, func(name string, _ *tar.Header, r io.Reader) error {
		switch {
		case strings.HasPrefix(name, tablesPrefix):
			table, _ := tableEntry(name)
			f, err := os.CreateTemp("", "traffic-restore-*.csv")
			if err != nil {
				return err
			}
			spool[table] = f.Name()
			_, err = io.Copy(f, r)
			return errors.Join(err, f.Close())
		case strings.HasPrefix(name, filesPrefix):
			if err := load(); err != nil {
				return err
			}
			rel, _ := filePath(name)
			dst := filepath.Join(root, filepath.FromSlash(rel))
			if keep[dst] {
				return fmt.Errorf("backup entry %q would overwrite %s", name, dst)
			}
			files++
			return extract(dst, r)
		}
		return nil
	})
	if err == nil {
		err = load()
	}
	if err != nil {
		return res, err
	}
	if files != m.Files {
		return res, fmt.Errorf("restored %d files, the manifest lists %d", files, m.Files)
	}
	if err := store.MigrateTo(ctx, db, postgres, store.SchemaVersion()); err != nil {
		return res, err
	}
	// Nothing to keep when restoring into an empty installation.
	os.Remove(filepath.Join(res.SafetyDir, "files"))
	if os.Remove(res.SafetyDir) == nil {
		res.SafetyDir = ""
	}
	return res, nil
}

func saveDatabase(ctx context.Context, opts RestoreOptions, dir string) error {
	f, err := os.OpenFile(filepath.Join(dir, "database.tar.gz"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = Write(ctx, Options{DatabaseURL: opts.DatabaseURL, AppVersion: opts.AppVersion}, f)
	return errors.Join(err, f.Close())
}

// moveAside moves everything in root into dir, except dir itself, earlier
// safety directories and the paths in keep.
func moveAside(root, dir string, keep map[string]bool) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	moved := filepath.Join(dir, "files")
	if err := os.MkdirAll(moved, 0o750); err != nil {
		return err
	}
	for _, e := range entries {
		p := filepath.Join(root, e.Name())
		if keep[p] || strings.HasPrefix(e.Name(), safetyPrefix) {
			continue
		}
		if err := os.Rename(p, filepath.Join(moved, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// clearDatabase drops the service's tables, children first. Other tables in
// the database are left alone.
func clearDatabase(ctx context.Context, db *sql.DB, postgres bool) error {
	drop := append([]string{"intersections2"}, tables...)
	drop = append(drop, "schema_migrations")
	for i := len(drop) - 1; i >= 0; i-- {
		q := `DROP TABLE IF EXISTS "` + drop[i] + `"`
		if postgres {
			q += " CASCADE"
		}
		if _, err := db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func loadTable(ctx context.Context, tx *sql.Tx, postgres bool, name string, t Table, csvPath string) error {
	f, err := os.Open(csvPath)
	if err != nil {
		return err
	}
	defer f.Close()
	cr := csv.NewReader(f)
	header, err := cr.Read()
	if err != nil {
		return err
	}
	columns := map[string]Column{}
	for _, c := range t.Columns {
		columns[c.Name] = c
	}
	quoted := make([]string, len(header))
	marks := make([]string, len(header))
	for i, h := range header {
		if _, ok := columns[h]; !ok {
			return fmt.Errorf("CSV column %q is not in the schema", h)
		}
		if quoted[i], err = quoteIdent(h); err != nil {
			return err
		}
		marks[i] = "?"
		if postgres {
			marks[i] = "$" + strconv.Itoa(i+1)
		}
	}
	table, _ := quoteIdent(name)
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO "+table+" ("+strings.Join(quoted, ", ")+") VALUES ("+strings.Join(marks, ", ")+")")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for line := 2; ; line++ {
		row, err := cr.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		vals := make([]any, len(row))
		for i, v := range row {
			c := columns[header[i]]
			switch {
			case v == "" && c.Nullable:
				vals[i] = nil
			case strings.Contains(strings.ToLower(c.Type), "int"):
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil {
					return fmt.Errorf("row %d column %s: %w", line, c.Name, err)
				}
				vals[i] = n
			default:
				vals[i] = v
			}
		}
		if _, err := stmt.ExecContext(ctx, vals...); err != nil {
			return fmt.Errorf("row %d: %w", line, err)
		}
	}
}

func extract(dst string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Close())
}

func walkArchive(archive string, fn func(name string, hdr *tar.Header, r io.Reader) error) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("not a gzip archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("backup entry %q is not a regular file", hdr.Name)
		}
		name := path.Clean(hdr.Name)
		if name != hdr.Name || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return fmt.Errorf("backup contains unsafe path %q", hdr.Name)
		}
		if err := fn(name, hdr, tr); err != nil {
			return err
		}
	}
}

func tableEntry(name string) (string, error) {
	if path.Dir(name) != strings.TrimSuffix(tablesPrefix, "/") || !strings.HasSuffix(name, ".csv") {
		return "", fmt.Errorf("backup contains unexpected table entry %q", name)
	}
	table := strings.TrimSuffix(path.Base(name), ".csv")
	return table, validateIdentifier("table", table)
}

func filePath(name string) (string, error) {
	rel := strings.TrimPrefix(name, filesPrefix)
	first := strings.SplitN(rel, "/", 2)[0]
	if rel == "" || strings.Contains(rel, "\\") || strings.HasPrefix(first, safetyPrefix) {
		return "", fmt.Errorf("backup contains unsafe path %q", name)
	}
	return rel, nil
}
