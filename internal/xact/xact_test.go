package xact_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"

	"traffic-studio/internal/api"
	"traffic-studio/internal/config"
	"traffic-studio/internal/files"
	"traffic-studio/internal/session"
	"traffic-studio/internal/store"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/sumotools"
	"traffic-studio/internal/xact"
)

const prefix = "xact.app.v1.default.traffic.default"

// embedded starts a NATS server with the permissions XACT grants: the
// application account, a browser limited to request subjects and its own
// inbox, and an internal account standing in for XACT's ingest worker.
func embedded(t *testing.T) *server.Server {
	opts := &server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true,
		Users: []*server.User{
			{Username: "app:traffic", Password: "app", Permissions: &server.Permissions{
				Publish:   &server.SubjectPermission{Allow: []string{"xact.internal.ingest_request.default.TRAFFIC.>", "xact.internal.delete_request.default.TRAFFIC.>"}},
				Subscribe: &server.SubjectPermission{Allow: []string{prefix + ".request.*", "_INBOX.app_traffic.>"}},
				Response:  &server.ResponsePermission{MaxMsgs: 1, Expires: time.Minute},
			}},
			{Username: "browser", Password: "b", Permissions: &server.Permissions{
				Publish:   &server.SubjectPermission{Allow: []string{prefix + ".request.*"}},
				Subscribe: &server.SubjectPermission{Allow: []string{"_INBOX.browser1.>", "_INBOX.other.>"}},
			}},
			{Username: "internal", Password: "i"},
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
	return s
}

func fakeXACT(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xact/api/v1/applications/traffic/session" {
			http.NotFound(w, r)
			return
		}
		perms := map[string]map[string]bool{
			"Bearer tok-view": {"view": true},
			"Bearer tok-eng":  {"engineer": true},
		}[r.Header.Get("Authorization")]
		if perms == nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"application_id": "traffic", "user_id": "u1", "tenant": "default", "resource": "traffic-studio",
			"permissions": perms, "expires_at": time.Now().Add(time.Hour), "inbox_prefix": "_INBOX.browser1"})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func setup(t *testing.T) (*server.Server, *nats.Conn) {
	ns := embedded(t)
	xs := fakeXACT(t)
	cfg := config.Config{Tenant: "default", Scope: "default", NATSURL: ns.ClientURL(), NATSUser: "app:traffic", NATSPassword: "app",
		XACTAPIURL: xs.URL + "/xact", MaxSessions: 1, MaxImportKM2: 25, StreamHz: 4}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(context.Background(), "sqlite:"+filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	layout := files.Layout{Root: t.TempDir()}
	tools := &sumotools.Tools{}
	sessions := session.NewManager(st, layout, tools, stream.NewHub(), log)
	svc := api.New(&api.Service{Cfg: cfg, Store: st, Layout: layout, Tools: tools, Sessions: sessions, Tickets: stream.NewTickets(), Log: log})
	nc, err := xact.Connect(cfg, log, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	l := &xact.Listener{NC: nc, Cfg: cfg, Auth: xact.NewAuthorizer(cfg.XACTAPIURL), Handle: svc.HandleNATS, Ops: svc.Operations(), Log: log}
	if err := l.Start(); err != nil {
		t.Fatal(err)
	}
	nc.Flush()
	return ns, nc
}

func call(t *testing.T, nc *nats.Conn, op, token string, payload any) xact.Response {
	t.Helper()
	p, _ := json.Marshal(payload)
	env, _ := json.Marshal(map[string]any{"version": 1, "request_id": "r-" + op + "-" + token, "session": token, "payload": json.RawMessage(p)})
	msg, err := nc.Request(prefix+".request."+op, env, 5*time.Second)
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	var res xact.Response
	if err := json.Unmarshal(msg.Data, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestOperationsOverNATS(t *testing.T) {
	ns, _ := setup(t)
	browser, err := nats.Connect(ns.ClientURL(), nats.UserInfo("browser", "b"), nats.CustomInboxPrefix("_INBOX.browser1"))
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()

	if res := call(t, browser, "list_networks", "tok-view", map[string]any{}); !res.OK {
		t.Fatalf("view user list_networks: %+v", res.Error)
	}
	if res := call(t, browser, "get_status", "tok-view", nil); !res.OK || !strings.Contains(string(mustJSON(res.Data)), `"view":true`) {
		t.Fatalf("get_status: %+v", res)
	}
	res := call(t, browser, "import_network", "tok-view", map[string]any{"name": "x"})
	if res.OK || res.Error.Code != "forbidden" {
		t.Fatalf("view user must not import: %+v", res)
	}
	res = call(t, browser, "import_network", "tok-eng", map[string]any{"name": "x", "bogus": 1})
	if res.OK || res.Error.Code != "invalid" {
		t.Fatalf("unknown payload fields must be rejected: %+v", res)
	}
	res = call(t, browser, "list_networks", "tok-bad", nil)
	if res.OK || res.Error.Code != "unauthorized" {
		t.Fatalf("invalid token: %+v", res)
	}
	// A valid token replayed from a connection whose inbox does not belong to
	// the token's browser session is refused.
	other, _ := nats.Connect(ns.ClientURL(), nats.UserInfo("browser", "b"), nats.CustomInboxPrefix("_INBOX.other"))
	defer other.Close()
	res = call(t, other, "list_networks", "tok-view", nil)
	if res.OK || res.Error.Code != "forbidden" {
		t.Fatalf("inbox mismatch must be refused: %+v", res)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestPublisherSendsOnlyChanges(t *testing.T) {
	ns, nc := setup(t)
	internal, _ := nats.Connect(ns.ClientURL(), nats.UserInfo("internal", "i"))
	defer internal.Close()
	var mu sync.Mutex
	var got []map[string]any
	internal.Subscribe("xact.internal.ingest_request.default.>", func(m *nats.Msg) {
		var ev map[string]any
		json.Unmarshal(m.Data, &ev)
		mu.Lock()
		got = append(got, ev)
		mu.Unlock()
		m.Respond([]byte(`{"status":"accepted"}`))
	})
	internal.Flush()
	p := &xact.Publisher{NC: nc, Tenant: "default"}
	ctx := context.Background()
	groups := map[string]map[string]any{"meta": {"lat": -33.9, "lon": 18.4}, "signal": {"stage": "S1"}}
	if err := p.PublishDevice(ctx, "TRAFFIC.NET.INTERSECTIONS", "MAIN_RD", groups); err != nil {
		t.Fatal(err)
	}
	if err := p.PublishDevice(ctx, "TRAFFIC.NET.INTERSECTIONS", "MAIN_RD", groups); err != nil {
		t.Fatal(err)
	}
	groups["signal"]["stage"] = "S2"
	if err := p.PublishDevice(ctx, "TRAFFIC.NET.INTERSECTIONS", "MAIN_RD", groups); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("expected 2 ingest messages (initial + change), got %d", len(got))
	}
	second := got[1]["tag_data"].(map[string]any)["Groups"].(map[string]any)
	if _, hasMeta := second["meta"]; hasMeta || second["signal"].(map[string]any)["stage"] != "S2" {
		t.Fatalf("second message should carry only the changed tag: %v", second)
	}
	if err := p.PublishDevice(ctx, "TRAFFIC.NET", "BAD.NAME", groups); err == nil {
		t.Fatal("invalid device names must be refused")
	}
}
