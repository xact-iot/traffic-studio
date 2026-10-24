package demand

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
)

// Saturation flow per lane used for the capacity check (veh/h of green).
const saturationFlow = 1800.0

// LaneGreenShares returns, for every signalized approach lane, the share of
// the cycle during which at least one of its links is green under each
// intersection's first plan and the scenario's timing defaults.
func LaneGreenShares(inters []model.Intersection, t model.TimingDefaults) map[string]float64 {
	out := map[string]float64{}
	for _, in := range inters {
		if !in.Controllable || len(in.Plans) == 0 {
			continue
		}
		p := in.Plans[0]
		cycle := 0.0
		for _, ps := range p.Stages {
			cycle += ps.GreenS + t.AmberS + t.AllRedMinS
		}
		if cycle <= 0 {
			continue
		}
		stageGreen := map[string]float64{}
		for _, ps := range p.Stages {
			stageGreen[ps.Stage] += ps.GreenS
		}
		laneGreen := map[string]float64{}
		for _, st := range in.Stages {
			lanesInStage := map[string]bool{}
			for _, l := range in.Links {
				if l.Index < len(st.GreenState) && st.GreenState[l.Index] != 'r' {
					lanesInStage[l.FromLane] = true
				}
			}
			for lane := range lanesInStage {
				laneGreen[lane] += stageGreen[st.ID]
			}
		}
		for lane, g := range laneGreen {
			if share := g / cycle; share > out[lane] {
				out[lane] = share
			}
		}
	}
	return out
}

// CapacityResult reports the capacity check (DEM-01).
type CapacityResult struct {
	Before       int     `json:"vehicles_before"`
	After        int     `json:"vehicles_after"`
	Factor       float64 `json:"factor"`
	DoSBefore    float64 `json:"p95_dos_before"`
	LanesChecked int     `json:"lanes_checked"`
}

// EstimateCapacity estimates the share of a routed demand at which the
// 95th-percentile signalized approach lane runs at the target degree of
// saturation. Lane flow is the routed flow on its edge shared equally between
// passenger lanes, divided by saturation flow times the lane's green share.
// It ignores unsignalized junctions and lane changing, so it is only the
// starting point for the SUMO load-test search in Calibrate.
func EstimateCapacity(routesPath string, net *sumonet.Network, shares map[string]float64, target float64, beginS, endS int) (CapacityResult, error) {
	var res CapacityResult
	hours := float64(endS-beginS) / 3600
	if hours <= 0 {
		return res, fmt.Errorf("empty demand window")
	}
	counts := map[string]int{}
	err := scanVehicles(routesPath, func(_ string, edges []string) {
		res.Before++
		seen := map[string]bool{}
		for _, e := range edges {
			if !seen[e] {
				seen[e] = true
				counts[e]++
			}
		}
	})
	if err != nil {
		return res, err
	}
	var dos []float64
	for lane, share := range shares {
		if share < 0.05 {
			continue
		}
		l := net.Lanes[lane]
		if l == nil {
			continue
		}
		e := net.Edges[l.Edge]
		n := 0
		for _, x := range e.Lanes {
			if x.AllowsPassenger() {
				n++
			}
		}
		if n == 0 {
			continue
		}
		flow := float64(counts[e.ID]) / hours / float64(n)
		dos = append(dos, flow/(saturationFlow*share))
	}
	res.LanesChecked = len(dos)
	res.Factor = 1
	res.After = res.Before
	if len(dos) == 0 {
		return res, nil
	}
	sort.Float64s(dos)
	p95 := dos[int(float64(len(dos)-1)*0.95)]
	res.DoSBefore = p95
	if p95 <= target || p95 == 0 {
		return res, nil
	}
	res.Factor = target / p95
	res.After = int(float64(res.Before) * res.Factor)
	return res, nil
}

// scanVehicles reads duarouter output line by line, calling fn with each
// vehicle's ID and route edges. duarouter writes one element per line.
func scanVehicles(path string, fn func(id string, edges []string)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	id := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "<vehicle "):
			id = attrValue(line, "id")
		case strings.HasPrefix(line, "<route ") && id != "":
			fn(id, strings.Fields(attrValue(line, "edges")))
			id = ""
		}
	}
	return sc.Err()
}

// filterVehiclesByID rewrites a route file keeping vehicles for which
// keep(id) is true, and returns the number kept.
func filterVehiclesByID(path string, keep func(id string) bool) (int, error) {
	in, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	tmp := path + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	w := bufio.NewWriterSize(out, 1<<20)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	skipping, kept := false, 0
	for sc.Scan() {
		raw := sc.Text()
		line := strings.TrimSpace(raw)
		if skipping {
			if strings.HasPrefix(line, "</vehicle>") {
				skipping = false
			}
			continue
		}
		if strings.HasPrefix(line, "<vehicle ") {
			if !keep(attrValue(line, "id")) {
				skipping = !strings.HasSuffix(line, "/>")
				continue
			}
			kept++
		}
		w.WriteString(raw)
		w.WriteByte('\n')
	}
	if err := sc.Err(); err != nil {
		out.Close()
		os.Remove(tmp)
		return 0, err
	}
	if err := w.Flush(); err != nil {
		out.Close()
		os.Remove(tmp)
		return 0, err
	}
	if err := out.Close(); err != nil {
		return 0, err
	}
	return kept, os.Rename(tmp, path)
}

func attrValue(line, name string) string {
	key := " " + name + `="`
	i := strings.Index(line, key)
	if i < 0 {
		return ""
	}
	rest := line[i+len(key):]
	j := strings.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	v := rest[:j]
	if strings.ContainsRune(v, '&') {
		r := strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#34;", `"`, "&apos;", "'")
		v = r.Replace(v)
	}
	return v
}

// ParseFloatAttr reads a numeric attribute from a line.
func ParseFloatAttr(line, name string) (float64, bool) {
	v, err := strconv.ParseFloat(attrValue(line, name), 64)
	return v, err == nil
}
