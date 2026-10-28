// Package editor edits networks and intersections (spec §5.2, §5.3).
// Edits go into a draft network version; publishing freezes it. Road
// corrections are netconvert patches applied to the imported network, so
// they survive regeneration.
package editor

import (
	"fmt"
	"sort"
	"strings"

	"traffic-studio/internal/model"
	"traffic-studio/internal/signal"
	"traffic-studio/internal/sumonet"
)

// Conflicts derives which signal links conflict from movement geometry
// (INT-04): two movements conflict when their paths through the junction
// cross or they merge into the same lane from different approaches.
// Movements from the same lane never conflict.
func Conflicts(net *sumonet.Network, tlID string, n int) [][]bool {
	links := net.TLLinks(tlID)
	paths := make([][]sumonet.Point, n)
	for i := 0; i < n; i++ {
		c, ok := links[i]
		if !ok {
			continue
		}
		if l := net.Lanes[c.Via]; l != nil && len(l.Shape) >= 2 {
			paths[i] = l.Shape
			continue
		}
		from, to := laneOf(net, c.From, c.FromLane), laneOf(net, c.To, c.ToLane)
		if from != nil && to != nil && len(from.Shape) > 0 && len(to.Shape) > 0 {
			paths[i] = []sumonet.Point{from.Shape[len(from.Shape)-1], to.Shape[0]}
		}
	}
	m := make([][]bool, n)
	for i := range m {
		m[i] = make([]bool, n)
	}
	for i := 0; i < n; i++ {
		ci, ok := links[i]
		if !ok {
			continue
		}
		for j := i + 1; j < n; j++ {
			cj, ok := links[j]
			if !ok {
				continue
			}
			conflict := false
			switch {
			case ci.From == cj.From && ci.FromLane == cj.FromLane:
			case ci.To == cj.To && ci.ToLane == cj.ToLane && ci.From != cj.From:
				conflict = true
			case ci.From == cj.From:
				// Same approach, different lanes: only crossing paths conflict.
				conflict = crosses(paths[i], paths[j])
			default:
				conflict = crosses(paths[i], paths[j])
			}
			m[i][j], m[j][i] = conflict, conflict
		}
	}
	return m
}

func laneOf(net *sumonet.Network, edge string, idx int) *sumonet.Lane {
	e := net.Edges[edge]
	if e == nil || idx < 0 || idx >= len(e.Lanes) {
		return nil
	}
	return e.Lanes[idx]
}

// crosses reports whether two polylines properly intersect (shared end
// points do not count).
func crosses(a, b []sumonet.Point) bool {
	for i := 1; i < len(a); i++ {
		for j := 1; j < len(b); j++ {
			if segCross(a[i-1], a[i], b[j-1], b[j]) {
				return true
			}
		}
	}
	return false
}

func segCross(p1, p2, p3, p4 sumonet.Point) bool {
	d := func(a, b, c sumonet.Point) float64 { return (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X) }
	d1, d2 := d(p3, p4, p1), d(p3, p4, p2)
	d3, d4 := d(p1, p2, p3), d(p1, p2, p4)
	const eps = 1e-6
	return ((d1 > eps && d2 < -eps) || (d1 < -eps && d2 > eps)) && ((d3 > eps && d4 < -eps) || (d3 < -eps && d4 > eps))
}

// rank orders movements for right of way within a stage: pedestrians on
// their crossing, then through movements, then near-side turns, then turns
// across opposing traffic, then U-turns. The lower-ranked of two
// conflicting movements gives way.
func rank(net *sumonet.Network, c sumonet.Connection, lefthand bool) int {
	if e := net.Edges[c.To]; e != nil && e.Function == "crossing" {
		return 5
	}
	near, far := "l", "r"
	if !lefthand {
		near, far = "r", "l"
	}
	switch strings.ToLower(c.Dir) {
	case "s":
		return 4
	case near:
		return 3
	case far:
		return 2
	case "t":
		return 1
	}
	return 3
}

// GreenStates computes each stage's per-link green characters from its
// groups: 'G' for protected movements, 'g' for movements that give way to
// a conflicting movement in the same stage. Two conflicting protected
// movements make the stage invalid.
func GreenStates(net *sumonet.Network, in *model.Intersection, lefthand bool) {
	n := len(in.Links)
	conf := Conflicts(net, in.TLID, n)
	links := net.TLLinks(in.TLID)
	groupOf := map[string][]int{}
	for _, g := range in.SignalGroups {
		groupOf[g.ID] = g.Links
	}
	for si := range in.Stages {
		st := &in.Stages[si]
		state := []byte(strings.Repeat("r", n))
		for _, g := range st.Groups {
			for _, l := range groupOf[g] {
				if l < n {
					state[l] = 'G'
				}
			}
		}
		for i := 0; i < n; i++ {
			if state[i] == 'r' {
				continue
			}
			for j := 0; j < n; j++ {
				if i == j || state[j] == 'r' || !conf[i][j] {
					continue
				}
				ri, rj := rank(net, links[i], lefthand), rank(net, links[j], lefthand)
				switch {
				case ri < rj:
					state[i] = 'g'
				case rj < ri:
					state[j] = 'g'
				case ri < 4:
					// Equal turns (e.g. opposing turns): both give way and
					// SUMO resolves the junction's right of way.
					state[i], state[j] = 'g', 'g'
				}
			}
		}
		st.GreenState = string(state)
	}
}

// StageConflicts lists conflicting protected movements in each stage.
func StageConflicts(net *sumonet.Network, in *model.Intersection) []string {
	n := len(in.Links)
	conf := Conflicts(net, in.TLID, n)
	var out []string
	for _, st := range in.Stages {
		for i := 0; i < n && i < len(st.GreenState); i++ {
			for j := i + 1; j < n && j < len(st.GreenState); j++ {
				if st.GreenState[i] == 'G' && st.GreenState[j] == 'G' && conf[i][j] {
					out = append(out, fmt.Sprintf("Stage %s gives protected green to conflicting movements %s and %s.", st.ID, movement(in, i), movement(in, j)))
				}
			}
		}
	}
	return out
}

func movement(in *model.Intersection, i int) string {
	for _, l := range in.Links {
		if l.Index == i {
			return fmt.Sprintf("%d (%s→%s)", i, l.FromEdge, l.ToEdge)
		}
	}
	return fmt.Sprint(i)
}

var validTypes = map[string]bool{"traffic": true, "filter": true, "indicative": true, "pedestrian": true, "bicycle": true}
var validDetTypes = map[string]bool{"e1": true, "e2": true, "e3": true, "button": true}
var validPurposes = map[string]bool{"stop_line": true, "advance": true, "exit": true, "count": true, "queue": true, "presence": true}

// Validate checks an edited intersection (INT-09) against its network and
// the region minimums. It returns every problem found.
func Validate(net *sumonet.Network, in *model.Intersection, min model.TimingDefaults) []string {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	if strings.TrimSpace(in.Name) == "" || len(in.Name) > 120 {
		add("The intersection needs a name (max 120 characters).")
	}
	if len(in.ExternalRef) > 64 {
		add("The external reference is too long.")
	}
	n := len(in.Links)
	owner := make([]string, n)
	groups := map[string]bool{}
	for _, g := range in.SignalGroups {
		if g.ID == "" || groups[g.ID] {
			add("Signal group IDs must be unique and not empty (%q).", g.ID)
		}
		groups[g.ID] = true
		if !validTypes[g.Type] {
			add("Signal group %s has unknown type %q.", g.ID, g.Type)
		}
		if g.MinGreenS != 0 && g.MinGreenS < min.MinGreenS {
			add("Signal group %s minimum green %.0f s is below the region minimum %.0f s.", g.ID, g.MinGreenS, min.MinGreenS)
		}
		if g.AmberS != 0 && g.AmberS < min.AmberS {
			add("Signal group %s amber %.1f s is below the region amber %.1f s.", g.ID, g.AmberS, min.AmberS)
		}
		if g.ClearanceS != 0 && g.ClearanceS < min.PedClearanceMinS {
			add("Signal group %s pedestrian clearance %.0f s is below the minimum %.0f s.", g.ID, g.ClearanceS, min.PedClearanceMinS)
		}
		for _, l := range g.Links {
			if l < 0 || l >= n {
				add("Signal group %s refers to movement %d, which does not exist.", g.ID, l)
				continue
			}
			if owner[l] != "" {
				add("Movement %s is in groups %s and %s.", movement(in, l), owner[l], g.ID)
			}
			owner[l] = g.ID
		}
	}
	for i := 0; i < n; i++ {
		if owner[i] == "" {
			add("Movement %s belongs to no signal group.", movement(in, i))
		}
	}
	stages := map[string]bool{}
	detectors, detNames := map[string]bool{}, map[string]bool{}
	for _, d := range in.Detectors {
		if d.ID == "" || detectors[d.ID] {
			add("Detector IDs must be unique and not empty (%q).", d.ID)
		}
		detectors[d.ID] = true
		if d.Name != "" && (detNames[d.Name] || len(d.Name) > 64) {
			add("Detector names must be unique and at most 64 characters (%q).", d.Name)
		}
		detNames[d.Name] = true
		if !validDetTypes[d.Type] {
			add("Detector %s has unknown type %q.", d.ID, d.Type)
		}
		if !validPurposes[d.Purpose] {
			add("Detector %s has unknown purpose %q.", d.ID, d.Purpose)
		}
		l := net.Lanes[d.Lane]
		if l == nil {
			add("Detector %s is on lane %s, which does not exist.", d.ID, d.Lane)
			continue
		}
		if d.PosM < 0 || d.PosM > l.Length || d.PosM+d.LengthM > l.Length+0.01 {
			add("Detector %s does not fit on lane %s (%.0f m long).", d.ID, d.Lane, l.Length)
		}
	}
	for _, st := range in.Stages {
		if st.ID == "" || stages[st.ID] {
			add("Stage IDs must be unique and not empty (%q).", st.ID)
		}
		stages[st.ID] = true
		if len(st.Groups) == 0 {
			add("Stage %s has no signal groups.", st.ID)
		}
		for _, g := range st.Groups {
			if !groups[g] {
				add("Stage %s refers to unknown group %s.", st.ID, g)
			}
		}
		if st.MinGreenS != 0 && st.MinGreenS < min.MinGreenS {
			add("Stage %s minimum green %.0f s is below the region minimum %.0f s.", st.ID, st.MinGreenS, min.MinGreenS)
		}
		if st.MaxGreenS != 0 && st.MaxGreenS < maxf(st.MinGreenS, min.MinGreenS) {
			add("Stage %s maximum green is below its minimum green.", st.ID)
		}
		for _, d := range append(append([]string(nil), st.DemandDetectors...), st.ExtensionDetectors...) {
			if !detectors[d] {
				add("Stage %s refers to unknown detector %s.", st.ID, d)
			}
		}
		if st.DemandDependent && len(st.DemandDetectors) == 0 {
			add("Demand-dependent stage %s needs at least one demand detector.", st.ID)
		}
		if st.GapS < 0 || st.GapS > 10 {
			add("Stage %s gap time must be between 0 and 10 s.", st.ID)
		}
	}
	errs = append(errs, StageConflicts(net, in)...)
	for from, tos := range in.Transitions {
		if !stages[from] {
			add("Permitted moves list unknown stage %s.", from)
		}
		for _, to := range tos {
			if !stages[to] {
				add("Permitted moves from %s list unknown stage %s.", from, to)
			}
		}
	}
	for g, tos := range in.Intergreens {
		for h, v := range tos {
			if !groups[g] || !groups[h] {
				add("Intergreen %s→%s refers to an unknown group.", g, h)
			}
			if v < 0 || v > 30 {
				add("Intergreen %s→%s must be between 0 and 30 s.", g, h)
			}
		}
	}
	plans := map[string]bool{}
	for _, p := range in.Plans {
		if p.ID == "" || plans[p.ID] {
			add("Plan IDs must be unique and not empty (%q).", p.ID)
		}
		plans[p.ID] = true
		if len(p.Stages) < 1 {
			add("Plan %s has no stages.", p.ID)
		}
		for i, ps := range p.Stages {
			if !stages[ps.Stage] {
				add("Plan %s refers to unknown stage %s.", p.ID, ps.Stage)
			}
			if ps.GreenS <= 0 || ps.GreenS > 300 {
				add("Plan %s stage %s green must be between 1 and 300 s.", p.ID, ps.Stage)
			}
			next := p.Stages[(i+1)%len(p.Stages)].Stage
			if len(in.Transitions) > 0 && next != ps.Stage && !containsS(in.Transitions[ps.Stage], next) {
				add("Plan %s moves from %s to %s, which is not a permitted move.", p.ID, ps.Stage, next)
			}
		}
		if p.OffsetS < 0 {
			add("Plan %s offset must not be negative.", p.ID)
		}
	}
	if len(in.Plans) == 0 {
		add("The intersection needs at least one plan.")
	}
	for _, e := range in.Schedule {
		if !plans[e.Plan] {
			add("The schedule refers to unknown plan %s.", e.Plan)
		}
		if len(e.Start) != 5 || e.Start[2] != ':' {
			add("Schedule start %q must be HH:MM.", e.Start)
		}
		for _, d := range e.DayTypes {
			switch d {
			case "weekday", "saturday", "sunday", "holiday":
			default:
				add("Schedule day type %q is unknown.", d)
			}
		}
	}
	if len(errs) == 0 {
		if err := signal.Validate(in); err != nil {
			add("%v", err)
		}
	}
	sort.Strings(errs)
	return dedupe(errs)
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func containsS(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func dedupe(v []string) []string {
	out := v[:0]
	for i, s := range v {
		if i == 0 || s != v[i-1] {
			out = append(out, s)
		}
	}
	return out
}
