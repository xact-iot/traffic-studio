package signal

import (
	"math"
	"math/rand"
	"testing"
)

// monitor checks the signal safety rules on a finely sampled state sequence:
// green ends only through amber of exactly the amber time, and no group gains
// green within the all-red time after the last amber ended.
type monitor struct {
	t          *testing.T
	groups     [][]int
	timing     Timing
	prev       []byte
	amberStart []float64
	lastRed    float64
	step       float64
}

func newMonitor(t *testing.T, c *Controller, timing Timing, step float64) *monitor {
	m := &monitor{t: t, timing: timing, step: step, lastRed: -1e9}
	for _, g := range c.in.SignalGroups {
		m.groups = append(m.groups, g.Links)
	}
	m.prev = make([]byte, len(m.groups))
	m.amberStart = make([]float64, len(m.groups))
	for g := range m.groups {
		m.prev[g] = m.aspect(c.State(), g)
	}
	return m
}

func (m *monitor) aspect(state string, g int) byte {
	switch state[m.groups[g][0]] {
	case 'G', 'g':
		return 'G'
	case 'y':
		return 'y'
	}
	return 'r'
}

func (m *monitor) observe(tm float64, state string) {
	for g := range m.groups {
		a := m.aspect(state, g)
		if a == m.prev[g] {
			continue
		}
		switch {
		case m.prev[g] == 'G' && a == 'y':
			m.amberStart[g] = tm
		case m.prev[g] == 'G' && a == 'r':
			m.t.Fatalf("group %d green to red without amber at %.2f", g, tm)
		case m.prev[g] == 'y' && a == 'r':
			if d := tm - m.amberStart[g]; math.Abs(d-m.timing.AmberS) > 2*m.step {
				m.t.Fatalf("group %d amber lasted %.2f s at %.2f", g, d, tm)
			}
			m.lastRed = tm
		case m.prev[g] == 'r' && a == 'G':
			if tm-m.lastRed < m.timing.AllRedS-2*m.step {
				m.t.Fatalf("group %d green %.2f s after amber ended", g, tm-m.lastRed)
			}
		case m.prev[g] == 'y' && a == 'G':
			m.t.Fatalf("group %d amber to green at %.2f", g, tm)
		}
		m.prev[g] = a
	}
}

// TestRandomCommandsStaySafe sends random stage commands and checks that the
// safety rules and minimum/maximum greens hold whatever is requested.
func TestRandomCommandsStaySafe(t *testing.T) {
	net := fixture(t)
	rng := rand.New(rand.NewSource(7))
	for _, id := range net.TLOrder {
		in, err := Convert(net, id)
		if err != nil || len(in.Stages) < 2 {
			continue
		}
		timing := Timing{AmberS: 4, AllRedS: 2, MinGreenS: 7}
		c, _ := NewController(&in, timing, nil, 0)
		step := 0.1
		m := newMonitor(t, c, timing, step)
		stageStart, lastStage, wasTrans := 0.0, c.Status().Stage, false
		for tm := step; tm < 1200; tm += step {
			if rng.Float64() < 0.01 {
				switch rng.Intn(10) {
				case 0:
					c.Command("release", "", "", 0)
				case 1:
					c.Command("hold", "", "", 0)
				default:
					c.Command("goto_stage", in.Stages[rng.Intn(len(in.Stages))].ID, "", 0)
				}
			}
			state, _ := c.Advance(tm)
			m.observe(tm, state)
			st := c.Status()
			if st.InTransition && !wasTrans && c.Mode() == ModeRemote {
				if g := tm - stageStart; g < c.minGreen(c.cur)-2*step {
					t.Fatalf("%s left %s after %.1f s green (minimum %.0f)", id, st.Stage, g, c.minGreen(c.cur))
				}
			}
			wasTrans = st.InTransition
			if st.Stage != lastStage {
				// A stage is left only through a transition, so its green
				// lasted at least minimum green.
				stageStart, lastStage = tm, st.Stage
			}
			if !st.InTransition && c.Mode() == ModeRemote {
				if g := tm - stageStart; g > DefaultMaxGreenS+1 {
					t.Fatalf("%s held %s for %.1f s beyond maximum green", id, st.Stage, g)
				}
			}
		}
		if c.Interventions()["min_green"] == 0 {
			t.Errorf("%s: random commands should have hit minimum green", id)
		}
	}
}

func TestCommandRules(t *testing.T) {
	net := fixture(t)
	in, _ := Convert(net, "21320956")
	c, _ := NewController(&in, za, nil, 0)
	c.Advance(2) // S1 green for 2 s (minimum 5)

	if r := c.Command("goto_stage", "nope", "", 0); r.Status != "rejected" || r.Reason != "unknown_stage" {
		t.Fatalf("unknown stage: %+v", r)
	}
	r := c.Command("goto_stage", "S3", "", 0)
	if r.Status != "deferred" || r.Reason != "min_green" || math.Abs(r.AppliesInS-3) > 1e-9 {
		t.Fatalf("move before minimum green must be deferred: %+v", r)
	}
	if c.Mode() != ModeRemote {
		t.Fatal("a stage command takes remote control")
	}
	c.Advance(4.9)
	if c.Status().InTransition {
		t.Fatal("left S1 before minimum green")
	}
	c.Advance(5.1)
	if st := c.Status(); !st.InTransition || st.NextStage != "S3" {
		t.Fatalf("expected transition to S3 once minimum green ran: %+v", st)
	}
	c.Advance(5.1 + 5.1)
	if st := c.Status(); st.Stage != "S3" || st.InTransition {
		t.Fatalf("expected S3: %+v", st)
	}

	// Hold: stays until maximum green, then moves on as the plan would.
	c.Command("hold", "", "", 0)
	c.Advance(10.2 + DefaultMaxGreenS - 1)
	if c.Status().Stage != "S3" || c.Status().InTransition {
		t.Fatal("hold released early")
	}
	c.Advance(10.2 + DefaultMaxGreenS + 0.5)
	if !c.Status().InTransition || c.Interventions()["max_green"] == 0 {
		t.Fatalf("maximum green must end a hold: %+v %v", c.Status(), c.Interventions())
	}

	// Prohibited moves are refused.
	in2, _ := Convert(net, "21320956")
	in2.Transitions = map[string][]string{"S1": {"S2"}, "S2": {"S3"}, "S3": {"S4"}, "S4": {"S1"}}
	c2, _ := NewController(&in2, za, nil, 0)
	c2.Advance(10)
	if r := c2.Command("goto_stage", "S3", "", 0); r.Status != "rejected" || r.Reason != "not_permitted" {
		t.Fatalf("prohibited move: %+v", r)
	}
	if r := c2.Command("goto_stage", "S2", "", 0); r.Status != "accepted" {
		t.Fatalf("permitted move: %+v", r)
	}

	// Release returns to the plan from the current stage.
	if r := c2.Command("release", "", "", 0); r.Status != "accepted" || c2.Mode() != ModeNormal {
		t.Fatalf("release: %+v %s", r, c2.Mode())
	}
	for tm := 10.0; tm < 400; tm += 0.5 {
		c2.Advance(tm)
	}
	if c2.Status().CycleS != 94 {
		t.Fatal("plan should be running again")
	}
}

func TestExtendAndPlanSelect(t *testing.T) {
	net := fixture(t)
	in, _ := Convert(net, "21320956")
	in.Plans = append(in.Plans, in.Plans[0])
	in.Plans[1].ID = "P2"
	in.Plans[1].Stages[0].GreenS = 20
	c, _ := NewController(&in, za, nil, 0)
	c.Advance(10)
	if r := c.Command("extend", "", "", 5); r.Status != "accepted" {
		t.Fatalf("extend: %+v", r)
	}
	c.Advance(33)
	if c.Status().InTransition {
		t.Fatal("extended green should still be running at 33 s")
	}
	c.Advance(36.5)
	if !c.Status().InTransition {
		t.Fatal("extended green should end at 36 s")
	}
	if r := c.Command("extend", "", "", 1); r.Status != "rejected" {
		t.Fatalf("extend during a transition: %+v", r)
	}
	if r := c.Command("set_plan", "", "P9", 0); r.Status != "rejected" {
		t.Fatalf("unknown plan: %+v", r)
	}
	if r := c.Command("set_plan", "", "P2", 0); r.Status != "accepted" {
		t.Fatalf("set plan: %+v", r)
	}
	for tm := 37.0; tm < 500; tm += 0.5 {
		c.Advance(tm)
	}
	if st := c.Status(); st.Plan != "P2" {
		t.Fatalf("plan should change at a cycle boundary: %+v", st)
	}
}

func TestSignalsOff(t *testing.T) {
	net := fixture(t)
	in, _ := Convert(net, "21320956")
	c, _ := NewController(&in, za, nil, 0)
	c.SetOff(true)
	got, _ := c.Advance(3)
	for _, ch := range got {
		if ch != 'O' {
			t.Fatalf("signals off should be dark: %s", got)
		}
	}
	if c.Status().Mode != "off" {
		t.Fatal("status mode")
	}
	if r := c.Command("goto_stage", "S2", "", 0); r.Status != "rejected" {
		t.Fatal("commands refused while off")
	}
	c.SetOff(false)
	if got, _ := c.Advance(4); got[3] != 'G' {
		t.Fatalf("back on: %s", got)
	}
}

func TestIntergreenAndGroupAmber(t *testing.T) {
	net := fixture(t)
	in, _ := Convert(net, "21320956")
	base, _ := NewController(&in, za, nil, 0)
	before := base.Status().CycleS
	// S1 -> S2: groups of S1 that end; make one end with a 6 s amber and
	// require 9 s before S2's starting groups.
	// Find consecutive plan stages where one group ends and another starts.
	var ending, starting string
	var a, b, k int
	ps := in.Plans[0].Stages
	for k = range ps {
		sa, sb := in.StageByID(ps[k].Stage), in.StageByID(ps[(k+1)%len(ps)].Stage)
		ending, starting = "", ""
		for _, g := range sa.Groups {
			if !contains(sb.Groups, g) {
				ending = g
			}
		}
		for _, g := range sb.Groups {
			if !contains(sa.Groups, g) {
				starting = g
			}
		}
		if ending != "" && starting != "" {
			a, b = k, (k+1)%len(ps)
			break
		}
	}
	for i := range in.SignalGroups {
		if in.SignalGroups[i].ID == ending {
			in.SignalGroups[i].AmberS = 6
		}
	}
	in.Intergreens = map[string]map[string]float64{ending: {starting: 9}}
	c, err := NewController(&in, za, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ia, ib := c.stageIdx[ps[a].Stage], c.stageIdx[ps[b].Stage]
	if got := c.transition(ia, ib); got != 9 {
		t.Fatalf("interstage %.1f, want the 9 s intergreen", got)
	}
	if c.Status().CycleS <= before {
		t.Fatal("cycle should lengthen")
	}
	// The ending group shows amber for 6 s.
	gi := c.groupIdx[ending]
	link := in.SignalGroups[gi].Links[0]
	// Run to the end of stage a's green, then check the amber.
	end := 0.0
	for tm := 0.1; tm < 400; tm += 0.1 {
		c.Advance(tm)
		if st := c.Status(); st.InTransition && st.Stage == ps[a].Stage && st.NextStage == ps[b].Stage {
			end = tm
			break
		}
	}
	if st, _ := c.Advance(end + 5.4); st[link] != 'y' {
		t.Fatalf("amber should last 6 s: %c", st[link])
	}
	if st, _ := c.Advance(end + 6.2); st[link] != 'r' {
		t.Fatalf("amber should end after 6 s: %c", st[link])
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// TestDemandDependentStage: a demand-dependent stage is skipped until its
// detector calls it, then runs once (SIG-04).
func TestDemandDependentStage(t *testing.T) {
	net := fixture(t)
	in, _ := Convert(net, "21320956")
	in.Stages[1].DemandDependent = true
	in.Stages[1].DemandDetectors = []string{"D1"}
	c, _ := NewController(&in, za, nil, 0)
	seen := func(from, to float64) map[string]bool {
		out := map[string]bool{}
		for tm := from; tm < to; tm += 0.5 {
			c.Advance(tm)
			out[c.Status().Stage] = true
		}
		return out
	}
	if s := seen(0.5, 300); s[in.Stages[1].ID] {
		t.Fatal("uncalled demand-dependent stage ran")
	}
	c.Detect("D1")
	if s := seen(300, 420); !s[in.Stages[1].ID] {
		t.Fatal("called stage did not run within a cycle")
	}
	if s := seen(420, 700); s[in.Stages[1].ID] {
		t.Fatal("stage ran again without a new call")
	}
}
