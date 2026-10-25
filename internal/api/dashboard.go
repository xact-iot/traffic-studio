package api

import (
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"sync"

	"traffic-studio/internal/files"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/kpi"
	"traffic-studio/internal/live"
	"traffic-studio/internal/model"
)

// ---- Dashboard widgets (XI-09) ----

var geomCache sync.Map // version dir -> *importer.Geometry

func (s *Service) geometryOf(n *model.Network, version int) *importer.Geometry {
	dir := s.Layout.Version(n.Tenant, n.Scope, n.ID, version)
	if g, ok := geomCache.Load(dir); ok {
		return g.(*importer.Geometry)
	}
	var g importer.Geometry
	if err := files.ReadJSONGz(filepath.Join(dir, "geometry.json.gz"), &g); err != nil {
		return nil
	}
	geomCache.Store(dir, &g)
	return &g
}

// findNetwork matches a network by ID, name or device name; empty means
// the only (or first) network.
func (s *Service) findNetwork(ctx context.Context, c Caller, key string) (*model.Network, error) {
	list, err := s.Store.ListNetworks(ctx, c.Tenant, c.Scope)
	if err != nil {
		return nil, err
	}
	key = strings.TrimSpace(strings.ToLower(key))
	for i := range list {
		n := &list[i]
		if n.Status != "ready" {
			continue
		}
		if key == "" || n.ID == key || strings.ToLower(n.Name) == key || strings.ToLower(n.DeviceName) == key {
			return n, nil
		}
	}
	return nil, errf("not_found", "No ready network matches %q.", key)
}

type dashIntersection struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Device      string  `json:"device"`
	Stage       string  `json:"stage,omitempty"`
	StageName   string  `json:"stage_name,omitempty"`
	ElapsedS    float64 `json:"elapsed_s"`
	Plan        string  `json:"plan,omitempty"`
	Mode        string  `json:"mode,omitempty"`
	CycleS      float64 `json:"cycle_s,omitempty"`
	CycleSecond float64 `json:"cycle_second,omitempty"`
	State       string  `json:"state,omitempty"`
	QueueVeh    int     `json:"queue_veh"`
	Approaches  []struct {
		Name     string `json:"name"`
		QueueVeh int    `json:"queue_veh"`
	} `json:"approaches"`
	DelayS float64 `json:"delay_s,omitempty"` // last completed run
	LOS    string  `json:"los,omitempty"`
}

type dashCorridor struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Color       string  `json:"color,omitempty"`
	TravelTimeS float64 `json:"travel_time_s"`
	FreeFlowS   float64 `json:"free_flow_s"`
	TTI         float64 `json:"tti"`
	SpeedKMH    float64 `json:"speed_kmh"`
	LengthM     float64 `json:"length_m"`
	Source      string  `json:"source"` // live or the last run
}

// dashboard returns compact live or latest data for dashboard widgets.
func (s *Service) dashboard(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		Network      string   `json:"network"`
		Intersection string   `json:"intersection"`
		Corridor     string   `json:"corridor"`
		Parts        []string `json:"parts"` // status, intersections, corridors, timespace
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, x := range p.Parts {
		want[x] = true
	}
	if len(want) == 0 {
		want["status"] = true
	}
	n, err := s.findNetwork(ctx, c, p.Network)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"network": map[string]any{"id": n.ID, "name": n.Name, "device_name": n.DeviceName}}

	// The live run, if any, and the latest completed run.
	var st *live.Status
	var frame *live.Frame
	for _, x := range s.Sessions.Active(c.Tenant, c.Scope) {
		if x.NetworkID == n.ID && (x.State == "running" || x.State == "paused" || x.State == "starting") {
			x := x
			st = &x
			if s.Sessions.Hub != nil {
				frame = s.Sessions.Hub.Latest(x.RunID)
			}
			break
		}
	}
	var last *model.Run
	runs, _ := s.Store.ListRuns(ctx, c.Tenant, c.Scope, n.ID, 30)
	for i := range runs {
		if runs[i].State == model.RunCompleted && runs[i].Summary != nil {
			last = &runs[i]
			break
		}
	}
	version := n.ActiveVersion
	var liveRun *model.Run
	if st != nil {
		if r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, st.RunID); err == nil {
			liveRun = r
			version = r.VersionNumber
		}
	}
	if st != nil {
		out["live"] = st
		out["live_detail"] = frame != nil // headless runs have no live frames
		if liveRun != nil {
			out["live_scenario"] = liveRun.ScenarioName
		}
	}
	var lastRes *kpi.Results
	if last != nil {
		out["last_run"] = map[string]any{"id": last.ID, "scenario": last.ScenarioName, "variant": last.Variant, "ended_at": last.EndedAt, "summary": last.Summary}
		if want["intersections"] || want["corridors"] || want["timespace"] {
			lastRes, _ = s.loadResults(last)
		}
	}
	g := s.geometryOf(n, version)
	edgeIndex := map[string]int{}
	if g != nil {
		for i, e := range g.Edges {
			edgeIndex[e.ID] = i
		}
	}
	links := map[int]live.Link{}
	if frame != nil {
		for _, l := range frame.Links {
			links[l.Edge] = l
		}
	}

	if want["intersections"] {
		v, err := s.Store.GetVersion(ctx, n.ID, version)
		if err != nil {
			return nil, err
		}
		inters, _ := s.Store.ListIntersections(ctx, v.ID)
		key := strings.ToLower(strings.TrimSpace(p.Intersection))
		var list []dashIntersection
		for _, in := range inters {
			if key != "" && in.ID != key && strings.ToLower(in.Name) != key && strings.ToLower(in.DeviceName) != key {
				continue
			}
			d := dashIntersection{ID: in.ID, Name: in.Name, Device: in.DeviceName}
			if frame != nil {
				if sg, ok := frame.Signals[in.TLID]; ok {
					d.Stage, d.ElapsedS, d.Plan, d.Mode, d.CycleS, d.CycleSecond, d.State = sg.Stage, sg.StageElapsed, sg.Plan, sg.Mode, sg.CycleS, sg.CycleSecond, sg.State
					if stg := in.StageByID(sg.Stage); stg != nil {
						d.StageName = stg.Name
					}
				}
			}
			seen := map[string]bool{}
			for _, l := range in.Links {
				if seen[l.FromEdge] || strings.HasPrefix(l.FromEdge, ":") {
					continue
				}
				seen[l.FromEdge] = true
				name := l.FromEdge
				if i, ok := edgeIndex[l.FromEdge]; ok {
					if g.Edges[i].Name != "" {
						name = g.Edges[i].Name
					}
					if ln, ok := links[i]; ok {
						d.QueueVeh += ln.Halting
						d.Approaches = append(d.Approaches, struct {
							Name     string `json:"name"`
							QueueVeh int    `json:"queue_veh"`
						}{name, ln.Halting})
						continue
					}
				}
				d.Approaches = append(d.Approaches, struct {
					Name     string `json:"name"`
					QueueVeh int    `json:"queue_veh"`
				}{name, 0})
			}
			if lastRes != nil {
				if t, ok := lastRes.Totals.Intersections[in.ID]; ok {
					d.DelayS, d.LOS = math.Round(t.DelayS*10)/10, t.LOS
				}
			}
			list = append(list, d)
		}
		if key != "" && len(list) == 0 {
			return nil, errf("not_found", "No intersection matches %q.", p.Intersection)
		}
		out["intersections"] = list
	}

	if want["corridors"] || want["timespace"] {
		key := strings.ToLower(strings.TrimSpace(p.Corridor))
		var list []dashCorridor
		lastTT := map[string]kpi.LinkTotal{}
		if lastRes != nil {
			for _, l := range lastRes.Totals.Links {
				lastTT[l.Edge] = l
			}
		}
		var chosen *model.Corridor
		for i := range n.Corridors {
			cor := &n.Corridors[i]
			if key != "" && cor.ID != key && strings.ToLower(cor.Name) != key {
				continue
			}
			if chosen == nil {
				chosen = cor
			}
			d := dashCorridor{ID: cor.ID, Name: cor.Name, Color: cor.Color, LengthM: cor.LengthM, FreeFlowS: math.Round(cor.FreeFlowS)}
			tt := 0.0
			for _, id := range cor.Edges {
				i, ok := edgeIndex[id]
				if !ok {
					continue
				}
				e := g.Edges[i]
				length := edgeLength(e.Shape)
				vmax := math.Max(e.Speed, 1)
				switch {
				case frame != nil:
					v := vmax
					if l, ok := links[i]; ok && l.Count > 0 {
						v = math.Max(l.Ratio*vmax, 1)
					}
					tt += length / math.Min(v, vmax)
					d.Source = "live"
				case lastTT[id].TravelTimeS > 0:
					tt += lastTT[id].TravelTimeS
					d.Source = "last run"
				default:
					tt += length / vmax
				}
			}
			d.TravelTimeS = math.Round(tt)
			if d.FreeFlowS > 0 {
				d.TTI = math.Round(tt/d.FreeFlowS*100) / 100
			}
			if tt > 0 {
				d.SpeedKMH = math.Round(cor.LengthM/tt*3.6*10) / 10
			}
			list = append(list, d)
		}
		out["corridors"] = list
		if want["timespace"] && chosen != nil && lastRes != nil {
			for _, ct := range lastRes.Corridors {
				if ct.ID != chosen.ID {
					continue
				}
				// Thin the trajectories for a compact chart.
				ts := ct
				if len(ts.Trajectories) > 300 {
					step := float64(len(ts.Trajectories)) / 300
					var thin [][][2]float64
					for f := 0.0; int(f) < len(ct.Trajectories); f += step {
						thin = append(thin, ct.Trajectories[int(f)])
					}
					ts.Trajectories = thin
				}
				out["timespace"] = map[string]any{"run_id": last.ID, "corridor": chosen.Name, "data": ts}
			}
		}
	}
	return out, nil
}

func edgeLength(shape [][2]float64) float64 {
	total := 0.0
	for i := 1; i < len(shape); i++ {
		a, b := shape[i-1], shape[i]
		kx := math.Cos((a[1] + b[1]) / 2 * math.Pi / 180)
		dx, dy := (b[0]-a[0])*kx*111320, (b[1]-a[1])*111320
		total += math.Hypot(dx, dy)
	}
	return total
}
