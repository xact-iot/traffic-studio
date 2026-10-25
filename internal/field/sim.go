package field

import (
	"sort"

	"traffic-studio/internal/model"
	"traffic-studio/internal/signal"
)

// Sim fronts the simulation's virtual controllers.
type Sim struct {
	sites   []Site
	bySite  map[string]*signal.Controller
	now     func() float64
	readDet func() []DetectorReading
}

// SimCapabilities: virtual controllers support every stage-level action.
var SimCapabilities = Capabilities{StageControl: true, Hold: true, Extend: true, PlanSelect: true, Detectors: true, Aspects: true}

// NewSim builds the adapter for the controllable intersections in ctrls
// (keyed by TL ID). Sites are identified by intersection ID. detectors may be
// nil when no detector data is available.
func NewSim(inters []model.Intersection, ctrls map[string]*signal.Controller, now func() float64, detectors func() []DetectorReading) *Sim {
	s := &Sim{bySite: map[string]*signal.Controller{}, now: now, readDet: detectors}
	for i := range inters {
		in := &inters[i]
		c := ctrls[in.TLID]
		if c == nil {
			continue
		}
		site := Site{ID: in.ID, Name: in.Name, Capabilities: SimCapabilities}
		for _, st := range in.Stages {
			site.Stages = append(site.Stages, st.ID)
		}
		for _, p := range in.Plans {
			site.Plans = append(site.Plans, p.ID)
		}
		for _, d := range in.Detectors {
			site.Detectors = append(site.Detectors, d.ID)
		}
		s.sites = append(s.sites, site)
		s.bySite[in.ID] = c
	}
	sort.Slice(s.sites, func(i, j int) bool { return s.sites[i].ID < s.sites[j].ID })
	return s
}

func (s *Sim) Sites() []Site { return s.sites }

// Controller returns the virtual controller of a site.
func (s *Sim) Controller(site string) *signal.Controller { return s.bySite[site] }

func (s *Sim) Snapshot() Snapshot {
	snap := Snapshot{Time: s.now()}
	for _, site := range s.sites {
		snap.Signals = append(snap.Signals, stateOf(site.ID, s.bySite[site.ID]))
	}
	if s.readDet != nil {
		snap.Detectors = s.readDet()
	}
	return snap
}

func stateOf(site string, c *signal.Controller) SignalState {
	st := c.Status()
	return SignalState{Site: site, Stage: st.Stage, NextStage: st.NextStage, InTransition: st.InTransition,
		StageElapsed: st.StageElapsed, Mode: st.Mode, Plan: st.Plan, CycleSecond: st.CycleSecond, Comms: true}
}

func (s *Sim) Command(cmd Command) Result {
	c := s.bySite[cmd.Site]
	if c == nil {
		return rejected("unknown_site")
	}
	return c.Command(cmd.Action, cmd.Stage, cmd.Plan, cmd.Seconds)
}
