// Package signal holds the stage model, the conversion of SUMO programs to it
// (IMP-12), the virtual controller that plays a physical controller's role in
// simulation (SIG-01), fixed-time plans (CTL-01) and the plan scheduler (CTL-02).
package signal

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
)

// Convert builds the stage model for traffic light tlID from its SUMO
// program. Links are grouped into signal groups by their aspect sequence
// across all phases; phases without amber that show any green become stages;
// amber and red-only phases become interstage transitions, whose durations
// are later recalculated from the scenario's timing defaults.
func Convert(net *sumonet.Network, tlID string) (model.Intersection, error) {
	in := model.Intersection{TLID: tlID}
	tl := net.TLLogics[tlID]
	if tl == nil {
		return in, fmt.Errorf("traffic light %s has no program", tlID)
	}
	in.Original = model.Program{ID: tl.ProgramID, Type: tl.Type, OffsetS: tl.Offset}
	for _, p := range tl.Phases {
		in.Original.Phases = append(in.Original.Phases, model.Phase{DurationS: p.Duration, State: p.State})
	}
	for _, j := range net.TLJunctions(tlID) {
		in.Junctions = append(in.Junctions, j.ID)
	}
	links := net.TLLinks(tlID)
	for i := 0; i < len(links); i++ {
		c, ok := links[i]
		if !ok {
			continue
		}
		in.Links = append(in.Links, model.Link{
			Index: i, FromEdge: c.From, ToEdge: c.To, Dir: c.Dir,
			FromLane: sumonet.LaneID(c.From, c.FromLane), ToLane: sumonet.LaneID(c.To, c.ToLane),
		})
	}
	if len(tl.Phases) == 0 {
		return in, errors.New("program has no phases")
	}
	if tl.Type != "static" {
		return in, fmt.Errorf("program type %q is not converted; SUMO runs it unchanged", tl.Type)
	}
	n := len(tl.Phases[0].State)
	if n == 0 {
		return in, errors.New("program has an empty state")
	}
	if len(links) != n {
		return in, fmt.Errorf("program controls %d links but the network has %d", n, len(links))
	}
	for _, p := range tl.Phases {
		if len(p.State) != n {
			return in, errors.New("phases have different state lengths")
		}
		if strings.ContainsAny(p.State, "oO") {
			return in, errors.New("program uses off/blinking states, which are not converted")
		}
		for _, ch := range p.State {
			if !strings.ContainsRune("GgyrsuoO", ch) {
				return in, fmt.Errorf("unknown signal state %q", ch)
			}
		}
	}

	// Signal groups: identical aspect sequences.
	classify := func(ch byte) byte {
		switch ch {
		case 'G', 'g':
			return 'G'
		case 'y':
			return 'Y'
		default:
			return 'R'
		}
	}
	patternGroup := map[string]int{}
	linkGroup := make([]int, n)
	for i := 0; i < n; i++ {
		var b strings.Builder
		for _, p := range tl.Phases {
			b.WriteByte(classify(p.State[i]))
		}
		pat := b.String()
		g, ok := patternGroup[pat]
		if !ok {
			g = len(in.SignalGroups)
			patternGroup[pat] = g
			id := groupID(g)
			in.SignalGroups = append(in.SignalGroups, model.SignalGroup{ID: id, Name: "Group " + id, Type: "traffic"})
		}
		in.SignalGroups[g].Links = append(in.SignalGroups[g].Links, i)
		linkGroup[i] = g
	}

	// Stages: phases with green and no amber; merge consecutive identical ones.
	type occurrence struct {
		key   string
		green float64
		state string
		set   []int
	}
	var occ []occurrence
	for _, p := range tl.Phases {
		if strings.ContainsRune(p.State, 'y') {
			continue
		}
		var set []int
		seen := map[int]bool{}
		green := make([]byte, n)
		for i := 0; i < n; i++ {
			green[i] = 'r'
			if c := p.State[i]; c == 'G' || c == 'g' {
				green[i] = c
				if !seen[linkGroup[i]] {
					seen[linkGroup[i]] = true
					set = append(set, linkGroup[i])
				}
			}
		}
		if len(set) == 0 {
			continue // all-red phase: part of a transition
		}
		sort.Ints(set)
		key := fmt.Sprint(set) + string(green)
		if len(occ) > 0 && occ[len(occ)-1].key == key {
			occ[len(occ)-1].green += p.Duration
			continue
		}
		occ = append(occ, occurrence{key: key, green: p.Duration, state: string(green), set: set})
	}
	if len(occ) > 1 && occ[0].key == occ[len(occ)-1].key {
		occ[0].green += occ[len(occ)-1].green
		occ = occ[:len(occ)-1]
	}
	if len(occ) == 0 {
		return in, errors.New("program has no green phase")
	}
	stageOf := map[string]string{}
	plan := model.Plan{ID: "P1", Name: "Imported plan", OffsetS: tl.Offset, Source: "imported"}
	for _, o := range occ {
		id, ok := stageOf[o.key]
		if !ok {
			id = fmt.Sprintf("S%d", len(in.Stages)+1)
			stageOf[o.key] = id
			groups := make([]string, len(o.set))
			for i, g := range o.set {
				groups[i] = groupID(g)
			}
			in.Stages = append(in.Stages, model.Stage{ID: id, Name: "Stage " + strings.TrimPrefix(id, "S"), Groups: groups, GreenState: o.state})
		}
		plan.Stages = append(plan.Stages, model.PlanStage{Stage: id, GreenS: o.green})
	}
	if len(plan.Stages) == 1 {
		return in, errors.New("program has a single stage, so it never changes; SUMO runs it unchanged")
	}
	in.Plans = []model.Plan{plan}
	in.Schedule = []model.ScheduleEntry{{DayTypes: []string{"weekday", "saturday", "sunday", "holiday"}, Start: "00:00", Plan: "P1"}}
	in.Controllable = true
	return in, nil
}

func groupID(i int) string {
	s := ""
	for i >= 0 {
		s = string(rune('A'+i%26)) + s
		i = i/26 - 1
	}
	return s
}

// Validate checks an intersection's stage model and plans (INT-09 subset).
func Validate(in *model.Intersection) error {
	if !in.Controllable {
		return nil
	}
	n := len(in.Links)
	groups := map[string]bool{}
	linkSeen := make([]bool, n)
	for _, g := range in.SignalGroups {
		if groups[g.ID] {
			return fmt.Errorf("duplicate signal group %s", g.ID)
		}
		groups[g.ID] = true
		for _, l := range g.Links {
			if l < 0 || l >= n {
				return fmt.Errorf("signal group %s refers to unknown link %d", g.ID, l)
			}
			if linkSeen[l] {
				return fmt.Errorf("link %d is in more than one signal group", l)
			}
			linkSeen[l] = true
		}
	}
	for i, ok := range linkSeen {
		if !ok {
			return fmt.Errorf("link %d has no signal group", i)
		}
	}
	stages := map[string]bool{}
	for _, s := range in.Stages {
		if len(s.GreenState) != n {
			return fmt.Errorf("stage %s green state has wrong length", s.ID)
		}
		if len(s.Groups) == 0 {
			return fmt.Errorf("stage %s has no signal groups", s.ID)
		}
		for _, g := range s.Groups {
			if !groups[g] {
				return fmt.Errorf("stage %s refers to unknown group %s", s.ID, g)
			}
		}
		stages[s.ID] = true
	}
	if len(in.Plans) == 0 {
		return errors.New("intersection has no plan")
	}
	plans := map[string]bool{}
	for _, p := range in.Plans {
		if len(p.Stages) < 2 {
			return fmt.Errorf("plan %s needs at least two stages", p.ID)
		}
		for _, ps := range p.Stages {
			if !stages[ps.Stage] {
				return fmt.Errorf("plan %s refers to unknown stage %s", p.ID, ps.Stage)
			}
			if ps.GreenS <= 0 || ps.GreenS > 300 {
				return fmt.Errorf("plan %s stage %s green must be between 0 and 300 s", p.ID, ps.Stage)
			}
		}
		plans[p.ID] = true
	}
	for _, e := range in.Schedule {
		if !plans[e.Plan] {
			return fmt.Errorf("schedule refers to unknown plan %s", e.Plan)
		}
		if _, err := parseClock(e.Start); err != nil {
			return err
		}
	}
	return nil
}
