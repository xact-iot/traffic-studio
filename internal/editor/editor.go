package editor

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"traffic-studio/internal/files"
	"traffic-studio/internal/ids"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/store"
	"traffic-studio/internal/sumonet"
	"traffic-studio/internal/sumotools"
)

// Editor manages draft network versions.
type Editor struct {
	Store  *store.Store
	Layout files.Layout
	Tools  *sumotools.Tools
	Log    *slog.Logger

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// ErrInvalid wraps validation problems shown to the user.
type ErrInvalid struct{ Problems []string }

func (e *ErrInvalid) Error() string { return strings.Join(e.Problems, " ") }

func (e *Editor) lock(networkID string) func() {
	e.mu.Lock()
	if e.locks == nil {
		e.locks = map[string]*sync.Mutex{}
	}
	l := e.locks[networkID]
	if l == nil {
		l = &sync.Mutex{}
		e.locks[networkID] = l
	}
	e.mu.Unlock()
	l.Lock()
	return l.Unlock
}

var versionFiles = []string{"network.net.xml", "base.net.xml", "vtypes.add.xml", "detectors.add.xml", "geometry.json.gz", "traffic-signals.csv", "traffic-signals.geojson"}

// Draft returns the network's draft version, creating it from the active
// version when there is none (NET-06).
func (e *Editor) Draft(ctx context.Context, n *model.Network) (*model.NetworkVersion, []model.Intersection, error) {
	if n.DraftVersion > 0 {
		v, err := e.Store.GetVersion(ctx, n.ID, n.DraftVersion)
		if err == nil {
			inters, err := e.Store.ListIntersections(ctx, v.ID)
			return v, inters, err
		}
	}
	base, err := e.Store.GetVersion(ctx, n.ID, n.ActiveVersion)
	if err != nil {
		return nil, nil, err
	}
	all, err := e.Store.ListVersions(ctx, n.ID)
	if err != nil {
		return nil, nil, err
	}
	num := 0
	for _, v := range all {
		num = max(num, v.Number)
	}
	num++
	src := e.Layout.Version(n.Tenant, n.Scope, n.ID, base.Number)
	dst := e.Layout.Version(n.Tenant, n.Scope, n.ID, num)
	if err := os.MkdirAll(dst, 0o750); err != nil {
		return nil, nil, err
	}
	for _, f := range versionFiles {
		if _, err := os.Stat(filepath.Join(src, f)); err == nil {
			if err := files.CopyFile(filepath.Join(src, f), filepath.Join(dst, f)); err != nil {
				return nil, nil, err
			}
		}
	}
	inters, err := e.Store.ListIntersections(ctx, base.ID)
	if err != nil {
		return nil, nil, err
	}
	v := *base
	v.ID, v.Number, v.State, v.BaseNumber, v.Changes, v.Diff, v.PublishedAt = "", num, "draft", base.Number, nil, nil, nil
	v.CreatedAt = time.Now().UTC()
	v.Files = map[string]string{}
	for k, sum := range base.Files {
		v.Files[strings.Replace(k, fmt.Sprintf("versions/%d/", base.Number), fmt.Sprintf("versions/%d/", num), 1)] = sum
	}
	if err := e.Store.SaveVersion(ctx, &v, inters); err != nil {
		return nil, nil, err
	}
	n.DraftVersion = num
	if err := e.Store.UpdateNetwork(ctx, n, n.Revision); err != nil {
		return nil, nil, err
	}
	return &v, inters, nil
}

func (e *Editor) readNet(n *model.Network, num int) (*sumonet.Network, error) {
	return sumonet.ReadFile(filepath.Join(e.Layout.Version(n.Tenant, n.Scope, n.ID, num), "network.net.xml"))
}

// writeDerived rewrites the files derived from the intersections and
// updates the version's file hashes.
func (e *Editor) writeDerived(n *model.Network, v *model.NetworkVersion, net *sumonet.Network, inters []model.Intersection) error {
	dir := e.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number)
	if err := importer.WriteDetectors(filepath.Join(dir, "detectors.add.xml"), inters); err != nil {
		return err
	}
	if err := files.WriteJSONGz(filepath.Join(dir, "geometry.json.gz"), importer.BuildGeometry(net, inters)); err != nil {
		return err
	}
	if err := importer.WriteSignalAudit(filepath.Join(dir, "traffic-signals.csv"), filepath.Join(dir, "traffic-signals.geojson"), inters); err != nil {
		return err
	}
	for _, f := range []string{"network.net.xml", "vtypes.add.xml", "detectors.add.xml", "geometry.json.gz"} {
		sum, _, err := osm.Hash(filepath.Join(dir, f))
		if err != nil {
			return err
		}
		v.Files[fmt.Sprintf("versions/%d/%s", v.Number, f)] = sum
	}
	return nil
}

// SaveIntersection validates and stores an edited intersection in the
// draft (INT-01..09). Movements (links) come from the network and cannot
// be edited here; green states are derived from the groups. confirm marks
// the intersection as reviewed.
func (e *Editor) SaveIntersection(ctx context.Context, n *model.Network, edited model.Intersection, confirm bool, minimums model.TimingDefaults) (*model.Intersection, error) {
	edited.Verified = confirm
	saved, err := e.SaveIntersections(ctx, n, []model.Intersection{edited}, minimums)
	if err != nil {
		return nil, err
	}
	return &saved[0], nil
}

// SaveIntersections stores several edited intersections in the draft as one
// change: all of them are validated first, and nothing is saved unless all
// are valid. Each keeps the Verified flag it is given.
func (e *Editor) SaveIntersections(ctx context.Context, n *model.Network, edited []model.Intersection, minimums model.TimingDefaults) ([]model.Intersection, error) {
	defer e.lock(n.ID)()
	if n.DraftVersion == 0 {
		// Refused edits must not leave an empty draft behind.
		previews, err := e.PreviewIntersections(ctx, n, edited, minimums)
		if err != nil {
			return nil, err
		}
		var all []string
		for _, p := range previews {
			all = append(all, p.Problems...)
		}
		if len(all) > 0 {
			return nil, &ErrInvalid{all}
		}
	}
	v, inters, err := e.Draft(ctx, n)
	if err != nil {
		return nil, err
	}
	net, err := e.readNet(n, v.Number)
	if err != nil {
		return nil, err
	}
	saved, problems, err := prepareIntersections(net, n, inters, edited, minimums)
	if err != nil {
		return nil, err
	}
	var all []string
	for _, p := range problems {
		all = append(all, p...)
	}
	if len(all) > 0 {
		return nil, &ErrInvalid{all}
	}
	for _, in := range saved {
		v.Changes = append(v.Changes, "Edited "+in.Name)
	}
	if err := e.writeDerived(n, v, net, inters); err != nil {
		return nil, err
	}
	if err := e.Store.SaveVersion(ctx, v, inters); err != nil {
		return nil, err
	}
	return saved, nil
}

// Preview is the outcome of edits checked without saving them.
type Preview struct {
	Version      int                `json:"version"` // the draft, or the active version a draft would be made from
	Intersection model.Intersection `json:"intersection"`
	Before       model.Intersection `json:"before"`
	Problems     []string           `json:"problems"`
	Changes      []string           `json:"changes"`
}

// PreviewIntersections validates edits as SaveIntersections would, against
// the draft or, when there is none, the active version, without creating a
// draft or saving anything. It returns one preview per edit.
func (e *Editor) PreviewIntersections(ctx context.Context, n *model.Network, edited []model.Intersection, minimums model.TimingDefaults) ([]Preview, error) {
	num := n.DraftVersion
	if num == 0 {
		num = n.ActiveVersion
	}
	v, err := e.Store.GetVersion(ctx, n.ID, num)
	if err != nil {
		return nil, err
	}
	inters, err := e.Store.ListIntersections(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	before := map[string]model.Intersection{}
	for _, in := range inters {
		before[in.ID] = in
	}
	net, err := e.readNet(n, v.Number)
	if err != nil {
		return nil, err
	}
	prepared, problems, err := prepareIntersections(net, n, inters, edited, minimums)
	if err != nil {
		return nil, err
	}
	out := make([]Preview, len(prepared))
	for i, in := range prepared {
		b := before[in.ID]
		out[i] = Preview{Version: v.Number, Intersection: in, Before: b, Problems: problems[i], Changes: DescribeChanges(&b, &in)}
		if out[i].Problems == nil {
			out[i].Problems = []string{}
		}
	}
	return out, nil
}

// prepareIntersections applies edits to inters (in place, for the valid
// ones) and returns the resulting intersections in the order of edited,
// with each one's validation problems (prefixed with its name when there are
// several).
func prepareIntersections(net *sumonet.Network, n *model.Network, inters []model.Intersection, edited []model.Intersection, minimums model.TimingDefaults) ([]model.Intersection, [][]string, error) {
	var saved []model.Intersection
	var problems [][]string
	seen := map[string]bool{}
	for _, ed := range edited {
		idx := -1
		for i := range inters {
			if inters[i].ID == ed.ID {
				idx = i
			}
		}
		if idx < 0 {
			return nil, nil, store.ErrNotFound
		}
		if seen[ed.ID] {
			return nil, nil, &ErrInvalid{[]string{inters[idx].Name + " is edited twice in one change."}}
		}
		seen[ed.ID] = true
		cur := inters[idx]
		in := cur
		in.Name, in.ExternalRef = strings.TrimSpace(ed.Name), strings.TrimSpace(ed.ExternalRef)
		in.SignalGroups, in.Stages, in.Plans, in.Schedule = ed.SignalGroups, ed.Stages, ed.Plans, ed.Schedule
		in.Transitions, in.Intergreens, in.Timing = ed.Transitions, ed.Intergreens, ed.Timing
		in.Detectors = append([]model.Detector(nil), ed.Detectors...)
		for i := range in.Detectors {
			d := &in.Detectors[i]
			if at, ok := net.PositionOnLane(d.Lane, d.PosM+d.LengthM/2); ok {
				d.Lon, d.Lat = at.Lon, at.Lat
			}
			if d.Name == "" {
				d.Name = ids.DeviceName(in.DeviceName, d.ID)
			}
			if !detectorUnchanged(cur.Detectors, *d) {
				d.Auto = false
			}
		}
		GreenStates(net, &in, n.DrivingSide == "left")
		p := Validate(net, &in, minimums)
		if len(p) > 0 && len(edited) > 1 {
			for i := range p {
				p[i] = in.Name + ": " + p[i]
			}
		}
		if len(p) == 0 {
			in.Controllable, in.ConversionError = true, ""
			in.Verified = ed.Verified
			inters[idx] = in
		}
		saved = append(saved, in)
		problems = append(problems, p)
	}
	return saved, problems, nil
}

// DescribeChanges lists what differs between two versions of an
// intersection, for previews.
func DescribeChanges(a, b *model.Intersection) []string {
	var out []string
	if a.Name != b.Name {
		out = append(out, fmt.Sprintf("Name %q → %q", a.Name, b.Name))
	}
	if a.ExternalRef != b.ExternalRef {
		out = append(out, fmt.Sprintf("External reference %q → %q", a.ExternalRef, b.ExternalRef))
	}
	if a.Verified != b.Verified {
		out = append(out, fmt.Sprintf("Reviewed %v → %v", a.Verified, b.Verified))
	}
	ga := map[string]model.SignalGroup{}
	for _, g := range a.SignalGroups {
		ga[g.ID] = g
	}
	for _, g := range b.SignalGroups {
		o, ok := ga[g.ID]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("Signal group %s (%s) added with movements %v", g.ID, g.Name, g.Links))
		case o.Name != g.Name || o.Type != g.Type || fmt.Sprint(o.Links) != fmt.Sprint(g.Links) || o.MinGreenS != g.MinGreenS || o.AmberS != g.AmberS || o.ClearanceS != g.ClearanceS:
			out = append(out, fmt.Sprintf("Signal group %s: %s", g.ID, diffFields(
				[]string{"name", "type", "movements", "min green", "amber", "clearance"},
				[]any{o.Name, o.Type, o.Links, o.MinGreenS, o.AmberS, o.ClearanceS},
				[]any{g.Name, g.Type, g.Links, g.MinGreenS, g.AmberS, g.ClearanceS})))
		}
		delete(ga, g.ID)
	}
	for _, id := range sortedKeys(ga) {
		out = append(out, "Signal group "+id+" removed")
	}
	sa := map[string]model.Stage{}
	for _, s := range a.Stages {
		sa[s.ID] = s
	}
	for _, s := range b.Stages {
		o, ok := sa[s.ID]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("Stage %s (%s) added with groups %v", s.ID, s.Name, s.Groups))
		case o.Name != s.Name || fmt.Sprint(o.Groups) != fmt.Sprint(s.Groups) || o.MinGreenS != s.MinGreenS || o.MaxGreenS != s.MaxGreenS:
			out = append(out, fmt.Sprintf("Stage %s: %s", s.ID, diffFields(
				[]string{"name", "groups", "min green", "max green"},
				[]any{o.Name, o.Groups, o.MinGreenS, o.MaxGreenS},
				[]any{s.Name, s.Groups, s.MinGreenS, s.MaxGreenS})))
		}
		delete(sa, s.ID)
	}
	for _, id := range sortedKeys(sa) {
		out = append(out, "Stage "+id+" removed")
	}
	if fmt.Sprint(a.Intergreens) != fmt.Sprint(b.Intergreens) {
		out = append(out, fmt.Sprintf("Intergreens %v → %v", a.Intergreens, b.Intergreens))
	}
	if fmt.Sprint(a.Transitions) != fmt.Sprint(b.Transitions) {
		out = append(out, fmt.Sprintf("Permitted moves %v → %v", a.Transitions, b.Transitions))
	}
	if ta, tb := timingText(a.Timing), timingText(b.Timing); ta != tb {
		out = append(out, "Timing overrides "+ta+" → "+tb)
	}
	pa := map[string]model.Plan{}
	for _, p := range a.Plans {
		pa[p.ID] = p
	}
	for _, p := range b.Plans {
		o, ok := pa[p.ID]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("Plan %s (%s) added: offset %.0f s, stages %s", p.ID, p.Name, p.OffsetS, planStages(p)))
		case o.Name != p.Name || o.OffsetS != p.OffsetS || planStages(o) != planStages(p):
			out = append(out, fmt.Sprintf("Plan %s: %s", p.ID, diffFields([]string{"name", "offset", "stages"},
				[]any{o.Name, o.OffsetS, planStages(o)}, []any{p.Name, p.OffsetS, planStages(p)})))
		}
		delete(pa, p.ID)
	}
	for _, id := range sortedKeys(pa) {
		out = append(out, "Plan "+id+" removed")
	}
	if fmt.Sprint(a.Schedule) != fmt.Sprint(b.Schedule) {
		out = append(out, fmt.Sprintf("Schedule %s → %s", schedule(a.Schedule), schedule(b.Schedule)))
	}
	da := map[string]model.Detector{}
	for _, d := range a.Detectors {
		da[d.ID] = d
	}
	for _, d := range b.Detectors {
		o, ok := da[d.ID]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("Detector %s (%s) added on lane %s", d.ID, d.Name, d.Lane))
		case o.Name != d.Name:
			out = append(out, fmt.Sprintf("Detector %s renamed %s → %s", d.ID, o.Name, d.Name))
		case o.Lane != d.Lane || o.PosM != d.PosM || o.LengthM != d.LengthM || o.Type != d.Type || o.Purpose != d.Purpose:
			out = append(out, fmt.Sprintf("Detector %s moved or changed", d.ID))
		}
		delete(da, d.ID)
	}
	for _, id := range sortedKeys(da) {
		out = append(out, "Detector "+id+" removed")
	}
	return out
}

func timingText(t *model.TimingDefaults) string {
	if t == nil {
		return "none"
	}
	var parts []string
	for _, f := range []struct {
		name string
		v    float64
	}{{"amber", t.AmberS}, {"all-red", t.AllRedMinS}, {"red-amber", t.RedAmberS}, {"min green", t.MinGreenS}, {"ped walk", t.PedWalkMinS}, {"ped clearance", t.PedClearanceMinS}} {
		if f.v > 0 {
			parts = append(parts, fmt.Sprintf("%s %g s", f.name, f.v))
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

func diffFields(names []string, a, b []any) string {
	var parts []string
	for i := range names {
		if fmt.Sprint(a[i]) != fmt.Sprint(b[i]) {
			parts = append(parts, fmt.Sprintf("%s %v → %v", names[i], a[i], b[i]))
		}
	}
	return strings.Join(parts, ", ")
}

func planStages(p model.Plan) string {
	var parts []string
	for _, s := range p.Stages {
		parts = append(parts, fmt.Sprintf("%s %gs", s.Stage, s.GreenS))
	}
	return strings.Join(parts, ", ")
}

func schedule(list []model.ScheduleEntry) string {
	if len(list) == 0 {
		return "none"
	}
	var parts []string
	for _, e := range list {
		parts = append(parts, fmt.Sprintf("%s %s %s", strings.Join(e.DayTypes, "+"), e.Start, e.Plan))
	}
	return strings.Join(parts, "; ")
}

// fitDetectors moves or shortens detectors that no longer fit on their lane
// (lanes can get shorter when the network is regenerated). A detector keeps
// its distance from the stop line where it can: it ends 0.5 m before the
// lane end, like an imported stop-line detector, and is shortened only when
// the lane is too short for it.
func fitDetectors(net *sumonet.Network, dets []model.Detector) []model.Detector {
	out := make([]model.Detector, len(dets))
	for i, d := range dets {
		out[i] = d
		l := net.Lanes[d.Lane]
		if l == nil || d.PosM+d.LengthM <= l.Length {
			continue
		}
		dd := &out[i]
		end := math.Max(0, l.Length-0.5)
		dd.LengthM = math.Min(dd.LengthM, end)
		dd.PosM = math.Max(0, math.Round((end-dd.LengthM)*10)/10)
		dd.LengthM = math.Round(math.Min(dd.LengthM, l.Length-dd.PosM)*10) / 10
		if at, ok := net.PositionOnLane(dd.Lane, dd.PosM+dd.LengthM/2); ok {
			dd.Lon, dd.Lat = at.Lon, at.Lat
		}
	}
	return out
}

func detectorUnchanged(old []model.Detector, d model.Detector) bool {
	for _, o := range old {
		if o.ID == d.ID {
			return o.Lane == d.Lane && o.PosM == d.PosM && o.LengthM == d.LengthM && o.Type == d.Type && o.Purpose == d.Purpose
		}
	}
	return false
}

// ---- Network patches (NET-01..05) ----

// MergePatch adds edits to a cumulative patch. An edit of a road already in
// the patch updates only the fields it sets, since editors send just what
// changed: a later speed change must not undo an earlier lane count.
// Junction edits replace earlier ones.
func MergePatch(base *model.NetworkPatch, add model.NetworkPatch) *model.NetworkPatch {
	out := &model.NetworkPatch{}
	if base != nil {
		*out = *base
		out.Edges = append([]model.EdgePatch(nil), base.Edges...)
	}
	for _, ep := range add.Edges {
		merged := false
		for i := range out.Edges {
			if out.Edges[i].ID == ep.ID {
				out.Edges[i], merged = mergeEdgePatch(out.Edges[i], ep), true
			}
		}
		if !merged {
			out.Edges = append(out.Edges, ep)
		}
	}
	for _, jp := range add.Junctions {
		replaced := false
		for i := range out.Junctions {
			if out.Junctions[i].ID == jp.ID {
				out.Junctions[i], replaced = jp, true
			}
		}
		if !replaced {
			out.Junctions = append(out.Junctions, jp)
		}
	}
	for _, cp := range add.Connections {
		key := fmt.Sprintf("%s|%d|%s|%d", cp.From, cp.FromLane, cp.To, cp.ToLane)
		kept := out.Connections[:0:0]
		for _, o := range out.Connections {
			if fmt.Sprintf("%s|%d|%s|%d", o.From, o.FromLane, o.To, o.ToLane) != key {
				kept = append(kept, o)
			}
		}
		out.Connections = append(kept, cp)
	}
	return out
}

// mergeEdgePatch overlays the fields set in b on a; lanes merge by index.
func mergeEdgePatch(a, b model.EdgePatch) model.EdgePatch {
	if b.NumLanes > 0 {
		a.NumLanes = b.NumLanes
	}
	if b.SpeedMS > 0 {
		a.SpeedMS = b.SpeedMS
	}
	if b.Name != nil {
		a.Name = b.Name
	}
	if b.Priority != nil {
		a.Priority = b.Priority
	}
	if b.Delete {
		a.Delete = true
	}
	lanes := append([]model.LanePatch(nil), a.Lanes...)
	for _, lb := range b.Lanes {
		found := false
		for i := range lanes {
			if lanes[i].Index == lb.Index {
				found = true
				if lb.WidthM > 0 {
					lanes[i].WidthM = lb.WidthM
				}
				if len(lb.Allow) > 0 {
					lanes[i].Allow = lb.Allow
				}
			}
		}
		if !found {
			lanes = append(lanes, lb)
		}
	}
	// Edits of lanes a later lane count removed would make netconvert fail.
	a.Lanes = lanes[:0]
	for _, l := range lanes {
		if a.NumLanes == 0 || l.Index < a.NumLanes {
			a.Lanes = append(a.Lanes, l)
		}
	}
	if len(a.Lanes) == 0 {
		a.Lanes = nil
	}
	return a
}

func attr(name, value string) xml.Attr { return xml.Attr{Name: xml.Name{Local: name}, Value: value} }

// writePatchFiles writes netconvert plain-XML patch files.
func writePatchFiles(dir string, p *model.NetworkPatch) (edg, nod, con string, err error) {
	var eb, nb, cb strings.Builder
	eb.WriteString("<edges>\n")
	for _, e := range p.Edges {
		if e.Delete {
			fmt.Fprintf(&eb, "  <delete id=\"%s\"/>\n", esc(e.ID))
			continue
		}
		fmt.Fprintf(&eb, `  <edge id="%s"`, esc(e.ID))
		if e.NumLanes > 0 {
			fmt.Fprintf(&eb, ` numLanes="%d"`, e.NumLanes)
		}
		if e.SpeedMS > 0 {
			fmt.Fprintf(&eb, ` speed="%.2f"`, e.SpeedMS)
		}
		if e.Name != nil {
			fmt.Fprintf(&eb, ` name="%s"`, esc(*e.Name))
		}
		if e.Priority != nil {
			fmt.Fprintf(&eb, ` priority="%d"`, *e.Priority)
		}
		eb.WriteString(">\n")
		for _, l := range e.Lanes {
			fmt.Fprintf(&eb, `    <lane index="%d"`, l.Index)
			if l.WidthM > 0 {
				fmt.Fprintf(&eb, ` width="%.2f"`, l.WidthM)
			}
			if len(l.Allow) > 0 {
				fmt.Fprintf(&eb, ` allow="%s"`, esc(strings.Join(l.Allow, " ")))
			}
			eb.WriteString("/>\n")
		}
		eb.WriteString("  </edge>\n")
	}
	eb.WriteString("</edges>\n")
	nb.WriteString("<nodes>\n")
	for _, j := range p.Junctions {
		fmt.Fprintf(&nb, `  <node id="%s" type="%s"`, esc(j.ID), esc(j.Type))
		if j.TLCluster != "" {
			fmt.Fprintf(&nb, ` tl="%s"`, esc(j.TLCluster))
		}
		nb.WriteString("/>\n")
	}
	nb.WriteString("</nodes>\n")
	cb.WriteString("<connections>\n")
	for _, c := range p.Connections {
		tag := "connection"
		if c.Delete {
			tag = "delete"
		}
		fmt.Fprintf(&cb, `  <%s from="%s" to="%s" fromLane="%d" toLane="%d"/>`+"\n", tag, esc(c.From), esc(c.To), c.FromLane, c.ToLane)
	}
	cb.WriteString("</connections>\n")
	edg, nod, con = filepath.Join(dir, "patch.edg.xml"), filepath.Join(dir, "patch.nod.xml"), filepath.Join(dir, "patch.con.xml")
	for path, body := range map[string]string{edg: eb.String(), nod: nb.String(), con: cb.String()} {
		if err = os.WriteFile(path, []byte(body), 0o644); err != nil {
			return
		}
	}
	return
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return strings.ReplaceAll(b.String(), `"`, "&#34;")
}

// checkPatch validates edits against the network before running netconvert.
func checkPatch(net *sumonet.Network, p model.NetworkPatch) []string {
	var errs []string
	for _, e := range p.Edges {
		edge := net.Edges[e.ID]
		if edge == nil || !edge.Normal() {
			errs = append(errs, fmt.Sprintf("Edge %s does not exist.", e.ID))
			continue
		}
		if e.NumLanes < 0 || e.NumLanes > 8 {
			errs = append(errs, fmt.Sprintf("Edge %s: lanes must be between 1 and 8.", e.ID))
		}
		if e.SpeedMS < 0 || e.SpeedMS > 50 {
			errs = append(errs, fmt.Sprintf("Edge %s: speed must be at most 50 m/s (180 km/h).", e.ID))
		}
		for _, l := range e.Lanes {
			lanes := len(edge.Lanes)
			if e.NumLanes > 0 {
				lanes = e.NumLanes
			}
			if l.Index < 0 || l.Index >= lanes {
				errs = append(errs, fmt.Sprintf("Edge %s has no lane %d.", e.ID, l.Index))
			}
			if l.WidthM != 0 && (l.WidthM < 2 || l.WidthM > 6) {
				errs = append(errs, fmt.Sprintf("Edge %s lane %d: width must be 2 to 6 m.", e.ID, l.Index))
			}
		}
	}
	for _, j := range p.Junctions {
		if net.Junctions[j.ID] == nil {
			errs = append(errs, fmt.Sprintf("Junction %s does not exist.", j.ID))
		}
		switch j.Type {
		case "traffic_light", "priority", "right_before_left", "allway_stop", "priority_stop":
		default:
			errs = append(errs, fmt.Sprintf("Junction %s: unknown type %q.", j.ID, j.Type))
		}
	}
	for _, c := range p.Connections {
		if net.Edges[c.From] == nil || net.Edges[c.To] == nil {
			errs = append(errs, fmt.Sprintf("Connection %s→%s refers to an unknown edge.", c.From, c.To))
		}
	}
	return errs
}

// linkSignature identifies an intersection's movements.
func linkSignature(in *model.Intersection) string {
	parts := make([]string, len(in.Links))
	for i, l := range in.Links {
		parts[i] = fmt.Sprintf("%d:%s>%s", l.Index, l.FromLane, l.ToLane)
	}
	return strings.Join(parts, ",")
}

// RegenerateResult summarises a regeneration.
type RegenerateResult struct {
	Version *model.NetworkVersion `json:"version"`
	Diff    []string              `json:"diff"`
}

// ApplyPatch adds edits to the draft's patch, regenerates the network with
// netconvert from version 1, rebuilds intersections keeping edited ones
// whose movements are unchanged, validates, and records the differences
// from the base version (NET-05).
func (e *Editor) ApplyPatch(ctx context.Context, n *model.Network, add model.NetworkPatch, step func(name, state, detail string)) (*RegenerateResult, string, error) {
	defer e.lock(n.ID)()
	v, oldInters, err := e.Draft(ctx, n)
	if err != nil {
		return nil, "", err
	}
	cur, err := e.readNet(n, v.Number)
	if err != nil {
		return nil, "", err
	}
	if problems := checkPatch(cur, add); len(problems) > 0 {
		return nil, "", &ErrInvalid{problems}
	}
	patch := MergePatch(v.Patch, add)
	inters, logTail, err := e.regenerate(ctx, n, v, oldInters, e.baseNet(n, v), patch, step)
	if err != nil {
		return nil, logTail, err
	}
	v.Changes = append(v.Changes, describePatch(add)...)
	if err := e.Store.SaveVersion(ctx, v, inters); err != nil {
		return nil, "", err
	}
	step("validate", "done", fmt.Sprintf("%d errors, %d warnings", v.Health.Counts["error"], v.Health.Counts["warning"]))
	return &RegenerateResult{Version: v, Diff: v.Diff}, "", nil
}

// baseNet is the unpatched network a draft's patch applies to: the
// draft's own refreshed base (NET-07) or the original import.
func (e *Editor) baseNet(n *model.Network, v *model.NetworkVersion) string {
	own := filepath.Join(e.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number), "base.net.xml")
	if _, err := os.Stat(own); err == nil {
		return own
	}
	return filepath.Join(e.Layout.Version(n.Tenant, n.Scope, n.ID, 1), "network.net.xml")
}

// regenerate applies patch to baseNet with netconvert, rebuilds the
// intersections keeping edited ones whose movements are unchanged, load
// tests the result and records health, stats and the differences from the
// version the draft was made from. The caller saves the version.
func (e *Editor) regenerate(ctx context.Context, n *model.Network, v *model.NetworkVersion, oldInters []model.Intersection, baseNet string, patch *model.NetworkPatch, step func(name, state, detail string)) ([]model.Intersection, string, error) {
	if patch == nil {
		patch = &model.NetworkPatch{}
	}
	dir := e.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number)
	step("convert", "running", "")
	edg, nod, con, err := writePatchFiles(dir, patch)
	if err != nil {
		return nil, "", err
	}
	out := filepath.Join(dir, "network.new.net.xml")
	args := []string{"--sumo-net-file", baseNet, "--edge-files", edg, "--node-files", nod, "--connection-files", con,
		"--output-file", out, "--tls.default-type", "static", "--no-warnings", "--no-turnarounds.except-deadend"}
	if n.DrivingSide == "left" {
		args = append(args, "--lefthand")
	}
	logPath := filepath.Join(dir, "netconvert-patch.log")
	if err := e.Tools.Run(ctx, "netconvert", args, dir, logPath, 5*time.Minute); err != nil {
		os.Remove(out)
		return nil, sumotools.Tail(logPath, 3000), fmt.Errorf("netconvert could not apply the edits: %w", err)
	}
	net, err := sumonet.ReadFile(out)
	if err != nil {
		return nil, "", err
	}
	step("convert", "done", fmt.Sprintf("%d edges, %d signals", len(net.NormalEdges()), len(net.TLOrder)))

	step("model", "running", "")
	fresh := importer.BuildIntersections(net)
	oldBy := map[string]model.Intersection{}
	for _, in := range oldInters {
		oldBy[in.TLID] = in
	}
	var inters []model.Intersection
	var changed []string
	for _, in := range fresh {
		old, ok := oldBy[in.TLID]
		switch {
		case ok && linkSignature(&old) == linkSignature(&in):
			inters = append(inters, old) // edits kept
		case ok:
			in.ID, in.Name, in.DeviceName, in.ExternalRef = old.ID, old.Name, old.DeviceName, old.ExternalRef
			var keep []model.Detector
			for _, d := range old.Detectors {
				if net.Lanes[d.Lane] != nil {
					keep = append(keep, d)
				}
			}
			if len(keep) > 0 {
				in.Detectors = keep
			}
			in.Verified = false
			inters = append(inters, in)
			changed = append(changed, fmt.Sprintf("Signal %s: movements changed; its signal plan was regenerated and needs review.", in.Name))
		default:
			inters = append(inters, in)
			changed = append(changed, fmt.Sprintf("Signal %s is new.", in.Name))
		}
	}
	freshTL := map[string]bool{}
	for _, in := range fresh {
		freshTL[in.TLID] = true
	}
	for _, old := range oldInters {
		if !freshTL[old.TLID] {
			changed = append(changed, fmt.Sprintf("Signal %s was removed.", old.Name))
		}
	}
	// Regenerated junction shapes can shorten lanes; keep every kept
	// detector on its lane so the intersections stay valid to edit.
	for i := range inters {
		inters[i].Detectors = fitDetectors(net, inters[i].Detectors)
	}
	step("model", "done", fmt.Sprintf("%d intersections", len(inters)))

	step("validate", "running", "")
	if err := os.Rename(out, filepath.Join(dir, "network.net.xml")); err != nil {
		return nil, "", err
	}
	if err := e.writeDerived(n, v, net, inters); err != nil {
		return nil, "", err
	}
	loadLog := filepath.Join(dir, "load-test.log")
	if err := e.Tools.Run(ctx, "sumo", []string{"--net-file", filepath.Join(dir, "network.net.xml"), "--additional-files",
		filepath.Join(dir, "vtypes.add.xml") + "," + filepath.Join(dir, "detectors.add.xml"), "--begin", "0", "--end", "1", "--no-step-log", "--no-warnings"},
		dir, loadLog, 2*time.Minute); err != nil {
		return nil, sumotools.Tail(loadLog, 3000), fmt.Errorf("SUMO could not load the edited network: %w", err)
	}
	entries, exits := boundary(net)
	v.Health = importer.Health(net, inters, entries, exits)
	base, err := e.readNet(n, v.BaseNumber)
	if err == nil {
		v.Diff = append(networkDiff(base, net), changed...)
	}
	v.Patch = patch
	if patch.Empty() {
		v.Patch = nil
	}
	v.BBox, v.Stats.Edges, v.Stats.Signals, v.Stats.Intersections = net.BBox(), len(net.NormalEdges()), len(net.TLOrder), len(inters)
	controllable, detectors := 0, 0
	for _, in := range inters {
		if in.Controllable {
			controllable++
		}
		detectors += len(in.Detectors)
	}
	v.Stats.Controllable, v.Stats.Detectors = controllable, detectors
	return inters, "", nil
}

func boundary(net *sumonet.Network) (entries, exits map[string]bool) {
	in, out := map[string]int{}, map[string]int{}
	for _, e := range net.NormalEdges() {
		in[e.To]++
		out[e.From]++
	}
	entries, exits = map[string]bool{}, map[string]bool{}
	for _, e := range net.NormalEdges() {
		if in[e.From] == 0 || (in[e.From] == 1 && out[e.From] == 1) {
			entries[e.ID] = true
		}
		if out[e.To] == 0 || (out[e.To] == 1 && in[e.To] == 1) {
			exits[e.ID] = true
		}
	}
	return
}

func describePatch(p model.NetworkPatch) []string {
	var out []string
	for _, e := range p.Edges {
		if e.Delete {
			out = append(out, fmt.Sprintf("Edge %s: removed", e.ID))
			continue
		}
		var what []string
		if e.NumLanes > 0 {
			what = append(what, fmt.Sprintf("%d lanes", e.NumLanes))
		}
		if e.SpeedMS > 0 {
			what = append(what, fmt.Sprintf("%.0f km/h", e.SpeedMS*3.6))
		}
		if e.Name != nil {
			what = append(what, "name "+*e.Name)
		}
		if e.Priority != nil {
			what = append(what, fmt.Sprintf("priority %d", *e.Priority))
		}
		if len(e.Lanes) > 0 {
			what = append(what, fmt.Sprintf("%d lane changes", len(e.Lanes)))
		}
		out = append(out, fmt.Sprintf("Edge %s: %s", e.ID, strings.Join(what, ", ")))
	}
	for _, j := range p.Junctions {
		out = append(out, fmt.Sprintf("Junction %s: %s", j.ID, strings.ReplaceAll(j.Type, "_", " ")))
	}
	for _, c := range p.Connections {
		verb := "added"
		if c.Delete {
			verb = "removed"
		}
		out = append(out, fmt.Sprintf("Turn %s lane %d → %s lane %d %s", c.From, c.FromLane, c.To, c.ToLane, verb))
	}
	return out
}

// networkDiff lists differences between two networks.
func networkDiff(a, b *sumonet.Network) []string {
	var out []string
	ea, eb := map[string]*sumonet.Edge{}, map[string]*sumonet.Edge{}
	for _, e := range a.NormalEdges() {
		ea[e.ID] = e
	}
	for _, e := range b.NormalEdges() {
		eb[e.ID] = e
	}
	var added, removed, changed []string
	for id, e := range eb {
		o, ok := ea[id]
		switch {
		case !ok:
			added = append(added, id)
		case len(o.Lanes) != len(e.Lanes):
			changed = append(changed, fmt.Sprintf("%s: %d → %d lanes", id, len(o.Lanes), len(e.Lanes)))
		case math.Abs(o.Speed()-e.Speed()) > 0.05:
			changed = append(changed, fmt.Sprintf("%s: %.0f → %.0f km/h", id, o.Speed()*3.6, e.Speed()*3.6))
		case o.Name != e.Name:
			changed = append(changed, fmt.Sprintf("%s: renamed %q → %q", id, o.Name, e.Name))
		default:
			for i := range e.Lanes {
				if o.Lanes[i].Allow != e.Lanes[i].Allow || math.Abs(o.Lanes[i].Width-e.Lanes[i].Width) > 0.01 {
					changed = append(changed, fmt.Sprintf("%s lane %d: permissions or width changed", id, i))
					break
				}
			}
		}
	}
	for id := range ea {
		if eb[id] == nil {
			removed = append(removed, id)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(changed)
	if len(added) > 0 {
		out = append(out, fmt.Sprintf("%d edges added: %s", len(added), short(added)))
	}
	if len(removed) > 0 {
		out = append(out, fmt.Sprintf("%d edges removed: %s (routes using them are dropped at run time)", len(removed), short(removed)))
	}
	out = append(out, changed...)
	ta, tb := map[string]bool{}, map[string]bool{}
	for _, t := range a.TLOrder {
		ta[t] = true
	}
	for _, t := range b.TLOrder {
		tb[t] = true
	}
	for t := range tb {
		if !ta[t] {
			out = append(out, "Traffic light "+t+" added")
		}
	}
	for t := range ta {
		if !tb[t] {
			out = append(out, "Traffic light "+t+" removed")
		}
	}
	ca, cb := map[string]bool{}, map[string]bool{}
	for _, c := range a.Connections {
		if ea[c.From] != nil {
			ca[fmt.Sprintf("%s_%d>%s_%d", c.From, c.FromLane, c.To, c.ToLane)] = true
		}
	}
	for _, c := range b.Connections {
		if eb[c.From] != nil {
			cb[fmt.Sprintf("%s_%d>%s_%d", c.From, c.FromLane, c.To, c.ToLane)] = true
		}
	}
	plus, minus := 0, 0
	for k := range cb {
		if !ca[k] {
			plus++
		}
	}
	for k := range ca {
		if !cb[k] {
			minus++
		}
	}
	if plus+minus > 0 {
		out = append(out, fmt.Sprintf("Turns: %d added, %d removed", plus, minus))
	}
	if len(out) == 0 {
		out = append(out, "No differences in roads or signals.")
	}
	return out
}

func short(list []string) string {
	if len(list) > 6 {
		return strings.Join(list[:6], ", ") + fmt.Sprintf(" and %d more", len(list)-6)
	}
	return strings.Join(list, ", ")
}

// Publish freezes the draft and makes it the active version (NET-06).
// moveScenarios moves scenarios on the previous active version to it.
func (e *Editor) Publish(ctx context.Context, n *model.Network, moveScenarios bool) (*model.NetworkVersion, int, error) {
	defer e.lock(n.ID)()
	if n.DraftVersion == 0 {
		return nil, 0, errors.New("there is no draft to publish")
	}
	v, err := e.Store.GetVersion(ctx, n.ID, n.DraftVersion)
	if err != nil {
		return nil, 0, err
	}
	inters, err := e.Store.ListIntersections(ctx, v.ID)
	if err != nil {
		return nil, 0, err
	}
	now := time.Now().UTC()
	prev := n.ActiveVersion
	v.State, v.PublishedAt = "published", &now
	if err := e.Store.SaveVersion(ctx, v, inters); err != nil {
		return nil, 0, err
	}
	n.ActiveVersion, n.DraftVersion = v.Number, 0
	if err := e.Store.UpdateNetwork(ctx, n, n.Revision); err != nil {
		return nil, 0, err
	}
	moved := 0
	if moveScenarios {
		list, _ := e.Store.ListScenarios(ctx, n.Tenant, n.Scope, n.ID)
		for i := range list {
			sc := &list[i]
			if sc.VersionNumber == prev || sc.VersionNumber == v.Number {
				if sc.VersionNumber != v.Number {
					sc.VersionNumber = v.Number
					if err := e.Store.UpdateScenario(ctx, sc, sc.Revision); err == nil {
						moved++
					}
				}
			}
		}
	}
	return v, moved, nil
}

// Discard deletes the draft.
func (e *Editor) Discard(ctx context.Context, n *model.Network) error {
	defer e.lock(n.ID)()
	if n.DraftVersion == 0 {
		return errors.New("there is no draft")
	}
	list, _ := e.Store.ListScenarios(ctx, n.Tenant, n.Scope, n.ID)
	for _, sc := range list {
		if sc.VersionNumber == n.DraftVersion {
			return fmt.Errorf("scenario %s uses the draft; move it back to version %d first", sc.Name, n.ActiveVersion)
		}
	}
	v, err := e.Store.GetVersion(ctx, n.ID, n.DraftVersion)
	if err != nil {
		return err
	}
	if err := e.Store.DeleteVersion(ctx, v.ID); err != nil {
		return err
	}
	os.RemoveAll(e.Layout.Version(n.Tenant, n.Scope, n.ID, v.Number))
	n.DraftVersion = 0
	return e.Store.UpdateNetwork(ctx, n, n.Revision)
}

// ---- Corridors (NET-08) ----

// Corridor finds the shortest driving path through intersections in order.
func Corridor(net *sumonet.Network, inters []model.Intersection, order []string) (model.Corridor, error) {
	c := model.Corridor{Intersections: order}
	if len(order) < 2 {
		return c, errors.New("a corridor needs at least two intersections")
	}
	byID := map[string]*model.Intersection{}
	for i := range inters {
		byID[inters[i].ID] = &inters[i]
	}
	junctions := func(id string) map[string]bool {
		in := byID[id]
		out := map[string]bool{}
		if in == nil {
			return out
		}
		for _, j := range in.Junctions {
			out[j] = true
		}
		for _, l := range in.Links {
			if e := net.Edges[l.FromEdge]; e != nil {
				out[e.To] = true
			}
		}
		return out
	}
	for k := 0; k+1 < len(order); k++ {
		from, to := junctions(order[k]), junctions(order[k+1])
		if len(from) == 0 || len(to) == 0 {
			return c, fmt.Errorf("unknown intersection in corridor")
		}
		path, err := shortestPath(net, from, to)
		if err != nil {
			return c, fmt.Errorf("no driving route from %s to %s", byID[order[k]].Name, byID[order[k+1]].Name)
		}
		for _, e := range path {
			c.Edges = append(c.Edges, e.ID)
			c.LengthM += e.Length()
			c.FreeFlowS += e.Length() / math.Max(e.Speed(), 1)
		}
	}
	c.LengthM, c.FreeFlowS = math.Round(c.LengthM), math.Round(c.FreeFlowS)
	return c, nil
}

// shortestPath runs Dijkstra over passenger edges from any junction in
// from to any junction in to.
func shortestPath(net *sumonet.Network, from, to map[string]bool) ([]*sumonet.Edge, error) {
	out := map[string][]*sumonet.Edge{}
	for _, e := range net.NormalEdges() {
		if len(e.Lanes) > 0 && e.Lanes[0].AllowsPassenger() {
			out[e.From] = append(out[e.From], e)
		}
	}
	dist := map[string]float64{}
	prev := map[string]*sumonet.Edge{}
	type item struct {
		node string
		d    float64
	}
	var queue []item
	for j := range from {
		dist[j] = 0
		queue = append(queue, item{j, 0})
	}
	done := map[string]bool{}
	for len(queue) > 0 {
		bi := 0
		for i := range queue {
			if queue[i].d < queue[bi].d {
				bi = i
			}
		}
		it := queue[bi]
		queue = append(queue[:bi], queue[bi+1:]...)
		if done[it.node] {
			continue
		}
		done[it.node] = true
		if to[it.node] && !from[it.node] {
			var path []*sumonet.Edge
			for n := it.node; prev[n] != nil; n = prev[n].From {
				path = append([]*sumonet.Edge{prev[n]}, path...)
				if from[prev[n].From] {
					break
				}
			}
			return path, nil
		}
		for _, e := range out[it.node] {
			d := it.d + e.Length()
			if old, ok := dist[e.To]; !ok || d < old {
				dist[e.To], prev[e.To] = d, e
				queue = append(queue, item{e.To, d})
			}
		}
	}
	return nil, errors.New("no path")
}
