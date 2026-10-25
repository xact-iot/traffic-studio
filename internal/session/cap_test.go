package session

import (
	"compress/gzip"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"traffic-studio/internal/control"
	"traffic-studio/internal/model"
	"traffic-studio/internal/testenv"
	"traffic-studio/sdk/go/cap"
	"traffic-studio/sdk/go/cap/example"
)

// natsWithManifestPermissions starts a NATS server whose accounts have the
// permissions the XACT manifest grants: the service and one adapter.
func natsWithManifestPermissions(t *testing.T) string {
	p := "xact.app.v1.default.traffic.default"
	opts := &server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true,
		Users: []*server.User{
			{Username: "app:traffic", Password: "svc", Permissions: &server.Permissions{
				Publish:   &server.SubjectPermission{Allow: []string{"xact.internal.ingest_request.default.TRAFFIC.>", p + ".request.*"}},
				Subscribe: &server.SubjectPermission{Allow: []string{p + ".request.*", p + ".ingest.*", "_INBOX.app_traffic.>"}},
				Response:  &server.ResponsePermission{MaxMsgs: 1, Expires: 30 * time.Second},
			}},
			{Username: "app:traffic_cap_example", Password: "ad", Permissions: &server.Permissions{
				Publish:   &server.SubjectPermission{Allow: []string{p + ".ingest.example"}},
				Subscribe: &server.SubjectPermission{Allow: []string{p + ".request.ctl_example", "_INBOX.app_traffic_cap_example.>"}},
				Response:  &server.ResponsePermission{MaxMsgs: 1, Expires: 30 * time.Second},
			}},
		}}
	s, err := server.NewServer(opts)
	if err != nil {
		t.Fatal(err)
	}
	go s.Start()
	if !s.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats not ready")
	}
	t.Cleanup(s.Shutdown)
	return s.ClientURL()
}

type countingEpisode struct {
	cap.Episode
	ticks, cmds *atomic.Int64
}

func (c countingEpisode) Tick(t *cap.Tick) []cap.Command {
	c.ticks.Add(1)
	out := c.Episode.Tick(t)
	c.cmds.Add(int64(len(out)))
	return out
}

// TestExternalAdapter runs a scenario controlled by the example adapter over
// NATS with the manifest's permissions, then replays the recording.
func TestExternalAdapter(t *testing.T) {
	e := testenv.Import(t)
	m, _ := manager(t, e)
	ctx := context.Background()
	url := natsWithManifestPermissions(t)
	svc, err := nats.Connect(url, nats.UserInfo("app:traffic", "svc"), nats.CustomInboxPrefix("_INBOX.app_traffic"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	reg := &control.Registry{NC: svc, Tenant: "default", Scope: "default", Log: e.Log, HeartbeatS: 1,
		Lookup: func(ctx context.Context, tenant, id string) (*model.Adapter, string, error) {
			return e.Store.GetAdapter(ctx, tenant, id)
		}}
	if err := reg.Start(); err != nil {
		t.Fatal(err)
	}
	m.Adapters = reg
	if err := e.Store.SaveAdapter(ctx, &model.Adapter{ID: "example", Tenant: "default", Name: "Example", Enabled: true}, control.HashKey("right-key")); err != nil {
		t.Fatal(err)
	}
	ad, err := nats.Connect(url, nats.UserInfo("app:traffic_cap_example", "ad"), nats.CustomInboxPrefix("_INBOX.app_traffic_cap_example"))
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()

	// A wrong key is refused at hello.
	bad := &cap.Client{Conn: ad, AdapterID: "example", Key: "wrong"}
	bctx, bcancel := context.WithTimeout(ctx, 10*time.Second)
	if err := bad.Run(bctx, example.New); err == nil || !strings.Contains(err.Error(), "invalid adapter key") {
		t.Fatalf("wrong key: %v", err)
	}
	bcancel()

	// A scenario needing an adapter that is not connected is refused.
	sc, _ := e.Store.GetScenario(ctx, "default", "default", e.Network.DefaultScenario)
	sc.Control = model.ControlSettings{Default: "example"}
	if err := e.Store.UpdateScenario(ctx, sc, sc.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(ctx, "default", "default", sc.ID, "tester", StartOptions{}); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("run without its adapter must be refused: %v", err)
	}

	var ticks, cmds atomic.Int64
	client := &cap.Client{Conn: ad, AdapterID: "example", Key: "right-key", Name: "Example", Version: "1.0.0", Logf: t.Logf}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go client.Run(cctx, func(d *cap.Describe) (cap.Episode, error) {
		ep, err := example.New(d)
		return countingEpisode{ep, &ticks, &cmds}, err
	})
	deadline := time.Now().Add(10 * time.Second)
	for _, ok := reg.Connected("example"); !ok; _, ok = reg.Connected("example") {
		if time.Now().After(deadline) {
			t.Fatal("adapter did not connect")
		}
		time.Sleep(50 * time.Millisecond)
	}

	run, err := m.Start(ctx, "default", "default", sc.ID, "tester", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitState(t, e, run.ID, model.RunCompleted, model.RunFailed)
	if done.State != model.RunCompleted {
		t.Fatalf("adapter run %s: %s", done.State, done.Error)
	}
	events, _ := e.Store.ListRunEvents(ctx, run.ID, 0)
	kinds := map[string]string{}
	for _, ev := range events {
		kinds[ev.Kind] = ev.Message
	}
	if _, ok := kinds["adapter_started"]; !ok {
		t.Fatalf("no adapter_started event: %v", kinds)
	}
	if msg, ok := kinds["adapter_fallback"]; ok {
		t.Fatalf("adapter fell back: %s", msg)
	}
	expect := int64(done.Summary.SimulatedS) - 1
	if n := ticks.Load(); n < expect {
		t.Fatalf("adapter saw %d ticks, want about %d (lockstep, 1 s interval)", n, expect)
	}
	if cmds.Load() < 10 {
		t.Fatalf("example adapter sent only %d commands", cmds.Load())
	}
	h, _ := reg.Connected("example")
	t.Logf("adapter: %d ticks, %d commands, latency %.2f ms, %d interventions; summary trips %d, mean delay %.0f s",
		ticks.Load(), cmds.Load(), h.LatencyMS, h.Interventions, done.Summary.Trips, done.Summary.MeanDelayS)
	if !strings.Contains(string(done.Manifest), "Example 1.0.0") {
		t.Fatal("run manifest should name the adapter and its version")
	}

	// The recording replays to identical commands (CTL-11 local harness).
	f, err := os.Open(filepath.Join(m.runDir(done), "outputs", "cap-example.jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, _ := gzip.NewReader(f)
	res, err := cap.Replay(gz, example.New, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Ticks < 100 || res.Different != 0 {
		t.Fatalf("replay: %+v", res)
	}
}

// slow is a built-in test strategy that stops answering for a while.
type slow struct{ n int }

func (s *slow) Start(context.Context, *cap.Describe) error { return nil }
func (s *slow) Tick(ctx context.Context, t *cap.Tick) ([]cap.Command, error) {
	s.n++
	if s.n >= 20 && s.n < 25 {
		<-ctx.Done()
		return nil, control.ErrDeadline
	}
	var out []cap.Command
	for _, it := range t.Intersections {
		if it.Mode != "adapter" {
			out = append(out, cap.Command{Intersection: it.ID, Action: cap.Hold})
		}
	}
	return out, nil
}
func (s *slow) End(context.Context, *cap.End) {}

// TestAdapterFallback: missed deadlines put intersections on their fallback
// plans; answering again returns control (CTL-10, SIG-05).
func TestAdapterFallback(t *testing.T) {
	control.Builtins["test_slow"] = func() control.Strategy { return &slow{} }
	defer delete(control.Builtins, "test_slow")
	e := testenv.Import(t)
	m, _ := manager(t, e)
	ctx := context.Background()
	sc, _ := e.Store.GetScenario(ctx, "default", "default", e.Network.DefaultScenario)
	sc.Control = model.ControlSettings{Default: "test_slow", DeadlineS: 0.1, MissedLimit: 2}
	if err := e.Store.UpdateScenario(ctx, sc, sc.Revision); err != nil {
		t.Fatal(err)
	}
	run, err := m.Start(ctx, "default", "default", sc.ID, "tester", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Minute)
	sawFallback := false
	for time.Now().Before(deadline) {
		events, _ := e.Store.ListRunEvents(ctx, run.ID, 0)
		kinds := map[string]bool{}
		for _, ev := range events {
			kinds[ev.Kind] = true
		}
		if kinds["adapter_fallback"] && !sawFallback {
			sawFallback = true
			for tl, sg := range m.Hub.Latest(run.ID).Signals {
				if sg.Mode != "fallback" && sg.Mode != "native" {
					t.Logf("signal %s mode %s right after fallback", tl, sg.Mode)
				}
			}
		}
		if kinds["adapter_recovered"] {
			if !sawFallback {
				t.Fatal("recovered without falling back")
			}
			m.Control(ctx, "default", "default", run.ID, "stop", 0, "tester")
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no fallback and recovery events")
}

// TestPythonAdapter runs the Python SDK's example adapter as a separate
// process and checks it makes the same decisions as the Go example by
// replaying its recording through the Go example.
func TestPythonAdapter(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	e := testenv.Import(t)
	m, _ := manager(t, e)
	ctx := context.Background()
	url := natsWithManifestPermissions(t)
	svc, err := nats.Connect(url, nats.UserInfo("app:traffic", "svc"), nats.CustomInboxPrefix("_INBOX.app_traffic"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	reg := &control.Registry{NC: svc, Tenant: "default", Scope: "default", Log: e.Log, HeartbeatS: 1,
		Lookup: func(ctx context.Context, tenant, id string) (*model.Adapter, string, error) {
			return e.Store.GetAdapter(ctx, tenant, id)
		}}
	reg.Start()
	m.Adapters = reg
	e.Store.SaveAdapter(ctx, &model.Adapter{ID: "example", Tenant: "default", Name: "Example", Enabled: true}, control.HashKey("py-key"))

	sdk, _ := filepath.Abs("../../sdk/python")
	cmd := exec.Command(py, "-m", "traffic_cap.example")
	cmd.Dir = sdk
	cmd.Env = append(os.Environ(), "NATS_URL="+url, "NATS_USER=app:traffic_cap_example", "NATS_PASSWORD=ad",
		"CAP_ADAPTER_ID=example", "CAP_ADAPTER_KEY=py-key")
	var logs strings.Builder
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	deadline := time.Now().Add(15 * time.Second)
	for _, ok := reg.Connected("example"); !ok; _, ok = reg.Connected("example") {
		if time.Now().After(deadline) {
			t.Fatalf("python adapter did not connect:\n%s", logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	sc, _ := e.Store.GetScenario(ctx, "default", "default", e.Network.DefaultScenario)
	sc.Control = model.ControlSettings{Default: "example"}
	e.Store.UpdateScenario(ctx, sc, sc.Revision)
	run, err := m.Start(ctx, "default", "default", sc.ID, "tester", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitState(t, e, run.ID, model.RunCompleted, model.RunFailed)
	events, _ := e.Store.ListRunEvents(ctx, run.ID, 0)
	for _, ev := range events {
		if ev.Kind == "adapter_fallback" || ev.Kind == "adapter_error" {
			t.Fatalf("%s: %s\n%s", ev.Kind, ev.Message, logs.String())
		}
	}
	if done.State != model.RunCompleted {
		t.Fatalf("python adapter run %s: %s\n%s", done.State, done.Error, logs.String())
	}
	h, _ := reg.Connected("example")
	t.Logf("python adapter: %d ticks, latency %.2f ms, %d missed", h.Ticks, h.LatencyMS, h.Missed)
	f, err := os.Open(filepath.Join(m.runDir(done), "outputs", "cap-example.jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, _ := gzip.NewReader(f)
	res, err := cap.Replay(gz, example.New, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Ticks < 100 || res.Different != 0 || res.Commands < 10 {
		t.Fatalf("Go replay of the Python run: %+v", res)
	}
	// And the Python harness replays it too.
	out, err := exec.Command(py, "-c", "import sys; sys.path.insert(0, sys.argv[1]); from traffic_cap.example import main; main(['--replay', sys.argv[2]])",
		sdk, f.Name()).CombinedOutput()
	if err != nil || !strings.Contains(string(out), " 0 ticks differ") {
		t.Fatalf("python replay: %v\n%s", err, out)
	}
}
