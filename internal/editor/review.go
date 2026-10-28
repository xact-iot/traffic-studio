package editor

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"traffic-studio/internal/geo"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
)

// ReviewOptions tunes the network review's distance thresholds.
type ReviewOptions struct {
	// NearBoundaryM: signals closer than this to the imported area's
	// boundary are reported (default 100 m).
	NearBoundaryM float64 `json:"near_boundary_m"`
	// ShortApproachM: signal approaches that start at the boundary and are
	// shorter than this are reported as cut (default 60 m).
	ShortApproachM float64 `json:"short_approach_m"`
	// CloseSignalsM: signals closer together than this are reported as
	// candidates for one controller (default 30 m).
	CloseSignalsM float64 `json:"close_signals_m"`
}

func (o *ReviewOptions) defaults() {
	if o.NearBoundaryM <= 0 {
		o.NearBoundaryM = 100
	}
	if o.ShortApproachM <= 0 {
		o.ShortApproachM = 60
	}
	if o.CloseSignalsM <= 0 {
		o.CloseSignalsM = 30
	}
}

// Fix is a change that would resolve a finding, in the form the
// corresponding operation takes: a road patch for patch_network, or
// detectors to add to the finding's intersection.
type Fix struct {
	Patch     *model.NetworkPatch `json:"patch,omitempty"`
	Detectors []model.Detector    `json:"detectors,omitempty"`
	Note      string              `json:"note,omitempty"`
}

// Finding is one result of the network review.
type Finding struct {
	Severity     string  `json:"severity"` // error, warning, info
	Code         string  `json:"code"`
	Message      string  `json:"message"`
	Intersection string  `json:"intersection,omitempty"` // intersection ID
	TLID         string  `json:"tl_id,omitempty"`
	Edge         string  `json:"edge,omitempty"`
	Junction     string  `json:"junction,omitempty"`
	Lon          float64 `json:"lon,omitempty"`
	Lat          float64 `json:"lat,omitempty"`
	DistanceM    float64 `json:"distance_m,omitempty"`
	Fix          *Fix    `json:"fix,omitempty"`
}

// Review checks a network version for likely problems after an import: the
// selected area (signals near the boundary, approaches cut by it, dead ends
// inside it), roads (one-way inconsistencies, lanes without turns) and
// signals (not converted, unverified, missing detectors, intergreens shorter
// than amber plus all-red, timing below the region minimums, invalid
// intersections). Findings that have an obvious fix carry it.
func Review(net *sumonet.Network, n *model.Network, health model.HealthReport, inters []model.Intersection, minimums model.TimingDefaults, opt ReviewOptions) []Finding {
	opt.defaults()
	var out []Finding
	add := func(f Finding) { out = append(out, f) }

	// The area boundary in network coordinates.
	var ring []sumonet.Point
	for _, p := range n.Area.Ring {
		x, y := net.Projection.FromLonLat(p)
		ring = append(ring, sumonet.Point{X: x, Y: y})
	}
	toBoundary := func(p sumonet.Point) float64 {
		if len(ring) < 2 {
			return math.Inf(1)
		}
		d := math.Inf(1)
		for i := 1; i < len(ring); i++ {
			d = math.Min(d, segDist(p, ring[i-1], ring[i]))
		}
		return d
	}
	at := func(ll geo.LonLat) sumonet.Point {
		x, y := net.Projection.FromLonLat(ll)
		return sumonet.Point{X: x, Y: y}
	}
	_, exits := boundary(net)
	into, outOf := map[string][]*sumonet.Edge{}, map[string][]*sumonet.Edge{}
	pair := map[[2]string]*sumonet.Edge{}
	for _, e := range net.NormalEdges() {
		into[e.To] = append(into[e.To], e)
		outOf[e.From] = append(outOf[e.From], e)
		pair[[2]string{e.From, e.To}] = e
	}
	// upstream follows a road back from an approach through junctions with
	// no other way in and returns its length to where it starts: the area
	// boundary (fringe true) or a junction with other incoming roads.
	upstream := func(e *sumonet.Edge) (float64, bool) {
		length, cur := e.Length(), e
		for range 50 {
			var ins, outs []*sumonet.Edge
			for _, x := range into[cur.From] {
				if !(x.From == cur.To && x.To == cur.From) {
					ins = append(ins, x)
				}
			}
			if len(ins) == 0 {
				return length, true
			}
			for _, x := range outOf[cur.From] {
				if !(x.To == ins[0].From && x.From == ins[0].To) {
					outs = append(outs, x)
				}
			}
			if len(ins) > 1 || len(outs) > 1 || net.Junctions[cur.From] == nil || net.Junctions[cur.From].Type == "traffic_light" {
				return length, false
			}
			cur = ins[0]
			length += cur.Length()
		}
		return length, false
	}

	// ---- Signals ----
	for i := range inters {
		in := &inters[i]
		pos := at(geo.LonLat{Lon: in.Lon, Lat: in.Lat})
		base := Finding{Intersection: in.ID, TLID: in.TLID, Lon: in.Lon, Lat: in.Lat}
		if d := toBoundary(pos); d < opt.NearBoundaryM {
			f := base
			f.Severity, f.Code, f.DistanceM = "warning", "signal_near_boundary", math.Round(d)
			f.Message = fmt.Sprintf("%s is %.0f m from the boundary of the imported area, so its approaches beyond the boundary and their queues are missing. Import a larger area if it should be well inside.", in.Name, d)
			add(f)
		}
		seenEdge := map[string]bool{}
		for _, l := range in.Links {
			e := net.Edges[l.FromEdge]
			if e == nil || seenEdge[e.ID] {
				continue
			}
			seenEdge[e.ID] = true
			if l, fringe := upstream(e); fringe && l < opt.ShortApproachM {
				f := base
				f.Severity, f.Code, f.Edge, f.DistanceM = "warning", "approach_cut", e.ID, math.Round(l)
				f.Message = fmt.Sprintf("%s: the %s approach (edge %s) starts at the area boundary only %.0f m before the stop line; longer queues cannot form and upstream detectors do not fit.", in.Name, orUnnamed(e.Name), e.ID, l)
				add(f)
			}
		}
		if !in.Controllable {
			f := base
			f.Severity, f.Code = "error", "signal_not_converted"
			f.Message = fmt.Sprintf("%s: the signal program was not converted (%s), so SUMO runs its original program and the signal cannot be controlled. Define its signal groups, stages and a plan.", in.Name, in.ConversionError)
			add(f)
		}
		if !in.Verified {
			f := base
			f.Severity, f.Code = "info", "unverified"
			f.Message = in.Name + " has not been reviewed against field or agency data."
			add(f)
		}
		// Approach lanes without a stop-line detector.
		covered := map[string]bool{}
		for _, d := range in.Detectors {
			if d.Purpose == "stop_line" {
				covered[d.Lane] = true
			}
		}
		taken := map[string]bool{}
		for _, other := range inters {
			for _, d := range other.Detectors {
				taken[d.Name] = true
			}
		}
		ids := map[string]bool{}
		for _, d := range in.Detectors {
			ids[d.ID] = true
		}
		var missing, tooShort []string
		var dets []model.Detector
		seenLane := map[string]bool{}
		for _, l := range in.Links {
			if seenLane[l.FromLane] || covered[l.FromLane] {
				continue
			}
			seenLane[l.FromLane] = true
			lane := net.Lanes[l.FromLane]
			if lane == nil || !lane.AllowsPassenger() {
				continue
			}
			placed := importer.LaneDetectors(net, in, l.FromLane, taken)
			if len(placed) == 0 {
				tooShort = append(tooShort, importer.ApproachLabel(net, l.FromLane))
			}
			for _, d := range placed {
				if !ids[d.ID] {
					dets = append(dets, d)
				}
			}
			missing = append(missing, importer.ApproachLabel(net, l.FromLane))
		}
		if len(missing) > 0 {
			f := base
			f.Severity, f.Code = "warning", "missing_detectors"
			if len(in.Detectors) == 0 {
				f.Code = "no_detectors"
			}
			f.Message = fmt.Sprintf("%s: %d approach lanes have no stop-line detector (%s).", in.Name, len(missing), strings.Join(missing, ", "))
			if len(tooShort) > 0 {
				f.Message += fmt.Sprintf(" %s: the lane is shorter than 4 m before the stop line (the approach is cut by the boundary or split just upstream), too short for a detector.", strings.Join(tooShort, ", "))
			}
			if len(dets) > 0 {
				f.Fix = &Fix{Detectors: dets, Note: "Stop-line and advance detectors placed as the import does; add them to the intersection."}
			}
			add(f)
		}
		// Intergreens shorter than the losing group's amber plus all-red
		// have no effect: the controller never runs them shorter.
		t := resolved(minimums, in.Timing)
		groups := map[string]model.SignalGroup{}
		for _, g := range in.SignalGroups {
			groups[g.ID] = g
		}
		var short []string
		for _, from := range sortedKeys(in.Intergreens) {
			g, ok := groups[from]
			if !ok {
				continue
			}
			need := endDur(g, t) + t.AllRedMinS
			for _, to := range sortedKeys(in.Intergreens[from]) {
				if v := in.Intergreens[from][to]; v+0.05 < need {
					short = append(short, fmt.Sprintf("%s→%s %.1f s < %.1f s", from, to, v, need))
				}
			}
		}
		if len(short) > 0 {
			f := base
			f.Severity, f.Code = "warning", "intergreen_below_clearance"
			f.Message = fmt.Sprintf("%s: intergreens shorter than amber plus all-red of the ending group (%s). The controller runs amber plus all-red instead; correct the intergreen or the amber and all-red times.", in.Name, strings.Join(short, ", "))
			add(f)
		}
		if in.Timing != nil {
			var low []string
			if in.Timing.AmberS > 0 && in.Timing.AmberS < minimums.AmberS {
				low = append(low, fmt.Sprintf("amber %.1f s < %.1f s", in.Timing.AmberS, minimums.AmberS))
			}
			if in.Timing.MinGreenS > 0 && in.Timing.MinGreenS < minimums.MinGreenS {
				low = append(low, fmt.Sprintf("minimum green %.0f s < %.0f s", in.Timing.MinGreenS, minimums.MinGreenS))
			}
			if in.Timing.AllRedMinS > 0 && in.Timing.AllRedMinS < minimums.AllRedMinS {
				low = append(low, fmt.Sprintf("all-red %.1f s < %.1f s", in.Timing.AllRedMinS, minimums.AllRedMinS))
			}
			if len(low) > 0 {
				f := base
				f.Severity, f.Code = "warning", "timing_below_minimum"
				f.Message = fmt.Sprintf("%s: timing overrides below the region minimums (%s).", in.Name, strings.Join(low, ", "))
				add(f)
			}
		}
		if in.Controllable {
			if p := Validate(net, in, minimums); len(p) > 0 {
				f := base
				f.Severity, f.Code = "error", "invalid_intersection"
				f.Message = in.Name + ": " + strings.Join(p, " ")
				add(f)
			}
		}
	}
	for i := range inters {
		for j := i + 1; j < len(inters); j++ {
			a, b := &inters[i], &inters[j]
			d := geo.Distance(geo.LonLat{Lon: a.Lon, Lat: a.Lat}, geo.LonLat{Lon: b.Lon, Lat: b.Lat})
			if d >= opt.CloseSignalsM {
				continue
			}
			patch := &model.NetworkPatch{}
			for _, jn := range append(append([]string(nil), a.Junctions...), b.Junctions...) {
				patch.Junctions = append(patch.Junctions, model.JunctionPatch{ID: jn, Type: "traffic_light", TLCluster: a.TLID})
			}
			add(Finding{Severity: "info", Code: "signals_close", Intersection: a.ID, TLID: a.TLID, Lon: a.Lon, Lat: a.Lat, DistanceM: math.Round(d),
				Message: fmt.Sprintf("%s and %s are %.0f m apart. If one controller runs both, join them (the fix clusters their junctions into one signal).", a.Name, b.Name, d),
				Fix:     &Fix{Patch: patch, Note: "Joining replaces both signal plans with one regenerated plan that needs review."}})
		}
	}

	// ---- Roads ----
	drivable := func(e *sumonet.Edge) bool { return len(e.Lanes) > 0 && e.Lanes[0].AllowsPassenger() }
	var minorEnds []string
	for _, id := range sortedJunctions(net) {
		j := net.Junctions[id]
		if j.Type != "dead_end" {
			continue
		}
		var road *sumonet.Edge
		for _, e := range into[id] {
			if drivable(e) {
				road = e
			}
		}
		if road == nil {
			continue
		}
		d := toBoundary(sumonet.Point{X: j.X, Y: j.Y})
		if d < opt.NearBoundaryM {
			continue // a road cut by the boundary
		}
		ll := net.LonLat(sumonet.Point{X: j.X, Y: j.Y})
		if !(road.Priority >= 7 || strings.Contains(road.Type, "primary") || strings.Contains(road.Type, "secondary") || strings.Contains(road.Type, "tertiary")) {
			minorEnds = append(minorEnds, road.ID)
			continue
		}
		add(Finding{Severity: "warning", Code: "dead_end_inside", Junction: id, Edge: road.ID, Lon: ll.Lon, Lat: ll.Lat, DistanceM: math.Round(d),
			Message: fmt.Sprintf("%s (edge %s) ends in a dead end %.0f m inside the area. A main road should continue: check for a missing connection in OpenStreetMap.", orUnnamed(road.Name), road.ID, d)})
	}
	if len(minorEnds) > 0 {
		add(Finding{Severity: "info", Code: "dead_end_inside",
			Message: fmt.Sprintf("%d minor roads end in dead ends inside the area (edges %s). Most are cul-de-sacs; check any the agency's records show as through roads.", len(minorEnds), short(minorEnds))})
	}
	// One-way inconsistencies along a named street: a two-way piece of a
	// street that is one-way on both sides (the contra-flow edge is
	// probably wrong), or a one-way piece between two-way pieces.
	twoWay := func(e *sumonet.Edge) bool { return pair[[2]string{e.To, e.From}] != nil }
	sameName := func(list []*sumonet.Edge, name string, skip ...*sumonet.Edge) []*sumonet.Edge {
		var out []*sumonet.Edge
	next:
		for _, e := range list {
			for _, s := range skip {
				if e == s {
					continue next
				}
			}
			if e.Name == name && drivable(e) {
				out = append(out, e)
			}
		}
		return out
	}
	reported := map[string]bool{}
	for _, e := range net.NormalEdges() {
		if e.Name == "" || !drivable(e) || reported[e.ID] {
			continue
		}
		mid := e.CenterShape()
		var ll geo.LonLat
		if len(mid) > 0 {
			ll = net.LonLat(mid[len(mid)/2])
		}
		if r := pair[[2]string{e.To, e.From}]; r != nil && r.Name == e.Name {
			// e and r are a two-way piece; are both neighbours one-way and
			// in e's direction?
			upIn := sameName(into[e.From], e.Name, r)
			downOut := sameName(outOf[e.To], e.Name, r)
			upOut := sameName(outOf[e.From], e.Name, e)
			downIn := sameName(into[e.To], e.Name, e)
			if len(upIn) == 1 && len(downOut) == 1 && len(upOut) == 0 && len(downIn) == 0 && !twoWay(upIn[0]) && !twoWay(downOut[0]) {
				reported[e.ID], reported[r.ID] = true, true
				add(Finding{Severity: "warning", Code: "one_way_suspect", Edge: r.ID, Lon: ll.Lon, Lat: ll.Lat,
					Message: fmt.Sprintf("%s is one-way on both sides of edges %s/%s but two-way between them: edge %s runs against the street's direction. Check the agency's records; if the street is one-way, remove that edge.", e.Name, e.ID, r.ID, r.ID),
					Fix:     &Fix{Patch: &model.NetworkPatch{Edges: []model.EdgePatch{{ID: r.ID, Delete: true}}}, Note: "Removes the contra-flow direction."}})
			}
			continue
		}
		up, down := sameName(into[e.From], e.Name), sameName(outOf[e.To], e.Name)
		if len(up) == 1 && len(down) == 1 && twoWay(up[0]) && twoWay(down[0]) {
			reported[e.ID] = true
			add(Finding{Severity: "warning", Code: "one_way_suspect", Edge: e.ID, Lon: ll.Lon, Lat: ll.Lat,
				Message: fmt.Sprintf("%s is two-way on both sides of edge %s but one-way there. If the street is two-way, correct the oneway tag in OpenStreetMap and refresh the network (a missing direction cannot be added by a road edit).", e.Name, e.ID)})
		}
	}
	// Lanes that lead nowhere.
	hasTurn := map[string]bool{}
	for _, c := range net.Connections {
		if from := net.Edges[c.From]; from != nil && from.Normal() {
			hasTurn[sumonet.LaneID(c.From, c.FromLane)] = true
		}
	}
	for _, e := range net.NormalEdges() {
		if exits[e.ID] || !drivable(e) {
			continue
		}
		if j := net.Junctions[e.To]; j == nil || j.Type == "dead_end" {
			continue
		}
		var dead []string
		for _, l := range e.Lanes {
			if l.AllowsPassenger() && !hasTurn[l.ID] {
				dead = append(dead, fmt.Sprint(l.Index))
			}
		}
		if len(dead) > 0 {
			ll, _, _ := net.LaneEnd(e.Lanes[0].ID)
			add(Finding{Severity: "warning", Code: "lane_without_turns", Edge: e.ID, Junction: e.To, Lon: ll.Lon, Lat: ll.Lat,
				Message: fmt.Sprintf("%s (edge %s): lane %s has no turn at the junction, so vehicles in it cannot continue. Check the lane count and turns.", orUnnamed(e.Name), e.ID, strings.Join(dead, ", "))})
		}
	}
	// The import's health checks not repeated above.
	for _, h := range health.Items {
		switch h.Code {
		case "signal_not_converted", "no_detectors", "signals_unverified":
			continue
		}
		add(Finding{Severity: h.Severity, Code: h.Code, Message: h.Message, Edge: h.Object, Lon: h.Lon, Lat: h.Lat})
	}
	rank := map[string]int{"error": 0, "warning": 1, "info": 2}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Severity] < rank[out[j].Severity] })
	return out
}

// Approach is one approach road of an intersection.
type Approach struct {
	Edge    string         `json:"edge"`
	Street  string         `json:"street"`
	Bound   string         `json:"bound"` // NB, EB, SB, WB: direction of travel
	Heading float64        `json:"heading"`
	Lanes   []ApproachLane `json:"lanes"`
}

// ApproachLane is an approach lane: Index is SUMO's (0 = kerb lane) and
// FromKerb the same counted from 1.
type ApproachLane struct {
	Lane      string   `json:"lane"`
	Index     int      `json:"index"`
	FromKerb  int      `json:"from_kerb"`
	Turns     []string `json:"turns"` // movement directions: s, l, r, t (U-turn), L/R (sharp), ...
	Links     []int    `json:"links"`
	Groups    []string `json:"groups"`
	Detectors []string `json:"detectors"`
}

// Approaches describes an intersection's approaches: their streets,
// directions of travel, lanes, the turns from each lane, the signal groups
// controlling them and their detectors.
func Approaches(net *sumonet.Network, in *model.Intersection) []Approach {
	group := map[int]string{}
	for _, g := range in.SignalGroups {
		for _, l := range g.Links {
			group[l] = g.ID
		}
	}
	byEdge := map[string]*Approach{}
	var order []string
	for _, l := range in.Links {
		a := byEdge[l.FromEdge]
		if a == nil {
			a = &Approach{Edge: l.FromEdge}
			if e := net.Edges[l.FromEdge]; e != nil {
				a.Street = e.Name
				if len(e.Lanes) > 0 {
					_, h, _ := net.LaneEnd(e.Lanes[0].ID)
					a.Heading, a.Bound = math.Round(h), importer.Approach(h)
				}
			}
			byEdge[l.FromEdge] = a
			order = append(order, l.FromEdge)
		}
		var lane *ApproachLane
		for i := range a.Lanes {
			if a.Lanes[i].Lane == l.FromLane {
				lane = &a.Lanes[i]
			}
		}
		if lane == nil {
			idx := 0
			if nl := net.Lanes[l.FromLane]; nl != nil {
				idx = nl.Index
			}
			a.Lanes = append(a.Lanes, ApproachLane{Lane: l.FromLane, Index: idx, FromKerb: idx + 1})
			lane = &a.Lanes[len(a.Lanes)-1]
		}
		if !containsS(lane.Turns, l.Dir) {
			lane.Turns = append(lane.Turns, l.Dir)
		}
		lane.Links = append(lane.Links, l.Index)
		if g := group[l.Index]; g != "" && !containsS(lane.Groups, g) {
			lane.Groups = append(lane.Groups, g)
		}
	}
	out := make([]Approach, 0, len(order))
	for _, id := range order {
		a := byEdge[id]
		for i := range a.Lanes {
			for _, d := range in.Detectors {
				if d.Lane == a.Lanes[i].Lane {
					a.Lanes[i].Detectors = append(a.Lanes[i].Detectors, d.ID)
				}
			}
		}
		sort.Slice(a.Lanes, func(i, j int) bool { return a.Lanes[i].Index < a.Lanes[j].Index })
		out = append(out, *a)
	}
	return out
}

func resolved(defaults model.TimingDefaults, o *model.TimingDefaults) model.TimingDefaults {
	t := defaults
	if o != nil {
		if o.AmberS > 0 {
			t.AmberS = o.AmberS
		}
		if o.AllRedMinS > 0 {
			t.AllRedMinS = o.AllRedMinS
		}
		if o.MinGreenS > 0 {
			t.MinGreenS = o.MinGreenS
		}
	}
	return t
}

// endDur mirrors the controller: a group's own amber or pedestrian
// clearance when set, else the amber.
func endDur(g model.SignalGroup, t model.TimingDefaults) float64 {
	d := t.AmberS
	if g.AmberS > 0 {
		d = g.AmberS
	}
	return math.Max(d, g.ClearanceS)
}

func segDist(p, a, b sumonet.Point) float64 {
	dx, dy := b.X-a.X, b.Y-a.Y
	l2 := dx*dx + dy*dy
	t := 0.0
	if l2 > 0 {
		t = math.Max(0, math.Min(1, ((p.X-a.X)*dx+(p.Y-a.Y)*dy)/l2))
	}
	return math.Hypot(p.X-(a.X+t*dx), p.Y-(a.Y+t*dy))
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedJunctions(net *sumonet.Network) []string {
	return sortedKeys(net.Junctions)
}

func orUnnamed(s string) string {
	if s == "" {
		return "Unnamed road"
	}
	return s
}
