package session

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"traffic-studio/internal/control"
	"traffic-studio/internal/demand"
	"traffic-studio/internal/field"
	"traffic-studio/internal/files"
	"traffic-studio/internal/ids"
	"traffic-studio/internal/kpi"
	"traffic-studio/internal/live"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/scenario"
	"traffic-studio/internal/signal"
	"traffic-studio/internal/sumonet"
	"traffic-studio/internal/sumotools"
	"traffic-studio/internal/traci"
)

type command struct {
	action string
	value  float64
	actor  string
	reply  chan live.Status

	// action "signal": a stage-level command for one intersection.
	sig      field.Command
	manual   bool
	sigReply chan field.Result

	// action "incident"
	incAction string
	incident  model.Incident
	incReply  chan incidentReply

	stateReply chan stateReply
}

type stateReply struct {
	state model.SavedState
	err   error
}

type incidentReply struct {
	inc model.Incident
	err error
}

type detector struct {
	model.Detector
	tl        string
	interDev  string
	interID   string
	lastTotal int // total at the previous measures step
	stepOcc   float64
	total     int // cumulative count since the run started
	// interval aggregation
	ids       map[string]bool // vehicles on the detector in the previous step
	count     int
	occSum    float64
	speedSum  float64
	speedN    int
	halting   int
	steps     int
	lastFlow  float64
	lastOcc   float64
	lastSpeed float64
}

// Session is one running simulation.
type Session struct {
	m        *Manager
	run      *model.Run
	scenario *model.Scenario
	lineage  []scenario.Ref
	// planOverrides replaces intersections' plans (optimizer variants).
	planOverrides map[string]model.Plan
	stateFile     string  // fork: SUMO state to load
	stateTime     float64 // fork: its simulation time
	network       *model.Network
	headless      bool
	version       *model.NetworkVersion
	inters        []model.Intersection
	actor         string

	net      *sumonet.Network
	edgeIdx  map[string]int
	edgeVmax []float64
	proc     *sumotools.Process
	conn     *traci.Conn
	dir      string

	ctrls       map[string]*signal.Controller
	native      map[string]string // tl -> reason SUMO runs it
	nativeState map[string]string
	detectors   []*detector
	detByID     map[string]*detector

	sim  *field.Sim        // virtual controllers behind the common interface
	sup  *field.Supervisor // strategy commands pass through here
	host *control.Host     // control strategies other than fixed time

	measures *kpi.Collector
	states   map[string]string // reused per step
	detSamp  []kpi.DetectorSample

	faulty    *field.Faulty // detector and communications faults
	incidents []*activeIncident
	madeTypes map[string]bool // incident vehicle types created in SUMO

	beginS, measureS, endS int
	stepLen                float64

	cmds   chan command
	done   chan struct{}
	paused bool
	speed  float64

	names   *live.NameTable
	keys    map[string]int
	types   []live.VehicleType
	typeIdx map[string]int

	// live counters
	simTime   float64
	inserted  int
	arrived   int
	loaded    int
	teleports int
	collided  int
	running   int
	waiting   int
	vehicles  []live.Vehicle
	stepMS    float64
	rtf       float64
	seq       uint64
	started   time.Time

	statusMu   sync.Mutex
	lastStatus live.Status

	viewers    atomic.Int32
	lastViewer atomic.Int64

	lastFrame   time.Time
	lastRTDB    time.Time
	rtdbBusy    atomic.Bool
	rtdbSimFrom float64
}

func (s *Session) setViewers(n int) {
	s.viewers.Store(int32(n))
	s.lastViewer.Store(time.Now().UnixNano())
}

func (s *Session) event(kind, msg, actor string) {
	e := model.RunEvent{Time: time.Now().UTC(), SimTime: s.simTime, Kind: kind, Message: msg, Actor: actor}
	if err := s.m.Store.AddRunEvent(context.Background(), s.run.ID, &e); err != nil {
		s.m.Log.Warn("run event", "err", err)
	}
	s.m.Hub.Event(s.run.ID, e)
	s.xactEvent(kind, msg)
}

// xactEvent forwards notable run events to XACT (XI-10): incidents and
// adapter problems of the live run, and failures of any run.
func (s *Session) xactEvent(kind, msg string) {
	ep, ok := s.m.Publisher.(EventPublisher)
	if !ok || ep == nil {
		return
	}
	sev := map[string]string{"incident_started": "WARN", "incident_ended": "INFO", "incident_extended": "INFO", "incident_failed": "ERROR",
		"adapter_fallback": "ERROR", "adapter_error": "ERROR", "adapter_recovered": "INFO", "failed": "ERROR", "manual_control": "INFO"}[kind]
	if sev == "" || (s.headless && kind != "failed") {
		return
	}
	device := "TRAFFIC." + s.network.DeviceName + ".STATUS"
	go ep.PublishEvent(sev, device, s.network.Name+": "+msg, map[string]any{"kind": kind, "run_id": s.run.ID, "sim_time": clock(s.simTime)})
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// prepare loads inputs, starts SUMO, subscribes and creates controllers.
func (s *Session) prepare(ctx context.Context) error {
	m, sc, n := s.m, s.scenario, s.network
	v, err := m.Store.GetVersion(ctx, n.ID, sc.VersionNumber)
	if err != nil {
		return fmt.Errorf("network version %d: %w", sc.VersionNumber, err)
	}
	s.version = v
	s.run.OnDraft = v.State == "draft"
	if s.inters, err = m.Store.ListIntersections(ctx, v.ID); err != nil {
		return err
	}
	for i := range s.inters {
		if p, ok := s.planOverrides[s.inters[i].ID]; ok {
			s.inters[i].Plans, s.inters[i].Schedule = []model.Plan{p}, nil
		}
	}
	verDir := m.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number)
	netPath := filepath.Join(verDir, "network.net.xml")
	if s.net, err = sumonet.ReadFile(netPath); err != nil {
		return fmt.Errorf("read network: %w", err)
	}
	s.edgeIdx = map[string]int{}
	for i, e := range s.net.NormalEdges() {
		s.edgeIdx[e.ID] = i
		s.edgeVmax = append(s.edgeVmax, math.Max(e.Speed(), 1))
	}
	routes, err := m.Layout.Resolve(n.Tenant, n.Scope, n.ID, sc.Demand.RoutesFile)
	if err != nil || sc.Demand.RoutesFile == "" {
		return errors.New("scenario has no demand")
	}
	if s.beginS, s.measureS, err = sc.StartSeconds(); err != nil {
		return err
	}
	if s.stateFile != "" {
		// A fork continues from the saved moment and measures from there:
		// trips that finished before it are not in its outputs, so forks
		// are compared with forks from the same state.
		s.beginS = int(math.Floor(s.stateTime))
		s.measureS = max(s.measureS, s.beginS)
	}
	s.endS = s.measureS + sc.DurationS
	s.stepLen = sc.Sim.StepLengthS

	s.dir = m.runDir(s.run)
	if err := os.MkdirAll(filepath.Join(s.dir, "outputs"), 0o750); err != nil {
		return err
	}
	// Vehicle types and run-time flows from the demand editor (DEM-06,
	// DEM-07, DEM-09).
	vtypes := demand.TypesWith(sc.Demand.Types)
	typesPath := filepath.Join(s.dir, "vtypes.add.xml")
	if err := demand.WriteTypeList(typesPath, vtypes); err != nil {
		return err
	}
	additional := []string{typesPath, filepath.Join(verDir, "detectors.add.xml")}
	// SUMO's own actuated or delay-based logic for intersections assigned
	// to it (CTL-03 baseline).
	if progs := s.nativePrograms(); len(progs) > 0 {
		path := filepath.Join(s.dir, "native-tls.add.xml")
		if err := writeNativePrograms(path, s.inters, progs); err != nil {
			return err
		}
		additional = append(additional, path)
	}
	routeFiles := routes
	if len(sc.Demand.Routes)+len(sc.Demand.Entries) > 0 {
		exits, weights := exitEdges(s.net)
		flows := filepath.Join(s.dir, "flows.rou.xml")
		if _, err := demand.WriteFlows(flows, s.beginS, s.endS, sc.Demand.Routes, sc.Demand.Entries, exits, weights); err != nil {
			return err
		}
		routeFiles += "," + flows
	}
	cfg := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!-- traffic-studio run %s: scenario %s revision %d -->
<configuration>
    <input>
        <net-file value="%s"/>
        <route-files value="%s"/>
        <additional-files value="%s"/>
    </input>
    <time>
        <begin value="%d"/>
        <end value="%d"/>
        <step-length value="%g"/>
    </time>
    <processing>
        <time-to-teleport value="%d"/>
        <ignore-route-errors value="true"/>
        <collision.action value="warn"/>
        <scale value="%g"/>
    </processing>
    <routing>
        <device.rerouting.probability value="%g"/>
        <device.rerouting.period value="60"/>
    </routing>
    <emissions>
        <device.emissions.probability value="%d"/>
    </emissions>
    <random_number>
        <seed value="%d"/>
    </random_number>
    <output>
        <tripinfo-output value="outputs/tripinfo.xml.gz"/>
        <tripinfo-output.write-unfinished value="true"/>
        <statistic-output value="outputs/statistics.xml"/>
        <summary-output value="outputs/summary.xml.gz"/>
        <save-state.rng value="true"/>
    </output>
    <report>
        <no-step-log value="true"/>
        <no-warnings value="true"/>
    </report>
</configuration>
`, s.run.ID, sc.ID, sc.Revision, xmlAttr(netPath), xmlAttr(routeFiles), xmlAttr(strings.Join(additional, ",")),
		s.beginS, s.endS, s.stepLen, sc.Sim.TeleportS, runScale(sc.Demand.RunScale), sc.Sim.ReroutingShare, boolInt(sc.Sim.Emissions), sc.Sim.Seed)
	if err := os.WriteFile(filepath.Join(s.dir, "run.sumocfg"), []byte(cfg), 0o644); err != nil {
		return err
	}

	// Vehicle types for the renderer.
	s.names, s.keys, s.typeIdx = &live.NameTable{}, map[string]int{}, map[string]int{}
	for i, t := range vtypes {
		s.types = append(s.types, live.VehicleType{ID: t.ID, Class: t.Class, Length: t.Length, Width: t.Width})
		s.typeIdx[t.ID] = i
	}
	s.typeIdx[emergencyType] = len(s.types)
	s.types = append(s.types, live.VehicleType{ID: emergencyType, Class: "emergency", Length: 5.5, Width: 2.0})
	s.typeIdx[blockerType] = len(s.types)
	s.types = append(s.types, live.VehicleType{ID: blockerType, Class: "incident", Length: 4.5, Width: 1.8})

	port, err := freePort()
	if err != nil {
		return err
	}
	args := []string{"-c", "run.sumocfg", "--remote-port", fmt.Sprint(port), "--num-clients", "1"}
	if s.stateFile != "" {
		local := filepath.Join(s.dir, "fork-state.xml.gz")
		if err := files.CopyFile(s.stateFile, local); err != nil {
			return fmt.Errorf("saved state: %w", err)
		}
		args = append(args, "--load-state", local)
	}
	s.proc, err = m.Tools.Start("sumo", args, s.dir, filepath.Join(s.dir, "sumo.log"))
	if err != nil {
		return fmt.Errorf("start SUMO: %w", err)
	}
	fail := func(err error) error {
		if s.conn != nil {
			s.conn.Abort()
		}
		s.proc.Kill()
		s.proc.Wait(5 * time.Second)
		if tail := sumotools.Tail(filepath.Join(s.dir, "sumo.log"), 1500); tail != "" {
			return fmt.Errorf("%w\nSUMO: %s", err, tail)
		}
		return err
	}
	dctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	go func() {
		select {
		case <-s.proc.Done():
			cancel() // SUMO exited before accepting the connection
		case <-dctx.Done():
		}
	}()
	if s.conn, err = traci.Dial(dctx, fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
		return fail(fmt.Errorf("SUMO did not accept the control connection: %w", err))
	}
	api, ver, err := s.conn.Version()
	if err != nil {
		return fail(err)
	}
	if api != traci.APIVersion {
		return fail(fmt.Errorf("SUMO %s speaks TraCI version %d; this release needs %d", ver, api, traci.APIVersion))
	}
	if err := s.subscribe(); err != nil {
		return fail(fmt.Errorf("subscribe: %w", err))
	}
	if err := s.createControllers(); err != nil {
		return fail(err)
	}
	s.newMeasures()
	if err := s.planIncidents(); err != nil {
		return fail(err)
	}
	if s.host, err = control.NewHost(control.HostConfig{
		Run: s.run, Scenario: sc, Inters: s.inters, Net: s.net, EdgeIdx: s.edgeIdx, Sim: s.sim, Sup: s.sup,
		BeginS: float64(s.beginS), EndS: float64(s.endS),
		Vehicles: func() []live.Vehicle { return s.vehicles },
		Resolve:  func(name string) (control.Strategy, error) { return s.resolve(ctx, name) },
		Event:    func(kind, msg string) { s.event(kind, msg, "") },
		Record:   s.recording,
		Interventions: func(name string, n int) {
			if m.Adapters != nil {
				m.Adapters.AddInterventions(name, n)
			}
		},
	}); err != nil {
		return fail(err)
	}

	// Manifest.
	manifest := Manifest{
		RunID: s.run.ID, NetworkID: n.ID, NetworkName: n.Name, VersionNumber: v.Number, VersionFiles: v.Files,
		ScenarioID: sc.ID, ScenarioRevision: sc.Revision, Scenario: sc, DemandFiles: map[string]string{},
		Seed: sc.Sim.Seed, SUMOVersion: m.Tools.Version(), ServiceVersion: m.Version, Control: map[string]string{},
		StartedAt: time.Now().UTC(), CreatedBy: s.actor, Lineage: s.lineage, BatchID: s.run.BatchID, Variant: s.run.Variant, ForkOf: s.run.ForkOf,
	}
	if sum, _, err := osm.Hash(routes); err == nil {
		manifest.DemandFiles[sc.Demand.RoutesFile] = sum
	}
	for tl := range s.ctrls {
		manifest.Control[tl] = "fixed_time (virtual controller, plan scheduler)"
	}
	for tl, why := range s.native {
		manifest.Control[tl] = "sumo_native: " + why
	}
	for name, sites := range s.host.Controllers() {
		desc := name
		if m.Adapters != nil {
			if h, ok := m.Adapters.Connected(name); ok {
				desc = fmt.Sprintf("%s (adapter %s %s, %s)", name, h.Name, h.Version, h.Protocol)
			}
		}
		for _, id := range sites {
			for _, in := range s.inters {
				if in.ID == id {
					manifest.Control[in.TLID] = desc
				}
			}
		}
	}
	writeJSON(filepath.Join(s.dir, "run.json"), manifest)
	raw, _ := jsonRaw(manifest)
	s.run.Manifest = raw
	now := time.Now().UTC()
	s.run.State, s.run.StartedAt, s.run.PID = model.RunRunning, &now, s.proc.PID()
	if err := m.Store.SaveRun(ctx, s.run); err != nil {
		return fail(err)
	}
	s.simTime = float64(s.beginS)
	s.host.Start(ctx)
	s.started = time.Now()
	s.lastViewer.Store(time.Now().UnixNano())
	s.event("started", fmt.Sprintf("Started %s (%d controlled intersections, %d running SUMO's own program)", sc.Name, len(s.ctrls), len(s.native)), s.actor)
	return nil
}

func (s *Session) subscribe() error {
	c := s.conn
	if _, err := c.Subscribe(traci.DomSim, "", []byte{traci.VarTime, traci.VarDepartedVehiclesNumber, traci.VarArrivedVehiclesNumber,
		traci.VarTeleportStartingVehiclesNb, traci.VarMinExpectedVehicles, traci.VarLoadedVehiclesNumber, traci.VarCollidingVehiclesNumber}); err != nil {
		return err
	}
	// One context subscription around a central junction returns every
	// vehicle each step.
	b := s.net.ConvBoundary
	cx, cy := (b[0]+b[2])/2, (b[1]+b[3])/2
	best, bestD := "", math.Inf(1)
	for id, j := range s.net.Junctions {
		if j.Type == "internal" {
			continue
		}
		if d := math.Hypot(j.X-cx, j.Y-cy); d < bestD {
			best, bestD = id, d
		}
	}
	if best == "" {
		return errors.New("network has no junctions")
	}
	radius := math.Hypot(b[2]-b[0], b[3]-b[1]) + bestD + 500
	if _, err := c.SubscribeContext(traci.DomJunction, best, traci.DomVehicle, radius,
		[]byte{traci.VarPosition, traci.VarAngle, traci.VarSpeed, traci.VarType, traci.VarRoadID, traci.VarSignals, traci.VarLanePosition}); err != nil {
		return err
	}
	s.detByID = map[string]*detector{}
	for _, in := range s.inters {
		for _, d := range in.Detectors {
			det := &detector{Detector: d, tl: in.TLID, interID: in.ID, interDev: in.DeviceName, ids: map[string]bool{}}
			var err error
			switch d.SimType() {
			case "e1":
				_, err = c.Subscribe(traci.DomInductionLoop, d.ID, []byte{traci.LastStepVehicleIDList, traci.LastStepOccupancy, traci.LastStepMeanSpeed})
			case "e2":
				_, err = c.Subscribe(traci.DomLaneArea, d.ID, []byte{traci.LastStepVehicleIDList, traci.LastStepOccupancy, traci.LastStepHaltingNumber, traci.LastStepMeanSpeed})
			default:
				continue
			}
			if err != nil {
				return fmt.Errorf("detector %s: %w", d.ID, err)
			}
			s.detectors = append(s.detectors, det)
			s.detByID[d.ID] = det
		}
	}
	return nil
}

func (s *Session) createControllers() error {
	s.ctrls, s.native, s.nativeState = map[string]*signal.Controller{}, map[string]string{}, map[string]string{}
	var base time.Time
	if s.scenario.Date != "" {
		base, _ = time.Parse("2006-01-02", s.scenario.Date)
	}
	cal := signal.NewCalendar(model.Profiles[s.network.Region].Holidays)
	var initial []traci.SetCommand
	progs := s.nativePrograms()
	for i := range s.inters {
		in := &s.inters[i]
		if typ, ok := progs[in.ID]; ok {
			s.native[in.TLID] = "SUMO " + typ + " logic"
			initial = append(initial, traci.SetString(traci.DomTrafficLight, traci.TLProgram, in.TLID, "ts_"+typ))
			continue
		}
		if !in.Controllable {
			s.native[in.TLID] = in.ConversionError
			continue
		}
		sched, err := signal.NewScheduler(in.Schedule, base, s.scenario.DayType, cal)
		if err != nil {
			s.native[in.TLID] = err.Error()
			continue
		}
		ctrl, err := signal.NewController(in, signal.ResolveTiming(s.scenario.Timing, in.Timing), sched, float64(s.beginS))
		if err != nil {
			s.native[in.TLID] = err.Error()
			continue
		}
		s.ctrls[in.TLID] = ctrl
		initial = append(initial, traci.SetString(traci.DomTrafficLight, traci.TLRedYellowGreenState, in.TLID, ctrl.State()))
	}
	s.sim = field.NewSim(s.inters, s.ctrls, func() float64 { return s.simTime }, s.detectorReadings)
	s.faulty = field.NewFaulty(s.sim, nil, s.scenario.Sim.Seed)
	s.sup = field.NewSupervisor(s.faulty)
	// The control host watches strategy liveness; the supervisor only rate
	// limits (one command per site per control interval).
	s.sup.TimeoutS = 0
	s.sup.MinIntervalS = 0.9 * s.scenario.Sim.ControlIntervalS
	for tl := range s.native {
		if _, err := s.conn.Subscribe(traci.DomTrafficLight, tl, []byte{traci.TLRedYellowGreenState}); err != nil {
			return err
		}
	}
	return s.conn.Batch(initial)
}

// loop runs until the scenario ends, the user stops it, or SUMO fails.
func (s *Session) loop() {
	defer close(s.done)
	wallRef, simRef := time.Now(), s.simTime
	rtfWall, rtfSim := time.Now(), s.simTime
	s.publishFrame(true)
	for {
		// Idle handling (SIM-05); batch runs have no viewers by design.
		if s.viewers.Load() == 0 && !s.headless {
			idle := time.Since(time.Unix(0, s.lastViewer.Load()))
			if idle > s.m.IdleStop {
				s.event("idle_stop", "Stopped after having no viewers for "+s.m.IdleStop.String(), "")
				s.finish(model.RunCompleted, "")
				return
			}
			if !s.paused && idle > s.m.IdlePause {
				s.paused = true
				s.setState(model.RunPaused)
				s.event("idle_pause", "Paused after having no viewers for "+s.m.IdlePause.String(), "")
				s.publishFrame(true)
			}
		}
		if s.paused {
			select {
			case c := <-s.cmds:
				if s.handle(c, &wallRef, &simRef) {
					return
				}
			case <-time.After(30 * time.Second):
			case <-s.proc.Done():
				s.finish(model.RunFailed, "SUMO exited unexpectedly: "+sumotools.Tail(filepath.Join(s.dir, "sumo.log"), 1500))
				return
			}
			continue
		}
		// Pace to the requested speed, staying responsive to commands.
		if s.speed > 0 {
			target := wallRef.Add(time.Duration((s.simTime + s.stepLen - simRef) / s.speed * float64(time.Second)))
			if wait := time.Until(target); wait > 0 {
				select {
				case c := <-s.cmds:
					if s.handle(c, &wallRef, &simRef) {
						return
					}
					continue
				case <-time.After(wait):
				}
			} else if wait < -2*time.Second {
				// Running behind (SUMO slower than requested): re-anchor.
				wallRef, simRef = time.Now(), s.simTime
			}
		} else {
			select {
			case c := <-s.cmds:
				if s.handle(c, &wallRef, &simRef) {
					return
				}
				continue
			default:
			}
		}
		if err := s.step(); err != nil {
			s.finish(model.RunFailed, s.failureReason(err))
			return
		}
		if el := time.Since(rtfWall); el >= time.Second {
			s.rtf = (s.simTime - rtfSim) / el.Seconds()
			rtfWall, rtfSim = time.Now(), s.simTime
		}
		s.publishFrame(false)
		s.maybePublishRTDB(false)
		if s.simTime >= float64(s.endS)-1e-6 {
			s.finish(model.RunCompleted, "")
			return
		}
	}
}

func (s *Session) failureReason(err error) string {
	select {
	case <-s.proc.Done():
		return "SUMO exited unexpectedly: " + sumotools.Tail(filepath.Join(s.dir, "sumo.log"), 1500)
	case <-time.After(2 * time.Second):
	}
	return "Simulation control failed: " + err.Error()
}

// handle applies a command; it returns true when the session has ended.
func (s *Session) handle(c command, wallRef *time.Time, simRef *float64) bool {
	replied := false
	reply := func() {
		if c.reply != nil && !replied {
			replied = true
			c.reply <- s.status()
		}
	}
	switch c.action {
	case "pause":
		if !s.paused {
			s.paused = true
			s.setState(model.RunPaused)
			s.event("paused", "Paused", c.actor)
			s.publishFrame(true)
		}
	case "resume":
		if s.paused {
			s.paused = false
			s.setState(model.RunRunning)
			s.event("resumed", "Resumed", c.actor)
			*wallRef, *simRef = time.Now(), s.simTime
		}
	case "step":
		if !s.paused {
			s.paused = true
			s.setState(model.RunPaused)
		}
		secs := s.scenario.Sim.ControlIntervalS
		if c.value > 0 {
			secs = c.value // step N seconds (SIM-03)
		}
		n := int(math.Ceil(secs/s.stepLen - 1e-9))
		for i := 0; i < n && s.simTime < float64(s.endS)-1e-6; i++ {
			if err := s.step(); err != nil {
				s.finish(model.RunFailed, s.failureReason(err))
				reply()
				return true
			}
		}
		s.publishFrame(true)
		if s.simTime >= float64(s.endS)-1e-6 {
			s.finish(model.RunCompleted, "")
			reply()
			return true
		}
	case "jump":
		// Fast-forward to a time of day without rendering, then pause (SIM-03).
		target := math.Min(c.value, float64(s.endS))
		if target <= s.simTime {
			break
		}
		s.event("jump", "Jumped to "+clock(target), c.actor)
		// Answer now: a long jump outlasts the request, and the stream
		// reports where it ends.
		reply()
		for s.simTime < target-1e-6 {
			if err := s.step(); err != nil {
				s.finish(model.RunFailed, s.failureReason(err))
				reply()
				return true
			}
			s.maybePublishRTDB(false)
		}
		s.paused = true
		s.setState(model.RunPaused)
		s.publishFrame(true)
		if s.simTime >= float64(s.endS)-1e-6 {
			s.finish(model.RunCompleted, "")
			reply()
			return true
		}
	case "speed":
		s.speed = c.value
		*wallRef, *simRef = time.Now(), s.simTime
		label := "as fast as possible"
		if c.value > 0 {
			label = fmt.Sprintf("%g×", c.value)
		}
		s.event("speed", "Speed set to "+label, c.actor)
	case "incident":
		inc, err := s.incidentCommand(c.incAction, c.incident, c.actor)
		c.incReply <- incidentReply{inc, err}
		s.publishFrame(true)
		return false
	case "save_state":
		st, err := s.saveState(c.actor)
		c.stateReply <- stateReply{st, err}
		return false
	case "signal":
		r := s.signalCommand(c)
		c.sigReply <- r
		if r.Status != "rejected" {
			s.publishFrame(true)
		}
		return false
	case "stop":
		s.event("stopped", "Stopped by user", c.actor)
		s.finish(model.RunCompleted, "")
		reply()
		return true
	case "shutdown":
		s.finish(model.RunInterrupted, "The service stopped while this run was active.")
		return true
	}
	reply()
	return false
}

func (s *Session) setState(state string) {
	s.run.State = state
	if err := s.m.Store.SaveRun(context.Background(), s.run); err != nil {
		s.m.Log.Warn("save run state", "err", err)
	}
}

// step advances SUMO by one step and processes subscription results.
func (s *Session) step() error {
	t0 := time.Now()
	res, err := s.conn.Step(0)
	if err != nil {
		return err
	}
	vehicles := s.vehicles[:0]
	for _, r := range res {
		if r.Context {
			for _, o := range r.Objects {
				vehicles = append(vehicles, s.vehicle(o))
			}
			continue
		}
		switch r.Response {
		case traci.CmdSubscribe(traci.DomSim) + 0x10:
			for _, v := range r.Vars {
				if !v.OK {
					continue
				}
				switch v.ID {
				case traci.VarTime:
					s.simTime = v.Value.Double
				case traci.VarDepartedVehiclesNumber:
					s.inserted += int(v.Value.Int)
				case traci.VarArrivedVehiclesNumber:
					s.arrived += int(v.Value.Int)
				case traci.VarTeleportStartingVehiclesNb:
					s.teleports += int(v.Value.Int)
				case traci.VarLoadedVehiclesNumber:
					s.loaded += int(v.Value.Int)
				case traci.VarCollidingVehiclesNumber:
					s.collided += int(v.Value.Int)
				case traci.VarMinExpectedVehicles:
					s.waiting = int(v.Value.Int) // corrected below with the running count
				}
			}
		case traci.CmdSubscribe(traci.DomTrafficLight) + 0x10:
			for _, v := range r.Vars {
				if v.OK && v.ID == traci.TLRedYellowGreenState {
					s.nativeState[r.ObjectID] = v.Value.Str
				}
			}
		case traci.CmdSubscribe(traci.DomInductionLoop) + 0x10, traci.CmdSubscribe(traci.DomLaneArea) + 0x10:
			if d := s.detByID[r.ObjectID]; d != nil {
				s.detectorStep(d, r.Vars)
			}
		}
	}
	s.vehicles = vehicles
	s.running = len(vehicles)
	if s.waiting -= s.running; s.waiting < 0 {
		s.waiting = 0
	}
	s.sup.Check(s.simTime)
	if err := s.updateIncidents(); err != nil {
		return err
	}
	s.host.Step(context.Background(), s.simTime)
	s.collect()
	// Signals for the next step.
	var cmds []traci.SetCommand
	for tl, c := range s.ctrls {
		if state, changed := c.Advance(s.simTime); changed {
			cmds = append(cmds, traci.SetString(traci.DomTrafficLight, traci.TLRedYellowGreenState, tl, state))
		}
	}
	if err := s.conn.Batch(cmds); err != nil {
		return err
	}
	ms := float64(time.Since(t0).Microseconds()) / 1000
	if s.stepMS == 0 {
		s.stepMS = ms
	} else {
		s.stepMS = 0.95*s.stepMS + 0.05*ms
	}
	return nil
}

func (s *Session) vehicle(o traci.ContextObject) live.Vehicle {
	key, ok := s.keys[o.ID]
	var typ int
	if len(o.Vars) > 3 && o.Vars[3].OK {
		typ = s.typeIdx[o.Vars[3].Value.Str]
	}
	if !ok {
		key = s.names.Add(o.ID, typ)
		s.keys[o.ID] = key
	}
	v := live.Vehicle{Key: key, Type: typ, Edge: -1}
	if len(o.Vars) < 6 {
		return v
	}
	if p := o.Vars[0]; p.OK {
		ll := s.net.LonLat(sumonet.Point{X: p.Value.X, Y: p.Value.Y})
		v.Lon, v.Lat = ll.Lon, ll.Lat
	}
	if a := o.Vars[1]; a.OK {
		v.Heading = a.Value.Double
	}
	if sp := o.Vars[2]; sp.OK {
		v.Speed = math.Max(sp.Value.Double, 0)
	}
	if e := o.Vars[4]; e.OK {
		if i, ok := s.edgeIdx[e.Value.Str]; ok {
			v.Edge = i
		}
	}
	if sig := o.Vars[5]; sig.OK {
		if sig.Value.Int&traci.SignalBrakeLight != 0 {
			v.Flags |= live.FlagBraking
		}
		if sig.Value.Int&traci.SignalEmergencyBlue != 0 {
			v.Flags |= live.FlagEmergency
		}
	}
	if v.Speed < 0.1 {
		v.Flags |= live.FlagStopped
	}
	if len(o.Vars) > 6 && o.Vars[6].OK {
		v.Pos = o.Vars[6].Value.Double
	}
	if strings.HasPrefix(o.ID, "emergency_") {
		v.Flags |= live.FlagEmergency
	}
	return v
}

func (s *Session) detectorStep(d *detector, vars []traci.VarValue) {
	d.steps++
	for _, v := range vars {
		if !v.OK {
			continue
		}
		switch v.ID {
		case traci.LastStepVehicleIDList:
			now := make(map[string]bool, len(v.Value.Strs))
			for _, id := range v.Value.Strs {
				now[id] = true
				if !d.ids[id] {
					d.count++
					d.total++
					if c := s.ctrls[d.tl]; c != nil {
						c.Detect(d.ID) // demand-dependent stages (SIG-04)
					}
				}
			}
			d.ids = now
		case traci.LastStepOccupancy:
			d.occSum += v.Value.Double
			d.stepOcc = v.Value.Double
		case traci.LastStepMeanSpeed:
			if v.Value.Double >= 0 {
				d.speedSum += v.Value.Double
				d.speedN++
			}
		case traci.LastStepHaltingNumber:
			d.halting = int(v.Value.Int)
		}
	}
}

// resolve finds a strategy other than fixed time.
func (s *Session) resolve(ctx context.Context, name string) (control.Strategy, error) {
	if b, ok := control.Builtins[name]; ok {
		return b(), nil
	}
	a, _, err := s.m.Store.GetAdapter(ctx, s.run.Tenant, name)
	if err != nil {
		return nil, fmt.Errorf("%q is not a built-in strategy or a registered adapter", name)
	}
	if !a.Enabled {
		return nil, fmt.Errorf("adapter %s is disabled", name)
	}
	if s.m.Adapters == nil {
		return nil, errors.New("external adapters need the NATS connection")
	}
	h, ok := s.m.Adapters.Connected(name)
	if !ok {
		return nil, fmt.Errorf("adapter %s is not connected; start it and wait for it to say hello", name)
	}
	caps := map[string]bool{"stage_control": true, "hold": true, "extend": true, "plan_select": true, "detectors": true, "aspects": true,
		"ground_truth": s.scenario.Observability == "ground_truth"}
	for _, r := range h.Requires {
		if !caps[r] {
			return nil, fmt.Errorf("adapter %s needs %s, which this scenario does not provide", name, r)
		}
	}
	return s.m.Adapters.Remote(name), nil
}

// recording opens the CAP exchange recording of a strategy.
func (s *Session) recording(name string) io.WriteCloser {
	f, err := os.Create(filepath.Join(s.dir, "outputs", "cap-"+name+".jsonl.gz"))
	if err != nil {
		s.m.Log.Warn("cap recording", "err", err)
		return nil
	}
	return &gzipFile{f: f, gz: gzip.NewWriter(f)}
}

type gzipFile struct {
	f  *os.File
	gz *gzip.Writer
}

func (g *gzipFile) Write(p []byte) (int, error) { return g.gz.Write(p) }
func (g *gzipFile) Close() error {
	g.gz.Close()
	return g.f.Close()
}

// newMeasures prepares the measures collector (KPI-02..05).
func (s *Session) newMeasures() {
	cfg := kpi.CollectorConfig{IntervalS: 60, BeginS: float64(s.beginS), MeasureFromS: float64(s.measureS)}
	for _, e := range s.net.NormalEdges() {
		lanes := 0
		for _, l := range e.Lanes {
			if l.AllowsPassenger() {
				lanes++
			}
		}
		cfg.Edges = append(cfg.Edges, kpi.EdgeInfo{ID: e.ID, LengthM: math.Round(e.Length()*10) / 10, VmaxMS: e.Speed(), Lanes: max(lanes, 1)})
	}
	for _, in := range s.inters {
		// An approach's green is its through movement's green when it has
		// one: a slip lane or permissive turn that is always green must not
		// make the whole approach look green (green time, cycle failures,
		// arrivals on green, time-space greens).
		byEdge, through := map[string][]int{}, map[string][]int{}
		var order []string
		for _, l := range in.Links {
			if _, ok := byEdge[l.FromEdge]; !ok {
				order = append(order, l.FromEdge)
			}
			byEdge[l.FromEdge] = append(byEdge[l.FromEdge], l.Index)
			if l.Dir == "s" {
				through[l.FromEdge] = append(through[l.FromEdge], l.Index)
			}
		}
		for e, links := range through {
			byEdge[e] = links
		}
		for _, e := range order {
			if i, ok := s.edgeIdx[e]; ok {
				cfg.Approaches = append(cfg.Approaches, kpi.ApproachInfo{Edge: i, Intersection: in.ID, TL: in.TLID, Links: byEdge[e]})
			}
		}
	}
	for _, d := range s.detectors {
		dist := 0.0
		if l := s.net.Lanes[d.Lane]; l != nil {
			dist = math.Max(0, l.Length-d.PosM)
		}
		cfg.Detectors = append(cfg.Detectors, kpi.DetectorInfo{ID: d.ID, Intersection: d.interID, Purpose: d.Purpose, DistanceM: math.Round(dist)})
	}
	cfg.Corridors = s.corridorInfos(cfg.Approaches)
	s.measures = kpi.NewCollector(cfg)
	s.states = map[string]string{}
	s.detSamp = make([]kpi.DetectorSample, len(s.detectors))
}

// collect feeds one step to the measures collector.
func (s *Session) collect() {
	for tl, c := range s.ctrls {
		s.states[tl] = c.State()
	}
	for tl, st := range s.nativeState {
		s.states[tl] = st
	}
	for i, d := range s.detectors {
		s.detSamp[i] = kpi.DetectorSample{NewVehicles: d.total - d.lastTotal, Occupancy: d.stepOcc}
		d.lastTotal = d.total
	}
	s.measures.Step(s.simTime, s.stepLen, s.vehicles, s.states, s.detSamp)
}

// corridorInfos maps the network's corridors to edges, distances and the
// approaches their vehicles use at each intersection.
func (s *Session) corridorInfos(apps []kpi.ApproachInfo) []kpi.CorridorInfo {
	var out []kpi.CorridorInfo
	normal := s.net.NormalEdges()
	for _, c := range s.network.Corridors {
		ci := kpi.CorridorInfo{ID: c.ID, Name: c.Name}
		pos := map[string]float64{}
		ok := true
		for _, id := range c.Edges {
			e := s.net.Edges[id]
			i, found := s.edgeIdx[id]
			if e == nil || !found {
				ok = false // the corridor no longer matches this version
				break
			}
			ci.Edges = append(ci.Edges, i)
			ci.Offsets = append(ci.Offsets, ci.LengthM)
			ci.LengthM += e.Length()
			pos[id] = ci.LengthM // distance at the end of the edge
		}
		if !ok || len(ci.Edges) == 0 {
			continue
		}
		for _, iid := range c.Intersections {
			app, at := -1, -1.0
			for ai, a := range apps {
				if a.Intersection != iid {
					continue
				}
				if d, on := pos[normal[a.Edge].ID]; on && (at < 0 || d < at) {
					app, at = ai, d
				}
			}
			if app < 0 && len(ci.IntersectionM) == 0 {
				// The corridor starts here: its vehicles arrive on the
				// approach whose straight movement leads onto the first road.
				for _, in := range s.inters {
					if in.ID != iid {
						continue
					}
					from := ""
					for _, l := range in.Links {
						if l.ToEdge == c.Edges[0] && (from == "" || l.Dir == "s") {
							from = l.FromEdge
						}
					}
					for ai, a := range apps {
						if a.Intersection == iid && normal[a.Edge].ID == from {
							app = ai
						}
					}
				}
			}
			if at < 0 {
				at = 0
				if len(ci.IntersectionM) > 0 {
					at = ci.IntersectionM[len(ci.IntersectionM)-1]
				}
			}
			ci.Intersections = append(ci.Intersections, iid)
			ci.IntersectionM = append(ci.IntersectionM, at)
			ci.Approaches = append(ci.Approaches, app)
		}
		out = append(out, ci)
	}
	return out
}

func writeResults(path string, res *kpi.Results) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	if err := json.NewEncoder(gz).Encode(res); err != nil {
		f.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// saveState writes SUMO's state so the run can be forked from here.
func (s *Session) saveState(actor string) (model.SavedState, error) {
	if len(s.run.States) >= 20 {
		return model.SavedState{}, errors.New("a run keeps at most 20 saved states")
	}
	dir := filepath.Join(s.dir, "states")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return model.SavedState{}, err
	}
	st := model.SavedState{ID: ids.New(), SimTime: s.simTime, SavedAt: time.Now().UTC(), SavedBy: actor}
	st.File = filepath.Join("states", fmt.Sprintf("state-%d.xml.gz", int(s.simTime)))
	if err := s.conn.SaveState(filepath.Join(s.dir, st.File)); err != nil {
		return st, err
	}
	s.run.States = append(s.run.States, st)
	s.setState(s.run.State)
	s.event("state_saved", "Saved the simulation state at "+clock(s.simTime)+" for forking", actor)
	return st, nil
}

// detectorReadings reports detectors in the field interface's terms.
func (s *Session) detectorReadings() []field.DetectorReading {
	out := make([]field.DetectorReading, 0, len(s.detectors))
	for _, d := range s.detectors {
		r := field.DetectorReading{ID: d.ID, Site: d.interID, Count: d.total, Occupancy: d.stepOcc, SpeedMS: -1, Present: len(d.ids) > 0}
		if d.lastSpeed > 0 {
			r.SpeedMS = d.lastSpeed / 3.6
		}
		out = append(out, r)
	}
	return out
}

// signalCommand applies a stage-level command in the session loop.
func (s *Session) signalCommand(c command) field.Result {
	cmd := c.sig
	if !c.manual {
		return s.sup.CommandFrom(c.actor, cmd)
	}
	ctrl := s.sim.Controller(cmd.Site)
	if ctrl == nil {
		return field.Result{Status: "rejected", Reason: "unknown_site"}
	}
	r := ctrl.ManualCommand(cmd.Action, cmd.Stage, cmd.Plan, cmd.Seconds)
	s.sup.Record("user:"+c.actor, cmd, r)
	if r.Status != "rejected" {
		s.event("manual_control", fmt.Sprintf("%s: %s %s%s", s.interName(cmd.Site), cmd.Action, cmd.Stage, cmd.Plan), c.actor)
	}
	return r
}

func (s *Session) interName(id string) string {
	for _, in := range s.inters {
		if in.ID == id {
			if in.Name != "" {
				return in.Name
			}
			return in.TLID
		}
	}
	return id
}

func (s *Session) status() live.Status {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	return s.lastStatus
}

func (s *Session) buildStatus() live.Status {
	state := model.RunRunning
	if s.paused {
		state = model.RunPaused
	}
	if s.run.State != model.RunRunning && s.run.State != model.RunPaused {
		state = s.run.State
	}
	meanSpeed := 0.0
	for _, v := range s.vehicles {
		meanSpeed += v.Speed
	}
	if len(s.vehicles) > 0 {
		meanSpeed = meanSpeed / float64(len(s.vehicles)) * 3.6
	}
	st := live.Status{
		RunID: s.run.ID, NetworkID: s.run.NetworkID, ScenarioID: s.run.ScenarioID, State: state, SimTime: s.simTime,
		BeginS: s.beginS, MeasureS: s.measureS, EndS: s.endS, Speed: s.speed, RealTime: round2(s.rtf),
		Running: s.running, Inserted: s.inserted, Arrived: s.arrived, Waiting: s.waiting, Teleports: s.teleports,
		MeanSpeedKMH: round2(meanSpeed), StepMS: round2(s.stepMS), Viewers: int(s.viewers.Load()), Error: s.run.Error,
		Controllers: s.host.Status(),
	}
	s.statusMu.Lock()
	s.lastStatus = st
	s.statusMu.Unlock()
	return st
}

func (s *Session) signals() map[string]live.Signal {
	out := make(map[string]live.Signal, len(s.ctrls)+len(s.native))
	for tl, c := range s.ctrls {
		st := c.Status()
		out[tl] = live.Signal{State: st.State, Stage: st.Stage, StageElapsed: round2(st.StageElapsed), Plan: st.Plan, Mode: st.Mode, CycleS: st.CycleS, CycleSecond: round2(st.CycleSecond)}
	}
	for tl := range s.native {
		out[tl] = live.Signal{State: s.nativeState[tl], Mode: "native"}
	}
	return out
}

// publishFrame publishes a snapshot at most StreamHz times per wall second.
func (s *Session) publishFrame(force bool) {
	if s.headless {
		if force || time.Since(s.lastFrame) > time.Second {
			s.lastFrame = time.Now()
			s.buildStatus() // progress for the batch queue
		}
		return
	}
	hz := s.m.StreamHz
	if hz <= 0 {
		hz = 4
	}
	if !force && time.Since(s.lastFrame) < time.Second/time.Duration(hz) {
		return
	}
	s.lastFrame = time.Now()
	s.seq++
	vs := make([]live.Vehicle, len(s.vehicles))
	copy(vs, s.vehicles)
	type agg struct {
		n, halt int
		v       float64
	}
	byEdge := map[int]*agg{}
	for _, v := range vs {
		if v.Edge < 0 {
			continue
		}
		a := byEdge[v.Edge]
		if a == nil {
			a = &agg{}
			byEdge[v.Edge] = a
		}
		a.n++
		a.v += v.Speed
		if v.Speed < 0.1 {
			a.halt++
		}
	}
	links := make([]live.Link, 0, len(byEdge))
	for e, a := range byEdge {
		links = append(links, live.Link{Edge: e, Ratio: a.v / float64(a.n) / s.edgeVmax[e], Count: a.n, Halting: a.halt})
	}
	sort.Slice(links, func(i, j int) bool { return links[i].Edge < links[j].Edge })
	s.m.Hub.Publish(s.run.ID, &live.Frame{
		Seq: s.seq, SimTime: s.simTime, Vehicles: vs, Names: s.names, Types: s.types,
		Signals: s.signals(), Links: links, Status: s.buildStatus(), Incidents: s.liveIncidents(),
	})
}

// maybePublishRTDB writes live state to XACT every 15 s of wall time when
// this run holds the network's live binding (XI-03, XI-07).
func (s *Session) maybePublishRTDB(final bool) {
	if s.m.Publisher == nil || !s.m.holdsBinding(s.network.ID, s.run.ID) {
		return
	}
	if !final && time.Since(s.lastRTDB) < 15*time.Second {
		return
	}
	if !s.rtdbBusy.CompareAndSwap(false, true) {
		return
	}
	s.lastRTDB = time.Now()
	interval := math.Max(s.simTime-s.rtdbSimFrom, s.stepLen)
	s.rtdbSimFrom = s.simTime
	devices := s.rtdbDevices(interval, final)
	go func() {
		defer s.rtdbBusy.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, d := range devices {
			if d.remove {
				if del, ok := s.m.Publisher.(deviceDeleter); ok {
					del.DeleteDevice(ctx, d.path, d.name)
				}
				continue
			}
			if err := s.m.Publisher.PublishDevice(ctx, d.path, d.name, d.groups); err != nil {
				s.m.Log.Warn("RTDB publish failed", "device", d.path+"."+d.name, "err", err)
				return
			}
		}
	}()
}

type rtdbDevice struct {
	path, name string
	groups     map[string]map[string]any
	remove     bool
}

type deviceDeleter interface {
	DeleteDevice(ctx context.Context, deviceType, name string) error
}

func (s *Session) rtdbDevices(intervalS float64, final bool) []rtdbDevice {
	base := "TRAFFIC." + s.network.DeviceName
	st := s.buildStatus()
	state := st.State
	if final {
		state = "idle"
	}
	out := []rtdbDevice{{path: base, name: "STATUS", groups: map[string]map[string]any{
		"status": {"mode": "simulation", "state": state, "run_id": s.run.ID, "scenario": s.scenario.Name,
			"sim_time_s": round2(s.simTime), "sim_clock": clock(s.simTime), "real_time_factor": st.RealTime},
		"kpi": {"vehicles_running": st.Running, "vehicles_inserted": st.Inserted, "vehicles_arrived": st.Arrived,
			"vehicles_waiting": st.Waiting, "teleports": st.Teleports, "mean_speed_kmh": st.MeanSpeedKMH},
	}}}
	queue := map[string]int{}
	flow := map[string]float64{}
	for _, d := range s.detectors {
		hours := intervalS / 3600
		if d.steps > 0 {
			d.lastFlow = float64(d.count) / hours
			d.lastOcc = d.occSum / float64(d.steps)
			if d.speedN > 0 {
				d.lastSpeed = d.speedSum / float64(d.speedN) * 3.6
			} else {
				d.lastSpeed = 0
			}
		}
		if d.Purpose == "stop_line" {
			queue[d.tl] += d.halting
		} else {
			flow[d.tl] += d.lastFlow
		}
		data := map[string]any{"flow_vph": math.Round(d.lastFlow), "occupancy_pct": round2(d.lastOcc), "speed_kmh": round2(d.lastSpeed), "count": d.count}
		if d.SimType() == "e2" {
			data["queue_veh"] = d.halting
		}
		fault := ""
		for _, f := range s.faulty.Faults {
			if f.Target == d.ID && s.simTime >= f.FromS && (f.ToS == 0 || s.simTime < f.ToS) {
				fault = f.Kind
			}
		}
		out = append(out, rtdbDevice{path: base + ".DETECTORS", name: d.Name, groups: map[string]map[string]any{
			"meta":   {"lat": d.Lat, "lon": d.Lon, "lane": d.Lane, "purpose": d.Purpose, "intersection": d.interDev, "type": d.Type},
			"data":   data,
			"status": {"fault": fault != "", "fault_kind": fault, "source": "simulation"},
		}})
		d.count, d.occSum, d.speedSum, d.speedN, d.steps = 0, 0, 0, 0, 0
	}
	sigs := s.signals()
	for _, in := range s.inters {
		sg := sigs[in.TLID]
		controller := s.scenario.Control.ControllerFor(in.ID)
		if _, ok := s.native[in.TLID]; ok {
			controller = "sumo_native"
		}
		out = append(out, rtdbDevice{path: base + ".INTERSECTIONS", name: in.DeviceName, groups: map[string]map[string]any{
			"meta":   {"lat": in.Lat, "lon": in.Lon, "name": in.Name, "junction_id": in.TLID, "external_ref": in.ExternalRef, "verified": in.Verified},
			"signal": {"stage": sg.Stage, "stage_elapsed_s": round2(sg.StageElapsed), "plan": sg.Plan, "cycle_s": sg.CycleS, "controller": controller, "mode": sg.Mode, "state": sg.State},
			"kpi":    {"queue_veh": queue[in.TLID], "flow_vph": math.Round(flow[in.TLID])},
		}})
	}
	// Corridors (XI-06): route geometry for the Area Map and live travel
	// time from the vehicles now on the corridor's roads.
	if len(s.network.Corridors) > 0 {
		speed := map[int][2]float64{}
		for _, v := range s.vehicles {
			if v.Edge >= 0 {
				a := speed[v.Edge]
				speed[v.Edge] = [2]float64{a[0] + v.Speed, a[1] + 1}
			}
		}
		for _, c := range s.network.Corridors {
			var coords [][2]float64
			tt, ff, length := 0.0, 0.0, 0.0
			for _, id := range c.Edges {
				e := s.net.Edges[id]
				if e == nil {
					continue
				}
				for _, pt := range e.CenterShape() {
					ll := s.net.LonLat(pt)
					coords = append(coords, [2]float64{round6(ll.Lon), round6(ll.Lat)})
				}
				vmax := math.Max(e.Speed(), 1)
				v := vmax
				if a, ok := speed[s.edgeIdx[id]]; ok && a[1] > 0 {
					v = math.Max(a[0]/a[1], 1)
				}
				tt += e.Length() / math.Min(v, vmax)
				ff += e.Length() / vmax
				length += e.Length()
			}
			color := c.Color
			if color == "" {
				color = "#7c3aed"
			}
			route, _ := json.Marshal(coords)
			out = append(out, rtdbDevice{path: base + ".CORRIDORS", name: ids.DeviceName(c.Name), groups: map[string]map[string]any{
				"route": {"coordinates": string(route), "name": c.Name, "color": color, "width": 5},
				"data":  {"travel_time_s": math.Round(tt), "free_flow_s": math.Round(ff), "tti": round2(tt / math.Max(ff, 1)), "speed_kmh": round2(length / math.Max(tt, 1) * 3.6), "source": "simulation"},
			}})
		}
	}
	// Incidents (Appendix C): short-lived devices, removed when cleared.
	for _, a := range s.incidents {
		name := "INC_" + strings.ToUpper(strings.ReplaceAll(a.ID, "-", ""))[:12]
		if a.state == incActive && !final {
			ends := ""
			if a.to > 0 {
				ends = clock(a.to)
			}
			out = append(out, rtdbDevice{path: base + ".INCIDENTS", name: name, groups: map[string]map[string]any{
				"meta":   {"lat": a.lat, "lon": a.lon, "type": a.Type, "name": a.Name},
				"status": {"active": true, "started": clock(a.from), "ends": ends, "source": a.Source},
			}})
			a.published = true
		} else if a.published {
			out = append(out, rtdbDevice{path: base + ".INCIDENTS", name: name, remove: true})
			a.published = false
		}
	}
	return out
}

// finish ends the run, collects results and releases resources.
func (s *Session) finish(state, reason string) {
	m := s.m
	if s.host != nil {
		s.host.End(context.Background(), state)
	}
	if s.conn != nil {
		if state == model.RunFailed {
			s.conn.Abort()
		} else if err := s.conn.Close(); err != nil && state != model.RunFailed {
			m.Log.Warn("closing TraCI", "run", s.run.ID, "err", err)
		}
	}
	if s.proc != nil {
		if err := s.proc.Wait(60 * time.Second); err != nil && state != model.RunFailed {
			m.Log.Warn("SUMO exit", "run", s.run.ID, "err", err)
		}
	}
	trips, partial, terr := kpi.ReadTripinfo(filepath.Join(s.dir, "outputs", "tripinfo.xml.gz"))
	if s.measures != nil {
		res := s.measures.Finish(math.Min(float64(s.endS), s.simTime))
		res.Trips = kpi.TripDistributions(trips, float64(s.measureS), math.Min(float64(s.endS), s.simTime))
		if err := writeResults(filepath.Join(s.dir, "results.json.gz"), res); err != nil {
			m.Log.Warn("results not written", "run", s.run.ID, "err", err)
		}
	}
	stats, serr := kpi.ReadStatistics(filepath.Join(s.dir, "outputs", "statistics.xml"))
	if serr != nil {
		// Fall back to live counters when SUMO wrote no statistics (failure).
		stats = kpi.Statistics{Loaded: s.loaded, Inserted: s.inserted, Running: s.running, Waiting: s.waiting, Teleports: s.teleports, Collisions: s.collided}
		partial = true
	}
	measureTo := int(math.Min(float64(s.endS), s.simTime))
	summary := kpi.Summarise(trips, stats, s.measureS, measureTo)
	summary.Partial = partial || terr != nil || state != model.RunCompleted || s.simTime < float64(s.endS)-1e-6
	summary.SimulatedS = math.Round(s.simTime - float64(s.beginS))
	summary.WallS = math.Round(time.Since(s.started).Seconds()*10) / 10
	if summary.WallS > 0 {
		summary.MeanRealTime = round2(summary.SimulatedS / summary.WallS)
	}
	if s.simTime < float64(s.measureS) {
		summary.DataQualityNotes = append(summary.DataQualityNotes, "The run ended during warm-up, so no trips were measured.")
	}
	now := time.Now().UTC()
	s.run.State, s.run.Summary, s.run.EndedAt, s.run.PID = state, &summary, &now, 0
	if reason != "" {
		s.run.Error = reason
	}
	if state == model.RunFailed {
		s.xactEvent("failed", "Run failed: "+reason)
	}
	var manifest Manifest
	if err := jsonUnmarshal(s.run.Manifest, &manifest); err == nil {
		manifest.EndedAt = &now
		writeJSON(filepath.Join(s.dir, "run.json"), manifest)
		s.run.Manifest, _ = jsonRaw(manifest)
	}
	if err := m.Store.SaveRun(context.Background(), s.run); err != nil {
		m.Log.Error("save finished run", "run", s.run.ID, "err", err)
	}
	switch state {
	case model.RunCompleted:
		s.event("completed", fmt.Sprintf("Run finished at %s: %d trips measured, mean delay %.0f s", clock(s.simTime), summary.Trips, summary.MeanDelayS), "")
	case model.RunFailed:
		s.event("failed", reason, "")
		m.Log.Warn("run failed", "run", s.run.ID, "reason", reason)
	case model.RunInterrupted:
		s.event("interrupted", reason, "")
	}
	m.Store.Audit(context.Background(), s.run.Tenant, s.run.Scope, s.actor, "run", s.run.ID, state, reason)
	s.maybePublishRTDB(true)
	s.publishFrame(true)
	m.Hub.End(s.run.ID, m.Hub.Latest(s.run.ID))
}

// exitEdges lists edges that leave the network (no onward turns), weighted
// by lane count, for entry flows without a destination.
func exitEdges(net *sumonet.Network) ([]string, []float64) {
	onward := map[string]bool{}
	for _, c := range net.Connections {
		if e := net.Edges[c.To]; e != nil && e.Normal() {
			onward[c.From] = true
		}
	}
	var ids []string
	var w []float64
	for _, e := range net.NormalEdges() {
		if !onward[e.ID] && len(e.Lanes) > 0 && e.Lanes[0].AllowsPassenger() {
			ids = append(ids, e.ID)
			w = append(w, float64(len(e.Lanes)))
		}
	}
	return ids, w
}

// nativePrograms maps intersection IDs to the SUMO program type
// (actuated, delay_based) for intersections assigned to SUMO's own logic.
func (s *Session) nativePrograms() map[string]string {
	out := map[string]string{}
	for _, in := range s.inters {
		if typ, ok := control.NativePrograms[s.scenario.Control.ControllerFor(in.ID)]; ok && len(in.Original.Phases) > 0 {
			out[in.ID] = typ
		}
	}
	return out
}

// writeNativePrograms writes SUMO programs derived from each intersection's
// original program: green phases get minimum and maximum durations, so
// SUMO's actuated or delay-based logic can extend or cut them.
func writeNativePrograms(path string, inters []model.Intersection, progs map[string]string) error {
	var b strings.Builder
	b.WriteString("<additional>\n")
	for _, in := range inters {
		typ, ok := progs[in.ID]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, `    <tlLogic id="%s" type="%s" programID="ts_%s" offset="%g">`+"\n", xmlAttr(in.TLID), typ, typ, in.Original.OffsetS)
		for _, ph := range in.Original.Phases {
			green := strings.ContainsAny(ph.State, "Gg") && !strings.ContainsAny(ph.State, "yY")
			if green {
				fmt.Fprintf(&b, `        <phase duration="%g" state="%s" minDur="%g" maxDur="%g"/>`+"\n", ph.DurationS, ph.State, math.Min(ph.DurationS, 5), math.Max(ph.DurationS*2, 30))
			} else {
				fmt.Fprintf(&b, `        <phase duration="%g" state="%s"/>`+"\n", ph.DurationS, ph.State)
			}
		}
		b.WriteString("    </tlLogic>\n")
	}
	b.WriteString("</additional>\n")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func runScale(v float64) float64 {
	if v <= 0 {
		return 1
	}
	return v
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func clock(t float64) string {
	sec := int(t) % 86400
	return fmt.Sprintf("%02d:%02d:%02d", sec/3600, sec%3600/60, sec%60)
}

func xmlAttr(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}
