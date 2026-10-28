package trafficmcp

import (
	"testing"

	"traffic-studio/internal/model"
)

func TestNameScore(t *testing.T) {
	for _, c := range []struct {
		a, b string
		min  float64
		max  float64
	}{
		{"Adderley Street / Hout Street", "ADDERLEY ST & HOUT ST", 1, 1},
		{"Adderley Street / Hout Street", "Hout St / Adderley St", 1, 1},
		{"Riebeek Street / Saint George&apos;s Mall", "St Georges Mall / Riebeek St", 1, 1},
		{"Hans Strijdom Avenue / Bree Street", "Hans Strijdom Ave and Bree", 0.95, 0.95},
		{"Lower Breë Street / Hans Strijdom Avenue", "Lower Bree St @ Hans Strijdom Av", 1, 1},
		{"Buitenkant Street / Albertus Street", "Buitenkant St / Albertas St", 0.8, 0.9},
		{"Darling Street / Plein Street", "Plein St / Darling St (ped crossing)", 1, 1},
		{"D.F. Malan Street / Hertzog Boulevard", "DF Malan St / Hertzog Blvd", 1, 1},
		{"Heerengracht Boulevard", "Heerengracht", 0.9, 0.9},
		{"Adderley Street / Bureau Street", "Adderley St", 0.5, 0.5},
		{"Long Street / Wale Street", "Lower Long St / Wale St", 0.5, 0.5},
		{"Loop Street / Hout Street", "Orange St / Annandale Rd", 0, 0},
		{"Main Road / 2nd Avenue", "Main Rd cnr 2nd Ave", 1, 1},
	} {
		if s := NameScore(c.a, c.b); s < c.min-1e-9 || s > c.max+1e-9 {
			t.Errorf("NameScore(%q, %q) = %.3f, want %.2f..%.2f", c.a, c.b, s, c.min, c.max)
		}
	}
}

func ptr(v float64) *float64 { return &v }

func TestMatchIntersections(t *testing.T) {
	inters := []IntersectionSummary{
		{ID: "a", TLID: "A", Name: "Adderley Street / Hout Street", Lon: 18.42216, Lat: -33.92292},
		{ID: "b", TLID: "B", Name: "Heerengracht Boulevard", Lon: 18.42606, Lat: -33.91975},
		{ID: "c", TLID: "C", Name: "Heerengracht Street", Lon: 18.42649, Lat: -33.91864},
		{ID: "d", TLID: "D", Name: "Bree Street / Hout Street", Lon: 18.41882, Lat: -33.92053},
		{ID: "e", TLID: "E", Name: "Darling Street / Plein Street", Lon: 18.42304, Lat: -33.92443},
		{ID: "f", TLID: "F", Name: "Loop Street / Hout Street", Lon: 18.41952, Lat: -33.92105, ExternalRef: "CT200"},
	}
	area := model.Area{Type: "polygon"}
	area.Ring = nil
	rows := []AgencyIntersection{
		{AgencyID: "1", Name: "hout st / adderley st"},
		{AgencyID: "2", Name: "Heerengracht", Lon: ptr(18.42603), Lat: ptr(-33.91977)},
		{AgencyID: "3", Name: "Heerengracht"},
		{AgencyID: "4", Name: "Bree St / Hout St", Lon: ptr(18.41879), Lat: ptr(-33.92353)},
		{AgencyID: "5", Name: "Darling St / Plein St"},
		{AgencyID: "6", Name: "Plein St / Darling St"},
		{AgencyID: "7", Name: "Orange St / Annandale Rd"},
		{AgencyID: "CT200", Name: "Loop Street and Hout"},
		{AgencyID: "9", Name: "Hout Street"},
	}
	rep := MatchIntersections(rows, inters, area, MatchOptions{Overrides: map[string]string{"3": "Heerengracht Street"}})
	got := map[string]string{}
	for _, m := range rep.Matched {
		got[m.Row.AgencyID] = m.Intersection.ID + "/" + m.Method
	}
	for _, u := range rep.Ambiguous {
		got[u.Row.AgencyID] = "ambiguous"
	}
	for _, u := range rep.Unmatched {
		got[u.Row.AgencyID] = "unmatched"
	}
	want := map[string]string{"1": "a/name", "2": "b/name+location", "3": "c/override", "4": "ambiguous", "5": "ambiguous", "6": "ambiguous", "7": "unmatched", "CT200": "f/name", "9": "unmatched"}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("row %s: %s, want %s", k, got[k], w)
		}
	}
	// Without coordinates or an override the short name is ambiguous.
	rep = MatchIntersections(rows[2:3], inters, area, MatchOptions{})
	if len(rep.Ambiguous) != 1 || len(rep.Ambiguous[0].Candidates) != 2 {
		t.Fatalf("Heerengracht: %+v", rep)
	}
	// Unmatched rows carry the best partial candidates.
	rep = MatchIntersections(rows[8:9], inters, area, MatchOptions{})
	if len(rep.Unmatched) != 1 || len(rep.Unmatched[0].Candidates) == 0 {
		t.Fatalf("Hout Street: %+v", rep)
	}
	if len(rep.NotInAgencyData) != len(inters) {
		t.Fatalf("not in agency data: %d", len(rep.NotInAgencyData))
	}
}

func TestResolveIntersection(t *testing.T) {
	inters := []IntersectionSummary{
		{ID: "a", TLID: "GS_1", Name: "Adderley Street / Hout Street", ExternalRef: "CT101"},
		{ID: "b", TLID: "GS_2", Name: "Heerengracht Boulevard"},
		{ID: "c", TLID: "GS_3", Name: "Heerengracht Street"},
	}
	for ref, want := range map[string]string{"a": "a", "GS_2": "b", "CT101": "a", "hout st / adderley st": "a", "Heerengracht Blvd": "b"} {
		if in, err := resolveIntersection(ref, inters); err != nil || in.ID != want {
			t.Errorf("%s: %v %v", ref, in, err)
		}
	}
	for _, ref := range []string{"Heerengracht", "Wale Street", ""} {
		if _, err := resolveIntersection(ref, inters); err == nil {
			t.Errorf("%q resolved", ref)
		}
	}
}

func TestDetectorName(t *testing.T) {
	for in, want := range map[string]string{"CT101_D1": "CT101_D1", "D01": "D01", "CT101-D1": "CT101_D1", "ct101 d1": "CT101_D1", "1A": "N_1A"} {
		if got := detectorName(in); got != want {
			t.Errorf("detectorName(%q) = %q, want %q", in, got, want)
		}
	}
}
