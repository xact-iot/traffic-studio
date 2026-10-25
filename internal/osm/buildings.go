package osm

import (
	"bufio"
	"encoding/xml"
	"io"
	"math"
	"os"
	"strconv"

	"traffic-studio/internal/geo"
)

// Building is a building footprint's centre, area and use (DEM-03).
type Building struct {
	At          geo.LonLat
	AreaM2      float64
	Residential bool
}

var residentialBuildings = map[string]bool{"house": true, "apartments": true, "residential": true, "detached": true, "semidetached_house": true,
	"terrace": true, "dormitory": true, "bungalow": true, "flats": true}

// ReadBuildings extracts building footprints from an OSM file.
func ReadBuildings(path string) ([]Building, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := xml.NewDecoder(bufio.NewReaderSize(f, 1<<20))
	nodes := map[int64]geo.LonLat{}
	var out []Building
	var refs []int64
	building, inWay := "", false
	attr := func(a []xml.Attr, key string) string {
		for _, x := range a {
			if x.Name.Local == key {
				return x.Value
			}
		}
		return ""
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "node":
				id, _ := strconv.ParseInt(attr(t.Attr, "id"), 10, 64)
				lat, _ := strconv.ParseFloat(attr(t.Attr, "lat"), 64)
				lon, _ := strconv.ParseFloat(attr(t.Attr, "lon"), 64)
				nodes[id] = geo.LonLat{Lon: lon, Lat: lat}
			case "way":
				inWay, refs, building = true, refs[:0], ""
			case "nd":
				if inWay {
					r, _ := strconv.ParseInt(attr(t.Attr, "ref"), 10, 64)
					refs = append(refs, r)
				}
			case "tag":
				if inWay && attr(t.Attr, "k") == "building" {
					building = attr(t.Attr, "v")
				}
			}
		case xml.EndElement:
			if t.Name.Local == "way" {
				if building != "" && len(refs) >= 4 {
					ring := make([]geo.LonLat, 0, len(refs))
					for _, r := range refs {
						if p, ok := nodes[r]; ok {
							ring = append(ring, p)
						}
					}
					if len(ring) >= 3 {
						out = append(out, Building{At: geo.BoundsOf(ring).Center(), AreaM2: ringArea(ring), Residential: residentialBuildings[building]})
					}
				}
				inWay = false
			}
		}
	}
	return out, nil
}

// ringArea is a polygon's area in square metres (local equirectangular).
func ringArea(ring []geo.LonLat) float64 {
	lat0 := ring[0].Lat * math.Pi / 180
	kx, ky := 111320*math.Cos(lat0), 110574.0
	s := 0.0
	for i := range ring {
		a, b := ring[i], ring[(i+1)%len(ring)]
		s += (a.Lon*kx)*(b.Lat*ky) - (b.Lon*kx)*(a.Lat*ky)
	}
	return math.Abs(s) / 2
}
