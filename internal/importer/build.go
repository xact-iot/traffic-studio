package importer

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"traffic-studio/internal/ids"
	"traffic-studio/internal/model"
	"traffic-studio/internal/signal"
	"traffic-studio/internal/sumonet"
)

// Detector placement defaults (IMP-13).
const (
	stopLineLengthM = 20.0
	advanceDistM    = 40.0
)

// BuildIntersections converts every traffic light into an intersection with
// a stage model, a name, an XACT device name and default detectors. Lights
// that cannot be converted are kept with Controllable=false so SUMO runs
// their original program unchanged.
func BuildIntersections(net *sumonet.Network) []model.Intersection {
	taken := map[string]bool{}
	detTaken := map[string]bool{}
	var out []model.Intersection
	for _, tlID := range net.TLOrder {
		in, err := signal.Convert(net, tlID)
		if err != nil {
			in.Controllable = false
			in.ConversionError = err.Error()
		}
		in.ID = ids.New()
		in.Name = intersectionName(net, tlID)
		in.DeviceName = ids.UniqueDeviceName(ids.DeviceName(strings.Split(in.Name, " / ")...), tlID, taken)
		in.Lon, in.Lat = intersectionPosition(net, tlID)
		in.Detectors = placeDetectors(net, &in, detTaken)
		out = append(out, in)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// intersectionName joins the two most common street names on the approaches.
func intersectionName(net *sumonet.Network, tlID string) string {
	counts := map[string]int{}
	for _, c := range net.TLLinks(tlID) {
		if e := net.Edges[c.From]; e != nil && e.Name != "" {
			counts[e.Name]++
		}
	}
	names := make([]string, 0, len(counts))
	for n := range counts {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if counts[names[i]] != counts[names[j]] {
			return counts[names[i]] > counts[names[j]]
		}
		return names[i] < names[j]
	})
	switch len(names) {
	case 0:
		return "Junction " + shortID(tlID)
	case 1:
		return names[0]
	}
	return names[0] + " / " + names[1]
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "GS_")
	id = strings.TrimPrefix(id, "cluster_")
	if len(id) > 24 {
		id = id[:24]
	}
	return id
}

func intersectionPosition(net *sumonet.Network, tlID string) (float64, float64) {
	js := net.TLJunctions(tlID)
	if len(js) == 0 {
		return 0, 0
	}
	var x, y float64
	for _, j := range js {
		x += j.X
		y += j.Y
	}
	ll := net.LonLat(sumonet.Point{X: x / float64(len(js)), Y: y / float64(len(js))})
	return ll.Lon, ll.Lat
}

// Approach returns a compass approach code (NB, EB, SB, WB) for a heading.
func Approach(heading float64) string {
	switch {
	case heading >= 315 || heading < 45:
		return "NB"
	case heading < 135:
		return "EB"
	case heading < 225:
		return "SB"
	}
	return "WB"
}

// placeDetectors adds a stop-line lane-area detector and an advance loop to
// every approach lane of the intersection.
func placeDetectors(net *sumonet.Network, in *model.Intersection, taken map[string]bool) []model.Detector {
	seen := map[string]bool{}
	var out []model.Detector
	for _, l := range in.Links {
		if seen[l.FromLane] {
			continue
		}
		seen[l.FromLane] = true
		out = append(out, LaneDetectors(net, in, l.FromLane, taken)...)
	}
	return out
}

// ApproachLabel names an approach lane like the import does, for example
// "Hout Street EB L0": the street, the compass direction of travel and the
// lane index.
func ApproachLabel(net *sumonet.Network, laneID string) string {
	lane := net.Lanes[laneID]
	if lane == nil {
		return laneID
	}
	street := "Approach"
	if edge := net.Edges[lane.Edge]; edge != nil && edge.Name != "" {
		street = edge.Name
	}
	_, heading, _ := net.LaneEnd(lane.ID)
	return fmt.Sprintf("%s %s L%d", street, Approach(heading), lane.Index)
}

// LaneDetectors returns the detectors the import places on an approach
// lane: a stop-line lane-area detector, and an advance loop where the lane
// is long enough. Names are made unique against taken, which is updated.
func LaneDetectors(net *sumonet.Network, in *model.Intersection, laneID string, taken map[string]bool) []model.Detector {
	lane := net.Lanes[laneID]
	if lane == nil || strings.HasPrefix(lane.ID, ":") || lane.Length < 4 {
		return nil
	}
	label := ApproachLabel(net, laneID)
	length := math.Min(stopLineLengthM, lane.Length-1)
	pos := lane.Length - length - 0.5
	if pos < 0 {
		pos = 0
	}
	at, _ := net.PositionOnLane(lane.ID, pos+length/2)
	out := []model.Detector{{
		ID: "SL_" + lane.ID, Name: ids.UniqueDeviceName(ids.DeviceName(in.DeviceName, label, "SL"), "SL_"+lane.ID, taken),
		Type: "e2", Lane: lane.ID, PosM: round1(pos), LengthM: round1(length), Purpose: "stop_line",
		Lon: at.Lon, Lat: at.Lat, Auto: true,
	}}
	if lane.Length >= advanceDistM+5 {
		apos := lane.Length - advanceDistM
		at, _ := net.PositionOnLane(lane.ID, apos)
		out = append(out, model.Detector{
			ID: "AD_" + lane.ID, Name: ids.UniqueDeviceName(ids.DeviceName(in.DeviceName, label, "AD"), "AD_"+lane.ID, taken),
			Type: "e1", Lane: lane.ID, PosM: round1(apos), Purpose: "advance",
			Lon: at.Lon, Lat: at.Lat, Auto: true,
		})
	}
	return out
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// WriteDetectors writes the SUMO additional file for all detectors. Outputs
// go to "NUL": the service reads detectors through TraCI.
func WriteDetectors(path string, inters []model.Intersection) error {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- Generated by traffic-studio -->\n<additional>\n")
	for _, in := range inters {
		for _, d := range in.Detectors {
			switch d.SimType() {
			case "e2":
				fmt.Fprintf(&b, `    <laneAreaDetector id="%s" lane="%s" pos="%.2f" length="%.2f" freq="60" file="NUL"/>`+"\n", xmlAttr(d.ID), xmlAttr(d.Lane), d.PosM, d.LengthM)
			case "e1":
				fmt.Fprintf(&b, `    <inductionLoop id="%s" lane="%s" pos="%.2f" freq="60" file="NUL"/>`+"\n", xmlAttr(d.ID), xmlAttr(d.Lane), d.PosM)
			}
		}
	}
	b.WriteString("</additional>\n")
	return writeFile(path, b.String())
}

func xmlAttr(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}
