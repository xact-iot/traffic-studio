package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"

	"traffic-studio/internal/greenwave"
	"traffic-studio/internal/model"
	"traffic-studio/internal/signal"
	"traffic-studio/internal/sumonet"
)

// corridorStops builds green-wave stops for a corridor from each
// intersection's plan: the green windows of the groups serving the through
// movement in each direction, within the cycle.
func corridorStops(net *sumonet.Network, cor model.Corridor, inters []model.Intersection, timing model.TimingDefaults, planID string) ([]greenwave.Stop, []string) {
	var warnings []string
	byID := map[string]*model.Intersection{}
	for i := range inters {
		byID[inters[i].ID] = &inters[i]
	}
	// Distance along the corridor at the end of each edge, and reverse edges.
	endAt := map[string]float64{}
	next := map[string]string{}
	d := 0.0
	for i, id := range cor.Edges {
		if e := net.Edges[id]; e != nil {
			d += e.Length()
		}
		endAt[id] = d
		if i+1 < len(cor.Edges) {
			next[id] = cor.Edges[i+1]
		}
	}
	reverse := func(id string) string {
		e := net.Edges[id]
		if e == nil {
			return ""
		}
		for _, o := range net.NormalEdges() {
			if o.From == e.To && o.To == e.From {
				return o.ID
			}
		}
		return ""
	}
	var stops []greenwave.Stop
	for _, iid := range cor.Intersections {
		in := byID[iid]
		if in == nil {
			continue
		}
		st := greenwave.Stop{ID: in.ID, Name: in.Name}
		// The corridor edge entering this intersection.
		inEdge := ""
		for _, l := range in.Links {
			if _, ok := endAt[l.FromEdge]; ok && (inEdge == "" || endAt[l.FromEdge] < endAt[inEdge]) {
				inEdge = l.FromEdge
			}
		}
		outEdge := ""
		if inEdge == "" && len(cor.Edges) > 0 {
			// The corridor starts here: use the straight movement onto
			// its first road.
			for _, l := range in.Links {
				if l.ToEdge == cor.Edges[0] && (inEdge == "" || l.Dir == "s") {
					inEdge = l.FromEdge
				}
			}
			outEdge = cor.Edges[0]
		} else {
			st.DistM = endAt[inEdge]
			outEdge = next[inEdge]
		}
		if inEdge == "" {
			warnings = append(warnings, in.Name+": the corridor does not pass through it")
			continue
		}
		groupsFor := func(from, to string) map[string]bool {
			g := map[string]bool{}
			for _, sg := range in.SignalGroups {
				for _, li := range sg.Links {
					for _, l := range in.Links {
						if l.Index == li && l.FromEdge == from && (to == "" || l.ToEdge == to) {
							g[sg.ID] = true
						}
					}
				}
			}
			return g
		}
		outGroups := groupsFor(inEdge, outEdge)
		var inGroups map[string]bool
		if outEdge != "" {
			if r1, r2 := reverse(outEdge), reverse(inEdge); r1 != "" {
				inGroups = groupsFor(r1, r2)
			}
		}
		if !in.Controllable || len(in.Plans) == 0 {
			warnings = append(warnings, in.Name+": no virtual controller plan")
			continue
		}
		plan := in.PlanByID(planID)
		if plan == nil {
			plan = &in.Plans[0]
		}
		cp := *in
		cp.Schedule, cp.Plans = nil, []model.Plan{*plan}
		ctrl, err := signal.NewController(&cp, signal.ResolveTiming(timing, in.Timing), nil, 0)
		if err != nil {
			warnings = append(warnings, in.Name+": "+err.Error())
			continue
		}
		st.CycleS, st.OffsetS = ctrl.Status().CycleS, plan.OffsetS
		t := 0.0
		for i, ps := range plan.Stages {
			stage := in.StageByID(ps.Stage)
			a, _ := ctrl.StageIndex(ps.Stage)
			b, _ := ctrl.StageIndex(plan.Stages[(i+1)%len(plan.Stages)].Stage)
			for _, g := range stage.Groups {
				if outGroups[g] {
					st.Out = append(st.Out, [2]float64{t, t + ps.GreenS})
					break
				}
			}
			for _, g := range stage.Groups {
				if inGroups[g] {
					st.In = append(st.In, [2]float64{t, t + ps.GreenS})
					break
				}
			}
			t += ps.GreenS + ctrl.Interstage(a, b)
		}
		stops = append(stops, st)
	}
	return stops, warnings
}

func (s *Service) greenWave(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID  string             `json:"network_id"`
		Version    int                `json:"version"`
		CorridorID string             `json:"corridor_id"`
		SpeedKMH   float64            `json:"speed_kmh"`
		Plan       string             `json:"plan"`
		Offsets    map[string]float64 `json:"offsets"`
		Optimize   bool               `json:"optimize"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, v, err := s.versionFor(ctx, c, p.NetworkID, p.Version)
	if err != nil {
		return nil, err
	}
	var cor *model.Corridor
	for i := range n.Corridors {
		if n.Corridors[i].ID == p.CorridorID {
			cor = &n.Corridors[i]
		}
	}
	if cor == nil {
		return nil, errf("not_found", "No such corridor.")
	}
	if p.SpeedKMH <= 0 || p.SpeedKMH > 130 {
		p.SpeedKMH = 50
	}
	inters, err := s.Store.ListIntersections(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	net, err := sumonet.ReadFile(filepath.Join(s.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number), "network.net.xml"))
	if err != nil {
		return nil, err
	}
	stops, warnings := corridorStops(net, *cor, inters, model.Profiles[n.Region].Timing, p.Plan)
	if len(stops) < 2 {
		return nil, errf("invalid", "The corridor needs at least two signalized intersections with plans. %v", warnings)
	}
	cycle := stops[0].CycleS
	for _, st := range stops[1:] {
		if math.Abs(st.CycleS-cycle) > 0.5 {
			warnings = append(warnings, fmt.Sprintf("Cycles differ (%s %.0f s, %s %.0f s); bandwidth uses %.0f s. Use a common cycle for a stable green wave.", stops[0].Name, cycle, st.Name, st.CycleS, cycle))
			break
		}
	}
	offsets := make([]float64, len(stops))
	for i, st := range stops {
		offsets[i] = st.OffsetS
		if o, ok := p.Offsets[st.ID]; ok {
			offsets[i] = math.Mod(o+10*cycle, cycle)
		}
		stops[i].OffsetS = offsets[i]
	}
	speed := p.SpeedKMH / 3.6
	before := [2]greenwave.Band{greenwave.Bandwidth(stops, offsets, cycle, speed, true), greenwave.Bandwidth(stops, offsets, cycle, speed, false)}
	out := map[string]any{"stops": stops, "cycle_s": cycle, "speed_kmh": p.SpeedKMH, "offsets": offsets, "outbound": before[0], "inbound": before[1], "warnings": warnings, "length_m": cor.LengthM}
	if p.Optimize {
		best := greenwave.Optimize(stops, cycle, speed)
		out["optimized"] = map[string]any{"offsets": best,
			"outbound": greenwave.Bandwidth(stops, best, cycle, speed, true), "inbound": greenwave.Bandwidth(stops, best, cycle, speed, false)}
	}
	return out, nil
}

// applyOffsets writes plan offsets into the draft (UI-15 apply).
func (s *Service) applyOffsets(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID string             `json:"network_id"`
		Plan      string             `json:"plan"`
		Offsets   map[string]float64 `json:"offsets"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID)
	if err != nil {
		return nil, err
	}
	_, inters, err := s.Editor.Draft(ctx, n)
	if err != nil {
		return nil, err
	}
	var edited []model.Intersection
	for _, in := range inters {
		off, ok := p.Offsets[in.ID]
		if !ok || len(in.Plans) == 0 {
			continue
		}
		pl := in.PlanByID(p.Plan)
		if pl == nil {
			pl = &in.Plans[0]
		}
		pl.OffsetS = math.Round(off)
		edited = append(edited, in)
	}
	// All or nothing, so a corridor never ends up half coordinated.
	if _, err := s.Editor.SaveIntersections(ctx, n, edited, model.Profiles[n.Region].Timing); err != nil {
		return nil, editErr(err)
	}
	changed := len(edited)
	s.audit(ctx, c, "apply_offsets", n.ID, "ok", fmt.Sprintf("%d intersections, draft %d", changed, n.DraftVersion))
	return map[string]any{"changed": changed, "draft_version": n.DraftVersion}, nil
}
