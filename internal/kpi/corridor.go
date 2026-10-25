package kpi

import (
	"math"

	"traffic-studio/internal/live"
)

// Corridor time-space data (UI-14): vehicle trajectories along a corridor
// and the signal greens its vehicles meet at each intersection.

// CorridorInfo configures a corridor for recording.
type CorridorInfo struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Edges         []int     `json:"edges"`   // edge indexes, in driving order
	Offsets       []float64 `json:"offsets"` // distance at the start of each edge (m)
	LengthM       float64   `json:"length_m"`
	Intersections []string  `json:"intersections"`
	IntersectionM []float64 `json:"intersection_m"` // stop-line distance of each intersection
	Approaches    []int     `json:"approaches"`     // approach index per intersection (-1 if none)
}

// CorridorTS is a corridor's recorded time-space data.
type CorridorTS struct {
	CorridorInfo
	SampleS      float64        `json:"sample_s"`
	Trajectories [][][2]float64 `json:"trajectories"` // per vehicle: [time, distance]
	Greens       [][][2]float64 `json:"greens"`       // per intersection: green intervals
}

// MaxTrajectories bounds the vehicles recorded per corridor.
const MaxTrajectories = 4000

type corridorRec struct {
	info   CorridorInfo
	edgeAt map[int]int // edge index -> position in the corridor
	trajOf map[int]int // vehicle key -> trajectory index
	traj   [][][2]float64
	last   float64
}

func (c *Collector) initCorridors() {
	for _, ci := range c.cfg.Corridors {
		r := &corridorRec{info: ci, edgeAt: map[int]int{}, trajOf: map[int]int{}, last: -1e9}
		for i, e := range ci.Edges {
			r.edgeAt[e] = i
		}
		c.corridors = append(c.corridors, r)
	}
}

// corridorStep samples vehicle positions on corridors every 2 s.
func (c *Collector) corridorStep(t float64, vehicles []live.Vehicle) {
	for _, r := range c.corridors {
		if t-r.last < 2-1e-6 {
			continue
		}
		r.last = t
		for _, v := range vehicles {
			k, ok := r.edgeAt[v.Edge]
			if !ok {
				continue
			}
			d := math.Round((r.info.Offsets[k]+v.Pos)*10) / 10
			ti, ok := r.trajOf[v.Key]
			if !ok {
				if len(r.traj) >= MaxTrajectories {
					continue
				}
				ti = len(r.traj)
				r.trajOf[v.Key] = ti
				r.traj = append(r.traj, nil)
			}
			r.traj[ti] = append(r.traj[ti], [2]float64{t, d})
		}
	}
}

func (c *Collector) finishCorridors(endS float64) {
	for _, r := range c.corridors {
		ts := CorridorTS{CorridorInfo: r.info, SampleS: 2}
		for _, tr := range r.traj {
			if len(tr) >= 2 {
				ts.Trajectories = append(ts.Trajectories, tr)
			}
		}
		for _, a := range r.info.Approaches {
			var g [][2]float64
			if a >= 0 && a < len(c.greens) {
				for _, iv := range c.greens[a] {
					end := iv[1]
					if math.IsInf(end, 1) {
						end = endS
					}
					g = append(g, [2]float64{iv[0], end})
				}
			}
			ts.Greens = append(ts.Greens, g)
		}
		c.res.Corridors = append(c.res.Corridors, ts)
	}
}
