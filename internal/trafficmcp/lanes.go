package trafficmcp

import (
	"fmt"
	"sort"
	"strings"

	"traffic-studio/internal/editor"
	"traffic-studio/internal/model"
)

// AgencyLane is a lane of an approach in the agency's records.
type AgencyLane struct {
	FromKerb int      `json:"from_kerb" jsonschema:"lane number from the kerb (1 = kerb lane)"`
	Turns    []string `json:"turns" jsonschema:"turns allowed from the lane: left, through, right, u_turn"`
}

// AgencyApproach is an approach's lane layout in the agency's records.
type AgencyApproach struct {
	Intersection string       `json:"intersection" jsonschema:"the intersection: agency ID, Traffic Studio ID, TL ID or name"`
	Approach     ApproachRef  `json:"approach" jsonschema:"the approach"`
	Lanes        []AgencyLane `json:"lanes" jsonschema:"every lane of the approach at the stop line, kerb lane first"`
}

// LaneComparison compares an approach with the agency's layout and
// proposes a road patch to make them agree.
type LaneComparison struct {
	Intersection string              `json:"intersection"`
	Approach     string              `json:"approach"`
	Edge         string              `json:"edge,omitempty"`
	Matches      bool                `json:"matches"`
	Differences  []string            `json:"differences"`
	Patch        *model.NetworkPatch `json:"patch,omitempty"`
	Error        string              `json:"error,omitempty"`
}

var turnCode = map[string]string{"left": "l", "through": "s", "straight": "s", "right": "r", "u_turn": "t", "uturn": "t"}

// compareLanes compares one approach. links are the intersection's
// movements, which give each turn's destination edge.
func compareLanes(in *model.Intersection, aps []editor.Approach, ag AgencyApproach) LaneComparison {
	out := LaneComparison{Intersection: in.Name, Approach: ag.Approach.String(), Differences: []string{}}
	a, err := resolveApproach(ag.Approach, aps)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Approach, out.Edge = approachLabel(*a), a.Edge
	// Destination edges by turn, from the current movements.
	dest := map[string]string{}
	for _, l := range in.Links {
		if l.FromEdge == a.Edge {
			d := strings.ToLower(l.Dir)
			if d == "l" || d == "r" || d == "s" || d == "t" {
				dest[d] = l.ToEdge
			}
		}
	}
	patch := &model.NetworkPatch{}
	if len(ag.Lanes) != len(a.Lanes) {
		out.Differences = append(out.Differences, fmt.Sprintf("%d lanes in Traffic Studio, %d in the agency's records", len(a.Lanes), len(ag.Lanes)))
		patch.Edges = append(patch.Edges, model.EdgePatch{ID: a.Edge, NumLanes: len(ag.Lanes)})
	}
	have := map[int]map[string]bool{}
	for _, l := range a.Lanes {
		have[l.FromKerb] = map[string]bool{}
		for _, d := range l.Turns {
			have[l.FromKerb][strings.ToLower(d)] = true
		}
	}
	lanes := append([]AgencyLane(nil), ag.Lanes...)
	sort.Slice(lanes, func(i, j int) bool { return lanes[i].FromKerb < lanes[j].FromKerb })
	for _, l := range lanes {
		want := map[string]bool{}
		for _, t := range l.Turns {
			c, ok := turnCode[strings.ToLower(strings.TrimSpace(t))]
			if !ok {
				out.Error = fmt.Sprintf("turn %q must be left, through, right or u_turn", t)
				return out
			}
			want[c] = true
		}
		cur := have[l.FromKerb]
		for _, c := range []string{"l", "s", "r", "t"} {
			switch {
			case want[c] && !cur[c]:
				out.Differences = append(out.Differences, fmt.Sprintf("lane %d: %s turn missing", l.FromKerb, dirNames([]string{c})[0]))
				if to := dest[c]; to != "" {
					patch.Connections = append(patch.Connections, model.ConnectionPatch{From: a.Edge, To: to, FromLane: l.FromKerb - 1, ToLane: 0})
				} else {
					out.Differences = append(out.Differences, fmt.Sprintf("lane %d: no road for the %s turn in the network, so it cannot be added by a turn edit", l.FromKerb, dirNames([]string{c})[0]))
				}
			case !want[c] && cur[c] && l.FromKerb <= len(a.Lanes):
				out.Differences = append(out.Differences, fmt.Sprintf("lane %d: %s turn not allowed by the agency", l.FromKerb, dirNames([]string{c})[0]))
				for _, il := range in.Links {
					if il.FromEdge == a.Edge && strings.ToLower(il.Dir) == c && laneIndex(il.FromLane) == l.FromKerb-1 {
						patch.Connections = append(patch.Connections, model.ConnectionPatch{From: a.Edge, To: il.ToEdge, FromLane: l.FromKerb - 1, ToLane: laneIndex(il.ToLane), Delete: true})
					}
				}
			}
		}
	}
	out.Matches = len(out.Differences) == 0
	if !patch.Empty() {
		out.Patch = patch
	}
	return out
}

func laneIndex(laneID string) int {
	i := strings.LastIndexByte(laneID, '_')
	n := 0
	fmt.Sscan(laneID[i+1:], &n)
	return n
}
