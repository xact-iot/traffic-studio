package geo

import (
	"math"
	"testing"
)

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestUTMRoundTrip(t *testing.T) {
	for _, ll := range []LonLat{{18.4241, -33.9249}, {28.0473, -26.2041}, {-0.1276, 51.5072}, {151.2093, -33.8688}, {3, 0}} {
		zone := UTMZone(ll.Lon)
		south := ll.Lat < 0
		e, n := LonLatToUTM(ll, zone, south)
		back := UTMToLonLat(e, n, zone, south)
		if !near(back.Lon, ll.Lon, 1e-7) || !near(back.Lat, ll.Lat, 1e-7) {
			t.Fatalf("round trip %v -> (%f,%f) -> %v", ll, e, n, back)
		}
	}
}

func TestUTMKnownValues(t *testing.T) {
	// On the central meridian at the equator easting is exactly 500 km.
	e, n := LonLatToUTM(LonLat{3, 0}, 31, false)
	if !near(e, 500000, 1e-6) || !near(n, 0, 1e-6) {
		t.Fatalf("got %f %f", e, n)
	}
	// Reference values computed with PROJ (cs2cs, datum WGS84).
	refs := []struct {
		ll    LonLat
		zone  int
		south bool
		e, n  float64
	}{
		{LonLat{18.4241, -33.9249}, 34, true, 261881.5985, 6243182.3545},
		{LonLat{0, 0}, 31, false, 166021.4431, 0},
		{LonLat{151.2093, -33.8688}, 56, true, 334368.6336, 6250948.3454},
	}
	for _, r := range refs {
		e, n := LonLatToUTM(r.ll, r.zone, r.south)
		if !near(e, r.e, 0.001) || !near(n, r.n, 0.001) {
			t.Errorf("%v: got E %.4f N %.4f, PROJ gives E %.4f N %.4f", r.ll, e, n, r.e, r.n)
		}
		back := UTMToLonLat(r.e, r.n, r.zone, r.south)
		if !near(back.Lon, r.ll.Lon, 1e-8) || !near(back.Lat, r.ll.Lat, 1e-8) {
			t.Errorf("inverse of PROJ value %v gave %v", r.ll, back)
		}
	}
}

func TestParseProjection(t *testing.T) {
	p, err := ParseProjection("+proj=utm +zone=34 +south +ellps=WGS84 +datum=WGS84 +units=m +no_defs", "-261000.00,6240000.00")
	if err != nil || p.Zone != 34 || !p.South || p.OffsetX != -261000 {
		t.Fatalf("%+v %v", p, err)
	}
	x, y := p.FromLonLat(LonLat{18.4241, -33.9249})
	back := p.ToLonLat(x, y)
	if !near(back.Lon, 18.4241, 1e-7) || !near(back.Lat, -33.9249, 1e-7) {
		t.Fatalf("projection round trip: %v", back)
	}
	if _, err := ParseProjection("!", "0,0"); err == nil {
		t.Fatal("unprojected network must be refused")
	}
	if _, err := ParseProjection("+proj=merc", "0,0"); err == nil {
		t.Fatal("non-UTM projections are unsupported")
	}
}

func TestAreaAndPolygon(t *testing.T) {
	// A 0.01° square at the equator is about 1.11 km × 1.11 km.
	sq := BBox{0, 0, 0.01, 0.01}.Polygon()
	if a := AreaKM2(sq); !near(a, 1.2364, 0.01) {
		t.Fatalf("area %f", a)
	}
	if !InPolygon(LonLat{0.005, 0.005}, sq) || InPolygon(LonLat{0.02, 0.005}, sq) {
		t.Fatal("point in polygon")
	}
	bow := []LonLat{{0, 0}, {1, 1}, {1, 0}, {0, 1}}
	if !SelfIntersects(bow) || SelfIntersects(sq) {
		t.Fatal("self intersection detection")
	}
}

func TestDrivingSide(t *testing.T) {
	cases := []struct {
		p    LonLat
		side string
	}{
		{LonLat{18.42, -33.92}, "left"}, // Cape Town
		{LonLat{28.04, -26.2}, "left"},  // Johannesburg
		{LonLat{-0.13, 51.5}, "left"},   // London
		{LonLat{2.35, 48.86}, "right"},  // Paris
		{LonLat{-74.0, 40.7}, "right"},  // New York
		{LonLat{139.69, 35.69}, "left"}, // Tokyo
	}
	for _, c := range cases {
		if side, _ := DrivingSide(c.p); side != c.side {
			t.Errorf("%v: got %s want %s", c.p, side, c.side)
		}
	}
}

func TestDistanceBearing(t *testing.T) {
	d := Distance(LonLat{0, 0}, LonLat{0, 1})
	if !near(d, 111195, 10) {
		t.Fatalf("1° latitude = %f m", d)
	}
	if b := Bearing(LonLat{0, 0}, LonLat{1, 0}); !near(b, 90, 1e-6) {
		t.Fatalf("east bearing %f", b)
	}
}
