// Package calib fits demand to observed counts (DEM-13..15): it parses
// count files, weights routed vehicles by iterative proportional fitting
// so that modelled counts match observed ones (a native route-sampling
// method), and reports the GEH statistic.
package calib

import (
	"bufio"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"sort"
	"strconv"
	"strings"

	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
)

// GEH compares hourly flows m (model) and c (count).
func GEH(m, c float64) float64 {
	if m+c == 0 {
		return 0
	}
	return math.Sqrt(2 * (m - c) * (m - c) / (m + c))
}

// ParseCounts reads CSV rows: kind, site, start (HH:MM), minutes, count.
// A header row is skipped.
func ParseCounts(r io.Reader) ([]model.Count, []string, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	rows, err := cr.ReadAll()
	if err != nil {
		return nil, nil, err
	}
	var out []model.Count
	var problems []string
	for i, row := range rows {
		if i == 0 && len(row) > 0 && strings.EqualFold(strings.TrimSpace(row[0]), "kind") {
			continue
		}
		if len(row) < 5 {
			problems = append(problems, fmt.Sprintf("line %d: needs kind, site, start, minutes, count", i+1))
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(row[0]))
		if kind != "detector" && kind != "edge" && kind != "turn" {
			problems = append(problems, fmt.Sprintf("line %d: kind must be detector, edge or turn", i+1))
			continue
		}
		hm := strings.Split(strings.TrimSpace(row[2]), ":")
		h, e1 := strconv.Atoi(hm[0])
		mi := 0
		var e2 error
		if len(hm) > 1 {
			mi, e2 = strconv.Atoi(hm[1])
		}
		mins, e3 := strconv.Atoi(strings.TrimSpace(row[3]))
		n, e4 := strconv.ParseFloat(strings.TrimSpace(row[4]), 64)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || mins <= 0 || mins > 1440 || n < 0 {
			problems = append(problems, fmt.Sprintf("line %d: invalid start, minutes or count", i+1))
			continue
		}
		out = append(out, model.Count{Kind: kind, Site: strings.TrimSpace(row[1]), StartS: h*3600 + mi*60, DurationS: mins * 60, Count: n})
	}
	return out, problems, nil
}

// Vehicle is a routed vehicle from a routes file.
type Vehicle struct {
	ID     string
	Depart float64
	Attrs  []xml.Attr
	Edges  []string
}

// ReadRoutes reads vehicles with embedded routes (duarouter output).
func ReadRoutes(path string) ([]Vehicle, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := xml.NewDecoder(bufio.NewReaderSize(f, 1<<20))
	var out []Vehicle
	var cur *Vehicle
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "vehicle":
				v := Vehicle{Attrs: append([]xml.Attr(nil), t.Attr...)}
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "id":
						v.ID = a.Value
					case "depart":
						v.Depart, _ = strconv.ParseFloat(a.Value, 64)
					}
				}
				cur = &v
			case "route":
				if cur != nil {
					for _, a := range t.Attr {
						if a.Name.Local == "edges" {
							cur.Edges = strings.Fields(a.Value)
						}
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "vehicle" && cur != nil {
				out = append(out, *cur)
				cur = nil
			}
		}
	}
}

// Site maps a count to what a vehicle must pass.
type siteKey struct{ from, to string }

func siteOf(c model.Count, detLane map[string]string, net *sumonet.Network) (siteKey, error) {
	switch c.Kind {
	case "edge":
		if net.Edges[c.Site] == nil {
			return siteKey{}, fmt.Errorf("unknown edge %s", c.Site)
		}
		return siteKey{from: c.Site}, nil
	case "detector":
		lane, ok := detLane[c.Site]
		if !ok || net.Lanes[lane] == nil {
			return siteKey{}, fmt.Errorf("unknown detector %s", c.Site)
		}
		return siteKey{from: net.Lanes[lane].Edge}, nil
	case "turn":
		parts := strings.Split(c.Site, ">")
		if len(parts) != 2 || net.Edges[parts[0]] == nil || net.Edges[parts[1]] == nil {
			return siteKey{}, fmt.Errorf("turn %s must be from_edge>to_edge", c.Site)
		}
		return siteKey{from: parts[0], to: parts[1]}, nil
	}
	return siteKey{}, fmt.Errorf("unknown kind %s", c.Kind)
}

// Fit is the outcome of route sampling.
type Fit struct {
	Rows            []Row    `json:"rows"`
	UnderFiveBefore float64  `json:"geh_under5_before_pct"`
	UnderFiveAfter  float64  `json:"geh_under5_after_pct"`
	VehiclesIn      int      `json:"vehicles_in"`
	VehiclesOut     int      `json:"vehicles_out"`
	Problems        []string `json:"problems,omitempty"`
}

// Row compares one count with the model.
type Row struct {
	Kind      string  `json:"kind"`
	Site      string  `json:"site"`
	StartS    int     `json:"start_s"`
	DurationS int     `json:"duration_s"`
	Observed  float64 `json:"observed"`
	Before    float64 `json:"model_before"`
	After     float64 `json:"model_after"`
	GEH       float64 `json:"geh"`
}

// Sample weights vehicles so modelled counts match observed counts and
// writes a new routes file with each vehicle repeated by its weight
// (repeats get a new ID and a departure jittered within ±60 s).
func Sample(net *sumonet.Network, vehicles []Vehicle, counts []model.Count, detLane map[string]string, outPath string, seed int64) (*Fit, error) {
	fit := &Fit{VehiclesIn: len(vehicles)}
	// Free-flow arrival times at each edge of each route.
	speed := func(id string) float64 {
		if e := net.Edges[id]; e != nil {
			return math.Max(e.Speed(), 1)
		}
		return 10
	}
	type pass struct {
		count int
	}
	members := make([][]int, len(counts)) // vehicles in each count
	sites := make([]siteKey, len(counts))
	valid := make([]bool, len(counts))
	for ci, c := range counts {
		k, err := siteOf(c, detLane, net)
		if err != nil {
			fit.Problems = append(fit.Problems, err.Error())
			continue
		}
		sites[ci], valid[ci] = k, true
	}
	bySite := map[string][]int{}
	for ci, k := range sites {
		if valid[ci] {
			bySite[k.from] = append(bySite[k.from], ci)
		}
	}
	for vi, v := range vehicles {
		t := v.Depart
		for ei, e := range v.Edges {
			for _, ci := range bySite[e] {
				c := counts[ci]
				k := sites[ci]
				if k.to != "" && (ei+1 >= len(v.Edges) || v.Edges[ei+1] != k.to) {
					continue
				}
				if t >= float64(c.StartS) && t < float64(c.StartS+c.DurationS) {
					members[ci] = append(members[ci], vi)
				}
			}
			if ed := net.Edges[e]; ed != nil {
				t += ed.Length() / speed(e) * 1.3
			}
		}
	}
	w := make([]float64, len(vehicles))
	for i := range w {
		w[i] = 1
	}
	modelled := func(ci int) float64 {
		s := 0.0
		for _, vi := range members[ci] {
			s += w[vi]
		}
		return s
	}
	before := make([]float64, len(counts))
	for ci := range counts {
		before[ci] = modelled(ci)
	}
	// Iterative proportional fitting over counts.
	for it := 0; it < 40; it++ {
		for ci, c := range counts {
			if !valid[ci] || len(members[ci]) == 0 {
				continue
			}
			m := modelled(ci)
			if m <= 0 {
				continue
			}
			f := math.Pow(c.Count/m, 0.8)
			for _, vi := range members[ci] {
				w[vi] = math.Max(0, math.Min(5, w[vi]*f))
			}
		}
	}
	// Integerise with a seeded remainder and write the routes.
	rng := rand.New(rand.NewPCG(uint64(seed), 0x9e37))
	type outV struct {
		v      Vehicle
		id     string
		depart float64
	}
	var out []outV
	final := make([]float64, len(vehicles))
	for vi, v := range vehicles {
		n := int(w[vi])
		if rng.Float64() < w[vi]-float64(n) {
			n++
		}
		final[vi] = float64(n)
		for k := 0; k < n; k++ {
			d := v.Depart
			id := v.ID
			if k > 0 {
				d = math.Max(0, d+(rng.Float64()*120-60))
				id = fmt.Sprintf("%s_c%d", v.ID, k)
			}
			out = append(out, outV{v, id, d})
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].depart < out[b].depart })
	f, err := os.Create(outPath)
	if err != nil {
		return nil, err
	}
	bw := bufio.NewWriter(f)
	bw.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- Calibrated to counts by traffic-studio route sampling -->\n<routes>\n")
	for _, o := range out {
		bw.WriteString(`    <vehicle`)
		for _, a := range o.v.Attrs {
			val := a.Value
			switch a.Name.Local {
			case "id":
				val = o.id
			case "depart":
				val = fmt.Sprintf("%.2f", o.depart)
			}
			fmt.Fprintf(bw, ` %s="%s"`, a.Name.Local, xmlEsc(val))
		}
		fmt.Fprintf(bw, ">\n        <route edges=\"%s\"/>\n    </vehicle>\n", xmlEsc(strings.Join(o.v.Edges, " ")))
	}
	bw.WriteString("</routes>\n")
	if err := bw.Flush(); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	fit.VehiclesOut = len(out)
	var u5b, u5a, n int
	for ci, c := range counts {
		if !valid[ci] {
			continue
		}
		after := 0.0
		for _, vi := range members[ci] {
			after += final[vi]
		}
		h := 3600 / float64(c.DurationS)
		row := Row{Kind: c.Kind, Site: c.Site, StartS: c.StartS, DurationS: c.DurationS, Observed: c.Count, Before: before[ci], After: after, GEH: round2(GEH(after*h, c.Count*h))}
		if GEH(before[ci]*h, c.Count*h) < 5 {
			u5b++
		}
		if row.GEH < 5 {
			u5a++
		}
		n++
		fit.Rows = append(fit.Rows, row)
	}
	if n > 0 {
		fit.UnderFiveBefore = round2(100 * float64(u5b) / float64(n))
		fit.UnderFiveAfter = round2(100 * float64(u5a) / float64(n))
	}
	return fit, nil
}

func xmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
