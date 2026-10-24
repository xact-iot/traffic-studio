package osm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"traffic-studio/internal/geo"
)

const sample = `<?xml version="1.0"?>
<osm version="0.6">
 <node id="1" lat="-33.96" lon="18.46"/><node id="2" lat="-33.96" lon="18.47"/>
 <node id="3" lat="-33.95" lon="18.47"/><node id="4" lat="-33.95" lon="18.46"/>
 <node id="5" lat="-33.955" lon="18.465"><tag k="amenity" v="school"/></node>
 <way id="10"><nd ref="1"/><nd ref="2"/><nd ref="3"/><nd ref="4"/><nd ref="1"/><tag k="landuse" v="residential"/></way>
 <way id="11"><nd ref="1"/><nd ref="3"/><tag k="highway" v="primary"/></way>
</osm>`

func write(t *testing.T, s string) string {
	p := filepath.Join(t.TempDir(), "x.osm")
	os.WriteFile(p, []byte(s), 0o644)
	return p
}

func TestQuery(t *testing.T) {
	q := Query(geo.BBox{West: 18.4, South: -34, East: 18.5, North: -33.9}, 180)
	if !strings.Contains(q, "(-34.000000,18.400000,-33.900000,18.500000)") || !strings.Contains(q, "out body") {
		t.Fatal(q)
	}
}

func TestInspectAndLanduse(t *testing.T) {
	p := write(t, sample)
	info, err := Inspect(p)
	if err != nil || info.Nodes != 5 || info.BBox.West != 18.46 || info.BBox.North != -33.95 {
		t.Fatalf("%+v %v", info, err)
	}
	lu, attr, err := ReadLanduse(p)
	if err != nil || len(lu) != 1 || lu[0].Kind != "residential" || len(attr) != 1 || attr[0].Kind != "education" {
		t.Fatalf("%+v %+v %v", lu, attr, err)
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]string{
		"html":    `<html><body>error</body></html>`,
		"remark":  `<osm><node id="1" lat="0" lon="0"/><remark>runtime error: query timed out</remark></osm>`,
		"entity":  `<?xml version="1.0"?><!DOCTYPE osm [<!ENTITY x "y">]><osm><node id="1" lat="0" lon="0"/></osm>`,
		"empty":   `<osm></osm>`,
		"garbage": `not xml`,
	}
	for name, body := range cases {
		if err := Validate(write(t, body)); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
}
