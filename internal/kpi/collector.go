package kpi

import (
	"math"
	"sort"

	"traffic-studio/internal/live"
)

// Measures during a run (KPI-02..05, KPI-08, KPI-09). The collector sees
// every simulation step: ground-truth measures come from the vehicles,
// detector measures from the detectors through the same estimators the
// digital twin uses. Values are aggregated into fixed intervals of
// simulation time (default 60 s); run totals cover the measurement period
// only (warm-up excluded).

// SatFlowVPHPL is the saturation flow used for capacity estimates.
const SatFlowVPHPL = 1800.0

// Default HCM signalized LOS thresholds (s/veh): A..E upper bounds.
var DefaultLOS = []float64{10, 20, 35, 55, 80}

// LOS returns the level of service for a control delay.
func LOS(delayS float64, thresholds []float64) string {
	if len(thresholds) != 5 {
		thresholds = DefaultLOS
	}
	for i, t := range thresholds {
		if delayS <= t {
			return string(rune('A' + i))
		}
	}
	return "F"
}

// EdgeInfo describes a normal edge (index = live.Vehicle.Edge).
type EdgeInfo struct {
	ID      string  `json:"id"`
	LengthM float64 `json:"length_m"`
	VmaxMS  float64 `json:"vmax_ms"`
	Lanes   int     `json:"lanes"`
}

// ApproachInfo is an incoming edge of a signalized intersection.
type ApproachInfo struct {
	Edge         int    `json:"edge"`
	Intersection string `json:"intersection"`
	TL           string `json:"tl"`
	Links        []int  `json:"links"` // signal link indexes from this edge
}

// DetectorInfo describes a detector for the estimators.
type DetectorInfo struct {
	ID           string  `json:"id"`
	Intersection string  `json:"intersection"`
	Purpose      string  `json:"purpose"`
	DistanceM    float64 `json:"distance_m"` // from the stop line
}

// DetectorSample is a detector's state at one step.
type DetectorSample struct {
	NewVehicles int
	Occupancy   float64 // percent
}

type CollectorConfig struct {
	IntervalS     float64
	MeasureFromS  float64
	BeginS        float64
	Edges         []EdgeInfo
	Approaches    []ApproachInfo
	Detectors     []DetectorInfo
	LOSThresholds []float64
	Corridors     []CorridorInfo
}

// Series values per interval. Index i covers [Start+i*Interval, +Interval).
type NetworkPoint struct {
	Running      float64 `json:"running"`
	Halting      float64 `json:"halting"`
	MeanSpeedKMH float64 `json:"mean_speed_kmh"`
	DelayVehH    float64 `json:"delay_veh_h"`
	Throughput   int     `json:"throughput"` // vehicles served at signals
}

type ApproachPoint struct {
	QueueVeh      float64 `json:"queue_veh"` // mean halting vehicles
	MaxQueueVeh   int     `json:"max_queue_veh"`
	QueueM        float64 `json:"queue_m"` // mean
	MaxQueueM     float64 `json:"max_queue_m"`
	Spillback     bool    `json:"spillback"`
	DelayS        float64 `json:"delay_s"` // mean per served vehicle
	StopsPerVeh   float64 `json:"stops_per_veh"`
	VolumeVPH     float64 `json:"volume_vph"`
	DoS           float64 `json:"dos"` // degree of saturation
	GreenUtil     float64 `json:"green_util"`
	GreenS        float64 `json:"green_s"`
	CycleFailures int     `json:"cycle_failures"`
	served        int
	delaySum      float64
	stops         int
	servedGreen   int
}

type IntersectionPoint struct {
	DelayS        float64 `json:"delay_s"`
	LOS           string  `json:"los"`
	Throughput    int     `json:"throughput"`
	CycleFailures int     `json:"cycle_failures"`
	QueueVeh      float64 `json:"queue_veh"`
}

type LinkPoint struct {
	TravelTimeS float64 `json:"travel_time_s"` // mean traversal time (0 = no traversals)
	SpeedKMH    float64 `json:"speed_kmh"`     // space-mean speed of vehicles on the link
	TTI         float64 `json:"tti"`
	VolumeVPH   float64 `json:"volume_vph"`
	DensityVPK  float64 `json:"density_veh_km"`
	ttSum       float64
	ttN         int
	speedSum    float64
	vehSteps    float64
	entries     int
}

type DetectorPoint struct {
	Count       int     `json:"count"`
	VolumeVPH   float64 `json:"volume_vph"`
	OccupancyPC float64 `json:"occupancy_pct"`
	occSum      float64
	steps       int
}

// Results are a run's aggregated measures (results.json.gz).
type Results struct {
	IntervalS    float64                        `json:"interval_s"`
	StartS       float64                        `json:"start_s"` // first interval start (run begin)
	MeasureFromS float64                        `json:"measure_from_s"`
	Edges        []EdgeInfo                     `json:"edges"`
	Approaches   []ApproachInfo                 `json:"approaches"`
	Detectors    []DetectorInfo                 `json:"detectors"`
	Network      []NetworkPoint                 `json:"network"`
	Approach     [][]ApproachPoint              `json:"approach"`     // [approach][interval]
	Intersection map[string][]IntersectionPoint `json:"intersection"` // by intersection ID
	Link         [][]LinkPoint                  `json:"link"`         // [edge][interval]
	Detector     [][]DetectorPoint              `json:"detector"`     // [detector][interval]
	EstQueue     map[string][]float64           `json:"est_queue"`    // detector-estimated queue by intersection
	Totals       Totals                         `json:"totals"`
	Trips        *TripStats                     `json:"trips,omitempty"`
	// PCD holds per-approach cycles for Purdue coordination diagrams
	// (UI-17), measurement period only.
	PCD [][]PCDCycle `json:"pcd,omitempty"`
	// Corridors holds time-space data per corridor (UI-14).
	Corridors []CorridorTS `json:"corridors,omitempty"`
	losThresh []float64
}

// Totals over the measurement period.
type Totals struct {
	Intersections map[string]IntersectionTotal `json:"intersections"`
	Approaches    []ApproachTotal              `json:"approaches"`
	Links         []LinkTotal                  `json:"links"`
}

type IntersectionTotal struct {
	DelayS        float64 `json:"delay_s"`
	LOS           string  `json:"los"`
	Throughput    int     `json:"throughput"`
	CycleFailures int     `json:"cycle_failures"`
	MaxQueueVeh   int     `json:"max_queue_veh"`
}

// PCDCycle is one signal cycle of an approach, from the start of red to
// the next start of red, with projected arrivals at the stop line (s from
// the cycle start).
type PCDCycle struct {
	StartS      float64   `json:"start_s"`
	CycleS      float64   `json:"cycle_s"`
	GreenStartS float64   `json:"green_start_s"`
	Arrivals    []float64 `json:"arrivals"`
}

type ApproachTotal struct {
	Edge          string  `json:"edge"`
	Intersection  string  `json:"intersection"`
	DelayS        float64 `json:"delay_s"`
	QueueVeh      float64 `json:"queue_veh"`
	MaxQueueVeh   int     `json:"max_queue_veh"`
	MaxQueueM     float64 `json:"max_queue_m"`
	Spillback     bool    `json:"spillback"`
	StopsPerVeh   float64 `json:"stops_per_veh"`
	VolumeVPH     float64 `json:"volume_vph"`
	DoS           float64 `json:"dos"`
	GreenUtil     float64 `json:"green_util"`
	CycleFailures int     `json:"cycle_failures"`
	// Coordination (KPI-07): share of arrivals during green, and that
	// share relative to the green ratio (platoon ratio; > 1 is favourable).
	Arrivals       int     `json:"arrivals"`
	PercentOnGreen float64 `json:"percent_on_green"`
	PlatoonRatio   float64 `json:"platoon_ratio"`
}

type LinkTotal struct {
	Edge        string  `json:"edge"`
	TravelTimeS float64 `json:"travel_time_s"`
	FreeFlowS   float64 `json:"free_flow_s"`
	TTI         float64 `json:"tti"`
	SpeedKMH    float64 `json:"speed_kmh"`
	VolumeVPH   float64 `json:"volume_vph"`
	DensityVPK  float64 `json:"density_veh_km"`
}

type vehState struct {
	edge    int
	entered float64
	halted  bool
	seen    int // step counter, to find vehicles that left
}

// Collector accumulates measures step by step.
type Collector struct {
	cfg       CollectorConfig
	res       *Results
	byEdge    map[int][]int // edge -> approach indexes
	vehicles  map[int]*vehState
	step      int
	halting   []int // per approach, this step
	green     []bool
	interval  int
	netSpeed  float64
	netSteps  float64
	approachN []int          // steps in interval (for means)
	greens    [][][2]float64 // per approach: green intervals [start, end]
	arrivals  [][]float64    // per approach: projected stop-line arrival times
	corridors []*corridorRec
}

// NewCollector prepares a collector.
func NewCollector(cfg CollectorConfig) *Collector {
	if cfg.IntervalS <= 0 {
		cfg.IntervalS = 60
	}
	c := &Collector{cfg: cfg, byEdge: map[int][]int{}, vehicles: map[int]*vehState{},
		halting: make([]int, len(cfg.Approaches)), green: make([]bool, len(cfg.Approaches)), interval: -1,
		greens: make([][][2]float64, len(cfg.Approaches)), arrivals: make([][]float64, len(cfg.Approaches))}
	c.res = &Results{IntervalS: cfg.IntervalS, StartS: cfg.BeginS, MeasureFromS: cfg.MeasureFromS, Edges: cfg.Edges,
		Approaches: cfg.Approaches, Detectors: cfg.Detectors, Approach: make([][]ApproachPoint, len(cfg.Approaches)),
		Intersection: map[string][]IntersectionPoint{}, Link: make([][]LinkPoint, len(cfg.Edges)),
		Detector: make([][]DetectorPoint, len(cfg.Detectors)), EstQueue: map[string][]float64{}, losThresh: cfg.LOSThresholds}
	for i, a := range cfg.Approaches {
		c.byEdge[a.Edge] = append(c.byEdge[a.Edge], i)
	}
	c.initCorridors()
	return c
}

func (c *Collector) grow(i int) {
	for len(c.res.Network) <= i {
		c.res.Network = append(c.res.Network, NetworkPoint{})
		for a := range c.res.Approach {
			c.res.Approach[a] = append(c.res.Approach[a], ApproachPoint{})
		}
		for e := range c.res.Link {
			c.res.Link[e] = append(c.res.Link[e], LinkPoint{})
		}
		for d := range c.res.Detector {
			c.res.Detector[d] = append(c.res.Detector[d], DetectorPoint{})
		}
		c.approachN = append(c.approachN, 0)
	}
}

func isGreen(ch byte) bool { return ch == 'G' || ch == 'g' }

// Step records one simulation step of length dt ending at t. states maps
// TL IDs to signal state strings; dets is indexed like cfg.Detectors.
func (c *Collector) Step(t, dt float64, vehicles []live.Vehicle, states map[string]string, dets []DetectorSample) {
	idx := int(math.Floor((t - dt/2 - c.cfg.BeginS) / c.cfg.IntervalS))
	if idx < 0 {
		idx = 0
	}
	c.grow(idx)
	c.step++
	np := &c.res.Network[idx]
	c.approachN[idx]++
	for i := range c.halting {
		c.halting[i] = 0
	}
	// Signals: green time and cycle failures (queue left when green ends).
	greenNow := make([]bool, len(c.cfg.Approaches))
	for i, a := range c.cfg.Approaches {
		st := states[a.TL]
		for _, l := range a.Links {
			if l < len(st) && isGreen(st[l]) {
				greenNow[i] = true
				break
			}
		}
	}
	var speedSum float64
	halting := 0
	for _, v := range vehicles {
		speedSum += v.Speed
		if v.Speed < 0.1 {
			halting++
		}
		vs := c.vehicles[v.Key]
		if vs == nil {
			vs = &vehState{edge: -2, entered: t}
			c.vehicles[v.Key] = vs
		}
		if v.Edge != vs.edge {
			c.leave(vs, v.Edge, t, idx, greenNow)
			if v.Edge >= 0 {
				c.res.Link[v.Edge][idx].entries++
				e := c.cfg.Edges[v.Edge]
				for _, ai := range c.byEdge[v.Edge] {
					c.arrivals[ai] = append(c.arrivals[ai], t+e.LengthM/math.Max(e.VmaxMS, 1))
				}
			}
			vs.edge, vs.entered = v.Edge, t
			vs.halted = false
		}
		vs.seen = c.step
		if v.Edge < 0 {
			continue
		}
		e := c.cfg.Edges[v.Edge]
		lp := &c.res.Link[v.Edge][idx]
		lp.speedSum += v.Speed * dt
		lp.vehSteps += dt
		if e.VmaxMS > 0 {
			np.DelayVehH += dt * math.Max(0, 1-v.Speed/e.VmaxMS) / 3600
		}
		halted := v.Speed < 0.1
		for _, ai := range c.byEdge[v.Edge] {
			ap := &c.res.Approach[ai][idx]
			if halted {
				c.halting[ai]++
				if !vs.halted {
					ap.stops++
				}
			}
			if e.VmaxMS > 0 {
				ap.delaySum += dt * math.Max(0, 1-v.Speed/e.VmaxMS)
			}
		}
		vs.halted = halted
	}
	// Vehicles gone from the network (arrived or teleported).
	for k, vs := range c.vehicles {
		if vs.seen != c.step {
			delete(c.vehicles, k)
		}
	}
	c.corridorStep(t, vehicles)
	np.Running += float64(len(vehicles))
	np.Halting += float64(halting)
	c.netSpeed += speedSum
	c.netSteps += float64(len(vehicles))
	for i, a := range c.cfg.Approaches {
		ap := &c.res.Approach[i][idx]
		e := c.cfg.Edges[a.Edge]
		q := c.halting[i]
		ap.QueueVeh += float64(q)
		if q > ap.MaxQueueVeh {
			ap.MaxQueueVeh = q
		}
		qm := float64(q) * 7.0 / math.Max(1, float64(e.Lanes))
		ap.QueueM += qm
		ap.MaxQueueM = math.Max(ap.MaxQueueM, qm)
		if qm >= 0.9*e.LengthM {
			ap.Spillback = true
		}
		if greenNow[i] {
			ap.GreenS += dt
		}
		if c.green[i] && !greenNow[i] && q > 0 {
			ap.CycleFailures++
		}
		if greenNow[i] && !c.green[i] {
			c.greens[i] = append(c.greens[i], [2]float64{t, math.Inf(1)})
		}
		if !greenNow[i] && c.green[i] && len(c.greens[i]) > 0 {
			c.greens[i][len(c.greens[i])-1][1] = t
		}
		c.green[i] = greenNow[i]
	}
	for d, s := range dets {
		if d >= len(c.res.Detector) {
			break
		}
		dp := &c.res.Detector[d][idx]
		dp.Count += s.NewVehicles
		dp.occSum += s.Occupancy
		dp.steps++
	}
}

// leave records a vehicle leaving its edge.
func (c *Collector) leave(vs *vehState, next int, t float64, idx int, green []bool) {
	if vs.edge < 0 {
		return
	}
	if vs.edge >= 0 && vs.entered > c.cfg.BeginS && t > vs.entered {
		lp := &c.res.Link[vs.edge][idx]
		lp.ttSum += t - vs.entered
		lp.ttN++
	}
	for _, ai := range c.byEdge[vs.edge] {
		ap := &c.res.Approach[ai][idx]
		ap.served++
		if green[ai] {
			ap.servedGreen++
		}
		c.res.Network[idx].Throughput++
	}
}

// EstimateQueue is the detector queue estimator shared with the digital
// twin (KPI-08): a queue reaching a detector keeps it occupied, so the
// queue is taken to extend to the farthest detector whose occupancy is
// above 50%, scaled by occupancy at the stop line otherwise.
func EstimateQueue(dets []DetectorInfo, occ []float64, lanes int) float64 {
	if lanes < 1 {
		lanes = 1
	}
	best, stopOcc := 0.0, 0.0
	for i, d := range dets {
		if d.Purpose == "stop_line" {
			stopOcc = math.Max(stopOcc, occ[i])
		}
		if occ[i] > 50 {
			best = math.Max(best, d.DistanceM+7)
		}
	}
	if best == 0 {
		best = stopOcc / 100 * 30 // up to about 4 vehicles over a stop-line loop
	}
	return best / 7 * float64(lanes)
}

// Finish completes the series and computes totals.
func (c *Collector) Finish(endS float64) *Results {
	r := c.res
	iv := c.cfg.IntervalS
	hours := iv / 3600
	for i := range r.Network {
		n := float64(c.approachN[i])
		if n == 0 {
			continue
		}
		np := &r.Network[i]
		np.Running /= n
		np.Halting /= n
	}
	// Mean network speed per interval from link space-mean speeds.
	for i := range r.Network {
		var s, w float64
		for e := range r.Link {
			s += r.Link[e][i].speedSum
			w += r.Link[e][i].vehSteps
		}
		if w > 0 {
			r.Network[i].MeanSpeedKMH = round1(s / w * 3.6)
		}
		r.Network[i].DelayVehH = round2(r.Network[i].DelayVehH)
	}
	for a, info := range c.cfg.Approaches {
		e := c.cfg.Edges[info.Edge]
		for i := range r.Approach[a] {
			ap := &r.Approach[a][i]
			n := math.Max(1, float64(c.approachN[i]))
			ap.QueueVeh = round2(ap.QueueVeh / n)
			ap.QueueM = round1(ap.QueueM / n)
			ap.MaxQueueM = round1(ap.MaxQueueM)
			if ap.served > 0 {
				ap.DelayS = round1(ap.delaySum / float64(ap.served))
				ap.StopsPerVeh = round2(float64(ap.stops) / float64(ap.served))
			}
			ap.VolumeVPH = math.Round(float64(ap.served) / hours)
			lanes := math.Max(1, float64(e.Lanes))
			if ap.GreenS > 0 {
				capVPH := SatFlowVPHPL * lanes * ap.GreenS / iv
				ap.DoS = round2(ap.VolumeVPH / capVPH)
				ap.GreenUtil = round2(math.Min(1, float64(ap.servedGreen)/(SatFlowVPHPL/3600*lanes*ap.GreenS)))
			}
			ap.GreenS = round1(ap.GreenS)
		}
	}
	for e, info := range c.cfg.Edges {
		for i := range r.Link[e] {
			lp := &r.Link[e][i]
			if lp.ttN > 0 {
				lp.TravelTimeS = round1(lp.ttSum / float64(lp.ttN))
			}
			if lp.vehSteps > 0 {
				lp.SpeedKMH = round1(lp.speedSum / lp.vehSteps * 3.6)
				lp.DensityVPK = round2(lp.vehSteps / iv / math.Max(info.LengthM/1000, 0.001))
			}
			if lp.TravelTimeS > 0 && info.VmaxMS > 0 {
				lp.TTI = round2(lp.TravelTimeS / (info.LengthM / info.VmaxMS))
			}
			lp.VolumeVPH = math.Round(float64(lp.entries) / hours)
		}
	}
	for d := range r.Detector {
		for i := range r.Detector[d] {
			dp := &r.Detector[d][i]
			if dp.steps > 0 {
				dp.OccupancyPC = round2(dp.occSum / float64(dp.steps))
			}
			dp.VolumeVPH = math.Round(float64(dp.Count) / hours)
		}
	}
	// Detector-estimated queue per intersection (sum over its detectors'
	// approach groups is approximate: one estimate per intersection).
	byInter := map[string][]int{}
	for d, info := range c.cfg.Detectors {
		byInter[info.Intersection] = append(byInter[info.Intersection], d)
	}
	for in, ds := range byInter {
		series := make([]float64, len(r.Network))
		infos := make([]DetectorInfo, len(ds))
		for j, d := range ds {
			infos[j] = c.cfg.Detectors[d]
		}
		for i := range series {
			occ := make([]float64, len(ds))
			for j, d := range ds {
				occ[j] = r.Detector[d][i].OccupancyPC
			}
			series[i] = round1(EstimateQueue(infos, occ, 1))
		}
		r.EstQueue[in] = series
	}
	c.totals(endS)
	c.coordination(endS)
	c.finishCorridors(endS)
	return r
}

// coordination computes arrivals on green and Purdue diagram cycles.
func (c *Collector) coordination(endS float64) {
	r := c.res
	r.PCD = make([][]PCDCycle, len(c.cfg.Approaches))
	for a := range c.cfg.Approaches {
		g := c.greens[a]
		if len(g) == 0 || a >= len(r.Totals.Approaches) {
			continue
		}
		for k := range g {
			if math.IsInf(g[k][1], 1) {
				g[k][1] = endS
			}
		}
		arr := c.arrivals[a]
		sort.Float64s(arr)
		var onGreen, total int
		var greenTime, cycleTime float64
		// Cycles run from the end of one green to the end of the next.
		for k := 1; k < len(g); k++ {
			start, end := g[k-1][1], g[k][1]
			if start < c.cfg.MeasureFromS || end > endS {
				continue
			}
			cyc := PCDCycle{StartS: start, CycleS: end - start, GreenStartS: g[k][0] - start}
			i := sort.SearchFloat64s(arr, start)
			for ; i < len(arr) && arr[i] < end; i++ {
				off := arr[i] - start
				cyc.Arrivals = append(cyc.Arrivals, math.Round(off*10)/10)
				total++
				if arr[i] >= g[k][0] {
					onGreen++
				}
			}
			greenTime += g[k][1] - g[k][0]
			cycleTime += end - start
			r.PCD[a] = append(r.PCD[a], cyc)
		}
		t := &r.Totals.Approaches[a]
		t.Arrivals = total
		if total > 0 {
			t.PercentOnGreen = round1(100 * float64(onGreen) / float64(total))
			if greenTime > 0 {
				t.PlatoonRatio = round2(float64(onGreen) / float64(total) / (greenTime / cycleTime))
			}
		}
	}
}

func (c *Collector) measured(i int, endS float64) bool {
	start := c.cfg.BeginS + float64(i)*c.cfg.IntervalS
	return start+1e-6 >= c.cfg.MeasureFromS && start < endS
}

func (c *Collector) totals(endS float64) {
	r := c.res
	iv := c.cfg.IntervalS
	inters := map[string]*struct {
		delay        float64
		served, fail int
		maxQ         int
		q            float64
	}{}
	var n int
	for i := range r.Network {
		if c.measured(i, endS) {
			n++
		}
	}
	hours := math.Max(float64(n)*iv/3600, 1e-9)
	for a, info := range c.cfg.Approaches {
		t := ApproachTotal{Edge: c.cfg.Edges[info.Edge].ID, Intersection: info.Intersection}
		var served, stops, servedGreen int
		var delay, green, q float64
		for i, ap := range r.Approach[a] {
			if !c.measured(i, endS) {
				continue
			}
			served += ap.served
			stops += ap.stops
			servedGreen += ap.servedGreen
			delay += ap.delaySum
			green += ap.GreenS
			q += ap.QueueVeh
			t.CycleFailures += ap.CycleFailures
			t.Spillback = t.Spillback || ap.Spillback
			if ap.MaxQueueVeh > t.MaxQueueVeh {
				t.MaxQueueVeh = ap.MaxQueueVeh
			}
			t.MaxQueueM = math.Max(t.MaxQueueM, ap.MaxQueueM)
			// Per-interval intersection series.
			ip := r.Intersection[info.Intersection]
			for len(ip) <= i {
				ip = append(ip, IntersectionPoint{})
			}
			ip[i].Throughput += ap.served
			ip[i].CycleFailures += ap.CycleFailures
			ip[i].QueueVeh = round2(ip[i].QueueVeh + ap.QueueVeh)
			ip[i].DelayS += ap.delaySum // summed; divided below
			r.Intersection[info.Intersection] = ip
		}
		if served > 0 {
			t.DelayS = round1(delay / float64(served))
			t.StopsPerVeh = round2(float64(stops) / float64(served))
		}
		if n > 0 {
			t.QueueVeh = round2(q / float64(n))
		}
		t.VolumeVPH = math.Round(float64(served) / hours)
		lanes := math.Max(1, float64(c.cfg.Edges[info.Edge].Lanes))
		if green > 0 {
			t.DoS = round2(t.VolumeVPH / (SatFlowVPHPL * lanes * green / (float64(n) * iv)))
			t.GreenUtil = round2(math.Min(1, float64(servedGreen)/(SatFlowVPHPL/3600*lanes*green)))
		}
		r.Totals.Approaches = append(r.Totals.Approaches, t)
		x := inters[info.Intersection]
		if x == nil {
			x = &struct {
				delay        float64
				served, fail int
				maxQ         int
				q            float64
			}{}
			inters[info.Intersection] = x
		}
		x.delay += delay
		x.served += served
		x.fail += t.CycleFailures
		x.maxQ += t.MaxQueueVeh
	}
	for id, ip := range r.Intersection {
		for i := range ip {
			if ip[i].Throughput > 0 {
				ip[i].DelayS = round1(ip[i].DelayS / float64(ip[i].Throughput))
			} else {
				ip[i].DelayS = 0
			}
			ip[i].LOS = LOS(ip[i].DelayS, r.losThresh)
		}
		r.Intersection[id] = ip
	}
	r.Totals.Intersections = map[string]IntersectionTotal{}
	for id, x := range inters {
		t := IntersectionTotal{Throughput: x.served, CycleFailures: x.fail, MaxQueueVeh: x.maxQ}
		if x.served > 0 {
			t.DelayS = round1(x.delay / float64(x.served))
		}
		t.LOS = LOS(t.DelayS, r.losThresh)
		r.Totals.Intersections[id] = t
	}
	for e, info := range c.cfg.Edges {
		var tt float64
		var ttN, entries int
		var sp, steps float64
		for i, lp := range r.Link[e] {
			if !c.measured(i, endS) {
				continue
			}
			tt += lp.ttSum
			ttN += lp.ttN
			entries += lp.entries
			sp += lp.speedSum
			steps += lp.vehSteps
		}
		if entries == 0 && ttN == 0 {
			continue
		}
		t := LinkTotal{Edge: info.ID, VolumeVPH: math.Round(float64(entries) / hours)}
		if info.VmaxMS > 0 {
			t.FreeFlowS = round1(info.LengthM / info.VmaxMS)
		}
		if ttN > 0 {
			t.TravelTimeS = round1(tt / float64(ttN))
			if t.FreeFlowS > 0 {
				t.TTI = round2(t.TravelTimeS / t.FreeFlowS)
			}
		}
		if steps > 0 {
			t.SpeedKMH = round1(sp / steps * 3.6)
			t.DensityVPK = round2(steps / (float64(n) * iv) / math.Max(info.LengthM/1000, 0.001))
		}
		r.Totals.Links = append(r.Totals.Links, t)
	}
	sort.Slice(r.Totals.Links, func(i, j int) bool { return r.Totals.Links[i].Edge < r.Totals.Links[j].Edge })
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
