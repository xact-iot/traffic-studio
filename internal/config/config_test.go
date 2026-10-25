package config

import (
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	c, err := load(env(map[string]string{"NATS_PASSWORD": "x"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.ListenAddr != "127.0.0.1:8093" || c.Tenant != "default" || c.StreamHz != 4 || c.MaxImportKM2 != 25 {
		t.Fatalf("unexpected defaults: %+v", c)
	}
	if len(c.AllowedOrigins) != 2 || c.AllowedOrigins[0] != "http://127.0.0.1:8080" || c.AllowedOrigins[1] != "http://localhost:8080" {
		t.Fatalf("allowed origins default from XACT_API_URL, got %v", c.AllowedOrigins)
	}
	if c.SubjectPrefix() != "xact.app.v1.default.traffic.default" {
		t.Fatal(c.SubjectPrefix())
	}
}

func TestDevModeGuards(t *testing.T) {
	_, err := load(env(map[string]string{"TRAFFIC_DEV_MODE": "true", "NATS_PASSWORD": "x"}))
	if err == nil || !strings.Contains(err.Error(), "TRAFFIC_ENVIRONMENT=development") {
		t.Fatalf("dev mode must require development environment, got %v", err)
	}
	_, err = load(env(map[string]string{"TRAFFIC_DEV_MODE": "true", "TRAFFIC_ENVIRONMENT": "development", "TRAFFIC_LISTEN_ADDR": "0.0.0.0:8093"}))
	if err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("dev mode must require loopback, got %v", err)
	}
	c, err := load(env(map[string]string{"TRAFFIC_DEV_MODE": "true", "TRAFFIC_ENVIRONMENT": "development"}))
	if err != nil || !c.DevMode {
		t.Fatalf("dev mode on loopback in development should work: %v", err)
	}
}

func TestValidation(t *testing.T) {
	_, err := load(env(map[string]string{"NATS_PASSWORD": "x", "XACT_TENANT": "a.b", "NATS_USER": "internal", "TRAFFIC_STREAM_HZ": "99", "TRAFFIC_OVERPASS_URL": "http://insecure"}))
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, want := range []string{"XACT_TENANT", "NATS_USER", "TRAFFIC_STREAM_HZ", "https"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %s in %v", want, err)
		}
	}
	if _, err := load(env(map[string]string{})); err == nil || !strings.Contains(err.Error(), "NATS_PASSWORD") {
		t.Fatalf("password required outside dev mode: %v", err)
	}
	if _, err := load(env(map[string]string{"NATS_PASSWORD": "x", "TRAFFIC_PUBLIC_WS_URL": "ws://host/ws"})); err == nil {
		t.Fatal("plain ws must be refused in production")
	}
}
