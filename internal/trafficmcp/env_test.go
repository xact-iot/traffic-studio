package trafficmcp

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"traffic-studio/internal/api"
	"traffic-studio/internal/config"
	"traffic-studio/internal/model"
	"traffic-studio/internal/session"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/testenv"
)

// capeTown imports the Cape Town CBD extract, serves it with a development
// Traffic Studio service and connects an MCP client session to the MCP
// server over in-memory transports.
func capeTown(t *testing.T) (*testenv.Env, *mcp.ClientSession) {
	t.Helper()
	testenv.Tools(t)
	f, err := os.Open("../../testdata/networks/capetown-cbd/source.osm.xml.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	osmPath := filepath.Join(t.TempDir(), "capetown.osm.xml")
	out, _ := os.Create(osmPath)
	if _, err := io.Copy(out, gz); err != nil {
		t.Fatal(err)
	}
	out.Close()
	var feature struct {
		Geometry struct {
			Coordinates [][][2]float64 `json:"coordinates"`
		} `json:"geometry"`
	}
	raw, _ := os.ReadFile("../../testdata/networks/capetown-cbd/area.geojson")
	if err := json.Unmarshal(raw, &feature); err != nil {
		t.Fatal(err)
	}
	var area model.Area
	areaJSON, _ := json.Marshal(map[string]any{"type": "polygon", "coordinates": feature.Geometry.Coordinates[0]})
	json.Unmarshal(areaJSON, &area)
	e := testenv.ImportOSM(t, "Cape Town CBD", osmPath, area)

	sessions := session.NewManager(e.Store, e.Layout, e.Tools, stream.NewHub(), e.Log)
	t.Cleanup(func() { sessions.Shutdown(context.Background()) })
	svc := api.New(&api.Service{Cfg: config.Config{Tenant: "default", Scope: "default", DevMode: true}, Store: e.Store, Layout: e.Layout, Tools: e.Tools, Sessions: sessions, Log: e.Log, Version: "test"})
	srv := httptest.NewServer(svc.Handler(api.HTTPDeps{}))
	t.Cleanup(srv.Close)

	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	server := NewServer(&Client{Base: srv.URL + "/traffic", Token: "dev"})
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return e, cs
}

// callTool calls a tool and decodes its structured result.
func callTool(t *testing.T, cs *mcp.ClientSession, name string, args any, out any) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		msg := ""
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				msg += tc.Text
			}
		}
		t.Fatalf("%s failed: %s", name, msg)
	}
	if out != nil {
		raw, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s: %v: %s", name, err, raw)
		}
	}
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return out
}
