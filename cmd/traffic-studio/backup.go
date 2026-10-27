package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"traffic-studio/internal/backup"
	"traffic-studio/internal/config"
)

// storageConfig returns the settings backup and restore need. They use only
// the database URL, data directory and listen address, so unrelated settings
// such as NATS credentials need not be present.
func storageConfig() (config.Config, error) {
	cfg, _ := config.Load()
	if !strings.HasPrefix(cfg.DatabaseURL, "sqlite:") && !strings.HasPrefix(cfg.DatabaseURL, "postgres://") && !strings.HasPrefix(cfg.DatabaseURL, "postgresql://") {
		return cfg, errors.New("TRAFFIC_DATABASE_URL must start with sqlite: or postgres://")
	}
	return cfg, nil
}

// sqliteFiles returns the SQLite database files, which backup and restore
// must not treat as part of the data directory.
func sqliteFiles(dsn string) []string {
	p, ok := strings.CutPrefix(dsn, "sqlite:")
	if !ok || p == ":memory:" {
		return nil
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return nil
	}
	return []string{abs, abs + "-wal", abs + "-shm", abs + "-journal"}
}

func runBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	out := fs.String("o", "", "directory to write the backup to (required)")
	keep := fs.Int("keep", 7, "number of backups to keep in the directory; 0 keeps all")
	dbOnly := fs.Bool("database-only", false, "back up the database without the data directory")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: traffic-studio backup -o DIR [-keep N] [-database-only]")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if *out == "" || fs.NArg() > 0 {
		fs.Usage()
		os.Exit(2)
	}
	cfg, err := storageConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	dir, err := filepath.Abs(*out)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	name := backup.FileName(time.Now())
	final := filepath.Join(dir, name)
	partial := final + ".partial"
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	opts := backup.Options{DatabaseURL: cfg.DatabaseURL, AppVersion: version, Exclude: append(sqliteFiles(cfg.DatabaseURL), dir)}
	if !*dbOnly {
		opts.DataDir = cfg.DataDir
	}
	h := sha256.New()
	m, err := backup.Write(ctx, opts, io.MultiWriter(f, h))
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		os.Remove(partial)
		return err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if err := os.WriteFile(final+".sha256", []byte(sum+"  "+name+"\n"), 0o600); err != nil {
		os.Remove(partial)
		return err
	}
	if err := os.Rename(partial, final); err != nil {
		return err
	}
	for _, w := range m.Warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	rows := 0
	for _, n := range m.Tables {
		rows += n
	}
	fmt.Fprintf(os.Stderr, "backed up %d rows, %d files (%d bytes); %d unpinned runs without raw outputs\n", rows, m.Files, m.FileBytes, m.RunsWithoutOutputs)
	removed, err := backup.Prune(dir, *keep)
	for _, p := range removed {
		fmt.Fprintln(os.Stderr, "removed old backup", filepath.Base(p))
	}
	if err != nil {
		return fmt.Errorf("pruning old backups: %w", err)
	}
	// stdout carries only the result, for scripts that copy the backup on.
	fmt.Println(final)
	fmt.Println("sha256", sum)
	return nil
}

func runRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	confirm := fs.Bool("confirm", false, "confirm that the current database and data directory are replaced")
	want := fs.String("sha256", "", "expected SHA-256 of the archive; defaults to the .sha256 file next to it")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: traffic-studio restore -confirm [-sha256 HEX] ARCHIVE")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	archive := fs.Arg(0)
	cfg, err := storageConfig()
	if err != nil {
		return err
	}
	if !*confirm {
		return errors.New("restore replaces the current database and data directory; run again with -confirm")
	}
	if c, err := net.DialTimeout("tcp", cfg.ListenAddr, time.Second); err == nil {
		c.Close()
		return fmt.Errorf("something is listening on %s; stop the traffic-studio service before restoring", cfg.ListenAddr)
	}
	expected := strings.ToLower(strings.TrimSpace(*want))
	if expected == "" {
		raw, err := os.ReadFile(archive + ".sha256")
		if err != nil {
			return errors.New("no -sha256 given and no .sha256 file next to the archive; pass the expected checksum")
		}
		expected = strings.ToLower(strings.Fields(string(raw) + " ")[0])
	}
	got, err := backup.FileSHA256(archive)
	if err != nil {
		return err
	}
	if got != expected {
		return fmt.Errorf("archive SHA-256 is %s, expected %s; the file is damaged or not the one intended", got, expected)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	res, err := backup.Restore(ctx, backup.RestoreOptions{DatabaseURL: cfg.DatabaseURL, DataDir: cfg.DataDir, AppVersion: version, Keep: sqliteFiles(cfg.DatabaseURL)}, archive)
	if res != nil && res.SafetyDir != "" {
		fmt.Fprintln(os.Stderr, "previous database and data saved in", res.SafetyDir)
	}
	if err != nil {
		return err
	}
	m := res.Manifest
	fmt.Fprintf(os.Stderr, "restored backup of %s (%s, schema %d, version %s): %d files\n", m.CreatedAt.Format(time.RFC3339), m.SourceDatabase, m.SchemaVersion, m.AppVersion, m.Files)
	if m.RunsWithoutOutputs > 0 {
		fmt.Fprintf(os.Stderr, "%d unpinned runs were restored without raw outputs, like purged runs\n", m.RunsWithoutOutputs)
	}
	return nil
}
