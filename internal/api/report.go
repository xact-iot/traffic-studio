package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"traffic-studio/internal/files"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/kpi"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/report"
	"traffic-studio/internal/session"
)

// ---- PDF reports (RES-07) ----

type reportContext struct {
	network *model.Network
	geom    *importer.Geometry
	inters  map[string]model.Intersection
	prov    *osm.Provenance
}

func (s *Service) reportContext(ctx context.Context, c Caller, networkID string, version int) (*reportContext, error) {
	n, v, err := s.versionFor(ctx, c, networkID, version)
	if err != nil {
		return nil, err
	}
	rc := &reportContext{network: n, inters: map[string]model.Intersection{}}
	var g importer.Geometry
	if err := files.ReadJSONGz(filepath.Join(s.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number), "geometry.json.gz"), &g); err == nil {
		rc.geom = &g
	}
	list, _ := s.Store.ListIntersections(ctx, v.ID)
	for _, in := range list {
		rc.inters[in.ID] = in
	}
	var prov osm.Provenance
	if err := files.ReadJSON(filepath.Join(s.Layout.Source(n.Tenant, n.Scope, n.ID), "provenance.json"), &prov); err == nil {
		rc.prov = &prov
	}
	return rc, nil
}

func (rc *reportContext) attribution(sumo string) string {
	parts := []string{"Map data © OpenStreetMap contributors, available under the Open Database Licence (ODbL)."}
	if rc.prov != nil && !rc.prov.RetrievedAt.IsZero() {
		parts[0] = fmt.Sprintf("Map data © OpenStreetMap contributors (ODbL), retrieved %s.", rc.prov.RetrievedAt.Format("2 January 2006"))
	}
	parts = append(parts, "Simulated with Eclipse SUMO "+sumo+" (EPL-2.0).")
	return strings.Join(parts, " ")
}

// ttiColor colours a travel time index.
func ttiColor(tti float64) [3]int {
	switch {
	case tti <= 0:
		return [3]int{209, 213, 219}
	case tti < 1.2:
		return [3]int{22, 163, 74}
	case tti < 1.6:
		return [3]int{234, 179, 8}
	case tti < 2.5:
		return [3]int{234, 88, 12}
	}
	return [3]int{185, 28, 28}
}

func (rc *reportContext) mapEdges(color func(id string) [3]int) []report.MapEdge {
	if rc.geom == nil {
		return nil
	}
	out := make([]report.MapEdge, 0, len(rc.geom.Edges))
	for _, e := range rc.geom.Edges {
		out = append(out, report.MapEdge{Shape: e.Shape, Lanes: e.Lanes, Color: color(e.ID)})
	}
	return out
}

func (rc *reportContext) markers() []report.MapMarker {
	var out []report.MapMarker
	for _, in := range rc.inters {
		out = append(out, report.MapMarker{Lon: in.Lon, Lat: in.Lat})
	}
	return out
}

func clock(s float64) string {
	t := int(math.Round(s))
	return fmt.Sprintf("%02d:%02d", (t/3600)%24, (t/60)%60)
}

func hm(s float64) string {
	m := int(math.Round(s / 60))
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", m/60, m%60)
}

// assumptions lists a scenario's settings for a report.
func assumptions(sc *model.Scenario, m *session.Manifest) [][2]string {
	if sc == nil {
		return nil
	}
	day := sc.DayType
	if sc.Date != "" {
		day = sc.Date + " (" + sc.DayType + ")"
	}
	rows := [][2]string{
		{"Period", fmt.Sprintf("%s from %s for %s, after %s warm-up", day, sc.StartTime, hm(float64(sc.DurationS)), hm(float64(sc.WarmupS)))},
	}
	dem := sc.Demand
	method := map[string]string{"": "generated from road classes and land use", "quick": "generated from road classes and land use", "od": "origin-destination matrix (gravity model)"}[dem.Method]
	if method == "" {
		method = dem.Method
	}
	d := fmt.Sprintf("%s; %s vehicles", method, report.Num(float64(dem.Vehicles), 0))
	if dem.RunScale > 0 && dem.RunScale != 1 {
		d += fmt.Sprintf(", scaled ×%.2f", dem.RunScale)
	}
	if dem.Calibrated && dem.Calibration != nil {
		d += fmt.Sprintf("; calibrated to %d counts (GEH < 5 for %.0f%%)", dem.Calibration.Counts, dem.Calibration.GEHAfter)
	} else {
		d += "; not calibrated to counts"
	}
	rows = append(rows, [2]string{"Demand", d})
	t := sc.Timing
	rows = append(rows, [2]string{"Signal timing rules", fmt.Sprintf("amber %.0f s, all-red at least %.0f s, minimum green %.0f s, pedestrian clearance at least %.0f s", t.AmberS, t.AllRedMinS, t.MinGreenS, t.PedClearanceMinS)})
	ctl := sc.Control.Default
	if ctl == "" {
		ctl = "fixed_time"
	}
	ctl = strings.ReplaceAll(ctl, "_", " ")
	if n := len(sc.Control.Assignments); n > 0 {
		ctl += fmt.Sprintf("; %d intersections assigned individually", n)
	}
	rows = append(rows, [2]string{"Control", ctl})
	if len(sc.Incidents) > 0 {
		var names []string
		for _, inc := range sc.Incidents {
			name := inc.Name
			if name == "" {
				name = strings.ReplaceAll(inc.Type, "_", " ")
			}
			names = append(names, fmt.Sprintf("%s at %s", name, hm(inc.StartS)))
		}
		rows = append(rows, [2]string{"Planned incidents", strings.Join(names, "; ")})
	}
	obs := map[string]string{"": "detectors only", "detectors_only": "detectors only", "ground_truth": "ground truth"}[sc.Observability]
	rows = append(rows, [2]string{"Controllers see", obs})
	sim := fmt.Sprintf("step %.1f s, teleport after %d s", sc.Sim.StepLengthS, sc.Sim.TeleportS)
	if sc.Sim.Emissions {
		sim += ", emissions on"
	}
	rows = append(rows, [2]string{"Simulation", sim})
	if m != nil {
		rows = append(rows, [2]string{"Software", fmt.Sprintf("SUMO %s, Traffic Studio %s", m.SUMOVersion, m.ServiceVersion)})
	}
	return rows
}

// runReportPDF writes a report for one run.
func (s *Service) runReportPDF(ctx context.Context, c Caller, runID string) ([]byte, string, error) {
	r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, runID)
	if err != nil {
		return nil, "", err
	}
	if r.Summary == nil {
		return nil, "", errf("invalid", "The run has no results yet.")
	}
	var man session.Manifest
	json.Unmarshal(r.Manifest, &man)
	rc, err := s.reportContext(ctx, c, r.NetworkID, r.VersionNumber)
	if err != nil {
		return nil, "", err
	}
	res, _ := s.loadResults(r)
	title := "Run report: " + r.ScenarioName
	if r.Variant != "" {
		title += " · " + r.Variant
	}
	sub := fmt.Sprintf("%s, network version %d · run %s", rc.network.Name, r.VersionNumber, shortID(r.ID))
	d := report.New(title, sub, time.Now(), "Traffic Studio · "+rc.network.Name+" · run "+shortID(r.ID))

	d.Heading("Summary")
	sum := r.Summary
	kv := [][2]string{
		{"Run", fmt.Sprintf("%s, %s, seed %d", r.ID, r.Mode, r.Seed)},
		{"Measured", fmt.Sprintf("%s to %s simulated time", clock(float64(sum.MeasureFromS)), clock(float64(sum.MeasureToS)))},
		{"Started", r.CreatedAt.Format("2 Jan 2006 15:04 MST") + " by " + r.CreatedBy},
	}
	if r.ForkOf != nil {
		kv = append(kv, [2]string{"Forked from", fmt.Sprintf("run %s at %s", shortID(r.ForkOf.RunID), clock(r.ForkOf.SimTime))})
	}
	if r.OnDraft {
		kv = append(kv, [2]string{"Network", "an unpublished draft version"})
	}
	d.KeyValues(kv)
	var rows [][]string
	for _, m := range summaryMetrics {
		v := m.get(sum)
		if (m.key == "co2_kg" || m.key == "fuel_l") && v == 0 {
			continue
		}
		dec := 1
		if m.key == "trips" || m.key == "teleports" {
			dec = 0
		}
		rows = append(rows, []string{m.label, report.Num(v, dec), m.unit})
	}
	d.Table([]string{"Measure", "Value", "Unit"}, rows, []float64{3, 1.4, 1}, nil)
	if len(sum.DataQualityNotes) > 0 {
		d.Note("Data quality: " + strings.Join(sum.DataQualityNotes, " "))
	}

	d.Heading("Scenario and assumptions")
	if man.Scenario != nil && man.Scenario.Description != "" {
		d.Para(man.Scenario.Description)
	}
	d.KeyValues(assumptions(man.Scenario, &man))

	if res != nil {
		tti := map[string]float64{}
		for _, l := range res.Totals.Links {
			tti[l.Edge] = l.TTI
		}
		d.Heading("Network")
		d.Map("Travel time index by road (measurement period)", rc.mapEdges(func(id string) [3]int { return ttiColor(tti[id]) }), rc.markers(),
			[]report.Series{{Name: "free (< 1.2)"}, {Name: "1.2–1.6"}, {Name: "1.6–2.5"}, {Name: "congested (≥ 2.5)"}, {Name: "no traffic"}},
			[][3]int{ttiColor(1), ttiColor(1.3), ttiColor(2), ttiColor(3), ttiColor(0)}, rc.attribution(man.SUMOVersion))
		// Charts cover the measurement period, after the warm-up.
		from := 0
		if res.IntervalS > 0 {
			from = min(len(res.Network), max(0, int((res.MeasureFromS-res.StartS)/res.IntervalS)))
		}
		xl := func(i int) string { return clock(res.StartS + float64(i+from)*res.IntervalS) }
		var delay, running, speed []float64
		for _, p := range res.Network[from:] {
			delay, running, speed = append(delay, p.DelayVehH), append(running, p.Running), append(speed, p.MeanSpeedKMH)
		}
		d.LineChart("Network delay", "veh·h per interval", []report.Series{{Name: "Delay", Values: delay}}, xl, 38)
		d.LineChart("Vehicles in the network", "vehicles", []report.Series{{Name: "Running", Values: running}}, xl, 32)
		d.LineChart("Mean speed", "km/h", []report.Series{{Name: "Mean speed", Values: speed}}, xl, 32)

		if len(res.Totals.Intersections) > 0 {
			d.Heading("Intersections")
			type row struct {
				name string
				t    kpi.IntersectionTotal
			}
			var list []row
			for id, t := range res.Totals.Intersections {
				name := rc.inters[id].Name
				if name == "" {
					name = id
				}
				list = append(list, row{name, t})
			}
			sort.Slice(list, func(i, j int) bool { return list[i].t.DelayS > list[j].t.DelayS })
			var rows [][]string
			var bars []report.Bar
			for i, x := range list {
				rows = append(rows, []string{x.name, report.Num(x.t.DelayS, 1), x.t.LOS, report.Num(float64(x.t.Throughput), 0), report.Num(float64(x.t.MaxQueueVeh), 0), report.Num(float64(x.t.CycleFailures), 0)})
				if i < 12 {
					bars = append(bars, report.Bar{Label: x.name, Values: []float64{x.t.DelayS}})
				}
			}
			d.BarChart("Mean delay per vehicle (s)", "", nil, bars)
			d.Table([]string{"Intersection", "Delay (s)", "LOS", "Vehicles", "Max queue", "Cycle failures"}, rows, []float64{3.4, 1, 0.7, 1, 1, 1.1}, nil)
		}
		var coord [][]string
		for _, a := range res.Totals.Approaches {
			if a.Arrivals < 20 {
				continue
			}
			name := rc.inters[a.Intersection].Name
			coord = append(coord, []string{name + " · " + rc.edgeName(a.Edge), report.Num(float64(a.Arrivals), 0), report.Num(a.PercentOnGreen, 0) + "%", report.Num(a.PlatoonRatio, 2)})
		}
		if len(coord) > 0 {
			sort.Slice(coord, func(i, j int) bool { return coord[i][0] < coord[j][0] })
			d.Heading("Coordination")
			d.Para("Arrivals on green are vehicles reaching the stop line while their movement is green. The platoon ratio compares that share with the share of the cycle that is green; above 1 means progression is favourable.")
			d.Table([]string{"Approach", "Arrivals", "On green", "Platoon ratio"}, coord, []float64{3.6, 1, 1, 1}, nil)
		}
	}
	d.Heading("Notes and attribution")
	if man.Scenario != nil && !man.Scenario.Demand.Calibrated {
		d.Para("Demand was not calibrated to traffic counts. Treat absolute values as indicative; differences between control options on the same demand are more reliable.")
	}
	d.Para(rc.attribution(man.SUMOVersion))
	b, err := d.Bytes()
	return b, fmt.Sprintf("run-%s.pdf", shortID(r.ID)), err
}

func (rc *reportContext) edgeName(id string) string {
	if rc.geom != nil {
		for _, e := range rc.geom.Edges {
			if e.ID == id {
				if e.Name != "" {
					return e.Name + " (" + id + ")"
				}
				break
			}
		}
	}
	return id
}

// comparisonReportPDF writes a report comparing runs or batch variants.
func (s *Service) comparisonReportPDF(ctx context.Context, c Caller, runIDs []string, batchID, baseline string) ([]byte, string, error) {
	body, _ := json.Marshal(map[string]any{"run_ids": runIDs, "batch_id": batchID, "baseline": baseline})
	out, err := s.compareRuns(ctx, c, body)
	if err != nil {
		return nil, "", err
	}
	raw, _ := json.Marshal(out)
	var cmp struct {
		Groups []struct {
			Key    string   `json:"key"`
			Label  string   `json:"label"`
			RunIDs []string `json:"run_ids"`
			Seeds  []int64  `json:"seeds"`
		} `json:"groups"`
		Baseline string      `json:"baseline"`
		Warnings []string    `json:"warnings"`
		Table    []metricRow `json:"table"`
		Series   struct {
			IntervalS float64 `json:"interval_s"`
			StartS    float64 `json:"start_s"`
			Groups    []struct {
				Key    string    `json:"key"`
				Values []float64 `json:"values"`
			} `json:"groups"`
		} `json:"series"`
		DiffMap map[string][]struct {
			Edge    string  `json:"edge"`
			DeltaPC float64 `json:"delta_pct"`
		} `json:"difference_map"`
	}
	if err := json.Unmarshal(raw, &cmp); err != nil {
		return nil, "", err
	}
	first, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, cmp.Groups[0].RunIDs[0])
	if err != nil {
		return nil, "", err
	}
	var man session.Manifest
	json.Unmarshal(first.Manifest, &man)
	rc, err := s.reportContext(ctx, c, first.NetworkID, first.VersionNumber)
	if err != nil {
		return nil, "", err
	}
	// Variants of one scenario are labelled by variant alone.
	prefix := ""
	if i := strings.Index(cmp.Groups[0].Label, " · "); i > 0 {
		prefix = cmp.Groups[0].Label[:i+len(" · ")]
		for _, g := range cmp.Groups {
			if !strings.HasPrefix(g.Label, prefix) {
				prefix = ""
				break
			}
		}
	}
	label := map[string]string{}
	base := 0
	for i := range cmp.Groups {
		g := &cmp.Groups[i]
		g.Label = strings.TrimPrefix(g.Label, prefix)
		label[g.Key] = g.Label
		if g.Key == cmp.Baseline {
			base = i
		}
	}
	sub := fmt.Sprintf("%s · %d options · baseline: %s", rc.network.Name, len(cmp.Groups), label[cmp.Baseline])
	if prefix != "" {
		sub = fmt.Sprintf("%s · %s · %d options · baseline: %s", rc.network.Name, strings.TrimSuffix(prefix, " · "), len(cmp.Groups), label[cmp.Baseline])
	}
	d := report.New("Comparison report", sub, time.Now(), "Traffic Studio · "+rc.network.Name+" · comparison")
	d.Heading("Options compared")
	var kv [][2]string
	for _, g := range cmp.Groups {
		seeds := make([]string, len(g.Seeds))
		for i, sd := range g.Seeds {
			seeds[i] = fmt.Sprint(sd)
		}
		kv = append(kv, [2]string{g.Label, fmt.Sprintf("%d run(s), seeds %s", len(g.RunIDs), strings.Join(seeds, ", "))})
	}
	d.KeyValues(kv)
	if len(cmp.Warnings) > 0 {
		d.Note("Not like for like: " + strings.Join(cmp.Warnings, " "))
	}

	d.Heading("Measures")
	header := []string{"Measure"}
	widths := []float64{2.6}
	for _, g := range cmp.Groups {
		header = append(header, g.Label)
		widths = append(widths, 1.5)
	}
	var rows [][]string
	hl := map[[2]int]int{}
	for _, m := range cmp.Table {
		allZero := true
		for _, v := range m.Groups {
			if v.Mean != 0 {
				allZero = false
			}
		}
		if allZero && (m.Metric == "co2_kg" || m.Metric == "fuel_l") {
			continue
		}
		row := []string{m.Label}
		if m.Unit != "" {
			row[0] += " (" + m.Unit + ")"
		}
		for gi, v := range m.Groups {
			cell := report.Num(v.Mean, 1)
			if v.CI95 > 0 {
				cell += " ± " + report.Num(v.CI95, 1)
			}
			if gi != base && v.DiffPct != 0 {
				cell += fmt.Sprintf(" (%+.0f%%)", v.DiffPct)
				if v.Significant && m.Better != "" {
					good := (m.Better == "lower") == (v.Diff < 0)
					hl[[2]int{len(rows), gi + 1}] = map[bool]int{true: 1, false: -1}[good]
				}
			}
			row = append(row, cell)
		}
		rows = append(rows, row)
	}
	d.Table(header, rows, widths, hl)
	d.Note("Values are means over runs with 95% confidence intervals. Differences are against the baseline; green and red mark differences that are statistically significant (Welch's t-test, p < 0.05) in the better or worse direction.")

	if len(cmp.Series.Groups) > 0 {
		var series []report.Series
		for _, g := range cmp.Series.Groups {
			series = append(series, report.Series{Name: label[g.Key], Values: g.Values})
		}
		d.LineChart("Network delay over time", "veh·h per interval", series, func(i int) string { return clock(cmp.Series.StartS + float64(i)*cmp.Series.IntervalS) }, 42)
	}
	for _, g := range cmp.Groups {
		diffs, ok := cmp.DiffMap[g.Key]
		if !ok {
			continue
		}
		delta := map[string]float64{}
		for _, x := range diffs {
			delta[x.Edge] = x.DeltaPC
		}
		color := func(id string) [3]int {
			v, ok := delta[id]
			switch {
			case !ok:
				return [3]int{209, 213, 219}
			case v <= -10:
				return [3]int{22, 163, 74}
			case v <= -3:
				return [3]int{134, 239, 172}
			case v < 3:
				return [3]int{156, 163, 175}
			case v < 10:
				return [3]int{252, 165, 165}
			}
			return [3]int{185, 28, 28}
		}
		d.Map("Travel time change by road: "+g.Label+" against "+label[cmp.Baseline], rc.mapEdges(color), nil,
			[]report.Series{{Name: "≥ 10% faster"}, {Name: "3–10% faster"}, {Name: "within 3%"}, {Name: "3–10% slower"}, {Name: "≥ 10% slower"}},
			[][3]int{{22, 163, 74}, {134, 239, 172}, {156, 163, 175}, {252, 165, 165}, {185, 28, 28}}, "")
	}
	d.Heading("Scenario and assumptions (baseline)")
	if man.Scenario != nil && man.Scenario.Description != "" {
		d.Para(man.Scenario.Description)
	}
	d.KeyValues(assumptions(man.Scenario, &man))
	d.Heading("Notes and attribution")
	d.Para(rc.attribution(man.SUMOVersion))
	b, err := d.Bytes()
	return b, "comparison.pdf", err
}

func (s *Service) runReport(w http.ResponseWriter, r *http.Request, c Caller) {
	b, name, err := s.runReportPDF(r.Context(), c, r.PathValue("id"))
	s.sendPDF(w, r, c, b, name, "run "+r.PathValue("id"), err)
}

func (s *Service) comparisonReport(w http.ResponseWriter, r *http.Request, c Caller) {
	q := r.URL.Query()
	var runIDs []string
	if v := q.Get("run_ids"); v != "" {
		runIDs = strings.Split(v, ",")
	}
	b, name, err := s.comparisonReportPDF(r.Context(), c, runIDs, q.Get("batch_id"), q.Get("baseline"))
	s.sendPDF(w, r, c, b, name, "comparison", err)
}

func (s *Service) sendPDF(w http.ResponseWriter, r *http.Request, c Caller, b []byte, name, what string, err error) {
	if err != nil {
		code := http.StatusBadRequest
		if rpc := toRPC(err); rpc.Code == "not_found" {
			code = http.StatusNotFound
		}
		httpError(w, code, toRPC(err).Message)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b)
	s.audit(r.Context(), c, "pdf_report", what, "ok", name)
}
