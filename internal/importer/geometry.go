package importer

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"

	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
)

// Geometry is the WGS84 network description the UI draws (IMP-11). Edge
// indexes are stable within a version and used by link-state stream frames.
type Geometry struct {
	Version   int                    `json:"version"`
	BBox      [4]float64             `json:"bbox"`
	Edges     []GeoEdge              `json:"edges"`
	Lanes     []GeoLane              `json:"lanes"`
	Signals   map[string][]GeoSignal `json:"signals"`
	Junctions []GeoJunction          `json:"junctions"`
	Detectors []GeoDetector          `json:"detectors"`
}

type GeoEdge struct {
	ID    string       `json:"id"`
	Name  string       `json:"name,omitempty"`
	Type  string       `json:"type,omitempty"`
	Lanes int          `json:"lanes"`
	Speed float64      `json:"speed"`
	Shape [][2]float64 `json:"shape"`
}

type GeoLane struct {
	Edge  int          `json:"edge"`
	Index int          `json:"index"`
	Width float64      `json:"width"`
	Shape [][2]float64 `json:"shape"`
}

// GeoSignal is where a controlled link's signal is drawn: the end of its
// approach lane, with the lane heading (compass degrees) and width.
type GeoSignal struct {
	Link    int     `json:"i"`
	Lane    int     `json:"lane"`
	Lon     float64 `json:"lon"`
	Lat     float64 `json:"lat"`
	Heading float64 `json:"h"`
	Width   float64 `json:"w"`
}

type GeoJunction struct {
	TL   string  `json:"tl"`
	ID   string  `json:"id"`
	Name string  `json:"name"`
	Lon  float64 `json:"lon"`
	Lat  float64 `json:"lat"`
}

type GeoDetector struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Type    string  `json:"type"`
	TL      string  `json:"tl"`
	Lon     float64 `json:"lon"`
	Lat     float64 `json:"lat"`
	Purpose string  `json:"purpose"`
}

func r6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

func shapeLL(net *sumonet.Network, pts []sumonet.Point) [][2]float64 {
	out := make([][2]float64, len(pts))
	for i, p := range pts {
		ll := net.LonLat(p)
		out[i] = [2]float64{r6(ll.Lon), r6(ll.Lat)}
	}
	return out
}

// BuildGeometry produces the UI geometry for a network and its intersections.
func BuildGeometry(net *sumonet.Network, inters []model.Intersection) *Geometry {
	bb := net.BBox()
	g := &Geometry{Version: 1, BBox: [4]float64{r6(bb.West), r6(bb.South), r6(bb.East), r6(bb.North)}, Signals: map[string][]GeoSignal{}}
	laneIndex := map[string]int{}
	for _, e := range net.NormalEdges() {
		ei := len(g.Edges)
		g.Edges = append(g.Edges, GeoEdge{ID: e.ID, Name: e.Name, Type: strings.TrimPrefix(e.Type, "highway."), Lanes: len(e.Lanes), Speed: math.Round(e.Speed()*10) / 10, Shape: shapeLL(net, e.CenterShape())})
		for _, l := range e.Lanes {
			laneIndex[l.ID] = len(g.Lanes)
			g.Lanes = append(g.Lanes, GeoLane{Edge: ei, Index: l.Index, Width: l.Width, Shape: shapeLL(net, l.Shape)})
		}
	}
	for _, in := range inters {
		var sigs []GeoSignal
		for _, l := range in.Links {
			ll, heading, ok := net.LaneEnd(l.FromLane)
			if !ok {
				continue
			}
			li, ok := laneIndex[l.FromLane]
			if !ok {
				li = -1
			}
			width := 3.2
			if lane := net.Lanes[l.FromLane]; lane != nil {
				width = lane.Width
			}
			sigs = append(sigs, GeoSignal{Link: l.Index, Lane: li, Lon: r6(ll.Lon), Lat: r6(ll.Lat), Heading: math.Round(heading*10) / 10, Width: width})
		}
		g.Signals[in.TLID] = sigs
		g.Junctions = append(g.Junctions, GeoJunction{TL: in.TLID, ID: in.ID, Name: in.Name, Lon: r6(in.Lon), Lat: r6(in.Lat)})
		for _, d := range in.Detectors {
			g.Detectors = append(g.Detectors, GeoDetector{ID: d.ID, Name: d.Name, Type: d.Type, TL: in.TLID, Lon: r6(d.Lon), Lat: r6(d.Lat), Purpose: d.Purpose})
		}
	}
	return g
}

// WriteSignalAudit exports signal positions as CSV and GeoJSON (IMP-18) so
// every mapped signal can be checked against local knowledge.
func WriteSignalAudit(csvPath, geojsonPath string, inters []model.Intersection) error {
	f, err := os.Create(csvPath)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	w.Write([]string{"tl_id", "name", "device_name", "lon", "lat", "controllable", "stages", "signal_groups", "detectors", "verified", "conversion_note"})
	type feature struct {
		Type       string         `json:"type"`
		Geometry   map[string]any `json:"geometry"`
		Properties map[string]any `json:"properties"`
	}
	var feats []feature
	for _, in := range inters {
		w.Write([]string{in.TLID, in.Name, in.DeviceName, fmt.Sprintf("%.6f", in.Lon), fmt.Sprintf("%.6f", in.Lat),
			fmt.Sprint(in.Controllable), fmt.Sprint(len(in.Stages)), fmt.Sprint(len(in.SignalGroups)), fmt.Sprint(len(in.Detectors)), fmt.Sprint(in.Verified), in.ConversionError})
		feats = append(feats, feature{Type: "Feature",
			Geometry:   map[string]any{"type": "Point", "coordinates": []float64{r6(in.Lon), r6(in.Lat)}},
			Properties: map[string]any{"tl_id": in.TLID, "name": in.Name, "device_name": in.DeviceName, "controllable": in.Controllable, "stages": len(in.Stages), "verified": in.Verified, "conversion_note": in.ConversionError}})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(map[string]any{"type": "FeatureCollection", "features": feats, "attribution": "Map data © OpenStreetMap contributors (ODbL)"}, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(geojsonPath, b, 0o644)
}
