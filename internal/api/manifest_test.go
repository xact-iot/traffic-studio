package api

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// TestManifestMatchesService keeps plugins/applications/traffic.json in step
// with the operations the service implements, and checks the service account
// subjects follow XACT's application subject rules.
func TestManifestMatchesService(t *testing.T) {
	raw, err := os.ReadFile("../../plugins/applications/traffic.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		ID         string   `json:"id"`
		Name       string   `json:"name"`
		Widgets    []string `json:"widgets"`
		Operations []string `json:"operations"`
		Resource   struct {
			ID          string `json:"id"`
			Description string `json:"description"`
			Permissions []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"permissions"`
		} `json:"resource"`
		Services []struct {
			Username    string   `json:"username"`
			PasswordEnv string   `json:"password_env"`
			Publish     []string `json:"publish"`
			Subscribe   []string `json:"subscribe"`
		} `json:"services"`
		HTTP *struct {
			Prefix         string   `json:"prefix"`
			Upstream       string   `json:"upstream"`
			MaxBodyMB      int      `json:"max_body_mb"`
			TimeoutSeconds int      `json:"timeout_seconds"`
			WebSocketPaths []string `json:"websocket_paths"`
		} `json:"http"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields() // XACT's loader rejects unknown fields
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	svc := New(&Service{})
	ops := svc.Operations()
	got := append([]string(nil), m.Operations...)
	slices.Sort(got)
	if !slices.Equal(got, ops) {
		t.Fatalf("manifest operations\n%v\nservice operations\n%v", got, ops)
	}
	wantWidgets := []string{"traffic-studio", "traffic-intersection-status", "traffic-corridor-time", "traffic-network-kpis", "traffic-time-space"}
	if m.ID != "traffic" || m.Resource.ID != "traffic-studio" || !slices.Equal(m.Widgets, wantWidgets) {
		t.Fatalf("identity: %+v", m)
	}
	// The proxy forwards /xact/traffic/* to the service's /traffic/*; uploads
	// need room for TRAFFIC_MAX_UPLOAD_MB (200) and the live socket is /ws.
	if m.HTTP == nil || m.HTTP.Prefix != "traffic" || m.HTTP.MaxBodyMB < 200 || !slices.Equal(m.HTTP.WebSocketPaths, []string{"/ws"}) {
		t.Fatalf("http block: %+v", m.HTTP)
	}
	var perms []string
	for _, p := range m.Resource.Permissions {
		perms = append(perms, p.Name)
	}
	for p := range permRank {
		if !slices.Contains(perms, p) {
			t.Errorf("manifest lacks permission %s", p)
		}
	}
	// The service account: RTDB ingest, its operations, adapter ingest (CAP
	// hello/heartbeat) and tick requests to adapters (CTL-06).
	p := "xact.app.v1.default.traffic.default"
	allowedPub := map[string]bool{"xact.internal.ingest_request.default.TRAFFIC.>": true, "xact.internal.delete_request.default.TRAFFIC.>": true, p + ".request.*": true, "xact.internal.event_request.default.traffic": true}
	allowedSub := map[string]bool{p + ".request.*": true, p + ".ingest.*": true, "_INBOX.app_traffic.>": true}
	for _, s := range m.Services {
		if s.Username != "app:traffic" {
			// Adapter accounts may only reach their own subjects.
			id := strings.TrimPrefix(s.Username, "app:traffic_cap_")
			if !slices.Equal(s.Publish, []string{p + ".ingest." + id}) || !slices.Equal(s.Subscribe, []string{p + ".request.ctl_" + id, "_INBOX.app_traffic_cap_" + id + ".>"}) {
				t.Errorf("adapter account %s: %v %v", s.Username, s.Publish, s.Subscribe)
			}
			continue
		}
		for _, sub := range s.Publish {
			if !allowedPub[sub] {
				t.Errorf("unexpected publish subject %s", sub)
			}
		}
		for _, sub := range s.Subscribe {
			if !allowedSub[sub] {
				t.Errorf("unexpected subscribe subject %s", sub)
			}
		}
	}
}
