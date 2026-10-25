package stream

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"traffic-studio/internal/live"
)

func TestTickets(t *testing.T) {
	tk := NewTickets()
	raw, ttl := tk.Issue(Claims{UserID: "u", RunID: "r"})
	if ttl != 30*time.Second || len(raw) != 64 {
		t.Fatal("ticket shape")
	}
	if c, ok := tk.Redeem(raw); !ok || c.RunID != "r" {
		t.Fatal("redeem")
	}
	if _, ok := tk.Redeem(raw); ok {
		t.Fatal("tickets are single-use")
	}
	tk.ttl = -time.Second
	raw, _ = tk.Issue(Claims{})
	if _, ok := tk.Redeem(raw); ok {
		t.Fatal("expired ticket accepted")
	}
}

func frame(seq uint64, vehicles []live.Vehicle) *live.Frame {
	names := &live.NameTable{}
	for range 10 {
		names.Add("veh", 0)
	}
	return &live.Frame{Seq: seq, SimTime: float64(seq), Vehicles: vehicles, Names: names,
		Types:   []live.VehicleType{{ID: "passenger", Class: "passenger", Length: 4.5, Width: 1.8}},
		Signals: map[string]live.Signal{"tl1": {State: "GGrr", Stage: "S1", Mode: "normal"}},
		Links:   []live.Link{{Edge: 3, Ratio: 0.5, Count: 2}},
		Status:  live.Status{RunID: "run1", State: "running", SimTime: float64(seq)}}
}

func TestWebSocketStream(t *testing.T) {
	hub := NewHub()
	tickets := NewTickets()
	srv := &Server{Hub: hub, Tickets: tickets, AllowedOrigins: []string{"http://xact.example"}, DefaultHz: 10, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Wrong origin and missing tickets are refused before upgrading.
	ticket, _ := tickets.Issue(Claims{UserID: "u", RunID: "run1"})
	if _, resp, err := websocket.Dial(ctx, url+"?ticket="+ticket, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://evil.example"}}}); err == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad origin must be refused: %v", err)
	}
	if _, resp, err := websocket.Dial(ctx, url+"?ticket=nope", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://xact.example"}}}); err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad ticket must be refused: %v", err)
	}

	// Through the XACT proxy: the origin matches the forwarded host and the
	// connection comes from loopback, so it reaches the ticket check (401).
	if _, resp, err := websocket.Dial(ctx, url+"?ticket=nope", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://xact.local:8080"}, "X-Forwarded-Host": {"xact.local:8080"}}}); err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("proxied same-host origin should pass the origin check: %v", err)
	}
	if _, resp, err := websocket.Dial(ctx, url+"?ticket=nope", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://evil.example"}, "X-Forwarded-Host": {"xact.local:8080"}}}); err == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("origin not matching the forwarded host must be refused: %v", err)
	}

	hub.Publish("run1", frame(1, []live.Vehicle{
		{Key: 0, Lon: 18.470, Lat: -33.960, Heading: 90, Speed: 10, Edge: 3},
		{Key: 1, Lon: 18.900, Lat: -33.960, Heading: 0, Speed: 5, Edge: 4}, // outside the viewport
	}))
	ticket, _ = tickets.Issue(Claims{UserID: "u", RunID: "run1"})
	conn, _, err := websocket.Dial(ctx, url+"?ticket="+ticket, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://xact.example"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	sub, _ := json.Marshal(map[string]any{"t": "subscribe", "vp": []float64{18.46, -33.97, 18.48, -33.95}, "z": 17, "hz": 10})
	conn.Write(ctx, websocket.MessageText, sub)
	// The server attaches the viewer on its own goroutine.
	for deadline := time.Now().Add(2 * time.Second); hub.Viewers("run1") != 1; {
		if time.Now().After(deadline) {
			t.Fatal("viewer not counted")
		}
		time.Sleep(5 * time.Millisecond)
	}

	seen := map[string]map[string]any{}
	read := func(want string) map[string]any {
		t.Helper()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				t.Fatalf("waiting for %s: %v", want, err)
			}
			var m map[string]any
			json.Unmarshal(data, &m)
			if m["v"] != float64(ProtocolVersion) {
				t.Fatalf("message without protocol version: %s", data)
			}
			seen[m["t"].(string)] = m
			if m["t"] == want {
				return m
			}
		}
	}
	veh := read("veh")
	for _, k := range []string{"types", "status", "sig", "links", "dict"} {
		if seen[k] == nil {
			t.Errorf("missing %s message before vehicles", k)
		}
	}
	keys := veh["k"].([]any)
	if veh["key"] != true || len(keys) != 1 || keys[0] != float64(0) {
		t.Fatalf("key frame should contain only the vehicle in view: %v", veh)
	}

	// Unchanged vehicle: nothing sent; moved vehicle: only it; vehicle leaving view: removed.
	hub.Publish("run1", frame(2, []live.Vehicle{{Key: 0, Lon: 18.4701, Lat: -33.960, Heading: 90, Speed: 10, Edge: 3}}))
	veh = read("veh")
	if veh["key"] == true || len(veh["k"].([]any)) != 1 {
		t.Fatalf("delta frame expected: %v", veh)
	}
	hub.Publish("run1", frame(3, []live.Vehicle{{Key: 0, Lon: 18.600, Lat: -33.960, Edge: 3}}))
	veh = read("veh")
	if rm := veh["rm"].([]any); len(rm) != 1 || rm[0] != float64(0) {
		t.Fatalf("vehicle leaving the view must be removed: %v", veh)
	}
	conn.Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(2 * time.Second)
	for hub.Viewers("run1") != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if hub.Viewers("run1") != 0 {
		t.Fatal("viewer not detached")
	}
}
