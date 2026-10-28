// Package testenv prepares an imported sample network for integration tests.
// Tests that need it are skipped when SUMO or the sample OSM file is absent.
package testenv

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"traffic-studio/internal/files"
	"traffic-studio/internal/geo"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/store"
	"traffic-studio/internal/sumotools"
)

// Env is an imported sample network.
type Env struct {
	Dir     string
	Store   *store.Store
	Layout  files.Layout
	Tools   *sumotools.Tools
	Network *model.Network
	Log     *slog.Logger
	// ImportTime is how long the import job took.
	ImportTime time.Duration
}

// SampleOSM returns the sample OSM path or skips the test.
func SampleOSM(t testing.TB) string {
	p := os.Getenv("TRAFFIC_TEST_OSM")
	if p == "" {
		for _, c := range []string{"../../../sumo-experiments/build/wynberg-observatory/source.osm.xml", "../../../../sumo-experiments/build/wynberg-observatory/source.osm.xml"} {
			if _, err := os.Stat(c); err == nil {
				p = c
				break
			}
		}
	}
	if p == "" {
		t.Skip("no sample OSM extract (set TRAFFIC_TEST_OSM)")
	}
	abs, _ := filepath.Abs(p)
	return abs
}

// Tools returns the SUMO tools or skips the test.
func Tools(t testing.TB) *sumotools.Tools {
	tools, err := sumotools.Locate(os.Getenv("TRAFFIC_SUMO_BIN"))
	if err != nil {
		t.Skip("SUMO not installed: ", err)
	}
	if err := tools.CheckVersions(context.Background(), "1.28"); err != nil {
		t.Skip("SUMO version: ", err)
	}
	return tools
}

// Logger discards output unless TRAFFIC_TEST_LOG is set.
func Logger() *slog.Logger {
	if os.Getenv("TRAFFIC_TEST_LOG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// Import imports the 2.4 km² Rondebosch sample into a fresh store.
func Import(t testing.TB) *Env {
	t.Helper()
	return ImportArea(t, "Rondebosch", geo.BBox{West: 18.462, South: -33.968, East: 18.480, North: -33.955})
}

// ImportArea imports a bounding box of the sample extract into a fresh store.
func ImportArea(t testing.TB, name string, box geo.BBox) *Env {
	t.Helper()
	area := model.Area{Type: "bbox", Ring: []geo.LonLat{{Lon: box.West, Lat: box.South}, {Lon: box.East, Lat: box.North}}}
	return ImportOSM(t, name, SampleOSM(t), area)
}

// ImportOSM imports an area of an OSM file into a fresh store.
func ImportOSM(t testing.TB, name, osmPath string, area model.Area) *Env {
	t.Helper()
	tools := Tools(t)
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite:"+filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &Env{Dir: dir, Store: st, Layout: files.Layout{Root: filepath.Join(dir, "data")}, Tools: tools, Log: Logger()}
	im := importer.New(st, e.Layout, tools, osm.Downloader{}, e.Log)
	if err := area.Normalize(); err != nil {
		t.Fatal(err)
	}
	n := &model.Network{Tenant: "default", Scope: "default", Name: name, DeviceName: strings.ToUpper(name), Area: area, AreaKM2: area.KM2(),
		DrivingSide: "left", Region: "za", TimeZone: "Africa/Johannesburg", Status: "importing", Source: "upload"}
	if err := st.CreateNetwork(ctx, n); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	job, err := im.Start(ctx, n, importer.Source{UploadPath: osmPath, Filename: "sample.osm"}, "tester")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Minute)
	for {
		j, _ := st.GetJob(ctx, "default", "default", job.ID)
		if j.State == "completed" {
			break
		}
		if j.State == "failed" || j.State == "cancelled" {
			t.Fatalf("import %s: %s\n%s", j.State, j.Error, j.LogExcerpt)
		}
		if time.Now().After(deadline) {
			t.Fatal("import timed out")
		}
		time.Sleep(100 * time.Millisecond)
	}
	im.Wait()
	e.ImportTime = time.Since(started)
	e.Network, err = st.GetNetwork(ctx, "default", "default", n.ID)
	if err != nil {
		t.Fatal(err)
	}
	return e
}
