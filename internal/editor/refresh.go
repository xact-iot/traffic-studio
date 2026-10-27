package editor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"traffic-studio/internal/files"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/sumonet"
	"traffic-studio/internal/sumotools"
)

// RefreshResult reports an OSM refresh (NET-07).
type RefreshResult struct {
	Version   *model.NetworkVersion `json:"version"`
	Diff      []string              `json:"diff"`
	Conflicts []string              `json:"conflicts"`
	Reapplied int                   `json:"reapplied"`
}

// Refresh rebuilds the draft from a new OSM snapshot (NET-07): it converts
// the snapshot with the import profile, re-applies the draft's road edits
// that still fit the new roads, keeps intersection edits whose movements
// are unchanged, and reports the edits that could not be re-applied.
func (e *Editor) Refresh(ctx context.Context, n *model.Network, osmPath string, prov osm.Provenance, step func(name, state, detail string)) (*RefreshResult, string, error) {
	defer e.lock(n.ID)()
	v, oldInters, err := e.Draft(ctx, n)
	if err != nil {
		return nil, "", err
	}
	dir := e.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number)
	srcDir := e.Layout.Source(n.Tenant, n.Scope, n.ID)
	rel := fmt.Sprintf("source/refresh-v%d.osm.xml", v.Number)
	dst := filepath.Join(srcDir, filepath.Base(rel))
	if osmPath != dst {
		if err := files.CopyFile(osmPath, dst); err != nil {
			return nil, "", err
		}
	}
	osm.WriteProvenance(filepath.Join(srcDir, fmt.Sprintf("refresh-v%d.provenance.json", v.Number)), prov)

	step("rebase", "running", "")
	basePath := filepath.Join(dir, "base.new.net.xml")
	logPath := filepath.Join(dir, "netconvert-refresh.log")
	regionTypes, err := importer.WriteRegionTypes(dir, model.Profiles[n.Region])
	if err != nil {
		return nil, "", err
	}
	if err := e.Tools.Run(ctx, "netconvert", importer.NetconvertArgs(e.Tools, n, dst, basePath, regionTypes), dir, logPath, 20*time.Minute); err != nil {
		os.Remove(basePath)
		return nil, sumotools.Tail(logPath, 3000), fmt.Errorf("netconvert could not convert the new snapshot: %w", err)
	}
	base, err := sumonet.ReadFile(basePath)
	if err != nil {
		return nil, "", err
	}
	if len(base.NormalEdges()) == 0 {
		os.Remove(basePath)
		return nil, "", fmt.Errorf("the new snapshot has no roads in the network area")
	}
	kept, conflicts := SplitPatch(base, v.Patch)
	step("rebase", "done", fmt.Sprintf("%d edges, %d signals; %d edits re-applied, %d conflicts", len(base.NormalEdges()), len(base.TLOrder), kept.Count(), len(conflicts)))

	inters, logTail, err := e.regenerate(ctx, n, v, oldInters, basePath, kept, step)
	if err != nil {
		os.Remove(basePath)
		return nil, logTail, err
	}
	if err := os.Rename(basePath, filepath.Join(dir, "base.net.xml")); err != nil {
		return nil, "", err
	}
	for _, c := range conflicts {
		v.Health.Add(model.HealthItem{Severity: "warning", Code: "refresh_conflict", Message: c})
	}
	for _, d := range v.Diff {
		if strings.Contains(d, "movements changed") {
			v.Health.Add(model.HealthItem{Severity: "warning", Code: "refresh_conflict", Message: d})
		}
	}
	v.SourceFile, v.Conflicts = rel, conflicts
	v.Files[rel] = prov.SHA256
	v.Changes = append(v.Changes, fmt.Sprintf("Refreshed from OpenStreetMap (%s); %d edits re-applied, %d could not be.", prov.RetrievedAt.Format("2006-01-02"), kept.Count(), len(conflicts)))
	if err := e.Store.SaveVersion(ctx, v, inters); err != nil {
		return nil, "", err
	}
	step("validate", "done", fmt.Sprintf("%d errors, %d warnings", v.Health.Counts["error"], v.Health.Counts["warning"]))
	return &RefreshResult{Version: v, Diff: v.Diff, Conflicts: conflicts, Reapplied: kept.Count()}, "", nil
}

// SplitPatch separates the edits that still apply to net from those that
// refer to roads, junctions or lanes that no longer exist.
func SplitPatch(net *sumonet.Network, p *model.NetworkPatch) (*model.NetworkPatch, []string) {
	kept := &model.NetworkPatch{}
	conflicts := []string{}
	if p == nil {
		return kept, conflicts
	}
	for _, ep := range p.Edges {
		edge := net.Edges[ep.ID]
		if edge == nil || !edge.Normal() {
			conflicts = append(conflicts, fmt.Sprintf("Road edit on %s was dropped: the road no longer exists in OpenStreetMap.", ep.ID))
			continue
		}
		lanes := len(edge.Lanes)
		if ep.NumLanes > 0 {
			lanes = ep.NumLanes
		}
		ok := ep
		ok.Lanes = nil
		for _, l := range ep.Lanes {
			if l.Index >= lanes {
				conflicts = append(conflicts, fmt.Sprintf("Lane edit on %s lane %d was dropped: the road now has %d lanes.", ep.ID, l.Index, lanes))
				continue
			}
			ok.Lanes = append(ok.Lanes, l)
		}
		kept.Edges = append(kept.Edges, ok)
	}
	for _, jp := range p.Junctions {
		if net.Junctions[jp.ID] == nil {
			conflicts = append(conflicts, fmt.Sprintf("Junction edit on %s (%s) was dropped: the junction no longer exists.", jp.ID, jp.Type))
			continue
		}
		kept.Junctions = append(kept.Junctions, jp)
	}
	for _, cp := range p.Connections {
		from, to := net.Edges[cp.From], net.Edges[cp.To]
		switch {
		case from == nil || to == nil:
			conflicts = append(conflicts, fmt.Sprintf("Turn edit %s→%s was dropped: a road no longer exists.", cp.From, cp.To))
		case cp.FromLane >= len(from.Lanes) || cp.ToLane >= len(to.Lanes):
			conflicts = append(conflicts, fmt.Sprintf("Turn edit %s lane %d→%s lane %d was dropped: the lanes changed.", cp.From, cp.FromLane, cp.To, cp.ToLane))
		case from.To != to.From:
			conflicts = append(conflicts, fmt.Sprintf("Turn edit %s→%s was dropped: the roads no longer meet.", cp.From, cp.To))
		default:
			kept.Connections = append(kept.Connections, cp)
		}
	}
	return kept, conflicts
}
