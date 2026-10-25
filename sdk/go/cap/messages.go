// Package cap is the Go SDK for the Traffic Studio Control Adapter Protocol
// (CAP) v1 (spec §5.9). An adapter is an external control strategy: the
// service describes the intersections it controls when a run starts, sends a
// tick every control interval with signal and detector state, and applies
// the stage commands the adapter returns, through the safety supervisor.
//
// Messages are JSON over NATS:
//
//	adapter → service  xact.app.v1.{tenant}.traffic.{scope}.ingest.{adapter_id}
//	                   hello (request), heartbeat (publish); header X-Traffic-Adapter-Key
//	service → adapter  xact.app.v1.{tenant}.traffic.{scope}.request.ctl_{adapter_id}
//	                   describe, tick, end (requests the adapter answers)
//
// The JSON Schema in docs/cap/cap-v1.schema.json is authoritative.
package cap

// Protocol is the protocol version spoken by this package.
const Protocol = "cap/1"

// KeyHeader carries the adapter key on hello and heartbeat messages.
const KeyHeader = "X-Traffic-Adapter-Key"

// Message types.
const (
	TypeHello     = "hello"
	TypeWelcome   = "welcome"
	TypeError     = "error"
	TypeHeartbeat = "heartbeat"
	TypeDescribe  = "describe"
	TypeReady     = "ready"
	TypeTick      = "tick"
	TypeCommands  = "commands"
	TypeEnd       = "end"
)

// Command actions (CTL-09).
const (
	GotoStage = "goto_stage"
	Hold      = "hold"
	Release   = "release"
	Extend    = "extend"
	SetPlan   = "set_plan"
)

// Envelope is used to read the type of any message.
type Envelope struct {
	Type string `json:"type"`
}

// Hello introduces an adapter. Requires lists capabilities the adapter
// cannot work without (for example "plan_select"); runs whose sites lack
// them are refused at start.
type Hello struct {
	Type      string   `json:"type"`
	Protocol  string   `json:"protocol"`
	AdapterID string   `json:"adapter_id"`
	Name      string   `json:"name,omitempty"`
	Version   string   `json:"version,omitempty"`
	Modes     []string `json:"modes,omitempty"` // lockstep, realtime
	Requires  []string `json:"requires,omitempty"`
}

// Welcome answers a hello (Type "welcome" or "error").
type Welcome struct {
	Type       string  `json:"type"`
	Protocol   string  `json:"protocol,omitempty"`
	Error      string  `json:"error,omitempty"`
	HeartbeatS float64 `json:"heartbeat_s,omitempty"`
}

type Heartbeat struct {
	Type      string `json:"type"`
	AdapterID string `json:"adapter_id"`
}

// Describe is sent when a run starts (CTL-07). The adapter answers Ready.
type Describe struct {
	Type          string             `json:"type"`
	Protocol      string             `json:"protocol"`
	RunID         string             `json:"run_id"`
	ScenarioID    string             `json:"scenario_id"`
	Seed          int64              `json:"seed"`
	Sync          string             `json:"sync"` // lockstep or realtime
	IntervalS     float64            `json:"interval_s"`
	Observability string             `json:"observability"` // detectors_only or ground_truth
	BeginS        float64            `json:"begin_s"`
	EndS          float64            `json:"end_s"`
	Intersections []IntersectionDesc `json:"intersections"`
}

type IntersectionDesc struct {
	ID           string              `json:"id"`
	Name         string              `json:"name,omitempty"`
	Lon          float64             `json:"lon"`
	Lat          float64             `json:"lat"`
	SignalGroups []GroupDesc         `json:"signal_groups"`
	Stages       []StageDesc         `json:"stages"`
	Transitions  map[string][]string `json:"transitions,omitempty"` // empty: all moves permitted
	Plans        []string            `json:"plans,omitempty"`
	// PlanDetails gives the stored plans in full; the first is the plan
	// running when the run starts.
	PlanDetails  []PlanDesc     `json:"plan_details,omitempty"`
	Detectors    []DetectorDesc `json:"detectors"`
	Neighbours   []Neighbour    `json:"neighbours,omitempty"`
	Timing       Timing         `json:"timing"`
	Capabilities Capabilities   `json:"capabilities"`
}

type GroupDesc struct {
	ID       string   `json:"id"`
	Name     string   `json:"name,omitempty"`
	Type     string   `json:"type"` // traffic, pedestrian, bicycle
	Approach string   `json:"approach,omitempty"`
	Lanes    []string `json:"lanes,omitempty"`
}

type StageDesc struct {
	ID        string   `json:"id"`
	Name      string   `json:"name,omitempty"`
	Groups    []string `json:"groups"`
	MinGreenS float64  `json:"min_green_s"`
	MaxGreenS float64  `json:"max_green_s"`
	// Demand-dependent stages should only run when called; extension
	// detectors and gap time guide vehicle-actuated control.
	DemandDependent    bool     `json:"demand_dependent,omitempty"`
	DemandDetectors    []string `json:"demand_detectors,omitempty"`
	ExtensionDetectors []string `json:"extension_detectors,omitempty"`
	GapS               float64  `json:"gap_s,omitempty"`
}

// PlanDesc is a stored timing plan: the stage order and greens.
type PlanDesc struct {
	ID      string      `json:"id"`
	OffsetS float64     `json:"offset_s"`
	Stages  []PlanStage `json:"stages"`
	CycleS  float64     `json:"cycle_s"`
}

type PlanStage struct {
	Stage  string  `json:"stage"`
	GreenS float64 `json:"green_s"`
	// InterstageS is the interstage time after this stage's green.
	InterstageS float64 `json:"interstage_s"`
}

type DetectorDesc struct {
	ID      string   `json:"id"`
	Type    string   `json:"type"` // e1 (loop) or e2 (area)
	Lane    string   `json:"lane"`
	PosM    float64  `json:"pos_m"`
	LengthM float64  `json:"length_m,omitempty"`
	Purpose string   `json:"purpose"`          // stop_line or advance
	Groups  []string `json:"groups,omitempty"` // signal groups serving the lane
}

type Neighbour struct {
	ID        string  `json:"id"`
	DistanceM float64 `json:"distance_m"`
	FreeFlowS float64 `json:"free_flow_s"`
}

type Timing struct {
	AmberS    float64 `json:"amber_s"`
	AllRedS   float64 `json:"all_red_s"`
	RedAmberS float64 `json:"red_amber_s"`
	MinGreenS float64 `json:"min_green_s"`
}

type Capabilities struct {
	StageControl bool `json:"stage_control"`
	Hold         bool `json:"hold"`
	Extend       bool `json:"extend"`
	PlanSelect   bool `json:"plan_select"`
	Detectors    bool `json:"detectors"`
	Aspects      bool `json:"aspects"`
	GroundTruth  bool `json:"ground_truth"`
}

// Ready answers Describe. An adapter that cannot control the intersections
// sets Error; the run then starts without it (its intersections run their
// fallback plans) and the reason is logged.
type Ready struct {
	Type  string `json:"type"`
	Error string `json:"error,omitempty"`
}

// Tick is sent every control interval (CTL-08).
type Tick struct {
	Type          string             `json:"type"`
	RunID         string             `json:"run_id"`
	Seq           int64              `json:"seq"`
	SimTime       float64            `json:"sim_time"`
	IntervalS     float64            `json:"interval_s"`
	Intersections []IntersectionTick `json:"intersections"`
}

type IntersectionTick struct {
	ID            string            `json:"id"`
	Stage         string            `json:"stage"`
	NextStage     string            `json:"next_stage,omitempty"`
	InTransition  bool              `json:"in_transition"`
	StageElapsedS float64           `json:"stage_elapsed_s"`
	Mode          string            `json:"mode"` // adapter, fallback, normal, manual, off
	Plan          string            `json:"plan,omitempty"`
	SignalGroups  map[string]string `json:"signal_groups,omitempty"` // green, amber, red, red_amber, off
	Detectors     []DetectorTick    `json:"detectors"`
	PedDemands    []string          `json:"ped_demands,omitempty"`
	Faults        []string          `json:"faults,omitempty"`
	LastCommand   *CommandResult    `json:"last_command,omitempty"`
	// Measures are true per-tick values usable as rewards (CTL-04),
	// whatever the observability mode.
	Measures Measures `json:"measures"`
	// Priority lists emergency vehicles on the approaches (INC-02).
	Priority []PriorityRequest `json:"priority,omitempty"`
	// Approaches is only present in ground_truth observability (CTL-14).
	Approaches []Approach `json:"approaches,omitempty"`
}

// DetectorTick is detector data since the previous tick. Occupancy is a
// fraction (0..1); SpeedMS is -1 when unknown.
type DetectorTick struct {
	ID        string  `json:"id"`
	Count     int     `json:"count"`
	Occupancy float64 `json:"occupancy"`
	Presence  bool    `json:"presence"`
	SpeedMS   float64 `json:"speed_ms"`
	Fault     string  `json:"fault,omitempty"`
}

type Measures struct {
	QueueVeh   int     `json:"queue_veh"`  // halting vehicles on the approaches
	Vehicles   int     `json:"vehicles"`   // vehicles on the approaches
	WaitingS   float64 `json:"waiting_s"`  // vehicle-seconds halted during the interval
	Throughput int     `json:"throughput"` // vehicles that left the approaches during the interval
}

type Approach struct {
	Edge        string  `json:"edge"`
	Vehicles    int     `json:"vehicles"`
	QueueVeh    int     `json:"queue_veh"`
	MeanSpeedMS float64 `json:"mean_speed_ms"`
}

// PriorityRequest is an emergency vehicle approaching an intersection.
type PriorityRequest struct {
	Vehicle  string `json:"vehicle"`
	Approach string `json:"approach"` // edge ID
}

// CommandResult reports the outcome of the adapter's last command for an
// intersection.
type CommandResult struct {
	Seq        int64   `json:"seq"`
	Action     string  `json:"action"`
	Status     string  `json:"status"` // accepted, deferred, rejected
	Reason     string  `json:"reason,omitempty"`
	AppliesInS float64 `json:"applies_in_s,omitempty"`
}

// Commands answers a Tick.
type Commands struct {
	Type     string    `json:"type"`
	Seq      int64     `json:"seq"`
	Commands []Command `json:"commands"`
}

type Command struct {
	Intersection string  `json:"intersection"`
	Action       string  `json:"action"`
	Stage        string  `json:"stage,omitempty"`
	Plan         string  `json:"plan,omitempty"`
	Seconds      float64 `json:"seconds,omitempty"`
}

// End tells the adapter the run finished; it answers with an empty Ready.
type End struct {
	Type   string `json:"type"`
	RunID  string `json:"run_id"`
	Reason string `json:"reason,omitempty"`
}
