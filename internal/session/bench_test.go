package session

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"traffic-studio/internal/geo"
	"traffic-studio/internal/model"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/testenv"
)

// TestBenchmark50 is the P1 sizing measurement (NFR-02). Opt in with
// TRAFFIC_BENCH=1. It imports about 11 km² around Rondebosch, Claremont and
// Newlands (about 50 signalized intersections), then runs the default
// scenario with one viewer watching the whole network at vehicle zoom, the
// worst case for stream size. Results are logged for docs/benchmark.md.
func TestBenchmark50(t *testing.T) {
	if os.Getenv("TRAFFIC_BENCH") == "" {
		t.Skip("set TRAFFIC_BENCH=1")
	}
	e := testenv.ImportArea(t, "Bench", geo.BBox{West: 18.455, South: -33.990, East: 18.485, North: -33.955})
	ctx := context.Background()
	v, _ := e.Store.GetVersion(ctx, e.Network.ID, 1)
	t.Logf("import: %.1f km², %d signalized intersections (%d converted), %d detectors, %d vehicles, %.0f s",
		e.Network.AreaKM2, v.Stats.Intersections, v.Stats.Controllable, v.Stats.Detectors, v.Stats.RoutedVehicles, e.ImportTime.Seconds())

	hub := stream.NewHub()
	m := NewManager(e.Store, e.Layout, e.Tools, hub, e.Log)
	m.StreamHz = 4
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		m.Shutdown(c)
	}()
	tickets := stream.NewTickets()
	srv := httptest.NewServer(&stream.Server{Hub: hub, Tickets: tickets, AllowedOrigins: []string{"http://x"}, DefaultHz: 4, Log: e.Log})
	defer srv.Close()

	measure := func(label string, speed float64, wall time.Duration) {
		run, err := m.Start(ctx, "default", "default", e.Network.DefaultScenario, "bench", StartOptions{Speed: speed})
		if err != nil {
			t.Fatal(err)
		}
		ticket, _ := tickets.Issue(stream.Claims{UserID: "bench", RunID: run.ID})
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"?ticket="+ticket, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://x"}}})
		if err != nil {
			t.Fatal(err)
		}
		bb := v.BBox
		sub, _ := json.Marshal(map[string]any{"t": "subscribe", "vp": []float64{bb.West, bb.South, bb.East, bb.North}, "z": 17, "hz": 4})
		conn.Write(ctx, websocket.MessageText, sub)
		var bytes, msgs, vehMsgs, maxVeh atomic.Int64
		rctx, cancel := context.WithCancel(ctx)
		go func() {
			for {
				_, data, err := conn.Read(rctx)
				if err != nil {
					return
				}
				bytes.Add(int64(len(data)))
				msgs.Add(1)
				if strings.HasPrefix(string(data), `{"f":`) || strings.Contains(string(data[:min(len(data), 40)]), `"t":"veh"`) {
					vehMsgs.Add(1)
					if int64(len(data)) > maxVeh.Load() {
						maxVeh.Store(int64(len(data)))
					}
				}
			}
		}()
		start := time.Now()
		peak := 0
		var lastStatus Status
		for time.Since(start) < wall {
			time.Sleep(500 * time.Millisecond)
			st, ok := m.Status("default", "default", run.ID)
			if !ok {
				break
			}
			lastStatus = Status{st.RealTime, st.StepMS, st.SimTime, st.Running}
			if st.Running > peak {
				peak = st.Running
			}
		}
		el := time.Since(start).Seconds()
		m.Control(ctx, "default", "default", run.ID, "stop", 0, "bench")
		final := waitState(t, e, run.ID, model.RunCompleted, model.RunFailed)
		cancel()
		conn.CloseNow()
		t.Logf("%s: real-time factor %.1f, step %.2f ms, peak %d vehicles running, stream %.0f kB/s over %d messages (largest vehicle frame %d kB); summary RTF %.1f",
			label, lastStatus.RTF, lastStatus.StepMS, peak, float64(bytes.Load())/el/1000, msgs.Load(), maxVeh.Load()/1000, final.Summary.MeanRealTime)
	}
	measure("as fast as possible", 0, 3*time.Minute)
	measure("paced 1x", 1, 45*time.Second)

	// Stress: the full generated demand before load-test thinning puts
	// thousands of vehicles in the network at once (heavily congested).
	sc, _ := e.Store.GetScenario(ctx, "default", "default", e.Network.DefaultScenario)
	routes, _ := e.Layout.Resolve("default", "default", e.Network.ID, sc.Demand.RoutesFile)
	full, err := os.ReadFile(routes + ".full.xml")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(routes, full, 0o644); err != nil {
		t.Fatal(err)
	}
	measure("stress (full generated demand)", 0, 2*time.Minute)
}

// Status is a small copy for logging.
type Status struct {
	RTF, StepMS, SimTime float64
	Running              int
}

var _ = fmt.Sprintf
