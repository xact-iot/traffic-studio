package session

import (
	"fmt"
	"math"
	"strings"

	"traffic-studio/internal/field"
	"traffic-studio/internal/ids"
	"traffic-studio/internal/live"
	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
	"traffic-studio/internal/traci"
)

// Incident states.
const (
	incPending = "pending"
	incActive  = "active"
	incEnded   = "ended"
)

// Vehicle types created for incidents: emergency vehicles, and blockers
// (accident or stalled vehicles), which may stand on closed lanes.
const (
	emergencyType = "ts_emergency"
	blockerType   = "ts_blocker"
)

// ensureType creates an incident vehicle type in SUMO once.
func (s *Session) ensureType(id, class string, speedFactor float64) error {
	if s.madeTypes[id] {
		return nil
	}
	if err := s.conn.Batch([]traci.SetCommand{
		traci.CopyType("passenger", id),
		traci.SetString(traci.DomVehicleType, traci.VarVehicleClass, id, class),
		traci.SetDouble(traci.DomVehicleType, traci.VarSpeedFactor, id, speedFactor),
	}); err != nil {
		return err
	}
	if s.madeTypes == nil {
		s.madeTypes = map[string]bool{}
	}
	s.madeTypes[id] = true
	return nil
}

type activeIncident struct {
	model.Incident
	from, to  float64 // absolute simulation seconds; to 0 = end of run
	state     string
	restore   []traci.SetCommand
	vehicles  []string
	fault     int // index in faulty.Faults + 1; 0 = none
	inserted  int
	failure   string
	lon, lat  float64
	published bool // has an RTDB device
}

// ValidIncidentType reports whether t is a supported type.
func ValidIncidentType(t string) bool {
	switch t {
	case model.IncLaneClosure, model.IncRoadClosure, model.IncSpeedLimit, model.IncAccident, model.IncStalled,
		model.IncSignalFailure, model.IncDetectorFault, model.IncCommsFailure, model.IncDemandSurge, model.IncWeather, model.IncEmergency:
		return true
	}
	return false
}

// checkIncident validates an incident against the network.
func (s *Session) checkIncident(inc *model.Incident) error {
	if !ValidIncidentType(inc.Type) {
		return fmt.Errorf("unknown incident type %q", inc.Type)
	}
	if inc.DurationS < 0 || inc.DurationS > 48*3600 {
		return fmt.Errorf("incident duration must be between 0 and 48 hours")
	}
	for _, e := range inc.Edges {
		if s.net.Edges[e] == nil {
			return fmt.Errorf("unknown edge %s", e)
		}
	}
	for _, l := range inc.Lanes {
		if s.net.Lanes[l] == nil {
			return fmt.Errorf("unknown lane %s", l)
		}
	}
	needEdges := func() error {
		if len(inc.Edges) == 0 && len(inc.Lanes) == 0 {
			return fmt.Errorf("%s needs edges or lanes", inc.Type)
		}
		return nil
	}
	switch inc.Type {
	case model.IncLaneClosure, model.IncAccident, model.IncStalled:
		if len(inc.Lanes) == 0 {
			return fmt.Errorf("%s needs lanes", inc.Type)
		}
	case model.IncRoadClosure:
		if len(inc.Edges) == 0 {
			return fmt.Errorf("road closure needs edges")
		}
	case model.IncSpeedLimit:
		if err := needEdges(); err != nil {
			return err
		}
		if inc.SpeedMS <= 0 || inc.SpeedMS > 70 {
			return fmt.Errorf("speed limit must be between 0 and 70 m/s")
		}
	case model.IncSignalFailure, model.IncCommsFailure:
		if s.sim.Controller(inc.Intersection) == nil {
			return fmt.Errorf("%s needs a controllable intersection", inc.Type)
		}
		if inc.Type == model.IncSignalFailure && inc.Mode != "" && inc.Mode != "dark" && inc.Mode != "flashing" {
			return fmt.Errorf("signal failure mode must be dark or flashing")
		}
	case model.IncDetectorFault:
		if s.detByID[inc.Detector] == nil {
			return fmt.Errorf("unknown detector %s", inc.Detector)
		}
		switch inc.Mode {
		case field.FaultStuckOn, field.FaultStuckOff, field.FaultIntermittent, field.FaultNoisy, field.FaultBias:
		default:
			return fmt.Errorf("detector fault mode must be stuck_on, stuck_off, intermittent, noisy or bias")
		}
	case model.IncDemandSurge:
		if len(inc.Edges) == 0 || inc.ToEdge == "" || s.net.Edges[inc.ToEdge] == nil {
			return fmt.Errorf("demand surge needs an entry edge and a destination edge")
		}
		if inc.VehPerHour <= 0 || inc.VehPerHour > 5000 {
			return fmt.Errorf("extra flow must be between 1 and 5000 vehicles per hour")
		}
	case model.IncWeather:
		if inc.Value <= 0 || inc.Value > 1.5 || inc.HeadwayFactor < 0 || inc.HeadwayFactor > 3 {
			return fmt.Errorf("weather speed factor must be in (0, 1.5] and headway factor in [0, 3]")
		}
	case model.IncEmergency:
		if len(inc.Edges) < 2 {
			return fmt.Errorf("emergency vehicle needs a start and an end edge")
		}
	}
	return nil
}

// planIncidents loads the scenario's incidents.
func (s *Session) planIncidents() error {
	for _, inc := range s.scenario.Incidents {
		inc := inc
		if inc.ID == "" {
			inc.ID = ids.New()
		}
		if err := s.checkIncident(&inc); err != nil {
			return fmt.Errorf("incident %s: %w", inc.Name, err)
		}
		inc.Source = "planned"
		if inc.DurationS > 0 && float64(s.measureS)+inc.StartS+inc.DurationS <= float64(s.beginS) {
			continue // over before a fork's start
		}
		s.addIncident(inc)
	}
	return nil
}

func (s *Session) addIncident(inc model.Incident) *activeIncident {
	a := &activeIncident{Incident: inc, state: incPending}
	a.from = float64(s.measureS) + inc.StartS
	if inc.DurationS > 0 {
		a.to = a.from + inc.DurationS
	}
	a.lon, a.lat = s.incidentPlace(&inc)
	s.incidents = append(s.incidents, a)
	return a
}

// incidentPlace returns where to show an incident on the map.
func (s *Session) incidentPlace(inc *model.Incident) (float64, float64) {
	if inc.Lon != 0 || inc.Lat != 0 {
		return inc.Lon, inc.Lat
	}
	if inc.Intersection != "" {
		for _, in := range s.inters {
			if in.ID == inc.Intersection {
				return in.Lon, in.Lat
			}
		}
	}
	if d := s.detByID[inc.Detector]; d != nil {
		return d.Lon, d.Lat
	}
	var shape []sumonet.Point
	pos := inc.PosM
	if len(inc.Lanes) > 0 {
		shape = s.net.Lanes[inc.Lanes[0]].Shape
	} else if len(inc.Edges) > 0 {
		e := s.net.Edges[inc.Edges[0]]
		shape = e.CenterShape()
		if pos == 0 {
			pos = e.Length() / 2
		}
	}
	if len(shape) == 0 {
		// Network-wide (weather): the network's centre.
		b := s.version.BBox
		return (b.West + b.East) / 2, (b.South + b.North) / 2
	}
	p := pointAt(shape, pos)
	ll := s.net.LonLat(p)
	return ll.Lon, ll.Lat
}

func pointAt(shape []sumonet.Point, pos float64) sumonet.Point {
	for i := 1; i < len(shape); i++ {
		a, b := shape[i-1], shape[i]
		d := math.Hypot(b.X-a.X, b.Y-a.Y)
		if pos <= d && d > 0 {
			f := pos / d
			return sumonet.Point{X: a.X + f*(b.X-a.X), Y: a.Y + f*(b.Y-a.Y)}
		}
		pos -= d
	}
	return shape[len(shape)-1]
}

// updateIncidents starts and ends incidents on time and feeds surges.
func (s *Session) updateIncidents() error {
	for _, a := range s.incidents {
		switch a.state {
		case incPending:
			if s.simTime+1e-6 >= a.from {
				if err := s.startIncident(a); err != nil {
					a.state = incEnded
					s.event("incident_failed", fmt.Sprintf("%s could not start: %v", s.incidentLabel(a), err), a.CreatedBy)
				}
			}
		case incActive:
			if a.to > 0 && s.simTime+1e-6 >= a.to {
				s.endIncident(a, "")
				continue
			}
			if a.Type == model.IncDemandSurge {
				s.surge(a)
			}
		}
	}
	return nil
}

func (s *Session) incidentLabel(a *activeIncident) string {
	label := strings.ReplaceAll(a.Type, "_", " ")
	if a.Name != "" {
		label = a.Name + " (" + label + ")"
	}
	return strings.ToUpper(label[:1]) + label[1:]
}

func (s *Session) laneIndex(lane string) byte {
	if l := s.net.Lanes[lane]; l != nil {
		return byte(l.Index)
	}
	return 0
}

// closeLanes disallows traffic on lanes (except exempt classes) and
// remembers how to reopen them.
func (s *Session) closeLanes(a *activeIncident, lanes []string) error {
	// Emergency vehicles may always pass; "authority" keeps the list
	// non-empty (an empty list would allow everything).
	allowed := append([]string{"authority", "emergency"}, a.ExemptClasses...)
	var cmds []traci.SetCommand
	for _, l := range lanes {
		v, err := s.conn.Get(traci.DomLane, traci.LaneAllowed, l)
		if err != nil {
			return err
		}
		a.restore = append(a.restore, traci.SetStringList(traci.DomLane, traci.LaneAllowed, l, v.Strs))
		cmds = append(cmds, traci.SetStringList(traci.DomLane, traci.LaneAllowed, l, allowed))
	}
	return s.conn.Batch(cmds)
}

func (s *Session) roadLanes(edges []string) []string {
	var out []string
	for _, e := range edges {
		for _, l := range s.net.Edges[e].Lanes {
			if !strings.Contains(" "+l.Allow+" ", " pedestrian ") || strings.Contains(l.Allow, "passenger") || l.Allow == "" {
				out = append(out, l.ID)
			}
		}
	}
	return out
}

func (s *Session) setSpeeds(a *activeIncident, lanes []string, speed float64) error {
	var cmds []traci.SetCommand
	for _, l := range lanes {
		v, err := s.conn.Get(traci.DomLane, traci.VarMaxSpeed, l)
		if err != nil {
			return err
		}
		a.restore = append(a.restore, traci.SetDouble(traci.DomLane, traci.VarMaxSpeed, l, v.Double))
		cmds = append(cmds, traci.SetDouble(traci.DomLane, traci.VarMaxSpeed, l, speed))
	}
	return s.conn.Batch(cmds)
}

// block inserts a stopped vehicle on a lane at pos.
func (s *Session) block(a *activeIncident, lane string, i int) error {
	l := s.net.Lanes[lane]
	pos := math.Max(1, math.Min(a.PosM, l.Length-1))
	if a.PosM == 0 {
		pos = l.Length / 2
	}
	dur := a.DurationS
	if dur <= 0 {
		dur = 48 * 3600
	}
	if err := s.ensureType(blockerType, "ignoring", 1); err != nil {
		return err
	}
	route := "ts_inc_" + a.ID[len(a.ID)-8:] + fmt.Sprint("_", i)
	veh := "incident_" + a.ID[len(a.ID)-8:] + fmt.Sprint("_", i)
	err := s.conn.Batch([]traci.SetCommand{
		traci.AddRoute(route, []string{l.Edge}),
		traci.AddVehicle(veh, route, blockerType, "now", fmt.Sprint(l.Index), fmt.Sprintf("%.2f", pos), "0"),
		traci.SetStop(veh, l.Edge, math.Min(pos+0.5, l.Length), byte(l.Index), dur),
	})
	if err == nil {
		a.vehicles = append(a.vehicles, veh)
	}
	return err
}

func (s *Session) startIncident(a *activeIncident) error {
	var err error
	switch a.Type {
	case model.IncLaneClosure:
		err = s.closeLanes(a, a.Lanes)
	case model.IncRoadClosure:
		err = s.closeLanes(a, s.roadLanes(a.Edges))
	case model.IncSpeedLimit:
		lanes := s.roadLanes(a.Edges)
		if len(a.Edges) == 0 {
			lanes = a.Lanes
		}
		if err = s.setSpeeds(a, lanes, a.SpeedMS); err == nil && len(a.Edges) > 0 && len(a.Lanes) > 0 {
			err = s.closeLanes(a, a.Lanes) // roadworks with a lane closed
		}
	case model.IncAccident, model.IncStalled:
		lanes := a.Lanes
		if a.Type == model.IncStalled {
			lanes = lanes[:1]
		}
		for i, l := range lanes {
			if err = s.block(a, l, i); err != nil {
				break
			}
		}
		if err == nil && a.Type == model.IncAccident && a.SpeedMS > 0 {
			// Rubbernecking: slower traffic on the rest of the road.
			err = s.setSpeeds(a, s.roadLanes([]string{s.net.Lanes[a.Lanes[0]].Edge}), a.SpeedMS)
		}
	case model.IncSignalFailure:
		mode := a.Mode
		if mode == "" {
			mode = "dark"
		}
		s.sim.Controller(a.Intersection).SetFailure(mode)
	case model.IncDetectorFault, model.IncCommsFailure:
		f := model.Fault{Kind: a.Mode, Target: a.Detector, FromS: a.from, ToS: a.to, Value: a.Value}
		if a.Type == model.IncCommsFailure {
			f.Kind, f.Target = field.FaultCommsLoss, a.Intersection
		}
		if f.Kind == field.FaultBias {
			f.Value = 1 + a.Value/100 // entered as a percentage
		}
		s.faulty.Faults = append(s.faulty.Faults, f)
		a.fault = len(s.faulty.Faults)
	case model.IncDemandSurge:
		err = s.conn.Batch([]traci.SetCommand{traci.AddRoute("ts_surge_"+a.ID, []string{a.Edges[0], a.ToEdge})})
	case model.IncWeather:
		err = s.weather(a)
	case model.IncEmergency:
		err = s.emergency(a)
	}
	if err != nil {
		s.conn.Batch(a.restore)
		a.restore = nil
		return err
	}
	a.state = incActive
	until := "until the end of the run"
	if a.to > 0 {
		until = "until " + clock(a.to)
	}
	s.event("incident_started", fmt.Sprintf("%s, %s", s.incidentLabel(a), until), a.CreatedBy)
	return nil
}

func (s *Session) weather(a *activeIncident) error {
	if len(a.Edges) > 0 {
		// An area: scale its speed limits.
		var cmds []traci.SetCommand
		for _, l := range s.roadLanes(a.Edges) {
			v, err := s.conn.Get(traci.DomLane, traci.VarMaxSpeed, l)
			if err != nil {
				return err
			}
			a.restore = append(a.restore, traci.SetDouble(traci.DomLane, traci.VarMaxSpeed, l, v.Double))
			cmds = append(cmds, traci.SetDouble(traci.DomLane, traci.VarMaxSpeed, l, v.Double*a.Value))
		}
		return s.conn.Batch(cmds)
	}
	// The whole network: driver behaviour of every vehicle type.
	var cmds []traci.SetCommand
	for _, t := range s.types {
		if t.ID == emergencyType || t.ID == blockerType {
			continue
		}
		sf, err := s.conn.Get(traci.DomVehicleType, traci.VarSpeedFactor, t.ID)
		if err != nil {
			return err
		}
		a.restore = append(a.restore, traci.SetDouble(traci.DomVehicleType, traci.VarSpeedFactor, t.ID, sf.Double))
		cmds = append(cmds, traci.SetDouble(traci.DomVehicleType, traci.VarSpeedFactor, t.ID, sf.Double*a.Value))
		if a.HeadwayFactor > 0 {
			tau, err := s.conn.Get(traci.DomVehicleType, traci.VarTau, t.ID)
			if err != nil {
				return err
			}
			a.restore = append(a.restore, traci.SetDouble(traci.DomVehicleType, traci.VarTau, t.ID, tau.Double))
			cmds = append(cmds, traci.SetDouble(traci.DomVehicleType, traci.VarTau, t.ID, tau.Double*a.HeadwayFactor))
		}
	}
	return s.conn.Batch(cmds)
}

func (s *Session) emergency(a *activeIncident) error {
	if err := s.ensureType(emergencyType, "emergency", 1.3); err != nil {
		return err
	}
	route := "ts_em_" + a.ID
	veh := "emergency_" + a.ID[len(a.ID)-8:]
	err := s.conn.Batch([]traci.SetCommand{
		traci.AddRoute(route, []string{a.Edges[0], a.Edges[len(a.Edges)-1]}),
		traci.AddVehicle(veh, route, emergencyType, "now", "best", "base", "max"),
	})
	if err == nil {
		a.vehicles = append(a.vehicles, veh)
	}
	return err
}

// surge inserts the extra flow evenly over time.
func (s *Session) surge(a *activeIncident) {
	due := int((s.simTime - a.from) * a.VehPerHour / 3600)
	var cmds []traci.SetCommand
	for ; a.inserted < due && a.inserted < 10000; a.inserted++ {
		id := fmt.Sprintf("surge_%s_%d", a.ID[len(a.ID)-8:], a.inserted)
		cmds = append(cmds, traci.AddVehicle(id, "ts_surge_"+a.ID, "passenger", "now", "best", "base", "max"))
	}
	if err := s.conn.Batch(cmds); err != nil {
		s.m.Log.Warn("demand surge", "run", s.run.ID, "err", err)
	}
}

// endIncident restores the network; reason "" means it ran its course.
func (s *Session) endIncident(a *activeIncident, by string) {
	if a.state != incActive {
		a.state = incEnded
		return
	}
	if err := s.conn.Batch(a.restore); err != nil {
		s.m.Log.Warn("incident restore", "run", s.run.ID, "err", err)
	}
	for _, v := range a.vehicles {
		if a.Type != model.IncEmergency {
			s.conn.Batch([]traci.SetCommand{traci.RemoveVehicle(v)}) // may have left already
		}
	}
	switch a.Type {
	case model.IncSignalFailure:
		s.sim.Controller(a.Intersection).SetFailure("")
	case model.IncDetectorFault, model.IncCommsFailure:
		s.faulty.Faults[a.fault-1].ToS = s.simTime
	}
	a.state = incEnded
	a.to = s.simTime
	msg := s.incidentLabel(a) + " ended"
	if by != "" {
		msg = s.incidentLabel(a) + " cleared"
	}
	s.event("incident_ended", msg, by)
}

// incidentCommand adds, clears or extends an incident during a run
// (INC-01, INC-04). Ad-hoc incidents start now unless StartS is later.
func (s *Session) incidentCommand(action string, inc model.Incident, actor string) (model.Incident, error) {
	switch action {
	case "add":
		if inc.ID == "" {
			inc.ID = ids.New()
		}
		if err := s.checkIncident(&inc); err != nil {
			return inc, err
		}
		inc.Source, inc.CreatedBy = "adhoc", actor
		// Ad-hoc incidents start now (StartS is relative to the measurement
		// start, so it is negative during warm-up).
		inc.StartS = math.Floor(s.simTime - float64(s.measureS))
		a := s.addIncident(inc)
		s.run.Incidents = append(s.run.Incidents, inc)
		s.setState(s.run.State) // persist the run's ad-hoc incidents
		if err := s.updateIncidents(); err != nil {
			return inc, err
		}
		if a.state == incEnded {
			return inc, fmt.Errorf("the incident could not start; see the event log")
		}
		return a.Incident, nil
	case "clear", "extend":
		for _, a := range s.incidents {
			if a.ID != inc.ID || a.state == incEnded {
				continue
			}
			if action == "clear" {
				if a.state == incPending {
					a.state = incEnded
					s.event("incident_ended", s.incidentLabel(a)+" cancelled", actor)
				} else {
					s.endIncident(a, actor)
				}
				return a.Incident, nil
			}
			if inc.DurationS <= 0 {
				return a.Incident, fmt.Errorf("extend needs a number of seconds")
			}
			if a.to == 0 {
				return a.Incident, fmt.Errorf("this incident already lasts until the end of the run")
			}
			a.to += inc.DurationS
			a.DurationS += inc.DurationS
			if a.fault > 0 {
				s.faulty.Faults[a.fault-1].ToS = a.to
			}
			s.event("incident_extended", fmt.Sprintf("%s extended until %s", s.incidentLabel(a), clock(a.to)), actor)
			return a.Incident, nil
		}
		return inc, fmt.Errorf("no such active incident")
	}
	return inc, fmt.Errorf("unknown incident action %q", action)
}

// liveIncidents lists active and pending incidents for the map (INC-03).
func (s *Session) liveIncidents() []live.Incident {
	var out []live.Incident
	for _, a := range s.incidents {
		if a.state == incEnded && s.simTime-a.to > 60 {
			continue
		}
		out = append(out, live.Incident{ID: a.ID, Type: a.Type, Name: a.Name, Lon: round6(a.lon), Lat: round6(a.lat),
			State: a.state, FromS: a.from, ToS: a.to, Source: a.Source})
	}
	return out
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }
