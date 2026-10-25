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
	NextStage    string  `json:"next_stage,omitempty"`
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
	pos        int     // index into plan.stages (local mode)
	cur        int     // current stage (index into in.Stages)
	to         int     // stage being moved to while in transition
	transLen   float64 // length of the current transition
	inTrans    bool    // in transition from cur to to
	elapsed    float64 // within the current green or transition
	stageStart float64 // sim time the current stage's green began
	cycleStart float64
	adjust     []float64 // per plan stage green adjustment for this cycle
	now        float64
	state      []byte
	mode       string
	warnings   []string

	// External control (SIG-02, CTL-09).
	target        int    // stage requested in remote mode
	forcedPlan    string // plan selected by command, overriding the schedule
	interventions map[string]int
	off           bool
	darkChar      byte

	demand   []bool           // per stage: called since it last ran
	demandBy map[string][]int // detector -> demand-dependent stages
}

// Modes.
const (
	ModeNormal   = "normal"   // local fixed-time plan
	ModeRemote   = "remote"   // stages chosen by a control adapter
	ModeFallback = "fallback" // local plan after an adapter failed
	ModeManual   = "manual"   // stages chosen by a user
)

// DefaultMaxGreenS applies to stages without a configured maximum.
const DefaultMaxGreenS = 120.0

// CommandResult reports what happened to a command (CTL-09, SIG-03).
type CommandResult struct {
	Status     string  `json:"status"` // accepted, deferred, rejected
	Reason     string  `json:"reason,omitempty"`
	AppliesInS float64 `json:"applies_in_s,omitempty"`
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
	c := &Controller{in: in, timing: timing, sched: sched, groupIdx: map[string]int{}, stageIdx: map[string]int{}, mode: ModeNormal, interventions: map[string]int{},
		demand: make([]bool, len(in.Stages)), demandBy: map[string][]int{}}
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
		for _, d := range s.DemandDetectors {
			c.demandBy[d] = append(c.demandBy[d], i)
		}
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

// endDur is how long a group shows amber when it loses green: its own
// amber or pedestrian clearance when set, else the scenario amber.
func (c *Controller) endDur(g int) float64 {
	sg := c.in.SignalGroups[g]
	d := c.timing.AmberS
	if sg.AmberS > 0 {
		d = sg.AmberS
	}
	if sg.ClearanceS > d {
		d = sg.ClearanceS
	}
	return d
}

// transition returns the interstage time from stage a to stage b: the
// longest ending amber (or clearance) plus all-red when any group loses
// green, lengthened to any explicit intergreen between an ending and a
// starting group (INT-04); otherwise only red-amber when used.
func (c *Controller) transition(a, b int) float64 {
	ending, starting := false, false
	base := 0.0
	for g := range c.in.SignalGroups {
		if c.stageSets[a][g] && !c.stageSets[b][g] {
			ending = true
			base = math.Max(base, c.endDur(g)+c.timing.AllRedS)
		}
		if !c.stageSets[a][g] && c.stageSets[b][g] {
			starting = true
		}
	}
	switch {
	case ending:
		for g := range c.in.SignalGroups {
			if !c.stageSets[a][g] || c.stageSets[b][g] {
				continue
			}
			from := c.in.Intergreens[c.in.SignalGroups[g].ID]
			for h := range c.in.SignalGroups {
				if !c.stageSets[a][h] && c.stageSets[b][h] {
					base = math.Max(base, from[c.in.SignalGroups[h].ID])
				}
			}
		}
		return base
	case starting:
		return c.timing.RedAmberS
	}
	return 0
}

// Detect registers a vehicle or pedestrian on a detector; demand-dependent
// stages that list it are called (SIG-04).
func (c *Controller) Detect(detectorID string) {
	for _, si := range c.demandBy[detectorID] {
		c.demand[si] = true
	}
}

// skipped reports whether the plan should skip a stage now.
func (c *Controller) skipped(stage int) bool {
	return c.in.Stages[stage].DemandDependent && !c.demand[stage] && stage != c.cur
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
			c.setPlanStage()
			return
		}
		acc += s.green
		if pos < acc+p.trans[i] {
			c.pos, c.inTrans, c.elapsed = i, true, pos-acc
			c.stageStart = t - c.elapsed - s.green
			c.now = t
			c.setPlanStage()
			return
		}
		acc += p.trans[i]
	}
	c.pos, c.inTrans, c.elapsed, c.stageStart, c.now = 0, false, 0, t, t
	c.setPlanStage()
}

// setPlanStage derives cur/to/transLen from the plan position, skipping
// demand-dependent stages nobody has called.
func (c *Controller) setPlanStage() {
	p := c.plan
	n := len(p.stages)
	c.cur = p.stages[c.pos].stage
	c.to = p.stages[(c.pos+1)%n].stage
	c.transLen = p.trans[c.pos]
	for k := 1; k < n; k++ {
		cand := p.stages[(c.pos+k)%n].stage
		if !c.skipped(cand) {
			if k > 1 {
				c.to = cand
				c.transLen = c.transition(c.cur, cand)
			}
			return
		}
	}
}

func (c *Controller) local() bool { return c.mode == ModeNormal || c.mode == ModeFallback }

func (c *Controller) maxGreen(stage int) float64 {
	if m := c.in.Stages[stage].MaxGreenS; m > 0 {
		return m
	}
	return DefaultMaxGreenS
}

// permitted reports whether moving from stage a to stage b is allowed.
func (c *Controller) permitted(a, b int) bool {
	if a == b || len(c.in.Transitions) == 0 {
		return true
	}
	for _, to := range c.in.Transitions[c.in.Stages[a].ID] {
		if to == c.in.Stages[b].ID {
			return true
		}
	}
	return false
}

// nextInPlan returns the stage that follows stage in the current plan.
func (c *Controller) nextInPlan(stage int) int {
	p := c.plan
	for i, ps := range p.stages {
		if ps.stage == stage {
			return p.stages[(i+1)%len(p.stages)].stage
		}
	}
	return p.stages[0].stage
}

func (c *Controller) intervene(reason string) { c.interventions[reason]++ }

// Interventions returns how often the controller delayed, refused or
// overrode a request, by reason ("constraint interventions", SIG-03).
func (c *Controller) Interventions() map[string]int {
	out := make(map[string]int, len(c.interventions))
	for k, v := range c.interventions {
		out[k] = v
	}
	return out
}

// Mode returns the current mode.
func (c *Controller) Mode() string { return c.mode }

// SetMode switches between local modes and remote/manual control. Moving to
// a local mode resumes the plan from the current stage; the cycle offset is
// then corrected gradually at cycle boundaries.
func (c *Controller) SetMode(mode string) {
	if mode == c.mode {
		return
	}
	wasLocal := c.local()
	c.mode = mode
	if c.local() && !wasLocal {
		c.resumePlan()
	}
	if !c.local() && wasLocal {
		c.target = c.cur
		if c.inTrans {
			c.target = c.to
		}
	}
}

// resumePlan continues the plan from the current stage.
func (c *Controller) resumePlan() {
	p := c.plan
	c.adjust = make([]float64, len(p.stages))
	for i, ps := range p.stages {
		if ps.stage == c.cur {
			c.pos = i
			if !c.inTrans {
				c.to = p.stages[(i+1)%len(p.stages)].stage
				c.transLen = p.trans[i]
			}
			return
		}
	}
	// The current stage is not in the plan: move to the plan's first stage.
	c.pos = len(p.stages) - 1
	if !c.inTrans {
		c.to = p.stages[0].stage
		c.transLen = c.transition(c.cur, c.to)
		c.inTrans, c.elapsed = true, 0
	}
}

// SetOff switches the signals off (signal failure) or back on.
func (c *Controller) SetOff(off bool) {
	if off {
		c.SetFailure("dark")
	} else {
		c.SetFailure("")
	}
}

// SetFailure sets a signal failure: "dark" (all off), "flashing" (amber
// flashing, SUMO's blinking off state) or "" (working).
func (c *Controller) SetFailure(mode string) {
	c.off = mode != ""
	c.darkChar = 'O'
	if mode == "flashing" {
		c.darkChar = 'o'
	}
	c.render()
}

// Command applies a stage-level command (CTL-09). Every command passes the
// safety rules: unknown stages and prohibited moves are rejected; moves
// before minimum green are deferred; holds beyond maximum green are capped.
func (c *Controller) Command(action, stage, plan string, seconds float64) CommandResult {
	return c.command(action, stage, plan, seconds, false)
}

// ManualCommand is Command from a user taking manual control (CTL-08):
// it puts the controller in manual mode, where adapter commands are refused
// until the user releases it.
func (c *Controller) ManualCommand(action, stage, plan string, seconds float64) CommandResult {
	if action == "hold" || action == "goto_stage" {
		c.SetMode(ModeManual)
	}
	return c.command(action, stage, plan, seconds, true)
}

func (c *Controller) command(action, stage, plan string, seconds float64, manual bool) CommandResult {
	switch action {
	case "release":
		if c.mode == ModeManual && !manual {
			return CommandResult{Status: "rejected", Reason: "manual_control"}
		}
		if c.mode == ModeRemote || c.mode == ModeManual {
			c.SetMode(ModeNormal)
		}
		return CommandResult{Status: "accepted"}
	case "fallback":
		// The supervisor lost the external strategy: run the local plan.
		if c.mode == ModeRemote {
			c.intervene("fallback")
			c.SetMode(ModeFallback)
		}
		return CommandResult{Status: "accepted"}
	case "set_plan":
		if c.in.PlanByID(plan) == nil {
			c.intervene("unknown_plan")
			return CommandResult{Status: "rejected", Reason: "unknown_plan"}
		}
		c.forcedPlan = plan
		return CommandResult{Status: "accepted", Reason: "applies_at_cycle_start"}
	case "extend":
		if !c.local() || c.inTrans {
			c.intervene("extend_not_possible")
			return CommandResult{Status: "rejected", Reason: "extend_needs_local_plan_green"}
		}
		if seconds <= 0 {
			return CommandResult{Status: "rejected", Reason: "invalid_seconds"}
		}
		ps := c.plan.stages[c.pos]
		room := c.maxGreen(ps.stage) - (ps.green + c.adjust[c.pos])
		if room <= 0 {
			c.intervene("max_green")
			return CommandResult{Status: "rejected", Reason: "max_green"}
		}
		add := math.Min(seconds, room)
		c.adjust[c.pos] += add
		if add < seconds {
			c.intervene("max_green")
			return CommandResult{Status: "accepted", Reason: "capped_at_max_green"}
		}
		return CommandResult{Status: "accepted"}
	case "hold", "goto_stage":
		if c.mode == ModeManual && !manual {
			c.intervene("manual_control")
			return CommandResult{Status: "rejected", Reason: "manual_control"}
		}
	default:
		c.intervene("unknown_action")
		return CommandResult{Status: "rejected", Reason: "unknown_action"}
	}
	if c.off {
		return CommandResult{Status: "rejected", Reason: "signals_off"}
	}
	target := c.cur
	if c.inTrans {
		target = c.to
	}
	if action == "goto_stage" {
		si, ok := c.stageIdx[stage]
		if !ok {
			c.intervene("unknown_stage")
			return CommandResult{Status: "rejected", Reason: "unknown_stage"}
		}
		target = si
	}
	if c.mode != ModeManual {
		c.SetMode(ModeRemote)
	}
	from := c.cur
	if c.inTrans {
		from = c.to
	}
	if !c.permitted(from, target) {
		c.intervene("not_permitted")
		return CommandResult{Status: "rejected", Reason: "not_permitted"}
	}
	c.target = target
	switch {
	case c.inTrans:
		if target != c.to {
			c.intervene("in_transition")
		}
		return CommandResult{Status: "deferred", Reason: "in_transition", AppliesInS: c.transLen - c.elapsed}
	case target == c.cur:
		if c.elapsed >= c.maxGreen(c.cur) {
			c.intervene("max_green")
			return CommandResult{Status: "rejected", Reason: "max_green"}
		}
		return CommandResult{Status: "accepted"}
	case c.elapsed < c.minGreen(c.cur):
		c.intervene("min_green")
		return CommandResult{Status: "deferred", Reason: "min_green", AppliesInS: c.minGreen(c.cur) - c.elapsed}
	}
	return CommandResult{Status: "accepted"}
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
		if c.inTrans {
			remaining := c.transLen - c.elapsed
			if dt < remaining {
				c.elapsed += dt
				dt = 0
				break
			}
			dt -= math.Max(remaining, 0)
			c.inTrans, c.elapsed = false, 0
			c.cur = c.to
			c.stageStart = simTime - dt
			c.demand[c.cur] = false // served
			if c.local() {
				n := len(c.plan.stages)
				for k := 1; k <= n; k++ {
					c.pos = (c.pos + 1) % n
					if c.pos == 0 {
						c.cycleBoundary(simTime - dt)
					}
					if c.plan.stages[c.pos].stage == c.cur {
						break
					}
				}
				c.setPlanStage()
			}
			continue
		}
		var remaining float64
		if c.local() {
			remaining = c.plan.stages[c.pos].green + c.adjust[c.pos] - c.elapsed
		} else {
			// Remote/manual: move when a different stage is requested and
			// minimum green has run; never beyond maximum green.
			minG, maxG := c.minGreen(c.cur), c.maxGreen(c.cur)
			switch {
			case c.target != c.cur && c.elapsed >= minG:
				remaining = 0
			case c.target != c.cur:
				remaining = minG - c.elapsed
			default:
				remaining = maxG - c.elapsed
			}
		}
		if dt < remaining {
			c.elapsed += dt
			dt = 0
			break
		}
		dt -= math.Max(remaining, 0)
		c.elapsed += math.Max(remaining, 0)
		if !c.local() {
			if c.target == c.cur {
				// Maximum green reached while held: advance as the plan would.
				c.intervene("max_green")
				c.target = c.nextInPlan(c.cur)
			}
			c.to = c.target
			c.transLen = c.transition(c.cur, c.to)
		}
		c.inTrans, c.elapsed = true, 0
	}
	prev := string(c.state)
	c.render()
	return string(c.state), string(c.state) != prev
}

// cycleBoundary applies plan changes and offset correction at the start of a
// cycle. Corrections are spread over cycles, at most 20% of the cycle each,
// and never shorten a stage below its minimum green (CTL-02).
func (c *Controller) cycleBoundary(t float64) {
	want := ""
	if c.sched != nil {
		want = c.sched.PlanAt(t)
	}
	if c.forcedPlan != "" {
		want = c.forcedPlan
	}
	{
		if want != "" && want != c.plan.id {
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
	if c.off {
		for i := range c.state {
			c.state[i] = c.darkChar
		}
		return
	}
	cur, next := c.cur, c.to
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
			if c.elapsed < c.endDur(g) {
				c.state[i] = 'y'
			} else {
				c.state[i] = 'r'
			}
		case inNext && c.timing.RedAmberS > 0 && c.elapsed >= c.transLen-c.timing.RedAmberS:
			c.state[i] = 'u'
		default:
			c.state[i] = 'r'
		}
	}
}

// Status returns the current controller status.
func (c *Controller) Status() Status {
	p := c.plan
	stage := c.in.Stages[c.cur].ID
	cs := math.Mod(c.now-p.offset, p.cycle)
	if cs < 0 {
		cs += p.cycle
	}
	st := Status{
		TLID: c.in.TLID, State: string(c.state), Stage: stage, StageElapsed: c.now - c.stageStart,
		InTransition: c.inTrans, Plan: p.id, CycleS: p.cycle, CycleSecond: cs, Mode: c.mode,
	}
	if c.off {
		st.Mode = "off"
	}
	if c.inTrans {
		st.NextStage = c.in.Stages[c.to].ID
	}
	return st
}

// State returns the current SUMO state string.
func (c *Controller) State() string { return string(c.state) }

// Warnings returns adjustments made while building plans.
func (c *Controller) Warnings() []string { return c.warnings }

// StageLimits returns a stage's effective minimum and maximum green.
func (c *Controller) StageLimits(stageID string) (minG, maxG float64, ok bool) {
	i, ok := c.stageIdx[stageID]
	if !ok {
		return 0, 0, false
	}
	return c.minGreen(i), c.maxGreen(i), true
}

// Timing returns the controller's resolved timing.
func (c *Controller) Timing() Timing { return c.timing }

// StageIndex returns a stage's index.
func (c *Controller) StageIndex(id string) (int, bool) {
	i, ok := c.stageIdx[id]
	return i, ok
}

// Interstage returns the interstage time between two stages (INT-06).
func (c *Controller) Interstage(a, b int) float64 { return c.transition(a, b) }
