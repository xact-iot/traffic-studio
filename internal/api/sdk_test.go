package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"traffic-studio/internal/config"
	"traffic-studio/internal/control"
	"traffic-studio/internal/model"
	"traffic-studio/internal/session"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/testenv"
)

const sdkScript = `
import json, sys
sys.path.insert(0, sys.argv[1])
from traffic_studio import Studio
from traffic_studio.gym import TrafficSignalEnv
base, scenario, nats_url = sys.argv[2], sys.argv[3], sys.argv[4]
st = Studio(base, "dev", timeout=120)
out = {}

env = TrafficSignalEnv(st, scenario, "rl", "rl-key", nats_url=nats_url, nats_user="app:traffic_cap_rl",
                       nats_password="rl", reward="queue", max_steps=30)
obs, info = env.reset(seed=3)
out["obs_size"] = len(obs)
out["actions"] = list(env.action_space.nvec)
rewards, truncated, steps = [], False, 0
while not truncated:
    obs, r, term, truncated, info = env.step(env.action_space.sample())
    rewards.append(r); steps += 1
    assert env.observation_space.contains(obs), "observation outside the space"
    if term:
        break
out["steps"], out["reward_sum"], out["first_run"] = steps, sum(rewards), info.get("run_id")
obs, info = env.reset()
obs, r, term, trunc, info = env.step([0] * len(env.sites))
out["second_run"] = info.get("run_id")
env.close()

b = st.queue_comparison(scenario, variants=[{"name": "Max pressure", "control": {"default": "max_pressure"}}], seeds=[1])
b = st.wait_batch(b["id"], timeout_s=600, poll_s=1)
out["batch_state"] = b["state"]
cmp = st.comparison_frame(b["id"])
out["comparison_rows"] = len(cmp)
out["delay"] = {r["variant"]: r["mean"] for r in cmp if r["measure"] == "mean_delay_s"}
runs = st.runs_frame(b["id"])
out["runs"] = [(r["variant"], r.get("mean_delay_s")) for r in runs]
ser = st.series_frame(runs[0]["run_id"])
out["series_rows"] = len(ser)
out["export_rows"] = len(st.export_frame(runs[0]["run_id"], "network"))
out["pdf"] = st.report_pdf(batch_id=b["id"])[:4].decode()
try:
    st.op("no_such_op")
except Exception as e:
    out["error_code"] = getattr(e, "code", "")
print(json.dumps(out))
`

// TestPythonSDK runs the Python SDK against the REST endpoint: the
// Gymnasium environment trains through CAP for a few steps (CTL-16), then
// the helpers queue a comparison batch, wait and read the results as rows
// (API-03).
func TestPythonSDK(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	e := testenv.Import(t)
	ctx := context.Background()
	p := "xact.app.v1.default.traffic.default"
	ns, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true,
		Users: []*server.User{
			{Username: "app:traffic", Password: "svc", Permissions: &server.Permissions{
				Publish:   &server.SubjectPermission{Allow: []string{"xact.internal.ingest_request.default.TRAFFIC.>", p + ".request.*"}},
				Subscribe: &server.SubjectPermission{Allow: []string{p + ".request.*", p + ".ingest.*", "_INBOX.app_traffic.>"}},
				Response:  &server.ResponsePermission{MaxMsgs: 1, Expires: 30 * time.Second},
			}},
			{Username: "app:traffic_cap_rl", Password: "rl", Permissions: &server.Permissions{
				Publish:   &server.SubjectPermission{Allow: []string{p + ".ingest.rl"}},
				Subscribe: &server.SubjectPermission{Allow: []string{p + ".request.ctl_rl", "_INBOX.app_traffic_cap_rl.>"}},
				Response:  &server.ResponsePermission{MaxMsgs: 1, Expires: 2 * time.Minute},
			}},
		}})
	if err != nil {
		t.Fatal(err)
	}
	go ns.Start()
	if !ns.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats not ready")
	}
	defer ns.Shutdown()
	nc, err := nats.Connect(ns.ClientURL(), nats.UserInfo("app:traffic", "svc"), nats.CustomInboxPrefix("_INBOX.app_traffic"))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	reg := &control.Registry{NC: nc, Tenant: "default", Scope: "default", Log: e.Log, HeartbeatS: 2,
		Lookup: func(ctx context.Context, tenant, id string) (*model.Adapter, string, error) { return e.Store.GetAdapter(ctx, tenant, id) }}
	if err := reg.Start(); err != nil {
		t.Fatal(err)
	}
	e.Store.SaveAdapter(ctx, &model.Adapter{ID: "rl", Tenant: "default", Name: "RL", Enabled: true}, control.HashKey("rl-key"))
	sessions := session.NewManager(e.Store, e.Layout, e.Tools, stream.NewHub(), e.Log)
	sessions.Adapters = reg
	t.Cleanup(func() { sessions.Shutdown(context.Background()) })
	if err := sessions.StartBatches(ctx, 2); err != nil {
		t.Fatal(err)
	}
	svc := New(&Service{Cfg: config.Config{Tenant: "default", Scope: "default", DevMode: true, BatchWorkers: 2, MaxSessions: 4},
		Store: e.Store, Layout: e.Layout, Tools: e.Tools, Sessions: sessions, Adapters: reg, Log: e.Log, Version: "test"})
	srv := httptest.NewServer(svc.Handler(HTTPDeps{}))
	defer srv.Close()

	script := filepath.Join(t.TempDir(), "sdk_check.py")
	os.WriteFile(script, []byte(sdkScript), 0o644)
	sdk, _ := filepath.Abs("../../sdk/python")
	cmd := exec.Command(py, "-I", script, sdk, srv.URL+"/traffic", e.Network.DefaultScenario, ns.ClientURL())
	var stderr strings.Builder
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, stderr.String())
	}
	var out struct {
		ObsSize        int                `json:"obs_size"`
		Actions        []int              `json:"actions"`
		Steps          int                `json:"steps"`
		RewardSum      float64            `json:"reward_sum"`
		FirstRun       string             `json:"first_run"`
		SecondRun      string             `json:"second_run"`
		BatchState     string             `json:"batch_state"`
		ComparisonRows int                `json:"comparison_rows"`
		Delay          map[string]float64 `json:"delay"`
		Runs           [][]any            `json:"runs"`
		SeriesRows     int                `json:"series_rows"`
		ExportRows     int                `json:"export_rows"`
		PDF            string             `json:"pdf"`
		ErrorCode      string             `json:"error_code"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%v: %s\n%s", err, raw, stderr.String())
	}
	t.Logf("%+v", out)
	if out.Steps != 30 || out.ObsSize == 0 || len(out.Actions) == 0 || out.FirstRun == "" || out.SecondRun == out.FirstRun {
		t.Fatalf("environment: %+v", out)
	}
	if out.BatchState != "completed" || out.ComparisonRows == 0 || len(out.Delay) != 2 || out.SeriesRows == 0 || out.ExportRows == 0 || out.PDF != "%PDF" {
		t.Fatalf("helpers: %+v", out)
	}
	if out.ErrorCode != "invalid" {
		t.Fatalf("error code %q", out.ErrorCode)
	}
	// The training runs were stopped, not left running.
	time.Sleep(time.Second)
	for _, st := range sessions.Active("default", "default") {
		if st.State == "running" {
			t.Fatalf("run %s still running", st.RunID)
		}
	}
}
