// Package importer turns a map area or an uploaded OSM file into a runnable
// network: download, convert, stage model and detectors, quick demand,
// validation and a SUMO load test, with step-by-step progress (IMP-16).
package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"traffic-studio/internal/demand"
	"traffic-studio/internal/files"
	"traffic-studio/internal/geo"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/store"
	"traffic-studio/internal/sumonet"
	"traffic-studio/internal/sumotools"
)

// ImportProfile identifies the netconvert option set (IMP-08).
const ImportProfile = "default-v1"

// Step names, in order.
var steps = []model.JobStep{
	{Name: "prepare", Label: "Prepare area"},
	{Name: "download", Label: "Get OpenStreetMap data"},
	{Name: "convert", Label: "Convert to a SUMO network"},
	{Name: "model", Label: "Signals, stages and detectors"},
	{Name: "demand", Label: "Generate default traffic"},
	{Name: "validate", Label: "Check network and load in SUMO"},
	{Name: "finalize", Label: "Save network and default scenario"},
}

type Importer struct {
	Store      *store.Store
	Layout     files.Layout
	Tools      *sumotools.Tools
	Downloader osm.Downloader
	Log        *slog.Logger
	// OnReady is called after a network becomes ready.
	OnReady func(ctx context.Context, n *model.Network)
	// Events, when set, receives import failures as XACT events (XI-10).
	Events interface {
		PublishEvent(severity, device, message string, params map[string]any) error
	}

	mu      sync.Mutex
	running map[string]context.CancelFunc
	wg      sync.WaitGroup
	sem     chan struct{}
}

func New(s *store.Store, layout files.Layout, tools *sumotools.Tools, dl osm.Downloader, log *slog.Logger) *Importer {
	return &Importer{Store: s, Layout: layout, Tools: tools, Downloader: dl, Log: log, running: map[string]context.CancelFunc{}, sem: make(chan struct{}, 2)}
}

// Source describes where the OSM data comes from.
type Source struct {
	UploadPath string // when set, use this file instead of Overpass
	Filename   string
}

// Start creates the job and runs it in the background.
func (im *Importer) Start(ctx context.Context, n *model.Network, src Source, actor string) (*model.Job, error) {
	job := &model.Job{Tenant: n.Tenant, Scope: n.Scope, NetworkID: n.ID, Kind: "import", State: "queued", CreatedBy: actor}
	job.Steps = append([]model.JobStep(nil), steps...)
	for i := range job.Steps {
		job.Steps[i].State = "pending"
	}
	if src.UploadPath != "" {
		job.Steps[1].Label = "Read uploaded OpenStreetMap file"
	}
	if err := im.Store.SaveJob(ctx, job); err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithCancel(context.Background())
	im.mu.Lock()
	im.running[job.ID] = cancel
	im.mu.Unlock()
	im.wg.Add(1)
	go func() {
		defer im.wg.Done()
		defer cancel()
		defer func() {
			im.mu.Lock()
			delete(im.running, job.ID)
			im.mu.Unlock()
		}()
		select {
		case im.sem <- struct{}{}:
		case <-runCtx.Done():
			im.finish(context.Background(), job, n, context.Canceled, "")
			return
		}
		defer func() { <-im.sem }()
		err, logTail := im.run(runCtx, job, n, src)
		im.finish(context.Background(), job, n, err, logTail)
	}()
	return job, nil
}

// Cancel stops a running job.
func (im *Importer) Cancel(jobID string) bool {
	im.mu.Lock()
	defer im.mu.Unlock()
	if c, ok := im.running[jobID]; ok {
		c()
		return true
	}
	return false
}

// Wait waits for running jobs (used at shutdown, after cancelling them).
func (im *Importer) Wait() { im.wg.Wait() }

// CancelAll cancels every running job.
func (im *Importer) CancelAll() {
	im.mu.Lock()
	defer im.mu.Unlock()
	for _, c := range im.running {
		c()
	}
}

func (im *Importer) step(ctx context.Context, job *model.Job, name, state, detail string) {
	t := time.Now().UTC()
	for i := range job.Steps {
		s := &job.Steps[i]
		if s.Name != name {
			continue
		}
		s.State = state
		if detail != "" {
			s.Detail = detail
		}
		switch state {
		case "running":
			s.StartedAt = &t
		case "done", "failed", "skipped":
			s.EndedAt = &t
		}
	}
	if state == "running" {
		job.State = "running"
	}
	if err := im.Store.SaveJob(ctx, job); err != nil {
		im.Log.Error("save job", "job", job.ID, "err", err)
	}
}

func (im *Importer) finish(ctx context.Context, job *model.Job, n *model.Network, err error, logTail string) {
	n2, gerr := im.Store.GetNetwork(ctx, n.Tenant, n.Scope, n.ID)
	if gerr != nil {
		im.Log.Warn("network gone before import finished", "network", n.ID)
		return
	}
	switch {
	case err == nil:
		job.State = "completed"
	case errors.Is(err, context.Canceled):
		job.State, job.Error = "cancelled", "Import cancelled."
		n2.Status = "failed"
	default:
		job.State, job.Error, job.LogExcerpt = "failed", err.Error(), logTail
		n2.Status = "failed"
		if im.Events != nil {
			go im.Events.PublishEvent("ERROR", "TRAFFIC."+n2.DeviceName+".STATUS", fmt.Sprintf("Import of %s failed: %v", n2.Name, err), map[string]any{"kind": "import_failed", "job_id": job.ID})
		}
	}
	for i := range job.Steps {
		if job.Steps[i].State == "running" {
			if err == nil {
				job.Steps[i].State = "done"
			} else {
				job.Steps[i].State = "failed"
			}
		}
	}
	if err := im.Store.SaveJob(ctx, job); err != nil {
		im.Log.Error("save job", "err", err)
	}
	if err != nil {
		if uerr := im.Store.UpdateNetwork(ctx, n2, 0); uerr != nil {
			im.Log.Error("update network after failed import", "err", uerr)
		}
		im.Log.Warn("import failed", "network", n.ID, "job", job.ID, "err", err)
		im.Store.Audit(ctx, n.Tenant, n.Scope, job.CreatedBy, "import_network", n.ID, "failed", err.Error())
		return
	}
	im.Log.Info("import completed", "network", n.ID, "name", n.Name)
	im.Store.Audit(ctx, n.Tenant, n.Scope, job.CreatedBy, "import_network", n.ID, "completed", "")
	if im.OnReady != nil {
		im.OnReady(ctx, n2)
	}
}

func (im *Importer) run(ctx context.Context, job *model.Job, n *model.Network, src Source) (error, string) {
	// prepare
	im.step(ctx, job, "prepare", "running", "")
	netDir := im.Layout.Network(n.Tenant, n.Scope, n.ID)
	srcDir := im.Layout.Source(n.Tenant, n.Scope, n.ID)
	verDir := im.Layout.Version(n.Tenant, n.Scope, n.ID, 1)
	demDir := im.Layout.Demand(n.Tenant, n.Scope, n.ID, "default", 1)
	for _, d := range []string{netDir, srcDir, verDir, demDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return err, ""
		}
	}
	writeFile(filepath.Join(srcDir, "area.geojson"), fmt.Sprintf(`{"type":"Feature","properties":{"area_km2":%.3f},"geometry":{"type":"Polygon","coordinates":[%s]}}`, n.AreaKM2, ringJSON(n.Area.Ring)))
	im.step(ctx, job, "prepare", "done", fmt.Sprintf("%.2f km², %s-hand traffic", n.AreaKM2, n.DrivingSide))

	// download or upload
	osmPath := filepath.Join(srcDir, "source.osm.xml")
	im.step(ctx, job, "download", "running", "")
	var prov osm.Provenance
	if src.UploadPath != "" {
		if err := files.CopyFile(src.UploadPath, osmPath); err != nil {
			return err, ""
		}
		if err := osm.Validate(osmPath); err != nil {
			return fmt.Errorf("uploaded file: %w", err), ""
		}
		sum, size, err := osm.Hash(osmPath)
		if err != nil {
			return err, ""
		}
		prov = osm.Provenance{Source: "upload", Filename: src.Filename, RetrievedAt: time.Now().UTC(), SHA256: sum, Bytes: size, Licence: osm.Licence, Attribution: osm.Attribution}
	} else {
		var err error
		prov, err = im.Downloader.Download(ctx, n.Area.BBox(), osmPath)
		if err != nil {
			return err, ""
		}
	}
	osm.WriteProvenance(filepath.Join(srcDir, "provenance.json"), prov)
	im.step(ctx, job, "download", "done", fmt.Sprintf("%.1f MB", float64(prov.Bytes)/1e6))
	if err := ctx.Err(); err != nil {
		return err, ""
	}

	// convert
	im.step(ctx, job, "convert", "running", "")
	netPath := filepath.Join(verDir, "network.net.xml")
	regionTypes, err := WriteRegionTypes(verDir, model.Profiles[n.Region])
	if err != nil {
		return err, ""
	}
	if err := im.Tools.Run(ctx, "netconvert", NetconvertArgs(im.Tools, n, osmPath, netPath, regionTypes), verDir, filepath.Join(verDir, "netconvert.log"), 20*time.Minute); err != nil {
		return err, logOf(err)
	}
	net, err := sumonet.ReadFile(netPath)
	if err != nil {
		return fmt.Errorf("read converted network: %w", err), ""
	}
	if len(net.NormalEdges()) == 0 {
		return errors.New("the converted network has no roads; choose an area with drivable streets"), ""
	}
	im.step(ctx, job, "convert", "done", fmt.Sprintf("%d edges, %d signals", len(net.NormalEdges()), len(net.TLOrder)))

	// model
	im.step(ctx, job, "model", "running", "")
	inters := BuildIntersections(net)
	if err := WriteDetectors(filepath.Join(verDir, "detectors.add.xml"), inters); err != nil {
		return err, ""
	}
	if err := files.WriteJSONGz(filepath.Join(verDir, "geometry.json.gz"), BuildGeometry(net, inters)); err != nil {
		return err, ""
	}
	if err := WriteSignalAudit(filepath.Join(verDir, "traffic-signals.csv"), filepath.Join(verDir, "traffic-signals.geojson"), inters); err != nil {
		return err, ""
	}
	controllable, detectors := 0, 0
	for _, in := range inters {
		if in.Controllable {
			controllable++
		}
		detectors += len(in.Detectors)
	}
	im.step(ctx, job, "model", "done", fmt.Sprintf("%d intersections (%d converted), %d detectors", len(inters), controllable, detectors))
	if err := ctx.Err(); err != nil {
		return err, ""
	}

	// demand
	im.step(ctx, job, "demand", "running", "")
	profile := model.Profiles[n.Region]
	sc := DefaultScenario(n, profile)
	begin, measure, _ := sc.StartSeconds()
	opts := demand.Options{BeginS: begin, EndS: measure + sc.DurationS, MeasureS: measure, Scale: sc.Demand.Scale,
		ThroughFrac: sc.Demand.ThroughFrac, TargetVC: sc.Demand.TargetVC, Mix: sc.Demand.Mix, Seed: sc.Demand.Seed}
	landuse, attractors, err := osm.ReadLanduse(osmPath)
	if err != nil {
		im.Log.Warn("land use unreadable; demand uses road classes only", "err", err)
	}
	typesPath := filepath.Join(verDir, "vtypes.add.xml")
	if err := demand.WriteTypes(typesPath); err != nil {
		return err, ""
	}
	tripsPath := filepath.Join(demDir, "trips.xml")
	gen, err := demand.Generate(net, landuse, attractors, opts, tripsPath)
	if err != nil {
		return err, ""
	}
	routesPath := filepath.Join(demDir, "routes.rou.xml")
	routed, err := demand.Route(ctx, im.Tools, netPath, tripsPath, typesPath, routesPath, demDir, opts)
	if err != nil {
		return err, logOf(err)
	}
	if routed == 0 {
		return errors.New("no trip could be routed; the network may be disconnected"), sumotools.Tail(routesPath+".log", 3000)
	}
	estimate, err := demand.EstimateCapacity(routesPath, net, demand.LaneGreenShares(inters, sc.Timing), sc.Demand.TargetVC, opts.BeginS, opts.EndS)
	if err != nil {
		return fmt.Errorf("capacity estimate: %w", err), ""
	}
	im.step(ctx, job, "demand", "running", fmt.Sprintf("%d vehicles routed; load-testing demand levels in SUMO", routed))
	evalEnd := measure + min(sc.DurationS, 1800)
	// Start below the estimate: it ignores unsignalized junctions, and a
	// gridlocked first load test is the slowest one.
	cal, err := demand.Calibrate(ctx, routesPath, estimate.Factor*0.5, demand.LoadTestConfig{
		Tools: im.Tools, NetPath: netPath, Additional: []string{typesPath}, BeginS: begin, EvalEndS: evalEnd, Dir: demDir,
	})
	if err != nil {
		return fmt.Errorf("demand load test: %w", err), ""
	}
	writeJSON(filepath.Join(demDir, "calibration.json"), cal)
	sc.Demand.CapacityFactor = cal.Factor
	kept := cal.Kept
	sc.Demand.TripsFile = im.Layout.Rel(n.Tenant, n.Scope, n.ID, tripsPath)
	sc.Demand.RoutesFile = im.Layout.Rel(n.Tenant, n.Scope, n.ID, routesPath)
	sc.Demand.Trips, sc.Demand.Vehicles = gen.Trips, kept
	im.step(ctx, job, "demand", "done", fmt.Sprintf("%d vehicles (%s peak, %d entries, %.0f%% of generated level after %d load tests, uncalibrated)", kept, gen.Period, gen.Entries, cal.Factor*100, len(cal.Tests)))

	// validate
	im.step(ctx, job, "validate", "running", "")
	entries, exits := map[string]bool{}, map[string]bool{}
	for _, e := range gen.Boundary {
		entries[e] = true
	}
	for _, e := range gen.ExitEdges {
		exits[e] = true
	}
	health := Health(net, inters, entries, exits)
	if gen.Trips > 0 {
		unroutable := gen.Trips - routed
		if frac := float64(unroutable) / float64(gen.Trips); frac > 0.05 {
			health.Add(model.HealthItem{Severity: "warning", Code: "unroutable", Message: fmt.Sprintf("%d of %d generated trips (%.0f%%) could not be routed and were dropped.", unroutable, gen.Trips, frac*100)})
		} else if unroutable > 0 {
			health.Add(model.HealthItem{Severity: "info", Code: "unroutable", Message: fmt.Sprintf("%d of %d generated trips could not be routed and were dropped.", unroutable, gen.Trips)})
		}
	}
	if cal.Stable {
		health.Add(model.HealthItem{Severity: "info", Code: "demand_load_tested", Message: cal.Message})
	} else {
		health.Add(model.HealthItem{Severity: "warning", Code: "demand_gridlock", Message: cal.Message})
	}
	health.Add(model.HealthItem{Severity: "info", Code: "demand_uncalibrated", Message: "Default traffic is generated from road classes and land use, not from counts. Treat results as indicative until demand is calibrated."})
	smokeLog := filepath.Join(verDir, "load-test.log")
	smokeArgs := []string{"--net-file", netPath, "--route-files", routesPath, "--additional-files", typesPath + "," + filepath.Join(verDir, "detectors.add.xml"),
		"--begin", fmt.Sprint(begin), "--end", fmt.Sprint(begin + 30), "--no-step-log", "--ignore-route-errors", "--no-warnings"}
	if err := im.Tools.Run(ctx, "sumo", smokeArgs, verDir, smokeLog, 5*time.Minute); err != nil {
		return fmt.Errorf("SUMO could not load the network: %w", err), logOf(err)
	}
	im.step(ctx, job, "validate", "done", fmt.Sprintf("%d errors, %d warnings", health.Counts["error"], health.Counts["warning"]))

	// finalize
	im.step(ctx, job, "finalize", "running", "")
	v := &model.NetworkVersion{NetworkID: n.ID, Number: 1, State: "published", ImportProfile: ImportProfile, SUMOVersion: im.Tools.Version(),
		Projection: net.Projection.Definition, BBox: net.BBox(), Health: health, Files: map[string]string{}}
	for _, name := range []string{"network.net.xml", "vtypes.add.xml", "detectors.add.xml", "geometry.json.gz"} {
		sum, _, err := osm.Hash(filepath.Join(verDir, name))
		if err != nil {
			return err, ""
		}
		v.Files["versions/1/"+name] = sum
	}
	v.Files["source/source.osm.xml"] = prov.SHA256
	laneKM := 0.0
	for _, e := range net.NormalEdges() {
		laneKM += e.Length() * float64(len(e.Lanes)) / 1000
	}
	v.Stats = model.VersionStats{Edges: len(net.NormalEdges()), LaneKM: laneKM, Junctions: len(net.Junctions), Signals: len(net.TLOrder),
		Intersections: len(inters), Controllable: controllable, Detectors: detectors, Trips: gen.Trips, RoutedVehicles: kept, Unroutable: gen.Trips - routed}
	if err := im.Store.SaveVersion(ctx, v, inters); err != nil {
		return err, ""
	}
	sc.VersionNumber = 1
	if err := im.Store.CreateScenario(ctx, sc); err != nil {
		return err, ""
	}
	cur, err := im.Store.GetNetwork(ctx, n.Tenant, n.Scope, n.ID)
	if err != nil {
		return err, ""
	}
	cur.Status, cur.ActiveVersion, cur.DefaultScenario = "ready", 1, sc.ID
	if err := im.Store.UpdateNetwork(ctx, cur, 0); err != nil {
		return err, ""
	}
	*n = *cur
	im.step(ctx, job, "finalize", "done", "")
	return nil, ""
}

func logOf(err error) string {
	var re *sumotools.RunError
	if errors.As(err, &re) {
		return re.Log
	}
	return ""
}

func ringJSON(ring []geo.LonLat) string {
	parts := make([]string, len(ring))
	for i, p := range ring {
		parts[i] = fmt.Sprintf("[%.6f,%.6f]", p.Lon, p.Lat)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func writeFile(path, content string) error { return os.WriteFile(path, []byte(content), 0o644) }

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// urbanTypes are the OSM road types whose typemap speeds (80 to 100 km/h)
// are rural limits. Residential, unclassified and slower types already have
// urban speeds; motorways and trunk roads keep theirs.
var urbanTypes = []string{"primary", "secondary", "tertiary", "primary_link", "secondary_link", "tertiary_link"}

// RegionTypesFile is the netconvert type file written by WriteRegionTypes.
const RegionTypesFile = "region-speeds.typ.xml"

// WriteRegionTypes writes a netconvert type file to dir that sets the
// profile's urban speed limit on urbanTypes. Loaded after the SUMO typemap,
// it changes only their speed; OSM maxspeed tags still take precedence. It
// returns "" without writing when the profile has no urban speed.
func WriteRegionTypes(dir string, p model.RegionProfile) (string, error) {
	if p.UrbanSpeedKMH <= 0 {
		return "", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<!-- %s urban speed limit %g km/h for roads without a maxspeed tag -->\n<types>\n", p.Name, p.UrbanSpeedKMH)
	for _, t := range urbanTypes {
		fmt.Fprintf(&b, "    <type id=\"highway.%s\" speed=\"%.2f\"/>\n", t, p.UrbanSpeedKMH/3.6)
	}
	b.WriteString("</types>\n")
	path := filepath.Join(dir, RegionTypesFile)
	if err := writeFile(path, b.String()); err != nil {
		return "", err
	}
	return path, nil
}

// NetconvertArgs builds the netconvert command line for the default import
// profile (IMP-08, IMP-09). The area ring clips the network. regionTypes,
// from WriteRegionTypes, overrides typemap speeds when not empty.
func NetconvertArgs(tools *sumotools.Tools, n *model.Network, osmPath, outPath, regionTypes string) []string {
	args := []string{
		"--osm-files", osmPath, "--output-file", outPath,
		"--geometry.remove", "--roundabouts.guess", "--ramps.guess", "--junctions.join",
		"--tls.guess-signals", "--tls.discard-simple", "--tls.join", "--tls.default-type", "static",
		"--remove-edges.isolated", "--keep-edges.by-vclass", "passenger",
		"--output.street-names", "--output.original-names", "--osm.turn-lanes",
		// U-turns only at dead ends, so cul-de-sacs and roads cut by the area
		// boundary stay connected without unrealistic U-turns at junctions.
		"--no-turnarounds.except-deadend",
		"--proj.utm", "--no-warnings",
	}
	var typeFiles []string
	if tm := tools.Typemap("osmNetconvert.typ.xml"); tm != "" {
		typeFiles = append(typeFiles, tm)
	}
	if regionTypes != "" {
		typeFiles = append(typeFiles, regionTypes)
	}
	if len(typeFiles) > 0 {
		args = append(args, "--type-files", strings.Join(typeFiles, ","))
	}
	if n.DrivingSide == "left" {
		args = append(args, "--lefthand")
	}
	if len(n.Area.Ring) >= 4 {
		coords := make([]string, 0, len(n.Area.Ring)*2)
		ring := n.Area.Ring
		if ring[0] == ring[len(ring)-1] {
			ring = ring[:len(ring)-1]
		}
		if n.Area.Type == "bbox" {
			b := n.Area.BBox()
			coords = append(coords, f6(b.West), f6(b.South), f6(b.East), f6(b.North))
		} else {
			for _, p := range ring {
				coords = append(coords, f6(p.Lon), f6(p.Lat))
			}
		}
		args = append(args, "--keep-edges.in-geo-boundary", strings.Join(coords, ","))
	}
	return args
}

func f6(v float64) string { return fmt.Sprintf("%.6f", v) }

// DefaultScenario returns the weekday morning scenario created on import
// (IMP-17, DEM-01): 15 minutes of warm-up, then one hour from 07:00.
func DefaultScenario(n *model.Network, p model.RegionProfile) *model.Scenario {
	return &model.Scenario{
		Tenant: n.Tenant, Scope: n.Scope, NetworkID: n.ID, Name: "Default weekday morning",
		Description: "Generated on import: uncalibrated demand from road classes and land use, imported fixed-time signal plans.",
		DayType:     "weekday", StartTime: "07:00", DurationS: 3600, WarmupS: 900,
		Demand: model.DemandSettings{Method: "quick", Scale: 1, ThroughFrac: 0.4, TargetVC: 0.7, Mix: append([]model.VehicleShare(nil), demand.DefaultMix...), Seed: 1},
		Timing: p.Timing,
		Sim:    model.SimSettings{StepLengthS: 0.5, ControlIntervalS: 1, Seed: 1, TeleportS: 300},
		Tags:   []string{"default", "am"}, Observability: "detectors_only",
	}
}
