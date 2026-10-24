package traci_test

import (
	"compress/gzip"
	"context"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"traffic-studio/internal/sumonet"
	"traffic-studio/internal/sumotools"
	"traffic-studio/internal/traci"
)

const fixtureNet = "../../testdata/networks/rondebosch/network.net.xml.gz"

func loadNet(t *testing.T) *sumonet.Network {
	f, err := os.Open(fixtureNet)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, _ := gzip.NewReader(f)
	n, err := sumonet.Read(gz)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// TestAgainstSUMO runs the pinned SUMO on the fixture network.
func TestAgainstSUMO(t *testing.T) {
	tools, err := sumotools.Locate(os.Getenv("TRAFFIC_SUMO_BIN"))
	if err != nil {
		t.Skip("SUMO not installed: ", err)
	}
	net := loadNet(t)
	dir := t.TempDir()
	// Trips between long passenger edges; SUMO routes them on insertion.
	var edges []string
	for _, e := range net.NormalEdges() {
		if e.Length() > 80 && len(e.Lanes) > 0 && e.Lanes[0].AllowsPassenger() {
			edges = append(edges, e.ID)
		}
	}
	if len(edges) < 10 {
		t.Fatal("fixture has too few edges")
	}
	var b strings.Builder
	b.WriteString(`<routes><vType id="car" vClass="passenger"/>` + "\n")
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&b, `<trip id="t%d" type="car" depart="%d" from="%s" to="%s"/>`+"\n", i, i, edges[i%len(edges)], edges[(i*7+3)%len(edges)])
	}
	b.WriteString("</routes>\n")
	routes := filepath.Join(dir, "trips.rou.xml")
	os.WriteFile(routes, []byte(b.String()), 0o644)
	netPath, _ := filepath.Abs(fixtureNet)
	port := freePort(t)
	proc, err := tools.Start("sumo", []string{
		"-n", netPath, "-r", routes, "--remote-port", fmt.Sprint(port), "--step-length", "0.5",
		"--no-step-log", "--ignore-route-errors", "--begin", "0", "--end", "600",
	}, dir, filepath.Join(dir, "sumo.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Kill()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := traci.Dial(ctx, fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("%v\n%s", err, sumotools.Tail(filepath.Join(dir, "sumo.log"), 2000))
	}
	api, ver, err := c.Version()
	if err != nil || api != traci.APIVersion || !strings.Contains(ver, "1.28") {
		t.Fatalf("version %d %q %v", api, ver, err)
	}
	if _, err := c.Subscribe(traci.DomSim, "", []byte{traci.VarTime, traci.VarDepartedVehiclesNumber, traci.VarArrivedVehiclesNumber, traci.VarMinExpectedVehicles}); err != nil {
		t.Fatal(err)
	}
	var anyJunction string
	for id, j := range net.Junctions {
		if j.Type != "internal" {
			anyJunction = id
			break
		}
	}
	vars := []byte{traci.VarPosition, traci.VarAngle, traci.VarSpeed, traci.VarType, traci.VarRoadID, traci.VarSignals}
	if _, err := c.SubscribeContext(traci.DomJunction, anyJunction, traci.DomVehicle, 1e6, vars); err != nil {
		t.Fatal(err)
	}
	departed, maxSeen := 0, 0
	lastTime := 0.0
	bbox := net.BBox().Expand(0.2)
	var sampleX, sampleY float64
	for step := 0; step < 160; step++ {
		res, err := c.Step(0)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res {
			if !r.Context {
				for _, v := range r.Vars {
					switch v.ID {
					case traci.VarTime:
						if math.Abs(v.Value.Double-lastTime-0.5) > 1e-9 {
							t.Fatalf("time %.2f after %.2f", v.Value.Double, lastTime)
						}
						lastTime = v.Value.Double
					case traci.VarDepartedVehiclesNumber:
						departed += int(v.Value.Int)
					}
				}
				continue
			}
			if r.Domain != traci.CmdGet(traci.DomVehicle) {
				t.Fatalf("context domain 0x%02x", r.Domain)
			}
			if len(r.Objects) > maxSeen {
				maxSeen = len(r.Objects)
			}
			for _, o := range r.Objects {
				pos := o.Vars[0].Value
				ll := net.LonLat(sumonet.Point{X: pos.X, Y: pos.Y})
				if !bbox.Contains(ll) {
					t.Fatalf("vehicle %s at %v outside network", o.ID, ll)
				}
				if a := o.Vars[1].Value.Double; a < 0 || a >= 360 {
					t.Fatalf("angle %f", a)
				}
				sampleX, sampleY = pos.X, pos.Y
			}
		}
	}
	if departed == 0 || maxSeen == 0 {
		t.Fatalf("no vehicles: departed %d, max seen %d\n%s", departed, maxSeen, sumotools.Tail(filepath.Join(dir, "sumo.log"), 2000))
	}
	// The service's projection must match SUMO's own conversion.
	lon, lat, err := c.ConvertToGeo(sampleX, sampleY)
	if err != nil {
		t.Fatal(err)
	}
	ours := net.LonLat(sumonet.Point{X: sampleX, Y: sampleY})
	if math.Abs(ours.Lon-lon) > 1e-7 || math.Abs(ours.Lat-lat) > 1e-7 {
		t.Fatalf("projection mismatch: ours %v, SUMO (%f,%f)", ours, lon, lat)
	}
	// Batched traffic-light state, read back.
	tl := net.TLOrder[0]
	n := len(net.TLLogics[tl].Phases[0].State)
	allRed := strings.Repeat("r", n)
	if err := c.Batch([]traci.SetCommand{traci.SetString(traci.DomTrafficLight, traci.TLRedYellowGreenState, tl, allRed)}); err != nil {
		t.Fatal(err)
	}
	got, err := c.Get(traci.DomTrafficLight, traci.TLRedYellowGreenState, tl)
	if err != nil || got.Str != allRed {
		t.Fatalf("state %q %v", got.Str, err)
	}
	if _, err := c.Get(traci.DomVehicle, traci.VarSpeed, "does-not-exist"); err == nil {
		t.Fatal("unknown vehicle must return an error")
	}
	// The connection stays usable after an error status.
	if _, err := c.Step(0); err != nil {
		t.Fatalf("step after error: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := proc.Wait(10 * time.Second); err != nil {
		t.Fatalf("SUMO exit: %v", err)
	}
}
