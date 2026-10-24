// Package sumonet reads SUMO .net.xml files: the projection, edges, lanes,
// junctions, connections and traffic-light programs. It converts network
// coordinates to WGS84 so the UI never handles projected coordinates (IMP-11).
package sumonet

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"traffic-studio/internal/geo"
)

type Point struct{ X, Y float64 }

type Lane struct {
	ID       string
	Edge     string
	Index    int
	Speed    float64
	Length   float64
	Width    float64
	Allow    string
	Disallow string
	Shape    []Point
}

// AllowsPassenger reports whether passenger cars may use the lane.
func (l Lane) AllowsPassenger() bool { return allows(l.Allow, l.Disallow, "passenger") }

// Allows reports whether vehicle class vc may use the lane.
func (l Lane) Allows(vc string) bool { return allows(l.Allow, l.Disallow, vc) }

func allows(allow, disallow, vc string) bool {
	if allow != "" {
		if allow == "all" {
			return true
		}
		for _, c := range strings.Fields(allow) {
			if c == vc {
				return true
			}
		}
		return false
	}
	for _, c := range strings.Fields(disallow) {
		if c == vc || c == "all" {
			return false
		}
	}
	return true
}

type Edge struct {
	ID       string
	From     string
	To       string
	Priority int
	Type     string
	Name     string
	Function string // "" for normal edges, "internal", "crossing", "walkingarea"
	Lanes    []*Lane
	Shape    []Point
}

// Normal reports whether the edge is a regular road edge.
func (e *Edge) Normal() bool { return e.Function == "" || e.Function == "normal" }

// Length returns the length of the edge's first lane.
func (e *Edge) Length() float64 {
	if len(e.Lanes) == 0 {
		return 0
	}
	return e.Lanes[0].Length
}

// Speed returns the maximum lane speed in m/s.
func (e *Edge) Speed() float64 {
	s := 0.0
	for _, l := range e.Lanes {
		s = math.Max(s, l.Speed)
	}
	return s
}

// CenterShape returns the edge shape, or the middle lane shape when the edge has none.
func (e *Edge) CenterShape() []Point {
	if len(e.Shape) >= 2 {
		return e.Shape
	}
	if len(e.Lanes) == 0 {
		return nil
	}
	return e.Lanes[len(e.Lanes)/2].Shape
}

type Junction struct {
	ID       string
	Type     string
	X, Y     float64
	IncLanes []string
	Shape    []Point
}

type Connection struct {
	From      string
	To        string
	FromLane  int
	ToLane    int
	Via       string
	TL        string
	LinkIndex int
	Dir       string
	State     string
}

type Phase struct {
	Duration float64
	State    string
	MinDur   float64
	MaxDur   float64
	Name     string
}

type TLLogic struct {
	ID        string
	Type      string
	ProgramID string
	Offset    float64
	Phases    []Phase
}

// Network is a parsed .net.xml.
type Network struct {
	Version      string
	Projection   geo.Projection
	ConvBoundary [4]float64
	OrigBoundary [4]float64
	Edges        map[string]*Edge
	EdgeOrder    []string
	Lanes        map[string]*Lane
	Junctions    map[string]*Junction
	Connections  []Connection
	TLLogics     map[string]*TLLogic
	TLOrder      []string
}

// ReadFile parses a network file.
func ReadFile(path string) (*Network, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Read(f)
}

// Read parses a network from r using a streaming decoder.
func Read(r io.Reader) (*Network, error) {
	n := &Network{
		Edges: map[string]*Edge{}, Lanes: map[string]*Lane{}, Junctions: map[string]*Junction{},
		TLLogics: map[string]*TLLogic{},
	}
	dec := xml.NewDecoder(r)
	var (
		edge      *Edge
		tl        *TLLogic
		sawRoot   bool
		sawLoc    bool
		projParam string
		netOffset string
	)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("invalid network XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			a := attrs(t.Attr)
			switch t.Name.Local {
			case "net":
				sawRoot = true
				n.Version = a["version"]
			case "location":
				sawLoc = true
				projParam, netOffset = a["projParameter"], a["netOffset"]
				n.ConvBoundary = boundary(a["convBoundary"])
				n.OrigBoundary = boundary(a["origBoundary"])
			case "edge":
				edge = &Edge{ID: a["id"], From: a["from"], To: a["to"], Type: a["type"], Name: a["name"], Function: a["function"], Shape: shape(a["shape"])}
				edge.Priority, _ = strconv.Atoi(a["priority"])
				n.Edges[edge.ID] = edge
				n.EdgeOrder = append(n.EdgeOrder, edge.ID)
			case "lane":
				if edge == nil {
					continue
				}
				l := &Lane{ID: a["id"], Edge: edge.ID, Allow: a["allow"], Disallow: a["disallow"], Shape: shape(a["shape"])}
				l.Index, _ = strconv.Atoi(a["index"])
				l.Speed = num(a["speed"])
				l.Length = num(a["length"])
				l.Width = num(a["width"])
				if l.Width == 0 {
					l.Width = 3.2
				}
				edge.Lanes = append(edge.Lanes, l)
				n.Lanes[l.ID] = l
			case "tlLogic":
				tl = &TLLogic{ID: a["id"], Type: a["type"], ProgramID: a["programID"], Offset: num(a["offset"])}
			case "phase":
				if tl != nil {
					tl.Phases = append(tl.Phases, Phase{Duration: num(a["duration"]), State: a["state"], MinDur: num(a["minDur"]), MaxDur: num(a["maxDur"]), Name: a["name"]})
				}
			case "junction":
				j := &Junction{ID: a["id"], Type: a["type"], X: num(a["x"]), Y: num(a["y"]), IncLanes: strings.Fields(a["incLanes"]), Shape: shape(a["shape"])}
				n.Junctions[j.ID] = j
			case "connection":
				c := Connection{From: a["from"], To: a["to"], Via: a["via"], TL: a["tl"], Dir: a["dir"], State: a["state"], LinkIndex: -1}
				c.FromLane, _ = strconv.Atoi(a["fromLane"])
				c.ToLane, _ = strconv.Atoi(a["toLane"])
				if v, ok := a["linkIndex"]; ok {
					c.LinkIndex, _ = strconv.Atoi(v)
				}
				n.Connections = append(n.Connections, c)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "edge":
				edge = nil
			case "tlLogic":
				if tl != nil {
					if _, dup := n.TLLogics[tl.ID]; !dup {
						n.TLOrder = append(n.TLOrder, tl.ID)
					}
					n.TLLogics[tl.ID] = tl
					tl = nil
				}
			}
		}
	}
	if !sawRoot {
		return nil, errors.New("not a SUMO network file (missing <net> root)")
	}
	if !sawLoc {
		return nil, errors.New("network has no <location> element")
	}
	p, err := geo.ParseProjection(projParam, netOffset)
	if err != nil {
		return nil, err
	}
	n.Projection = p
	sort.Strings(n.TLOrder)
	return n, nil
}

func attrs(list []xml.Attr) map[string]string {
	m := make(map[string]string, len(list))
	for _, a := range list {
		m[a.Name.Local] = a.Value
	}
	return m
}

func num(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func boundary(s string) [4]float64 {
	var b [4]float64
	for i, p := range strings.Split(s, ",") {
		if i < 4 {
			b[i] = num(p)
		}
	}
	return b
}

func shape(s string) []Point {
	if s == "" {
		return nil
	}
	fields := strings.Fields(s)
	out := make([]Point, 0, len(fields))
	for _, f := range fields {
		xy := strings.Split(f, ",")
		if len(xy) < 2 {
			continue
		}
		out = append(out, Point{num(xy[0]), num(xy[1])})
	}
	return out
}

// LonLat converts a network point to WGS84.
func (n *Network) LonLat(p Point) geo.LonLat { return n.Projection.ToLonLat(p.X, p.Y) }

// BBox returns the WGS84 bounding box of the converted network boundary.
func (n *Network) BBox() geo.BBox {
	b := n.ConvBoundary
	corners := []geo.LonLat{
		n.LonLat(Point{b[0], b[1]}), n.LonLat(Point{b[2], b[1]}),
		n.LonLat(Point{b[2], b[3]}), n.LonLat(Point{b[0], b[3]}),
	}
	return geo.BoundsOf(corners)
}

// NormalEdges returns normal (non-internal) edges in file order.
func (n *Network) NormalEdges() []*Edge {
	out := make([]*Edge, 0, len(n.EdgeOrder))
	for _, id := range n.EdgeOrder {
		if e := n.Edges[id]; e.Normal() {
			out = append(out, e)
		}
	}
	return out
}

// TLLinks returns the connections controlled by traffic light id, indexed by link index.
func (n *Network) TLLinks(id string) map[int]Connection {
	out := map[int]Connection{}
	for _, c := range n.Connections {
		if c.TL == id && c.LinkIndex >= 0 {
			if prev, ok := out[c.LinkIndex]; !ok || prev.From == "" {
				out[c.LinkIndex] = c
			}
		}
	}
	return out
}

// LaneID returns the SUMO lane ID of an edge lane index.
func LaneID(edge string, index int) string { return edge + "_" + strconv.Itoa(index) }

// TLJunctions returns the junctions controlled by traffic light id.
func (n *Network) TLJunctions(id string) []*Junction {
	seen := map[string]bool{}
	var out []*Junction
	for _, c := range n.Connections {
		if c.TL != id {
			continue
		}
		if e := n.Edges[c.From]; e != nil && !seen[e.To] {
			if j := n.Junctions[e.To]; j != nil {
				seen[e.To] = true
				out = append(out, j)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// LaneEnd returns the end point of a lane and its heading in compass degrees.
func (n *Network) LaneEnd(laneID string) (geo.LonLat, float64, bool) {
	l := n.Lanes[laneID]
	if l == nil || len(l.Shape) < 2 {
		return geo.LonLat{}, 0, false
	}
	a, b := l.Shape[len(l.Shape)-2], l.Shape[len(l.Shape)-1]
	return n.LonLat(b), compass(a, b), true
}

// PositionOnLane returns the WGS84 position at distance pos (metres) along a lane.
func (n *Network) PositionOnLane(laneID string, pos float64) (geo.LonLat, bool) {
	l := n.Lanes[laneID]
	if l == nil || len(l.Shape) < 2 {
		return geo.LonLat{}, false
	}
	// SUMO lane lengths can differ slightly from the shape length; scale.
	total := 0.0
	for i := 1; i < len(l.Shape); i++ {
		total += dist(l.Shape[i-1], l.Shape[i])
	}
	if total == 0 {
		return n.LonLat(l.Shape[0]), true
	}
	target := pos / math.Max(l.Length, 0.01) * total
	acc := 0.0
	for i := 1; i < len(l.Shape); i++ {
		d := dist(l.Shape[i-1], l.Shape[i])
		if acc+d >= target {
			f := (target - acc) / math.Max(d, 1e-9)
			p := Point{l.Shape[i-1].X + f*(l.Shape[i].X-l.Shape[i-1].X), l.Shape[i-1].Y + f*(l.Shape[i].Y-l.Shape[i-1].Y)}
			return n.LonLat(p), true
		}
		acc += d
	}
	return n.LonLat(l.Shape[len(l.Shape)-1]), true
}

func dist(a, b Point) float64 { return math.Hypot(b.X-a.X, b.Y-a.Y) }

// compass converts a network-coordinate direction to a compass bearing.
func compass(a, b Point) float64 {
	return math.Mod(90-math.Atan2(b.Y-a.Y, b.X-a.X)*180/math.Pi+360, 360)
}
