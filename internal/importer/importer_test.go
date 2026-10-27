package importer

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"traffic-studio/internal/files"
	"traffic-studio/internal/geo"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/store"
	"traffic-studio/internal/sumonet"
	"traffic-studio/internal/sumotools"
)

// sampleOSM is the OSM extract cached by the sibling sumo-experiments project.
// Override with TRAFFIC_TEST_OSM. The test is skipped when neither exists.
func sampleOSM(t *testing.T) string {
	p := os.Getenv("TRAFFIC_TEST_OSM")
	if p == "" {
		p = "../../../sumo-experiments/build/wynberg-observatory/source.osm.xml"
	}
	if _, err := os.Stat(p); err != nil {
		t.Skip("no sample OSM extract available: ", err)
	}
	return p
}

func TestImportPipeline(t *testing.T) {
	osmPath := sampleOSM(t)
	tools, err := sumotools.Locate(os.Getenv("TRAFFIC_SUMO_BIN"))
	if err != nil {
		t.Skip("SUMO not installed")
	}
	if err := tools.CheckVersions(context.Background(), "1.28"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite:"+filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	im := New(st, files.Layout{Root: filepath.Join(dir, "data")}, tools, osm.Downloader{}, log)
	ready := make(chan *model.Network, 1)
	im.OnReady = func(_ context.Context, n *model.Network) { ready <- n }

	area := model.Area{Type: "bbox", Ring: []geo.LonLat{{Lon: 18.462, Lat: -33.968}, {Lon: 18.480, Lat: -33.955}}}
	if err := area.Normalize(); err != nil {
		t.Fatal(err)
	}
	n := &model.Network{Tenant: "default", Scope: "default", Name: "Rondebosch", DeviceName: "RONDEBOSCH", Area: area, AreaKM2: area.KM2(),
		DrivingSide: "left", Region: "za", Status: "importing", Source: "upload"}
	if err := st.CreateNetwork(ctx, n); err != nil {
		t.Fatal(err)
	}
	job, err := im.Start(ctx, n, Source{UploadPath: osmPath, Filename: "source.osm.xml"}, "tester")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Minute)
	var j *model.Job
	for {
		j, _ = st.GetJob(ctx, "default", "default", job.ID)
		if j.State == "completed" || j.State == "failed" || j.State == "cancelled" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("import timed out in state %s: %+v", j.State, j.Steps)
		}
		time.Sleep(200 * time.Millisecond)
	}
	im.Wait()
	var got *model.Network
	if j.State == "completed" {
		got = <-ready
	}
	if j.State != "completed" {
		t.Fatalf("job %s: %s\n%s", j.State, j.Error, j.LogExcerpt)
	}
	for _, s := range j.Steps {
		if s.State != "done" {
			t.Fatalf("step %s is %s", s.Name, s.State)
		}
		t.Logf("%-9s %s", s.Name, s.Detail)
	}
	if got.Status != "ready" || got.ActiveVersion != 1 || got.DefaultScenario == "" {
		t.Fatalf("network %+v", got)
	}
	v, err := st.GetVersion(ctx, n.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if v.Stats.Intersections == 0 || v.Stats.Controllable == 0 || v.Stats.Detectors == 0 || v.Stats.RoutedVehicles < 100 {
		t.Fatalf("stats %+v", v.Stats)
	}
	if len(v.Files) < 5 || v.SUMOVersion == "" {
		t.Fatalf("version files/sumo %v %s", v.Files, v.SUMOVersion)
	}
	inters, _ := st.ListIntersections(ctx, v.ID)
	if len(inters) != v.Stats.Intersections {
		t.Fatal("intersections not stored")
	}
	names := map[string]bool{}
	for _, in := range inters {
		if names[in.DeviceName] || in.DeviceName == "" || len(in.DeviceName) > 64 {
			t.Fatalf("bad or duplicate device name %q", in.DeviceName)
		}
		names[in.DeviceName] = true
	}
	sc, err := st.GetScenario(ctx, "default", "default", got.DefaultScenario)
	if err != nil || sc.Demand.RoutesFile == "" || sc.Timing.AmberS != 4 || sc.Timing.AllRedMinS != 1 {
		t.Fatalf("scenario %+v %v", sc, err)
	}
	layout := files.Layout{Root: filepath.Join(dir, "data")}
	for _, rel := range []string{"versions/1/geometry.json.gz", "versions/1/traffic-signals.csv", "versions/1/traffic-signals.geojson", "source/provenance.json", sc.Demand.RoutesFile} {
		p, err := layout.Resolve("default", "default", n.ID, rel)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("missing %s", rel)
		}
	}
	t.Logf("health: %v", v.Health.Counts)
	for _, h := range v.Health.Items {
		t.Logf("  %s %s: %s", h.Severity, h.Code, h.Message)
	}
}

func TestNetconvertArgsClip(t *testing.T) {
	tools := &sumotools.Tools{}
	n := &model.Network{DrivingSide: "left", Area: model.Area{Type: "polygon", Ring: []geo.LonLat{{Lon: 1, Lat: 1}, {Lon: 2, Lat: 1}, {Lon: 2, Lat: 2}, {Lon: 1, Lat: 1}}}}
	args := NetconvertArgs(tools, n, "in.osm", "out.net.xml", "")
	has := func(flag string) int {
		for i, a := range args {
			if a == flag {
				return i
			}
		}
		return -1
	}
	if has("--lefthand") < 0 {
		t.Fatal("left-hand flag missing")
	}
	i := has("--keep-edges.in-geo-boundary")
	if i < 0 || args[i+1] != "1.000000,1.000000,2.000000,1.000000,2.000000,2.000000" {
		t.Fatalf("polygon clip: %v", args)
	}
}

func TestWriteRegionTypes(t *testing.T) {
	dir := t.TempDir()
	path, err := WriteRegionTypes(dir, model.Profiles["za"])
	if err != nil || path == "" {
		t.Fatal(path, err)
	}
	b, _ := os.ReadFile(path)
	for _, want := range []string{`id="highway.tertiary" speed="16.67"`, `id="highway.secondary" speed="16.67"`, `id="highway.primary_link" speed="16.67"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("missing %s in\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "residential") || strings.Contains(string(b), "motorway") {
		t.Fatalf("only rural-speed urban types should change:\n%s", b)
	}
	if path, err := WriteRegionTypes(dir, model.RegionProfile{}); path != "" || err != nil {
		t.Fatal("a profile without an urban speed should write nothing", path, err)
	}
	args := NetconvertArgs(&sumotools.Tools{}, &model.Network{}, "in.osm", "out.net.xml", "region.typ.xml")
	if i := strings.Join(args, " "); !strings.Contains(i, "--type-files region.typ.xml") {
		t.Fatalf("region type file not passed: %v", args)
	}
}

// TestRegionDefaultSpeed converts a small OSM file with the import options
// and checks that untagged urban roads get the region's urban speed while
// maxspeed tags and residential speeds are kept.
func TestRegionDefaultSpeed(t *testing.T) {
	tools, err := sumotools.Locate(os.Getenv("TRAFFIC_SUMO_BIN"))
	if err != nil {
		t.Skip("SUMO not installed")
	}
	if tools.Typemap("osmNetconvert.typ.xml") == "" {
		t.Skip("SUMO typemaps not found")
	}
	dir := t.TempDir()
	area := model.Area{Type: "bbox", Ring: []geo.LonLat{{Lon: 18.419, Lat: -33.921}, {Lon: 18.429, Lat: -33.918}}}
	if err := area.Normalize(); err != nil {
		t.Fatal(err)
	}
	n := &model.Network{DrivingSide: "left", Region: "za", Area: area}
	regionTypes, err := WriteRegionTypes(dir, model.Profiles[n.Region])
	if err != nil {
		t.Fatal(err)
	}
	netPath := filepath.Join(dir, "network.net.xml")
	osmPath, _ := filepath.Abs("../../testdata/osm/untagged-speeds.osm.xml")
	if err := tools.Run(context.Background(), "netconvert", NetconvertArgs(tools, n, osmPath, netPath, regionTypes), dir, filepath.Join(dir, "netconvert.log"), time.Minute); err != nil {
		t.Fatal(err, logOf(err))
	}
	net, err := sumonet.ReadFile(netPath)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{
		"Untagged Tertiary":    60,
		"Untagged Secondary":   60,
		"Tagged Secondary":     80,
		"Untagged Residential": 50,
	}
	seen := map[string]bool{}
	for _, e := range net.NormalEdges() {
		kmh, ok := want[e.Name]
		if !ok {
			continue
		}
		seen[e.Name] = true
		for _, l := range e.Lanes {
			if got := l.Speed * 3.6; got < kmh-0.1 || got > kmh+0.1 {
				t.Errorf("%s (%s) lane %s: %.1f km/h, want %.0f", e.Name, e.Type, l.ID, got, kmh)
			}
		}
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("no edge named %q in the converted network (%d edges)", name, len(net.NormalEdges()))
		}
	}
}

// TestImportFullRun runs the default scenario to the end in SUMO (opt-in:
// TRAFFIC_TEST_FULLRUN=1) and reports teleports and insertion backlog.
func TestImportFullRun(t *testing.T) {
	if os.Getenv("TRAFFIC_TEST_FULLRUN") == "" {
		t.Skip("set TRAFFIC_TEST_FULLRUN=1")
	}
	osmPath := sampleOSM(t)
	tools, err := sumotools.Locate("")
	if err != nil {
		t.Skip("no SUMO")
	}
	dir := t.TempDir()
	if keep := os.Getenv("TRAFFIC_TEST_KEEP"); keep != "" {
		dir = keep
		os.MkdirAll(dir, 0o755)
	}
	ctx := context.Background()
	st, _ := store.Open(ctx, "sqlite:"+filepath.Join(dir, "t.db"))
	defer st.Close()
	layout := files.Layout{Root: filepath.Join(dir, "data")}
	im := New(st, layout, tools, osm.Downloader{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	area := model.Area{Type: "bbox", Ring: []geo.LonLat{{Lon: 18.462, Lat: -33.968}, {Lon: 18.480, Lat: -33.955}}}
	area.Normalize()
	n := &model.Network{Tenant: "default", Scope: "default", Name: "R", DeviceName: "R", Area: area, AreaKM2: area.KM2(), DrivingSide: "left", Region: "za", Status: "importing"}
	st.CreateNetwork(ctx, n)
	job, _ := im.Start(ctx, n, Source{UploadPath: osmPath}, "t")
	for {
		j, _ := st.GetJob(ctx, "default", "default", job.ID)
		if j.State != "queued" && j.State != "running" {
			if j.State != "completed" {
				t.Fatal(j.Error)
			}
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	im.Wait()
	got, _ := st.GetNetwork(ctx, "default", "default", n.ID)
	sc, _ := st.GetScenario(ctx, "default", "default", got.DefaultScenario)
	v, _ := st.GetVersion(ctx, n.ID, 1)
	for _, h := range v.Health.Items {
		t.Logf("%s %s: %s", h.Severity, h.Code, h.Message)
	}
	begin, measure, _ := sc.StartSeconds()
	ver := layout.Version("default", "default", n.ID, 1)
	routes, _ := layout.Resolve("default", "default", n.ID, sc.Demand.RoutesFile)
	stats := filepath.Join(dir, "stats.xml")
	start := time.Now()
	err = tools.Run(ctx, "sumo", []string{"--net-file", filepath.Join(ver, "network.net.xml"), "--route-files", routes,
		"--additional-files", filepath.Join(ver, "vtypes.add.xml") + "," + filepath.Join(ver, "detectors.add.xml"),
		"--begin", fmt.Sprint(begin), "--end", fmt.Sprint(measure + sc.DurationS), "--step-length", "0.5",
		"--no-step-log", "--ignore-route-errors", "--no-warnings", "--statistic-output", stats, "--time-to-teleport", "300"}, dir, filepath.Join(dir, "run.log"), 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(stats)
	t.Logf("vehicles %d, wall %.1fs\n%s", sc.Demand.Vehicles, time.Since(start).Seconds(), b)
}
