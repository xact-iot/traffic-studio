package trafficmcp

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"traffic-studio/internal/editor"
	"traffic-studio/internal/model"
	"traffic-studio/internal/signal"
)

// ---- Normalised agency signal data ----

// ApproachRef identifies an approach road of an intersection.
type ApproachRef struct {
	Street string `json:"street,omitempty" jsonschema:"street name of the approach, fuzzy matched ('Hout St' = 'Hout Street')"`
	Bound  string `json:"bound,omitempty" jsonschema:"direction of travel on the approach: NB, EB, SB or WB (also northbound, north, ...). Traffic approaching from the north is SB"`
	From   string `json:"from,omitempty" jsonschema:"alternative to bound: the side the approach comes from: north, east, south or west (from north = SB)"`
	Edge   string `json:"edge,omitempty" jsonschema:"Traffic Studio edge ID of the approach, when known (from get_intersection's approaches); overrides street and bound"`
}

func (a ApproachRef) String() string {
	parts := []string{}
	for _, p := range []string{a.Street, a.Bound} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if a.From != "" {
		parts = append(parts, "from "+a.From)
	}
	if a.Edge != "" {
		parts = append(parts, "edge "+a.Edge)
	}
	return strings.Join(parts, " ")
}

// MovementRef selects movements: turns from (some lanes of) an approach.
type MovementRef struct {
	Approach      ApproachRef `json:"approach" jsonschema:"the approach the movements leave from"`
	Turns         []string    `json:"turns,omitempty" jsonschema:"left, through, right or u_turn; empty = every turn from the approach"`
	LanesFromKerb []int       `json:"lanes_from_kerb,omitempty" jsonschema:"only these lanes, numbered from the kerb (1 = kerb lane); empty = all lanes"`
}

// AgencyGroup is a signal group (agencies also say phase or signal head
// group) as the agency allocates it.
type AgencyGroup struct {
	ID         string        `json:"id" jsonschema:"the agency's signal group ID, for example A or SG1; becomes the group's ID"`
	Name       string        `json:"name,omitempty" jsonschema:"display name, for example 'Adderley St NB'"`
	Type       string        `json:"type,omitempty" jsonschema:"traffic, filter, indicative, pedestrian or bicycle; default: the existing group's type, else traffic"`
	Existing   string        `json:"existing,omitempty" jsonschema:"ID of the current Traffic Studio group with the same movements: the group is renamed, keeping its movements"`
	Movements  []MovementRef `json:"movements,omitempty" jsonschema:"the movements the group controls; added to those of existing"`
	Links      []int         `json:"links,omitempty" jsonschema:"movement (link) indices from get_intersection, an alternative to movements"`
	MinGreenS  *float64      `json:"min_green_s,omitempty" jsonschema:"minimum green in seconds; 0 = the scenario default"`
	AmberS     *float64      `json:"amber_s,omitempty" jsonschema:"the group's amber in seconds; 0 = the intersection or scenario amber"`
	ClearanceS *float64      `json:"clearance_s,omitempty" jsonschema:"pedestrian clearance (flashing don't walk) in seconds, for pedestrian groups"`
}

// AgencyStage is a stage as the agency allocates it.
type AgencyStage struct {
	ID              string   `json:"id" jsonschema:"the agency's stage ID, for example 1 or A; becomes the stage's ID (plans refer to it)"`
	Name            string   `json:"name,omitempty" jsonschema:"display name"`
	Existing        string   `json:"existing,omitempty" jsonschema:"ID of the current stage this one replaces: plans, permitted moves and demand detectors move to the new ID; its groups are kept unless groups is given"`
	Groups          []string `json:"groups,omitempty" jsonschema:"signal group IDs (or names) green in the stage"`
	MinGreenS       *float64 `json:"min_green_s,omitempty" jsonschema:"stage minimum green in seconds"`
	MaxGreenS       *float64 `json:"max_green_s,omitempty" jsonschema:"stage maximum green in seconds (for actuated control)"`
	DemandDependent *bool    `json:"demand_dependent,omitempty" jsonschema:"the stage runs only when called by its demand detectors"`
}

// AgencyIntergreen is a minimum time from the end of one group's green to
// the start of a conflicting group's green.
type AgencyIntergreen struct {
	From    string  `json:"from" jsonschema:"signal group losing green (ID or name)"`
	To      string  `json:"to" jsonschema:"signal group gaining green (ID or name)"`
	Seconds float64 `json:"seconds" jsonschema:"intergreen in seconds, end of green to start of green (amber plus all-red at least)"`
}

// AgencyTiming are intersection-wide timing values; omitted ones keep
// their current value.
type AgencyTiming struct {
	AmberS        *float64 `json:"amber_s,omitempty" jsonschema:"amber (yellow) in seconds"`
	AllRedS       *float64 `json:"all_red_s,omitempty" jsonschema:"minimum all-red in seconds"`
	RedAmberS     *float64 `json:"red_amber_s,omitempty" jsonschema:"red-amber in seconds, 0 where not used"`
	MinGreenS     *float64 `json:"min_green_s,omitempty" jsonschema:"default minimum green in seconds"`
	PedWalkS      *float64 `json:"ped_walk_s,omitempty" jsonschema:"pedestrian walk (green man) minimum in seconds"`
	PedClearanceS *float64 `json:"ped_clearance_s,omitempty" jsonschema:"pedestrian clearance minimum in seconds"`
}

// AgencyPlanStage is one stage of a timing plan, with either its green or
// its split.
type AgencyPlanStage struct {
	Stage  string   `json:"stage" jsonschema:"stage ID (or name)"`
	GreenS *float64 `json:"green_s,omitempty" jsonschema:"green time in seconds"`
	SplitS *float64 `json:"split_s,omitempty" jsonschema:"split in seconds: the stage's green plus the interstage that follows it; converted to a green with the intersection's interstage times. Give green_s or split_s"`
}

// AgencyPlan is a fixed-time timing plan.
type AgencyPlan struct {
	Intersection    string            `json:"intersection,omitempty" jsonschema:"the intersection (agency ID, Traffic Studio ID, TL ID or name); not needed inside update_signal_settings"`
	ID              string            `json:"id" jsonschema:"the agency's plan ID, for example P1 or AM; the schedule refers to it"`
	Name            string            `json:"name,omitempty" jsonschema:"display name, for example 'AM peak'"`
	CycleS          *float64          `json:"cycle_s,omitempty" jsonschema:"the agency's cycle time in seconds, checked against greens plus interstages"`
	OffsetS         float64           `json:"offset_s" jsonschema:"offset in seconds"`
	OffsetReference string            `json:"offset_reference,omitempty" jsonschema:"what the offset refers to: stage_start (default: start of the first listed stage's green, Traffic Studio's convention) or stage_end (end of that green)"`
	Stages          []AgencyPlanStage `json:"stages" jsonschema:"the stage sequence with greens or splits"`
}

// AgencyScheduleEntry selects a plan from a time of day.
type AgencyScheduleEntry struct {
	Intersection string   `json:"intersection,omitempty" jsonschema:"the intersection; omit to apply the entry to every intersection with a plan of this ID in the same call"`
	DayTypes     []string `json:"day_types" jsonschema:"weekday, saturday, sunday and/or holiday"`
	Start        string   `json:"start" jsonschema:"start time HH:MM (24 h, local time); the plan runs until the next entry"`
	Plan         string   `json:"plan" jsonschema:"plan ID"`
}

// AgencySignalSetup is an intersection's signal configuration from the
// agency. Omitted parts are kept.
type AgencySignalSetup struct {
	Intersection       string                `json:"intersection" jsonschema:"the intersection: agency ID (external reference), Traffic Studio ID, TL ID or name"`
	SignalGroups       []AgencyGroup         `json:"signal_groups,omitempty" jsonschema:"the complete list of signal groups; every movement must belong to one. Omit to keep the current groups"`
	Stages             []AgencyStage         `json:"stages,omitempty" jsonschema:"the complete list of stages. Omit to keep the current stages"`
	Intergreens        []AgencyIntergreen    `json:"intergreens,omitempty" jsonschema:"intergreens to set"`
	ReplaceIntergreens bool                  `json:"replace_intergreens,omitempty" jsonschema:"drop intergreens not listed (default: keep them)"`
	Timing             *AgencyTiming         `json:"timing,omitempty" jsonschema:"intersection-wide amber, all-red, minimum green and pedestrian times"`
	Plans              []AgencyPlan          `json:"plans,omitempty" jsonschema:"timing plans; when given they replace the current plans"`
	Schedule           []AgencyScheduleEntry `json:"schedule,omitempty" jsonschema:"plan schedule; when given it replaces the current schedule"`

	keepOtherPlans bool // import_timing_plans: keep current plans not imported
}

// ---- Building edits ----

var turnDirs = map[string][]string{
	"left": {"l", "L"}, "through": {"s"}, "straight": {"s"}, "right": {"r", "R"}, "u_turn": {"t"}, "uturn": {"t"},
}

var boundHeading = map[string]float64{"NB": 0, "EB": 90, "SB": 180, "WB": 270}

func normBound(ref ApproachRef) (string, error) {
	b := strings.ToUpper(strings.TrimSpace(ref.Bound))
	switch b {
	case "":
	case "N", "NB", "NORTH", "NORTHBOUND":
		return "NB", nil
	case "E", "EB", "EAST", "EASTBOUND":
		return "EB", nil
	case "S", "SB", "SOUTH", "SOUTHBOUND":
		return "SB", nil
	case "W", "WB", "WEST", "WESTBOUND":
		return "WB", nil
	default:
		return "", fmt.Errorf("bound %q must be NB, EB, SB or WB", ref.Bound)
	}
	switch strings.ToLower(strings.TrimSpace(ref.From)) {
	case "":
		return "", nil
	case "north", "n":
		return "SB", nil
	case "east", "e":
		return "WB", nil
	case "south", "s":
		return "NB", nil
	case "west", "w":
		return "EB", nil
	}
	return "", fmt.Errorf("from %q must be north, east, south or west", ref.From)
}

func approachLabel(a editor.Approach) string {
	return fmt.Sprintf("%s %s (edge %s)", orUnnamed(a.Street), a.Bound, a.Edge)
}

func orUnnamed(s string) string {
	if s == "" {
		return "unnamed road"
	}
	return s
}

// resolveApproach finds the approach a reference describes: by edge, else
// by street and direction of travel (the nearest heading within 67.5° when
// no approach has exactly that compass direction).
func resolveApproach(ref ApproachRef, aps []editor.Approach) (*editor.Approach, error) {
	available := func() string {
		var list []string
		for _, a := range aps {
			list = append(list, approachLabel(a))
		}
		return strings.Join(list, "; ")
	}
	if ref.Edge != "" {
		for i := range aps {
			if aps[i].Edge == ref.Edge {
				return &aps[i], nil
			}
		}
		return nil, fmt.Errorf("edge %s is not an approach of this intersection (approaches: %s)", ref.Edge, available())
	}
	bound, err := normBound(ref)
	if err != nil {
		return nil, err
	}
	var cands []*editor.Approach
	for i := range aps {
		if ref.Street == "" || sameStreet(ref.Street, aps[i].Street) >= 0.85 {
			cands = append(cands, &aps[i])
		}
	}
	if bound != "" {
		var exact []*editor.Approach
		for _, a := range cands {
			if a.Bound == bound {
				exact = append(exact, a)
			}
		}
		if len(exact) == 0 {
			var best *editor.Approach
			bestD := 67.5
			for _, a := range cands {
				d := math.Abs(math.Mod(a.Heading-boundHeading[bound]+540, 360) - 180)
				if d <= bestD {
					best, bestD = a, d
				}
			}
			if best != nil {
				exact = append(exact, best)
			}
		}
		cands = exact
	}
	switch len(cands) {
	case 0:
		return nil, fmt.Errorf("no approach matches %s (approaches: %s)", ref, available())
	case 1:
		return cands[0], nil
	}
	var list []string
	for _, a := range cands {
		list = append(list, approachLabel(*a))
	}
	return nil, fmt.Errorf("%q matches several approaches: %s; give bound or edge", ref.String(), strings.Join(list, "; "))
}

func dirNames(dirs []string) []string {
	names := map[string]string{"l": "left", "L": "left", "s": "through", "r": "right", "R": "right", "t": "u_turn"}
	var out []string
	for _, d := range dirs {
		if n := names[d]; n != "" {
			out = append(out, n)
		} else {
			out = append(out, d)
		}
	}
	return out
}

// Built is an intersection edit built from agency data.
type Built struct {
	Edit     model.Intersection
	Warnings []string
}

// buildSetup applies an agency signal setup to an intersection whose
// approaches are aps. Movements, plans, permitted moves and intergreens
// follow groups and stages renamed through "existing".
func buildSetup(in model.Intersection, aps []editor.Approach, s AgencySignalSetup, defaults model.TimingDefaults) (*Built, error) {
	out := in
	var warn []string
	dirOf := map[int]string{}
	for _, l := range in.Links {
		dirOf[l.Index] = l.Dir
	}
	groupMap := map[string]string{} // old group ID -> new
	for _, g := range in.SignalGroups {
		groupMap[g.ID] = g.ID
	}
	if len(s.SignalGroups) > 0 {
		groupMap = map[string]string{}
		old := map[string]model.SignalGroup{}
		for _, g := range in.SignalGroups {
			old[g.ID] = g
		}
		owner := map[int]string{}
		var groups []model.SignalGroup
		seen := map[string]bool{}
		for _, ag := range s.SignalGroups {
			id := strings.TrimSpace(ag.ID)
			if id == "" {
				id = ag.Existing
			}
			if id == "" {
				return nil, fmt.Errorf("a signal group has no id")
			}
			if seen[id] {
				return nil, fmt.Errorf("signal group %s is listed twice", id)
			}
			seen[id] = true
			g := model.SignalGroup{ID: id, Name: ag.Name, Type: ag.Type}
			if ag.Existing != "" {
				o, ok := old[ag.Existing]
				if !ok {
					return nil, fmt.Errorf("group %s: there is no current group %s (current groups: %s)", id, ag.Existing, groupList(in.SignalGroups))
				}
				if _, dup := groupMap[ag.Existing]; dup {
					return nil, fmt.Errorf("current group %s is the existing group of two agency groups", ag.Existing)
				}
				groupMap[ag.Existing] = id
				g.Links = append(g.Links, o.Links...)
				g.MinGreenS, g.AmberS, g.ClearanceS = o.MinGreenS, o.AmberS, o.ClearanceS
				if g.Name == "" {
					g.Name = o.Name
				}
				if g.Type == "" {
					g.Type = o.Type
				}
			}
			for _, m := range ag.Movements {
				links, err := selectMovement(m, aps, dirOf)
				if err != nil {
					return nil, fmt.Errorf("group %s: %v", id, err)
				}
				g.Links = append(g.Links, links...)
			}
			g.Links = append(g.Links, ag.Links...)
			g.Links = uniqueInts(g.Links)
			if len(g.Links) == 0 {
				return nil, fmt.Errorf("group %s controls no movements: give existing, movements or links", id)
			}
			for _, l := range g.Links {
				if o, taken := owner[l]; taken {
					return nil, fmt.Errorf("movement %s is in groups %s and %s", movementLabel(in, aps, l), o, id)
				}
				owner[l] = id
			}
			if g.Name == "" {
				g.Name = "Group " + id
			}
			if g.Type == "" {
				g.Type = "traffic"
			}
			setF(&g.MinGreenS, ag.MinGreenS)
			setF(&g.AmberS, ag.AmberS)
			setF(&g.ClearanceS, ag.ClearanceS)
			groups = append(groups, g)
		}
		var free []string
		for _, l := range in.Links {
			if owner[l.Index] == "" {
				free = append(free, movementLabel(in, aps, l.Index))
			}
		}
		if len(free) > 0 {
			return nil, fmt.Errorf("movements not in any agency group: %s. Every movement needs a group (check the agency allocation, or that the network's turns are right)", strings.Join(free, "; "))
		}
		out.SignalGroups = groups
	} else {
		out.SignalGroups = append([]model.SignalGroup(nil), in.SignalGroups...)
	}
	groupRef := func(ref string) (string, error) {
		for _, g := range out.SignalGroups {
			if g.ID == ref {
				return g.ID, nil
			}
		}
		if id, ok := groupMap[ref]; ok && id != "" {
			return id, nil
		}
		for _, g := range out.SignalGroups {
			if strings.EqualFold(g.Name, ref) {
				return g.ID, nil
			}
		}
		return "", fmt.Errorf("unknown signal group %q (groups: %s)", ref, groupList(out.SignalGroups))
	}
	// Stages.
	stageMap := map[string]string{}
	for _, st := range in.Stages {
		stageMap[st.ID] = st.ID
	}
	if len(s.Stages) > 0 {
		stageMap = map[string]string{}
		old := map[string]model.Stage{}
		for _, st := range in.Stages {
			old[st.ID] = st
		}
		seen := map[string]bool{}
		var stages []model.Stage
		for _, as := range s.Stages {
			id := strings.TrimSpace(as.ID)
			if id == "" {
				id = as.Existing
			}
			if id == "" || seen[id] {
				return nil, fmt.Errorf("stage IDs must be given and unique (%q)", id)
			}
			seen[id] = true
			st := model.Stage{ID: id, Name: as.Name}
			if as.Existing != "" {
				o, ok := old[as.Existing]
				if !ok {
					return nil, fmt.Errorf("stage %s: there is no current stage %s (current stages: %s)", id, as.Existing, stageList(in.Stages))
				}
				if _, dup := stageMap[as.Existing]; dup {
					return nil, fmt.Errorf("current stage %s is the existing stage of two agency stages", as.Existing)
				}
				stageMap[as.Existing] = id
				st = o
				st.ID = id
				if as.Name != "" {
					st.Name = as.Name
				}
				var gs []string
				for _, g := range o.Groups {
					if ng := groupMap[g]; ng != "" {
						gs = append(gs, ng)
					}
				}
				st.Groups = gs
			}
			if len(as.Groups) > 0 {
				st.Groups = nil
				for _, ref := range as.Groups {
					g, err := groupRef(ref)
					if err != nil {
						return nil, fmt.Errorf("stage %s: %v", id, err)
					}
					st.Groups = append(st.Groups, g)
				}
			}
			if len(st.Groups) == 0 {
				return nil, fmt.Errorf("stage %s has no signal groups: give groups (or existing)", id)
			}
			if st.Name == "" {
				st.Name = "Stage " + id
			}
			setF(&st.MinGreenS, as.MinGreenS)
			setF(&st.MaxGreenS, as.MaxGreenS)
			if as.DemandDependent != nil {
				st.DemandDependent = *as.DemandDependent
			}
			st.GreenState = ""
			stages = append(stages, st)
		}
		out.Stages = stages
	} else {
		out.Stages = nil
		for _, st := range in.Stages {
			st := st
			var gs []string
			for _, g := range st.Groups {
				if ng := groupMap[g]; ng != "" {
					gs = append(gs, ng)
				}
			}
			st.Groups = gs
			out.Stages = append(out.Stages, st)
		}
	}
	// Intergreens and permitted moves follow renamed groups and stages.
	ig := map[string]map[string]float64{}
	if !s.ReplaceIntergreens {
		for from, tos := range in.Intergreens {
			for to, v := range tos {
				f, t := groupMap[from], groupMap[to]
				if f == "" || t == "" {
					continue
				}
				if ig[f] == nil {
					ig[f] = map[string]float64{}
				}
				ig[f][t] = v
			}
		}
	}
	timing := resolvedTiming(defaults, in.Timing, s.Timing)
	for _, x := range s.Intergreens {
		f, err := groupRef(x.From)
		if err != nil {
			return nil, fmt.Errorf("intergreen: %v", err)
		}
		t, err := groupRef(x.To)
		if err != nil {
			return nil, fmt.Errorf("intergreen: %v", err)
		}
		if ig[f] == nil {
			ig[f] = map[string]float64{}
		}
		ig[f][t] = x.Seconds
		var g model.SignalGroup
		for _, gg := range out.SignalGroups {
			if gg.ID == f {
				g = gg
			}
		}
		need := math.Max(timingOr(g.AmberS, timing.AmberS), g.ClearanceS) + timing.AllRedMinS
		if x.Seconds+0.05 < need {
			warn = append(warn, fmt.Sprintf("intergreen %s→%s %.1f s is shorter than %s's amber plus all-red (%.1f s), so it has no effect: check the agency's amber and all-red", f, t, x.Seconds, f, need))
		}
	}
	out.Intergreens = ig
	if len(ig) == 0 {
		out.Intergreens = nil
	}
	if len(in.Transitions) > 0 {
		tr := map[string][]string{}
		for from, tos := range in.Transitions {
			f := stageMap[from]
			if f == "" {
				continue
			}
			for _, to := range tos {
				if t := stageMap[to]; t != "" {
					tr[f] = append(tr[f], t)
				}
			}
		}
		out.Transitions = tr
		if len(tr) == 0 {
			out.Transitions = nil
		}
	}
	if s.Timing != nil {
		t := model.TimingDefaults{}
		if in.Timing != nil {
			t = *in.Timing
		}
		setF(&t.AmberS, s.Timing.AmberS)
		setF(&t.AllRedMinS, s.Timing.AllRedS)
		setF(&t.RedAmberS, s.Timing.RedAmberS)
		setF(&t.MinGreenS, s.Timing.MinGreenS)
		setF(&t.PedWalkMinS, s.Timing.PedWalkS)
		setF(&t.PedClearanceMinS, s.Timing.PedClearanceS)
		out.Timing = &t
	}
	// Plans and schedule: current plans follow renamed stages unless the
	// agency's plans replace them.
	out.Plans = nil
	for _, p := range in.Plans {
		p := p
		p.Stages = nil
		for _, ps := range in.PlanByID(p.ID).Stages {
			if ns := stageMap[ps.Stage]; ns != "" {
				ps.Stage = ns
			}
			p.Stages = append(p.Stages, ps)
		}
		out.Plans = append(out.Plans, p)
	}
	if len(s.Plans) == 0 && len(s.Stages) > 0 {
		// Plans using stages the agency's list dropped would be rejected:
		// replace them with a provisional plan until the agency's plans are
		// imported.
		var kept []model.Plan
		for _, p := range out.Plans {
			ok := true
			for _, ps := range p.Stages {
				ok = ok && out.StageByID(ps.Stage) != nil
			}
			if ok {
				kept = append(kept, p)
			}
		}
		if len(kept) == 0 {
			p := model.Plan{ID: "P1", Name: "Provisional (import the agency's plans)", Source: "user"}
			t := resolvedTiming(defaults, out.Timing, nil)
			for _, st := range out.Stages {
				p.Stages = append(p.Stages, model.PlanStage{Stage: st.ID, GreenS: math.Max(10, math.Max(st.MinGreenS, t.MinGreenS))})
			}
			kept = []model.Plan{p}
			warn = append(warn, "the current plans used replaced stages, so a provisional plan P1 runs each stage for its minimum green (at least 10 s); import the agency's plans with import_timing_plans")
		}
		out.Plans = kept
	}
	if len(s.Plans) > 0 {
		var plans []model.Plan
		for _, ap := range s.Plans {
			p, w, err := buildPlan(&out, ap, defaults)
			if err != nil {
				return nil, err
			}
			warn = append(warn, w...)
			plans = append(plans, p)
		}
		if s.keepOtherPlans {
			for _, p := range out.Plans {
				dup := false
				for _, q := range plans {
					dup = dup || q.ID == p.ID
				}
				if !dup {
					plans = append(plans, p)
				}
			}
		}
		out.Plans = plans
	}
	plans := map[string]bool{}
	for _, p := range out.Plans {
		plans[p.ID] = true
	}
	var sched []model.ScheduleEntry
	for _, e := range out.Schedule {
		if plans[e.Plan] {
			sched = append(sched, e)
		}
	}
	if len(sched) < len(out.Schedule) && len(s.Schedule) == 0 && len(out.Plans) > 0 {
		sched = []model.ScheduleEntry{{DayTypes: []string{"weekday", "saturday", "sunday", "holiday"}, Start: "00:00", Plan: out.Plans[0].ID}}
		warn = append(warn, fmt.Sprintf("the current schedule used replaced plans; plan %s now runs all day until a schedule is imported", out.Plans[0].ID))
	}
	out.Schedule = sched
	if len(s.Schedule) > 0 {
		out.Schedule = nil
		for _, e := range s.Schedule {
			out.Schedule = append(out.Schedule, model.ScheduleEntry{DayTypes: e.DayTypes, Start: e.Start, Plan: e.Plan})
		}
		sort.SliceStable(out.Schedule, func(i, j int) bool { return out.Schedule[i].Start < out.Schedule[j].Start })
	}
	return &Built{Edit: out, Warnings: warn}, nil
}

// selectMovement is selectLinks with link directions from the
// intersection.
func selectMovement(m MovementRef, aps []editor.Approach, dirOf map[int]string) ([]int, error) {
	a, err := resolveApproach(m.Approach, aps)
	if err != nil {
		return nil, err
	}
	dirs := map[string]bool{}
	for _, t := range m.Turns {
		key := strings.ToLower(strings.TrimSpace(t))
		if key == "all" {
			dirs = map[string]bool{}
			break
		}
		ds, ok := turnDirs[key]
		if !ok {
			return nil, fmt.Errorf("turn %q must be left, through, right or u_turn", t)
		}
		for _, d := range ds {
			dirs[d] = true
		}
	}
	lanes := map[int]bool{}
	for _, l := range m.LanesFromKerb {
		lanes[l] = true
	}
	var out []int
	for _, l := range a.Lanes {
		if len(lanes) > 0 && !lanes[l.FromKerb] {
			continue
		}
		for _, link := range l.Links {
			if len(dirs) == 0 || dirs[dirOf[link]] {
				out = append(out, link)
			}
		}
	}
	if len(out) == 0 {
		var have []string
		for _, l := range a.Lanes {
			have = append(have, fmt.Sprintf("lane %d: %s", l.FromKerb, strings.Join(dirNames(l.Turns), "+")))
		}
		return nil, fmt.Errorf("no movement on %s matches turns %v, lanes %v (it has %s)", approachLabel(*a), m.Turns, m.LanesFromKerb, strings.Join(have, ", "))
	}
	return out, nil
}

func movementLabel(in model.Intersection, aps []editor.Approach, link int) string {
	for _, a := range aps {
		for _, l := range a.Lanes {
			for _, x := range l.Links {
				if x != link {
					continue
				}
				dir := ""
				for _, il := range in.Links {
					if il.Index == link {
						dir = strings.Join(dirNames([]string{il.Dir}), "")
					}
				}
				return fmt.Sprintf("%d (%s %s lane %d %s)", link, orUnnamed(a.Street), a.Bound, l.FromKerb, dir)
			}
		}
	}
	return fmt.Sprint(link)
}

// buildPlan converts an agency plan, turning splits into greens with the
// intersection's interstage times and checking the agency's cycle.
func buildPlan(in *model.Intersection, ap AgencyPlan, defaults model.TimingDefaults) (model.Plan, []string, error) {
	var warn []string
	p := model.Plan{ID: strings.TrimSpace(ap.ID), Name: ap.Name, Source: "agency"}
	if p.ID == "" {
		return p, nil, fmt.Errorf("a plan has no id")
	}
	if p.Name == "" {
		p.Name = "Plan " + p.ID
	}
	if len(ap.Stages) == 0 {
		return p, nil, fmt.Errorf("plan %s has no stages", p.ID)
	}
	stageRef := func(ref string) (string, error) {
		for _, st := range in.Stages {
			if st.ID == ref {
				return st.ID, nil
			}
		}
		for _, st := range in.Stages {
			if strings.EqualFold(st.Name, ref) {
				return st.ID, nil
			}
		}
		return "", fmt.Errorf("plan %s: unknown stage %q (stages: %s)", p.ID, ref, stageList(in.Stages))
	}
	for _, s := range ap.Stages {
		id, err := stageRef(s.Stage)
		if err != nil {
			return p, nil, err
		}
		p.Stages = append(p.Stages, model.PlanStage{Stage: id})
	}
	inter, err := interstages(in, p, defaults)
	needInter := false
	for _, s := range ap.Stages {
		needInter = needInter || s.SplitS != nil
	}
	if err != nil && (needInter || ap.CycleS != nil) {
		return p, nil, fmt.Errorf("plan %s: interstage times cannot be worked out until the intersection's groups and stages are valid: %v", p.ID, err)
	}
	cycle := 0.0
	for i, s := range ap.Stages {
		switch {
		case s.GreenS != nil && s.SplitS != nil:
			return p, nil, fmt.Errorf("plan %s stage %s: give green_s or split_s, not both", p.ID, s.Stage)
		case s.GreenS != nil:
			p.Stages[i].GreenS = *s.GreenS
		case s.SplitS != nil:
			p.Stages[i].GreenS = math.Round((*s.SplitS-inter[i])*10) / 10
			if p.Stages[i].GreenS <= 0 {
				return p, nil, fmt.Errorf("plan %s stage %s: split %.0f s is not longer than the %.0f s interstage after it", p.ID, s.Stage, *s.SplitS, inter[i])
			}
		default:
			return p, nil, fmt.Errorf("plan %s stage %s: give green_s or split_s", p.ID, s.Stage)
		}
		cycle += p.Stages[i].GreenS
		if inter != nil {
			cycle += inter[i]
		}
	}
	if ap.CycleS != nil && math.Abs(cycle-*ap.CycleS) > 0.5 {
		warn = append(warn, fmt.Sprintf("plan %s: the agency cycle is %.0f s, but its greens plus Traffic Studio's interstages give %.0f s; check the amber, all-red and intergreens (or the greens)", p.ID, *ap.CycleS, cycle))
	}
	if cycle == 0 {
		cycle = 1
	}
	if ap.CycleS != nil {
		cycle = *ap.CycleS
	}
	off := ap.OffsetS
	switch ap.OffsetReference {
	case "", "stage_start":
	case "stage_end":
		off -= p.Stages[0].GreenS
	default:
		return p, nil, fmt.Errorf("plan %s: offset_reference must be stage_start or stage_end", p.ID)
	}
	off = math.Mod(off, cycle)
	if off < 0 {
		off += cycle
	}
	p.OffsetS = math.Round(off*10) / 10
	// Greens below a minimum green are lengthened when the plan runs.
	t := resolvedTiming(defaults, in.Timing, nil)
	for _, ps := range p.Stages {
		minG := t.MinGreenS
		if st := in.StageByID(ps.Stage); st != nil {
			if st.MinGreenS > 0 {
				minG = st.MinGreenS
			}
			for _, gid := range st.Groups {
				for _, g := range in.SignalGroups {
					if g.ID == gid && g.MinGreenS > minG {
						minG = g.MinGreenS
					}
				}
			}
		}
		if ps.GreenS < minG {
			warn = append(warn, fmt.Sprintf("plan %s stage %s: green %.0f s is below its minimum green %.0f s and runs as %.0f s", p.ID, ps.Stage, ps.GreenS, minG, minG))
		}
	}
	return p, warn, nil
}

// interstages returns the interstage time after each stage of a plan,
// computed by the signal controller from the intersection's groups,
// intergreens and timing.
func interstages(in *model.Intersection, p model.Plan, defaults model.TimingDefaults) ([]float64, error) {
	cp := *in
	cp.Controllable = true
	cp.Stages = append([]model.Stage(nil), in.Stages...)
	for i := range cp.Stages {
		if len(cp.Stages[i].GreenState) != len(in.Links) {
			cp.Stages[i].GreenState = strings.Repeat("r", len(in.Links))
		}
	}
	tmp := p
	tmp.Stages = append([]model.PlanStage(nil), p.Stages...)
	for i := range tmp.Stages {
		tmp.Stages[i].GreenS = 30
	}
	cp.Plans, cp.Schedule = []model.Plan{tmp}, nil
	ctrl, err := signal.NewController(&cp, signal.ResolveTiming(defaults, in.Timing), nil, 0)
	if err != nil {
		return nil, err
	}
	out := make([]float64, len(p.Stages))
	for i := range p.Stages {
		a, _ := ctrl.StageIndex(p.Stages[i].Stage)
		b, _ := ctrl.StageIndex(p.Stages[(i+1)%len(p.Stages)].Stage)
		out[i] = ctrl.Interstage(a, b)
	}
	return out, nil
}

func resolvedTiming(defaults model.TimingDefaults, cur *model.TimingDefaults, add *AgencyTiming) model.TimingDefaults {
	t := defaults
	if cur != nil {
		if cur.AmberS > 0 {
			t.AmberS = cur.AmberS
		}
		if cur.AllRedMinS > 0 {
			t.AllRedMinS = cur.AllRedMinS
		}
		if cur.MinGreenS > 0 {
			t.MinGreenS = cur.MinGreenS
		}
	}
	if add != nil {
		if add.AmberS != nil && *add.AmberS > 0 {
			t.AmberS = *add.AmberS
		}
		if add.AllRedS != nil && *add.AllRedS > 0 {
			t.AllRedMinS = *add.AllRedS
		}
		if add.MinGreenS != nil && *add.MinGreenS > 0 {
			t.MinGreenS = *add.MinGreenS
		}
	}
	return t
}

func timingOr(v, def float64) float64 {
	if v > 0 {
		return v
	}
	return def
}

func setF(dst *float64, v *float64) {
	if v != nil {
		*dst = *v
	}
}

func uniqueInts(v []int) []int {
	seen := map[int]bool{}
	var out []int
	for _, x := range v {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	sort.Ints(out)
	return out
}

func groupList(gs []model.SignalGroup) string {
	var out []string
	for _, g := range gs {
		out = append(out, fmt.Sprintf("%s %q", g.ID, g.Name))
	}
	return strings.Join(out, ", ")
}

func stageList(ss []model.Stage) string {
	var out []string
	for _, s := range ss {
		out = append(out, fmt.Sprintf("%s %q", s.ID, s.Name))
	}
	return strings.Join(out, ", ")
}
