package control

import (
	"context"
	"math"
	"sort"

	"traffic-studio/sdk/go/cap"
)

// Built-in strategies (CTL-03). They approximate published principles of
// well-known methods; they are not, and must not be presented as, the
// commercial products (SCOOT, SCATS, MOVA).
//
//	actuated          vehicle-actuated: gap-out, max-out, demand-dependent
//	                  stages, in the style of MOVA
//	max_pressure      max-pressure: serve the stage with the most waiting
//	                  traffic, a common research baseline
//	ds_split          degree-of-saturation splits and cycle each cycle, in
//	                  the style of SCATS
//	cyclic_optimizer  small incremental split, cycle and offset changes, in
//	                  the style of SCOOT
//
// SUMO's own actuated and delay-based logic are run by the session
// (sumo_actuated, sumo_delay_based); see NativePrograms.
func init() {
	Builtins["actuated"] = func() Strategy { return &builtin{kind: "actuated"} }
	Builtins["max_pressure"] = func() Strategy { return &builtin{kind: "max_pressure"} }
	Builtins["ds_split"] = func() Strategy { return &builtin{kind: "ds_split"} }
	Builtins["cyclic_optimizer"] = func() Strategy { return &builtin{kind: "cyclic_optimizer"} }
}

// NativePrograms are controller names that run SUMO's own traffic light
// logic instead of the virtual controller (a no-code baseline).
var NativePrograms = map[string]string{"sumo_actuated": "actuated", "sumo_delay_based": "delay_based"}

// Descriptions for the UI.
var BuiltinDescriptions = map[string]string{
	FixedTime:          "Fixed time: timing plans and schedules",
	"actuated":         "Vehicle-actuated (gap-out, max-out, demand-dependent stages; MOVA-style approximation)",
	"max_pressure":     "Max-pressure (research baseline)",
	"ds_split":         "Degree-of-saturation splits and cycle (SCATS-style approximation)",
	"cyclic_optimizer": "Incremental split, cycle and offset optimizer (SCOOT-style approximation)",
	"sumo_actuated":    "SUMO's own actuated logic (no virtual controller)",
	"sumo_delay_based": "SUMO's own delay-based logic (no virtual controller)",
}

type stageInfo struct {
	id                string
	minG, maxG, planG float64
	inter             float64 // interstage after this stage in the plan
	dets, stop, ext   []string
	demandDependent   bool
	demandDets        []string
	gap               float64
	approaches        map[string]bool // approach edges of its groups
	// recall: a traffic group of the stage has no detector, so its demand
	// cannot be seen. The stage is always called and runs at least its
	// plan green, as a controller runs an undetected phase on recall.
	recall bool
}

type siteState struct {
	id         string
	stages     []*stageInfo
	byID       map[string]*stageInfo
	order      []string // plan stage order
	cycle      float64
	offset     float64
	neighbours []cap.Neighbour

	taken     bool
	called    map[string]bool
	lastAct   map[string]float64 // last detection on a stage's extension detectors
	occGreen  map[string]float64 // stop-line occupancy accumulated while green
	stepsG    map[string]float64
	splits    map[string]float64 // allotted greens (ds_split, cyclic_optimizer)
	cycleN    int
	cycleBase float64 // sim time the current cycle started (first stage began)
	lastStage string
	lastGreen map[string]float64 // sim time each stage last ended (max_pressure)
}

type builtin struct {
	kind     string
	sites    map[string]*siteState
	interval float64
}

func (b *builtin) Start(_ context.Context, d *cap.Describe) error {
	b.sites = map[string]*siteState{}
	b.interval = d.IntervalS
	for _, in := range d.Intersections {
		s := &siteState{id: in.ID, byID: map[string]*stageInfo{}, neighbours: in.Neighbours, called: map[string]bool{},
			lastAct: map[string]float64{}, occGreen: map[string]float64{}, stepsG: map[string]float64{}, splits: map[string]float64{}, lastGreen: map[string]float64{}}
		traffic := map[string]bool{}
		approach := map[string]string{}
		for _, g := range in.SignalGroups {
			if g.Type == "" || g.Type == "traffic" || g.Type == "filter" || g.Type == "indicative" {
				traffic[g.ID] = true
			}
			approach[g.ID] = g.Approach
		}
		for _, st := range in.Stages {
			si := &stageInfo{id: st.ID, minG: st.MinGreenS, maxG: st.MaxGreenS, demandDependent: st.DemandDependent,
				demandDets: st.DemandDetectors, gap: st.GapS, approaches: map[string]bool{}}
			if si.gap <= 0 {
				si.gap = 3
			}
			groups := map[string]bool{}
			for _, g := range st.Groups {
				if traffic[g] {
					groups[g] = true
					si.approaches[approach[g]] = true
				}
			}
			detected := map[string]bool{}
			for _, det := range in.Detectors {
				used := false
				for _, g := range det.Groups {
					detected[g] = true
					if groups[g] && !used {
						used = true
						si.dets = append(si.dets, det.ID)
						if det.Purpose == "stop_line" {
							si.stop = append(si.stop, det.ID)
						}
					}
				}
			}
			for g := range groups {
				if !detected[g] && !st.DemandDependent {
					si.recall = true
				}
			}
			si.ext = st.ExtensionDetectors
			if len(si.ext) == 0 {
				si.ext = si.dets
			}
			s.stages = append(s.stages, si)
			s.byID[st.ID] = si
		}
		if len(in.PlanDetails) > 0 {
			p := in.PlanDetails[0]
			s.cycle, s.offset = p.CycleS, p.OffsetS
			for _, ps := range p.Stages {
				if si := s.byID[ps.Stage]; si != nil {
					s.order = append(s.order, ps.Stage)
					si.planG, si.inter = ps.GreenS, ps.InterstageS
					s.splits[ps.Stage] = ps.GreenS
				}
			}
		}
		if len(s.order) == 0 {
			for _, si := range s.stages {
				s.order = append(s.order, si.id)
				si.planG = 20
				s.splits[si.id] = 20
			}
		}
		for _, si := range s.stages {
			// A practical maximum: the controller's limit, but not more
			// than twice the plan green (MOVA-style max-out).
			if si.planG > 0 {
				si.maxG = math.Min(si.maxG, math.Max(2*si.planG, si.minG+10))
			}
		}
		b.sites[in.ID] = s
	}
	return nil
}

func (b *builtin) End(context.Context, *cap.End) {}

func (b *builtin) Tick(_ context.Context, t *cap.Tick) ([]cap.Command, error) {
	var out []cap.Command
	ticks := map[string]*cap.IntersectionTick{}
	for i := range t.Intersections {
		ticks[t.Intersections[i].ID] = &t.Intersections[i]
	}
	ids := make([]string, 0, len(b.sites))
	for id := range b.sites {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		s, it := b.sites[id], ticks[id]
		if it == nil || it.Mode == "manual" || it.Mode == "off" {
			continue
		}
		b.observe(s, it, t.SimTime)
		if !s.taken || it.Mode != "adapter" {
			s.taken = true
			for _, si := range s.stages {
				s.lastGreen[si.id] = t.SimTime // waiting is counted from takeover
			}
			out = append(out, cap.Command{Intersection: id, Action: cap.Hold})
			continue
		}
		if it.InTransition {
			continue
		}
		var next string
		switch b.kind {
		case "actuated":
			next = b.actuated(s, it, t.SimTime)
		case "max_pressure":
			next = b.maxPressure(s, it, t.SimTime)
		case "ds_split", "cyclic_optimizer":
			next = b.cyclic(s, it, t.SimTime, ticks)
		}
		if next != "" && next != it.Stage {
			out = append(out, cap.Command{Intersection: id, Action: cap.GotoStage, Stage: next})
		}
	}
	return out, nil
}

// observe updates calls, actuations and green occupancy.
func (b *builtin) observe(s *siteState, it *cap.IntersectionTick, now float64) {
	count := map[string]int{}
	occ := map[string]float64{}
	present := map[string]bool{}
	for _, d := range it.Detectors {
		count[d.ID], occ[d.ID], present[d.ID] = d.Count, d.Occupancy, d.Presence
	}
	if it.Stage != s.lastStage && !it.InTransition {
		// A new stage began: the previous one was served.
		if s.lastStage != "" {
			s.called[s.lastStage] = false
			s.lastGreen[s.lastStage] = now
		}
		s.lastStage = it.Stage
	}
	for _, si := range s.stages {
		active := false
		for _, d := range si.dets {
			if count[d] > 0 || present[d] {
				active = true
			}
		}
		for _, d := range si.demandDets {
			if count[d] > 0 || present[d] {
				active = true
			}
		}
		green := si.id == it.Stage && !it.InTransition
		if active && !green {
			s.called[si.id] = true
		}
		if si.recall {
			s.called[si.id] = true // demand it cannot see: always called
		}
		for _, d := range si.ext {
			if count[d] > 0 || present[d] {
				s.lastAct[si.id] = now
			}
		}
		if green {
			for _, d := range si.stop {
				s.occGreen[si.id] += occ[d]
			}
			s.stepsG[si.id]++
		}
	}
}

// nextCalled returns the next stage in plan order that has a call.
func (s *siteState) nextCalled(cur string) string {
	i := indexOf(s.order, cur)
	for k := 1; k <= len(s.order); k++ {
		cand := s.order[(i+k)%len(s.order)]
		if cand != cur && s.called[cand] {
			return cand
		}
	}
	return ""
}

func indexOf(list []string, v string) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return 0
}

// actuated: hold the green while vehicles keep arriving within the gap
// time; move on at gap-out or max-out to the next stage with demand.
func (b *builtin) actuated(s *siteState, it *cap.IntersectionTick, now float64) string {
	cur := s.byID[it.Stage]
	if cur == nil || it.StageElapsedS < cur.minG {
		return ""
	}
	if cur.recall && it.StageElapsedS < math.Min(cur.planG, cur.maxG) {
		return "" // undetected traffic: give it at least the plan green
	}
	gapOut := now-s.lastAct[cur.id] >= cur.gap
	maxOut := it.StageElapsedS >= cur.maxG
	if !gapOut && !maxOut {
		return ""
	}
	return s.nextCalled(cur.id)
}

// maxPressure: after minimum green, switch to the stage with clearly the
// highest pressure (queued or detected traffic on its approaches). Two
// practical limits keep it from starving a light approach next to a busy
// one: at maximum green it moves to the busiest other stage with demand,
// and a stage with demand that has waited longer than the maximum wait is
// served next whatever the pressures.
func (b *builtin) maxPressure(s *siteState, it *cap.IntersectionTick, now float64) string {
	cur := s.byID[it.Stage]
	if cur == nil || it.StageElapsedS < cur.minG {
		return ""
	}
	if cur.recall && it.StageElapsedS < math.Min(cur.planG, cur.maxG) {
		return ""
	}
	occ := map[string]float64{}
	for _, d := range it.Detectors {
		occ[d.ID] = d.Occupancy + 0.2*float64(d.Count)
	}
	queue := map[string]float64{}
	for _, a := range it.Approaches {
		queue[a.Edge] = float64(a.QueueVeh)
	}
	pressure := func(si *stageInfo) float64 {
		p := 0.0
		if len(it.Approaches) > 0 {
			for e := range si.approaches {
				p += queue[e]
			}
			return p
		}
		for _, d := range si.dets {
			p += occ[d]
		}
		return p
	}
	demand := func(si *stageInfo) bool { return si.recall || s.called[si.id] || pressure(si) > 0 }
	// Maximum wait: the longest-waiting stage with demand goes next once it
	// has waited a cycle and a half (at least 90 s).
	maxWait := math.Max(90, 1.5*s.cycle)
	waited, oldest := 0.0, ""
	for _, id := range s.order {
		si := s.byID[id]
		if id == cur.id || !demand(si) {
			continue
		}
		if w := now - s.lastGreen[id]; w > waited {
			waited, oldest = w, id
		}
	}
	if oldest != "" && waited >= maxWait {
		return oldest
	}
	best, bestP := "", -1.0
	other, otherP := "", -1.0
	for _, id := range s.order {
		si := s.byID[id]
		p := pressure(si)
		if p > bestP {
			best, bestP = id, p
		}
		if id != cur.id && demand(si) && p > otherP {
			other, otherP = id, p
		}
	}
	if it.StageElapsedS >= cur.maxG {
		return other
	}
	if best != cur.id && bestP > 1.2*pressure(cur)+0.05 {
		return best
	}
	return ""
}

// cyclic runs stages in plan order with allotted greens, adjusting splits
// and cycle at each cycle end.
func (b *builtin) cyclic(s *siteState, it *cap.IntersectionTick, now float64, ticks map[string]*cap.IntersectionTick) string {
	cur := s.byID[it.Stage]
	if cur == nil {
		return ""
	}
	allot := math.Max(s.splits[cur.id], cur.minG)
	if it.StageElapsedS < allot {
		return ""
	}
	i := indexOf(s.order, cur.id)
	next := s.order[(i+1)%len(s.order)]
	if (i+1)%len(s.order) == 0 {
		b.endCycle(s, now, ticks)
	}
	return next
}

// endCycle re-plans greens from the measured degree of saturation.
func (b *builtin) endCycle(s *siteState, now float64, ticks map[string]*cap.IntersectionTick) {
	s.cycleN++
	ds := map[string]float64{}
	maxDS := 0.0
	for _, id := range s.order {
		v := 0.0
		if s.stepsG[id] > 0 {
			// Mean stop-line occupancy during green, scaled so ~0.85
			// occupancy (a saturated discharge) counts as fully used.
			v = math.Min(1.2, s.occGreen[id]/s.stepsG[id]/0.85)
		}
		ds[id] = v
		maxDS = math.Max(maxDS, v)
		s.occGreen[id], s.stepsG[id] = 0, 0
	}
	var inter, minTotal float64
	for _, id := range s.order {
		inter += s.byID[id].inter
		minTotal += s.byID[id].minG
	}
	greens := 0.0
	for _, id := range s.order {
		greens += s.splits[id]
	}
	switch b.kind {
	case "ds_split":
		// Cycle grows or shrinks to keep the busiest stage near 0.9.
		target := greens * clamp(maxDS/0.9, 0.85, 1.15)
		target = clamp(target, minTotal, 140-inter)
		total := 0.0
		for _, id := range s.order {
			total += math.Max(ds[id], 0.1)
		}
		for _, id := range s.order {
			s.splits[id] = math.Max(s.byID[id].minG, target*math.Max(ds[id], 0.1)/total)
		}
	case "cyclic_optimizer":
		// Splits: move 2 s from the least to the most saturated stage.
		lo, hi := "", ""
		for _, id := range s.order {
			if lo == "" || ds[id] < ds[lo] {
				lo = id
			}
			if hi == "" || ds[id] > ds[hi] {
				hi = id
			}
		}
		if lo != hi && ds[hi]-ds[lo] > 0.1 && s.splits[lo]-2 >= s.byID[lo].minG {
			s.splits[lo] -= 2
			s.splits[hi] += 2
		}
		// Cycle: every 4 cycles, ±4 s toward the busiest stage at 0.9.
		if s.cycleN%4 == 0 {
			step := 0.0
			if maxDS > 0.95 && greens+inter < 140 {
				step = 4
			} else if maxDS < 0.75 && greens > minTotal+4 {
				step = -4
			}
			for _, id := range s.order {
				s.splits[id] = math.Max(s.byID[id].minG, s.splits[id]+step*s.splits[id]/greens)
			}
		}
		// Offset: nudge this cycle's start toward the upstream neighbour's
		// cycle start plus the free-flow travel time, by at most 3 s.
		for _, n := range s.neighbours {
			up := b.sites[n.ID]
			if up == nil || up.cycleBase == 0 {
				continue
			}
			cycle := greens + inter
			want := math.Mod(up.cycleBase+n.FreeFlowS, cycle)
			have := math.Mod(now, cycle)
			diff := math.Mod(want-have+1.5*cycle, cycle) - cycle/2
			first := s.order[0]
			s.splits[first] = math.Max(s.byID[first].minG, s.splits[first]+clamp(diff, -3, 3))
			break
		}
	}
	s.cycleBase = now
}

func clamp(v, lo, hi float64) float64 {
	if hi < lo {
		hi = lo
	}
	return math.Max(lo, math.Min(hi, v))
}
