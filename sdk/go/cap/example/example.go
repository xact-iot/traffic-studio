// Package example is a small vehicle-actuated strategy written against the
// CAP SDK: each intersection keeps its stage while vehicles keep arriving
// and moves on at the first gap after minimum green, to the stage with the
// most waiting demand. The safety rules (minimum and maximum green,
// intergreens) are the service's job, so the strategy only chooses stages.
package example

import (
	"traffic-studio/sdk/go/cap"
)

type site struct {
	desc     cap.IntersectionDesc
	stageDet map[string][]string // stage -> detectors on its lanes
	demand   map[string]int      // vehicles counted since the stage last ran
	minGreen map[string]float64
	taken    bool
}

// Episode controls the intersections of one run.
type Episode struct {
	sites map[string]*site
	order []string
}

// New is a cap.Factory.
func New(d *cap.Describe) (cap.Episode, error) {
	e := &Episode{sites: map[string]*site{}}
	for _, in := range d.Intersections {
		s := &site{desc: in, stageDet: map[string][]string{}, demand: map[string]int{}, minGreen: map[string]float64{}}
		vehicleGroups := map[string]bool{}
		for _, g := range in.SignalGroups {
			if g.Type == "" || g.Type == "traffic" {
				vehicleGroups[g.ID] = true
			}
		}
		for _, st := range in.Stages {
			s.minGreen[st.ID] = st.MinGreenS
			inStage := map[string]bool{}
			for _, g := range st.Groups {
				if vehicleGroups[g] {
					inStage[g] = true
				}
			}
			for _, det := range in.Detectors {
				for _, g := range det.Groups {
					if inStage[g] {
						s.stageDet[st.ID] = append(s.stageDet[st.ID], det.ID)
						break
					}
				}
			}
		}
		e.sites[in.ID] = s
		e.order = append(e.order, in.ID)
	}
	return e, nil
}

func (e *Episode) Tick(t *cap.Tick) []cap.Command {
	var out []cap.Command
	for _, it := range t.Intersections {
		s := e.sites[it.ID]
		if s == nil {
			continue
		}
		counts := map[string]int{}
		present := map[string]bool{}
		for _, d := range it.Detectors {
			counts[d.ID] = d.Count
			present[d.ID] = d.Presence
		}
		for stage, dets := range s.stageDet {
			if stage == it.Stage && !it.InTransition {
				s.demand[stage] = 0
				continue
			}
			for _, d := range dets {
				s.demand[stage] += counts[d]
				if present[d] && s.demand[stage] == 0 {
					s.demand[stage] = 1
				}
			}
		}
		if !s.taken || it.Mode != "adapter" && it.Mode != "manual" && it.Mode != "off" {
			// Take control by holding the current stage.
			s.taken = true
			out = append(out, cap.Command{Intersection: it.ID, Action: cap.Hold})
			continue
		}
		if it.InTransition || it.StageElapsedS < s.minGreen[it.Stage] {
			continue
		}
		gap := true
		for _, d := range s.stageDet[it.Stage] {
			if counts[d] > 0 || present[d] {
				gap = false
			}
		}
		if !gap {
			continue
		}
		best, most := "", 0
		for _, st := range s.desc.Stages {
			if st.ID != it.Stage && s.demand[st.ID] > most {
				best, most = st.ID, s.demand[st.ID]
			}
		}
		if best != "" {
			out = append(out, cap.Command{Intersection: it.ID, Action: cap.GotoStage, Stage: best})
		}
	}
	return out
}

func (e *Episode) End(*cap.End) {}
