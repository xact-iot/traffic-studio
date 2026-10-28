package main

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"traffic-studio/internal/api"
	"traffic-studio/internal/config"
	"traffic-studio/internal/files"
	"traffic-studio/internal/store"
)

// TestStdio builds the command and talks MCP to it over stdio, against a
// development service with an empty store.
func TestStdio(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "traffic-mcp")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite:"+filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := api.New(&api.Service{Cfg: config.Config{Tenant: "default", Scope: "default", DevMode: true}, Store: st,
		Layout: files.Layout{Root: filepath.Join(dir, "data")}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	srv := httptest.NewServer(svc.Handler(api.HTTPDeps{}))
	defer srv.Close()

	cmd := exec.Command(bin, "-url", srv.URL+"/traffic")
	cmd.Env = append(os.Environ(), "TRAFFIC_TOKEN=dev")
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if init := cs.InitializeResult(); init.ServerInfo.Name != "traffic-studio" || init.Instructions == "" {
		t.Fatalf("initialize: %+v", init)
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) < 18 {
		t.Fatalf("tools: %v %v", err, tools)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_networks", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("list_networks: %v %+v", err, res)
	}
	if m, _ := res.StructuredContent.(map[string]any); m == nil || len(m["networks"].([]any)) != 0 {
		t.Fatalf("networks: %v", res.StructuredContent)
	}
	// Service errors come back as tool errors, not protocol errors.
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "network_status", Arguments: map[string]any{"network_id": "01a182de-0e7d-71a0-8bd1-e7b1018e2f87"}})
	if err != nil || !res.IsError {
		t.Fatalf("unknown network: %v %+v", err, res)
	}
}
