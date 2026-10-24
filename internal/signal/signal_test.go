package signal

import (
	"compress/gzip"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
)

func fixture(t testing.TB) *sumonet.Network {
	t.Helper()
	f, err := os.Open("../../testdata/networks/rondebosch/network.net.xml.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, _ := gzip.NewReader(f)
	n, err := sumonet.Read(gz)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

var za = Timing{AmberS: 4, AllRedS: 1, MinGreenS: 5}

func TestConvertProtectedTurnProgram(t *testing.T) {
	net := fixture(t)
	in, err := Convert(net, "21320956")
	if err != nil {
		t.Fatal(err)
	}
	// rrrGGGgrrrGg / rrryyygrrryg / rrrrrrGrrrrG / rrrrrryrrrry / GGgrrrrGGgrr / ...
	if len(in.SignalGroups) != 4 || len(in.Stages) != 4 {
		t.Fatalf("groups %d stages %d", len(in.SignalGroups), len(in.Stages))
	}
	p := in.Plans[0]
	greens := []float64{}
	for _, s := range p.Stages {
		greens = append(greens, s.GreenS)
	}
	if len(greens) != 4 || greens[0] != 31 || greens[1] != 6 || greens[2] != 31 || greens[3] != 6 {
		t.Fatalf("greens %v", greens)
	}
	if in.Stages[0].GreenState != "rrrGGGgrrrGg" || in.Stages[1].GreenState != "rrrrrrGrrrrG" {
		t.Fatalf("green states %q %q", in.Stages[0].GreenState, in.Stages[1].GreenState)
	}
	if err := Validate(&in); err != nil {
		t.Fatal(err)
	}
}

func TestConvertAllFixturePrograms(t *testing.T) {
	net := fixture(t)
	for _, id := range net.TLOrder {
		in, err := Convert(net, id)
		if err != nil {
			t.Logf("%s not converted: %v", id, err)
			continue
		}
		if err := Validate(&in); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if _, err := NewController(&in, za, nil, 25200); err != nil {
			t.Fatalf("%s controller: %v", id, err)
		}
	}
}

func TestControllerReproducesImportedSequence(t *testing.T) {
	net := fixture(t)
	in, _ := Convert(net, "21320956")
	c, err := NewController(&in, za, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	expect := []struct {
		at    float64
		state string
	}{
		{0.5, "rrrGGGgrrrGg"},  // stage 1
		{31.5, "rrryyygrrryg"}, // amber for groups ending, turn group stays green
		{35.5, "rrrrrrgrrrrg"}, // all-red for the ending groups
		{36.5, "rrrrrrGrrrrG"}, // stage 2: protected turns
		{42.5, "rrrrrryrrrry"},
		{46.5, "rrrrrrrrrrrr"},
		{47.5, "GGgrrrrGGgrr"}, // stage 3
	}
	for _, e := range expect {
		got, _ := c.Advance(e.at)
		if got != e.state {
			t.Fatalf("at %.1f s: got %s want %s", e.at, got, e.state)
		}
	}
	if st := c.Status(); st.CycleS != 94 || st.Stage != "S3" {
		t.Fatalf("status %+v (cycle = 31+6+31+6 greens + 4×(4 amber + 1 all-red))", st)
	}
}

// TestSafetyProperties samples the controller finely over many cycles and
// checks every group that loses green shows amber for exactly the amber time,
// and that no group gains green until the all-red after the last ending amber.
func TestSafetyProperties(t *testing.T) {
	net := fixture(t)
	for _, id := range net.TLOrder {
		in, err := Convert(net, id)
		if err != nil {
			continue
		}
		timing := Timing{AmberS: 4, AllRedS: 2, MinGreenS: 5}
		c, err := NewController(&in, timing, nil, 1000)
		if err != nil {
			t.Fatal(err)
		}
		class := func(ch byte) byte {
			switch ch {
			case 'G', 'g':
				return 'G'
			case 'y':
				return 'y'
			}
			return 'r'
		}
		aspect := func(state string, g int) byte {
			links := in.SignalGroups[g].Links
			a := class(state[links[0]])
			for _, l := range links[1:] {
				if class(state[l]) != a {
					t.Fatalf("%s group %d links disagree in %s", id, g, state)
				}
			}
			return a
		}
		ng := len(in.SignalGroups)
		prev := make([]byte, ng)
		amberStart := make([]float64, ng)
		lastRed := -1e9 // time the most recent amber ended
		step := 0.05
		state := c.State()
		for g := 0; g < ng; g++ {
			prev[g] = aspect(state, g)
		}
		for tm := 1000 + step; tm < 1000+600; tm += step {
			state, _ = c.Advance(tm)
			for g := 0; g < ng; g++ {
				a := aspect(state, g)
				if a == prev[g] {
					continue
				}
				switch {
				case prev[g] == 'G' && a == 'y':
					amberStart[g] = tm
				case prev[g] == 'G' && a == 'r':
					t.Fatalf("%s group %d went green to red without amber at %.2f", id, g, tm)
				case prev[g] == 'y' && a == 'r':
					if d := tm - amberStart[g]; math.Abs(d-timing.AmberS) > 2*step {
						t.Fatalf("%s group %d amber lasted %.2f s", id, g, d)
					}
					lastRed = tm
				case prev[g] == 'r' && a == 'G':
					if tm-lastRed < timing.AllRedS-2*step {
						t.Fatalf("%s group %d got green %.2f s after the last amber ended (all-red %.0f s)", id, g, tm-lastRed, timing.AllRedS)
					}
				case prev[g] == 'y' && a == 'G':
					t.Fatalf("%s group %d went amber to green", id, g)
				}
				prev[g] = a
			}
		}
	}
}

func TestRedAmber(t *testing.T) {
	net := fixture(t)
	in, _ := Convert(net, "21320956")
	c, _ := NewController(&in, Timing{AmberS: 3, AllRedS: 2, RedAmberS: 2, MinGreenS: 5}, nil, 0)
	if got, _ := c.Advance(31 + 3 + 0.5); strings.ContainsRune(got, 'u') {
		t.Fatalf("red-amber must not start before the all-red period: %s", got)
	}
	// Stage 2 adds groups only after stage 1's other groups end; red-amber
	// shows on the entering group during the last 2 s of the interstage.
	c2, _ := NewController(&in, Timing{AmberS: 3, AllRedS: 2, RedAmberS: 2, MinGreenS: 5}, nil, 0)
	// S1 0-31, transition 31-36, S2 36-42, transition 42-47: amber 42-45, then
	// all-red 45-47 during which the entering groups show red-amber.
	got, _ := c2.Advance(45.5)
	if !strings.ContainsRune(got, 'u') {
		t.Fatalf("expected red-amber for entering groups, got %s", got)
	}
}

func TestMinimumGreenEnforced(t *testing.T) {
	net := fixture(t)
	in, _ := Convert(net, "21320956")
	in.Plans[0].Stages[1].GreenS = 2
	c, err := NewController(&in, za, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Warnings()) == 0 || c.plan.stages[1].green != 5 {
		t.Fatalf("green below minimum must be raised: %v %+v", c.Warnings(), c.plan.stages[1])
	}
}

func TestSchedulerPlanChangeConverges(t *testing.T) {
	net := fixture(t)
	in, _ := Convert(net, "21320956")
	p2 := in.Plans[0]
	p2.ID, p2.Name, p2.OffsetS = "P2", "Peak", 40
	p2.Stages = append([]model.PlanStage(nil), p2.Stages...)
	p2.Stages[0].GreenS, p2.Stages[2].GreenS = 41, 41
	in.Plans = append(in.Plans, p2)
	in.Schedule = []model.ScheduleEntry{
		{DayTypes: []string{"weekday"}, Start: "00:00", Plan: "P1"},
		{DayTypes: []string{"weekday"}, Start: "07:30", Plan: "P2"},
	}
	sched, err := NewScheduler(in.Schedule, time.Time{}, "weekday", NewCalendar("za"))
	if err != nil {
		t.Fatal(err)
	}
	start := 7*3600 + 20*60.0
	c, err := NewController(&in, za, sched, start)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status().Plan != "P1" {
		t.Fatal("P1 before 07:30")
	}
	minSeen := math.Inf(1)
	var stageStart float64
	lastStage := c.Status().Stage
	for tm := start; tm < start+3600; tm += 0.1 {
		c.Advance(tm)
		st := c.Status()
		if st.Stage != lastStage || st.InTransition {
			if st.Stage != lastStage {
				lastStage, stageStart = st.Stage, tm
			}
		}
		if st.InTransition && stageStart > 0 {
			if g := tm - stageStart; g < minSeen {
				minSeen = g
			}
			stageStart = 0
		}
	}
	st := c.Status()
	if st.Plan != "P2" {
		t.Fatalf("expected P2 after 07:30, got %s", st.Plan)
	}
	if math.Abs(st.CycleSecond-math.Mod(c.now-c.cycleStart, st.CycleS)) > 0.2 {
		t.Fatalf("cycle not aligned to the P2 offset: cycle second %.2f, since cycle start %.2f", st.CycleSecond, c.now-c.cycleStart)
	}
	if minSeen < za.MinGreenS-0.15 {
		t.Fatalf("offset correction cut a green to %.2f s, below the %0.f s minimum", minSeen, za.MinGreenS)
	}
}

func TestScheduler(t *testing.T) {
	entries := []model.ScheduleEntry{
		{DayTypes: []string{"weekday"}, Start: "06:00", Plan: "AM"},
		{DayTypes: []string{"weekday"}, Start: "09:00", Plan: "OFF"},
		{DayTypes: []string{"weekday"}, Start: "16:00", Plan: "PM"},
		{DayTypes: []string{"weekday"}, Start: "19:00", Plan: "NIGHT"},
		{DayTypes: []string{"saturday", "sunday", "holiday"}, Start: "00:00", Plan: "WEEKEND"},
	}
	// Monday 2026-08-10 is a public holiday (Women's Day observed).
	s, _ := NewScheduler(entries, time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC), "", NewCalendar("za"))
	if got := s.PlanAt(8 * 3600); got != "WEEKEND" {
		t.Fatalf("holiday Monday must use the weekend/holiday plan, got %s", got)
	}
	if got := s.PlanAt(86400 + 8*3600); got != "AM" { // Tuesday
		t.Fatalf("Tuesday 08:00: %s", got)
	}
	if got := s.PlanAt(86400 + 3*3600); got != "NIGHT" { // before 06:00 carries over
		t.Fatalf("Tuesday 03:00: %s", got)
	}
	ws, _ := NewScheduler(entries, time.Time{}, "weekday", nil)
	if got := ws.PlanAt(17 * 3600); got != "PM" {
		t.Fatalf("weekday 17:00: %s", got)
	}
}

func TestSouthAfricanHolidays(t *testing.T) {
	got := map[string]string{}
	for _, h := range SouthAfricanHolidays(2026) {
		got[h.Date] = h.Name
	}
	want := []string{"2026-01-01", "2026-03-21", "2026-04-03", "2026-04-06", "2026-04-27", "2026-05-01", "2026-06-16", "2026-08-09", "2026-08-10", "2026-09-24", "2026-12-16", "2026-12-25", "2026-12-26"}
	for _, d := range want {
		if _, ok := got[d]; !ok {
			t.Errorf("missing %s", d)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d holidays: %v", len(got), got)
	}
	for year, date := range map[int]string{2024: "2024-03-31", 2025: "2025-04-20", 2026: "2026-04-05", 2027: "2027-03-28"} {
		if e := Easter(year).Format("2006-01-02"); e != date {
			t.Errorf("Easter %d = %s, want %s", year, e, date)
		}
	}
	cal := NewCalendar("za")
	cal.Added = map[string]string{"2026-11-04": "Local election"}
	cal.Removed = map[string]bool{"2026-12-26": true}
	if cal.DayType(time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)) != "holiday" {
		t.Error("added holiday")
	}
	if cal.DayType(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)) != "saturday" {
		t.Error("removed holiday")
	}
}
