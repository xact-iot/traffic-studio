package promote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"traffic-studio/internal/model"
	"traffic-studio/internal/store"
)

// Statuses of a dry run item (PRM-04).
const (
	StatusNew       = "new"
	StatusChanged   = "changed"
	StatusUnchanged = "unchanged"
	StatusConflict  = "conflict"
)

// Item is the dry-run result for one object.
type Item struct {
	Kind   string   `json:"kind"`
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Status string   `json:"status"`
	Diff   []string `json:"diff,omitempty"`
	Note   string   `json:"note,omitempty"`
	// Network versions: the number it has (unchanged) or will get (new).
	TargetVersion int `json:"target_version,omitempty"`
}

// Report is a dry run (PRM-04). Nothing changes while it is made.
type Report struct {
	Checksum        string         `json:"checksum"`
	Installation    string         `json:"installation"`
	ExportedBy      string         `json:"exported_by"`
	ExportedAt      string         `json:"exported_at"`
	Items           []Item         `json:"items"`
	Counts          map[string]int `json:"counts"`
	MissingSecrets  []Secret       `json:"missing_secrets"`
	MissingAdapters []string       `json:"missing_adapters"`
	Warnings        []string       `json:"warnings"`
	CanApply        bool           `json:"can_apply"`
}

// target is the current state of one object on this installation.
type target struct {
	exists bool
	hash   string
	doc    any
}

// plan holds the decisions behind a report, for Apply.
type plan struct {
	report   *Report
	versions map[string]int // version object ID -> target number
	targets  map[string]target
}

// lastApplied returns the hash an object had after the most recent applied
// promotion that touched it, if any.
func lastApplied(list []model.Promotion, kind, id string) (string, *model.Promotion) {
	for i := range list {
		p := &list[i]
		if p.Direction != "import" || p.State != "applied" {
			continue
		}
		for _, o := range p.Applied {
			if o.Kind == kind && o.ID == id {
				return o.AfterHash, p
			}
		}
	}
	return "", nil
}

func readJSON(dir, rel string, v any) error {
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

type versionDoc struct {
	Version       model.NetworkVersion `json:"version"`
	Intersections []model.Intersection `json:"intersections"`
}

// fieldDiff lists the keys whose values differ.
func fieldDiff(a, b map[string]any, labels map[string]string) []string {
	var out []string
	keys := make([]string, 0, len(b))
	for k := range b {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ra, _ := json.Marshal(a[k])
		rb, _ := json.Marshal(b[k])
		if string(ra) != string(rb) {
			label := labels[k]
			if label == "" {
				label = strings.ReplaceAll(k, "_", " ")
			}
			if len(ra) < 60 && len(rb) < 60 {
				out = append(out, fmt.Sprintf("%s: %s → %s", label, ra, rb))
			} else {
				out = append(out, label+" changed")
			}
		}
	}
	return out
}

func toMap(v any) map[string]any {
	raw, _ := json.Marshal(v)
	m := map[string]any{}
	json.Unmarshal(raw, &m)
	return m
}

// scenarioSections groups scenario fields for readable differences.
func scenarioSections(sc model.Scenario) map[string]any {
	return map[string]any{
		"name": sc.Name, "description": sc.Description, "tags": sc.Tags, "parent": sc.ParentID, "overrides": sc.Overrides,
		"window": []any{sc.Date, sc.DayType, sc.StartTime, sc.DurationS, sc.WarmupS},
		"demand": sc.Demand, "timing": sc.Timing, "sim": sc.Sim, "control": sc.Control,
		"incidents": sc.Incidents, "observability": sc.Observability, "variants": sc.Variants,
	}
}

func intersectionDiff(old, new []model.Intersection) []string {
	byID := map[string]model.Intersection{}
	for _, in := range old {
		in.VersionID = ""
		byID[in.ID] = in
	}
	var added, changed, removed []string
	seen := map[string]bool{}
	for _, in := range new {
		in.VersionID = ""
		seen[in.ID] = true
		o, ok := byID[in.ID]
		switch {
		case !ok:
			added = append(added, in.Name)
		case !reflect.DeepEqual(toMap(o), toMap(in)):
			changed = append(changed, in.Name)
		}
	}
	for _, in := range old {
		if !seen[in.ID] {
			removed = append(removed, in.Name)
		}
	}
	var out []string
	for _, x := range []struct {
		label string
		list  []string
	}{{"Intersections added", added}, {"Intersections changed", changed}, {"Intersections removed", removed}} {
		if len(x.list) > 0 {
			sort.Strings(x.list)
			if len(x.list) > 8 {
				x.list = append(x.list[:8], fmt.Sprintf("and %d more", len(x.list)-8))
			}
			out = append(out, x.label+": "+strings.Join(x.list, ", "))
		}
	}
	return out
}

// DryRun compares an extracted package with this installation (PRM-04).
func (p *Promoter) DryRun(ctx context.Context, tenant, scope, dir string, m *Manifest) (*Report, error) {
	pl, err := p.plan(ctx, p.Store, tenant, scope, dir, m)
	if err != nil {
		return nil, err
	}
	return pl.report, nil
}

func (p *Promoter) plan(ctx context.Context, st *store.Store, tenant, scope, dir string, m *Manifest) (*plan, error) {
	r := &Report{Checksum: m.Checksum, Installation: m.Installation, ExportedBy: m.ExportedBy, ExportedAt: m.ExportedAt.Format("2006-01-02 15:04 MST"),
		Counts: map[string]int{}, MissingSecrets: []Secret{}, MissingAdapters: []string{}, Warnings: []string{}}
	pl := &plan{report: r, versions: map[string]int{}, targets: map[string]target{}}
	if m.ServiceVersion != p.ServiceVersion {
		r.Warnings = append(r.Warnings, fmt.Sprintf("Service version differs: package %s, this installation %s.", m.ServiceVersion, p.ServiceVersion))
	}
	if majorMinor(m.SUMOVersion) != majorMinor(p.SUMOVersion) {
		r.Warnings = append(r.Warnings, fmt.Sprintf("SUMO version differs: package %s, this installation %s. Results may differ.", m.SUMOVersion, p.SUMOVersion))
	}
	history, err := st.ListPromotions(ctx, tenant, scope)
	if err != nil {
		return nil, err
	}
	// classify sets an item's status from hashes and promotion history.
	classify := func(it *Item, t target, incoming string) {
		switch {
		case !t.exists:
			it.Status = StatusNew
		case t.hash == incoming:
			it.Status = StatusUnchanged
		default:
			it.Status = StatusChanged
			if after, prev := lastApplied(history, it.Kind, it.ID); prev != nil && after != t.hash {
				it.Status = StatusConflict
				it.Note = fmt.Sprintf("Changed on this installation since it was promoted on %s.", prev.AppliedAt.Format("2006-01-02"))
			}
		}
		pl.targets[it.Kind+":"+it.ID] = t
	}
	names, err := st.ListNetworks(ctx, tenant, scope)
	if err != nil {
		return nil, err
	}
	nextNumber := map[string]int{}
	versionHash := map[string]string{} // version object ID -> hash (incoming)
	targetVersionHash := map[string]string{}
	for _, o := range m.Objects {
		if o.Kind == KindVersion {
			versionHash[o.ID] = o.Hash
		}
	}
	for _, o := range m.Objects {
		it := Item{Kind: o.Kind, ID: o.ID, Name: o.Name}
		switch o.Kind {
		case KindNetwork:
			var doc model.Network
			if err := readJSON(dir, o.Path, &doc); err != nil {
				return nil, err
			}
			cur, err := st.GetNetwork(ctx, tenant, scope, o.ID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			t := target{}
			if cur != nil {
				t = target{exists: true, hash: hashJSON(networkMeta(*cur)), doc: cur}
				if cur.Status != "ready" {
					it.Status, it.Note = StatusConflict, "The network on this installation is not ready."
				}
			}
			for _, other := range names {
				if other.ID != o.ID && strings.EqualFold(other.Name, doc.Name) {
					it.Status, it.Note = StatusConflict, fmt.Sprintf("Another network here is already called %q; rename one of them.", doc.Name)
				}
			}
			if it.Status == "" {
				classify(&it, t, o.Hash)
				if it.Status == StatusChanged || it.Status == StatusConflict {
					it.Diff = fieldDiff(networkMeta(*cur), networkMeta(doc), nil)
				}
			}
			pl.targets[o.Key()] = t
		case KindVersion:
			var doc versionDoc
			if err := readJSON(dir, o.Path, &doc); err != nil {
				return nil, err
			}
			it.Status = StatusNew
			versions, err := st.ListVersions(ctx, o.Network)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			var active []model.Intersection
			activeNum := 0
			if n, err := st.GetNetwork(ctx, tenant, scope, o.Network); err == nil {
				activeNum = n.ActiveVersion
			}
			for _, v := range versions {
				if v.State != "published" && v.State != "rolled_back" {
					continue
				}
				inters, err := st.ListIntersections(ctx, v.ID)
				if err != nil {
					return nil, err
				}
				h, err := VersionHash(p.Layout.Version(tenant, scope, o.Network, v.Number), inters)
				if err != nil {
					return nil, err
				}
				targetVersionHash[fmt.Sprintf("%s/%d", o.Network, v.Number)] = h
				if h == o.Hash && it.Status == StatusNew {
					it.Status, it.TargetVersion = StatusUnchanged, v.Number
					it.Note = fmt.Sprintf("Same as version %d here.", v.Number)
				}
				if v.Number == activeNum {
					active = inters
				}
			}
			if it.Status == StatusNew {
				if nextNumber[o.Network] == 0 {
					for _, v := range versions {
						nextNumber[o.Network] = max(nextNumber[o.Network], v.Number)
					}
				}
				nextNumber[o.Network]++
				it.TargetVersion = nextNumber[o.Network]
				if activeNum > 0 {
					it.Note = fmt.Sprintf("Will be added as version %d; version %d stays for existing runs.", it.TargetVersion, activeNum)
					it.Diff = intersectionDiff(active, doc.Intersections)
				} else {
					it.Note = fmt.Sprintf("Will be added as version %d.", it.TargetVersion)
				}
				it.Diff = append(it.Diff, fmt.Sprintf("%d edges, %d intersections (%d controllable)", doc.Version.Stats.Edges, doc.Version.Stats.Intersections, doc.Version.Stats.Controllable))
			}
			pl.versions[o.ID] = it.TargetVersion
		case KindScenario:
			var doc model.Scenario
			if err := readJSON(dir, o.Path, &doc); err != nil {
				return nil, err
			}
			cur, err := st.GetScenario(ctx, tenant, scope, o.ID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			t := target{}
			if cur != nil {
				cmp, err := p.scenarioDoc(tenant, scope, *cur)
				if err != nil {
					return nil, err
				}
				t = target{exists: true, hash: scenarioHash(cmp, targetVersionHash[fmt.Sprintf("%s/%d", cur.NetworkID, cur.VersionNumber)]), doc: cur}
				if cur.NetworkID != doc.NetworkID {
					it.Status, it.Note = StatusConflict, "A scenario with this ID belongs to another network here."
				}
			}
			if it.Status == "" {
				classify(&it, t, o.Hash)
				if it.Status == StatusChanged || it.Status == StatusConflict {
					cmp, _ := p.scenarioDoc(tenant, scope, *cur)
					in := doc
					for kind, ref := range demandFiles(&in) {
						for _, f := range o.Files {
							if *ref != "" && strings.Contains(f, "/demand/"+kind+"-") {
								sum, _ := fileHash(filepath.Join(dir, filepath.FromSlash(f)))
								*ref = "sha256:" + sum
							}
						}
					}
					it.Diff = fieldDiff(scenarioSections(cmp), scenarioSections(in), nil)
					vh := targetVersionHash[fmt.Sprintf("%s/%d", cur.NetworkID, cur.VersionNumber)]
					if vh != versionHash[fmt.Sprintf("%s/%d", doc.NetworkID, doc.VersionNumber)] {
						it.Diff = append(it.Diff, "network version changes")
					}
				}
			}
			pl.targets[o.Key()] = t
		case KindTemplate:
			var doc model.IncidentTemplate
			if err := readJSON(dir, o.Path, &doc); err != nil {
				return nil, err
			}
			cur, err := st.GetIncidentTemplate(ctx, tenant, scope, o.ID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			t := target{}
			if cur != nil {
				t = target{exists: true, hash: hashJSON(templateMeta(*cur)), doc: cur}
			}
			classify(&it, t, o.Hash)
			if cur != nil && it.Status != StatusUnchanged {
				it.Diff = fieldDiff(templateMeta(*cur), templateMeta(doc), nil)
			}
		case KindProfile:
			var doc model.RegionProfile
			if err := readJSON(dir, o.Path, &doc); err != nil {
				return nil, err
			}
			cur, ok := model.Profiles[o.ID]
			switch {
			case !ok:
				it.Status, it.Note = StatusConflict, "This installation does not have the region profile; upgrade the service."
			case hashJSON(cur) == o.Hash:
				it.Status = StatusUnchanged
			default:
				it.Status, it.Note = StatusChanged, "Region profiles are part of the service; this installation's profile is kept."
				it.Diff = fieldDiff(toMap(cur), toMap(doc), nil)
			}
		case KindAdapter:
			var doc model.Adapter
			if err := readJSON(dir, o.Path, &doc); err != nil {
				return nil, err
			}
			cur, _, err := st.GetAdapter(ctx, tenant, o.ID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			t := target{}
			if cur != nil {
				t = target{exists: true, hash: hashJSON(adapterMeta(*cur)), doc: cur}
			}
			classify(&it, t, o.Hash)
			if cur == nil {
				it.Note = "Registered disabled, without a key."
				r.MissingAdapters = append(r.MissingAdapters, doc.Name+" ("+doc.ID+")")
				for _, s := range m.Secrets {
					if s.Kind == KindAdapter && s.ID == o.ID {
						r.MissingSecrets = append(r.MissingSecrets, s)
					}
				}
			} else if it.Status != StatusUnchanged {
				it.Diff = fieldDiff(adapterMeta(*cur), adapterMeta(doc), nil)
			}
		default:
			return nil, fmt.Errorf("unknown object kind %q in the package", o.Kind)
		}
		r.Items = append(r.Items, it)
		r.Counts[it.Status]++
	}
	r.CanApply = r.Counts[StatusConflict] == 0
	return pl, nil
}

func majorMinor(v string) string {
	parts := strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3)
	if len(parts) >= 2 {
		return parts[0] + "." + parts[1]
	}
	return v
}
