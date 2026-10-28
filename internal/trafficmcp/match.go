package trafficmcp

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"traffic-studio/internal/geo"
	"traffic-studio/internal/model"
)

// AgencyIntersection is one intersection in an agency's records.
type AgencyIntersection struct {
	AgencyID string   `json:"agency_id" jsonschema:"the agency's identifier for the intersection, for example a controller or site number; stored as the intersection's external reference (max 64 characters)"`
	Name     string   `json:"name" jsonschema:"the agency's intersection name, usually its streets, for example 'Adderley St / Hout St'; street order, 'St'/'Street' and case do not matter"`
	AltNames []string `json:"alt_names,omitempty" jsonschema:"other names the agency uses for the intersection, also tried when matching"`
	Lon      *float64 `json:"lon,omitempty" jsonschema:"WGS84 longitude, when the agency gives coordinates; used to break ties between equally good name matches and to flag matches far from the agency's position"`
	Lat      *float64 `json:"lat,omitempty" jsonschema:"WGS84 latitude, with lon"`
}

// Candidate is a Traffic Studio intersection considered for an agency row.
type Candidate struct {
	ID        string   `json:"id"`
	TLID      string   `json:"tl_id"`
	Name      string   `json:"name"`
	Score     float64  `json:"score"`
	DistanceM *float64 `json:"distance_m,omitempty"`
}

// Match is an agency row matched to an intersection.
type Match struct {
	Row          AgencyIntersection `json:"row"`
	Intersection Candidate          `json:"intersection"`
	Method       string             `json:"method"` // name, name+location, override
}

// Unresolved is an agency row that was not matched, with the reason and the
// best candidates.
type Unresolved struct {
	Row        AgencyIntersection `json:"row"`
	Reason     string             `json:"reason"`
	Candidates []Candidate        `json:"candidates,omitempty"`
}

// MatchReport is the outcome of matching agency rows to a network.
type MatchReport struct {
	Matched   []Match      `json:"matched"`
	Ambiguous []Unresolved `json:"ambiguous"`
	Unmatched []Unresolved `json:"unmatched"`
	// NotInAgencyData lists intersections no row matched.
	NotInAgencyData []Candidate `json:"not_in_agency_data"`
}

// MatchOptions tune matching.
type MatchOptions struct {
	// MinScore is the name score needed for a match (default 0.8).
	MinScore float64
	// MaxDistanceM: a name match farther than this from the agency's
	// coordinates is reported as ambiguous (default 150 m).
	MaxDistanceM float64
	// Overrides map agency IDs to intersections (ID, TL ID or name),
	// resolving ambiguous rows; "" skips the row.
	Overrides map[string]string
}

// MatchIntersections matches agency rows to intersections by name, using
// the agency's coordinates only to break ties and to reject distant name
// matches. Rows are never guessed: rows without a clear match are reported
// as ambiguous or unmatched with their best candidates.
func MatchIntersections(rows []AgencyIntersection, inters []IntersectionSummary, area model.Area, opt MatchOptions) MatchReport {
	if opt.MinScore <= 0 {
		opt.MinScore = 0.8
	}
	if opt.MaxDistanceM <= 0 {
		opt.MaxDistanceM = 150
	}
	rep := MatchReport{Matched: []Match{}, Ambiguous: []Unresolved{}, Unmatched: []Unresolved{}, NotInAgencyData: []Candidate{}}
	byRef := map[string]*IntersectionSummary{}
	for i := range inters {
		in := &inters[i]
		byRef[in.ID], byRef[in.TLID] = in, in
		if _, dup := byRef[strings.ToLower(in.Name)]; !dup {
			byRef[strings.ToLower(in.Name)] = in
		}
	}
	for _, row := range rows {
		cands := scoreRow(row, inters)
		if ref, ok := opt.Overrides[row.AgencyID]; ok {
			if ref == "" {
				continue
			}
			in := byRef[ref]
			if in == nil {
				in = byRef[strings.ToLower(ref)]
			}
			if in == nil {
				rep.Unmatched = append(rep.Unmatched, Unresolved{Row: row, Reason: fmt.Sprintf("the override names %q, which is not an intersection of this network", ref)})
				continue
			}
			rep.Matched = append(rep.Matched, Match{Row: row, Intersection: candidate(row, in, NameScore(row.Name, in.Name)), Method: "override"})
			continue
		}
		var good []Candidate
		for _, c := range cands {
			if c.Score >= opt.MinScore {
				good = append(good, c)
			}
		}
		top := cands
		if len(top) > 3 {
			top = top[:3]
		}
		switch {
		case len(good) == 0:
			reason := "no intersection has a matching name"
			if row.Lon != nil && row.Lat != nil && len(area.Ring) > 3 && !geo.InPolygon(geo.LonLat{Lon: *row.Lon, Lat: *row.Lat}, area.Ring) {
				reason = "outside the imported area, and no intersection has a matching name"
			}
			var sugg []Candidate
			for _, c := range top {
				if c.Score >= 0.4 || (c.DistanceM != nil && *c.DistanceM < opt.MaxDistanceM) {
					sugg = append(sugg, c)
				}
			}
			rep.Unmatched = append(rep.Unmatched, Unresolved{Row: row, Reason: reason, Candidates: sugg})
		case len(good) == 1 || good[0].Score-good[1].Score >= 0.05:
			c := good[0]
			if c.DistanceM != nil && *c.DistanceM > opt.MaxDistanceM {
				rep.Ambiguous = append(rep.Ambiguous, Unresolved{Row: row, Candidates: top,
					Reason: fmt.Sprintf("the name matches %s, but it is %.0f m from the agency's coordinates", c.Name, *c.DistanceM)})
				continue
			}
			rep.Matched = append(rep.Matched, Match{Row: row, Intersection: c, Method: "name"})
		default:
			// Equally good names: the agency's position decides when one
			// candidate is clearly nearest.
			tied := []Candidate{}
			for _, c := range good {
				if good[0].Score-c.Score < 0.05 {
					tied = append(tied, c)
				}
			}
			if row.Lon != nil && row.Lat != nil {
				sort.SliceStable(tied, func(i, j int) bool { return *tied[i].DistanceM < *tied[j].DistanceM })
				d0, d1 := *tied[0].DistanceM, *tied[1].DistanceM
				if d0 <= opt.MaxDistanceM && d1 >= 2*d0+20 {
					rep.Matched = append(rep.Matched, Match{Row: row, Intersection: tied[0], Method: "name+location"})
					continue
				}
				rep.Ambiguous = append(rep.Ambiguous, Unresolved{Row: row, Candidates: tied,
					Reason: "several intersections match the name equally well and the agency's coordinates do not single one out"})
				continue
			}
			rep.Ambiguous = append(rep.Ambiguous, Unresolved{Row: row, Candidates: tied,
				Reason: "several intersections match the name equally well; give coordinates or an override"})
		}
	}
	// Two rows on one intersection: neither is trusted.
	byInter := map[string][]int{}
	for i, m := range rep.Matched {
		byInter[m.Intersection.ID] = append(byInter[m.Intersection.ID], i)
	}
	var kept []Match
	for i, m := range rep.Matched {
		if idx := byInter[m.Intersection.ID]; len(idx) > 1 && m.Method != "override" {
			var others []string
			for _, j := range idx {
				if j != i {
					others = append(others, rep.Matched[j].Row.AgencyID)
				}
			}
			rep.Ambiguous = append(rep.Ambiguous, Unresolved{Row: m.Row, Candidates: []Candidate{m.Intersection},
				Reason: fmt.Sprintf("agency rows %s and %s both match %s", m.Row.AgencyID, strings.Join(others, ", "), m.Intersection.Name)})
			continue
		}
		kept = append(kept, m)
	}
	if kept == nil {
		kept = []Match{}
	}
	rep.Matched = kept
	used := map[string]bool{}
	for _, m := range rep.Matched {
		used[m.Intersection.ID] = true
	}
	for i := range inters {
		if !used[inters[i].ID] {
			rep.NotInAgencyData = append(rep.NotInAgencyData, Candidate{ID: inters[i].ID, TLID: inters[i].TLID, Name: inters[i].Name})
		}
	}
	return rep
}

func scoreRow(row AgencyIntersection, inters []IntersectionSummary) []Candidate {
	out := make([]Candidate, 0, len(inters))
	for i := range inters {
		in := &inters[i]
		s := NameScore(row.Name, in.Name)
		for _, alt := range row.AltNames {
			s = math.Max(s, NameScore(alt, in.Name))
		}
		if in.ExternalRef != "" && in.ExternalRef == row.AgencyID {
			s = math.Max(s, 1) // already renamed: the reference is the agency's ID
		}
		out = append(out, candidate(row, in, s))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].DistanceM != nil && out[j].DistanceM != nil {
			return *out[i].DistanceM < *out[j].DistanceM
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func candidate(row AgencyIntersection, in *IntersectionSummary, score float64) Candidate {
	c := Candidate{ID: in.ID, TLID: in.TLID, Name: in.Name, Score: math.Round(score*100) / 100}
	if row.Lon != nil && row.Lat != nil {
		d := math.Round(geo.Distance(geo.LonLat{Lon: *row.Lon, Lat: *row.Lat}, geo.LonLat{Lon: in.Lon, Lat: in.Lat}))
		c.DistanceM = &d
	}
	return c
}

// resolveIntersection finds an intersection by ID, TL ID, external
// reference or (unique, fuzzy) name.
func resolveIntersection(ref string, inters []IntersectionSummary) (*IntersectionSummary, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, fmt.Errorf("no intersection given")
	}
	for i := range inters {
		in := &inters[i]
		if in.ID == ref || in.TLID == ref || (in.ExternalRef != "" && in.ExternalRef == ref) {
			return in, nil
		}
	}
	var best []*IntersectionSummary
	bestScore := 0.0
	for i := range inters {
		s := NameScore(ref, inters[i].Name)
		switch {
		case s > bestScore+0.001:
			best, bestScore = []*IntersectionSummary{&inters[i]}, s
		case math.Abs(s-bestScore) <= 0.001 && s > 0:
			best = append(best, &inters[i])
		}
	}
	switch {
	case bestScore < 0.8:
		return nil, fmt.Errorf("no intersection matches %q (use its id, tl_id, external_ref or name)", ref)
	case len(best) > 1:
		var names []string
		for _, b := range best {
			names = append(names, fmt.Sprintf("%s (%s)", b.Name, b.ID))
		}
		return nil, fmt.Errorf("%q matches several intersections: %s", ref, strings.Join(names, ", "))
	}
	return best[0], nil
}
