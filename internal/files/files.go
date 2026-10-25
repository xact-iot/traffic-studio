// Package files defines the data directory layout (STO-02): one directory per
// network, below the tenant and scope, so data stays partitioned (NFR-23).
package files

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"traffic-studio/internal/config"
	"traffic-studio/internal/ids"
)

type Layout struct{ Root string }

func (l Layout) scopeDir(tenant, scope string) string {
	if !config.ValidToken(tenant) || !config.ValidToken(scope) {
		panic("files: invalid tenant or scope token")
	}
	return filepath.Join(l.Root, tenant, scope)
}

func checkID(id string) {
	if !ids.Valid(id) {
		panic("files: invalid object ID")
	}
}

// Network is the directory of one network.
func (l Layout) Network(tenant, scope, id string) string {
	checkID(id)
	return filepath.Join(l.scopeDir(tenant, scope), "networks", id)
}

func (l Layout) Source(tenant, scope, id string) string {
	return filepath.Join(l.Network(tenant, scope, id), "source")
}

func (l Layout) Version(tenant, scope, id string, n int) string {
	return filepath.Join(l.Network(tenant, scope, id), "versions", strconv.Itoa(n))
}

func (l Layout) Demand(tenant, scope, id, set string, revision int) string {
	if !config.ValidToken(set) {
		panic("files: invalid demand set")
	}
	return filepath.Join(l.Network(tenant, scope, id), "demand", set, strconv.Itoa(revision))
}

func (l Layout) Run(tenant, scope, networkID, runID string) string {
	checkID(runID)
	return filepath.Join(l.Network(tenant, scope, networkID), "runs", runID)
}

func (l Layout) Uploads(tenant, scope string) string {
	return filepath.Join(l.scopeDir(tenant, scope), "uploads")
}

// Tenant returns the tenant/scope directory, for quota checks.
func (l Layout) Tenant(tenant, scope string) string { return l.scopeDir(tenant, scope) }

// Rel returns path relative to the network directory, for manifests.
func (l Layout) Rel(tenant, scope, networkID, path string) string {
	r, err := filepath.Rel(l.Network(tenant, scope, networkID), path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(r)
}

// Resolve joins a manifest-relative path to the network directory and
// refuses anything that escapes it.
func (l Layout) Resolve(tenant, scope, networkID, rel string) (string, error) {
	base := l.Network(tenant, scope, networkID)
	p := filepath.Join(base, filepath.FromSlash(rel))
	if p != base && !strings.HasPrefix(p, base+string(filepath.Separator)) {
		return "", errors.New("path escapes the network directory")
	}
	return p, nil
}

// Size returns the total size of files below dir.
func Size(dir string) int64 {
	var total int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

// WriteJSONGz writes v as gzip-compressed JSON.
func WriteJSONGz(path string, v any) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	gz, _ := gzip.NewWriterLevel(f, gzip.BestCompression)
	enc := json.NewEncoder(gz)
	if err := enc.Encode(v); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := errors.Join(gz.Close(), f.Close()); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// ReadJSONGz reads gzip-compressed JSON into v.
func ReadJSONGz(path string, v any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	return json.NewDecoder(gz).Decode(v)
}

// CopyFile copies src to dst.
func CopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// ReadJSON decodes a JSON file.
func ReadJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}
