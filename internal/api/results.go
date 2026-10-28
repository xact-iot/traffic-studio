package api

import (
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"traffic-studio/internal/ids"
	"traffic-studio/internal/kpi"
	"traffic-studio/internal/model"
	"traffic-studio/internal/session"
)

// ---- Results explorer (RES-02) ----

func (s *Service) loadResults(r *model.Run) (*kpi.Results, error) {
	f, err := os.Open(filepath.Join(s.Layout.Run(r.Tenant, r.Scope, r.NetworkID, r.ID), "results.json.gz"))
	if err != nil {
		return nil, errf("not_found", "This run has no detailed results (it was run before measures were recorded, or it failed at start).")
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	var res kpi.Results
	if err := json.NewDecoder(gz).Decode(&res); err != nil {
		return nil, err
	}
	return &res, nil
}

// resample sums or averages a series into groups of k intervals (KPI-09:
// 15-minute reporting from 1-minute storage).
func resample(v []float64, k int, mean bool) []float64 {
	if k <= 1 {
		return v
	}
	out := make([]float64, 0, (len(v)+k-1)/k)
	for i := 0; i < len(v); i += k {
		var s float64
		n := 0
		for j := i; j < i+k && j < len(v); j++ {
			s += v[j]
			n++
		}
		if mean {
			s /= float64(n)
		}
		out = append(out, math.Round(s*100)/100)
	}
	return out
}

// seriesOf extracts named series for one object.
func seriesOf(res *kpi.Results, object, id string) (map[string][]float64, error) {
	out := map[string][]float64{}
	add := func(name string, v float64) { out[name] = append(out[name], v) }
	switch object {
	case "", "network":
		for _, p := range res.Network {
			add("running", p.Running)
			add("halting", p.Halting)
			add("mean_speed_kmh", p.MeanSpeedKMH)
			add("delay_veh_h", p.DelayVehH)
			add("throughput", float64(p.Throughput))
		}
	case "intersection":
		pts, ok := res.Intersection[id]
		if !ok {
			return nil, errf("not_found", "No results for that intersection.")
		}
		for _, p := range pts {
			add("delay_s", p.DelayS)
			add("throughput", float64(p.Throughput))
			add("queue_veh", p.QueueVeh)
			add("cycle_failures", float64(p.CycleFailures))
		}
		for _, q := range res.EstQueue[id] {
			add("est_queue_veh_detectors", q)
		}
	case "approach":
		for a, info := range res.Approaches {
			if res.Edges[info.Edge].ID != id {
				continue
			}
			for _, p := range res.Approach[a] {
				add("queue_veh", p.QueueVeh)
				add("max_queue_veh", float64(p.MaxQueueVeh))
				add("queue_m", p.QueueM)
				add("delay_s", p.DelayS)
				add("stops_per_veh", p.StopsPerVeh)
				add("volume_vph", p.VolumeVPH)
				add("dos", p.DoS)
				add("green_util", p.GreenUtil)
				add("cycle_failures", float64(p.CycleFailures))
			}
			return out, nil
		}
		return nil, errf("not_found", "No approach on edge %s.", id)
	case "link":
		for e, info := range res.Edges {
			if info.ID != id {
				continue
			}
			for _, p := range res.Link[e] {
				add("travel_time_s", p.TravelTimeS)
				add("speed_kmh", p.SpeedKMH)
				add("tti", p.TTI)
				add("volume_vph", p.VolumeVPH)
				add("density_veh_km", p.DensityVPK)
			}
			return out, nil
		}
		return nil, errf("not_found", "No link %s.", id)
	case "detector":
		for d, info := range res.Detectors {
			if info.ID != id {
				continue
			}
			for _, p := range res.Detector[d] {
				add("count", float64(p.Count))
				add("volume_vph", p.VolumeVPH)
				add("occupancy_pct", p.OccupancyPC)
			}
			return out, nil
		}
		return nil, errf("not_found", "No detector %s.", id)
	default:
		return nil, errf("invalid", "Unknown object %q.", object)
	}
	return out, nil
}

var sumSeries = map[string]bool{"throughput": true, "cycle_failures": true, "count": true, "delay_veh_h": true}

func resampleAll(series map[string][]float64, k int) map[string][]float64 {
	out := map[string][]float64{}
	for name, v := range series {
		out[name] = resample(v, k, !sumSeries[name])
	}
	return out
}

func (s *Service) getResults(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		RunID     string  `json:"run_id"`
		Object    string  `json:"object"`
		ID        string  `json:"id"`
		IntervalS float64 `json:"interval_s"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, p.RunID)
	if err != nil {
		return nil, err
	}
	res, err := s.loadResults(r)
	if err != nil {
		return nil, err
	}
	k := 1
	if p.IntervalS > res.IntervalS {
		k = int(math.Round(p.IntervalS / res.IntervalS))
	}
	if p.Object == "heatmap" {
		return heatmap(res, p.ID, k), nil
	}
	if p.Object == "corridor" {
		for _, ct := range res.Corridors {
			if ct.ID == p.ID {
				return ct, nil
			}
		}
		return nil, errf("not_found", "This run has no time-space data for that corridor (corridors are recorded from runs started after they were defined).")
	}
	if p.Object == "pcd" {
		for a, info := range res.Approaches {
			if res.Edges[info.Edge].ID == p.ID && a < len(res.PCD) {
				return map[string]any{"approach": p.ID, "intersection": info.Intersection, "cycles": res.PCD[a], "totals": res.Totals.Approaches[a]}, nil
			}
		}
		return nil, errf("not_found", "No signal cycles recorded for that approach.")
	}
	series, err := seriesOf(res, p.Object, p.ID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"run_id": r.ID, "interval_s": res.IntervalS * float64(k), "start_s": res.StartS,
		"measure_from_s": res.MeasureFromS, "object": p.Object, "id": p.ID, "series": resampleAll(series, k)}
	if p.Object == "" || p.Object == "network" {
		// Tables for the explorer: intersections, approaches, worst links.
		names := map[string]string{}
		if v, err := s.Store.GetVersion(ctx, r.NetworkID, r.VersionNumber); err == nil {
			inters, _ := s.Store.ListIntersections(ctx, v.ID)
			for _, in := range inters {
				names[in.ID] = in.Name
				if in.Name == "" {
					names[in.ID] = in.TLID
				}
			}
		}
		type interRow struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			kpi.IntersectionTotal
		}
		var rows []interRow
		for id, t := range res.Totals.Intersections {
			rows = append(rows, interRow{id, names[id], t})
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].DelayS > rows[j].DelayS })
		links := append([]kpi.LinkTotal(nil), res.Totals.Links...)
		sort.Slice(links, func(i, j int) bool { return links[i].TTI > links[j].TTI })
		if len(links) > 50 {
			links = links[:50]
		}
		out["intersections"] = rows
		out["approaches"] = res.Totals.Approaches
		out["links"] = links
		out["trips"] = res.Trips
		out["summary"] = r.Summary
	}
	return out, nil
}

// ---- Comparison (RES-03, RES-04) ----

type compareGroup struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	RunIDs  []string `json:"run_ids"`
	Seeds   []int64  `json:"seeds"`
	runs    []*model.Run
	results []*kpi.Results
}

type metricRow struct {
	Metric string        `json:"metric"`
	Label  string        `json:"label"`
	Unit   string        `json:"unit"`
	Better string        `json:"better"` // lower or higher
	Groups []metricValue `json:"groups"`
}

type metricValue struct {
	Mean        float64 `json:"mean"`
	CI95        float64 `json:"ci95"`
	Diff        float64 `json:"diff"`
	DiffPct     float64 `json:"diff_pct"`
	P           float64 `json:"p"`
	Significant bool    `json:"significant"`
}

var summaryMetrics = []struct {
	key, label, unit, better string
	get                      func(*model.RunSummary) float64
}{
	{"mean_travel_time_s", "Mean travel time", "s", "lower", func(s *model.RunSummary) float64 { return s.MeanTravelTimeS }},
	{"mean_delay_s", "Mean delay per trip", "s", "lower", func(s *model.RunSummary) float64 { return s.MeanDelayS }},
	{"p85_travel_time_s", "85th percentile travel time", "s", "lower", func(s *model.RunSummary) float64 { return s.P85TravelTimeS }},
	{"mean_speed_kmh", "Mean speed", "km/h", "higher", func(s *model.RunSummary) float64 { return s.MeanSpeedKMH }},
	{"total_delay_h", "Total delay", "veh·h", "lower", func(s *model.RunSummary) float64 { return s.TotalDelayH }},
	{"trips", "Trips completed", "", "higher", func(s *model.RunSummary) float64 { return float64(s.Trips) }},
	{"vkt", "Vehicle-km travelled", "km", "", func(s *model.RunSummary) float64 { return s.VKT }},
	{"vht", "Vehicle-hours travelled", "h", "lower", func(s *model.RunSummary) float64 { return s.VHT }},
	{"waiting", "Waiting to enter at the end", "veh", "lower", func(s *model.RunSummary) float64 { return float64(s.Waiting) }},
	{"teleports", "Teleports", "", "lower", func(s *model.RunSummary) float64 { return float64(s.Teleports) }},
	{"co2_kg", "CO2 emitted", "kg", "lower", func(s *model.RunSummary) float64 { return s.CO2Kg }},
	{"fuel_l", "Fuel used", "l", "lower", func(s *model.RunSummary) float64 { return s.FuelL }},
}

func (s *Service) compareRuns(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		RunIDs   []string `json:"run_ids"`
		BatchID  string   `json:"batch_id"`
		Baseline string   `json:"baseline"` // group key; default the first group
		Object   string   `json:"object"`
		ID       string   `json:"id"`
		Series   string   `json:"series"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	var runs []*model.Run
	if p.BatchID != "" {
		b, err := s.Store.GetBatch(ctx, c.Tenant, c.Scope, p.BatchID)
		if err != nil {
			return nil, err
		}
		for _, it := range b.Items {
			if it.State == model.RunCompleted {
				if r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, it.RunID); err == nil {
					runs = append(runs, r)
				}
			}
		}
	} else {
		for _, id := range p.RunIDs {
			r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, id)
			if err != nil {
				return nil, err
			}
			runs = append(runs, r)
		}
	}
	// Group runs that differ only by seed.
	var groups []*compareGroup
	byKey := map[string]*compareGroup{}
	for _, r := range runs {
		if r.State != model.RunCompleted || r.Summary == nil {
			return nil, errf("invalid", "Run %s has not completed.", shortID(r.ID))
		}
		key := fmt.Sprintf("%s|%d|%s", r.ScenarioID, r.ScenarioRevision, r.Variant)
		if p.BatchID == "" && r.BatchID == "" {
			key = r.ID // individual runs stay separate unless they come from a batch
		}
		g := byKey[key]
		if g == nil {
			label := r.ScenarioName
			if r.Variant != "" {
				label += " · " + r.Variant
			}
			if p.BatchID == "" && r.BatchID == "" {
				label += " · " + shortTimeOf(r)
			}
			g = &compareGroup{Key: key, Label: label}
			byKey[key] = g
			groups = append(groups, g)
		}
		g.runs = append(g.runs, r)
		g.RunIDs = append(g.RunIDs, r.ID)
		g.Seeds = append(g.Seeds, r.Seed)
	}
	if len(groups) < 2 || len(groups) > 6 {
		return nil, errf("invalid", "Compare 2 to 6 runs or variants (found %d).", len(groups))
	}
	base := 0
	for i, g := range groups {
		if g.Key == p.Baseline {
			base = i
		}
	}
	warnings := likeForLike(runs)

	// KPI table.
	var table []metricRow
	values := func(g *compareGroup, get func(*model.RunSummary) float64) []float64 {
		var v []float64
		for _, r := range g.runs {
			v = append(v, get(r.Summary))
		}
		return v
	}
	emissions := false
	for _, r := range runs {
		if r.Summary.CO2Kg > 0 || r.Summary.FuelL > 0 {
			emissions = true
		}
	}
	for _, m := range summaryMetrics {
		if !emissions && (m.key == "co2_kg" || m.key == "fuel_l") {
			continue
		}
		row := metricRow{Metric: m.key, Label: m.label, Unit: m.unit, Better: m.better}
		bv := values(groups[base], m.get)
		bm, _ := kpi.MeanCI(bv)
		for _, g := range groups {
			v := values(g, m.get)
			mean, ci := kpi.MeanCI(v)
			mv := metricValue{Mean: round2f(mean), CI95: round2f(ci), Diff: round2f(mean - bm), P: 1}
			if bm != 0 {
				mv.DiffPct = round2f((mean - bm) / math.Abs(bm) * 100)
			}
			if g != groups[base] {
				mv.P = round4(kpi.WelchP(v, bv))
				mv.Significant = mv.P < 0.05
			}
			row.Groups = append(row.Groups, mv)
		}
		table = append(table, row)
	}
	warnings = append(warnings, dataQuality(groups)...)
	if !emissions {
		warnings = append(warnings, "Emissions were not recorded in these runs. To compare CO2 and fuel, turn on Emissions in the scenario's Timing & simulation tab and run them again.")
	}

	// Results files: series, difference map and trip distributions.
	for _, g := range groups {
		for _, r := range g.runs {
			if res, err := s.loadResults(r); err == nil {
				g.results = append(g.results, res)
			}
		}
	}
	seriesName := p.Series
	if seriesName == "" {
		seriesName = map[string]string{"": "delay_veh_h", "network": "delay_veh_h", "intersection": "delay_s", "approach": "queue_veh", "link": "travel_time_s", "detector": "volume_vph"}[p.Object]
	}
	type groupSeries struct {
		Key    string    `json:"key"`
		Values []float64 `json:"values"`
	}
	var overlay []groupSeries
	var hist []map[string]any
	linkMeans := make([]map[string]float64, len(groups))
	for gi, g := range groups {
		var sum []float64
		n := 0
		linkMeans[gi] = map[string]float64{}
		linkN := map[string]int{}
		var histSum []int
		for _, res := range g.results {
			ser, err := seriesOf(res, p.Object, p.ID)
			if err == nil {
				v := ser[seriesName]
				for len(sum) < len(v) {
					sum = append(sum, 0)
				}
				for i, x := range v {
					sum[i] += x
				}
				n++
			}
			for _, l := range res.Totals.Links {
				if l.TravelTimeS > 0 {
					linkMeans[gi][l.Edge] += l.TravelTimeS
					linkN[l.Edge]++
				}
			}
			if res.Trips != nil {
				for len(histSum) < len(res.Trips.Histogram) {
					histSum = append(histSum, 0)
				}
				for i, x := range res.Trips.Histogram {
					histSum[i] += x
				}
			}
		}
		for i := range sum {
			sum[i] = round2f(sum[i] / math.Max(1, float64(n)))
		}
		for e, v := range linkMeans[gi] {
			linkMeans[gi][e] = v / float64(linkN[e])
		}
		overlay = append(overlay, groupSeries{Key: g.Key, Values: sum})
		hist = append(hist, map[string]any{"key": g.Key, "bin_s": 30, "counts": histSum})
	}
	type linkDiff struct {
		Edge    string  `json:"edge"`
		DeltaS  float64 `json:"delta_s"`
		DeltaPC float64 `json:"delta_pct"`
	}
	diffMap := map[string][]linkDiff{}
	for gi, g := range groups {
		if gi == base {
			continue
		}
		var d []linkDiff
		for e, v := range linkMeans[gi] {
			if b, ok := linkMeans[base][e]; ok && b > 0 {
				d = append(d, linkDiff{e, round2f(v - b), round2f((v - b) / b * 100)})
			}
		}
		sort.Slice(d, func(i, j int) bool { return d[i].Edge < d[j].Edge })
		diffMap[g.Key] = d
	}
	interval := 60.0
	startS := 0.0
	if len(groups[0].results) > 0 {
		interval, startS = groups[0].results[0].IntervalS, groups[0].results[0].StartS
	}
	return map[string]any{
		"groups": groups, "baseline": groups[base].Key, "warnings": warnings, "table": table,
		"series":         map[string]any{"name": seriesName, "object": p.Object, "id": p.ID, "interval_s": interval, "start_s": startS, "groups": overlay},
		"difference_map": diffMap, "trip_histograms": hist,
	}, nil
}

func round2f(v float64) float64 { return math.Round(v*100) / 100 }
func round4(v float64) float64  { return math.Round(v*10000) / 10000 }
func shortID(id string) string {
	if len(id) > 8 {
		return id[len(id)-8:]
	}
	return id
}
func shortTimeOf(r *model.Run) string { return r.CreatedAt.Format("02 Jan 15:04") }

// likeForLike lists reasons runs are not comparable (RES-04).
func likeForLike(runs []*model.Run) []string {
	type facts struct {
		version          int
		demand, window   string
		warmup, duration int
	}
	get := func(r *model.Run) facts {
		var m session.Manifest
		json.Unmarshal(r.Manifest, &m)
		f := facts{version: r.VersionNumber}
		if m.Scenario != nil {
			f.demand = fmt.Sprint(m.DemandFiles, m.Scenario.Demand.RunScale)
			f.window = m.Scenario.StartTime + " " + m.Scenario.DayType + " " + m.Scenario.Date
			f.warmup, f.duration = m.Scenario.WarmupS, m.Scenario.DurationS
		}
		return f
	}
	out := []string{}
	if len(runs) == 0 {
		return out
	}
	first := get(runs[0])
	seen := map[string]bool{}
	note := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, r := range runs[1:] {
		f := get(r)
		if f.version != first.version {
			note("The runs use different network versions.")
		}
		if f.demand != first.demand {
			note("The runs use different demand.")
		}
		if f.window != first.window || f.duration != first.duration {
			note("The runs cover different time windows.")
		}
		if f.warmup != first.warmup {
			note("The runs have different warm-up periods.")
		}
	}
	return out
}

// dataQuality warns where averages flatter a group: vehicles removed by
// teleporting, or traffic it served much less of than the best-served
// group (often held back at the network's entries), are not in its travel
// times and delays. The baseline is checked too: a strategy that serves
// more traffic can look worse per trip than one that keeps it waiting.
func dataQuality(groups []*compareGroup) []string {
	mean := func(g *compareGroup, get func(*model.RunSummary) float64) float64 {
		t := 0.0
		for _, r := range g.runs {
			t += get(r.Summary)
		}
		return t / float64(len(g.runs))
	}
	trips := func(s *model.RunSummary) float64 { return float64(s.Trips) }
	best, bestTrips := 0, 0.0
	for gi, g := range groups {
		if t := mean(g, trips); t > bestTrips {
			best, bestTrips = gi, t
		}
	}
	var out []string
	for gi, g := range groups {
		if tp := mean(g, func(s *model.RunSummary) float64 { return float64(s.Teleports) }); tp >= 1 {
			what := fmt.Sprintf("%.0f vehicles per run were", tp)
			if math.Round(tp) == 1 {
				what = "1 vehicle per run was"
			}
			out = append(out, fmt.Sprintf("%s: %s teleported (removed when stuck), so its delays and travel times are understated.", g.Label, what))
		}
		if gi != best && bestTrips > 0 {
			if d := 1 - mean(g, trips)/bestTrips; d > 0.05 {
				msg := fmt.Sprintf("%s completed %.0f%% fewer trips than %s", g.Label, d*100, groups[best].Label)
				if w := mean(g, func(s *model.RunSummary) float64 { return float64(s.Waiting) }); w >= 1 {
					msg += fmt.Sprintf(" and left %.0f vehicles waiting to enter", w)
				}
				out = append(out, msg+". Traffic it did not serve is missing from its averages, which flatters it.")
			}
		}
	}
	return out
}

// ---- Saved comparisons (RES-05) ----

func (s *Service) saveComparison(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p model.Comparison
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || len(p.Name) > 120 {
		return nil, errf("invalid", "Give the comparison a name (max 120 characters).")
	}
	if (len(p.RunIDs) < 2 || len(p.RunIDs) > 60) && p.BatchID == "" {
		return nil, errf("invalid", "Choose 2 or more runs, or a batch.")
	}
	if _, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID); err != nil {
		return nil, err
	}
	if p.ID == "" {
		p.ID = ids.New()
	}
	p.Tenant, p.Scope, p.CreatedBy = c.Tenant, c.Scope, c.UserID
	if err := s.Store.SaveComparison(ctx, &p); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Service) listComparisons(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p networkRef
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	list, err := s.Store.ListComparisons(ctx, c.Tenant, c.Scope, p.NetworkID)
	return map[string]any{"comparisons": list}, err
}

func (s *Service) deleteComparison(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	return map[string]any{"deleted": id}, s.Store.DeleteComparison(ctx, c.Tenant, c.Scope, id)
}

// ---- Retention (RES-08) ----

func (s *Service) pinRun(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ID     string `json:"id"`
		Pinned bool   `json:"pinned"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if err := s.Store.PinRun(ctx, c.Tenant, c.Scope, p.ID, p.Pinned); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "pin_run", p.ID, "ok", strconv.FormatBool(p.Pinned))
	return map[string]any{"id": p.ID, "pinned": p.Pinned}, nil
}

// purgeRunOutputs removes raw SUMO outputs, keeping the manifest, summary
// and aggregated results.
func (s *Service) purgeRunOutputs(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, err
	}
	if model.RunActive(r.State) {
		return nil, errf("conflict", "Stop the run first.")
	}
	dir := s.Layout.Run(r.Tenant, r.Scope, r.NetworkID, r.ID)
	freed := dirSize(filepath.Join(dir, "outputs"))
	if err := os.RemoveAll(filepath.Join(dir, "outputs")); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "purge_run_outputs", r.ID, "ok", fmt.Sprintf("%d bytes", freed))
	return map[string]any{"id": r.ID, "freed_bytes": freed}, nil
}

func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

func (s *Service) getStorage(ctx context.Context, c Caller, _ json.RawMessage) (any, error) {
	used := dirSize(s.Layout.Tenant(c.Tenant, c.Scope))
	return map[string]any{"used_bytes": used, "quota_bytes": s.Cfg.TenantQuotaBytes, "retention_days": s.Cfg.RunRetentionDays}, nil
}

// ---- CSV export (RES-06) ----

func (s *Service) exportCSV(w http.ResponseWriter, r *http.Request, c Caller) {
	run, err := s.Store.GetRun(r.Context(), c.Tenant, c.Scope, r.PathValue("id"))
	if err != nil {
		httpError(w, http.StatusNotFound, "Run not found.")
		return
	}
	kind := r.PathValue("kind")
	res, err := s.loadResults(run)
	if err != nil {
		httpError(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="run-%s-%s.csv"`, shortID(run.ID), kind))
	cw := csv.NewWriter(w)
	defer cw.Flush()
	clock := func(i int) string {
		t := int(res.StartS + float64(i)*res.IntervalS)
		return fmt.Sprintf("%02d:%02d", t/3600, t%3600/60)
	}
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	switch kind {
	case "network":
		cw.Write([]string{"interval_start", "running", "halting", "mean_speed_kmh", "delay_veh_h", "throughput"})
		for i, p := range res.Network {
			cw.Write([]string{clock(i), f(p.Running), f(p.Halting), f(p.MeanSpeedKMH), f(p.DelayVehH), strconv.Itoa(p.Throughput)})
		}
	case "approaches":
		cw.Write([]string{"interval_start", "intersection", "edge", "queue_veh", "max_queue_veh", "queue_m", "spillback", "delay_s", "stops_per_veh", "volume_vph", "dos", "green_util", "cycle_failures"})
		for a, info := range res.Approaches {
			for i, p := range res.Approach[a] {
				cw.Write([]string{clock(i), info.Intersection, res.Edges[info.Edge].ID, f(p.QueueVeh), strconv.Itoa(p.MaxQueueVeh), f(p.QueueM),
					strconv.FormatBool(p.Spillback), f(p.DelayS), f(p.StopsPerVeh), f(p.VolumeVPH), f(p.DoS), f(p.GreenUtil), strconv.Itoa(p.CycleFailures)})
			}
		}
	case "links":
		cw.Write([]string{"interval_start", "edge", "travel_time_s", "speed_kmh", "tti", "volume_vph", "density_veh_km"})
		for e, info := range res.Edges {
			for i, p := range res.Link[e] {
				if p.VolumeVPH == 0 && p.SpeedKMH == 0 {
					continue
				}
				cw.Write([]string{clock(i), info.ID, f(p.TravelTimeS), f(p.SpeedKMH), f(p.TTI), f(p.VolumeVPH), f(p.DensityVPK)})
			}
		}
	case "detectors":
		cw.Write([]string{"interval_start", "detector", "intersection", "count", "volume_vph", "occupancy_pct"})
		for d, info := range res.Detectors {
			for i, p := range res.Detector[d] {
				cw.Write([]string{clock(i), info.ID, info.Intersection, strconv.Itoa(p.Count), f(p.VolumeVPH), f(p.OccupancyPC)})
			}
		}
	case "trips":
		trips, _, err := kpi.ReadTripinfo(filepath.Join(s.Layout.Run(run.Tenant, run.Scope, run.NetworkID, run.ID), "outputs", "tripinfo.xml.gz"))
		if err != nil {
			cw.Write([]string{"error"})
			cw.Write([]string{"The raw trip output was purged or is missing."})
			return
		}
		cw.Write([]string{"depart_s", "duration_s", "route_length_m", "time_loss_s", "waiting_s", "vehicle_type", "unfinished"})
		for _, t := range trips {
			cw.Write([]string{f(t.Depart), f(t.Duration), f(t.Length), f(t.TimeLoss), f(t.Waiting), t.VType, strconv.FormatBool(t.Unfinished)})
		}
	default:
		httpError(w, http.StatusNotFound, "Unknown export.")
	}
}

// heatmap returns one link metric for every edge with traffic and every
// interval, for map playback (UI-19). metric: speed_kmh, tti, volume_vph,
// density_veh_km or travel_time_s.
func heatmap(res *kpi.Results, metric string, k int) map[string]any {
	if metric == "" {
		metric = "speed_kmh"
	}
	var edges []string
	var values [][]float64
	for e, info := range res.Edges {
		var v []float64
		any := false
		for _, p := range res.Link[e] {
			x := map[string]float64{"speed_kmh": p.SpeedKMH, "tti": p.TTI, "volume_vph": p.VolumeVPH, "density_veh_km": p.DensityVPK, "travel_time_s": p.TravelTimeS}[metric]
			any = any || x != 0
			v = append(v, x)
		}
		if any {
			edges = append(edges, info.ID)
			values = append(values, resample(v, k, true))
		}
	}
	return map[string]any{"metric": metric, "interval_s": res.IntervalS * float64(k), "start_s": res.StartS, "edges": edges, "values": values,
		"free_flow_kmh": freeFlow(res, edges)}
}

func freeFlow(res *kpi.Results, edges []string) []float64 {
	by := map[string]float64{}
	for _, e := range res.Edges {
		by[e.ID] = math.Round(e.VmaxMS * 3.6)
	}
	out := make([]float64, len(edges))
	for i, e := range edges {
		out[i] = by[e]
	}
	return out
}
