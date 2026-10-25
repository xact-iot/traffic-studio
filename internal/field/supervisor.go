package field

import "sync"

// Supervisor sits between control strategies and an adapter (SIG-02). The
// controllers themselves enforce signal safety (amber, all-red, minimum and
// maximum greens, permitted moves); the supervisor adds the rules that
// concern the strategy: unknown sites, stages and unsupported actions are
// refused, commands are rate limited, and a strategy that stops talking loses
// control to the local plan. Every command and outcome is recorded.
type Supervisor struct {
	Inner Adapter
	// MinIntervalS is the minimum time between commands to one site,
	// release excepted.
	MinIntervalS float64
	// TimeoutS returns a site to its local plan when the strategy has not
	// commanded it for this long. 0 disables the watchdog.
	TimeoutS float64

	mu      sync.Mutex
	sites   map[string]Site
	last    map[string]float64 // last accepted command time per site
	control map[string]string  // site -> source holding remote control
	counts  map[string]int
	log     []AuditEntry
	now     float64
}

// AuditEntry records one command (AUD-01).
type AuditEntry struct {
	Time    float64 `json:"time"`
	Source  string  `json:"source"`
	Command Command `json:"command"`
	Result  Result  `json:"result"`
}

const auditKeep = 2000

func NewSupervisor(inner Adapter) *Supervisor {
	s := &Supervisor{Inner: inner, MinIntervalS: 1, TimeoutS: 15, sites: map[string]Site{},
		last: map[string]float64{}, control: map[string]string{}, counts: map[string]int{}}
	for _, site := range inner.Sites() {
		s.sites[site.ID] = site
	}
	return s
}

func (s *Supervisor) Sites() []Site { return s.Inner.Sites() }

// Snapshot also runs the watchdog at the snapshot time.
func (s *Supervisor) Snapshot() Snapshot {
	snap := s.Inner.Snapshot()
	s.Check(snap.Time)
	return snap
}

func (s *Supervisor) Command(cmd Command) Result { return s.CommandFrom("", cmd) }

// CommandFrom applies a command from a named source (an adapter ID, or a
// user for manual control).
func (s *Supervisor) CommandFrom(source string, cmd Command) Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.check(cmd)
	if r.Status == "" {
		r = s.Inner.Command(cmd)
		if r.Status != "rejected" {
			s.last[cmd.Site] = s.now
			switch cmd.Action {
			case Release, Fallback:
				delete(s.control, cmd.Site)
			default:
				s.control[cmd.Site] = source
			}
		}
	}
	if r.Status == "rejected" {
		s.counts[r.Reason]++
	}
	s.record(source, cmd, r)
	return r
}

func (s *Supervisor) check(cmd Command) Result {
	site, ok := s.sites[cmd.Site]
	if !ok {
		return rejected("unknown_site")
	}
	if !supports(site.Capabilities, cmd.Action) {
		return rejected("unsupported")
	}
	if cmd.Action == GotoStage && !contains(site.Stages, cmd.Stage) {
		return rejected("unknown_stage")
	}
	if cmd.Action == SetPlan && !contains(site.Plans, cmd.Plan) {
		return rejected("unknown_plan")
	}
	if cmd.Action != Release && cmd.Action != Fallback {
		if t, ok := s.last[cmd.Site]; ok && s.now-t < s.MinIntervalS {
			return rejected("rate_limited")
		}
	}
	return Result{}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Record adds a command applied outside the supervisor (manual control)
// to the audit log.
func (s *Supervisor) Record(source string, cmd Command, r Result) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record(source, cmd, r)
	if r.Status != "rejected" {
		delete(s.control, cmd.Site) // a user took over from any strategy
	}
}

func (s *Supervisor) record(source string, cmd Command, r Result) {
	s.log = append(s.log, AuditEntry{Time: s.now, Source: source, Command: cmd, Result: r})
	if len(s.log) > auditKeep {
		s.log = append(s.log[:0:0], s.log[len(s.log)-auditKeep:]...)
	}
}

// Check advances the supervisor clock and runs the watchdog.
func (s *Supervisor) Check(now float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
	if s.TimeoutS <= 0 {
		return
	}
	for site, source := range s.control {
		if now-s.last[site] < s.TimeoutS {
			continue
		}
		cmd := Command{Site: site, Action: Fallback}
		r := s.Inner.Command(cmd)
		delete(s.control, site)
		s.counts["strategy_timeout"]++
		s.record("supervisor", cmd, Result{Status: r.Status, Reason: "strategy_timeout: " + source})
	}
}

// Audit returns the recorded commands, oldest first.
func (s *Supervisor) Audit() []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]AuditEntry(nil), s.log...)
}

// Refusals counts rejected commands and watchdog actions by reason.
func (s *Supervisor) Refusals() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int, len(s.counts))
	for k, v := range s.counts {
		out[k] = v
	}
	return out
}

// Controlled returns the source holding remote control of each site.
func (s *Supervisor) Controlled() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.control))
	for k, v := range s.control {
		out[k] = v
	}
	return out
}
