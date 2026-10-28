package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"traffic-studio/internal/editor"
	"traffic-studio/internal/ids"
	"traffic-studio/internal/model"
	"traffic-studio/internal/signal"
	"traffic-studio/internal/sumonet"
)

func editErr(err error) error {
	var inv *editor.ErrInvalid
	if errors.As(err, &inv) {
		return &Error{Code: "invalid", Message: "Fix these problems before saving: " + strings.Join(inv.Problems, " ")}
	}
	return err
}

func (s *Service) listVersions(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p networkRef
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID)
	if err != nil {
		return nil, err
	}
	list, err := s.Store.ListVersions(ctx, n.ID)
	return map[string]any{"versions": list, "active": n.ActiveVersion, "draft": n.DraftVersion}, err
}

// editIntersection saves an intersection into the draft (created on the
// first edit).
func (s *Service) editIntersection(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID     string             `json:"network_id"`
		Intersection  model.Intersection `json:"intersection"`
		ConfirmReview bool               `json:"confirm_review"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID)
	if err != nil {
		return nil, err
	}
	in, err := s.Editor.SaveIntersection(ctx, n, p.Intersection, p.ConfirmReview, model.Profiles[n.Region].Timing)
	if err != nil {
		return nil, editErr(err)
	}
	s.audit(ctx, c, "edit_intersection", in.ID, "ok", fmt.Sprintf("%s (draft version %d)", in.Name, n.DraftVersion))
	return map[string]any{"intersection": in, "draft_version": n.DraftVersion}, nil
}

// intersectionDetails gives the editor what it derives (INT-04, INT-06):
// the movement conflict matrix, movement paths for the schematic, and
// interstage times and cycle per plan with a scenario's timing.
func (s *Service) intersectionDetails(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID  string `json:"network_id"`
		Version    int    `json:"version"`
		ID         string `json:"id"`
		ScenarioID string `json:"scenario_id"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, v, err := s.versionFor(ctx, c, p.NetworkID, p.Version)
	if err != nil {
		return nil, err
	}
	list, err := s.Store.ListIntersections(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	var in *model.Intersection
	for i := range list {
		if list[i].ID == p.ID || list[i].TLID == p.ID {
			in = &list[i]
		}
	}
	if in == nil {
		return nil, errf("not_found", "No such intersection.")
	}
	net, err := sumonet.ReadFile(filepath.Join(s.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number), "network.net.xml"))
	if err != nil {
		return nil, err
	}
	type movement struct {
		Index int          `json:"index"`
		From  string       `json:"from_lane"`
		To    string       `json:"to_lane"`
		Dir   string       `json:"dir"`
		Group string       `json:"group"`
		Path  [][2]float64 `json:"path"` // lon, lat
	}
	group := map[int]string{}
	for _, g := range in.SignalGroups {
		for _, l := range g.Links {
			group[l] = g.ID
		}
	}
	links := net.TLLinks(in.TLID)
	var moves []movement
	for _, l := range in.Links {
		m := movement{Index: l.Index, From: l.FromLane, To: l.ToLane, Dir: l.Dir, Group: group[l.Index]}
		var pts []sumonet.Point
		if c, ok := links[l.Index]; ok {
			if lane := net.Lanes[c.Via]; lane != nil {
				pts = lane.Shape
			}
		}
		if from := net.Lanes[l.FromLane]; from != nil && len(from.Shape) > 0 {
			pts = append([]sumonet.Point{from.Shape[len(from.Shape)-1]}, pts...)
		}
		if to := net.Lanes[l.ToLane]; to != nil && len(to.Shape) > 0 {
			pts = append(pts, to.Shape[0])
		}
		for _, pt := range pts {
			ll := net.LonLat(pt)
			m.Path = append(m.Path, [2]float64{math.Round(ll.Lon*1e7) / 1e7, math.Round(ll.Lat*1e7) / 1e7})
		}
		moves = append(moves, m)
	}
	conf := editor.Conflicts(net, in.TLID, len(in.Links))
	var pairs [][2]int
	for i := range conf {
		for j := i + 1; j < len(conf); j++ {
			if conf[i][j] {
				pairs = append(pairs, [2]int{i, j})
			}
		}
	}
	// Group-level conflicts for the intergreen matrix.
	gconf := map[string]map[string]bool{}
	for _, pr := range pairs {
		a, b := group[pr[0]], group[pr[1]]
		if a == "" || b == "" || a == b {
			continue
		}
		if gconf[a] == nil {
			gconf[a] = map[string]bool{}
		}
		if gconf[b] == nil {
			gconf[b] = map[string]bool{}
		}
		gconf[a][b], gconf[b][a] = true, true
	}
	timing := model.Profiles[n.Region].Timing
	if p.ScenarioID != "" {
		if sc, err := s.Store.GetScenario(ctx, c.Tenant, c.Scope, p.ScenarioID); err == nil {
			timing = sc.Timing
		}
	}
	plans := []map[string]any{}
	if in.Controllable {
		for _, pl := range in.Plans {
			cp := *in
			cp.Schedule = nil
			cp.Plans = []model.Plan{pl}
			ctrl, err := signal.NewController(&cp, signal.ResolveTiming(timing, in.Timing), nil, 0)
			if err != nil {
				plans = append(plans, map[string]any{"id": pl.ID, "error": err.Error()})
				continue
			}
			var inter []float64
			for i := range pl.Stages {
				a, _ := ctrl.StageIndex(pl.Stages[i].Stage)
				b, _ := ctrl.StageIndex(pl.Stages[(i+1)%len(pl.Stages)].Stage)
				inter = append(inter, ctrl.Interstage(a, b))
			}
			plans = append(plans, map[string]any{"id": pl.ID, "cycle_s": ctrl.Status().CycleS, "interstages_s": inter, "warnings": ctrl.Warnings()})
		}
	}
	return map[string]any{"movements": moves, "conflicts": pairs, "group_conflicts": gconf, "plans": plans, "approaches": editor.Approaches(net, in),
		"problems": editor.Validate(net, in, model.Profiles[n.Region].Timing)}, nil
}

// patchNetwork applies road edits to the draft as a job (NET-01..05).
func (s *Service) patchNetwork(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID string             `json:"network_id"`
		Patch     model.NetworkPatch `json:"patch"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Patch.Empty() {
		return nil, errf("invalid", "There are no changes to apply.")
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID)
	if err != nil {
		return nil, err
	}
	job := &model.Job{Tenant: c.Tenant, Scope: c.Scope, NetworkID: n.ID, Kind: "regenerate", State: "running", CreatedBy: c.UserID,
		Steps: []model.JobStep{{Name: "convert", Label: "Apply edits with netconvert", State: "pending"}, {Name: "model", Label: "Rebuild intersections", State: "pending"}, {Name: "validate", Label: "Validate", State: "pending"}}}
	if err := s.Store.SaveJob(ctx, job); err != nil {
		return nil, err
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		step := func(name, state, detail string) {
			now := time.Now().UTC()
			for i := range job.Steps {
				if job.Steps[i].Name == name {
					job.Steps[i].State, job.Steps[i].Detail = state, detail
					if state == "running" {
						job.Steps[i].StartedAt = &now
					} else {
						job.Steps[i].EndedAt = &now
					}
				}
			}
			s.Store.SaveJob(bg, job)
		}
		res, logTail, err := s.Editor.ApplyPatch(bg, n, p.Patch, step)
		if err != nil {
			job.State, job.Error, job.LogExcerpt = "failed", editErr(err).Error(), logTail
			for i := range job.Steps {
				if job.Steps[i].State == "running" {
					job.Steps[i].State = "failed"
				}
			}
			s.audit(bg, c, "patch_network", n.ID, "failed", job.Error)
		} else {
			job.State = "completed"
			s.audit(bg, c, "patch_network", n.ID, "ok", strings.Join(res.Diff, "; "))
		}
		s.Store.SaveJob(bg, job)
	}()
	return job, nil
}

func (s *Service) publishVersion(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID     string `json:"network_id"`
		MoveScenarios bool   `json:"move_scenarios"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID)
	if err != nil {
		return nil, err
	}
	v, moved, err := s.Editor.Publish(ctx, n, p.MoveScenarios)
	if err != nil {
		return nil, errf("invalid", "%v", err)
	}
	s.audit(ctx, c, "publish_version", n.ID, "ok", fmt.Sprintf("version %d, %d scenarios moved", v.Number, moved))
	return map[string]any{"version": v, "scenarios_moved": moved}, nil
}

func (s *Service) discardDraft(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p networkRef
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID)
	if err != nil {
		return nil, err
	}
	if err := s.Editor.Discard(ctx, n); err != nil {
		return nil, errf("invalid", "%v", err)
	}
	s.audit(ctx, c, "discard_draft", n.ID, "ok", "")
	return map[string]any{"discarded": true}, nil
}

// getEdge describes an edge for the network editor.
func (s *Service) getEdge(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID string `json:"network_id"`
		Version   int    `json:"version"`
		ID        string `json:"id"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, v, err := s.versionFor(ctx, c, p.NetworkID, p.Version)
	if err != nil {
		return nil, err
	}
	net, err := sumonet.ReadFile(filepath.Join(s.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number), "network.net.xml"))
	if err != nil {
		return nil, err
	}
	e := net.Edges[p.ID]
	if e == nil || !e.Normal() {
		return nil, errf("not_found", "No such road.")
	}
	type lane struct {
		ID       string  `json:"id"`
		Index    int     `json:"index"`
		WidthM   float64 `json:"width_m"`
		Allow    string  `json:"allow"`
		Disallow string  `json:"disallow"`
	}
	type turn struct {
		FromLane int    `json:"from_lane"`
		To       string `json:"to"`
		ToLane   int    `json:"to_lane"`
		Dir      string `json:"dir"`
	}
	out := map[string]any{"id": e.ID, "name": e.Name, "priority": e.Priority, "speed_ms": e.Speed(), "length_m": e.Length(), "from": e.From, "to": e.To, "type": e.Type}
	var lanes []lane
	for _, l := range e.Lanes {
		lanes = append(lanes, lane{l.ID, l.Index, l.Width, l.Allow, l.Disallow})
	}
	var turns []turn
	for _, cn := range net.Connections {
		if cn.From == e.ID && net.Edges[cn.To] != nil && net.Edges[cn.To].Normal() {
			turns = append(turns, turn{cn.FromLane, cn.To, cn.ToLane, cn.Dir})
		}
	}
	j := net.Junctions[e.To]
	out["lanes"], out["turns"] = lanes, turns
	if j != nil {
		out["to_junction"] = map[string]any{"id": j.ID, "type": j.Type}
	}
	return out, nil
}

func (s *Service) createCorridor(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID     string   `json:"network_id"`
		Name          string   `json:"name"`
		Intersections []string `json:"intersections"`
		Color         string   `json:"color"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, v, err := s.versionFor(ctx, c, p.NetworkID, 0)
	if err != nil {
		return nil, err
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || len(p.Name) > 80 || len(p.Intersections) > 50 {
		return nil, errf("invalid", "Give the corridor a name (max 80 characters) and at most 50 intersections.")
	}
	for _, x := range n.Corridors {
		if strings.EqualFold(x.Name, p.Name) {
			return nil, errf("conflict", "A corridor called %s already exists.", p.Name)
		}
	}
	inters, err := s.Store.ListIntersections(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	net, err := sumonet.ReadFile(filepath.Join(s.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number), "network.net.xml"))
	if err != nil {
		return nil, err
	}
	cor, err := editor.Corridor(net, inters, p.Intersections)
	if err != nil {
		return nil, errf("invalid", "%v", err)
	}
	cor.ID, cor.Name, cor.Color = ids.New(), p.Name, p.Color
	n.Corridors = append(n.Corridors, cor)
	if err := s.Store.UpdateNetwork(ctx, n, n.Revision); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "create_corridor", cor.ID, "ok", cor.Name)
	return cor, nil
}

func (s *Service) deleteCorridor(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID string `json:"network_id"`
		ID        string `json:"id"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID)
	if err != nil {
		return nil, err
	}
	kept := n.Corridors[:0]
	for _, x := range n.Corridors {
		if x.ID != p.ID {
			kept = append(kept, x)
		}
	}
	if len(kept) == len(n.Corridors) {
		return nil, errf("not_found", "No such corridor.")
	}
	n.Corridors = kept
	if err := s.Store.UpdateNetwork(ctx, n, n.Revision); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": p.ID}, nil
}
