package trafficmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"traffic-studio/internal/editor"
	"traffic-studio/internal/model"
)

// Version is reported to MCP clients.
const Version = "0.1.0"

const instructions = `Traffic Studio network setup. Use these tools after a network has been imported from OpenStreetMap to check it, fix it and match it to a traffic agency's records.

Workflow:
1. list_networks, then network_status and review_network to see what needs attention.
2. Normalise the agency's files yourself (CSV, spreadsheets, text tables, JSON...) into the tools' input formats; the tools do the matching, not the parsing.
3. match_intersections to see how agency intersections match the network; rename_intersections to give intersections the agency's IDs (external reference) and names; rename_detectors for detectors.
4. compare_lanes and patch_roads for lane counts, turns and one-way errors; update_signal_settings for signal groups, stages, intergreens and timing; import_timing_plans for plans and schedules; add_missing_detectors where approaches lack detectors.
5. network_status shows the draft's changes; publish_draft only when the user asks to publish.

Rules: every write goes to the network's draft version, never to the published version. Bulk tools preview by default (apply: false) and report what would change, what did not match and what the service would reject; call again with apply: true to save. Never guess an ambiguous or unmatched agency row: report it, or resolve it with overrides the user confirms. Publishing (publish_draft) and discarding (discard_draft) are explicit and need confirm: true.`

// Server holds the Traffic Studio client.
type Server struct {
	C *Client
}

// NewServer returns the MCP server with its tools.
func NewServer(c *Client) *mcp.Server {
	s := &Server{C: c}
	srv := mcp.NewServer(&mcp.Implementation{Name: "traffic-studio", Title: "Traffic Studio network setup", Version: Version}, &mcp.ServerOptions{Instructions: instructions})
	tool := func(name, title, desc string, readOnly bool) *mcp.Tool {
		t := &mcp.Tool{Name: name, Title: title, Description: desc, Annotations: &mcp.ToolAnnotations{Title: title, ReadOnlyHint: readOnly}}
		if !readOnly {
			f := false
			t.Annotations.DestructiveHint = &f
		}
		return t
	}
	mcp.AddTool(srv, tool("list_networks", "List networks", "Lists the networks with their active (published) and draft versions.", true), s.listNetworks)
	mcp.AddTool(srv, tool("network_status", "Network status", "Shows a network's versions, the draft's changes and differences from the published version, its health counts and which version each scenario runs.", true), s.networkStatus)
	mcp.AddTool(srv, tool("list_intersections", "List intersections", "Lists a network's signalised intersections (ID, TL ID, name, agency reference, position, whether converted and reviewed). Reads the draft when there is one.", true), s.listIntersections)
	mcp.AddTool(srv, tool("get_intersection", "Get intersection", "Returns an intersection's full configuration (movements, signal groups, stages, plans, schedule, intergreens, detectors, timing) with its approaches (street, direction of travel, lanes numbered from the kerb, turns, groups and detectors per lane), validation problems and each plan's cycle and interstages.", true), s.getIntersection)
	mcp.AddTool(srv, tool("review_network", "Review network", "Checks the network for likely problems: signals near the area boundary rather than well inside it, approaches cut by the boundary, dead ends inside the area, one-way inconsistencies, lanes without turns, signals not converted or not reviewed, missing detectors, intergreens shorter than amber plus all-red, timing below the region minimums, invalid intersections and signals close enough to share a controller. Findings with an obvious fix carry it (a road patch for patch_roads, or detectors for add_missing_detectors).", true), s.reviewNetwork)
	mcp.AddTool(srv, tool("get_road", "Get road", "Describes a road edge: name, lanes, speed, priority, its turns and the junction it leads to.", true), s.getRoad)
	mcp.AddTool(srv, tool("match_intersections", "Match agency intersections", "Matches agency intersection rows to the network's intersections by name (fuzzy: street order, 'St'/'Street', case and punctuation do not matter), using agency coordinates only to break ties and to reject distant matches. Reports matched, ambiguous and unmatched rows and intersections the agency data does not cover. Changes nothing.", true), s.matchIntersections)
	mcp.AddTool(srv, tool("rename_intersections", "Rename intersections", "Gives matched intersections the agency's ID (stored as the external reference, also accepted wherever an intersection is asked for) and, unless set_name is false, the agency's name. Only clear matches and overrides are renamed; ambiguous and unmatched rows are reported. Previews unless apply is true; saves into the draft.", false), s.renameIntersections)
	mcp.AddTool(srv, tool("rename_detectors", "Rename detectors", "Renames detectors to the agency's IDs. Each row names the intersection and finds the detector by Traffic Studio ID, by approach, lane from the kerb and purpose, or by position. Previews unless apply is true; saves into the draft.", false), s.renameDetectors)
	mcp.AddTool(srv, tool("update_signal_settings", "Update signal settings", "Sets intersections' signal groups, stages, intergreens and timing (amber, all-red, red-amber, minimum and maximum greens, pedestrian walk and clearance) to the agency's allocations, and optionally plans and schedule. Groups can rename current groups (existing) or be built from movements (approach and turns). Validated by the service, which rejects stages giving conflicting movements protected green, movements without a group and bad timing. Previews unless apply is true; saves into the draft.", false), s.updateSignalSettings)
	mcp.AddTool(srv, tool("import_timing_plans", "Import timing plans", "Imports the agency's fixed-time plans (stage sequence with greens or splits, cycle, offset) and the time-of-day schedule. Splits are converted to greens with the intersection's interstage times, and the agency's cycle is checked against greens plus interstages. Replaces each listed intersection's plans unless keep_other_plans. Previews unless apply is true; saves into the draft.", false), s.importTimingPlans)
	mcp.AddTool(srv, tool("compare_lanes", "Compare lanes", "Compares approaches' lane counts and per-lane turns with the agency's records and proposes a road patch (lane counts, turns to add or remove) for patch_roads. Changes nothing.", true), s.compareLanes)
	mcp.AddTool(srv, tool("patch_roads", "Patch roads", "Edits roads in the draft with netconvert: lane counts, speeds, names, priorities, lane widths and permitted vehicles, junction control (traffic_light, priority, right_before_left, allway_stop, priority_stop; tl_cluster joins junctions into one signal), turns (connections to add or delete) and removing an edge (delete: true, for a wrong direction of a one-way street). A missing direction cannot be added: fix OpenStreetMap and refresh instead. Previews the current state unless apply is true; applying regenerates the draft network (signals whose movements change are regenerated and need review).", false), s.patchRoads)
	mcp.AddTool(srv, tool("add_missing_detectors", "Add missing detectors", "Adds stop-line and advance detectors, placed as the import does, to approach lanes that have no stop-line detector. Previews unless apply is true; saves into the draft.", false), s.addMissingDetectors)
	mcp.AddTool(srv, tool("set_reviewed", "Mark reviewed", "Marks intersections as reviewed (verified against the agency's records) or not. Previews unless apply is true; saves into the draft.", false), s.setReviewed)
	mcp.AddTool(srv, tool("edit_intersection", "Edit intersection", "Saves a complete intersection object (as returned by get_intersection, edited) into the draft, for changes the other tools do not cover. Previews unless apply is true.", false), s.editIntersection)
	mcp.AddTool(srv, tool("discard_draft", "Discard draft", "Deletes the network's draft version and every change in it. Needs confirm: true; ask the user first.", false), s.discardDraft)
	mcp.AddTool(srv, tool("publish_draft", "Publish draft", "Publishes the draft as the network's new active version. Only when the user asks; needs confirm: true. move_scenarios moves scenarios on the previous version to the new one.", false), s.publishDraft)
	return srv
}

type networkIn struct {
	NetworkID string `json:"network_id" jsonschema:"the network's ID (from list_networks)"`
}

type versionIn struct {
	NetworkID string `json:"network_id" jsonschema:"the network's ID (from list_networks)"`
	Version   int    `json:"version,omitempty" jsonschema:"version number; default: the draft when there is one, else the published version"`
}

// netCtx is a network loaded for a tool call.
type netCtx struct {
	s       *Server
	info    *NetworkInfo
	version int
	inters  []IntersectionSummary
	full    map[string]*model.Intersection
	aps     map[string][]editor.Approach
}

func (s *Server) load(ctx context.Context, networkID string, version int) (*netCtx, error) {
	info, err := s.C.network(ctx, networkID)
	if err != nil {
		return nil, err
	}
	nc := &netCtx{s: s, info: info, version: editingVersion(&info.Network, version), full: map[string]*model.Intersection{}, aps: map[string][]editor.Approach{}}
	if nc.version == 0 {
		return nil, fmt.Errorf("network %s has no version yet (still importing?)", info.Network.Name)
	}
	if nc.inters, err = s.C.intersections(ctx, networkID, nc.version); err != nil {
		return nil, err
	}
	return nc, nil
}

func (nc *netCtx) id() string { return nc.info.Network.ID }

func (nc *netCtx) timing() model.TimingDefaults {
	if p, ok := model.Profiles[nc.info.Network.Region]; ok {
		return p.Timing
	}
	return model.Profiles[model.DefaultProfileID].Timing
}

// intersection returns an intersection with its approaches, by any
// reference resolveIntersection accepts.
func (nc *netCtx) intersection(ctx context.Context, ref string) (*model.Intersection, []editor.Approach, error) {
	sum, err := resolveIntersection(ref, nc.inters)
	if err != nil {
		return nil, nil, err
	}
	if in := nc.full[sum.ID]; in != nil {
		return in, nc.aps[sum.ID], nil
	}
	in, err := nc.s.C.intersection(ctx, nc.id(), nc.version, sum.ID)
	if err != nil {
		return nil, nil, err
	}
	var aps []editor.Approach
	if len(in.Links) > 0 {
		d, err := nc.s.C.details(ctx, nc.id(), nc.version, in.ID)
		if err != nil {
			return nil, nil, err
		}
		aps = d.Approaches
	}
	nc.full[in.ID], nc.aps[in.ID] = in, aps
	return in, aps, nil
}

// ---- Commit: preview, then apply ----

// IntersectionChange is one intersection in a preview or an applied change.
type IntersectionChange struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Changes  []string `json:"changes"`
	Problems []string `json:"problems,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// CommitResult is the outcome of a bulk tool.
type CommitResult struct {
	NetworkID     string               `json:"network_id"`
	Applied       bool                 `json:"applied"`
	Valid         bool                 `json:"valid"`
	BasedOn       int                  `json:"based_on_version"`
	DraftVersion  int                  `json:"draft_version,omitempty"`
	Intersections []IntersectionChange `json:"intersections"`
	Unchanged     []string             `json:"unchanged,omitempty"`
	Skipped       []any                `json:"skipped,omitempty"`
	Next          string               `json:"next"`
}

// commit previews edits with the service and, when apply is set and every
// edit is valid, saves them into the draft as one change.
func (nc *netCtx) commit(ctx context.Context, edits []model.Intersection, warnings map[string][]string, apply bool, skipped []any) (*CommitResult, error) {
	res := &CommitResult{NetworkID: nc.id(), BasedOn: nc.version, Intersections: []IntersectionChange{}, Skipped: skipped, Valid: true}
	if len(edits) == 0 {
		res.Next = "Nothing to change."
		return res, nil
	}
	pv, err := nc.s.C.editIntersections(ctx, nc.id(), edits, true)
	if err != nil {
		return nil, err
	}
	var changed []model.Intersection
	for i, p := range pv.Previews {
		w := warnings[edits[i].ID]
		if len(p.Changes) == 0 && len(p.Problems) == 0 {
			res.Unchanged = append(res.Unchanged, p.Intersection.Name)
			continue
		}
		res.Intersections = append(res.Intersections, IntersectionChange{ID: p.Intersection.ID, Name: p.Before.Name, Changes: p.Changes, Problems: p.Problems, Warnings: w})
		res.Valid = res.Valid && len(p.Problems) == 0
		changed = append(changed, edits[i])
	}
	switch {
	case !res.Valid:
		res.Next = "Some intersections have problems the service would reject; nothing was saved. Fix the input (or the network) and preview again."
	case len(changed) == 0:
		res.Next = "Everything already matches; nothing to save."
	case !apply:
		res.Next = "Preview only. Call again with apply: true to save these changes into the draft."
	default:
		out, err := nc.s.C.editIntersections(ctx, nc.id(), changed, false)
		if err != nil {
			return nil, err
		}
		res.Applied, res.DraftVersion = true, out.DraftVersion
		res.Next = fmt.Sprintf("Saved into draft version %d. Review with network_status; publish_draft publishes it when the user asks.", out.DraftVersion)
	}
	return res, nil
}

func text(format string, a ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, a...)}}}
}

// ---- Read tools ----

func (s *Server) listNetworks(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	var out struct {
		Networks []model.Network `json:"networks"`
	}
	if err := s.C.Op(ctx, "list_networks", map[string]any{}, &out); err != nil {
		return nil, nil, err
	}
	type row struct {
		ID            string  `json:"id"`
		Name          string  `json:"name"`
		Status        string  `json:"status"`
		ActiveVersion int     `json:"active_version"`
		DraftVersion  int     `json:"draft_version,omitempty"`
		AreaKM2       float64 `json:"area_km2"`
		Region        string  `json:"region"`
		DrivingSide   string  `json:"driving_side"`
	}
	rows := []row{}
	for _, n := range out.Networks {
		rows = append(rows, row{n.ID, n.Name, n.Status, n.ActiveVersion, n.DraftVersion, n.AreaKM2, n.Region, n.DrivingSide})
	}
	return nil, map[string]any{"networks": rows}, nil
}

func (s *Server) networkStatus(ctx context.Context, _ *mcp.CallToolRequest, in networkIn) (*mcp.CallToolResult, any, error) {
	info, err := s.C.network(ctx, in.NetworkID)
	if err != nil {
		return nil, nil, err
	}
	type ver struct {
		Number  int            `json:"number"`
		State   string         `json:"state"`
		Base    int            `json:"base_version,omitempty"`
		Health  map[string]int `json:"health_counts"`
		Changes []string       `json:"changes,omitempty"`
		Diff    []string       `json:"diff,omitempty"`
		Stats   any            `json:"stats"`
	}
	var vers []ver
	for _, v := range info.Versions {
		x := ver{Number: v.Number, State: v.State, Base: v.BaseNumber, Health: v.Health.Counts, Stats: v.Stats}
		if v.Number == info.Network.DraftVersion {
			x.Changes, x.Diff = v.Changes, v.Diff
		}
		vers = append(vers, x)
	}
	type sc struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Version int    `json:"version"`
	}
	var scs []sc
	for _, x := range info.Scenarios {
		scs = append(scs, sc{x.ID, x.Name, x.VersionNumber})
	}
	n := info.Network
	return nil, map[string]any{"network": map[string]any{"id": n.ID, "name": n.Name, "active_version": n.ActiveVersion, "draft_version": n.DraftVersion,
		"region": n.Region, "driving_side": n.DrivingSide, "area_km2": n.AreaKM2}, "versions": vers, "scenarios": scs}, nil
}

func (s *Server) listIntersections(ctx context.Context, _ *mcp.CallToolRequest, in versionIn) (*mcp.CallToolResult, any, error) {
	nc, err := s.load(ctx, in.NetworkID, in.Version)
	if err != nil {
		return nil, nil, err
	}
	return nil, map[string]any{"version": nc.version, "intersections": nc.inters}, nil
}

type getIntersectionIn struct {
	NetworkID    string `json:"network_id" jsonschema:"the network's ID"`
	Intersection string `json:"intersection" jsonschema:"the intersection: Traffic Studio ID, TL ID, agency ID (external reference) or name"`
	Version      int    `json:"version,omitempty" jsonschema:"version number; default: the draft when there is one, else the published version"`
}

func (s *Server) getIntersection(ctx context.Context, _ *mcp.CallToolRequest, in getIntersectionIn) (*mcp.CallToolResult, any, error) {
	nc, err := s.load(ctx, in.NetworkID, in.Version)
	if err != nil {
		return nil, nil, err
	}
	sum, err := resolveIntersection(in.Intersection, nc.inters)
	if err != nil {
		return nil, nil, err
	}
	x, err := s.C.intersection(ctx, nc.id(), nc.version, sum.ID)
	if err != nil {
		return nil, nil, err
	}
	x.Original = model.Program{} // SUMO's program, not useful here
	out := map[string]any{"version": nc.version, "intersection": x}
	if len(x.Links) > 0 {
		d, err := s.C.details(ctx, nc.id(), nc.version, x.ID)
		if err != nil {
			return nil, nil, err
		}
		out["approaches"], out["problems"], out["plans"], out["group_conflicts"] = d.Approaches, d.Problems, d.Plans, d.GroupConflicts
	}
	return nil, out, nil
}

type reviewIn struct {
	NetworkID      string   `json:"network_id" jsonschema:"the network's ID"`
	Version        int      `json:"version,omitempty" jsonschema:"version number; default: the draft when there is one, else the published version"`
	Severity       string   `json:"severity,omitempty" jsonschema:"minimum severity: error, warning or info (default: all)"`
	Codes          []string `json:"codes,omitempty" jsonschema:"only these finding codes, for example signal_near_boundary, approach_cut, dead_end_inside, one_way_suspect, lane_without_turns, signal_not_converted, unverified, no_detectors, missing_detectors, intergreen_below_clearance, timing_below_minimum, invalid_intersection, signals_close, disconnected, trap"`
	NearBoundaryM  float64  `json:"near_boundary_m,omitempty" jsonschema:"report signals closer than this to the area boundary (default 100 m)"`
	ShortApproachM float64  `json:"short_approach_m,omitempty" jsonschema:"report boundary approaches shorter than this (default 60 m)"`
	CloseSignalsM  float64  `json:"close_signals_m,omitempty" jsonschema:"report signals closer together than this (default 30 m)"`
}

func (s *Server) reviewNetwork(ctx context.Context, _ *mcp.CallToolRequest, in reviewIn) (*mcp.CallToolResult, any, error) {
	var out struct {
		Version  int              `json:"version"`
		State    string           `json:"state"`
		Findings []editor.Finding `json:"findings"`
		Counts   map[string]int   `json:"counts"`
	}
	err := s.C.Op(ctx, "review_network", map[string]any{"network_id": in.NetworkID, "version": in.Version, "severity": in.Severity, "codes": in.Codes,
		"options": editor.ReviewOptions{NearBoundaryM: in.NearBoundaryM, ShortApproachM: in.ShortApproachM, CloseSignalsM: in.CloseSignalsM}}, &out)
	if err != nil {
		return nil, nil, err
	}
	// Name the intersections in findings.
	if inters, err := s.C.intersections(ctx, in.NetworkID, out.Version); err == nil {
		names := map[string]string{}
		for _, x := range inters {
			names[x.ID] = x.Name
		}
		type finding struct {
			editor.Finding
			IntersectionName string `json:"intersection_name,omitempty"`
		}
		list := make([]finding, len(out.Findings))
		for i, f := range out.Findings {
			list[i] = finding{f, names[f.Intersection]}
		}
		return nil, map[string]any{"version": out.Version, "state": out.State, "counts": out.Counts, "findings": list}, nil
	}
	return nil, out, nil
}

type roadIn struct {
	NetworkID string `json:"network_id" jsonschema:"the network's ID"`
	Edge      string `json:"edge" jsonschema:"edge ID"`
	Version   int    `json:"version,omitempty" jsonschema:"version number; default: the draft when there is one, else the published version"`
}

func (s *Server) getRoad(ctx context.Context, _ *mcp.CallToolRequest, in roadIn) (*mcp.CallToolResult, any, error) {
	info, err := s.C.network(ctx, in.NetworkID)
	if err != nil {
		return nil, nil, err
	}
	var out map[string]any
	err = s.C.Op(ctx, "get_edge", map[string]any{"network_id": in.NetworkID, "version": editingVersion(&info.Network, in.Version), "id": in.Edge}, &out)
	return nil, out, err
}

// ---- Matching and renaming ----

type matchIn struct {
	NetworkID    string               `json:"network_id" jsonschema:"the network's ID"`
	Rows         []AgencyIntersection `json:"rows" jsonschema:"the agency's intersections"`
	MinScore     float64              `json:"min_score,omitempty" jsonschema:"name score needed for a match, 0 to 1 (default 0.8; 1 = same streets, 0.9 per street when only 'Street'/'Road' differs)"`
	MaxDistanceM float64              `json:"max_distance_m,omitempty" jsonschema:"name matches farther than this from the agency's coordinates are ambiguous (default 150 m)"`
	Overrides    map[string]string    `json:"overrides,omitempty" jsonschema:"agency ID → intersection (Traffic Studio ID, TL ID or exact name) for rows the user has resolved; an empty value skips the row"`
}

func (s *Server) matchIntersections(ctx context.Context, _ *mcp.CallToolRequest, in matchIn) (*mcp.CallToolResult, any, error) {
	nc, err := s.load(ctx, in.NetworkID, 0)
	if err != nil {
		return nil, nil, err
	}
	rep := MatchIntersections(in.Rows, nc.inters, nc.info.Network.Area, MatchOptions{MinScore: in.MinScore, MaxDistanceM: in.MaxDistanceM, Overrides: in.Overrides})
	return nil, map[string]any{"version": nc.version, "summary": fmt.Sprintf("%d matched, %d ambiguous, %d unmatched of %d rows; %d intersections not in the agency data",
		len(rep.Matched), len(rep.Ambiguous), len(rep.Unmatched), len(in.Rows), len(rep.NotInAgencyData)), "report": rep}, nil
}

type renameIn struct {
	NetworkID    string               `json:"network_id" jsonschema:"the network's ID"`
	Rows         []AgencyIntersection `json:"rows" jsonschema:"the agency's intersections"`
	Overrides    map[string]string    `json:"overrides,omitempty" jsonschema:"agency ID → intersection for rows the user has resolved; an empty value skips the row"`
	MinScore     float64              `json:"min_score,omitempty" jsonschema:"name score needed for a match (default 0.8)"`
	MaxDistanceM float64              `json:"max_distance_m,omitempty" jsonschema:"distance limit for name matches (default 150 m)"`
	SetName      *bool                `json:"set_name,omitempty" jsonschema:"also rename to the agency's name (default true); false sets only the agency ID"`
	Apply        bool                 `json:"apply,omitempty" jsonschema:"save into the draft; default false previews"`
}

func (s *Server) renameIntersections(ctx context.Context, _ *mcp.CallToolRequest, in renameIn) (*mcp.CallToolResult, any, error) {
	nc, err := s.load(ctx, in.NetworkID, 0)
	if err != nil {
		return nil, nil, err
	}
	rep := MatchIntersections(in.Rows, nc.inters, nc.info.Network.Area, MatchOptions{MinScore: in.MinScore, MaxDistanceM: in.MaxDistanceM, Overrides: in.Overrides})
	setName := in.SetName == nil || *in.SetName
	refOwner := map[string]string{}
	for _, x := range nc.inters {
		if x.ExternalRef != "" {
			refOwner[x.ExternalRef] = x.ID
		}
	}
	var edits []model.Intersection
	warnings := map[string][]string{}
	var skipped []any
	for _, u := range rep.Ambiguous {
		skipped = append(skipped, map[string]any{"status": "ambiguous", "row": u.Row, "reason": u.Reason, "candidates": u.Candidates})
	}
	for _, u := range rep.Unmatched {
		skipped = append(skipped, map[string]any{"status": "unmatched", "row": u.Row, "reason": u.Reason, "candidates": u.Candidates})
	}
	for _, m := range rep.Matched {
		id := strings.TrimSpace(m.Row.AgencyID)
		if owner := refOwner[id]; id != "" && owner != "" && owner != m.Intersection.ID {
			skipped = append(skipped, map[string]any{"status": "conflict", "row": m.Row, "reason": fmt.Sprintf("agency ID %s is already the reference of another intersection (%s)", id, owner)})
			continue
		}
		x, _, err := nc.intersection(ctx, m.Intersection.ID)
		if err != nil {
			return nil, nil, err
		}
		ed := *x
		if id != "" {
			ed.ExternalRef = id
		}
		if setName && strings.TrimSpace(m.Row.Name) != "" {
			ed.Name = strings.TrimSpace(m.Row.Name)
		}
		if m.Method != "name" {
			warnings[ed.ID] = append(warnings[ed.ID], "matched by "+m.Method)
		}
		if m.Intersection.Score < 1 && m.Method != "override" {
			warnings[ed.ID] = append(warnings[ed.ID], fmt.Sprintf("name score %.2f: %q ~ %q", m.Intersection.Score, m.Row.Name, x.Name))
		}
		edits = append(edits, ed)
	}
	res, err := nc.commit(ctx, edits, warnings, in.Apply, skipped)
	return nil, res, err
}

type renameDetectorsIn struct {
	NetworkID string           `json:"network_id" jsonschema:"the network's ID"`
	Detectors []AgencyDetector `json:"detectors" jsonschema:"the agency's detectors"`
	Apply     bool             `json:"apply,omitempty" jsonschema:"save into the draft; default false previews"`
}

func (s *Server) renameDetectors(ctx context.Context, _ *mcp.CallToolRequest, in renameDetectorsIn) (*mcp.CallToolResult, any, error) {
	nc, err := s.load(ctx, in.NetworkID, 0)
	if err != nil {
		return nil, nil, err
	}
	// Names in use anywhere in the network: detector names are device
	// names and must be unique.
	owner := map[string]string{}
	for _, sum := range nc.inters {
		x, err := s.C.intersection(ctx, nc.id(), nc.version, sum.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, d := range x.Detectors {
			owner[d.Name] = x.ID + "/" + d.ID
		}
	}
	edited := map[string]*model.Intersection{}
	var order []string
	warnings := map[string][]string{}
	var skipped []any
	assigned := map[string]string{} // new name -> detector key
	for _, row := range in.Detectors {
		x, aps, err := nc.intersection(ctx, row.Intersection)
		if err != nil {
			skipped = append(skipped, map[string]any{"status": "unmatched", "row": row, "reason": err.Error()})
			continue
		}
		ed := edited[x.ID]
		if ed == nil {
			cp := *x
			cp.Detectors = append([]model.Detector(nil), x.Detectors...)
			ed = &cp
			edited[x.ID] = ed
			order = append(order, x.ID)
		}
		d, err := findDetector(row, ed, aps)
		if err != nil {
			skipped = append(skipped, map[string]any{"status": "unmatched", "row": row, "reason": err.Error()})
			continue
		}
		name := detectorName(row.AgencyID)
		key := x.ID + "/" + d.ID
		if k, dup := assigned[name]; dup && k != key {
			skipped = append(skipped, map[string]any{"status": "conflict", "row": row, "reason": fmt.Sprintf("name %s is given to two detectors", name)})
			continue
		}
		if prev, dup := assigned["#"+key]; dup && prev != name {
			skipped = append(skipped, map[string]any{"status": "conflict", "row": row, "reason": fmt.Sprintf("detector %s of %s is named twice (%s and %s)", d.ID, x.Name, prev, name)})
			continue
		}
		if o := owner[name]; o != "" && o != key {
			skipped = append(skipped, map[string]any{"status": "conflict", "row": row, "reason": fmt.Sprintf("name %s is already used by detector %s", name, o)})
			continue
		}
		assigned[name], assigned["#"+key] = key, name
		if name != strings.TrimSpace(row.AgencyID) {
			warnings[x.ID] = append(warnings[x.ID], fmt.Sprintf("%s stored as device name %s", row.AgencyID, name))
		}
		d.Name = name
	}
	var edits []model.Intersection
	for _, id := range order {
		edits = append(edits, *edited[id])
	}
	res, err := nc.commit(ctx, edits, warnings, in.Apply, skipped)
	return nil, res, err
}

// ---- Signals ----

type signalSettingsIn struct {
	NetworkID     string              `json:"network_id" jsonschema:"the network's ID"`
	Intersections []AgencySignalSetup `json:"intersections" jsonschema:"one entry per intersection"`
	MarkReviewed  bool                `json:"mark_reviewed,omitempty" jsonschema:"mark the intersections as reviewed (verified) when saving"`
	Apply         bool                `json:"apply,omitempty" jsonschema:"save into the draft; default false previews"`
}

func (s *Server) updateSignalSettings(ctx context.Context, _ *mcp.CallToolRequest, in signalSettingsIn) (*mcp.CallToolResult, any, error) {
	nc, err := s.load(ctx, in.NetworkID, 0)
	if err != nil {
		return nil, nil, err
	}
	var edits []model.Intersection
	warnings := map[string][]string{}
	var skipped []any
	seen := map[string]bool{}
	for _, setup := range in.Intersections {
		x, aps, err := nc.intersection(ctx, setup.Intersection)
		if err == nil && seen[x.ID] {
			err = fmt.Errorf("%s is listed twice", x.Name)
		}
		if err != nil {
			skipped = append(skipped, map[string]any{"intersection": setup.Intersection, "reason": err.Error()})
			continue
		}
		seen[x.ID] = true
		b, err := buildSetup(*x, aps, setup, nc.timing())
		if err != nil {
			skipped = append(skipped, map[string]any{"intersection": setup.Intersection, "name": x.Name, "reason": err.Error()})
			continue
		}
		if in.MarkReviewed {
			b.Edit.Verified = true
		}
		edits = append(edits, b.Edit)
		warnings[x.ID] = b.Warnings
	}
	res, err := nc.commit(ctx, edits, warnings, in.Apply, skipped)
	return nil, res, err
}

type plansIn struct {
	NetworkID      string                `json:"network_id" jsonschema:"the network's ID"`
	Plans          []AgencyPlan          `json:"plans" jsonschema:"the agency's plans, each naming its intersection"`
	Schedule       []AgencyScheduleEntry `json:"schedule,omitempty" jsonschema:"time-of-day schedule entries; an entry without intersection applies to every intersection that has the plan in this call. An intersection with entries gets exactly those"`
	KeepOtherPlans bool                  `json:"keep_other_plans,omitempty" jsonschema:"keep current plans whose IDs are not imported (default: the imported plans replace them)"`
	Apply          bool                  `json:"apply,omitempty" jsonschema:"save into the draft; default false previews"`
}

func (s *Server) importTimingPlans(ctx context.Context, _ *mcp.CallToolRequest, in plansIn) (*mcp.CallToolResult, any, error) {
	nc, err := s.load(ctx, in.NetworkID, 0)
	if err != nil {
		return nil, nil, err
	}
	setups := map[string]*AgencySignalSetup{}
	var order []string
	var skipped []any
	for _, p := range in.Plans {
		x, _, err := nc.intersection(ctx, p.Intersection)
		if err != nil {
			skipped = append(skipped, map[string]any{"plan": p.ID, "intersection": p.Intersection, "reason": err.Error()})
			continue
		}
		su := setups[x.ID]
		if su == nil {
			su = &AgencySignalSetup{Intersection: x.ID}
			setups[x.ID] = su
			order = append(order, x.ID)
		}
		su.Plans = append(su.Plans, p)
	}
	for _, e := range in.Schedule {
		if e.Intersection == "" {
			for _, id := range order {
				for _, p := range setups[id].Plans {
					if p.ID == e.Plan {
						setups[id].Schedule = append(setups[id].Schedule, e)
						break
					}
				}
			}
			continue
		}
		x, _, err := nc.intersection(ctx, e.Intersection)
		if err != nil {
			skipped = append(skipped, map[string]any{"schedule": e, "reason": err.Error()})
			continue
		}
		su := setups[x.ID]
		if su == nil {
			su = &AgencySignalSetup{Intersection: x.ID}
			setups[x.ID] = su
			order = append(order, x.ID)
		}
		su.Schedule = append(su.Schedule, e)
	}
	var edits []model.Intersection
	warnings := map[string][]string{}
	for _, id := range order {
		su := setups[id]
		su.keepOtherPlans = in.KeepOtherPlans
		x, aps, _ := nc.intersection(ctx, id)
		b, err := buildSetup(*x, aps, *su, nc.timing())
		if err != nil {
			skipped = append(skipped, map[string]any{"intersection": x.Name, "reason": err.Error()})
			continue
		}
		ed := b.Edit
		edits = append(edits, ed)
		warnings[x.ID] = b.Warnings
	}
	res, err := nc.commit(ctx, edits, warnings, in.Apply, skipped)
	return nil, res, err
}

// ---- Roads ----

type compareLanesIn struct {
	NetworkID  string           `json:"network_id" jsonschema:"the network's ID"`
	Approaches []AgencyApproach `json:"approaches" jsonschema:"the agency's lane layouts"`
}

func (s *Server) compareLanes(ctx context.Context, _ *mcp.CallToolRequest, in compareLanesIn) (*mcp.CallToolResult, any, error) {
	nc, err := s.load(ctx, in.NetworkID, 0)
	if err != nil {
		return nil, nil, err
	}
	var out []LaneComparison
	combined := model.NetworkPatch{}
	for _, a := range in.Approaches {
		x, aps, err := nc.intersection(ctx, a.Intersection)
		if err != nil {
			out = append(out, LaneComparison{Intersection: a.Intersection, Approach: a.Approach.String(), Error: err.Error()})
			continue
		}
		c := compareLanes(x, aps, a)
		if c.Patch != nil {
			combined = *editor.MergePatch(&combined, *c.Patch)
		}
		out = append(out, c)
	}
	res := map[string]any{"version": nc.version, "comparisons": out}
	if !combined.Empty() {
		res["patch"] = combined
		res["next"] = "Check the differences with the user, then pass the patch to patch_roads. New turns go to the destination's kerb lane: edit to_lane where needed."
	}
	return nil, res, nil
}

type patchIn struct {
	NetworkID string             `json:"network_id" jsonschema:"the network's ID"`
	Patch     model.NetworkPatch `json:"patch" jsonschema:"road edits: edges (id with num_lanes, speed_ms, name, priority, lanes [index, width_m, allow], or delete), junctions (id, type, tl_cluster) and connections (from, to, from_lane, to_lane, delete); lane indices count from the kerb starting at 0"`
	Apply     bool               `json:"apply,omitempty" jsonschema:"apply to the draft; default false previews the current state of what would change"`
	WaitS     int                `json:"wait_s,omitempty" jsonschema:"how long to wait for the regeneration job (default 300 s)"`
}

func (s *Server) patchRoads(ctx context.Context, _ *mcp.CallToolRequest, in patchIn) (*mcp.CallToolResult, any, error) {
	info, err := s.C.network(ctx, in.NetworkID)
	if err != nil {
		return nil, nil, err
	}
	if in.Patch.Empty() {
		return nil, nil, fmt.Errorf("the patch has no edits")
	}
	ver := editingVersion(&info.Network, 0)
	if !in.Apply {
		var current []any
		var problems []string
		for _, e := range in.Patch.Edges {
			var edge map[string]any
			if err := s.C.Op(ctx, "get_edge", map[string]any{"network_id": in.NetworkID, "version": ver, "id": e.ID}, &edge); err != nil {
				problems = append(problems, fmt.Sprintf("edge %s: %v", e.ID, err))
				continue
			}
			current = append(current, map[string]any{"edge": e.ID, "current": edge, "proposed": e})
		}
		for _, c := range in.Patch.Connections {
			for _, id := range []string{c.From, c.To} {
				var edge map[string]any
				if err := s.C.Op(ctx, "get_edge", map[string]any{"network_id": in.NetworkID, "version": ver, "id": id}, &edge); err != nil {
					problems = append(problems, fmt.Sprintf("connection %s→%s: edge %s: %v", c.From, c.To, id, err))
				}
			}
		}
		return nil, map[string]any{"applied": false, "based_on_version": ver, "edges": current, "junctions": in.Patch.Junctions, "connections": in.Patch.Connections, "problems": problems,
			"next": "Preview only. Call again with apply: true to regenerate the draft network with these edits."}, nil
	}
	var job model.Job
	if err := s.C.Op(ctx, "patch_network", map[string]any{"network_id": in.NetworkID, "patch": in.Patch}, &job); err != nil {
		return nil, nil, err
	}
	wait := time.Duration(in.WaitS) * time.Second
	if wait <= 0 {
		wait = 5 * time.Minute
	}
	deadline := time.Now().Add(wait)
	for job.State == "running" || job.State == "queued" {
		if time.Now().After(deadline) {
			return nil, map[string]any{"applied": false, "job": job, "next": "The regeneration is still running; check network_status later."}, nil
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		if err := s.C.Op(ctx, "get_job", map[string]any{"id": job.ID}, &job); err != nil {
			return nil, nil, err
		}
	}
	if job.State != "completed" {
		return nil, map[string]any{"applied": false, "state": job.State, "error": job.Error, "log": job.LogExcerpt}, nil
	}
	info, err = s.C.network(ctx, in.NetworkID)
	if err != nil {
		return nil, nil, err
	}
	out := map[string]any{"applied": true, "draft_version": info.Network.DraftVersion}
	for _, v := range info.Versions {
		if v.Number == info.Network.DraftVersion {
			out["changes"], out["diff"], out["health_counts"] = v.Changes, v.Diff, v.Health.Counts
		}
	}
	out["next"] = "Signals listed as changed in the diff were regenerated and need their agency settings again; run review_network."
	return nil, out, nil
}

// ---- Detectors, review flags, raw edits ----

type addDetectorsIn struct {
	NetworkID     string   `json:"network_id" jsonschema:"the network's ID"`
	Intersections []string `json:"intersections,omitempty" jsonschema:"only these intersections (any reference); default: all with missing detectors"`
	Apply         bool     `json:"apply,omitempty" jsonschema:"save into the draft; default false previews"`
}

func (s *Server) addMissingDetectors(ctx context.Context, _ *mcp.CallToolRequest, in addDetectorsIn) (*mcp.CallToolResult, any, error) {
	nc, err := s.load(ctx, in.NetworkID, 0)
	if err != nil {
		return nil, nil, err
	}
	only := map[string]bool{}
	for _, ref := range in.Intersections {
		sum, err := resolveIntersection(ref, nc.inters)
		if err != nil {
			return nil, nil, err
		}
		only[sum.ID] = true
	}
	var rev struct {
		Findings []editor.Finding `json:"findings"`
	}
	if err := s.C.Op(ctx, "review_network", map[string]any{"network_id": nc.id(), "version": nc.version, "codes": []string{"missing_detectors", "no_detectors"}}, &rev); err != nil {
		return nil, nil, err
	}
	var edits []model.Intersection
	for _, f := range rev.Findings {
		if f.Fix == nil || len(f.Fix.Detectors) == 0 || (len(only) > 0 && !only[f.Intersection]) {
			continue
		}
		x, _, err := nc.intersection(ctx, f.Intersection)
		if err != nil {
			return nil, nil, err
		}
		ed := *x
		ed.Detectors = append(append([]model.Detector(nil), x.Detectors...), f.Fix.Detectors...)
		edits = append(edits, ed)
	}
	res, err := nc.commit(ctx, edits, nil, in.Apply, nil)
	return nil, res, err
}

type reviewedIn struct {
	NetworkID     string   `json:"network_id" jsonschema:"the network's ID"`
	Intersections []string `json:"intersections" jsonschema:"intersections (any reference)"`
	Reviewed      bool     `json:"reviewed" jsonschema:"true marks them reviewed (verified), false unreviewed"`
	Apply         bool     `json:"apply,omitempty" jsonschema:"save into the draft; default false previews"`
}

func (s *Server) setReviewed(ctx context.Context, _ *mcp.CallToolRequest, in reviewedIn) (*mcp.CallToolResult, any, error) {
	nc, err := s.load(ctx, in.NetworkID, 0)
	if err != nil {
		return nil, nil, err
	}
	var edits []model.Intersection
	var skipped []any
	for _, ref := range in.Intersections {
		x, _, err := nc.intersection(ctx, ref)
		if err != nil {
			skipped = append(skipped, map[string]any{"intersection": ref, "reason": err.Error()})
			continue
		}
		ed := *x
		ed.Verified = in.Reviewed
		edits = append(edits, ed)
	}
	res, err := nc.commit(ctx, edits, nil, in.Apply, skipped)
	return nil, res, err
}

type editIn struct {
	NetworkID    string         `json:"network_id" jsonschema:"the network's ID"`
	Intersection map[string]any `json:"intersection" jsonschema:"the complete intersection object from get_intersection, edited; id must be kept. Movements (links) cannot be changed here"`
	Apply        bool           `json:"apply,omitempty" jsonschema:"save into the draft; default false previews"`
}

func (s *Server) editIntersection(ctx context.Context, _ *mcp.CallToolRequest, in editIn) (*mcp.CallToolResult, any, error) {
	nc, err := s.load(ctx, in.NetworkID, 0)
	if err != nil {
		return nil, nil, err
	}
	raw, _ := json.Marshal(in.Intersection)
	var ed model.Intersection
	if err := json.Unmarshal(raw, &ed); err != nil {
		return nil, nil, fmt.Errorf("the intersection does not have the get_intersection format: %v", err)
	}
	if _, err := resolveIntersection(ed.ID, nc.inters); err != nil || ed.ID == "" {
		return nil, nil, fmt.Errorf("intersection id %q is not in the network", ed.ID)
	}
	res, err := nc.commit(ctx, []model.Intersection{ed}, nil, in.Apply, nil)
	return nil, res, err
}

// ---- Drafts ----

type confirmIn struct {
	NetworkID string `json:"network_id" jsonschema:"the network's ID"`
	Confirm   bool   `json:"confirm" jsonschema:"must be true; only when the user has asked for this"`
}

func (s *Server) discardDraft(ctx context.Context, _ *mcp.CallToolRequest, in confirmIn) (*mcp.CallToolResult, any, error) {
	if !in.Confirm {
		return text("Not discarded: set confirm to true once the user has agreed to delete every change in the draft."), nil, nil
	}
	var out map[string]any
	err := s.C.Op(ctx, "discard_draft", map[string]any{"network_id": in.NetworkID}, &out)
	return nil, out, err
}

type publishIn struct {
	NetworkID     string `json:"network_id" jsonschema:"the network's ID"`
	Confirm       bool   `json:"confirm" jsonschema:"must be true; only when the user has asked to publish"`
	MoveScenarios bool   `json:"move_scenarios,omitempty" jsonschema:"move scenarios on the previous published version to the new one"`
}

func (s *Server) publishDraft(ctx context.Context, _ *mcp.CallToolRequest, in publishIn) (*mcp.CallToolResult, any, error) {
	info, err := s.C.network(ctx, in.NetworkID)
	if err != nil {
		return nil, nil, err
	}
	if info.Network.DraftVersion == 0 {
		return nil, nil, fmt.Errorf("%s has no draft to publish", info.Network.Name)
	}
	var changes []string
	for _, v := range info.Versions {
		if v.Number == info.Network.DraftVersion {
			changes = v.Changes
		}
	}
	if !in.Confirm {
		return nil, map[string]any{"published": false, "draft_version": info.Network.DraftVersion, "changes": changes,
			"next": "Not published. Show the user these changes; publish with confirm: true only when they ask."}, nil
	}
	var out map[string]any
	if err := s.C.Op(ctx, "publish_version", map[string]any{"network_id": in.NetworkID, "move_scenarios": in.MoveScenarios}, &out); err != nil {
		return nil, nil, err
	}
	out["published"], out["changes"] = true, changes
	return nil, out, nil
}
