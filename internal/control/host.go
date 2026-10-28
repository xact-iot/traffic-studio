package control

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"sync"
	"time"

	"traffic-studio/internal/field"
	"traffic-studio/internal/live"
	"traffic-studio/internal/model"
	"traffic-studio/internal/signal"
	"traffic-studio/internal/sumonet"
	"traffic-studio/sdk/go/cap"
)

// HostConfig is what the host needs from a session.
type HostConfig struct {
	Run      *model.Run
	Scenario *model.Scenario
	Inters   []model.Intersection
	Net      *sumonet.Network
	EdgeIdx  map[string]int // normal edge ID -> index used by live.Vehicle.Edge
	Sim      *field.Sim
	Sup      *field.Supervisor
	BeginS   float64
	EndS     float64
	// Vehicles returns the vehicles of the last step.
	Vehicles func() []live.Vehicle
	// Resolve returns the strategy for a controller name other than
	// fixed_time, or an error explaining why it cannot run.
	Resolve func(name string) (Strategy, error)
	Event   func(kind, msg string)
	// Record, if set, opens a recording for a strategy's exchanges.
	Record func(controller string) io.WriteCloser
	// Interventions reports constraint interventions per controller.
	Interventions func(controller string, n int)
}

// MaxRecordedTicks bounds a recording (one hour at 1 s).
const MaxRecordedTicks = 3600

type group struct {
	name     string
	strategy Strategy
	sites    []string // intersection IDs, sorted
	ok       bool     // started successfully
	failed   bool     // in fallback after missed deadlines
	missed   int      // consecutive
	busy     bool     // realtime: a tick is outstanding
	rec      io.WriteCloser
	recTicks int

	totalMissed   int
	interventions int
	latencyMS     float64
}

type result struct {
	g    *group
	tick *cap.Tick
	cmds []cap.Command
	err  error
}

// Host runs the strategies of one session.
type Host struct {
	cfg       HostConfig
	groups    []*group
	bySite    map[string]*group
	inters    map[string]*model.Intersection
	interval  float64
	deadline  time.Duration
	limit     int
	realtime  bool
	gt        bool
	next      float64
	seq       int64
	lastCount map[string]int
	lastCmd   map[string]*cap.CommandResult
	approach  map[int][]string // edge index -> intersections it approaches
	edgeID    []string
	onApp     map[string]map[int]bool // intersection -> vehicle keys on approaches
	aspects   map[string]bool         // sites whose adapter reports aspects
	results   chan result
	wg        sync.WaitGroup
}

// NewHost groups intersections by controller and resolves strategies. It
// fails when an assigned strategy cannot run, so the run is refused with a
// clear reason (FLD-02).
func NewHost(cfg HostConfig) (*Host, error) {
	sc := cfg.Scenario
	h := &Host{cfg: cfg, bySite: map[string]*group{}, inters: map[string]*model.Intersection{},
		interval: sc.Sim.ControlIntervalS, lastCount: map[string]int{}, lastCmd: map[string]*cap.CommandResult{},
		approach: map[int][]string{}, onApp: map[string]map[int]bool{}, results: make(chan result, 64)}
	if h.interval <= 0 {
		h.interval = 1
	}
	h.deadline = time.Duration(sc.Control.DeadlineS * float64(time.Second))
	if h.deadline <= 0 {
		h.deadline = 2 * time.Second
	}
	h.limit = sc.Control.MissedLimit
	if h.limit <= 0 {
		h.limit = 3
	}
	h.realtime = sc.Control.Sync == "realtime"
	h.gt = sc.Observability == "ground_truth"
	controllable := map[string]bool{}
	h.aspects = map[string]bool{}
	for _, s := range cfg.Sim.Sites() {
		controllable[s.ID] = true
		h.aspects[s.ID] = s.Capabilities.Aspects
	}
	byName := map[string]*group{}
	for i := range cfg.Inters {
		in := &cfg.Inters[i]
		h.inters[in.ID] = in
		name := sc.Control.ControllerFor(in.ID)
		if _, native := NativePrograms[name]; name == FixedTime || name == "" || native {
			continue
		}
		if !controllable[in.ID] {
			cfg.Event("control", fmt.Sprintf("%s runs SUMO's own program (%s); %s cannot control it", nameOf(in), in.ConversionError, name))
			continue
		}
		g := byName[name]
		if g == nil {
			s, err := cfg.Resolve(name)
			if err != nil {
				return nil, fmt.Errorf("controller %s: %w", name, err)
			}
			g = &group{name: name, strategy: s}
			byName[name] = g
			h.groups = append(h.groups, g)
		}
		g.sites = append(g.sites, in.ID)
		h.bySite[in.ID] = g
	}
	sort.Slice(h.groups, func(i, j int) bool { return h.groups[i].name < h.groups[j].name })
	if cfg.Net != nil {
		h.edgeID = make([]string, len(cfg.EdgeIdx))
		for id, i := range cfg.EdgeIdx {
			h.edgeID[i] = id
		}
		for _, g := range h.groups {
			sort.Strings(g.sites)
			for _, site := range g.sites {
				seen := map[int]bool{}
				for _, l := range h.inters[site].Links {
					if ei, ok := cfg.EdgeIdx[l.FromEdge]; ok && !seen[ei] {
						seen[ei] = true
						h.approach[ei] = append(h.approach[ei], site)
					}
				}
			}
		}
	}
	return h, nil
}

func nameOf(in *model.Intersection) string {
	if in.Name != "" {
		return in.Name
	}
	return in.TLID
}

// Active reports whether any strategy besides fixed time runs.
func (h *Host) Active() bool { return len(h.groups) > 0 }

// Controllers lists the strategies in use, for the run manifest.
func (h *Host) Controllers() map[string][]string {
	out := map[string][]string{}
	for _, g := range h.groups {
		out[g.name] = g.sites
	}
	return out
}

// Start describes the intersections to each strategy (CTL-07).
func (h *Host) Start(ctx context.Context) {
	for _, g := range h.groups {
		d := h.describe(g)
		if h.cfg.Record != nil {
			g.rec = h.cfg.Record(g.name)
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := g.strategy.Start(cctx, d)
		cancel()
		h.record(g, d, map[string]any{"type": cap.TypeReady, "error": errString(err)})
		if err != nil {
			h.cfg.Event("adapter_error", fmt.Sprintf("%s did not start: %v; its %d intersections run their plans", g.name, err, len(g.sites)))
			continue
		}
		g.ok = true
		h.cfg.Event("adapter_started", fmt.Sprintf("%s controls %d intersections (%s)", g.name, len(g.sites), h.syncName()))
	}
	h.next = h.cfg.BeginS
}

func (h *Host) syncName() string {
	if h.realtime {
		return "real time"
	}
	return "lockstep"
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (h *Host) record(g *group, msg, reply any) {
	if g.rec == nil {
		return
	}
	if _, isTick := msg.(*cap.Tick); isTick {
		if g.recTicks >= MaxRecordedTicks {
			return
		}
		g.recTicks++
	}
	m, _ := json.Marshal(msg)
	r, _ := json.Marshal(reply)
	b, _ := json.Marshal(cap.Record{Msg: m, Reply: r})
	g.rec.Write(append(b, '\n'))
}

// Step runs at every simulation step after SUMO advanced and before the
// controllers do. On a control interval boundary it ticks the strategies;
// in lockstep it waits for them (up to the deadline).
func (h *Host) Step(ctx context.Context, simTime float64) {
	if len(h.groups) == 0 {
		return
	}
	if h.realtime {
		h.drain()
	}
	if simTime+1e-6 < h.next {
		return
	}
	h.next += h.interval
	for h.next <= simTime {
		h.next += h.interval
	}
	h.seq++
	snap := h.cfg.Sup.Snapshot()
	measures := h.measures()
	var pending []*group
	ticks := map[*group]*cap.Tick{}
	for _, g := range h.groups {
		if !g.ok {
			continue
		}
		ticks[g] = h.tick(g, snap, simTime, measures)
		pending = append(pending, g)
	}
	if h.realtime {
		for _, g := range pending {
			if g.busy {
				h.miss(g, ErrDeadline)
				continue
			}
			g.busy = true
			t := ticks[g]
			h.wg.Add(1)
			go func(g *group) {
				defer h.wg.Done()
				cctx, cancel := context.WithTimeout(ctx, time.Duration(float64(h.limit)*h.interval*float64(time.Second))+h.deadline)
				cmds, err := g.strategy.Tick(cctx, t)
				cancel()
				h.results <- result{g: g, tick: t, cmds: cmds, err: err}
			}(g)
		}
		return
	}
	out := make([]result, len(pending))
	var wg sync.WaitGroup
	for i, g := range pending {
		wg.Add(1)
		go func(i int, g *group) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, h.deadline)
			start := time.Now()
			cmds, err := g.strategy.Tick(cctx, ticks[g])
			cancel()
			ms := float64(time.Since(start).Microseconds()) / 1000
			g.latencyMS = 0.9*g.latencyMS + 0.1*ms
			out[i] = result{g: g, tick: ticks[g], cmds: cmds, err: err}
		}(i, g)
	}
	wg.Wait()
	for _, r := range out {
		h.apply(r)
	}
}

func (h *Host) drain() {
	for {
		select {
		case r := <-h.results:
			r.g.busy = false
			h.apply(r)
		default:
			return
		}
	}
}

func (h *Host) miss(g *group, err error) {
	g.missed++
	g.totalMissed++
	if g.missed >= h.limit && !g.failed {
		g.failed = true
		for _, site := range g.sites {
			h.cfg.Sup.CommandFrom("supervisor", field.Command{Site: site, Action: field.Fallback})
		}
		h.cfg.Event("adapter_fallback", fmt.Sprintf("%s missed %d deadlines (%v); its intersections run their fallback plans", g.name, g.missed, err))
	}
}

func (h *Host) apply(r result) {
	g := r.g
	h.record(g, r.tick, cap.Commands{Type: cap.TypeCommands, Seq: r.tick.Seq, Commands: r.cmds})
	if r.err != nil {
		h.miss(g, r.err)
		return
	}
	g.missed = 0
	if g.failed {
		g.failed = false
		h.cfg.Event("adapter_recovered", g.name+" is answering again and resumes control")
	}
	interventions := 0
	for _, c := range r.cmds {
		res := cap.CommandResult{Seq: r.tick.Seq, Action: c.Action}
		if h.bySite[c.Intersection] != g {
			res.Status, res.Reason = "rejected", "not_assigned"
		} else {
			fr := h.cfg.Sup.CommandFrom(g.name, field.Command{Site: c.Intersection, Action: c.Action, Stage: c.Stage, Plan: c.Plan, Seconds: c.Seconds})
			res.Status, res.Reason, res.AppliesInS = fr.Status, fr.Reason, fr.AppliesInS
			h.lastCmd[c.Intersection] = &res
		}
		if res.Status != "accepted" {
			interventions++
		}
	}
	g.interventions += interventions
	if h.cfg.Interventions != nil {
		h.cfg.Interventions(g.name, interventions)
	}
}

// End tells strategies the run finished and closes recordings.
func (h *Host) End(ctx context.Context, reason string) {
	h.wg.Wait()
	h.drain()
	for _, g := range h.groups {
		if g.ok {
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			e := &cap.End{Type: cap.TypeEnd, RunID: h.cfg.Run.ID, Reason: reason}
			g.strategy.End(cctx, e)
			cancel()
			h.record(g, e, cap.Ready{Type: cap.TypeReady})
		}
		if g.rec != nil {
			g.rec.Close()
		}
	}
}

type siteMeasures struct {
	m          cap.Measures
	priority   []cap.PriorityRequest
	approaches map[int]*cap.Approach
}

// measures computes per-intersection true values from the vehicles.
func (h *Host) measures() map[string]*siteMeasures {
	out := map[string]*siteMeasures{}
	if h.cfg.Vehicles == nil {
		return out
	}
	now := map[string]map[int]bool{}
	for _, v := range h.cfg.Vehicles() {
		sites := h.approach[v.Edge]
		for _, site := range sites {
			sm := out[site]
			if sm == nil {
				sm = &siteMeasures{approaches: map[int]*cap.Approach{}}
				out[site] = sm
			}
			sm.m.Vehicles++
			if v.Flags&live.FlagEmergency != 0 {
				sm.priority = append(sm.priority, cap.PriorityRequest{Vehicle: fmt.Sprint("veh-", v.Key), Approach: h.edgeID[v.Edge]})
			}
			if v.Speed < 0.1 {
				sm.m.QueueVeh++
			}
			if now[site] == nil {
				now[site] = map[int]bool{}
			}
			now[site][v.Key] = true
			if h.gt {
				a := sm.approaches[v.Edge]
				if a == nil {
					a = &cap.Approach{Edge: h.edgeID[v.Edge]}
					sm.approaches[v.Edge] = a
				}
				a.Vehicles++
				if v.Speed < 0.1 {
					a.QueueVeh++
				}
				a.MeanSpeedMS += v.Speed
			}
		}
	}
	for site, prev := range h.onApp {
		sm := out[site]
		if sm == nil {
			sm = &siteMeasures{}
			out[site] = sm
		}
		for k := range prev {
			if !now[site][k] {
				sm.m.Throughput++
			}
		}
	}
	h.onApp = now
	for _, sm := range out {
		sm.m.WaitingS = float64(sm.m.QueueVeh) * h.interval
		for _, a := range sm.approaches {
			if a.Vehicles > 0 {
				a.MeanSpeedMS /= float64(a.Vehicles)
			}
		}
	}
	return out
}

var aspectName = map[byte]string{'G': "green", 'g': "green", 'y': "amber", 'Y': "amber", 'r': "red", 'u': "red_amber", 'O': "off", 'o': "off", 's': "red"}

func (h *Host) tick(g *group, snap field.Snapshot, simTime float64, ms map[string]*siteMeasures) *cap.Tick {
	t := &cap.Tick{Type: cap.TypeTick, RunID: h.cfg.Run.ID, Seq: h.seq, SimTime: simTime, IntervalS: h.interval}
	states := map[string]field.SignalState{}
	for _, s := range snap.Signals {
		states[s.Site] = s
	}
	dets := map[string][]field.DetectorReading{}
	for _, d := range snap.Detectors {
		dets[d.Site] = append(dets[d.Site], d)
	}
	for _, site := range g.sites {
		in := h.inters[site]
		st := states[site]
		it := cap.IntersectionTick{ID: site, Stage: st.Stage, NextStage: st.NextStage, InTransition: st.InTransition,
			StageElapsedS: st.StageElapsed, Mode: st.Mode, Plan: st.Plan, Detectors: []cap.DetectorTick{}}
		if it.Mode == signal.ModeRemote {
			it.Mode = "adapter"
		}
		if !st.Comms {
			it.Faults = append(it.Faults, "comms_loss")
		}
		if c := h.cfg.Sim.Controller(site); c != nil && st.Comms && h.aspects[site] {
			state := c.State()
			it.SignalGroups = map[string]string{}
			for _, sg := range in.SignalGroups {
				if len(sg.Links) > 0 && sg.Links[0] < len(state) {
					it.SignalGroups[sg.ID] = aspectName[state[sg.Links[0]]]
				}
			}
		}
		for _, d := range dets[site] {
			delta := d.Count - h.lastCount[d.ID]
			if delta < 0 {
				delta = 0
			}
			h.lastCount[d.ID] = d.Count
			it.Detectors = append(it.Detectors, cap.DetectorTick{ID: d.ID, Count: delta, Occupancy: d.Occupancy / 100,
				Presence: d.Present, SpeedMS: d.SpeedMS, Fault: d.Fault})
		}
		if lc := h.lastCmd[site]; lc != nil {
			it.LastCommand = lc
			delete(h.lastCmd, site)
		}
		if sm := ms[site]; sm != nil {
			it.Measures = sm.m
			it.Priority = sm.priority
			if h.gt {
				keys := make([]int, 0, len(sm.approaches))
				for k := range sm.approaches {
					keys = append(keys, k)
				}
				sort.Ints(keys)
				for _, k := range keys {
					it.Approaches = append(it.Approaches, *sm.approaches[k])
				}
			}
		}
		t.Intersections = append(t.Intersections, it)
	}
	return t
}

func (h *Host) describe(g *group) *cap.Describe {
	sc := h.cfg.Scenario
	sync := "lockstep"
	if h.realtime {
		sync = "realtime"
	}
	obs := sc.Observability
	if obs == "" {
		obs = "detectors_only"
	}
	d := &cap.Describe{Type: cap.TypeDescribe, Protocol: cap.Protocol, RunID: h.cfg.Run.ID, ScenarioID: sc.ID, Seed: sc.Sim.Seed,
		Sync: sync, IntervalS: h.interval, Observability: obs, BeginS: h.cfg.BeginS, EndS: h.cfg.EndS}
	caps := map[string]field.Capabilities{}
	for _, s := range h.cfg.Sim.Sites() {
		caps[s.ID] = s.Capabilities
	}
	for _, site := range g.sites {
		in := h.inters[site]
		ctrl := h.cfg.Sim.Controller(site)
		tm := ctrl.Timing()
		c := caps[site]
		desc := cap.IntersectionDesc{ID: in.ID, Name: in.Name, Lon: in.Lon, Lat: in.Lat, Transitions: in.Transitions,
			Timing:       cap.Timing{AmberS: tm.AmberS, AllRedS: tm.AllRedS, RedAmberS: tm.RedAmberS, MinGreenS: tm.MinGreenS},
			Capabilities: cap.Capabilities{StageControl: c.StageControl, Hold: c.Hold, Extend: c.Extend, PlanSelect: c.PlanSelect, Detectors: c.Detectors, Aspects: c.Aspects, GroundTruth: obs == "ground_truth"}}
		linkGroup := map[int]string{}
		for _, sg := range in.SignalGroups {
			gd := cap.GroupDesc{ID: sg.ID, Name: sg.Name, Type: sg.Type}
			lanes := map[string]bool{}
			for _, li := range sg.Links {
				linkGroup[li] = sg.ID
				for _, l := range in.Links {
					if l.Index == li {
						if gd.Approach == "" {
							gd.Approach = l.FromEdge
						}
						if !lanes[l.FromLane] {
							lanes[l.FromLane] = true
							gd.Lanes = append(gd.Lanes, l.FromLane)
						}
					}
				}
			}
			desc.SignalGroups = append(desc.SignalGroups, gd)
		}
		for _, st := range in.Stages {
			minG, maxG, _ := ctrl.StageLimits(st.ID)
			desc.Stages = append(desc.Stages, cap.StageDesc{ID: st.ID, Name: st.Name, Groups: st.Groups, MinGreenS: minG, MaxGreenS: maxG,
				DemandDependent: st.DemandDependent, DemandDetectors: st.DemandDetectors, ExtensionDetectors: st.ExtensionDetectors, GapS: st.GapS})
		}
		current := ctrl.Status().Plan
		for _, p := range in.Plans {
			desc.Plans = append(desc.Plans, p.ID)
			pd := cap.PlanDesc{ID: p.ID, OffsetS: p.OffsetS}
			for i, ps := range p.Stages {
				a, _ := ctrl.StageIndex(ps.Stage)
				b, _ := ctrl.StageIndex(p.Stages[(i+1)%len(p.Stages)].Stage)
				inter := ctrl.Interstage(a, b)
				pd.Stages = append(pd.Stages, cap.PlanStage{Stage: ps.Stage, GreenS: ps.GreenS, InterstageS: inter})
				pd.CycleS += ps.GreenS + inter
			}
			if p.ID == current {
				desc.PlanDetails = append([]cap.PlanDesc{pd}, desc.PlanDetails...)
			} else {
				desc.PlanDetails = append(desc.PlanDetails, pd)
			}
		}
		for _, det := range in.Detectors {
			dd := cap.DetectorDesc{ID: det.ID, Type: det.Type, Lane: det.Lane, PosM: det.PosM, LengthM: det.LengthM, Purpose: det.Purpose}
			seen := map[string]bool{}
			for _, l := range in.Links {
				if l.FromLane == det.Lane {
					if gid, ok := linkGroup[l.Index]; ok && !seen[gid] {
						seen[gid] = true
						dd.Groups = append(dd.Groups, gid)
					}
				}
			}
			desc.Detectors = append(desc.Detectors, dd)
		}
		if desc.Detectors == nil {
			desc.Detectors = []cap.DetectorDesc{}
		}
		desc.Neighbours = h.neighbours(in)
		d.Intersections = append(d.Intersections, desc)
	}
	return d
}

// neighbours walks upstream from each approach, through unsignalized
// junctions, up to 2 km, to the nearest signalized intersections.
func (h *Host) neighbours(in *model.Intersection) []cap.Neighbour {
	n := h.cfg.Net
	if n == nil {
		return nil
	}
	owner := map[string]string{}
	for id, x := range h.inters {
		for _, j := range x.Junctions {
			owner[j] = id
		}
	}
	incoming := map[string][]*sumonet.Edge{}
	for _, e := range n.Edges {
		if e.Normal() {
			incoming[e.To] = append(incoming[e.To], e)
		}
	}
	// n.Edges is a map: sort, so the search (and the run) is the same
	// every time.
	for _, es := range incoming {
		sort.Slice(es, func(i, j int) bool { return es[i].ID < es[j].ID })
	}
	type item struct {
		junction string
		dist, tt float64
	}
	// Nearest first (Dijkstra by distance), so each neighbour is reached by
	// its shortest path.
	best := map[string]cap.Neighbour{}
	done := map[string]bool{}
	var queue []item
	for _, j := range in.Junctions {
		queue = append(queue, item{junction: j})
	}
	for len(queue) > 0 {
		k := 0
		for i := range queue {
			if queue[i].dist < queue[k].dist {
				k = i
			}
		}
		it := queue[k]
		queue = append(queue[:k], queue[k+1:]...)
		if done[it.junction] {
			continue
		}
		done[it.junction] = true
		for _, e := range incoming[it.junction] {
			d := it.dist + e.Length()
			if d > 2000 || done[e.From] {
				continue
			}
			tt := it.tt + e.Length()/maxf(e.Speed(), 1)
			if o, ok := owner[e.From]; ok && o != in.ID {
				if b, seen := best[o]; !seen || d < b.DistanceM {
					best[o] = cap.Neighbour{ID: o, DistanceM: round1(d), FreeFlowS: round1(tt)}
				}
				continue
			}
			queue = append(queue, item{junction: e.From, dist: d, tt: tt})
		}
	}
	out := make([]cap.Neighbour, 0, len(best))
	for _, b := range best {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func round1(v float64) float64 { return float64(int64(v*10+0.5)) / 10 }

// Status reports each strategy's health for the live status bar.
func (h *Host) Status() []live.ControllerStatus {
	if h == nil {
		return nil
	}
	out := make([]live.ControllerStatus, 0, len(h.groups))
	for _, g := range h.groups {
		st := "ok"
		switch {
		case !g.ok:
			st = "error"
		case g.failed:
			st = "fallback"
		}
		out = append(out, live.ControllerStatus{Name: g.name, State: st, Sites: len(g.sites), Missed: g.totalMissed,
			LatencyMS: math.Round(g.latencyMS*100) / 100, Interventions: g.interventions})
	}
	return out
}
