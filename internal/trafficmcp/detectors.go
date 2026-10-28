package trafficmcp

import (
	"fmt"
	"math"
	"regexp"
	"strings"

	"traffic-studio/internal/editor"
	"traffic-studio/internal/geo"
	"traffic-studio/internal/ids"
	"traffic-studio/internal/model"
)

// AgencyDetector is one detector in an agency's records. It is found by
// its Traffic Studio ID, by approach, lane and purpose, or by position.
type AgencyDetector struct {
	Intersection string       `json:"intersection" jsonschema:"the intersection: agency ID (after rename_intersections), Traffic Studio ID, TL ID or name"`
	AgencyID     string       `json:"agency_id" jsonschema:"the agency's detector ID or name, for example D1 or CT101-D01; becomes the detector's name (converted to an XACT device token: upper case letters, digits and underscores)"`
	DetectorID   string       `json:"detector_id,omitempty" jsonschema:"Traffic Studio detector ID (from get_intersection), when known; overrides the approach, lane and position"`
	Approach     *ApproachRef `json:"approach,omitempty" jsonschema:"the approach the detector is on"`
	LaneFromKerb int          `json:"lane_from_kerb,omitempty" jsonschema:"the lane, numbered from the kerb (1 = kerb lane)"`
	Purpose      string       `json:"purpose,omitempty" jsonschema:"stop_line (default) or advance; also exit, count, queue or presence"`
	Lon          *float64     `json:"lon,omitempty" jsonschema:"WGS84 longitude of the detector, used when no approach is given (nearest detector within 15 m)"`
	Lat          *float64     `json:"lat,omitempty" jsonschema:"WGS84 latitude, with lon"`
}

var deviceToken = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

// detectorName converts an agency detector ID to an XACT device token.
func detectorName(agencyID string) string {
	s := strings.TrimSpace(agencyID)
	if deviceToken.MatchString(s) {
		return s
	}
	return ids.DeviceName(s)
}

// findDetector finds the detector an agency row describes.
func findDetector(row AgencyDetector, in *model.Intersection, aps []editor.Approach) (*model.Detector, error) {
	if row.DetectorID != "" {
		for i := range in.Detectors {
			if in.Detectors[i].ID == row.DetectorID {
				return &in.Detectors[i], nil
			}
		}
		return nil, fmt.Errorf("%s has no detector %s", in.Name, row.DetectorID)
	}
	purpose := row.Purpose
	if purpose == "" {
		purpose = "stop_line"
	}
	if row.Approach != nil {
		a, err := resolveApproach(*row.Approach, aps)
		if err != nil {
			return nil, err
		}
		var lanes []editor.ApproachLane
		for _, l := range a.Lanes {
			if row.LaneFromKerb == 0 || l.FromKerb == row.LaneFromKerb {
				lanes = append(lanes, l)
			}
		}
		if len(lanes) == 0 {
			return nil, fmt.Errorf("%s has no lane %d (it has %d lanes)", approachLabel(*a), row.LaneFromKerb, len(a.Lanes))
		}
		var found []*model.Detector
		for _, l := range lanes {
			for i := range in.Detectors {
				if d := &in.Detectors[i]; d.Lane == l.Lane && d.Purpose == purpose {
					found = append(found, d)
				}
			}
		}
		switch len(found) {
		case 0:
			return nil, fmt.Errorf("no %s detector on %s lane %d; add detectors first (review_network finds lanes without them, add_missing_detectors adds them)", purpose, approachLabel(*a), row.LaneFromKerb)
		case 1:
			return found[0], nil
		}
		var list []string
		for _, d := range found {
			list = append(list, d.ID)
		}
		return nil, fmt.Errorf("several %s detectors on %s (%s); give lane_from_kerb or detector_id", purpose, approachLabel(*a), strings.Join(list, ", "))
	}
	if row.Lon != nil && row.Lat != nil {
		var best *model.Detector
		bestD, second := math.Inf(1), math.Inf(1)
		for i := range in.Detectors {
			d := &in.Detectors[i]
			if row.Purpose != "" && d.Purpose != row.Purpose {
				continue
			}
			dist := geo.Distance(geo.LonLat{Lon: *row.Lon, Lat: *row.Lat}, geo.LonLat{Lon: d.Lon, Lat: d.Lat})
			if dist < bestD {
				best, bestD, second = d, dist, bestD
			} else if dist < second {
				second = dist
			}
		}
		switch {
		case best == nil || bestD > 15:
			return nil, fmt.Errorf("no detector of %s within 15 m of the agency's position", in.Name)
		case second < bestD+3:
			return nil, fmt.Errorf("two detectors of %s are about as close to the agency's position; give the approach and lane", in.Name)
		}
		return best, nil
	}
	return nil, fmt.Errorf("give detector_id, approach (with lane_from_kerb) or lon/lat")
}
