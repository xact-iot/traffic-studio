package importer

import (
	"fmt"

	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
)

// Health builds the network health report (IMP-15).
func Health(net *sumonet.Network, inters []model.Intersection, entries, exits map[string]bool) model.HealthReport {
	var h model.HealthReport
	h.Counts = map[string]int{}
	if len(inters) == 0 {
		h.Add(model.HealthItem{Severity: "warning", Code: "no_signals", Message: "No signalized intersections were found in this area. Check that OpenStreetMap has traffic signals mapped here."})
	}
	for _, in := range inters {
		if !in.Controllable {
			h.Add(model.HealthItem{Severity: "warning", Code: "signal_not_converted", Object: in.TLID, Lon: in.Lon, Lat: in.Lat,
				Message: fmt.Sprintf("%s: signal program not converted (%s). SUMO runs its original program.", in.Name, in.ConversionError)})
		}
		if len(in.Detectors) == 0 {
			h.Add(model.HealthItem{Severity: "warning", Code: "no_detectors", Object: in.TLID, Lon: in.Lon, Lat: in.Lat, Message: in.Name + " has no detectors."})
		}
	}
	if n := len(inters); n > 0 {
		h.Add(model.HealthItem{Severity: "info", Code: "signals_unverified", Message: fmt.Sprintf("%d signal programs and their detectors were generated automatically and are unverified. Review them against field data.", n)})
	}

	// Connectivity against the main strongly connected network. Boundary
	// entries only need to reach it and exits only need to be reached.
	edges, _, adj := net.EdgeGraph()
	main, fwd, bwd := sumonet.Reachability(adj)
	report := func(code, msg string, list []int) {
		for k, i := range list {
			if k == 10 {
				h.Add(model.HealthItem{Severity: "warning", Code: code, Message: fmt.Sprintf("%d further edges have the same problem.", len(list)-10)})
				break
			}
			e := edges[i]
			sh := e.CenterShape()
			ll := net.LonLat(sh[len(sh)/2])
			h.Add(model.HealthItem{Severity: "warning", Code: code, Object: e.ID, Lon: ll.Lon, Lat: ll.Lat, Message: fmt.Sprintf(msg, e.ID, orDash(e.Name))})
		}
	}
	var isolated, traps []int
	for i, e := range edges {
		if main[i] || len(e.Lanes) == 0 || !e.Lanes[0].AllowsPassenger() {
			continue
		}
		switch {
		case !fwd[i] && !bwd[i]:
			isolated = append(isolated, i)
		case fwd[i] && !bwd[i] && !exits[e.ID]:
			traps = append(traps, i)
		case !fwd[i] && bwd[i] && !entries[e.ID]:
			// Can reach the network but cannot be reached: unusable as a destination.
			isolated = append(isolated, i)
		}
	}
	report("disconnected", "Edge %s (%s) is not connected to the main network in both directions.", isolated)
	report("trap", "Edge %s (%s) can be entered but has no way back to the main network.", traps)
	short := 0
	for _, e := range edges {
		if e.Length() < 2 {
			short++
		}
	}
	if short > 0 {
		h.Add(model.HealthItem{Severity: "info", Code: "short_edges", Message: fmt.Sprintf("%d edges are shorter than 2 m; check junction geometry there.", short)})
	}
	return h
}

func orDash(s string) string {
	if s == "" {
		return "unnamed"
	}
	return s
}
