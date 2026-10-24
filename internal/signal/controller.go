package signal

import (
	"errors"
	"fmt"
	"math"

	"traffic-studio/internal/model"
)

type modelSchedule = model.ScheduleEntry

// Timing is the resolved timing for one intersection: scenario defaults
// overridden by any values set on the intersection (SCN-09).
type Timing struct {
	AmberS    float64
	AllRedS   float64
	RedAmberS float64
	MinGreenS float64
}

// ResolveTiming merges scenario defaults with intersection overrides.
func ResolveTiming(defaults model.TimingDefaults, override *model.TimingDefaults) Timing {
	t := Timing{AmberS: defaults.AmberS, AllRedS: defaults.AllRedMinS, RedAmberS: defaults.RedAmberS, MinGreenS: defaults.MinGreenS}
	if override != nil {
		if override.AmberS > 0 {
			t.AmberS = override.AmberS
		}
		if override.AllRedMinS > 0 {
			t.AllRedS = override.AllRedMinS
		}
		if override.RedAmberS > 0 {
			t.RedAmberS = override.RedAmberS
		}
		if override.MinGreenS > 0 {
			t.MinGreenS = override.MinGreenS
		}
	}
	return t
}

type planStage struct {
	stage int
	green float64
}

type planRuntime struct {
	id     string
	offset float64
	stages []planStage
	trans  []float64 // transition after stage i (to stage i+1, wrapping)
	cycle  float64
}

// Status describes the controller for streams and the RTDB.
type Status struct {
	TLID         string  `json:"tl"`
	State        string  `json:"state"`
	Stage        string  `json:"stage"`
	StageElapsed float64 `json:"stage_elapsed_s"`
	InTransition bool    `json:"in_transition"`
	Plan         string  `json:"plan"`
	CycleS       float64 `json:"cycle_s"`
	CycleSecond  float64 `json:"cycle_second"`
	Mode         string  `json:"mode"`
}

// Controller is the virtual controller for one intersection. It runs
// fixed-time plans chosen by the scheduler and produces SUMO signal states,
// inserting amber, all-red and (where used) red-amber between stages.
type Controller struct {
	in        *model.Intersection
	timing    Timing
	sched     *Scheduler
	linkGroup []int
	groupIdx  map[string]int
	stageIdx  map[string]int
	stageSets [][]bool // stage -> groups green

	plan       *planRuntime
	pos        int     // index into plan.stages
	inTrans    bool    // in transition from pos to pos+1
	elapsed    float64 // within the current green or transition
	stageStart float64 // sim time the current stage's green began
	cycleStart float64
	adjust     []float64 // per plan stage green adjustment for this cycle
	now        float64
	state      []byte
	mode       string
	warnings   []string
}

// NewController creates a controller synchronised to simTime: it starts at
// the point in the cycle where the plan's offset says it should be.
func NewController(in *model.Intersection, timing Timing, sched *Scheduler, simTime float64) (*Controller, error) {
	if !in.Controllable {
		return nil, errors.New("intersection is not controllable")
	}
	if err := Validate(in); err != nil {
		return nil, err
	}
	if timing.AmberS <= 0 || timing.AllRedS < 0 || timing.MinGreenS <= 0 {
		return nil, errors.New("invalid timing")
	}
	c := &Controller{in: in, timing: timing, sched: sched, groupIdx: map[string]int{}, stageIdx: map[string]int{}, mode: "normal"}
	for i, g := range in.SignalGroups {
		c.groupIdx[g.ID] = i
	}
	c.linkGroup = make([]int, len(in.Links))
	for gi, g := range in.SignalGroups {
		for _, l := range g.Links {
			c.linkGroup[l] = gi
		}
	}
	for i, s := range in.Stages {
		c.stageIdx[s.ID] = i
		set := make([]bool, len(in.SignalGroups))
		for _, g := range s.Groups {
			set[c.groupIdx[g]] = true
		}
		c.stageSets = append(c.stageSets, set)
	}
	planID := ""
	if sched != nil {
		planID = sched.PlanAt(simTime)
	}
	if planID == "" {
		planID = in.Plans[0].ID
	}
	p, err := c.buildPlan(planID)
	if err != nil {
		return nil, err
	}
	c.plan = p
	c.syncTo(simTime)
	c.state = make([]byte, len(in.Links))
	c.render()
	return c, nil
}

// buildPlan resolves a plan's greens (respecting minimum greens) and the
// interstage durations implied by the timing.
func (c *Controller) buildPlan(id string) (*planRuntime, error) {
	p := c.in.PlanByID(id)
	if p == nil {
		return nil, fmt.Errorf("unknown plan %s", id)
	}
	rt := &planRuntime{id: p.ID, offset: p.OffsetS}
	for _, ps := range p.Stages {
		si, ok := c.stageIdx[ps.Stage]
		if !ok {
			return nil, fmt.Errorf("plan %s: unknown stage %s", p.ID, ps.Stage)
		}
		minG := c.minGreen(si)
		g := ps.GreenS
		if g < minG {
			c.warnings = append(c.warnings, fmt.Sprintf("plan %s stage %s green %.0f s raised to minimum %.0f s", p.ID, ps.Stage, g, minG))
			g = minG
		}
		rt.stages = append(rt.stages, planStage{stage: si, green: g})
	}
	for i := range rt.stages {
		next := rt.stages[(i+1)%len(rt.stages)]
		rt.trans = append(rt.trans, c.transition(rt.stages[i].stage, next.stage))
	}
	for i := range rt.stages {
		rt.cycle += rt.stages[i].green + rt.trans[i]
	}
	return rt, nil
}

func (c *Controller) minGreen(stage int) float64 {
	m := c.timing.MinGreenS
	s := c.in.Stages[stage]
	if s.MinGreenS > 0 {
		m = s.MinGreenS
	}
	for _, g := range s.Groups {
		if v := c.in.SignalGroups[c.groupIdx[g]].MinGreenS; v > m {
			m = v
		}
	}
	return m
}

// transition returns the interstage time from stage a to stage b: amber plus
// all-red when any group loses green, otherwise only red-amber when used.
func (c *Controller) transition(a, b int) float64 {
	ending, starting := false, false
	for g := range c.in.SignalGroups {
		if c.stageSets[a][g] && !c.stageSets[b][g] {
			ending = true
		}
		if !c.stageSets[a][g] && c.stageSets[b][g] {
			starting = true
		}
	}
	switch {
	case ending:
		return c.timing.AmberS + c.timing.AllRedS
	case starting:
		return c.timing.RedAmberS
	}
	return 0
}

// syncTo positions the controller where the plan's offset places it at t.
func (c *Controller) syncTo(t float64) {
	p := c.plan
	pos := math.Mod(t-p.offset, p.cycle)
	if pos < 0 {
		pos += p.cycle
	}
	c.cycleStart = t - pos
	c.adjust = make([]float64, len(p.stages))
	acc := 0.0
	for i, s := range p.stages {
		if pos < acc+s.green {
			c.pos, c.inTrans, c.elapsed = i, false, pos-acc
			c.stageStart = t - c.elapsed
			c.now = t
			return
		}
		acc += s.green
		if pos < acc+p.trans[i] {
			c.pos, c.inTrans, c.elapsed = i, true, pos-acc
			c.stageStart = t - c.elapsed - s.green
			c.now = t
			return
		}
		acc += p.trans[i]
	}
	c.pos, c.inTrans, c.elapsed, c.stageStart, c.now = 0, false, 0, t, t
}

// Advance moves the controller to simTime and returns the SUMO state string
// and whether it changed since the previous call.
func (c *Controller) Advance(simTime float64) (string, bool) {
	dt := simTime - c.now
	if dt < 0 {
		dt = 0
	}
	c.now = simTime
	for guard := 0; dt > 1e-9 && guard < 10000; guard++ {
		p := c.plan
		if !c.inTrans {
			remaining := p.stages[c.pos].green + c.adjust[c.pos] - c.elapsed
			if dt < remaining {
				c.elapsed += dt
				dt = 0
				break
			}
			dt -= math.Max(remaining, 0)
			c.inTrans, c.elapsed = true, 0
			continue
		}
		remaining := p.trans[c.pos] - c.elapsed
		if dt < remaining {
			c.elapsed += dt
			dt = 0
			break
		}
		dt -= math.Max(remaining, 0)
		c.inTrans, c.elapsed = false, 0
		c.pos = (c.pos + 1) % len(p.stages)
		c.stageStart = simTime - dt
		if c.pos == 0 {
			c.cycleBoundary(simTime - dt)
		}
	}
	prev := string(c.state)
	c.render()
	return string(c.state), string(c.state) != prev
}

// cycleBoundary applies plan changes and offset correction at the start of a
// cycle. Corrections are spread over cycles, at most 20% of the cycle each,
// and never shorten a stage below its minimum green (CTL-02).
func (c *Controller) cycleBoundary(t float64) {
	if c.sched != nil {
		if want := c.sched.PlanAt(t); want != "" && want != c.plan.id {
			if p, err := c.buildPlan(want); err == nil {
				c.plan = p
			} else {
				c.warnings = append(c.warnings, err.Error())
			}
		}
	}
	p := c.plan
	c.cycleStart = t
	c.adjust = make([]float64, len(p.stages))
	errS := math.Mod(t-p.offset, p.cycle)
	if errS < 0 {
		errS += p.cycle
	}
	if errS > p.cycle/2 {
		errS -= p.cycle // negative: the cycle started early, so lengthen
	}
	if math.Abs(errS) < 0.05 {
		return
	}
	limit := 0.2 * p.cycle
	if errS > 0 {
		// Late: shorten greens towards their minimums.
		slack := 0.0
		for _, s := range p.stages {
			slack += math.Max(0, s.green-c.minGreen(s.stage))
		}
		cut := math.Min(math.Min(errS, limit), slack)
		if slack <= 0 {
			return
		}
		for i, s := range p.stages {
			c.adjust[i] = -cut * math.Max(0, s.green-c.minGreen(s.stage)) / slack
		}
		return
	}
	add := math.Min(-errS, limit)
	total := 0.0
	for _, s := range p.stages {
		total += s.green
	}
	for i, s := range p.stages {
		c.adjust[i] = add * s.green / total
	}
}

func (c *Controller) render() {
	p := c.plan
	cur := p.stages[c.pos].stage
	next := p.stages[(c.pos+1)%len(p.stages)].stage
	curStage := c.in.Stages[cur]
	for i := range c.state {
		g := c.linkGroup[i]
		inCur, inNext := c.stageSets[cur][g], c.stageSets[next][g]
		switch {
		case !c.inTrans && inCur:
			c.state[i] = curStage.GreenState[i]
			if c.state[i] == 'r' { // group green but this link only permissive in another stage
				c.state[i] = 'g'
			}
		case !c.inTrans:
			c.state[i] = 'r'
		case inCur && inNext:
			c.state[i] = curStage.GreenState[i]
			if c.state[i] == 'r' {
				c.state[i] = 'g'
			}
		case inCur:
			if c.elapsed < c.timing.AmberS {
				c.state[i] = 'y'
			} else {
				c.state[i] = 'r'
			}
		case inNext && c.timing.RedAmberS > 0 && c.elapsed >= p.trans[c.pos]-c.timing.RedAmberS:
			c.state[i] = 'u'
		default:
			c.state[i] = 'r'
		}
	}
}

// Status returns the current controller status.
func (c *Controller) Status() Status {
	p := c.plan
	stage := c.in.Stages[p.stages[c.pos].stage].ID
	cs := math.Mod(c.now-p.offset, p.cycle)
	if cs < 0 {
		cs += p.cycle
	}
	return Status{
		TLID: c.in.TLID, State: string(c.state), Stage: stage, StageElapsed: c.now - c.stageStart,
		InTransition: c.inTrans, Plan: p.id, CycleS: p.cycle, CycleSecond: cs, Mode: c.mode,
	}
}

// State returns the current SUMO state string.
func (c *Controller) State() string { return string(c.state) }

// Warnings returns adjustments made while building plans.
func (c *Controller) Warnings() []string { return c.warnings }
