package field

import (
	"sort"

	"traffic-studio/internal/model"
	"traffic-studio/internal/signal"
)

// UG405 is a scripted stand-in for a UTMC UG405 outstation, used to prove
// that strategies and the supervisor work against field semantics before a
// real SNMP implementation exists. It models what differs from simulation:
//
//   - stage control by force bits that must be refreshed (control bit
//     timeout), otherwise the controller reverts to its local plan;
//   - no extend or plan selection over the interface;
//   - a communications latency before commands take effect.
//
// Each site is backed by a virtual controller representing the street
// controller. Advance moves its clock.
type UG405 struct {
	RefreshS float64 // control bit timeout
	LatencyS float64

	now     float64
	sites   []Site
	ctrls   map[string]*signal.Controller
	force   map[string]*forceBit
	pending []pendingCmd
}

type forceBit struct {
	stage    string // "" = hold current
	lastSeen float64
}

type pendingCmd struct {
	at  float64
	cmd Command
}

// NewUG405 creates the fake with one outstation per intersection.
func NewUG405(inters []model.Intersection, timing signal.Timing, start float64) (*UG405, error) {
	u := &UG405{RefreshS: 5, LatencyS: 1, now: start, ctrls: map[string]*signal.Controller{}, force: map[string]*forceBit{}}
	for i := range inters {
		in := &inters[i]
		c, err := signal.NewController(in, timing, nil, start)
		if err != nil {
			return nil, err
		}
		u.ctrls[in.ID] = c
		site := Site{ID: in.ID, Name: in.Name}
		for _, st := range in.Stages {
			site.Stages = append(site.Stages, st.ID)
		}
		for _, d := range in.Detectors {
			site.Detectors = append(site.Detectors, d.ID)
		}
		u.sites = append(u.sites, site)
	}
	sort.Slice(u.sites, func(i, j int) bool { return u.sites[i].ID < u.sites[j].ID })
	return u, nil
}

func (u *UG405) caps() Capabilities {
	return Capabilities{StageControl: true, Hold: true, CommandRefreshS: u.RefreshS, LatencyS: u.LatencyS}
}

func (u *UG405) Sites() []Site {
	out := make([]Site, len(u.sites))
	for i, s := range u.sites {
		s.Capabilities = u.caps()
		out[i] = s
	}
	return out
}

func (u *UG405) Snapshot() Snapshot {
	snap := Snapshot{Time: u.now}
	for _, s := range u.sites {
		snap.Signals = append(snap.Signals, stateOf(s.ID, u.ctrls[s.ID]))
	}
	return snap
}

// Command queues a command; it takes effect after the latency. Validation
// that an outstation does locally (unknown stage) is immediate.
func (u *UG405) Command(cmd Command) Result {
	c := u.ctrls[cmd.Site]
	if c == nil {
		return rejected("unknown_site")
	}
	if !supports(u.caps(), cmd.Action) {
		return rejected("unsupported")
	}
	if cmd.Action == GotoStage && !hasStage(u.sites, cmd.Site, cmd.Stage) {
		return rejected("unknown_stage")
	}
	u.pending = append(u.pending, pendingCmd{at: u.now + u.LatencyS, cmd: cmd})
	return Result{Status: "deferred", Reason: "latency", AppliesInS: u.LatencyS}
}

func hasStage(sites []Site, site, stage string) bool {
	for _, s := range sites {
		if s.ID == site {
			for _, id := range s.Stages {
				if id == stage {
					return true
				}
			}
		}
	}
	return false
}

// Advance moves the outstations to time t.
func (u *UG405) Advance(t float64) {
	u.now = t
	keep := u.pending[:0]
	for _, p := range u.pending {
		if p.at > t {
			keep = append(keep, p)
			continue
		}
		switch p.cmd.Action {
		case Release, Fallback:
			delete(u.force, p.cmd.Site)
			u.ctrls[p.cmd.Site].Command(Release, "", "", 0)
		case GotoStage:
			u.force[p.cmd.Site] = &forceBit{stage: p.cmd.Stage, lastSeen: t}
		case Hold:
			u.force[p.cmd.Site] = &forceBit{lastSeen: t}
		}
	}
	u.pending = keep
	for site, f := range u.force {
		c := u.ctrls[site]
		if t-f.lastSeen > u.RefreshS {
			// Control bit timed out: the outstation reverts to local control.
			delete(u.force, site)
			c.Command("fallback", "", "", 0)
			continue
		}
		if f.stage == "" {
			c.Command(Hold, "", "", 0)
		} else {
			c.Command(GotoStage, f.stage, "", 0)
		}
	}
	for _, c := range u.ctrls {
		c.Advance(t)
	}
}
