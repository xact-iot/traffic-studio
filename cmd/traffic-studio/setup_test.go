package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newRelease lays out an unpacked release inside a fresh XACT directory,
// as the release archive does, and isolates the settings setup reads.
func newRelease(t *testing.T, xactEnv string) *setup {
	t.Helper()
	for _, k := range []string{"NATS_URL", "NATS_USER", "NATS_PASSWORD", "NATS_CREDS_FILE", "XACT_TENANT", "XACT_SCOPE",
		"XACT_ZONE", "XACT_API_URL", "TRAFFIC_LISTEN_ADDR", "TRAFFIC_DATABASE_URL", "TRAFFIC_DATA_DIR", "TRAFFIC_MAX_UPLOAD_MB",
		"TRAFFIC_ALLOWED_ORIGINS", "TRAFFIC_ENVIRONMENT", "TRAFFIC_DEV_MODE"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	xact := t.TempDir()
	svc := filepath.Join(xact, "traffic-studio")
	copyFile(t, "../../.env.example", filepath.Join(svc, ".env.example"))
	copyFile(t, "../../plugins/applications/traffic.json", filepath.Join(svc, "plugins", "applications", "traffic.json"))
	copyFile(t, "../../plugins/widgets/traffic-studio/traffic-studio.js", filepath.Join(svc, "plugins", "widgets", "traffic-studio.js"))
	copyFile(t, "../../plugins/map-layer/traffic-live.js", filepath.Join(svc, "plugins", "map-layer", "traffic-live.js"))
	if err := os.WriteFile(filepath.Join(xact, ".env"), []byte(xactEnv), 0o600); err != nil {
		t.Fatal(err)
	}
	return &setup{svcDir: svc, xactDir: xact, out: io.Discard, now: time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func envOf(t *testing.T, path string) map[string]string {
	t.Helper()
	m, err := readEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSetupFreshInstall(t *testing.T) {
	s := newRelease(t, "PLUGIN_DIR=./plugins\nAPI_PORT=8081\nNATS_HOST=0.0.0.0\n")
	if err := s.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	svcEnv := envOf(t, filepath.Join(s.svcDir, ".env"))
	xactEnv := envOf(t, filepath.Join(s.xactDir, ".env"))
	if pw := svcEnv["NATS_PASSWORD"]; len(pw) < 32 || pw != xactEnv[natsPasswordEnv] {
		t.Fatalf("passwords: service %q, XACT %q", pw, xactEnv[natsPasswordEnv])
	}
	if svcEnv["XACT_API_URL"] != "http://127.0.0.1:8081/xact" || svcEnv["NATS_URL"] != "nats://127.0.0.1:4222" {
		t.Fatalf("service .env: %v", svcEnv)
	}
	if st, _ := os.Stat(filepath.Join(s.svcDir, ".env")); st.Mode().Perm() != 0o600 {
		t.Fatalf(".env mode %v", st.Mode())
	}
	// With the default settings the installed manifest is the repository's.
	want, _ := os.ReadFile("../../plugins/applications/traffic.json")
	got, err := os.ReadFile(filepath.Join(s.xactDir, "plugins", "applications", "traffic.json"))
	if err != nil || string(got) != string(want) {
		t.Fatalf("manifest differs from the repository's:\n%s", got)
	}
	for _, f := range []string{"widgets/traffic-studio.js", "map-layer/traffic-live.js"} {
		if _, err := os.Stat(filepath.Join(s.xactDir, "plugins", f)); err != nil {
			t.Fatal(err)
		}
	}
	if !s.restartXACT {
		t.Fatal("XACT restart not requested")
	}

	// A second run changes nothing.
	again := &setup{svcDir: s.svcDir, xactDir: s.xactDir, out: io.Discard, now: s.now}
	if err := again.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if again.restartXACT || envOf(t, filepath.Join(s.svcDir, ".env"))["NATS_PASSWORD"] != svcEnv["NATS_PASSWORD"] {
		t.Fatal("second run changed the installation")
	}
}

func TestSetupUpgradeKeepsAdaptersAndXACTPassword(t *testing.T) {
	s := newRelease(t, "TRAFFIC_NATS_PASSWORD=from-xact\nTRAFFIC_CTL_A_PASSWORD=x\n")
	// An earlier installation: a service .env for another tenant and scope,
	// and a manifest with an adapter account added by the operator.
	env := "NATS_PASSWORD=old\nXACT_TENANT=acme\nXACT_SCOPE=city\nXACT_ZONE=north\nTRAFFIC_LISTEN_ADDR=127.0.0.1:9000\nTRAFFIC_MAX_UPLOAD_MB=500\n"
	if err := os.WriteFile(filepath.Join(s.svcDir, ".env"), []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	var m manifest
	b, _ := os.ReadFile("../../plugins/applications/traffic.json")
	json.Unmarshal(b, &m)
	m.Services = append(m.Services, natsService{Username: "app:traffic_cap_a", PasswordEnv: "TRAFFIC_CTL_A_PASSWORD",
		Publish: []string{"x"}, Subscribe: []string{"y"}})
	b, _ = json.MarshalIndent(m, "", "  ")
	path := filepath.Join(s.xactDir, "plugins", "applications", "traffic.json")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, b, 0o644)

	if err := s.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pw := envOf(t, filepath.Join(s.svcDir, ".env"))["NATS_PASSWORD"]; pw != "from-xact" {
		t.Fatalf("service password %q, want XACT's", pw)
	}
	b, _ = os.ReadFile(path)
	var got manifest
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Services) != 2 || got.Services[1].Username != "app:traffic_cap_a" {
		t.Fatalf("services: %+v", got.Services)
	}
	sub := strings.Join(append(got.Services[0].Publish, got.Services[0].Subscribe...), " ")
	for _, want := range []string{"ingest_request.acme.zone.north.TRAFFIC.>", "xact.app.v1.acme.traffic.city.request.*", "event_request.acme.traffic"} {
		if !strings.Contains(sub, want) {
			t.Fatalf("subjects %s lack %s", sub, want)
		}
	}
	if got.HTTP.Upstream != "http://127.0.0.1:9000" || got.HTTP.MaxBodyMB != 510 {
		t.Fatalf("http: %+v", got.HTTP)
	}
	if backups, _ := filepath.Glob(filepath.Join(s.svcDir, "install-backups", "traffic.json.*")); len(backups) != 1 {
		t.Fatalf("manifest backups: %v", backups)
	}
}

func TestSetupNeedsXACT(t *testing.T) {
	s := newRelease(t, "")
	os.Remove(filepath.Join(s.xactDir, ".env"))
	if err := s.run(context.Background()); err == nil || !strings.Contains(err.Error(), "XACT's .env was not found") {
		t.Fatalf("err = %v", err)
	}
}

func TestEnvFile(t *testing.T) {
	for line, want := range map[string][2]string{
		"A=1":              {"A", "1"},
		"export B = \"x\"": {"B", "x"},
		"C='a b'":          {"C", "a b"},
		"D=x=y":            {"D", "x=y"},
	} {
		k, v, ok := envLine(line)
		if !ok || k != want[0] || v != want[1] {
			t.Errorf("%q: %q %q %v", line, k, v, ok)
		}
	}
	for _, line := range []string{"", "# A=1", "no equals"} {
		if _, _, ok := envLine(line); ok {
			t.Errorf("%q parsed", line)
		}
	}
	if got := setEnvValue("# A=0\nA=1\nB=2", "A", "9"); got != "# A=0\nA=9\nB=2" {
		t.Errorf("replace: %q", got)
	}
	if got := setEnvValue("B=2", "A", "9"); got != "B=2\nA=9\n" {
		t.Errorf("append: %q", got)
	}
	if got := setEnvValue("A=1\r\nB=2\r\n", "A", "9"); got != "A=9\r\nB=2\r\n" {
		t.Errorf("replace CRLF: %q", got)
	}
	if got := setEnvValue("B=2\r\n", "A", "9"); got != "B=2\r\nA=9\r\n" {
		t.Errorf("append CRLF: %q", got)
	}
}
