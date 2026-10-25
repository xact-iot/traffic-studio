// Package live defines the snapshot a running session publishes for streams
// and the RTDB, so the session and stream packages stay independent.
package live

import (
	"sync"

	"traffic-studio/internal/model"
)

// Vehicle flags.
const (
	FlagBraking   = 1
	FlagStopped   = 2
	FlagEmergency = 4
)

type Vehicle struct {
	Key     int // stable per run; maps to SUMO ID in the dictionary
	Type    int // index into Frame.Types
	Lon     float64
	Lat     float64
	Heading float64 // compass degrees
	Speed   float64 // m/s
	Flags   uint8
	Edge    int     // geometry edge index, -1 when on an internal junction lane
	Pos     float64 // distance along the lane (m); not streamed
}

type Signal struct {
	State        string  `json:"s"`
	Stage        string  `json:"st,omitempty"`
	StageElapsed float64 `json:"el"`
	Plan         string  `json:"p,omitempty"`
	Mode         string  `json:"m"`
	CycleS       float64 `json:"c,omitempty"`
	CycleSecond  float64 `json:"cs,omitempty"`
}

type Link struct {
	Edge    int
	Ratio   float64 // mean speed / speed limit
	Count   int
	Halting int
}

type Status struct {
	RunID        string  `json:"run_id"`
	NetworkID    string  `json:"network_id"`
	ScenarioID   string  `json:"scenario_id"`
	State        string  `json:"state"`
	SimTime      float64 `json:"sim_time"`
	BeginS       int     `json:"begin_s"`
	MeasureS     int     `json:"measure_s"`
	EndS         int     `json:"end_s"`
	Speed        float64 `json:"speed"` // requested factor; 0 = as fast as possible
	RealTime     float64 `json:"real_time_factor"`
	Running      int     `json:"running"`
	Inserted     int     `json:"inserted"`
	Arrived      int     `json:"arrived"`
	Waiting      int     `json:"waiting"`
	Teleports    int     `json:"teleports"`
	MeanSpeedKMH float64 `json:"mean_speed_kmh"`
	StepMS       float64 `json:"step_ms"`
	Viewers      int     `json:"viewers"`
	Error        string  `json:"error,omitempty"`
	// Controllers other than fixed time, with their health (SIM-04).
	Controllers []ControllerStatus `json:"controllers,omitempty"`
}

// ControllerStatus is a control strategy's health in a run.
type ControllerStatus struct {
	Name          string  `json:"name"`
	State         string  `json:"state"` // ok, fallback, error
	Sites         int     `json:"sites"`
	Missed        int     `json:"missed"`
	LatencyMS     float64 `json:"latency_ms"`
	Interventions int     `json:"interventions"`
}

// VehicleType describes a type for the client's renderer.
type VehicleType struct {
	ID     string  `json:"id"`
	Class  string  `json:"class"`
	Length float64 `json:"length"`
	Width  float64 `json:"width"`
}

// Frame is one published snapshot. Frames are immutable once published.
type Frame struct {
	Seq       uint64
	SimTime   float64
	Vehicles  []Vehicle
	Names     *NameTable // shared, append-only: key -> SUMO ID and type
	Types     []VehicleType
	Signals   map[string]Signal
	Links     []Link
	Status    Status
	Incidents []Incident
}

// Incident is shown on the map and timeline (INC-03).
type Incident struct {
	ID     string  `json:"id"`
	Type   string  `json:"type"`
	Name   string  `json:"name,omitempty"`
	Lon    float64 `json:"lon"`
	Lat    float64 `json:"lat"`
	State  string  `json:"state"` // pending, active, ended
	FromS  float64 `json:"from_s"`
	ToS    float64 `json:"to_s,omitempty"`
	Source string  `json:"source"`
}

// Event is forwarded to viewers as it happens.
type Event = model.RunEvent

// NameTable maps vehicle keys to SUMO IDs and type indexes. It is shared
// between the session (writer) and stream clients (readers).
type NameTable struct {
	mu    sync.RWMutex
	ids   []string
	types []int
}

// Add registers a vehicle and returns its key.
func (t *NameTable) Add(id string, typ int) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ids = append(t.ids, id)
	t.types = append(t.types, typ)
	return len(t.ids) - 1
}

// Get returns the SUMO ID and type index of key.
func (t *NameTable) Get(key int) (string, int) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if key < 0 || key >= len(t.ids) {
		return "", 0
	}
	return t.ids[key], t.types[key]
}
