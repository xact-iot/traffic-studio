// Package promote moves configuration between installations of the same
// organisation with promotion packages (SCN-07, PRM-01..09): export with
// dependencies, dry run, all-or-nothing apply and rollback.
package promote

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Format identifies the package layout.
const Format = "traffic-studio-promotion/1"

// Object kinds.
const (
	KindNetwork  = "network"
	KindVersion  = "network_version"
	KindScenario = "scenario"
	KindTemplate = "incident_template"
	KindProfile  = "region_profile"
	KindAdapter  = "adapter"
)

// Object is one exported object (PRM-03).
type Object struct {
	Kind      string   `json:"kind"`
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Version   int64    `json:"version"` // network version number or revision
	Hash      string   `json:"hash"`    // content hash, comparable across installations
	Path      string   `json:"path"`    // document in the package
	Files     []string `json:"files,omitempty"`
	DependsOn []string `json:"depends_on,omitempty"` // kind:id
	Network   string   `json:"network,omitempty"`    // owning network
}

// Key identifies an object.
func (o Object) Key() string { return o.Kind + ":" + o.ID }

// Secret is something the target must set after import (PRM-02).
type Secret struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
	What string `json:"what"`
}

// Manifest describes a package (PRM-03).
type Manifest struct {
	Format         string            `json:"format"`
	Installation   string            `json:"installation"`
	ExportedBy     string            `json:"exported_by"`
	ExportedAt     time.Time         `json:"exported_at"`
	ServiceVersion string            `json:"service_version"`
	SUMOVersion    string            `json:"sumo_version"`
	Objects        []Object          `json:"objects"`
	Secrets        []Secret          `json:"secrets"`
	Excluded       []string          `json:"excluded"`
	Files          map[string]string `json:"files"` // package path -> sha256
	Checksum       string            `json:"checksum"`
}

// computeChecksum hashes the sorted file list with each file's hash and
// the object list, so any change to the contents changes it.
func (m *Manifest) computeChecksum() string {
	h := sha256.New()
	names := make([]string, 0, len(m.Files))
	for n := range m.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(h, "%s %s\n", n, m.Files[n])
	}
	objs, _ := json.Marshal(m.Objects)
	h.Write(objs)
	return hex.EncodeToString(h.Sum(nil))
}

// Object returns the object with key, or nil.
func (m *Manifest) Object(key string) *Object {
	for i := range m.Objects {
		if m.Objects[i].Key() == key {
			return &m.Objects[i]
		}
	}
	return nil
}

// fileHash returns the sha256 of a file.
func fileHash(p string) (string, error) {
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

// writeArchive writes dir (with manifest.json) as a gzip tar.
func writeArchive(dir, out string) error {
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Name: filepath.ToSlash(rel), Mode: 0o644, Size: info.Size(), ModTime: info.ModTime(), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		defer src.Close()
		_, err = io.Copy(tw, src)
		return err
	})
	if err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return f.Close()
}

// Extract unpacks a package into dir, refusing unsafe entries and more
// than limit bytes, and verifies every file against the manifest and the
// manifest's checksum.
func Extract(pkg, dir string, limit int64) (*Manifest, error) {
	f, err := os.Open(pkg)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, errors.New("the package is not a gzip file")
	}
	tr := tar.NewReader(gz)
	var total int64
	seen := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the package is damaged: %w", err)
		}
		name := path.Clean(h.Name)
		if h.Typeflag != tar.TypeReg || name != h.Name || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") || name == ".." || strings.Contains(name, "\\") {
			return nil, fmt.Errorf("the package contains an unsafe entry %q", h.Name)
		}
		total += h.Size
		if total > limit {
			return nil, fmt.Errorf("the package is larger than %d MB unpacked", limit>>20)
		}
		dst := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return nil, err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
		if err != nil {
			return nil, fmt.Errorf("the package repeats or cannot write %q: %w", name, err)
		}
		_, err = io.Copy(out, io.LimitReader(tr, h.Size))
		out.Close()
		if err != nil {
			return nil, err
		}
		seen[name] = true
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, errors.New("the package has no manifest")
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("the manifest is not valid: %w", err)
	}
	if m.Format != Format {
		return nil, fmt.Errorf("unsupported package format %q", m.Format)
	}
	for name, sum := range m.Files {
		if !seen[name] {
			return nil, fmt.Errorf("the package lacks %s", name)
		}
		got, err := fileHash(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil || got != sum {
			return nil, fmt.Errorf("%s does not match its checksum; the package was changed or damaged", name)
		}
	}
	for name := range seen {
		if _, ok := m.Files[name]; !ok && name != "manifest.json" {
			return nil, fmt.Errorf("%s is not listed in the manifest", name)
		}
	}
	if m.computeChecksum() != m.Checksum {
		return nil, errors.New("the package checksum does not match its contents")
	}
	return &m, nil
}
