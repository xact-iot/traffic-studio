package api

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"

	"traffic-studio/internal/editor"
	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
)

// workingVersion is a network's draft, or its active version when there is
// no draft.
func (s *Service) workingVersion(ctx context.Context, c Caller, networkID string) (*model.Network, *model.NetworkVersion, *sumonet.Network, []model.Intersection, error) {
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, networkID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	num := n.DraftVersion
	if num == 0 {
		num = n.ActiveVersion
	}
	_, v, err := s.versionFor(ctx, c, n.ID, num)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	net, err := sumonet.ReadFile(filepath.Join(s.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number), "network.net.xml"))
	if err != nil {
		return nil, nil, nil, nil, err
	}
	inters, err := s.Store.ListIntersections(ctx, v.ID)
	return n, v, net, inters, err
}

// copyIntersection copies groups, stages and plans from one intersection
// to others with movement mapping (INT-10). Without apply it previews.
func (s *Service) copyIntersection(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID       string   `json:"network_id"`
		SourceNetworkID string   `json:"source_network_id"`
		SourceID        string   `json:"source_id"`
		TargetIDs       []string `json:"target_ids"`
		editor.CopyOptions
		Apply bool `json:"apply"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if len(p.TargetIDs) == 0 || len(p.TargetIDs) > 50 {
		return nil, errf("invalid", "Choose 1 to 50 target intersections.")
	}
	if p.SourceNetworkID == "" {
		p.SourceNetworkID = p.NetworkID
	}
	_, _, srcNet, srcInters, err := s.workingVersion(ctx, c, p.SourceNetworkID)
	if err != nil {
		return nil, err
	}
	var src *model.Intersection
	for i := range srcInters {
		if srcInters[i].ID == p.SourceID {
			src = &srcInters[i]
		}
	}
	if src == nil {
		return nil, errf("not_found", "The source intersection was not found.")
	}
	if !src.Controllable {
		return nil, errf("invalid", "The source intersection has no editable signal model.")
	}
	n, _, dstNet, dstInters, err := s.workingVersion(ctx, c, p.NetworkID)
	if err != nil {
		return nil, err
	}
	timing := model.Profiles[n.Region].Timing
	byID := map[string]model.Intersection{}
	for _, in := range dstInters {
		byID[in.ID] = in
	}
	type result struct {
		editor.CopyResult
		TargetID string `json:"target_id"`
		Name     string `json:"name"`
		Applied  bool   `json:"applied"`
		Error    string `json:"error,omitempty"`
	}
	out := []result{}
	for _, id := range p.TargetIDs {
		dst, ok := byID[id]
		if !ok || id == src.ID {
			out = append(out, result{TargetID: id, Error: "Not found, or the same as the source."})
			continue
		}
		r := result{CopyResult: editor.CopyDefinitions(srcNet, dstNet, *src, dst, p.CopyOptions, n.DrivingSide == "left", timing), TargetID: id, Name: dst.Name}
		if p.Apply {
			if len(r.Problems) > 0 {
				r.Error = "Not applied: fix the problems first (edit the copy in the intersection editor)."
			} else if _, err := s.Editor.SaveIntersection(ctx, n, r.Intersection, false, timing); err != nil {
				r.Error = editErr(err).Error()
			} else {
				r.Applied = true
				s.audit(ctx, c, "copy_intersection", id, "ok", fmt.Sprintf("from %s (%s), %d warnings", src.Name, src.ID, len(r.Warnings)))
			}
		}
		out = append(out, r)
	}
	return map[string]any{"source": src.Name, "results": out, "draft_version": n.DraftVersion}, nil
}
