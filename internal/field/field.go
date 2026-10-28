// Package field is the common interface to signal controllers, simulated or
// real (spec §4.5, CTL-09/10). The same stage-level interface fronts the
// simulation's virtual controllers (through TraCI) and field controllers
// (UTMC UG405 over SNMP, later), so a control strategy written against it
// runs unchanged in simulation and on street.
//
// Adapters are pulled: the caller asks for a Snapshot and sends Commands.
// Adapters are not safe for concurrent use; the session calls them from its
// own loop.
package field

import "traffic-studio/internal/signal"

// Actions understood by Command. Adapters reject actions their capabilities
// do not include with reason "unsupported".
const (
	GotoStage = "goto_stage" // move to a stage as soon as the rules allow
	Hold      = "hold"       // stay in the current stage (up to maximum green)
	Release   = "release"    // return to local control
	Extend    = "extend"     // lengthen the current plan green by Seconds
	SetPlan   = "set_plan"   // select a timing plan from the next cycle
	Fallback  = "fallback"   // the strategy failed: run the local plan
)

// Capabilities says what an adapter supports (CTL-10).
type Capabilities struct {
	StageControl bool `json:"stage_control"`
	Hold         bool `json:"hold"`
	Extend       bool `json:"extend"`
	PlanSelect   bool `json:"plan_select"`
	Detectors    bool `json:"detectors"`
	Aspects      bool `json:"aspects"` // signal-group aspects are observable
	// CommandRefreshS > 0 means remote control lapses unless a command is
	// repeated within this many seconds (UG405 control bits).
	CommandRefreshS float64 `json:"command_refresh_s,omitempty"`
	// LatencyS is the expected delay before a command takes effect.
	LatencyS float64 `json:"latency_s,omitempty"`
}

// Site is one controlled intersection.
type Site struct {
	ID           string       `json:"id"`
	Name         string       `json:"name,omitempty"`
	Stages       []string     `json:"stages"`
	Plans        []string     `json:"plans,omitempty"`
	Detectors    []string     `json:"detectors,omitempty"`
	Capabilities Capabilities `json:"capabilities"`
}

// SignalState is a site's controller state.
type SignalState struct {
	Site         string  `json:"site"`
	Stage        string  `json:"stage"`
	NextStage    string  `json:"next_stage,omitempty"`
	InTransition bool    `json:"in_transition"`
	StageElapsed float64 `json:"stage_elapsed_s"`
	Mode         string  `json:"mode"` // normal, remote, fallback, manual, off
	Plan         string  `json:"plan,omitempty"`
	CycleSecond  float64 `json:"cycle_second,omitempty"`
	Comms        bool    `json:"comms"` // false while the site cannot be reached
}

// DetectorReading is a detector's state at snapshot time. Count is
// cumulative so a missed snapshot loses nothing.
type DetectorReading struct {
	ID        string  `json:"id"`
	Site      string  `json:"site"`
	Count     int     `json:"count"`
	Occupancy float64 `json:"occupancy"` // percent, over the latest interval the source reports (a simulation step for the simulator)
	SpeedMS   float64 `json:"speed_ms"`  // -1 when unknown
	Present   bool    `json:"present"`
	Fault     string  `json:"fault,omitempty"` // set when the adapter knows the reading is bad
}

// Snapshot is the state of all sites at Time (simulation or field seconds).
type Snapshot struct {
	Time      float64           `json:"time"`
	Signals   []SignalState     `json:"signals"`
	Detectors []DetectorReading `json:"detectors"`
}

// Command is a stage-level request for one site.
type Command struct {
	Site    string  `json:"site"`
	Action  string  `json:"action"`
	Stage   string  `json:"stage,omitempty"`
	Plan    string  `json:"plan,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
}

// Result reports what happened to a command.
type Result = signal.CommandResult

// Adapter is the common controller interface.
type Adapter interface {
	Sites() []Site
	Snapshot() Snapshot
	Command(Command) Result
}

func rejected(reason string) Result { return Result{Status: "rejected", Reason: reason} }

// supports reports whether caps allow action.
func supports(caps Capabilities, action string) bool {
	switch action {
	case GotoStage:
		return caps.StageControl
	case Hold:
		return caps.Hold
	case Extend:
		return caps.Extend
	case SetPlan:
		return caps.PlanSelect
	case Release, Fallback:
		return true
	}
	return false
}
