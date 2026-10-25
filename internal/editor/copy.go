package editor

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"traffic-studio/internal/geo"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
)

// CopyOptions controls copying signal definitions between intersections
// (INT-10).
type CopyOptions struct {
	// ApproachMap maps source approach codes (NB, EB, SB, WB, and PNB..PWB
	// for crossings) to target codes; unmapped codes match by compass.
	ApproachMap map[string]string `json:"approach_map,omitempty"`
	// RotateDeg is added to source headings before matching by compass.
	// With no approach map and no rotation, the quarter turn that matches
	// the most movements is used.
	RotateDeg float64 `json:"rotate_deg,omitempty"`
}

// MovementMatch is one target movement and where its group came from.
type MovementMatch struct {
	Index  int    `json:"index"`
	Key    string `json:"key"` // approach|direction
	Group  string `json:"group,omitempty"`
	Source []int  `json:"source,omitempty"` // matching source movements
}

// CopyResult is the target intersection with the copied definitions.
type CopyResult struct {
	Intersection model.Intersection `json:"intersection"`
	Movements    []MovementMatch    `json:"movements"`
	Warnings     []string           `json:"warnings"`
	Problems     []string           `json:"problems"`
	RotateDeg    float64            `json:"rotate_deg"`
	Matched      int                `json:"matched"`
}

// movementKey describes a movement by approach and turn so that it can be
// matched at another intersection: vehicles by the compass direction of
// travel on the approach lane, crossings by the arm they cross.
func movementKey(net *sumonet.Network, in *model.Intersection, l model.Link, rotate float64, amap map[string]string) string {
	code := ""
	if strings.HasPrefix(l.FromEdge, ":") {
		if lane := net.Lanes[l.FromLane]; lane != nil && len(lane.Shape) > 0 {
			mid := lane.Shape[len(lane.Shape)/2]
			ll := net.LonLat(mid)
			code = "P" + importer.Approach(math.Mod(geo.Bearing(geo.LonLat{Lon: in.Lon, Lat: in.Lat}, ll)+rotate+360, 360))
		}
	} else if _, heading, ok := net.LaneEnd(l.FromLane); ok {
		code = importer.Approach(math.Mod(heading+rotate+360, 360))
	}
	if m, ok := amap[code]; ok && m != "" {
		code = m
	}
	return code + "|" + strings.ToLower(l.Dir)
}

// CopyDefinitions copies signal groups, stages, plans, schedule,
// transitions, intergreens and timing overrides from src to dst, mapping
// movements by approach and turn. Detector references map to the target's
// detector with the same purpose on the matching approach lane.
func CopyDefinitions(srcNet, dstNet *sumonet.Network, src, dst model.Intersection, opt CopyOptions, lefthand bool, minimums model.TimingDefaults) CopyResult {
	if len(opt.ApproachMap) == 0 && opt.RotateDeg == 0 {
		var best CopyResult
		for _, rot := range []float64{0, 90, 180, 270} {
			o := opt
			o.RotateDeg = rot
			r := copyDefinitions(srcNet, dstNet, src, dst, o, lefthand, minimums)
			if rot == 0 || r.Matched > best.Matched || (r.Matched == best.Matched && len(r.Problems) < len(best.Problems)) {
				best = r
			}
		}
		if best.RotateDeg != 0 {
			best.Warnings = append(best.Warnings, fmt.Sprintf("Approaches were matched after turning the source by %.0f°.", best.RotateDeg))
		}
		return best
	}
	return copyDefinitions(srcNet, dstNet, src, dst, opt, lefthand, minimums)
}

func copyDefinitions(srcNet, dstNet *sumonet.Network, src, dst model.Intersection, opt CopyOptions, lefthand bool, minimums model.TimingDefaults) CopyResult {
	res := CopyResult{Warnings: []string{}, RotateDeg: opt.RotateDeg}
	keyGroups := map[string][]string{}
	keyLinks := map[string][]int{}
	groupOf := map[int]string{}
	for _, g := range src.SignalGroups {
		for _, i := range g.Links {
			groupOf[i] = g.ID
		}
	}
	for _, l := range src.Links {
		k := movementKey(srcNet, &src, l, opt.RotateDeg, opt.ApproachMap)
		keyLinks[k] = append(keyLinks[k], l.Index)
		if g := groupOf[l.Index]; g != "" && !containsS(keyGroups[k], g) {
			keyGroups[k] = append(keyGroups[k], g)
		}
	}
	out := dst
	targetLinks := map[string][]int{}
	var unmatched []string
	for _, l := range dst.Links {
		k := movementKey(dstNet, &dst, l, 0, nil)
		m := MovementMatch{Index: l.Index, Key: k, Source: keyLinks[k]}
		if gs := keyGroups[k]; len(gs) > 0 {
			m.Group = gs[0]
			res.Matched++
			targetLinks[gs[0]] = append(targetLinks[gs[0]], l.Index)
			if len(gs) > 1 {
				res.Warnings = append(res.Warnings, fmt.Sprintf("Movement %d (%s) matches groups %s at the source; it was put in %s.", l.Index, k, strings.Join(gs, ", "), gs[0]))
			}
		} else {
			unmatched = append(unmatched, fmt.Sprintf("%d (%s %s→%s)", l.Index, k, l.FromEdge, l.ToEdge))
		}
		res.Movements = append(res.Movements, m)
	}
	if len(unmatched) > 0 {
		res.Warnings = append(res.Warnings, "No source movement matches target movements "+strings.Join(unmatched, ", ")+"; add them to a group.")
	}

	kept := map[string]bool{}
	out.SignalGroups = nil
	for _, g := range src.SignalGroups {
		links := targetLinks[g.ID]
		if len(links) == 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("Group %s (%s) has no matching movement at the target and was left out.", g.ID, g.Name))
			continue
		}
		sort.Ints(links)
		g.Links = links
		out.SignalGroups = append(out.SignalGroups, g)
		kept[g.ID] = true
	}

	detMap := mapDetectors(srcNet, dstNet, &src, &dst, opt)
	mapDets := func(stage string, list []string) []string {
		var outList []string
		for _, d := range list {
			if t, ok := detMap[d]; ok {
				if !containsS(outList, t) {
					outList = append(outList, t)
				}
			} else {
				res.Warnings = append(res.Warnings, fmt.Sprintf("Stage %s: detector %s has no counterpart at the target and was dropped.", stage, d))
			}
		}
		return outList
	}
	stagesKept := map[string]bool{}
	out.Stages = nil
	for _, st := range src.Stages {
		var groups []string
		for _, g := range st.Groups {
			if kept[g] {
				groups = append(groups, g)
			}
		}
		if len(groups) == 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("Stage %s (%s) has no groups at the target and was left out.", st.ID, st.Name))
			continue
		}
		st.Groups = groups
		st.DemandDetectors = mapDets(st.ID, st.DemandDetectors)
		st.ExtensionDetectors = mapDets(st.ID, st.ExtensionDetectors)
		if st.DemandDependent && len(st.DemandDetectors) == 0 {
			st.DemandDependent = false
			res.Warnings = append(res.Warnings, fmt.Sprintf("Stage %s is no longer demand-dependent: none of its demand detectors exist at the target.", st.ID))
		}
		out.Stages = append(out.Stages, st)
		stagesKept[st.ID] = true
	}
	out.Plans = nil
	for _, pl := range src.Plans {
		var ps []model.PlanStage
		for _, s := range pl.Stages {
			if stagesKept[s.Stage] {
				ps = append(ps, s)
			}
		}
		if len(ps) == 0 {
			continue
		}
		pl.Stages = ps
		out.Plans = append(out.Plans, pl)
	}
	out.Schedule = nil
	for _, e := range src.Schedule {
		if out.PlanByID(e.Plan) != nil {
			out.Schedule = append(out.Schedule, e)
		}
	}
	out.Transitions = nil
	if len(src.Transitions) > 0 {
		out.Transitions = map[string][]string{}
		for from, tos := range src.Transitions {
			if !stagesKept[from] {
				continue
			}
			for _, to := range tos {
				if stagesKept[to] {
					out.Transitions[from] = append(out.Transitions[from], to)
				}
			}
		}
	}
	out.Intergreens = nil
	if len(src.Intergreens) > 0 {
		out.Intergreens = map[string]map[string]float64{}
		for a, m := range src.Intergreens {
			for b, v := range m {
				if kept[a] && kept[b] {
					if out.Intergreens[a] == nil {
						out.Intergreens[a] = map[string]float64{}
					}
					out.Intergreens[a][b] = v
				}
			}
		}
	}
	if src.Timing != nil {
		t := *src.Timing
		out.Timing = &t
	}
	out.Verified = false
	GreenStates(dstNet, &out, lefthand)
	res.Intersection = out
	res.Problems = Validate(dstNet, &out, minimums)
	if res.Problems == nil {
		res.Problems = []string{}
	}
	return res
}

// mapDetectors maps source detector IDs to target detectors with the same
// purpose, approach and lane index (counted from the kerb).
func mapDetectors(srcNet, dstNet *sumonet.Network, src, dst *model.Intersection, opt CopyOptions) map[string]string {
	laneKey := func(net *sumonet.Network, in *model.Intersection, d model.Detector, rotate float64, amap map[string]string) string {
		lane := net.Lanes[d.Lane]
		if lane == nil {
			return ""
		}
		k := movementKey(net, in, model.Link{FromEdge: lane.Edge, FromLane: d.Lane}, rotate, amap)
		return fmt.Sprintf("%s|%d|%s", strings.TrimSuffix(k, "|"), lane.Index, d.Purpose)
	}
	targets := map[string]string{}
	for _, d := range dst.Detectors {
		if k := laneKey(dstNet, dst, d, 0, nil); k != "" {
			if _, dup := targets[k]; !dup {
				targets[k] = d.ID
			}
		}
	}
	out := map[string]string{}
	for _, d := range src.Detectors {
		if t, ok := targets[laneKey(srcNet, src, d, opt.RotateDeg, opt.ApproachMap)]; ok {
			out[d.ID] = t
		}
	}
	return out
}
