// Package geo provides the coordinate maths the service needs: inverse and
// forward UTM (SUMO's default OSM projection), areas, distances and
// point-in-polygon tests. All public coordinates are WGS84 longitude/latitude.
package geo

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// LonLat is a WGS84 coordinate in degrees.
type LonLat struct{ Lon, Lat float64 }

// BBox is a WGS84 bounding box.
type BBox struct{ West, South, East, North float64 }

func (b BBox) Valid() bool {
	return b.West >= -180 && b.East <= 180 && b.South >= -90 && b.North <= 90 && b.East > b.West && b.North > b.South
}

func (b BBox) Center() LonLat { return LonLat{(b.West + b.East) / 2, (b.South + b.North) / 2} }

func (b BBox) Contains(p LonLat) bool {
	return p.Lon >= b.West && p.Lon <= b.East && p.Lat >= b.South && p.Lat <= b.North
}

// Expand grows the box by a fraction of its size on every side.
func (b BBox) Expand(frac float64) BBox {
	dx, dy := (b.East-b.West)*frac, (b.North-b.South)*frac
	return BBox{b.West - dx, b.South - dy, b.East + dx, b.North + dy}
}

// Polygon returns the box as a closed ring.
func (b BBox) Polygon() []LonLat {
	return []LonLat{{b.West, b.South}, {b.East, b.South}, {b.East, b.North}, {b.West, b.North}, {b.West, b.South}}
}

// BoundsOf returns the bounding box of points.
func BoundsOf(pts []LonLat) BBox {
	b := BBox{180, 90, -180, -90}
	for _, p := range pts {
		b.West, b.East = math.Min(b.West, p.Lon), math.Max(b.East, p.Lon)
		b.South, b.North = math.Min(b.South, p.Lat), math.Max(b.North, p.Lat)
	}
	return b
}

const earthRadius = 6371008.8 // mean radius, metres

// Distance returns the great-circle distance in metres.
func Distance(a, b LonLat) float64 {
	la1, la2 := rad(a.Lat), rad(b.Lat)
	dLat, dLon := la2-la1, rad(b.Lon-a.Lon)
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(la1)*math.Cos(la2)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadius * math.Asin(math.Min(1, math.Sqrt(h)))
}

// AreaKM2 returns the area of a closed or open ring in km², using a local
// equirectangular projection (accurate for the city-scale areas imported).
func AreaKM2(ring []LonLat) float64 {
	if len(ring) < 3 {
		return 0
	}
	c := BoundsOf(ring).Center()
	kx := math.Cos(rad(c.Lat)) * earthRadius * math.Pi / 180
	ky := earthRadius * math.Pi / 180
	var sum float64
	for i := range ring {
		j := (i + 1) % len(ring)
		x1, y1 := (ring[i].Lon-c.Lon)*kx, (ring[i].Lat-c.Lat)*ky
		x2, y2 := (ring[j].Lon-c.Lon)*kx, (ring[j].Lat-c.Lat)*ky
		sum += x1*y2 - x2*y1
	}
	return math.Abs(sum) / 2 / 1e6
}

// InPolygon reports whether p lies inside ring (ray casting).
func InPolygon(p LonLat, ring []LonLat) bool {
	in := false
	for i, j := 0, len(ring)-1; i < len(ring); j, i = i, i+1 {
		a, b := ring[i], ring[j]
		if (a.Lat > p.Lat) != (b.Lat > p.Lat) && p.Lon < (b.Lon-a.Lon)*(p.Lat-a.Lat)/(b.Lat-a.Lat)+a.Lon {
			in = !in
		}
	}
	return in
}

// SelfIntersects reports whether a simple ring crosses itself.
func SelfIntersects(ring []LonLat) bool {
	n := len(ring)
	if n > 1 && ring[0] == ring[n-1] {
		n--
	}
	for i := 0; i < n; i++ {
		a1, a2 := ring[i], ring[(i+1)%n]
		for j := i + 1; j < n; j++ {
			if j == i || (j+1)%n == i || (i+1)%n == j {
				continue
			}
			if segmentsCross(a1, a2, ring[j], ring[(j+1)%n]) {
				return true
			}
		}
	}
	return false
}

func segmentsCross(p1, p2, p3, p4 LonLat) bool {
	d := func(a, b, c LonLat) float64 { return (b.Lon-a.Lon)*(c.Lat-a.Lat) - (b.Lat-a.Lat)*(c.Lon-a.Lon) }
	d1, d2, d3, d4 := d(p3, p4, p1), d(p3, p4, p2), d(p1, p2, p3), d(p1, p2, p4)
	return ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) && ((d3 > 0 && d4 < 0) || (d3 < 0 && d4 > 0))
}

func rad(d float64) float64 { return d * math.Pi / 180 }
func deg(r float64) float64 { return r * 180 / math.Pi }

// Projection converts SUMO network coordinates to WGS84.
type Projection struct {
	Zone       int
	South      bool
	OffsetX    float64 // netOffset: net = projected + offset
	OffsetY    float64
	Identity   bool // network coordinates are already lon/lat
	Definition string
}

// ParseProjection reads SUMO's <location> attributes. Only UTM (netconvert's
// default for OSM input) and unprojected lon/lat networks are supported.
func ParseProjection(projParameter, netOffset string) (Projection, error) {
	p := Projection{Definition: projParameter}
	parts := strings.Split(netOffset, ",")
	if len(parts) == 2 {
		var err1, err2 error
		p.OffsetX, err1 = strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		p.OffsetY, err2 = strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err1 != nil || err2 != nil {
			return p, errors.New("invalid netOffset")
		}
	}
	if projParameter == "!" || projParameter == "" {
		return p, errors.New("network has no geo-reference (projParameter is empty); import requires a projected OSM network")
	}
	fields := strings.Fields(projParameter)
	isUTM := false
	for _, f := range fields {
		switch {
		case f == "+proj=utm":
			isUTM = true
		case strings.HasPrefix(f, "+zone="):
			z, err := strconv.Atoi(strings.TrimPrefix(f, "+zone="))
			if err != nil || z < 1 || z > 60 {
				return p, fmt.Errorf("invalid UTM zone in %q", projParameter)
			}
			p.Zone = z
		case f == "+south":
			p.South = true
		case f == "+proj=longlat":
			p.Identity = true
		case strings.HasPrefix(f, "+ellps=") && f != "+ellps=WGS84":
			return p, fmt.Errorf("unsupported ellipsoid in %q", projParameter)
		}
	}
	if p.Identity {
		return p, nil
	}
	if !isUTM || p.Zone == 0 {
		return p, fmt.Errorf("unsupported projection %q (only UTM is supported)", projParameter)
	}
	return p, nil
}

// ToLonLat converts a network coordinate to WGS84.
func (p Projection) ToLonLat(x, y float64) LonLat {
	x, y = x-p.OffsetX, y-p.OffsetY
	if p.Identity {
		return LonLat{x, y}
	}
	return UTMToLonLat(x, y, p.Zone, p.South)
}

// FromLonLat converts WGS84 to a network coordinate.
func (p Projection) FromLonLat(ll LonLat) (float64, float64) {
	if p.Identity {
		return ll.Lon + p.OffsetX, ll.Lat + p.OffsetY
	}
	e, n := LonLatToUTM(ll, p.Zone, p.South)
	return e + p.OffsetX, n + p.OffsetY
}

// WGS84 ellipsoid and UTM constants.
const (
	wgsA  = 6378137.0
	wgsF  = 1 / 298.257223563
	utmK0 = 0.9996
)

// Krüger series coefficients (Karney 2011), accurate to well under a millimetre.
var (
	utmN     = wgsF / (2 - wgsF)
	utmA     = wgsA / (1 + utmN) * (1 + utmN*utmN/4 + math.Pow(utmN, 4)/64)
	utmAlpha = [3]float64{
		utmN/2 - 2*utmN*utmN/3 + 5*math.Pow(utmN, 3)/16,
		13*utmN*utmN/48 - 3*math.Pow(utmN, 3)/5,
		61 * math.Pow(utmN, 3) / 240,
	}
	utmBeta = [3]float64{
		utmN/2 - 2*utmN*utmN/3 + 37*math.Pow(utmN, 3)/96,
		utmN*utmN/48 + math.Pow(utmN, 3)/15,
		17 * math.Pow(utmN, 3) / 480,
	}
	utmDelta = [3]float64{
		2*utmN - 2*utmN*utmN/3 - 2*math.Pow(utmN, 3),
		7*utmN*utmN/3 - 8*math.Pow(utmN, 3)/5,
		56 * math.Pow(utmN, 3) / 15,
	}
)

// UTMToLonLat converts UTM easting/northing in the given zone to WGS84.
func UTMToLonLat(easting, northing float64, zone int, south bool) LonLat {
	if south {
		northing -= 10000000
	}
	xi := northing / (utmK0 * utmA)
	eta := (easting - 500000) / (utmK0 * utmA)
	xiP, etaP := xi, eta
	for j := 1; j <= 3; j++ {
		b := utmBeta[j-1]
		xiP -= b * math.Sin(2*float64(j)*xi) * math.Cosh(2*float64(j)*eta)
		etaP -= b * math.Cos(2*float64(j)*xi) * math.Sinh(2*float64(j)*eta)
	}
	chi := math.Asin(math.Sin(xiP) / math.Cosh(etaP))
	lat := chi
	for j := 1; j <= 3; j++ {
		lat += utmDelta[j-1] * math.Sin(2*float64(j)*chi)
	}
	lon0 := rad(float64(zone*6 - 183))
	lon := lon0 + math.Atan2(math.Sinh(etaP), math.Cos(xiP))
	return LonLat{Lon: deg(lon), Lat: deg(lat)}
}

// LonLatToUTM converts WGS84 to UTM easting/northing in the given zone.
func LonLatToUTM(ll LonLat, zone int, south bool) (float64, float64) {
	lat := rad(ll.Lat)
	lon := rad(ll.Lon) - rad(float64(zone*6-183))
	e := math.Sqrt(wgsF * (2 - wgsF)) // first eccentricity
	t := math.Sinh(math.Atanh(math.Sin(lat)) - e*math.Atanh(e*math.Sin(lat)))
	xiP := math.Atan2(t, math.Cos(lon))
	etaP := math.Atanh(math.Sin(lon) / math.Sqrt(1+t*t))
	xi, eta := xiP, etaP
	for j := 1; j <= 3; j++ {
		a := utmAlpha[j-1]
		xi += a * math.Sin(2*float64(j)*xiP) * math.Cosh(2*float64(j)*etaP)
		eta += a * math.Cos(2*float64(j)*xiP) * math.Sinh(2*float64(j)*etaP)
	}
	easting := 500000 + utmK0*utmA*eta
	northing := utmK0 * utmA * xi
	if south {
		northing += 10000000
	}
	return easting, northing
}

// UTMZone returns the standard UTM zone for a longitude.
func UTMZone(lon float64) int {
	z := int(math.Floor((lon+180)/6)) + 1
	if z > 60 {
		z = 60
	}
	return z
}

// Bearing returns the compass bearing in degrees (0 = north, clockwise) from a to b.
func Bearing(a, b LonLat) float64 {
	la1, la2 := rad(a.Lat), rad(b.Lat)
	dLon := rad(b.Lon - a.Lon)
	y := math.Sin(dLon) * math.Cos(la2)
	x := math.Cos(la1)*math.Sin(la2) - math.Sin(la1)*math.Cos(la2)*math.Cos(dLon)
	return math.Mod(deg(math.Atan2(y, x))+360, 360)
}
