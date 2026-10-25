// Package odm builds and edits origin-destination demand (DEM-03, DEM-08):
// zones from land use and building density, productions and attractions by
// time of day, a doubly constrained gravity model, and conversion to trips.
package odm

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"sort"
	"strconv"
	"strings"

	"traffic-studio/internal/files"
	"traffic-studio/internal/geo"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/sumonet"
)

// Zone is an internal grid cell or an external boundary road.
type Zone struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	External  bool               `json:"external"`
	Lon       float64            `json:"lon"`
	Lat       float64            `json:"lat"`
	Ring      [][2]float64       `json:"ring,omitempty"`    // cell outline (lon, lat)
	Edges     []string           `json:"edges"`             // where trips start and end
	Weights   []float64          `json:"weights"`           // per edge
	Prod      float64            `json:"production"`        // trips per hour leaving
	Attr      float64            `json:"attraction"`        // trips per hour arriving
	Landuse   map[string]float64 `json:"landuse,omitempty"` // m² by kind
	Buildings float64            `json:"buildings_m2,omitempty"`
}

// Matrix is a zone-to-zone demand per 15-minute period.
type Matrix struct {
	Zones   []Zone        `json:"zones"`
	BeginS  int           `json:"begin_s"`
	PeriodS int           `json:"period_s"`
	Trips   [][][]float64 `json:"trips"`  // [period][from][to], vehicles per period
	Method  string        `json:"method"` // gravity or edited
	BetaMin float64       `json:"beta_per_min"`
	Note    string        `json:"note,omitempty"`
}

// Options control zone building and distribution.
type Options struct {
	CellM        float64 // zone cell size, default 400 m
	BetaPerMin   float64 // gravity deterrence per minute, default 0.08
	BeginS       int
	EndS         int
	MeasureS     int     // picks the peak direction
	TotalPerHour float64 // internal trips per hour; 0 = from lane-km
	ThroughFrac  float64
	TargetVC     float64
	Profile      []float64
	Scale        float64
}

const periodS = 900

// Build creates zones from land use and buildings and distributes trips
// with a doubly constrained gravity model.
func Build(net *sumonet.Network, landuse []osm.Landuse, attractors []osm.Attractor, buildings []osm.Building, o Options) (*Matrix, error) {
	if o.CellM <= 0 {
		o.CellM = 400
	}
	if o.BetaPerMin <= 0 {
		o.BetaPerMin = 0.08
	}
	if o.Scale <= 0 {
		o.Scale = 1
	}
	if o.TargetVC <= 0 {
		o.TargetVC = 0.7
	}
	if o.EndS <= o.BeginS {
		return nil, errors.New("demand window is empty")
	}
	b := net.BBox()
	lat0 := (b.South + b.North) / 2
	kx, ky := 111320*math.Cos(lat0*math.Pi/180), 110574.0
	nx := int(math.Ceil((b.East-b.West)*kx/o.CellM)) + 1
	ny := int(math.Ceil((b.North-b.South)*ky/o.CellM)) + 1
	cellOf := func(p geo.LonLat) int {
		x := int((p.Lon - b.West) * kx / o.CellM)
		y := int((p.Lat - b.South) * ky / o.CellM)
		if x < 0 || y < 0 || x >= nx || y >= ny {
			return -1
		}
		return y*nx + x
	}
	type cell struct {
		edges   []string
		weights []float64
		land    map[string]float64
		resB    float64
		otherB  float64
		attr    float64
	}
	cells := map[int]*cell{}
	get := func(i int) *cell {
		c := cells[i]
		if c == nil {
			c = &cell{land: map[string]float64{}}
			cells[i] = c
		}
		return c
	}
	// Boundary roads become external zones; other passenger roads belong
	// to the cell that holds their middle.
	in, out := map[string]int{}, map[string]int{}
	for _, e := range net.NormalEdges() {
		in[e.To]++
		out[e.From]++
	}
	type ext struct {
		edge  *sumonet.Edge
		entry bool
		cap   float64
	}
	var exts []ext
	laneKM := 0.0
	for _, e := range net.NormalEdges() {
		if len(e.Lanes) == 0 || !e.Lanes[0].AllowsPassenger() {
			continue
		}
		lanes := float64(len(e.Lanes))
		switch {
		case in[e.From] == 0:
			exts = append(exts, ext{e, true, lanes * 900})
			continue
		case out[e.To] == 0:
			exts = append(exts, ext{e, false, lanes * 900})
			continue
		}
		sh := e.CenterShape()
		if len(sh) == 0 || e.Length() < 20 {
			continue
		}
		mid := net.LonLat(sh[len(sh)/2])
		if i := cellOf(mid); i >= 0 {
			c := get(i)
			c.edges = append(c.edges, e.ID)
			c.weights = append(c.weights, lanes*math.Min(e.Length(), 300))
			laneKM += e.Length() * lanes / 1000
		}
	}
	// Land use: sample each polygon on a 40 m grid.
	const sample = 40.0
	for _, lu := range landuse {
		dx, dy := sample/kx, sample/ky
		for lat := lu.BBox.South + dy/2; lat < lu.BBox.North; lat += dy {
			for lon := lu.BBox.West + dx/2; lon < lu.BBox.East; lon += dx {
				p := geo.LonLat{Lon: lon, Lat: lat}
				if !inRing(lu.Ring, p) {
					continue
				}
				if i := cellOf(p); i >= 0 {
					get(i).land[lu.Kind] += sample * sample
				}
			}
		}
	}
	for _, bd := range buildings {
		if i := cellOf(bd.At); i >= 0 {
			if bd.Residential {
				get(i).resB += bd.AreaM2
			} else {
				get(i).otherB += bd.AreaM2
			}
		}
	}
	for _, a := range attractors {
		if i := cellOf(a.At); i >= 0 {
			get(i).attr++
		}
	}
	// Productions and attractions: homes produce in the morning and attract
	// in the evening; workplaces, shops and schools the reverse.
	am := demandPeriod(o.MeasureS)
	var zones []Zone
	ids := make([]int, 0, len(cells))
	for i, c := range cells {
		if len(c.edges) > 0 {
			ids = append(ids, i)
		}
	}
	sort.Ints(ids)
	var sumHome, sumWork float64
	homes, works := map[int]float64{}, map[int]float64{}
	for _, i := range ids {
		c := cells[i]
		home := c.land["residential"] + 2*c.resB + 2000 // every cell with roads has some homes
		work := c.land["commercial"] + c.land["retail"]*1.5 + c.land["industrial"]*0.6 + c.land["education"] + c.land["health"] +
			1.5*c.otherB + 20000*c.attr + 1000
		homes[i], works[i] = home, work
		sumHome += home
		sumWork += work
	}
	total := o.TotalPerHour
	if total <= 0 {
		total = laneKM * 30
	}
	total *= o.Scale
	internal := total * (1 - o.ThroughFrac)
	for _, i := range ids {
		c := cells[i]
		x, y := i%nx, i/nx
		w := b.West + float64(x)*o.CellM/kx
		s := b.South + float64(y)*o.CellM/ky
		e2, n2 := w+o.CellM/kx, s+o.CellM/ky
		z := Zone{ID: fmt.Sprintf("Z%d_%d", x, y), Name: fmt.Sprintf("Cell %d,%d", x, y), Lon: round6((w + e2) / 2), Lat: round6((s + n2) / 2),
			Ring:  [][2]float64{{round6(w), round6(s)}, {round6(e2), round6(s)}, {round6(e2), round6(n2)}, {round6(w), round6(n2)}, {round6(w), round6(s)}},
			Edges: c.edges, Weights: c.weights, Landuse: c.land, Buildings: math.Round(c.resB + c.otherB)}
		hp, wp := homes[i]/sumHome*internal, works[i]/sumWork*internal
		switch am {
		case "am":
			z.Prod, z.Attr = 0.8*hp+0.2*wp, 0.2*hp+0.8*wp
		case "pm":
			z.Prod, z.Attr = 0.2*hp+0.8*wp, 0.8*hp+0.2*wp
		default:
			z.Prod, z.Attr = 0.5*(hp+wp), 0.5*(hp+wp)
		}
		zones = append(zones, z)
	}
	// External zones: through and inbound/outbound traffic.
	extTotal := 0.0
	for _, x := range exts {
		if x.entry {
			extTotal += x.cap * o.TargetVC
		}
	}
	for k, x := range exts {
		z := Zone{ID: fmt.Sprintf("X%d", k), Name: nameOr(x.edge), External: true, Edges: []string{x.edge.ID}, Weights: []float64{1}}
		sh := x.edge.CenterShape()
		if len(sh) > 0 {
			ll := net.LonLat(sh[len(sh)/2])
			z.Lon, z.Lat = round6(ll.Lon), round6(ll.Lat)
		}
		if x.entry {
			z.Prod = x.cap * o.TargetVC * o.Scale * math.Min(1, total/math.Max(extTotal, 1))
		} else {
			z.Attr = x.cap * o.TargetVC * o.Scale * math.Min(1, total/math.Max(extTotal, 1))
		}
		zones = append(zones, z)
	}
	if len(zones) < 2 {
		return nil, errors.New("the network is too small to form zones")
	}
	hour := gravity(zones, o.BetaPerMin)
	m := &Matrix{Zones: zones, BeginS: o.BeginS, PeriodS: periodS, Method: "gravity", BetaMin: o.BetaPerMin,
		Note: fmt.Sprintf("%s peak; %d internal zones of %.0f m, %d external", am, len(ids), o.CellM, len(exts))}
	for t := o.BeginS; t < o.EndS; t += periodS {
		k := len(m.Trips)
		f := 1.0
		if len(o.Profile) > 0 {
			f = o.Profile[min(k, len(o.Profile)-1)]
		}
		part := float64(min(periodS, o.EndS-t)) / 3600 * f
		p := make([][]float64, len(zones))
		for i := range zones {
			p[i] = make([]float64, len(zones))
			for j := range zones {
				p[i][j] = math.Round(hour[i][j]*part*100) / 100
			}
		}
		m.Trips = append(m.Trips, p)
	}
	return m, nil
}

func nameOr(e *sumonet.Edge) string {
	if e.Name != "" {
		return e.Name
	}
	return "Boundary " + e.ID
}

func demandPeriod(measureS int) string {
	h := float64(measureS%86400) / 3600
	switch {
	case h < 11:
		return "am"
	case h < 14.5:
		return "midday"
	}
	return "pm"
}

// gravity distributes productions to attractions with exp(-beta·minutes)
// deterrence, balanced in both directions (Furness).
func gravity(zones []Zone, beta float64) [][]float64 {
	n := len(zones)
	var sp, sa float64
	for _, z := range zones {
		sp += z.Prod
		sa += z.Attr
	}
	f := make([][]float64, n)
	for i := range zones {
		f[i] = make([]float64, n)
		for j := range zones {
			if i == j || (zones[i].External && zones[j].External && zones[i].Edges[0] == zones[j].Edges[0]) {
				continue
			}
			km := geo.Distance(geo.LonLat{Lon: zones[i].Lon, Lat: zones[i].Lat}, geo.LonLat{Lon: zones[j].Lon, Lat: zones[j].Lat}) / 1000 * 1.3
			minutes := km / 30 * 60
			f[i][j] = math.Exp(-beta * minutes)
		}
	}
	a := make([]float64, n)
	for j := range a {
		a[j] = zones[j].Attr * sp / math.Max(sa, 1e-9)
	}
	bi, bj := make([]float64, n), make([]float64, n)
	for j := range bj {
		bj[j] = 1
	}
	for it := 0; it < 30; it++ {
		for i := range zones {
			s := 0.0
			for j := range zones {
				s += bj[j] * a[j] * f[i][j]
			}
			if s > 0 {
				bi[i] = 1 / s
			}
		}
		for j := range zones {
			s := 0.0
			for i := range zones {
				s += bi[i] * zones[i].Prod * f[i][j]
			}
			if s > 0 {
				bj[j] = 1 / s
			}
		}
	}
	t := make([][]float64, n)
	for i := range zones {
		t[i] = make([]float64, n)
		for j := range zones {
			t[i][j] = bi[i] * zones[i].Prod * bj[j] * a[j] * f[i][j]
		}
	}
	return t
}

// Totals returns per-zone origin and destination totals over all periods.
func (m *Matrix) Totals() (orig, dest []float64, all float64) {
	orig, dest = make([]float64, len(m.Zones)), make([]float64, len(m.Zones))
	for _, p := range m.Trips {
		for i := range p {
			for j, v := range p[i] {
				orig[i] += v
				dest[j] += v
				all += v
			}
		}
	}
	return
}

// WriteTrips samples trips from the matrix: integer parts plus a seeded
// random remainder, uniform departures within each period, origins and
// destinations among the zones' roads by weight, types by mix.
func (m *Matrix) WriteTrips(path string, mix []model.VehicleShare, seed int64) (int, error) {
	rng := rand.New(rand.NewPCG(uint64(seed), uint64(seed)^0x51ed270b))
	pick := func(w []float64) int {
		t := 0.0
		for _, x := range w {
			t += x
		}
		r := rng.Float64() * t
		for i, x := range w {
			if r -= x; r <= 0 {
				return i
			}
		}
		return len(w) - 1
	}
	mw := make([]float64, len(mix))
	for i, s := range mix {
		mw[i] = s.Share
	}
	type trip struct {
		t        float64
		from, to string
		typ      string
	}
	var trips []trip
	for k, p := range m.Trips {
		start := float64(m.BeginS + k*m.PeriodS)
		for i := range p {
			for j, v := range p[i] {
				n := int(v)
				if rng.Float64() < v-float64(n) {
					n++
				}
				zi, zj := &m.Zones[i], &m.Zones[j]
				if len(zi.Edges) == 0 || len(zj.Edges) == 0 {
					continue
				}
				for c := 0; c < n; c++ {
					from := zi.Edges[pick(zi.Weights)]
					to := zj.Edges[pick(zj.Weights)]
					if from == to {
						continue
					}
					typ := "passenger"
					if len(mix) > 0 {
						typ = mix[pick(mw)].Type
					}
					trips = append(trips, trip{start + rng.Float64()*float64(m.PeriodS), from, to, typ})
				}
			}
		}
	}
	sort.Slice(trips, func(a, b int) bool { return trips[a].t < trips[b].t })
	var buf bytes.Buffer
	buf.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- Generated by traffic-studio from an OD matrix -->\n<routes>\n")
	for i, t := range trips {
		fmt.Fprintf(&buf, `    <trip id="od%d" type="%s" depart="%.2f" from="%s" to="%s" departLane="best" departSpeed="max"/>`+"\n", i, esc(t.typ), t.t, esc(t.from), esc(t.to))
	}
	buf.WriteString("</routes>\n")
	return len(trips), os.WriteFile(path, buf.Bytes(), 0o644)
}

func esc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// WriteCSV exports the matrix: period start, origin, destination, trips.
func (m *Matrix) WriteCSV(w io.Writer) error {
	cw := csv.NewWriter(w)
	cw.Write([]string{"period_start", "origin", "destination", "trips"})
	for k, p := range m.Trips {
		t := m.BeginS + k*m.PeriodS
		ts := fmt.Sprintf("%02d:%02d", t/3600%24, t%3600/60)
		for i := range p {
			for j, v := range p[i] {
				if v > 0 {
					cw.Write([]string{ts, m.Zones[i].ID, m.Zones[j].ID, strconv.FormatFloat(v, 'f', -1, 64)})
				}
			}
		}
	}
	cw.Flush()
	return cw.Error()
}

// ReadCSV replaces matrix cells from a CSV with the same columns. Rows for
// unknown zones or periods are reported. Cells not in the file keep their
// values unless replaceAll is set.
func (m *Matrix) ReadCSV(r io.Reader, replaceAll bool) (int, []string, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	rows, err := cr.ReadAll()
	if err != nil {
		return 0, nil, err
	}
	idx := map[string]int{}
	for i, z := range m.Zones {
		idx[z.ID] = i
	}
	if replaceAll {
		for _, p := range m.Trips {
			for i := range p {
				for j := range p[i] {
					p[i][j] = 0
				}
			}
		}
	}
	var problems []string
	n := 0
	for li, row := range rows {
		if li == 0 && len(row) > 0 && strings.EqualFold(strings.TrimSpace(row[0]), "period_start") {
			continue
		}
		if len(row) < 4 {
			problems = append(problems, fmt.Sprintf("line %d: needs period_start, origin, destination, trips", li+1))
			continue
		}
		t, err := parseClock(row[0])
		k := (t - m.BeginS) / m.PeriodS
		if err != nil || t < m.BeginS || k >= len(m.Trips) {
			problems = append(problems, fmt.Sprintf("line %d: period %q is outside the window", li+1, row[0]))
			continue
		}
		i, ok1 := idx[strings.TrimSpace(row[1])]
		j, ok2 := idx[strings.TrimSpace(row[2])]
		v, err2 := strconv.ParseFloat(strings.TrimSpace(row[3]), 64)
		if !ok1 || !ok2 || err2 != nil || v < 0 {
			problems = append(problems, fmt.Sprintf("line %d: unknown zone or invalid count", li+1))
			continue
		}
		m.Trips[k][i][j] = v
		n++
	}
	m.Method = "edited"
	return n, problems, nil
}

func parseClock(s string) (int, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) < 2 {
		return 0, errors.New("time must be HH:MM")
	}
	h, err1 := strconv.Atoi(parts[0])
	mi, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0, errors.New("time must be HH:MM")
	}
	return h*3600 + mi*60, nil
}

func inRing(ring []geo.LonLat, p geo.LonLat) bool {
	in := false
	for i, j := 0, len(ring)-1; i < len(ring); j, i = i, i+1 {
		a, b := ring[i], ring[j]
		if (a.Lat > p.Lat) != (b.Lat > p.Lat) && p.Lon < (b.Lon-a.Lon)*(p.Lat-a.Lat)/(b.Lat-a.Lat)+a.Lon {
			in = !in
		}
	}
	return in
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// Save writes the matrix as gzip-compressed JSON.
func (m *Matrix) Save(path string) error { return files.WriteJSONGz(path, m) }

// Load reads a saved matrix.
func Load(path string) (*Matrix, error) {
	var m Matrix
	if err := files.ReadJSONGz(path, &m); err != nil {
		return nil, err
	}
	return &m, nil
}
