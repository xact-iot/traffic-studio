// Package osm downloads OpenStreetMap data from Overpass with provenance
// (IMP-05, IMP-06) and reads land use for demand generation.
package osm

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"traffic-studio/internal/geo"
)

// Licence and attribution recorded with every snapshot (NFR-60).
const (
	Licence     = "ODbL 1.0"
	Attribution = "© OpenStreetMap contributors"
	UserAgent   = "traffic-studio/1 (XACT traffic simulation; contact via the deploying organisation)"
)

// Query returns the Overpass query for roads, signals, turn restrictions and
// the land use and attractors used by quick demand. Results use "out body"
// so no contributor metadata (user names) is downloaded.
func Query(b geo.BBox, timeoutS int) string {
	bbox := fmt.Sprintf("%.6f,%.6f,%.6f,%.6f", b.South, b.West, b.North, b.East)
	return fmt.Sprintf(`[out:xml][timeout:%d];
(
  way["highway"](%[2]s);
  node["highway"="traffic_signals"](%[2]s);
  relation["type"="restriction"](%[2]s);
  way["landuse"~"^(residential|commercial|retail|industrial)$"](%[2]s);
  nwr["amenity"~"^(school|university|college|hospital)$"](%[2]s);
);
(._;>;);
out body;`, timeoutS, bbox)
}

// Provenance describes a downloaded or uploaded snapshot.
type Provenance struct {
	Source      string    `json:"source"` // overpass or upload
	Endpoint    string    `json:"endpoint,omitempty"`
	Query       string    `json:"query,omitempty"`
	Filename    string    `json:"filename,omitempty"`
	RetrievedAt time.Time `json:"retrieved_at"`
	SHA256      string    `json:"sha256"`
	Bytes       int64     `json:"bytes"`
	Licence     string    `json:"licence"`
	Attribution string    `json:"attribution"`
}

// WriteProvenance saves p as JSON.
func WriteProvenance(path string, p Provenance) error {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// Downloader fetches Overpass data, trying each endpoint in turn.
type Downloader struct {
	Endpoints []string
	Client    *http.Client
	MaxBytes  int64
	Timeout   time.Duration
}

// Download writes the OSM extract for bbox to path.
func (d Downloader) Download(ctx context.Context, b geo.BBox, path string) (Provenance, error) {
	if len(d.Endpoints) == 0 {
		return Provenance{}, errors.New("no Overpass endpoint configured")
	}
	timeout := d.Timeout
	if timeout == 0 {
		timeout = 4 * time.Minute
	}
	maxBytes := d.MaxBytes
	if maxBytes == 0 {
		maxBytes = 1 << 30
	}
	client := d.Client
	if client == nil {
		client = &http.Client{Timeout: timeout + 30*time.Second}
	}
	q := Query(b, int(timeout.Seconds()))
	var failures []string
	for attempt := 0; attempt < 2; attempt++ {
		for _, ep := range d.Endpoints {
			p, err := d.try(ctx, client, ep, q, path, maxBytes)
			if err == nil {
				return p, nil
			}
			if ctx.Err() != nil {
				return Provenance{}, ctx.Err()
			}
			failures = append(failures, fmt.Sprintf("%s: %v", ep, err))
		}
		select {
		case <-ctx.Done():
			return Provenance{}, ctx.Err()
		case <-time.After(time.Duration(5*(attempt+1)) * time.Second):
		}
	}
	return Provenance{}, fmt.Errorf("all Overpass endpoints failed: %s", strings.Join(failures, "; "))
}

func (d Downloader) try(ctx context.Context, client *http.Client, endpoint, query, path string, maxBytes int64) (Provenance, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(url.Values{"data": {query}}.Encode()))
	if err != nil {
		return Provenance{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", UserAgent)
	res, err := client.Do(req)
	if err != nil {
		return Provenance{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return Provenance{}, fmt.Errorf("HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	tmp := path + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return Provenance{}, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, maxBytes+1))
	cerr := f.Close()
	if err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return Provenance{}, err
	}
	if n > maxBytes {
		os.Remove(tmp)
		return Provenance{}, fmt.Errorf("response exceeds %d MB", maxBytes>>20)
	}
	if err := Validate(tmp); err != nil {
		os.Remove(tmp)
		return Provenance{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return Provenance{}, err
	}
	return Provenance{
		Source: "overpass", Endpoint: endpoint, Query: query, RetrievedAt: time.Now().UTC(),
		SHA256: hex.EncodeToString(h.Sum(nil)), Bytes: n, Licence: Licence, Attribution: Attribution,
	}, nil
}

// Validate checks that path is an OSM XML document and reports Overpass
// runtime errors (which arrive as <remark> elements in a 200 response).
// External entities are never resolved: encoding/xml does not expand them.
func Validate(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := xml.NewDecoder(bufio.NewReader(f))
	dec.Strict = true
	root := ""
	nodes := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("not valid OSM XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if root == "" {
				root = t.Name.Local
				if root != "osm" {
					return fmt.Errorf("not an OSM document (root <%s>)", root)
				}
			}
			switch t.Name.Local {
			case "node":
				nodes++
			case "remark":
				var text string
				if err := dec.DecodeElement(&text, &t); err == nil && strings.Contains(strings.ToLower(text), "error") {
					return fmt.Errorf("Overpass reported: %s", strings.TrimSpace(text))
				}
			}
		case xml.Directive:
			if strings.Contains(strings.ToUpper(string(t)), "ENTITY") {
				return errors.New("OSM file declares XML entities, which are not allowed")
			}
		}
	}
	if root == "" {
		return errors.New("empty OSM document")
	}
	if nodes == 0 {
		return errors.New("the OSM data contains no nodes; is the area empty?")
	}
	return nil
}

// Landuse is a land-use polygon or attractor point used for demand.
type Landuse struct {
	Kind string // residential, commercial, retail, industrial, education, health
	Ring []geo.LonLat
	BBox geo.BBox
}

type Attractor struct {
	Kind string
	At   geo.LonLat
}

// ReadLanduse extracts land-use polygons (closed ways) and attractor
// amenities from an OSM file.
func ReadLanduse(path string) ([]Landuse, []Attractor, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	dec := xml.NewDecoder(bufio.NewReaderSize(f, 1<<20))
	nodes := map[int64]geo.LonLat{}
	type way struct {
		refs []int64
		tags map[string]string
	}
	var (
		cur      *way
		curNode  int64
		nodeTags map[string]string
		ways     []way
		attrs    []Attractor
	)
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
			return nil, nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "node":
				id, _ := strconv.ParseInt(attr(t.Attr, "id"), 10, 64)
				lat, _ := strconv.ParseFloat(attr(t.Attr, "lat"), 64)
				lon, _ := strconv.ParseFloat(attr(t.Attr, "lon"), 64)
				nodes[id] = geo.LonLat{Lon: lon, Lat: lat}
				curNode, nodeTags = id, nil
			case "way":
				cur = &way{tags: map[string]string{}}
			case "nd":
				if cur != nil {
					ref, _ := strconv.ParseInt(attr(t.Attr, "ref"), 10, 64)
					cur.refs = append(cur.refs, ref)
				}
			case "tag":
				k, v := attr(t.Attr, "k"), attr(t.Attr, "v")
				if cur != nil {
					if k == "landuse" || k == "amenity" {
						cur.tags[k] = v
					}
				} else if curNode != 0 && k == "amenity" {
					if nodeTags == nil {
						nodeTags = map[string]string{}
					}
					nodeTags[k] = v
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "node":
				if kind := amenityKind(nodeTags["amenity"]); kind != "" {
					attrs = append(attrs, Attractor{kind, nodes[curNode]})
				}
				curNode, nodeTags = 0, nil
			case "way":
				if cur != nil && (cur.tags["landuse"] != "" || cur.tags["amenity"] != "") {
					ways = append(ways, *cur)
				}
				cur = nil
			}
		}
	}
	var out []Landuse
	for _, w := range ways {
		ring := make([]geo.LonLat, 0, len(w.refs))
		for _, r := range w.refs {
			if p, ok := nodes[r]; ok {
				ring = append(ring, p)
			}
		}
		if len(ring) < 3 {
			continue
		}
		if kind := amenityKind(w.tags["amenity"]); kind != "" {
			attrs = append(attrs, Attractor{kind, geo.BoundsOf(ring).Center()})
			continue
		}
		if w.refs[0] != w.refs[len(w.refs)-1] {
			continue // not a closed area
		}
		out = append(out, Landuse{Kind: w.tags["landuse"], Ring: ring, BBox: geo.BoundsOf(ring)})
	}
	return out, attrs, nil
}

func amenityKind(v string) string {
	switch v {
	case "school", "university", "college":
		return "education"
	case "hospital":
		return "health"
	}
	return ""
}

// Hash returns the SHA-256 of a file.
func Hash(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// Info summarises an OSM file.
type Info struct {
	Nodes int
	BBox  geo.BBox
}

// Inspect validates an OSM file and returns its node count and bounds.
func Inspect(path string) (Info, error) {
	if err := Validate(path); err != nil {
		return Info{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return Info{}, err
	}
	defer f.Close()
	dec := xml.NewDecoder(bufio.NewReaderSize(f, 1<<20))
	info := Info{BBox: geo.BBox{West: 180, South: 90, East: -180, North: -90}}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return info, err
		}
		s, ok := tok.(xml.StartElement)
		if !ok || s.Name.Local != "node" {
			continue
		}
		var lat, lon float64
		for _, a := range s.Attr {
			switch a.Name.Local {
			case "lat":
				lat, _ = strconv.ParseFloat(a.Value, 64)
			case "lon":
				lon, _ = strconv.ParseFloat(a.Value, 64)
			}
		}
		info.Nodes++
		info.BBox.West, info.BBox.East = min(info.BBox.West, lon), max(info.BBox.East, lon)
		info.BBox.South, info.BBox.North = min(info.BBox.South, lat), max(info.BBox.North, lat)
	}
	return info, nil
}
