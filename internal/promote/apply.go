package promote

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"traffic-studio/internal/files"
	"traffic-studio/internal/model"
	"traffic-studio/internal/store"
)

// ErrConflicts is returned when a package has conflicts and overwrite was
// not requested.
var ErrConflicts = errors.New("the package has conflicts; resolve them or choose to overwrite")

// Apply applies an extracted package all or nothing (PRM-05, PRM-06):
// files are written to new locations first, then every database change is
// made in one transaction. Any failure removes the files and leaves the
// installation as it was. rec is updated with what was done.
func (p *Promoter) Apply(ctx context.Context, rec *model.Promotion, dir string, m *Manifest, actor string, overwrite bool) (*Report, error) {
	tenant, scope := rec.Tenant, rec.Scope
	var written []string // absolute paths to remove on failure
	cleanup := func() {
		for i := len(written) - 1; i >= 0; i-- {
			os.RemoveAll(written[i])
		}
	}
	var report *Report
	applied := []model.AppliedObject{}
	err := p.Store.WithTx(ctx, func(st *store.Store) error {
		pl, err := p.plan(ctx, st, tenant, scope, dir, m)
		if err != nil {
			return err
		}
		report = pl.report
		if !report.CanApply && !overwrite {
			return ErrConflicts
		}
		items := map[string]Item{}
		for _, it := range report.Items {
			items[it.Kind+":"+it.ID] = it
		}
		now := time.Now().UTC()
		note := fmt.Sprintf("Promoted from %s (package %s)", m.Installation, m.Checksum[:12])

		// Networks first (versions refer to them), then versions, then
		// scenarios parents first, templates and adapters.
		activeAfter := map[string]int{}
		for _, o := range m.Objects {
			if o.Kind == KindVersion && pl.versions[o.ID] > activeAfter[o.Network] {
				activeAfter[o.Network] = pl.versions[o.ID]
			}
		}
		for _, o := range m.Objects {
			if o.Kind != KindNetwork {
				continue
			}
			it := items[o.Key()]
			var doc model.Network
			if err := readJSON(dir, o.Path, &doc); err != nil {
				return err
			}
			ao := model.AppliedObject{Kind: o.Kind, ID: o.ID, Name: o.Name, Status: it.Status, AfterHash: o.Hash}
			cur, err := st.GetNetwork(ctx, tenant, scope, o.ID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if cur == nil {
				doc.Tenant, doc.Scope, doc.Status, doc.ActiveVersion, doc.DraftVersion = tenant, scope, "creating", 0, 0
				doc.CreatedBy = actor
				if err := st.CreateNetwork(ctx, &doc); err != nil {
					return err
				}
				written = append(written, p.Layout.Network(tenant, scope, doc.ID))
			} else {
				ao.Before, _ = json.Marshal(cur)
				ao.PrevActive = cur.ActiveVersion
			}
			applied = append(applied, ao)
		}
		for _, o := range m.Objects {
			if o.Kind != KindVersion {
				continue
			}
			it := items[o.Key()]
			num := pl.versions[o.ID]
			ao := model.AppliedObject{Kind: o.Kind, ID: o.ID, Name: o.Name, Status: it.Status, AfterHash: o.Hash, Version: num}
			if it.Status == StatusUnchanged {
				// A version a rollback set aside is published again.
				if v, err := st.GetVersion(ctx, o.Network, num); err == nil && v.State == "rolled_back" {
					v.State = "published"
					if err := st.SaveVersion(ctx, v, nil); err != nil {
						return err
					}
				}
			}
			if it.Status == StatusNew {
				var doc versionDoc
				if err := readJSON(dir, o.Path, &doc); err != nil {
					return err
				}
				vdir := p.Layout.Version(tenant, scope, o.Network, num)
				if _, err := os.Stat(vdir); err == nil {
					return fmt.Errorf("version directory %d of network %s already exists", num, o.Network)
				}
				if err := os.MkdirAll(vdir, 0o750); err != nil {
					return err
				}
				written = append(written, vdir)
				srcNum := strings.TrimPrefix(path.Dir(o.Path), "networks/"+o.Network+"/versions/")
				v := doc.Version
				v.ID, v.NetworkID, v.Number, v.State, v.BaseNumber, v.PublishedAt, v.CreatedAt = "", o.Network, num, "published", 0, &now, now
				v.Changes = append(v.Changes, note)
				v.Files = map[string]string{}
				for k, sum := range doc.Version.Files {
					v.Files[strings.Replace(k, "versions/"+srcNum+"/", fmt.Sprintf("versions/%d/", num), 1)] = sum
				}
				for _, f := range o.Files {
					rel := strings.TrimPrefix(f, "networks/"+o.Network+"/")
					var dst string
					if strings.HasPrefix(rel, "versions/") {
						dst = filepath.Join(vdir, path.Base(rel))
					} else {
						// The OSM snapshot: keep an identical existing file,
						// otherwise store it under a new name.
						abs, err := p.Layout.Resolve(tenant, scope, o.Network, rel)
						if err != nil {
							return err
						}
						want, _ := fileHash(filepath.Join(dir, filepath.FromSlash(f)))
						if have, err := fileHash(abs); err == nil && have == want {
							v.SourceFile = rel
							continue
						}
						rel = fmt.Sprintf("source/promoted-v%d-%s", num, path.Base(rel))
						dst, _ = p.Layout.Resolve(tenant, scope, o.Network, rel)
						v.SourceFile = rel
						v.Files[rel] = want
					}
					if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
						return err
					}
					if err := files.CopyFile(filepath.Join(dir, filepath.FromSlash(f)), dst); err != nil {
						return err
					}
					written = append(written, dst)
				}
				if err := st.SaveVersion(ctx, &v, doc.Intersections); err != nil {
					return err
				}
			}
			applied = append(applied, ao)
		}
		// Activate the newest promoted version of each network.
		for i := range applied {
			ao := &applied[i]
			if ao.Kind != KindNetwork {
				continue
			}
			o := m.Object(KindNetwork + ":" + ao.ID)
			var doc model.Network
			if err := readJSON(dir, o.Path, &doc); err != nil {
				return err
			}
			cur, err := st.GetNetwork(ctx, tenant, scope, ao.ID)
			if err != nil {
				return err
			}
			cur.Name, cur.Description, cur.DeviceName, cur.Area, cur.AreaKM2 = doc.Name, doc.Description, doc.DeviceName, doc.Area, doc.AreaKM2
			cur.DrivingSide, cur.DrivingSideSource, cur.Country, cur.Region, cur.TimeZone, cur.Corridors = doc.DrivingSide, doc.DrivingSideSource, doc.Country, doc.Region, doc.TimeZone, doc.Corridors
			cur.DefaultScenario = doc.DefaultScenario
			if m.Object(KindScenario+":"+doc.DefaultScenario) == nil {
				if ao.Status == StatusNew {
					cur.DefaultScenario = ""
				} else if prev, ok := pl.targets[KindNetwork+":"+ao.ID].doc.(*model.Network); ok {
					cur.DefaultScenario = prev.DefaultScenario
				}
			}
			cur.Status = "ready"
			if n := activeAfter[ao.ID]; n > 0 {
				if n != cur.ActiveVersion && ao.Status == StatusUnchanged {
					ao.Status = StatusChanged // a new version becomes active
				}
				cur.ActiveVersion = n
			}
			ao.Version = cur.ActiveVersion
			if err := st.UpdateNetwork(ctx, cur, 0); err != nil {
				return err
			}
		}
		// Scenarios, parents before children.
		var scen []Object
		for _, o := range m.Objects {
			if o.Kind == KindScenario {
				scen = append(scen, o)
			}
		}
		done := map[string]bool{}
		for len(done) < len(scen) {
			progressed := false
			for _, o := range scen {
				if done[o.ID] {
					continue
				}
				var doc model.Scenario
				if err := readJSON(dir, o.Path, &doc); err != nil {
					return err
				}
				if doc.ParentID != "" && m.Object(KindScenario+":"+doc.ParentID) != nil && !done[doc.ParentID] {
					continue
				}
				done[o.ID], progressed = true, true
				it := items[o.Key()]
				ao := model.AppliedObject{Kind: o.Kind, ID: o.ID, Name: o.Name, Status: it.Status}
				cur, err := st.GetScenario(ctx, tenant, scope, o.ID)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return err
				}
				if it.Status == StatusUnchanged {
					ao.AfterHash = o.Hash
					applied = append(applied, ao)
					continue
				}
				doc.Tenant, doc.Scope = tenant, scope
				doc.VersionNumber = pl.versions[fmt.Sprintf("%s/%d", doc.NetworkID, doc.VersionNumber)]
				// Demand files go to a new directory for this promotion.
				for kind, ref := range demandFiles(&doc) {
					if *ref == "" {
						continue
					}
					for _, f := range o.Files {
						if !strings.HasPrefix(f, "scenarios/"+o.ID+"/demand/"+kind+"-") {
							continue
						}
						rel := fmt.Sprintf("demand/promoted/%s/%s/%s", rec.ID, o.ID, path.Base(f))
						dst, err := p.Layout.Resolve(tenant, scope, doc.NetworkID, rel)
						if err != nil {
							return err
						}
						if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
							return err
						}
						if err := files.CopyFile(filepath.Join(dir, filepath.FromSlash(f)), dst); err != nil {
							return err
						}
						written = append(written, dst)
						ao.Files = append(ao.Files, rel)
						*ref = rel
					}
				}
				if cur == nil {
					if err := st.CreateScenario(ctx, &doc); err != nil {
						return err
					}
				} else {
					ao.Before, _ = json.Marshal(cur)
					doc.CreatedAt = cur.CreatedAt
					if err := st.UpdateScenario(ctx, &doc, cur.Revision); err != nil {
						return err
					}
				}
				ao.AfterHash = o.Hash
				applied = append(applied, ao)
			}
			if !progressed {
				return errors.New("scenario parents form a cycle")
			}
		}
		for _, o := range m.Objects {
			it := items[o.Key()]
			ao := model.AppliedObject{Kind: o.Kind, ID: o.ID, Name: o.Name, Status: it.Status, AfterHash: o.Hash}
			switch o.Kind {
			case KindTemplate:
				if it.Status != StatusUnchanged {
					var doc model.IncidentTemplate
					if err := readJSON(dir, o.Path, &doc); err != nil {
						return err
					}
					if cur, ok := pl.targets[o.Key()].doc.(*model.IncidentTemplate); ok {
						ao.Before, _ = json.Marshal(cur)
					}
					doc.Tenant, doc.Scope = tenant, scope
					if err := st.SaveIncidentTemplate(ctx, &doc, 0); err != nil {
						return err
					}
				}
			case KindAdapter:
				if it.Status != StatusUnchanged {
					var doc model.Adapter
					if err := readJSON(dir, o.Path, &doc); err != nil {
						return err
					}
					doc.Tenant = tenant
					if cur, ok := pl.targets[o.Key()].doc.(*model.Adapter); ok {
						ao.Before, _ = json.Marshal(cur)
						cur.Name, cur.Description = doc.Name, doc.Description
						if err := st.SaveAdapter(ctx, cur, ""); err != nil {
							return err
						}
					} else {
						// No usable key: the hash can never match one.
						b := make([]byte, 16)
						rand.Read(b)
						doc.Enabled, doc.KeyHint, doc.CreatedBy, doc.CreatedAt = false, "", actor, time.Time{}
						if err := st.SaveAdapter(ctx, &doc, "unset:"+hex.EncodeToString(b)); err != nil {
							return err
						}
					}
				}
			case KindProfile:
			default:
				continue
			}
			applied = append(applied, ao)
		}
		rec.State, rec.Applied, rec.AppliedBy, rec.AppliedAt, rec.Error = "applied", applied, actor, &now, ""
		rec.Report, _ = json.Marshal(report)
		return st.SavePromotion(ctx, rec)
	})
	if err != nil {
		cleanup()
		return report, err
	}
	return report, nil
}

// Rollback restores what a promotion changed (PRM-07). Created networks,
// scenarios, templates and adapters are removed unless they have runs;
// changed ones get their previous content back as a new revision, and
// networks their previous active version. Versions the promotion added
// stay for any runs that used them, marked rolled back.
func (p *Promoter) Rollback(ctx context.Context, rec *model.Promotion, actor string) error {
	if rec.State != "applied" {
		return fmt.Errorf("only an applied promotion can be rolled back (this one is %s)", rec.State)
	}
	tenant, scope := rec.Tenant, rec.Scope
	history, err := p.Store.ListPromotions(ctx, tenant, scope)
	if err != nil {
		return err
	}
	keys := map[string]bool{}
	for _, o := range rec.Applied {
		if o.Status != StatusUnchanged {
			keys[o.Kind+":"+o.ID] = true
		}
	}
	for _, other := range history {
		if other.ID == rec.ID || other.State != "applied" || other.AppliedAt == nil || !other.AppliedAt.After(*rec.AppliedAt) {
			continue
		}
		for _, o := range other.Applied {
			if o.Status != StatusUnchanged && keys[o.Kind+":"+o.ID] {
				return fmt.Errorf("a later promotion (%s) changed %s; roll that back first", other.ID, o.Name)
			}
		}
	}
	var removeDirs []string
	err = p.Store.WithTx(ctx, func(st *store.Store) error {
		// Reverse order of application: children before parents,
		// scenarios before versions before networks.
		list := make([]model.AppliedObject, len(rec.Applied))
		for i, o := range rec.Applied {
			list[len(list)-1-i] = o
		}
		rank := map[string]int{KindScenario: 0, KindTemplate: 0, KindAdapter: 0, KindVersion: 1, KindNetwork: 2, KindProfile: 3}
		sort.SliceStable(list, func(i, j int) bool { return rank[list[i].Kind] < rank[list[j].Kind] })
		for idx := range list {
			o := list[idx]
			if o.Status == StatusUnchanged {
				continue
			}
			switch o.Kind {
			case KindScenario:
				if o.Before == nil {
					runs, err := st.ScenarioRunIDs(ctx, tenant, scope, o.ID)
					if err != nil {
						return err
					}
					if len(runs) > 0 {
						return fmt.Errorf("scenario %s has %d runs since the promotion; delete them first", o.Name, len(runs))
					}
					if err := st.DeleteScenario(ctx, tenant, scope, o.ID, false); err != nil && !errors.Is(err, store.ErrNotFound) {
						return err
					}
					continue
				}
				var before model.Scenario
				if err := json.Unmarshal(o.Before, &before); err != nil {
					return err
				}
				cur, err := st.GetScenario(ctx, tenant, scope, o.ID)
				if err != nil {
					return err
				}
				before.Tenant, before.Scope = tenant, scope
				if err := st.UpdateScenario(ctx, &before, cur.Revision); err != nil {
					return err
				}
			case KindTemplate:
				if o.Before == nil {
					if err := st.DeleteIncidentTemplate(ctx, tenant, scope, o.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
						return err
					}
					continue
				}
				var before model.IncidentTemplate
				if err := json.Unmarshal(o.Before, &before); err != nil {
					return err
				}
				before.Tenant, before.Scope = tenant, scope
				if err := st.SaveIncidentTemplate(ctx, &before, 0); err != nil {
					return err
				}
			case KindAdapter:
				if o.Before == nil {
					if err := st.DeleteAdapter(ctx, tenant, o.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
						return err
					}
					continue
				}
				var before model.Adapter
				if err := json.Unmarshal(o.Before, &before); err != nil {
					return err
				}
				before.Tenant = tenant
				if err := st.SaveAdapter(ctx, &before, ""); err != nil {
					return err
				}
			case KindVersion:
				networkID := strings.SplitN(o.ID, "/", 2)[0]
				v, err := st.GetVersion(ctx, networkID, o.Version)
				if errors.Is(err, store.ErrNotFound) {
					continue
				} else if err != nil {
					return err
				}
				v.State = "rolled_back"
				if err := st.SaveVersion(ctx, v, nil); err != nil {
					return err
				}
			case KindNetwork:
				if o.Before == nil {
					runs, err := st.ListRuns(ctx, tenant, scope, o.ID, 1)
					if err != nil {
						return err
					}
					if len(runs) > 0 {
						return fmt.Errorf("network %s has runs since the promotion; delete them first", o.Name)
					}
					scs, err := st.ListScenarios(ctx, tenant, scope, o.ID)
					if err != nil {
						return err
					}
					if len(scs) > 0 {
						return fmt.Errorf("network %s has scenarios created after the promotion; delete them first", o.Name)
					}
					if err := st.DeleteNetwork(ctx, tenant, scope, o.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
						return err
					}
					removeDirs = append(removeDirs, p.Layout.Network(tenant, scope, o.ID))
					continue
				}
				var before model.Network
				if err := json.Unmarshal(o.Before, &before); err != nil {
					return err
				}
				cur, err := st.GetNetwork(ctx, tenant, scope, o.ID)
				if err != nil {
					return err
				}
				cur.Name, cur.Description, cur.DeviceName, cur.Corridors, cur.DefaultScenario = before.Name, before.Description, before.DeviceName, before.Corridors, before.DefaultScenario
				cur.Region, cur.TimeZone, cur.Area, cur.AreaKM2 = before.Region, before.TimeZone, before.Area, before.AreaKM2
				cur.ActiveVersion = o.PrevActive
				if err := st.UpdateNetwork(ctx, cur, 0); err != nil {
					return err
				}
			}
		}
		now := time.Now().UTC()
		rec.State, rec.RolledBackBy, rec.RolledBackAt = "rolled_back", actor, &now
		return st.SavePromotion(ctx, rec)
	})
	if err != nil {
		return err
	}
	for _, d := range removeDirs {
		os.RemoveAll(d)
	}
	return nil
}
