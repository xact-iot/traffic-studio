package api

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"traffic-studio/internal/editor"
	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
)

// editingVersion returns the version being edited: the given number, else
// the draft, else the active version.
func (s *Service) editingVersion(ctx context.Context, c Caller, networkID string, number int) (*model.Network, *model.NetworkVersion, error) {
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, networkID)
	if err != nil {
		return nil, nil, err
	}
	if number == 0 {
		number = n.DraftVersion
	}
	return s.versionFor(ctx, c, n.ID, number)
}

// reviewNetwork checks a version for likely problems after an import and
// suggests fixes (signals near the boundary, approaches cut by it, dead
// ends, one-way inconsistencies, missing detectors, short intergreens and
// so on). It reviews the draft when there is one.
func (s *Service) reviewNetwork(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID string               `json:"network_id"`
		Version   int                  `json:"version"`
		Options   editor.ReviewOptions `json:"options"`
		Codes     []string             `json:"codes"`
		Severity  string               `json:"severity"` // minimum: error, warning or info (default)
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	rank := map[string]int{"error": 0, "warning": 1, "info": 2, "": 2}
	if _, ok := rank[p.Severity]; !ok {
		return nil, errf("invalid", "Severity must be error, warning or info.")
	}
	n, v, err := s.editingVersion(ctx, c, p.NetworkID, p.Version)
	if err != nil {
		return nil, err
	}
	inters, err := s.Store.ListIntersections(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	net, err := sumonet.ReadFile(filepath.Join(s.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number), "network.net.xml"))
	if err != nil {
		return nil, err
	}
	all := editor.Review(net, n, v.Health, inters, model.Profiles[n.Region].Timing, p.Options)
	codes := map[string]bool{}
	for _, c := range p.Codes {
		codes[c] = true
	}
	findings := []editor.Finding{}
	counts := map[string]int{}
	for _, f := range all {
		if (len(codes) > 0 && !codes[f.Code]) || rank[f.Severity] > rank[p.Severity] {
			continue
		}
		findings = append(findings, f)
		counts[f.Code]++
	}
	return map[string]any{"version": v.Number, "state": v.State, "findings": findings, "counts": counts}, nil
}

// editIntersections saves several edited intersections into the draft as
// one change, or with dry_run only checks them and describes the changes
// without creating a draft.
func (s *Service) editIntersections(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID     string               `json:"network_id"`
		Intersections []model.Intersection `json:"intersections"`
		DryRun        bool                 `json:"dry_run"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if len(p.Intersections) == 0 || len(p.Intersections) > 500 {
		return nil, errf("invalid", "Give between 1 and 500 intersections.")
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID)
	if err != nil {
		return nil, err
	}
	timing := model.Profiles[n.Region].Timing
	if p.DryRun {
		previews, err := s.Editor.PreviewIntersections(ctx, n, p.Intersections, timing)
		if err != nil {
			return nil, editErr(err)
		}
		valid := true
		for _, pv := range previews {
			valid = valid && len(pv.Problems) == 0
		}
		return map[string]any{"dry_run": true, "valid": valid, "previews": previews}, nil
	}
	saved, err := s.Editor.SaveIntersections(ctx, n, p.Intersections, timing)
	if err != nil {
		return nil, editErr(err)
	}
	names := make([]string, len(saved))
	for i, in := range saved {
		names[i] = in.Name
	}
	s.audit(ctx, c, "edit_intersections", n.ID, "ok", fmt.Sprintf("%d intersections (draft version %d): %s", len(saved), n.DraftVersion, strings.Join(names, ", ")))
	return map[string]any{"intersections": saved, "draft_version": n.DraftVersion}, nil
}
