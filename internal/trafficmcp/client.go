// Package trafficmcp is an MCP server that lets an LLM set up a Traffic
// Studio network after an OpenStreetMap import: review it for likely
// problems, fix roads and signals, and match it to a traffic agency's
// records (intersection and detector names, signal groups and stages,
// timing and timing plans). It calls the service's REST operations; every
// write goes to the network's draft version, and publishing is a separate,
// explicit call.
package trafficmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"traffic-studio/internal/editor"
	"traffic-studio/internal/model"
)

// Client calls Traffic Studio operations over REST
// (POST {base}/api/v1/ops/{op}).
type Client struct {
	// Base is the service URL including the path prefix, for example
	// http://127.0.0.1:8094/traffic.
	Base string
	// Token is the bearer token: an XACT session token, or "dev" for a
	// service in development mode.
	Token string
	HTTP  *http.Client
}

// OpError is an error returned by an operation.
type OpError struct {
	Op      string
	Code    string
	Message string
}

func (e *OpError) Error() string { return fmt.Sprintf("%s: %s (%s)", e.Op, e.Message, e.Code) }

// Op calls an operation and decodes its data into out (when not nil).
func (c *Client) Op(ctx context.Context, op string, payload, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.Base, "/")+"/api/v1/ops/"+op, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 2 * time.Minute}
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	var env struct {
		OK    bool            `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("%s: HTTP %d: %s", op, res.StatusCode, truncate(string(raw), 300))
	}
	if !env.OK {
		if env.Error.Message == "" {
			env.Error.Message = fmt.Sprintf("HTTP %d", res.StatusCode)
		}
		return &OpError{Op: op, Code: env.Error.Code, Message: env.Error.Message}
	}
	if out != nil {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// NetworkInfo is get_network's answer.
type NetworkInfo struct {
	Network   model.Network          `json:"network"`
	Versions  []model.NetworkVersion `json:"versions"`
	Scenarios []model.Scenario       `json:"scenarios"`
}

func (c *Client) network(ctx context.Context, id string) (*NetworkInfo, error) {
	var out NetworkInfo
	if err := c.Op(ctx, "get_network", map[string]any{"id": id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// editingVersion is the version tools read and edit: the requested one, else
// the draft, else the active version.
func editingVersion(n *model.Network, requested int) int {
	switch {
	case requested > 0:
		return requested
	case n.DraftVersion > 0:
		return n.DraftVersion
	}
	return n.ActiveVersion
}

// IntersectionSummary is one row of list_intersections.
type IntersectionSummary struct {
	ID           string  `json:"id"`
	TLID         string  `json:"tl_id"`
	Name         string  `json:"name"`
	DeviceName   string  `json:"device_name"`
	ExternalRef  string  `json:"external_ref,omitempty"`
	Lon          float64 `json:"lon"`
	Lat          float64 `json:"lat"`
	Controllable bool    `json:"controllable"`
	Verified     bool    `json:"verified"`
	Stages       int     `json:"stages"`
	Detectors    int     `json:"detectors"`
	Note         string  `json:"note,omitempty"`
}

func (c *Client) intersections(ctx context.Context, networkID string, version int) ([]IntersectionSummary, error) {
	var out struct {
		Intersections []IntersectionSummary `json:"intersections"`
	}
	err := c.Op(ctx, "list_intersections", map[string]any{"network_id": networkID, "version": version}, &out)
	return out.Intersections, err
}

func (c *Client) intersection(ctx context.Context, networkID string, version int, id string) (*model.Intersection, error) {
	var out model.Intersection
	if err := c.Op(ctx, "get_intersection", map[string]any{"network_id": networkID, "version": version, "id": id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Details is intersection_details' answer.
type Details struct {
	Approaches []editor.Approach `json:"approaches"`
	Problems   []string          `json:"problems"`
	Plans      []map[string]any  `json:"plans"`
	Conflicts  [][2]int          `json:"conflicts"`
	// GroupConflicts lists, per signal group, the groups it conflicts with.
	GroupConflicts map[string]map[string]bool `json:"group_conflicts"`
}

func (c *Client) details(ctx context.Context, networkID string, version int, id string) (*Details, error) {
	var out Details
	if err := c.Op(ctx, "intersection_details", map[string]any{"network_id": networkID, "version": version, "id": id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// EditResult is edit_intersections' answer.
type EditResult struct {
	DryRun        bool                 `json:"dry_run"`
	Valid         bool                 `json:"valid"`
	Previews      []editor.Preview     `json:"previews"`
	Intersections []model.Intersection `json:"intersections"`
	DraftVersion  int                  `json:"draft_version"`
}

func (c *Client) editIntersections(ctx context.Context, networkID string, edits []model.Intersection, dryRun bool) (*EditResult, error) {
	var out EditResult
	if err := c.Op(ctx, "edit_intersections", map[string]any{"network_id": networkID, "intersections": edits, "dry_run": dryRun}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
