package demand

import (
	"fmt"
	"os"
	"strings"

	"traffic-studio/internal/model"
)

// WriteFlows writes the run-time flows of a scenario (DEM-06, DEM-07):
// one SUMO flow per route or entry and 15-minute interval. SUMO routes each
// vehicle between from, via and to at insertion. Entry flows without a
// destination are split over exits in proportion to exitWeights.
func WriteFlows(path string, beginS, endS int, routes []model.RouteFlow, entries []model.EntryFlow, exits []string, exitWeights []float64) (int, error) {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- Run-time flows from the demand editor -->\n<routes>\n")
	n := 0
	flow := func(id, typ, from, to string, via []string, k int, vph float64) {
		if vph <= 0 {
			return
		}
		b0 := beginS + k*900
		if b0 >= endS {
			return
		}
		e0 := min(b0+900, endS)
		viaAttr := ""
		if len(via) > 0 {
			viaAttr = ` via="` + xmlEscape(strings.Join(via, " ")) + `"`
		}
		fmt.Fprintf(&b, `    <flow id="%s_%d" type="%s" begin="%d" end="%d" vehsPerHour="%.2f" from="%s" to="%s"%s departLane="best" departSpeed="max"/>`+"\n",
			xmlEscape(id), k, xmlEscape(typ), b0, e0, vph, xmlEscape(from), xmlEscape(to), viaAttr)
		n++
	}
	for _, r := range routes {
		if len(r.Edges) < 2 {
			continue
		}
		for k, v := range r.VPH {
			flow("route_"+r.ID, typeOr(r.Type), r.Edges[0], r.Edges[len(r.Edges)-1], r.Edges[1:len(r.Edges)-1], k, v)
		}
	}
	var total float64
	for _, w := range exitWeights {
		total += w
	}
	for i, e := range entries {
		for k, v := range e.VPH {
			if e.To != "" {
				flow(fmt.Sprintf("entry%d", i), typeOr(e.Type), e.Edge, e.To, nil, k, v)
				continue
			}
			for j, x := range exits {
				if x == e.Edge || total == 0 {
					continue
				}
				flow(fmt.Sprintf("entry%d_x%d", i, j), typeOr(e.Type), e.Edge, x, nil, k, v*exitWeights[j]/total)
			}
		}
	}
	b.WriteString("</routes>\n")
	return n, os.WriteFile(path, []byte(b.String()), 0o644)
}

func typeOr(t string) string {
	if t == "" {
		return "passenger"
	}
	return t
}
