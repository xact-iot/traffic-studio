package sumonet

import (
	"compress/gzip"
	"os"
	"strings"
	"testing"

	"traffic-studio/internal/geo"
)

// Fixture loads the Rondebosch test network.
func fixture(t testing.TB) *Network {
	t.Helper()
	f, err := os.Open("../../testdata/networks/rondebosch/network.net.xml.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	n, err := Read(gz)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestReadFixture(t *testing.T) {
	n := fixture(t)
	if n.Projection.Zone != 34 || n.Projection.South {
		t.Fatalf("projection %+v", n.Projection)
	}
	if len(n.TLLogics) != 9 || len(n.TLOrder) != 9 {
		t.Fatalf("expected 9 traffic lights, got %d", len(n.TLLogics))
	}
	clip := geo.BBox{West: 18.455, South: -33.975, East: 18.487, North: -33.948} // edges crossing the boundary are kept whole
	named := 0
	for _, e := range n.NormalEdges() {
		for _, p := range e.CenterShape() {
			if ll := n.LonLat(p); !clip.Contains(ll) {
				t.Fatalf("edge %s point %v outside the clipped area: projection is wrong", e.ID, ll)
			}
		}
		if e.Name != "" {
			named++
		}
	}
	if named == 0 {
		t.Fatal("expected street names (--output.street-names)")
	}
	bb := n.BBox()
	if !clip.Contains(bb.Center()) {
		t.Fatalf("bbox %v", bb)
	}
}

func TestTrafficLightLinks(t *testing.T) {
	n := fixture(t)
	tl := n.TLLogics["21320956"]
	if tl == nil || len(tl.Phases) != 8 {
		t.Fatalf("program %+v", tl)
	}
	links := n.TLLinks("21320956")
	if len(links) != len(tl.Phases[0].State) {
		t.Fatalf("expected %d links, got %d", len(tl.Phases[0].State), len(links))
	}
	for i, c := range links {
		lane := n.Lanes[LaneID(c.From, c.FromLane)]
		if lane == nil {
			t.Fatalf("link %d from-lane missing", i)
		}
		if _, heading, ok := n.LaneEnd(lane.ID); !ok || heading < 0 || heading >= 360 {
			t.Fatalf("lane end for %s", lane.ID)
		}
	}
	if js := n.TLJunctions("21320956"); len(js) == 0 {
		t.Fatal("no junction for traffic light")
	}
}

func TestPositionOnLane(t *testing.T) {
	n := fixture(t)
	for _, l := range n.Lanes {
		if l.Length < 50 || strings.HasPrefix(l.ID, ":") {
			continue
		}
		start, _ := n.PositionOnLane(l.ID, 0)
		end, _ := n.PositionOnLane(l.ID, l.Length)
		d := geo.Distance(start, end)
		if d <= 0 || d > l.Length*1.05 {
			t.Fatalf("lane %s length %.1f, endpoints %.1f m apart", l.ID, l.Length, d)
		}
		return
	}
	t.Fatal("no long lane found")
}

func TestAllows(t *testing.T) {
	if !allows("", "", "passenger") || allows("bus", "", "passenger") || allows("", "passenger truck", "passenger") || !allows("all", "", "truck") {
		t.Fatal("permission logic")
	}
}

func TestRejectsUnprojected(t *testing.T) {
	_, err := Read(strings.NewReader(`<net version="1.20"><location netOffset="0,0" convBoundary="0,0,1,1" origBoundary="0,0,1,1" projParameter="!"/></net>`))
	if err == nil || !strings.Contains(err.Error(), "geo-reference") {
		t.Fatalf("expected geo-reference error, got %v", err)
	}
	if _, err := Read(strings.NewReader(`<osm/>`)); err == nil {
		t.Fatal("non-network XML must be rejected")
	}
}
