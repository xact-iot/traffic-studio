// Package model holds the domain types shared by the store, importer,
// signal engine, sessions and API. Field names follow the feature spec.
package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"traffic-studio/internal/geo"
)

// Area is the imported region: a bounding box or a polygon ring (lon/lat).
type Area struct {
	Type string       `json:"type"` // "bbox" or "polygon"
	Ring []geo.LonLat `json:"ring"` // closed ring, first point repeated last
}

func (a Area) MarshalJSON() ([]byte, error) {
	coords := make([][2]float64, len(a.Ring))
	for i, p := range a.Ring {
		coords[i] = [2]float64{p.Lon, p.Lat}
	}
	return json.Marshal(struct {
		Type        string       `json:"type"`
		Coordinates [][2]float64 `json:"coordinates"`
	}{a.Type, coords})
}

func (a *Area) UnmarshalJSON(b []byte) error {
	var raw struct {
		Type        string       `json:"type"`
		Coordinates [][2]float64 `json:"coordinates"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	a.Type = raw.Type
	a.Ring = make([]geo.LonLat, len(raw.Coordinates))
	for i, c := range raw.Coordinates {
		a.Ring[i] = geo.LonLat{Lon: c[0], Lat: c[1]}
	}
	return nil
}

// Normalize validates the area and closes its ring.
func (a *Area) Normalize() error {
	switch a.Type {
	case "bbox":
		if len(a.Ring) < 2 {
			return errors.New("bbox needs two corners")
		}
		b := geo.BoundsOf(a.Ring)
		if !b.Valid() {
			return errors.New("invalid bounding box")
		}
		a.Ring = b.Polygon()
	case "polygon":
		if len(a.Ring) < 3 {
			return errors.New("polygon needs at least three points")
		}
		if len(a.Ring) > 500 {
			return errors.New("polygon has too many points (max 500)")
		}
		if a.Ring[0] != a.Ring[len(a.Ring)-1] {
			a.Ring = append(a.Ring, a.Ring[0])
		}
		for _, p := range a.Ring {
			if p.Lon < -180 || p.Lon > 180 || p.Lat < -90 || p.Lat > 90 {
				return errors.New("polygon point out of range")
			}
		}
		if geo.SelfIntersects(a.Ring) {
			return errors.New("polygon edges cross each other")
		}
	default:
		return errors.New("area type must be bbox or polygon")
	}
	return nil
}

func (a Area) BBox() geo.BBox { return geo.BoundsOf(a.Ring) }
func (a Area) KM2() float64   { return geo.AreaKM2(a.Ring) }

// TimingDefaults are scenario-level signal timing settings (SCN-09). A value
// set explicitly on an intersection overrides them.
type TimingDefaults struct {
	AmberS             float64 `json:"amber_s"`
	AllRedMinS         float64 `json:"all_red_min_s"`
	RedAmberS          float64 `json:"red_amber_s"` // 0 where red-amber is not used
	MinGreenS          float64 `json:"min_green_s"`
	PedWalkMinS        float64 `json:"ped_walk_min_s"`
	PedClearanceMinS   float64 `json:"ped_clearance_min_s"`
	PedWalkingSpeedMPS float64 `json:"ped_walking_speed_mps"`
}

func (t TimingDefaults) Validate() error {
	switch {
	case t.AmberS < 2 || t.AmberS > 8:
		return errors.New("amber must be between 2 and 8 s")
	case t.AllRedMinS < 0 || t.AllRedMinS > 10:
		return errors.New("minimum all-red must be between 0 and 10 s")
	case t.RedAmberS < 0 || t.RedAmberS > 3:
		return errors.New("red-amber must be between 0 and 3 s")
	case t.MinGreenS < 1 || t.MinGreenS > 30:
		return errors.New("minimum green must be between 1 and 30 s")
	case t.PedWalkMinS < 0 || t.PedWalkMinS > 30:
		return errors.New("minimum pedestrian walk must be between 0 and 30 s")
	case t.PedClearanceMinS < 0 || t.PedClearanceMinS > 60:
		return errors.New("minimum pedestrian clearance must be between 0 and 60 s")
	case t.PedWalkingSpeedMPS < 0.5 || t.PedWalkingSpeedMPS > 2:
		return errors.New("pedestrian walking speed must be between 0.5 and 2 m/s")
	}
	return nil
}

// RegionProfile seeds new networks and scenarios (SIG-07, SIG-08).
type RegionProfile struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	DrivingSide string         `json:"driving_side"`
	Units       string         `json:"units"`
	TimeZone    string         `json:"time_zone"`
	Holidays    string         `json:"holidays"` // calendar ID
	Timing      TimingDefaults `json:"timing"`
	// UrbanSpeedKMH is the general urban speed limit. On import it replaces
	// SUMO's rural-style typemap speeds for primary, secondary and tertiary
	// roads (and their links) that have no maxspeed tag. Zero keeps them.
	UrbanSpeedKMH float64 `json:"urban_speed_kmh,omitempty"`
	Verified      bool    `json:"verified"`
	Note          string  `json:"note,omitempty"`
}

// Profiles available in P1. South Africa uses the defaults the user supplied
// (amber 4 s, all-red minimum 1 s, pedestrian walk minimum 1 s, pedestrian
// clearance minimum 5 s). Minimum green 5 s is this project's own default.
// 60 km/h is the South African general limit in urban areas.
var Profiles = map[string]RegionProfile{
	"za": {
		ID: "za", Name: "South Africa", DrivingSide: "left", Units: "metric", TimeZone: "Africa/Johannesburg", Holidays: "za",
		Timing:        TimingDefaults{AmberS: 4, AllRedMinS: 1, MinGreenS: 5, PedWalkMinS: 1, PedClearanceMinS: 5, PedWalkingSpeedMPS: 1.2},
		UrbanSpeedKMH: 60,
		Note:          "Defaults can be refined per scenario, for example against SARTSM Volume 3.",
	},
}

// DefaultProfileID is used when no other profile applies.
const DefaultProfileID = "za"

// Network is a named area with its road model (spec §3.1).
type Network struct {
	ID                string     `json:"id"`
	Tenant            string     `json:"-"`
	Scope             string     `json:"-"`
	Name              string     `json:"name"`
	Description       string     `json:"description"`
	DeviceName        string     `json:"device_name"`
	Revision          int64      `json:"revision"`
	Area              Area       `json:"area"`
	AreaKM2           float64    `json:"area_km2"`
	DrivingSide       string     `json:"driving_side"`
	DrivingSideSource string     `json:"driving_side_source"` // detected or user
	Country           string     `json:"country,omitempty"`
	Region            string     `json:"region"`
	TimeZone          string     `json:"time_zone"`
	Source            string     `json:"source"` // overpass or upload
	Status            string     `json:"status"` // importing, ready, failed
	ActiveVersion     int        `json:"active_version"`
	DraftVersion      int        `json:"draft_version,omitempty"` // 0 = no draft
	Corridors         []Corridor `json:"corridors,omitempty"`
	DefaultScenario   string     `json:"default_scenario,omitempty"`
	CreatedBy         string     `json:"created_by"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// Corridor is a route through a sequence of intersections (NET-08).
type Corridor struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Intersections []string `json:"intersections"`
	Edges         []string `json:"edges"`
	LengthM       float64  `json:"length_m"`
	FreeFlowS     float64  `json:"free_flow_s"`
	Color         string   `json:"color,omitempty"`
}

// NetworkPatch holds a version's corrections to the imported network
// (NET-01..03), applied by netconvert to the base network so they survive
// regeneration.
type NetworkPatch struct {
	Edges       []EdgePatch       `json:"edges,omitempty"`
	Junctions   []JunctionPatch   `json:"junctions,omitempty"`
	Connections []ConnectionPatch `json:"connections,omitempty"`
}

type EdgePatch struct {
	ID       string      `json:"id"`
	NumLanes int         `json:"num_lanes,omitempty"`
	SpeedMS  float64     `json:"speed_ms,omitempty"`
	Name     *string     `json:"name,omitempty"`
	Priority *int        `json:"priority,omitempty"`
	Lanes    []LanePatch `json:"lanes,omitempty"`
	// Delete removes the edge, for example a wrong direction of a road
	// that is one-way in reality.
	Delete bool `json:"delete,omitempty"`
}

type LanePatch struct {
	Index  int      `json:"index"`
	WidthM float64  `json:"width_m,omitempty"`
	Allow  []string `json:"allow,omitempty"` // vehicle classes; empty = unchanged
}

// JunctionPatch changes a junction's control: Type "traffic_light" or an
// unsignalized type ("priority", "right_before_left", "allway_stop");
// TLCluster joins signalized junctions into one controller.
type JunctionPatch struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	TLCluster string `json:"tl_cluster,omitempty"`
}

// ConnectionPatch adds or removes a lane-to-lane turn (NET-02).
type ConnectionPatch struct {
	From     string `json:"from"`
	To       string `json:"to"`
	FromLane int    `json:"from_lane"`
	ToLane   int    `json:"to_lane"`
	Delete   bool   `json:"delete,omitempty"`
}

func (p *NetworkPatch) Empty() bool {
	return p == nil || len(p.Edges)+len(p.Junctions)+len(p.Connections) == 0
}

// HealthItem is one finding of the network health report (IMP-15).
type HealthItem struct {
	Severity string  `json:"severity"` // error, warning, info
	Code     string  `json:"code"`
	Message  string  `json:"message"`
	Object   string  `json:"object,omitempty"`
	Lon      float64 `json:"lon,omitempty"`
	Lat      float64 `json:"lat,omitempty"`
}

type HealthReport struct {
	Items  []HealthItem   `json:"items"`
	Counts map[string]int `json:"counts"`
}

func (h *HealthReport) Add(item HealthItem) {
	h.Items = append(h.Items, item)
	if h.Counts == nil {
		h.Counts = map[string]int{}
	}
	h.Counts[item.Severity]++
}

type VersionStats struct {
	Edges          int     `json:"edges"`
	LaneKM         float64 `json:"lane_km"`
	Junctions      int     `json:"junctions"`
	Signals        int     `json:"signals"`
	Intersections  int     `json:"intersections"`
	Controllable   int     `json:"controllable"`
	Detectors      int     `json:"detectors"`
	Trips          int     `json:"trips"`
	RoutedVehicles int     `json:"routed_vehicles"`
	Unroutable     int     `json:"unroutable"`
}

// NetworkVersion is an immutable snapshot once published (§3.3).
type NetworkVersion struct {
	ID            string            `json:"id"`
	NetworkID     string            `json:"network_id"`
	Number        int               `json:"number"`
	State         string            `json:"state"`
	ImportProfile string            `json:"import_profile"`
	SUMOVersion   string            `json:"sumo_version"`
	Projection    string            `json:"projection"`
	BBox          geo.BBox          `json:"bbox"`
	Files         map[string]string `json:"files"` // relative path -> sha256
	Stats         VersionStats      `json:"stats"`
	Health        HealthReport      `json:"health"`
	BaseNumber    int               `json:"base_number,omitempty"` // version a draft was made from
	Patch         *NetworkPatch     `json:"patch,omitempty"`       // cumulative, relative to version 1
	Diff          []string          `json:"diff,omitempty"`        // differences from the base version
	Changes       []string          `json:"changes,omitempty"`     // edits made in the draft
	SourceFile    string            `json:"source_file,omitempty"` // OSM snapshot, relative to the network; empty = source/source.osm.xml
	Conflicts     []string          `json:"conflicts,omitempty"`   // edits dropped by an OSM refresh (NET-07)
	PublishedAt   *time.Time        `json:"published_at,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
}

// Link is one controlled connection of a SUMO traffic light.
type Link struct {
	Index    int    `json:"index"`
	FromEdge string `json:"from_edge"`
	ToEdge   string `json:"to_edge"`
	FromLane string `json:"from_lane"`
	ToLane   string `json:"to_lane"`
	Dir      string `json:"dir"`
}

type SignalGroup struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Type      string  `json:"type"` // traffic, pedestrian, bicycle
	Links     []int   `json:"links"`
	MinGreenS float64 `json:"min_green_s,omitempty"` // 0 = scenario default
	// Per-group overrides of the scenario timing (INT-03); 0 = default.
	AmberS     float64 `json:"amber_s,omitempty"`
	ClearanceS float64 `json:"clearance_s,omitempty"` // pedestrian clearance
}

// Stage is a set of non-conflicting signal groups that run green together.
// GreenState holds, per link index, the SUMO green character used while the
// stage runs: 'G' (priority), 'g' (yield) or 'r' for links not in the stage.
type Stage struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Groups     []string `json:"groups"`
	GreenState string   `json:"green_state"`
	MinGreenS  float64  `json:"min_green_s,omitempty"`
	MaxGreenS  float64  `json:"max_green_s,omitempty"`
	// Demand-dependent stages run only when a demand source has called
	// them (SIG-04, INT-05); extension detectors and gap time are for
	// vehicle-actuated strategies.
	DemandDependent    bool     `json:"demand_dependent,omitempty"`
	DemandDetectors    []string `json:"demand_detectors,omitempty"`
	ExtensionDetectors []string `json:"extension_detectors,omitempty"`
	GapS               float64  `json:"gap_s,omitempty"`
}

type PlanStage struct {
	Stage  string  `json:"stage"`
	GreenS float64 `json:"green_s"`
}

// Plan is a fixed-time timing plan (CTL-01). The cycle is derived from the
// greens plus interstage times computed from timing defaults at run time.
type Plan struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	OffsetS float64     `json:"offset_s"`
	Stages  []PlanStage `json:"stages"`
	Source  string      `json:"source"` // imported or user
}

// ScheduleEntry selects a plan from a time of day on given day types (CTL-02).
type ScheduleEntry struct {
	DayTypes []string `json:"day_types"` // weekday, saturday, sunday, holiday
	Start    string   `json:"start"`     // HH:MM local time
	Plan     string   `json:"plan"`
}

type Detector struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Type    string  `json:"type"` // e1 or e2
	Lane    string  `json:"lane"`
	PosM    float64 `json:"pos_m"`
	LengthM float64 `json:"length_m,omitempty"`
	Purpose string  `json:"purpose"` // stop_line or advance
	Lon     float64 `json:"lon"`
	Lat     float64 `json:"lat"`
	Auto    bool    `json:"auto"`
}

// SimType is the SUMO detector used to simulate a detector type: E3
// entry-exit detectors are approximated by a lane-area detector over their
// length, push buttons by a loop.
func (d Detector) SimType() string {
	switch d.Type {
	case "e2", "e3":
		return "e2"
	case "e1", "button":
		return "e1"
	}
	return ""
}

type Phase struct {
	DurationS float64 `json:"duration_s"`
	State     string  `json:"state"`
}

type Program struct {
	ID      string  `json:"id"`
	Type    string  `json:"type"`
	OffsetS float64 `json:"offset_s"`
	Phases  []Phase `json:"phases"`
}

// Intersection is a signalized junction managed by the tool (§3.1).
type Intersection struct {
	ID              string          `json:"id"`
	VersionID       string          `json:"version_id"`
	TLID            string          `json:"tl_id"`
	Junctions       []string        `json:"junctions"`
	Name            string          `json:"name"`
	DeviceName      string          `json:"device_name"`
	ExternalRef     string          `json:"external_ref,omitempty"`
	Lon             float64         `json:"lon"`
	Lat             float64         `json:"lat"`
	Verified        bool            `json:"verified"`
	Controllable    bool            `json:"controllable"`
	ConversionError string          `json:"conversion_error,omitempty"`
	Links           []Link          `json:"links"`
	SignalGroups    []SignalGroup   `json:"signal_groups"`
	Stages          []Stage         `json:"stages"`
	Plans           []Plan          `json:"plans"`
	Schedule        []ScheduleEntry `json:"schedule"`
	// Transitions lists permitted stage moves (INT-06); empty permits all.
	Transitions map[string][]string `json:"transitions,omitempty"`
	// Intergreens are explicit minimum times (s) from the end of one
	// group's green to the start of another's (INT-04). Pairs not listed
	// use amber plus all-red from the scenario timing.
	Intergreens map[string]map[string]float64 `json:"intergreens,omitempty"`
	Detectors   []Detector                    `json:"detectors"`
	Timing      *TimingDefaults               `json:"timing_overrides,omitempty"`
	Original    Program                       `json:"original_program"`
}

// StageByID returns the stage with id, or nil.
func (in *Intersection) StageByID(id string) *Stage {
	for i := range in.Stages {
		if in.Stages[i].ID == id {
			return &in.Stages[i]
		}
	}
	return nil
}

// PlanByID returns the plan with id, or nil.
func (in *Intersection) PlanByID(id string) *Plan {
	for i := range in.Plans {
		if in.Plans[i].ID == id {
			return &in.Plans[i]
		}
	}
	return nil
}

// VehicleShare is one class in the demand vehicle mix.
type VehicleShare struct {
	Type  string  `json:"type"`
	Share float64 `json:"share"`
}

type DemandSettings struct {
	Method      string         `json:"method"` // quick
	Scale       float64        `json:"scale"`
	ThroughFrac float64        `json:"through_share"`
	TargetVC    float64        `json:"target_vc"`
	Mix         []VehicleShare `json:"vehicle_mix"`
	RoutesFile  string         `json:"routes_file"`
	// RunScale multiplies the demand when running (SUMO --scale); 0 = 1.
	RunScale  float64 `json:"run_scale,omitempty"`
	TripsFile string  `json:"trips_file"`
	Seed      int64   `json:"seed"`
	// CapacityFactor is the thinning applied so the busiest signalized
	// approach lanes run at the target degree of saturation (DEM-01).
	CapacityFactor float64 `json:"capacity_factor"`
	Trips          int     `json:"trips"`
	Vehicles       int     `json:"vehicles"`
	Calibrated     bool    `json:"calibrated"`

	// Profile weights generated departures per 15-minute interval of the
	// simulation window (DEM-10); empty = flat.
	Profile []float64 `json:"profile,omitempty"`
	// Types overrides vehicle type parameters and adds types (DEM-09).
	Types []VehicleTypeSpec `json:"vehicle_types,omitempty"`
	// Flows added at run time: drawn routes (DEM-07) and entry flows
	// (DEM-06), each with vehicles per hour per 15-minute interval.
	Routes  []RouteFlow `json:"routes,omitempty"`
	Entries []EntryFlow `json:"entries,omitempty"`

	// OD demand (DEM-03, DEM-08): Method "od" generates trips from ODFile.
	ODFile  string  `json:"od_file,omitempty"`
	ODCellM float64 `json:"od_cell_m,omitempty"` // zone size, default 400 m
	ODBeta  float64 `json:"od_beta,omitempty"`   // gravity deterrence per minute, default 0.08
	// Observed counts for calibration (DEM-13) and the last calibration.
	Counts      []Count            `json:"counts,omitempty"`
	Calibration *CalibrationResult `json:"calibration,omitempty"`
}

// Count is an observed traffic count (DEM-13): Kind detector (detector
// ID), edge (edge ID) or turn ("from_edge>to_edge"), over an interval.
type Count struct {
	Kind      string  `json:"kind"`
	Site      string  `json:"site"`
	StartS    int     `json:"start_s"` // seconds after midnight
	DurationS int     `json:"duration_s"`
	Count     float64 `json:"count"`
}

// CalibrationResult summarises fitting routes to counts (DEM-14, DEM-15).
type CalibrationResult struct {
	Counts      int     `json:"counts"`
	GEHBefore   float64 `json:"geh_under5_before_pct"`
	GEHAfter    float64 `json:"geh_under5_after_pct"`
	VehiclesIn  int     `json:"vehicles_in"`
	VehiclesOut int     `json:"vehicles_out"`
	Note        string  `json:"note,omitempty"`
}

// VehicleTypeSpec is an editable vehicle type (DEM-09).
type VehicleTypeSpec struct {
	ID            string  `json:"id"`
	Class         string  `json:"class"` // SUMO vClass
	LengthM       float64 `json:"length_m"`
	WidthM        float64 `json:"width_m"`
	MaxSpeedMS    float64 `json:"max_speed_ms"`
	Accel         float64 `json:"accel"`
	Decel         float64 `json:"decel"`
	Sigma         float64 `json:"sigma"` // driver imperfection 0..1
	EmissionClass string  `json:"emission_class,omitempty"`
	Color         string  `json:"color,omitempty"`
}

// RouteFlow is a route drawn on the map: SUMO routes between the clicked
// edges (from, via, to) at insertion.
type RouteFlow struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"`
	Edges []string  `json:"edges"`
	Type  string    `json:"type"`
	VPH   []float64 `json:"vph"` // per 15-minute interval from the simulation begin
}

// EntryFlow adds vehicles at an entry, spread over the network's exits
// unless To is set.
type EntryFlow struct {
	Edge string    `json:"edge"`
	Type string    `json:"type"`
	To   string    `json:"to,omitempty"`
	VPH  []float64 `json:"vph"`
}

type SimSettings struct {
	StepLengthS      float64 `json:"step_length_s"`
	ControlIntervalS float64 `json:"control_interval_s"`
	Seed             int64   `json:"seed"`
	TeleportS        int     `json:"time_to_teleport_s"`
	// ReroutingShare is the share of vehicles that reroute around
	// congestion (DEM-12, SUMO rerouting device).
	ReroutingShare float64 `json:"rerouting_share,omitempty"`
	// Emissions enables SUMO's emission model (KPI-06, HBEFA defaults).
	Emissions bool `json:"emissions,omitempty"`
}

func (s SimSettings) Validate() error {
	switch {
	case s.StepLengthS < 0.1 || s.StepLengthS > 1.0:
		return errors.New("step length must be between 0.1 and 1.0 s")
	case s.ControlIntervalS < s.StepLengthS || s.ControlIntervalS > 5:
		return errors.New("control interval must be at least one step and at most 5 s")
	case s.TeleportS < 0 || s.TeleportS > 3600:
		return errors.New("teleport time must be between 0 and 3600 s")
	case s.ReroutingShare < 0 || s.ReroutingShare > 1:
		return errors.New("rerouting share must be between 0 and 100%")
	}
	return nil
}

// Scenario is a runnable combination of network version, demand, control,
// timing defaults and simulation parameters (SCN-01).
type Scenario struct {
	ID            string          `json:"id"`
	Tenant        string          `json:"-"`
	Scope         string          `json:"-"`
	NetworkID     string          `json:"network_id"`
	Name          string          `json:"name"`
	Description   string          `json:"description"`
	Revision      int64           `json:"revision"`
	VersionNumber int             `json:"version_number"`
	Date          string          `json:"date,omitempty"` // YYYY-MM-DD; day type derived when set
	DayType       string          `json:"day_type"`       // weekday, saturday, sunday, holiday
	StartTime     string          `json:"start_time"`     // HH:MM, start of measurement
	DurationS     int             `json:"duration_s"`
	WarmupS       int             `json:"warmup_s"`
	Demand        DemandSettings  `json:"demand"`
	Timing        TimingDefaults  `json:"timing"`
	Sim           SimSettings     `json:"sim"`
	Tags          []string        `json:"tags"`
	Observability string          `json:"observability"`
	Incidents     []Incident      `json:"incidents,omitempty"`
	Control       ControlSettings `json:"control"`
	Variants      []Variant       `json:"variants,omitempty"`
	// Derived scenarios (SCN-03): sections listed in Overrides are this
	// scenario's own; all others come from the parent, so changes to the
	// parent flow to children.
	ParentID  string    `json:"parent_id,omitempty"`
	Overrides []string  `json:"overrides,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Adapter is a registered external control adapter (CTL-05, CTL-12). Its
// key is stored only as a hash, outside this document.
type Adapter struct {
	ID          string    `json:"id"` // also the NATS subject token
	Tenant      string    `json:"-"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Enabled     bool      `json:"enabled"`
	KeyHint     string    `json:"key_hint"` // first characters of the key, for recognition
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Variant is one control configuration to compare (SCN-06).
type Variant struct {
	Name    string          `json:"name"`
	Control ControlSettings `json:"control"`
	// Plans replaces intersections' timing plans for this variant
	// (optimizer sweeps, UI-20): intersection ID -> plan, used all day.
	Plans map[string]Plan `json:"plans,omitempty"`
}

// Scenario sections a derived scenario can override.
var ScenarioSections = []string{"window", "demand", "timing", "sim", "control", "incidents", "observability", "variants"}

// Inherit returns child with every section it does not override taken
// from parent (already resolved). Identity, tags and lineage stay the
// child's.
func Inherit(parent, child *Scenario) *Scenario {
	out := *child
	own := map[string]bool{}
	for _, o := range child.Overrides {
		own[o] = true
	}
	if !own["window"] {
		out.Date, out.DayType, out.StartTime, out.DurationS, out.WarmupS = parent.Date, parent.DayType, parent.StartTime, parent.DurationS, parent.WarmupS
	}
	if !own["demand"] {
		out.Demand = parent.Demand
	}
	if !own["timing"] {
		out.Timing = parent.Timing
	}
	if !own["sim"] {
		out.Sim = parent.Sim
	}
	if !own["control"] {
		out.Control = parent.Control
	}
	if !own["incidents"] {
		out.Incidents = parent.Incidents
	}
	if !own["observability"] {
		out.Observability = parent.Observability
	}
	if !own["variants"] {
		out.Variants = parent.Variants
	}
	out.VersionNumber = parent.VersionNumber
	return &out
}

// ControlSettings assigns control to intersections (SCN-05, CTL-10).
type ControlSettings struct {
	// Default applies to intersections without an assignment: fixed_time,
	// a built-in strategy, or an adapter ID.
	Default     string              `json:"default,omitempty"`
	Assignments []ControlAssignment `json:"assignments,omitempty"`
	Sync        string              `json:"sync,omitempty"`         // lockstep (default) or realtime
	DeadlineS   float64             `json:"deadline_s,omitempty"`   // lockstep wait per tick, default 2
	MissedLimit int                 `json:"missed_limit,omitempty"` // consecutive misses before fallback, default 3
}

type ControlAssignment struct {
	Intersection string `json:"intersection"` // intersection ID
	Controller   string `json:"controller"`   // fixed_time, built-in name or adapter ID
}

// ControllerFor returns who controls an intersection.
func (c ControlSettings) ControllerFor(intersectionID string) string {
	for _, a := range c.Assignments {
		if a.Intersection == intersectionID {
			return a.Controller
		}
	}
	if c.Default != "" {
		return c.Default
	}
	return "fixed_time"
}

// Incident types (INC-02).
const (
	IncLaneClosure   = "lane_closure"
	IncRoadClosure   = "road_closure"
	IncSpeedLimit    = "speed_restriction"
	IncAccident      = "accident"
	IncStalled       = "stalled_vehicle"
	IncSignalFailure = "signal_failure"
	IncDetectorFault = "detector_fault"
	IncCommsFailure  = "comms_failure"
	IncDemandSurge   = "demand_surge"
	IncWeather       = "weather"
	IncEmergency     = "emergency_vehicle"
)

// Incident is a planned or ad-hoc disruption (INC-01, INC-02). StartS is
// seconds after the scenario's measurement start (negative = during
// warm-up); DurationS 0 lasts to the end of the run.
type Incident struct {
	ID        string  `json:"id"`
	Type      string  `json:"type"`
	Name      string  `json:"name,omitempty"`
	StartS    float64 `json:"start_s"`
	DurationS float64 `json:"duration_s,omitempty"`
	// Where: edges (closures, speed limits, weather area), lanes (lane
	// closures, accidents), an intersection (signal or comms failure), a
	// detector (detector fault).
	Edges        []string `json:"edges,omitempty"`
	Lanes        []string `json:"lanes,omitempty"`
	PosM         float64  `json:"pos_m,omitempty"`
	Intersection string   `json:"intersection,omitempty"`
	Detector     string   `json:"detector,omitempty"`
	// What: speed limit (m/s), fault mode (stuck_on, stuck_off,
	// intermittent, noisy, bias; dark or flashing for signals), value (bias
	// factor, noise, drop probability; weather speed factor), extra flow.
	SpeedMS       float64  `json:"speed_ms,omitempty"`
	Mode          string   `json:"mode,omitempty"`
	Value         float64  `json:"value,omitempty"`
	VehPerHour    float64  `json:"veh_per_hour,omitempty"`
	HeadwayFactor float64  `json:"headway_factor,omitempty"` // weather
	ToEdge        string   `json:"to_edge,omitempty"`
	ExemptClasses []string `json:"exempt_classes,omitempty"`
	Lon           float64  `json:"lon,omitempty"`
	Lat           float64  `json:"lat,omitempty"`
	Source        string   `json:"source,omitempty"` // planned or adhoc
	CreatedBy     string   `json:"created_by,omitempty"`
}

// Fault is an injected field fault (FLT-01..03): a detector stuck on or off,
// intermittent, noisy or biased; a site losing communications; or signals
// going dark. Times are simulation seconds after midnight; ToS 0 = to the end.
type Fault struct {
	Kind   string  `json:"kind"`
	Target string  `json:"target"` // detector ID, or intersection ID
	FromS  float64 `json:"from_s"`
	ToS    float64 `json:"to_s,omitempty"`
	Value  float64 `json:"value,omitempty"` // bias factor, noise std-dev or drop probability
}

// StartSeconds returns the simulation begin time in seconds after midnight
// (warm-up start) and the measurement start.
func (s Scenario) StartSeconds() (begin, measure int, err error) {
	t, err := time.Parse("15:04", s.StartTime)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid start time %q", s.StartTime)
	}
	measure = t.Hour()*3600 + t.Minute()*60
	begin = measure - s.WarmupS
	if begin < 0 {
		return 0, 0, errors.New("warm-up would start before midnight")
	}
	return begin, measure, nil
}

func (s Scenario) Validate() error {
	if s.Name == "" || len(s.Name) > 120 {
		return errors.New("scenario name is required (max 120 characters)")
	}
	begin, measure, err := s.StartSeconds()
	if err != nil {
		return err
	}
	_ = begin
	if s.DurationS < 60 || s.DurationS > 24*3600 || measure+s.DurationS > 48*3600 {
		return errors.New("duration must be between 1 minute and 24 hours")
	}
	if s.WarmupS < 0 || s.WarmupS > 4*3600 {
		return errors.New("warm-up must be between 0 and 4 hours")
	}
	if s.Date != "" {
		if _, err := time.Parse("2006-01-02", s.Date); err != nil {
			return errors.New("date must be YYYY-MM-DD")
		}
	}
	switch s.DayType {
	case "weekday", "saturday", "sunday", "holiday":
	default:
		return errors.New("day type must be weekday, saturday, sunday or holiday")
	}
	if err := s.Timing.Validate(); err != nil {
		return err
	}
	return s.Sim.Validate()
}

// Run states (§3.3).
const (
	RunQueued      = "queued"
	RunStarting    = "starting"
	RunRunning     = "running"
	RunPaused      = "paused"
	RunCompleted   = "completed"
	RunFailed      = "failed"
	RunCancelled   = "cancelled"
	RunInterrupted = "interrupted"
)

// RunActive reports whether a run state still holds resources.
func RunActive(state string) bool {
	return state == RunQueued || state == RunStarting || state == RunRunning || state == RunPaused
}

type RunSummary struct {
	MeasureFromS    int     `json:"measure_from_s"`
	MeasureToS      int     `json:"measure_to_s"`
	Loaded          int     `json:"loaded"`
	Inserted        int     `json:"inserted"`
	Arrived         int     `json:"arrived"`
	Running         int     `json:"running_at_end"`
	Waiting         int     `json:"waiting_to_insert_at_end"`
	Teleports       int     `json:"teleports"`
	Collisions      int     `json:"collisions"`
	Trips           int     `json:"trips_measured"`
	MeanTravelTimeS float64 `json:"mean_travel_time_s"`
	MeanDelayS      float64 `json:"mean_delay_s"`
	MeanWaitingS    float64 `json:"mean_waiting_s"`
	MeanSpeedKMH    float64 `json:"mean_speed_kmh"`
	VKT             float64 `json:"vehicle_km"`
	VHT             float64 `json:"vehicle_hours"`
	TotalDelayH     float64 `json:"total_delay_hours"`
	P85TravelTimeS  float64 `json:"p85_travel_time_s"`
	// Emissions over the measured trips (KPI-06), when enabled.
	CO2Kg            float64  `json:"co2_kg,omitempty"`
	NOxG             float64  `json:"nox_g,omitempty"`
	PMxG             float64  `json:"pmx_g,omitempty"`
	FuelL            float64  `json:"fuel_l,omitempty"`
	SimulatedS       float64  `json:"simulated_s"`
	WallS            float64  `json:"wall_s"`
	MeanRealTime     float64  `json:"mean_real_time_factor"`
	Partial          bool     `json:"partial"`
	DataQualityNotes []string `json:"data_quality_notes"`
}

type RunEvent struct {
	Seq     int64     `json:"seq"`
	Time    time.Time `json:"time"`
	SimTime float64   `json:"sim_time"`
	Kind    string    `json:"kind"`
	Message string    `json:"message"`
	Actor   string    `json:"actor,omitempty"`
}

// Run is one execution of a scenario (§3.1).
type Run struct {
	ID               string     `json:"id"`
	Tenant           string     `json:"-"`
	Scope            string     `json:"-"`
	NetworkID        string     `json:"network_id"`
	ScenarioID       string     `json:"scenario_id"`
	ScenarioName     string     `json:"scenario_name"`
	ScenarioRevision int64      `json:"scenario_revision"`
	VersionNumber    int        `json:"version_number"`
	Mode             string     `json:"mode"`
	State            string     `json:"state"`
	Seed             int64      `json:"seed"`
	PID              int        `json:"-"`
	Pinned           bool       `json:"pinned"`              // kept beyond the retention period (RES-08); stored in its own column
	Incidents        []Incident `json:"incidents,omitempty"` // ad-hoc, added during the run
	BatchID          string     `json:"batch_id,omitempty"`
	Variant          string     `json:"variant,omitempty"`
	OnDraft          bool       `json:"on_draft,omitempty"` // ran against an unpublished network version (NET-06)
	// States saved during the run (SIM-08), and the state a fork began from.
	States    []SavedState    `json:"states,omitempty"`
	ForkOf    *ForkRef        `json:"fork_of,omitempty"`
	Manifest  json.RawMessage `json:"manifest,omitempty"`
	Summary   *RunSummary     `json:"summary,omitempty"`
	Error     string          `json:"error,omitempty"`
	CreatedBy string          `json:"created_by"`
	CreatedAt time.Time       `json:"created_at"`
	StartedAt *time.Time      `json:"started_at,omitempty"`
	EndedAt   *time.Time      `json:"ended_at,omitempty"`
}

// SavedState is a SUMO simulation state saved during a run.
type SavedState struct {
	ID      string    `json:"id"`
	SimTime float64   `json:"sim_time"`
	File    string    `json:"file"` // relative to the run directory
	SavedAt time.Time `json:"saved_at"`
	SavedBy string    `json:"saved_by"`
}

// ForkRef identifies the run and state a fork started from.
type ForkRef struct {
	RunID   string  `json:"run_id"`
	StateID string  `json:"state_id"`
	SimTime float64 `json:"sim_time"`
}

// Batch is a queue of headless runs (SIM-06): a scenario over several seeds
// and control variants, with common random numbers across variants.
type Batch struct {
	ID         string      `json:"id"`
	Tenant     string      `json:"-"`
	Scope      string      `json:"-"`
	NetworkID  string      `json:"network_id"`
	ScenarioID string      `json:"scenario_id"`
	Name       string      `json:"name"`
	State      string      `json:"state"` // queued, running, completed, cancelled, interrupted
	Items      []BatchItem `json:"items"`
	CreatedBy  string      `json:"created_by"`
	CreatedAt  time.Time   `json:"created_at"`
	EndedAt    *time.Time  `json:"ended_at,omitempty"`
	// Variants defined by the batch itself (optimizer sweeps); they take
	// precedence over the scenario's variants of the same name.
	Variants  []Variant      `json:"variants,omitempty"`
	Optimizer *OptimizerSpec `json:"optimizer,omitempty"`
}

// OptimizerSpec describes a parameter sweep (UI-20).
type OptimizerSpec struct {
	Measure       string            `json:"measure"`
	Intersections []string          `json:"intersections"`
	Params        map[string]string `json:"params"` // variant -> readable parameters
}

type BatchItem struct {
	Variant  string  `json:"variant"` // "" = the scenario's own control
	Seed     int64   `json:"seed"`
	RunID    string  `json:"run_id,omitempty"`
	State    string  `json:"state"` // queued, running, completed, failed, cancelled
	Error    string  `json:"error,omitempty"`
	Progress float64 `json:"progress"` // 0..1
	WallS    float64 `json:"wall_s,omitempty"`
}

// Comparison is a saved run comparison (RES-05).
type Comparison struct {
	ID        string   `json:"id"`
	Tenant    string   `json:"-"`
	Scope     string   `json:"-"`
	NetworkID string   `json:"network_id"`
	Name      string   `json:"name"`
	RunIDs    []string `json:"run_ids,omitempty"`
	BatchID   string   `json:"batch_id,omitempty"`
	Baseline  string   `json:"baseline,omitempty"`
	Object    string   `json:"object,omitempty"`
	ObjectID  string   `json:"object_id,omitempty"`
	CreatedBy string   `json:"created_by"`
}

type JobStep struct {
	Name      string     `json:"name"`
	Label     string     `json:"label"`
	State     string     `json:"state"` // pending, running, done, failed, skipped
	Detail    string     `json:"detail,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

// Job is a background task such as an import (IMP-16).
type Job struct {
	ID         string    `json:"id"`
	Tenant     string    `json:"-"`
	Scope      string    `json:"-"`
	NetworkID  string    `json:"network_id"`
	Kind       string    `json:"kind"`
	State      string    `json:"state"` // queued, running, completed, failed, cancelled
	Steps      []JobStep `json:"steps"`
	Error      string    `json:"error,omitempty"`
	LogExcerpt string    `json:"log_excerpt,omitempty"`
	Result     any       `json:"result,omitempty"`
	CreatedBy  string    `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Count is the number of edits in the patch.
func (p *NetworkPatch) Count() int {
	if p == nil {
		return 0
	}
	return len(p.Edges) + len(p.Junctions) + len(p.Connections)
}

// IncidentTemplate is a reusable incident in the tenant-wide library
// (INC-05). Its incident has no location: applying it places it on edges,
// lanes, an intersection or a detector.
type IncidentTemplate struct {
	ID          string    `json:"id"`
	Tenant      string    `json:"-"`
	Scope       string    `json:"-"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Category    string    `json:"category,omitempty"`
	Incident    Incident  `json:"incident"`
	Builtin     bool      `json:"builtin,omitempty"`
	Revision    int64     `json:"revision"`
	CreatedBy   string    `json:"created_by,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Placement is what a template needs to be applied: "edges", "lanes",
// "intersection" or "detector".
func (t IncidentTemplate) Placement() string {
	switch t.Incident.Type {
	case IncLaneClosure, IncAccident, IncStalled:
		return "lanes"
	case IncSignalFailure, IncCommsFailure:
		return "intersection"
	case IncDetectorFault:
		return "detector"
	case IncWeather:
		return "none"
	}
	return "edges"
}

// BuiltinIncidentTemplates are always in the library.
var BuiltinIncidentTemplates = []IncidentTemplate{
	{ID: "builtin-crash-lane", Name: "Crash blocking one lane (45 min)", Category: "Crashes", Incident: Incident{Type: IncAccident, DurationS: 2700}},
	{ID: "builtin-breakdown", Name: "Broken-down vehicle (20 min)", Category: "Crashes", Incident: Incident{Type: IncStalled, DurationS: 1200}},
	{ID: "builtin-road-closed", Name: "Road closed (2 h)", Category: "Works", Incident: Incident{Type: IncRoadClosure, DurationS: 7200}},
	{ID: "builtin-roadworks", Name: "Road works, 40 km/h (all day)", Category: "Works", Incident: Incident{Type: IncSpeedLimit, SpeedMS: 11.11}},
	{ID: "builtin-signal-dark", Name: "Signal dark (power failure, 1 h)", Category: "Signals", Incident: Incident{Type: IncSignalFailure, Mode: "dark", DurationS: 3600}},
	{ID: "builtin-comms-loss", Name: "Communications lost (15 min)", Category: "Signals", Incident: Incident{Type: IncCommsFailure, DurationS: 900}},
	{ID: "builtin-signal-flash", Name: "Signal flashing (30 min)", Category: "Signals", Incident: Incident{Type: IncSignalFailure, Mode: "flashing", DurationS: 1800}},
	{ID: "builtin-detector-stuck", Name: "Detector stuck on", Category: "Detectors", Incident: Incident{Type: IncDetectorFault, Mode: "stuck_on"}},
	{ID: "builtin-heavy-rain", Name: "Heavy rain (speeds −20%, headways +30%)", Category: "Weather", Incident: Incident{Type: IncWeather, Value: 0.8, HeadwayFactor: 1.3, DurationS: 3600}},
}

// Promotion records an exported or imported promotion package (PRM-01..09).
type Promotion struct {
	ID           string          `json:"id"`
	Tenant       string          `json:"-"`
	Scope        string          `json:"-"`
	Direction    string          `json:"direction"` // export or import
	State        string          `json:"state"`     // exported, uploaded, applied, rolled_back, failed
	Checksum     string          `json:"checksum"`
	Installation string          `json:"installation"` // the exporting installation
	Filename     string          `json:"filename"`
	File         string          `json:"file,omitempty"` // package path on this installation; not shown to users
	Bytes        int64           `json:"bytes"`
	Manifest     json.RawMessage `json:"manifest,omitempty"`
	Report       json.RawMessage `json:"report,omitempty"` // last dry run
	Applied      []AppliedObject `json:"applied,omitempty"`
	Error        string          `json:"error,omitempty"`
	CreatedBy    string          `json:"created_by"`
	CreatedAt    time.Time       `json:"created_at"`
	AppliedBy    string          `json:"applied_by,omitempty"`
	AppliedAt    *time.Time      `json:"applied_at,omitempty"`
	RolledBackBy string          `json:"rolled_back_by,omitempty"`
	RolledBackAt *time.Time      `json:"rolled_back_at,omitempty"`
}

// AppliedObject is what applying a package did to one object, with what
// is needed to roll it back (PRM-07).
type AppliedObject struct {
	Kind       string          `json:"kind"`
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Status     string          `json:"status"` // new, changed, unchanged
	Before     json.RawMessage `json:"before,omitempty"`
	AfterHash  string          `json:"after_hash,omitempty"`
	Version    int             `json:"version,omitempty"`     // network version created or used
	PrevActive int             `json:"prev_active,omitempty"` // network: active version before
	Files      []string        `json:"files,omitempty"`       // files written, relative to the network
}
