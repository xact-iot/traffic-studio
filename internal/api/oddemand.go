package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"traffic-studio/internal/calib"
	"traffic-studio/internal/model"
	"traffic-studio/internal/odm"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/scenario"
	"traffic-studio/internal/store"
	"traffic-studio/internal/sumonet"
)

// ---- OD matrix (DEM-03, DEM-08) ----

// loadOD returns the scenario's OD matrix, building a preview from the
// network when it has none yet.
func (s *Service) loadOD(ctx context.Context, n *model.Network, sc *model.Scenario) (*odm.Matrix, bool, error) {
	if sc.Demand.ODFile != "" {
		if abs, err := s.Layout.Resolve(n.Tenant, n.Scope, n.ID, sc.Demand.ODFile); err == nil {
			if m, err := odm.Load(abs); err == nil {
				return m, true, nil
			}
		}
	}
	net, err := sumonet.ReadFile(filepath.Join(s.Layout.Version(n.Tenant, n.Scope, n.ID, sc.VersionNumber), "network.net.xml"))
	if err != nil {
		return nil, false, err
	}
	src := filepath.Join(s.Layout.Source(n.Tenant, n.Scope, n.ID), "source.osm.xml")
	landuse, attractors, _ := osm.ReadLanduse(src)
	buildings, _ := osm.ReadBuildings(src)
	begin, measure, err := sc.StartSeconds()
	if err != nil {
		return nil, false, err
	}
	d := sc.Demand
	m, err := odm.Build(net, landuse, attractors, buildings, odm.Options{BeginS: begin, EndS: measure + sc.DurationS, MeasureS: measure,
		ThroughFrac: d.ThroughFrac, TargetVC: d.TargetVC, Profile: d.Profile, Scale: d.Scale, CellM: d.ODCellM, BetaPerMin: d.ODBeta})
	return m, false, err
}

func (s *Service) scenarioAndNetwork(ctx context.Context, c Caller, id string) (*model.Scenario, *model.Scenario, *model.Network, error) {
	sc, err := s.Store.GetScenario(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, nil, nil, err
	}
	eff, _, err := scenario.Resolve(ctx, s.Store, sc)
	if err != nil {
		return nil, nil, nil, err
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, sc.NetworkID)
	return sc, eff, n, err
}

func (s *Service) getOD(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ScenarioID string `json:"scenario_id"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	_, eff, n, err := s.scenarioAndNetwork(ctx, c, p.ScenarioID)
	if err != nil {
		return nil, err
	}
	m, saved, err := s.loadOD(ctx, n, eff)
	if err != nil {
		return nil, err
	}
	orig, dest, total := m.Totals()
	hour := make([][]float64, len(m.Zones))
	periods := make([]float64, len(m.Trips))
	for i := range hour {
		hour[i] = make([]float64, len(m.Zones))
	}
	for k, pm := range m.Trips {
		for i := range pm {
			for j, v := range pm[i] {
				hour[i][j] += v
				periods[k] += v
			}
		}
	}
	for i := range hour {
		for j := range hour[i] {
			hour[i][j] = math.Round(hour[i][j]*10) / 10
		}
	}
	zones := make([]map[string]any, len(m.Zones))
	for i, z := range m.Zones {
		zones[i] = map[string]any{"id": z.ID, "name": z.Name, "external": z.External, "lon": z.Lon, "lat": z.Lat, "ring": z.Ring,
			"origins": math.Round(orig[i]), "destinations": math.Round(dest[i]), "landuse": z.Landuse, "buildings_m2": z.Buildings, "roads": len(z.Edges)}
	}
	return map[string]any{"saved": saved, "method": m.Method, "note": m.Note, "begin_s": m.BeginS, "period_s": m.PeriodS,
		"zones": zones, "matrix": hour, "period_totals": periods, "total": math.Round(total), "in_use": eff.Demand.Method == "od"}, nil
}

// updateOD saves an edited matrix (cell edits, scaling or a CSV) to the
// scenario; regenerating demand then turns it into trips.
func (s *Service) updateOD(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ScenarioID string  `json:"scenario_id"`
		Revision   int64   `json:"revision"`
		CSV        string  `json:"csv"`
		ReplaceAll bool    `json:"replace_all"`
		Scale      float64 `json:"scale"`
		Cells      []struct {
			From  string  `json:"from"`
			To    string  `json:"to"`
			Trips float64 `json:"trips_per_hour"` // spread over periods like the current profile
		} `json:"cells"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	sc, eff, n, err := s.scenarioAndNetwork(ctx, c, p.ScenarioID)
	if err != nil {
		return nil, err
	}
	if sc.Revision != p.Revision {
		return nil, store.ErrConflict
	}
	m, _, err := s.loadOD(ctx, n, eff)
	if err != nil {
		return nil, err
	}
	var problems []string
	changed := 0
	if p.CSV != "" {
		if len(p.CSV) > 20<<20 {
			return nil, errf("invalid", "The CSV is too large.")
		}
		k, probs, err := m.ReadCSV(strings.NewReader(p.CSV), p.ReplaceAll)
		if err != nil {
			return nil, errf("invalid", "CSV: %v", err)
		}
		changed, problems = k, probs
	}
	idx := map[string]int{}
	for i, z := range m.Zones {
		idx[z.ID] = i
	}
	for _, cell := range p.Cells {
		i, ok1 := idx[cell.From]
		j, ok2 := idx[cell.To]
		if !ok1 || !ok2 || cell.Trips < 0 {
			problems = append(problems, fmt.Sprintf("cell %s→%s: unknown zone or negative value", cell.From, cell.To))
			continue
		}
		cur := 0.0
		for _, pm := range m.Trips {
			cur += pm[i][j]
		}
		hours := float64(len(m.Trips)*m.PeriodS) / 3600
		for k := range m.Trips {
			if cur > 0 {
				m.Trips[k][i][j] *= cell.Trips * hours / cur
			} else {
				m.Trips[k][i][j] = cell.Trips * float64(m.PeriodS) / 3600
			}
		}
		changed++
	}
	if p.Scale > 0 && p.Scale != 1 {
		if p.Scale > 5 {
			return nil, errf("invalid", "Scale at most 5.")
		}
		for _, pm := range m.Trips {
			for i := range pm {
				for j := range pm[i] {
					pm[i][j] *= p.Scale
				}
			}
		}
		changed++
	}
	m.Method = "edited"
	set := "s" + strings.ReplaceAll(sc.ID, "-", "")[:12]
	dir := s.Layout.Demand(n.Tenant, n.Scope, n.ID, set, int(sc.Revision)+1)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "od.json.gz")
	if err := m.Save(path); err != nil {
		return nil, err
	}
	next := *sc
	next.Demand = eff.Demand
	next.Demand.Method, next.Demand.ODFile = "od", s.Layout.Rel(n.Tenant, n.Scope, n.ID, path)
	if next.ParentID != "" && !contains(next.Overrides, "demand") {
		next.Overrides = append(next.Overrides, "demand")
	}
	if err := s.Store.UpdateScenario(ctx, &next, p.Revision); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "update_od", sc.ID, "ok", fmt.Sprintf("%d changes", changed))
	return map[string]any{"changed": changed, "problems": problems, "revision": next.Revision,
		"note": "Saved. Regenerate demand (method OD) to turn the matrix into trips."}, nil
}

func (s *Service) exportOD(w http.ResponseWriter, r *http.Request, c Caller) {
	_, eff, n, err := s.scenarioAndNetwork(r.Context(), c, r.PathValue("id"))
	if err != nil {
		httpError(w, http.StatusNotFound, "Scenario not found.")
		return
	}
	m, _, err := s.loadOD(r.Context(), n, eff)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="od-matrix.csv"`)
	m.WriteCSV(w)
}

// ---- Counts and calibration (DEM-13..15) ----

func detectorLanes(inters []model.Intersection) map[string]string {
	out := map[string]string{}
	for _, in := range inters {
		for _, d := range in.Detectors {
			out[d.ID] = d.Lane
		}
	}
	return out
}

func (s *Service) importCounts(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ScenarioID string `json:"scenario_id"`
		Revision   int64  `json:"revision"`
		CSV        string `json:"csv"`
		Replace    bool   `json:"replace"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	sc, eff, n, err := s.scenarioAndNetwork(ctx, c, p.ScenarioID)
	if err != nil {
		return nil, err
	}
	if sc.Revision != p.Revision {
		return nil, store.ErrConflict
	}
	counts, problems, err := calib.ParseCounts(strings.NewReader(p.CSV))
	if err != nil {
		return nil, errf("invalid", "CSV: %v", err)
	}
	v, err := s.Store.GetVersion(ctx, n.ID, eff.VersionNumber)
	if err != nil {
		return nil, err
	}
	inters, _ := s.Store.ListIntersections(ctx, v.ID)
	net, err := sumonet.ReadFile(filepath.Join(s.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number), "network.net.xml"))
	if err != nil {
		return nil, err
	}
	lanes := detectorLanes(inters)
	var ok []model.Count
	for _, ct := range counts {
		valid := false
		switch ct.Kind {
		case "detector":
			valid = lanes[ct.Site] != ""
		case "edge":
			valid = net.Edges[ct.Site] != nil
		case "turn":
			parts := strings.Split(ct.Site, ">")
			valid = len(parts) == 2 && net.Edges[parts[0]] != nil && net.Edges[parts[1]] != nil
		}
		if !valid {
			problems = append(problems, fmt.Sprintf("%s %s: not in this network", ct.Kind, ct.Site))
			continue
		}
		ok = append(ok, ct)
	}
	if len(ok) > 5000 {
		return nil, errf("invalid", "At most 5000 counts.")
	}
	next := *sc
	next.Demand = eff.Demand
	if p.Replace {
		next.Demand.Counts = ok
	} else {
		next.Demand.Counts = append(append([]model.Count(nil), eff.Demand.Counts...), ok...)
	}
	if next.ParentID != "" && !contains(next.Overrides, "demand") {
		next.Overrides = append(next.Overrides, "demand")
	}
	if err := s.Store.UpdateScenario(ctx, &next, p.Revision); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "import_counts", sc.ID, "ok", fmt.Sprintf("%d counts", len(ok)))
	return map[string]any{"imported": len(ok), "problems": problems, "total": len(next.Demand.Counts), "revision": next.Revision}, nil
}

// calibrateDemand fits the scenario's routes to its counts as a job.
func (s *Service) calibrateDemand(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ScenarioID string `json:"scenario_id"`
		Revision   int64  `json:"revision"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	sc, eff, n, err := s.scenarioAndNetwork(ctx, c, p.ScenarioID)
	if err != nil {
		return nil, err
	}
	if sc.Revision != p.Revision {
		return nil, store.ErrConflict
	}
	if len(eff.Demand.Counts) == 0 {
		return nil, errf("invalid", "Import counts first.")
	}
	routes, err := s.Layout.Resolve(n.Tenant, n.Scope, n.ID, eff.Demand.RoutesFile)
	if err != nil {
		return nil, err
	}
	job := &model.Job{Tenant: c.Tenant, Scope: c.Scope, NetworkID: n.ID, Kind: "calibrate", State: "running", CreatedBy: c.UserID,
		Steps: []model.JobStep{{Name: "sample", Label: "Fit routes to counts", State: "running"}}}
	if err := s.Store.SaveJob(ctx, job); err != nil {
		return nil, err
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		fail := func(err error) {
			job.State, job.Error = "failed", err.Error()
			job.Steps[0].State = "failed"
			s.Store.SaveJob(bg, job)
		}
		v, err := s.Store.GetVersion(bg, n.ID, eff.VersionNumber)
		if err != nil {
			fail(err)
			return
		}
		inters, _ := s.Store.ListIntersections(bg, v.ID)
		net, err := sumonet.ReadFile(filepath.Join(s.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number), "network.net.xml"))
		if err != nil {
			fail(err)
			return
		}
		vehicles, err := calib.ReadRoutes(routes)
		if err != nil {
			fail(err)
			return
		}
		set := "s" + strings.ReplaceAll(sc.ID, "-", "")[:12]
		dir := s.Layout.Demand(n.Tenant, n.Scope, n.ID, set, int(sc.Revision)+1)
		os.MkdirAll(dir, 0o750)
		out := filepath.Join(dir, "routes.calibrated.rou.xml")
		fit, err := calib.Sample(net, vehicles, eff.Demand.Counts, detectorLanes(inters), out, eff.Demand.Seed)
		if err != nil {
			fail(err)
			return
		}
		writeJSONFile(filepath.Join(dir, "calibration.json"), fit)
		cur, err := s.Store.GetScenario(bg, c.Tenant, c.Scope, sc.ID)
		if err != nil {
			fail(err)
			return
		}
		cur.Demand = eff.Demand
		cur.Demand.RoutesFile = s.Layout.Rel(n.Tenant, n.Scope, n.ID, out)
		cur.Demand.Vehicles, cur.Demand.Calibrated = fit.VehiclesOut, true
		cur.Demand.Calibration = &model.CalibrationResult{Counts: len(fit.Rows), GEHBefore: fit.UnderFiveBefore, GEHAfter: fit.UnderFiveAfter,
			VehiclesIn: fit.VehiclesIn, VehiclesOut: fit.VehiclesOut, Note: "Estimated from routes at free-flow timing; check with a run's calibration report."}
		if cur.ParentID != "" && !contains(cur.Overrides, "demand") {
			cur.Overrides = append(cur.Overrides, "demand")
		}
		if err := s.Store.UpdateScenario(bg, cur, cur.Revision); err != nil {
			fail(err)
			return
		}
		job.State = "completed"
		job.Steps[0].State, job.Steps[0].Detail = "done", fmt.Sprintf("%.0f%% of counts with GEH < 5 (was %.0f%%); %d → %d vehicles", fit.UnderFiveAfter, fit.UnderFiveBefore, fit.VehiclesIn, fit.VehiclesOut)
		s.Store.SaveJob(bg, job)
		s.audit(bg, c, "calibrate_demand", sc.ID, "ok", job.Steps[0].Detail)
	}()
	return job, nil
}

func writeJSONFile(path string, v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	os.WriteFile(path, b, 0o644)
}

// calibrationReport compares a run's simulated counts with the scenario's
// observed counts using the GEH statistic (DEM-15).
func (s *Service) calibrationReport(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		RunID string `json:"run_id"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, p.RunID)
	if err != nil {
		return nil, err
	}
	// Counts come from the scenario as it is now (they are often imported
	// after a reference run), else from the run's manifest.
	var m struct {
		Scenario *model.Scenario `json:"scenario"`
	}
	json.Unmarshal(r.Manifest, &m)
	if sc, err := s.Store.GetScenario(ctx, c.Tenant, c.Scope, r.ScenarioID); err == nil {
		if eff, _, err := scenario.Resolve(ctx, s.Store, sc); err == nil && len(eff.Demand.Counts) > 0 {
			m.Scenario = eff
		}
	}
	if m.Scenario == nil || len(m.Scenario.Demand.Counts) == 0 {
		return nil, errf("invalid", "The run's scenario has no counts.")
	}
	res, err := s.loadResults(r)
	if err != nil {
		return nil, err
	}
	det := map[string]int{}
	for i, d := range res.Detectors {
		det[d.ID] = i
	}
	edge := map[string]int{}
	for i, e := range res.Edges {
		edge[e.ID] = i
	}
	sum := func(series func(k int) float64, start, dur int) (float64, bool) {
		total, covered := 0.0, 0.0
		for k := range res.Network {
			t0 := res.StartS + float64(k)*res.IntervalS
			if t0+1e-6 >= float64(start) && t0 < float64(start+dur) {
				total += series(k)
				covered += res.IntervalS
			}
		}
		return total, covered >= float64(dur)-1e-6
	}
	type row struct {
		Kind     string  `json:"kind"`
		Site     string  `json:"site"`
		StartS   int     `json:"start_s"`
		Observed float64 `json:"observed"`
		Modelled float64 `json:"modelled"`
		GEH      float64 `json:"geh"`
	}
	var rows []row
	var notes []string
	under := 0
	for _, ct := range m.Scenario.Demand.Counts {
		var v float64
		var ok bool
		switch ct.Kind {
		case "detector":
			if i, f := det[ct.Site]; f {
				v, ok = sum(func(k int) float64 { return float64(res.Detector[i][k].Count) }, ct.StartS, ct.DurationS)
			}
		case "edge":
			if i, f := edge[ct.Site]; f {
				v, ok = sum(func(k int) float64 { return res.Link[i][k].VolumeVPH * res.IntervalS / 3600 }, ct.StartS, ct.DurationS)
			}
		}
		if !ok {
			continue
		}
		h := 3600 / float64(ct.DurationS)
		g := calib.GEH(v*h, ct.Count*h)
		if g < 5 {
			under++
		}
		rows = append(rows, row{ct.Kind, ct.Site, ct.StartS, ct.Count, math.Round(v), math.Round(g*100) / 100})
	}
	if len(rows) < len(m.Scenario.Demand.Counts) {
		notes = append(notes, fmt.Sprintf("%d counts could not be compared (turning counts, or intervals outside the run).", len(m.Scenario.Demand.Counts)-len(rows)))
	}
	pct := 0.0
	if len(rows) > 0 {
		pct = math.Round(1000*float64(under)/float64(len(rows))) / 10
	}
	return map[string]any{"rows": rows, "geh_under5_pct": pct, "target_pct": 85, "meets_target": pct >= 85, "notes": notes}, nil
}
