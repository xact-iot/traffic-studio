package promote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"time"

	"traffic-studio/internal/control"
	"traffic-studio/internal/files"
	"traffic-studio/internal/model"
	"traffic-studio/internal/store"
)

// Promoter exports, plans, applies and rolls back packages.
type Promoter struct {
	Store          *store.Store
	Layout         files.Layout
	Installation   string
	ServiceVersion string
	SUMOVersion    string
}

// Selection is what an admin picks; dependencies are added (PRM-01).
type Selection struct {
	NetworkIDs   []string `json:"network_ids,omitempty"`
	ScenarioIDs  []string `json:"scenario_ids,omitempty"`
	TemplateIDs  []string `json:"template_ids,omitempty"`
	AdapterIDs   []string `json:"adapter_ids,omitempty"`
	AllTemplates bool     `json:"all_templates,omitempty"`
}

// versionFiles are copied with a network version.
var versionFiles = []string{"network.net.xml", "base.net.xml", "vtypes.add.xml", "detectors.add.xml", "geometry.json.gz", "traffic-signals.csv", "traffic-signals.geojson"}

// hashedVersionFiles define a version's content for comparison.
var hashedVersionFiles = []string{"network.net.xml", "vtypes.add.xml", "detectors.add.xml"}

// VersionHash identifies a network version's content across
// installations: the network files and the intersections.
func VersionHash(dir string, inters []model.Intersection) (string, error) {
	h := sha256.New()
	for _, f := range hashedVersionFiles {
		sum, err := fileHash(filepath.Join(dir, f))
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		fmt.Fprintf(h, "%s %s\n", f, sum)
	}
	list := append([]model.Intersection(nil), inters...)
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	for i := range list {
		list[i].VersionID = ""
	}
	raw, _ := json.Marshal(list)
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// demandFiles returns a scenario's own demand file references.
func demandFiles(sc *model.Scenario) map[string]*string {
	return map[string]*string{"trips": &sc.Demand.TripsFile, "routes": &sc.Demand.RoutesFile, "od": &sc.Demand.ODFile}
}

// scenarioDoc replaces demand file paths with content hashes so that
// comparisons ignore where the files are stored.
func (p *Promoter) scenarioDoc(tenant, scope string, sc model.Scenario) (model.Scenario, error) {
	for _, ref := range demandFiles(&sc) {
		if *ref == "" {
			continue
		}
		abs, err := p.Layout.Resolve(tenant, scope, sc.NetworkID, *ref)
		if err != nil {
			return sc, err
		}
		sum, err := fileHash(abs)
		if err != nil {
			return sc, fmt.Errorf("scenario %s: demand file %s: %w", sc.Name, *ref, err)
		}
		*ref = "sha256:" + sum
	}
	return sc, nil
}

func hashJSON(v any) string {
	raw, _ := json.Marshal(v)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// isAdapter reports whether a controller name refers to an adapter.
func isAdapter(name string) bool {
	if name == "" || name == "fixed_time" {
		return false
	}
	if _, native := control.NativePrograms[name]; native {
		return false
	}
	return control.Builtins[name] == nil
}

func controlAdapters(c model.ControlSettings, out map[string]bool) {
	if isAdapter(c.Default) {
		out[c.Default] = true
	}
	for _, a := range c.Assignments {
		if isAdapter(a.Controller) {
			out[a.Controller] = true
		}
	}
}

// Export writes a package of the selection and its dependencies to out.
func (p *Promoter) Export(ctx context.Context, tenant, scope, actor string, sel Selection, out string) (*Manifest, error) {
	work, err := os.MkdirTemp(filepath.Dir(out), ".export-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	m := &Manifest{Format: Format, Installation: p.Installation, ExportedBy: actor, ExportedAt: time.Now().UTC(),
		ServiceVersion: p.ServiceVersion, SUMOVersion: p.SUMOVersion, Files: map[string]string{}, Secrets: []Secret{},
		Excluded: []string{"runs and results", "audit logs", "live and digital twin history", "third-party data", "adapter keys and other secrets"}}
	add := func(rel string, src string) error {
		dst := filepath.Join(work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return err
		}
		if err := files.CopyFile(src, dst); err != nil {
			return err
		}
		sum, err := fileHash(dst)
		if err != nil {
			return err
		}
		m.Files[rel] = sum
		return nil
	}
	addJSON := func(rel string, v any) error {
		dst := filepath.Join(work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return err
		}
		raw, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(dst, raw, 0o640); err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		m.Files[rel] = hex.EncodeToString(sum[:])
		return nil
	}

	// Resolve scenarios with their parents.
	scenarios := map[string]*model.Scenario{}
	var order []string
	var addScenario func(id string) error
	addScenario = func(id string) error {
		if scenarios[id] != nil {
			return nil
		}
		sc, err := p.Store.GetScenario(ctx, tenant, scope, id)
		if err != nil {
			return fmt.Errorf("scenario %s: %w", id, err)
		}
		scenarios[id] = sc
		if sc.ParentID != "" {
			if err := addScenario(sc.ParentID); err != nil {
				return err
			}
		}
		order = append(order, id)
		return nil
	}
	for _, id := range sel.ScenarioIDs {
		if err := addScenario(id); err != nil {
			return nil, err
		}
	}
	// Networks and the versions they need.
	versions := map[string]map[int]bool{}
	need := func(networkID string, num int) {
		if versions[networkID] == nil {
			versions[networkID] = map[int]bool{}
		}
		if num > 0 {
			versions[networkID][num] = true
		}
	}
	for _, id := range sel.NetworkIDs {
		n, err := p.Store.GetNetwork(ctx, tenant, scope, id)
		if err != nil {
			return nil, fmt.Errorf("network %s: %w", id, err)
		}
		need(n.ID, n.ActiveVersion)
	}
	for _, id := range order {
		sc := scenarios[id]
		need(sc.NetworkID, sc.VersionNumber)
	}
	adapters := map[string]bool{}
	for _, id := range sel.AdapterIDs {
		adapters[id] = true
	}
	profiles := map[string]bool{}
	versionHashes := map[string]string{} // networkID/num -> hash
	netIDs := make([]string, 0, len(versions))
	for id := range versions {
		netIDs = append(netIDs, id)
	}
	sort.Strings(netIDs)
	for _, nid := range netIDs {
		n, err := p.Store.GetNetwork(ctx, tenant, scope, nid)
		if err != nil {
			return nil, fmt.Errorf("network %s: %w", nid, err)
		}
		if n.Status != "ready" {
			return nil, fmt.Errorf("network %s is not ready", n.Name)
		}
		if len(versions[nid]) == 0 {
			need(nid, n.ActiveVersion)
		}
		profiles[n.Region] = true
		doc := *n
		doc.DraftVersion, doc.Revision = 0, 0
		nums := make([]int, 0, len(versions[nid]))
		for num := range versions[nid] {
			nums = append(nums, num)
		}
		sort.Ints(nums)
		netObj := Object{Kind: KindNetwork, ID: n.ID, Name: n.Name, Path: "networks/" + n.ID + "/network.json", DependsOn: []string{KindProfile + ":" + n.Region}}
		for _, num := range nums {
			v, err := p.Store.GetVersion(ctx, n.ID, num)
			if err != nil {
				return nil, fmt.Errorf("network %s version %d: %w", n.Name, num, err)
			}
			if v.State != "published" {
				return nil, fmt.Errorf("network %s version %d is a draft; publish it first", n.Name, num)
			}
			inters, err := p.Store.ListIntersections(ctx, v.ID)
			if err != nil {
				return nil, err
			}
			dir := p.Layout.Version(tenant, scope, n.ID, num)
			hash, err := VersionHash(dir, inters)
			if err != nil {
				return nil, err
			}
			versionHashes[fmt.Sprintf("%s/%d", n.ID, num)] = hash
			base := fmt.Sprintf("networks/%s/versions/%d/", n.ID, num)
			obj := Object{Kind: KindVersion, ID: fmt.Sprintf("%s/%d", n.ID, num), Name: fmt.Sprintf("%s version %d", n.Name, num), Version: int64(num),
				Hash: hash, Path: base + "version.json", Network: n.ID, DependsOn: []string{KindNetwork + ":" + n.ID}}
			for _, f := range versionFiles {
				src := filepath.Join(dir, f)
				if _, err := os.Stat(src); err != nil {
					continue
				}
				if err := add(base+f, src); err != nil {
					return nil, err
				}
				obj.Files = append(obj.Files, base+f)
			}
			// The OSM snapshot the version was built from, and its patch.
			srcRel := v.SourceFile
			if srcRel == "" {
				srcRel = "source/source.osm.xml"
			}
			if abs, err := p.Layout.Resolve(tenant, scope, n.ID, srcRel); err == nil {
				if _, err := os.Stat(abs); err == nil {
					rel := "networks/" + n.ID + "/" + srcRel
					if _, done := m.Files[rel]; !done {
						if err := add(rel, abs); err != nil {
							return nil, err
						}
					}
					obj.Files = append(obj.Files, rel)
				}
			}
			vdoc := *v
			vdoc.ID, vdoc.State = "", "published"
			if err := addJSON(base+"version.json", map[string]any{"version": vdoc, "intersections": inters}); err != nil {
				return nil, err
			}
			m.Objects = append(m.Objects, obj)
			netObj.DependsOn = append(netObj.DependsOn, obj.Key())
		}
		netObj.Hash = hashJSON(networkMeta(doc))
		if err := addJSON(netObj.Path, doc); err != nil {
			return nil, err
		}
		m.Objects = append(m.Objects, netObj)
	}
	for _, id := range order {
		sc := scenarios[id]
		controlAdapters(sc.Control, adapters)
		for _, va := range sc.Variants {
			controlAdapters(va.Control, adapters)
		}
		base := "scenarios/" + sc.ID + "/"
		obj := Object{Kind: KindScenario, ID: sc.ID, Name: sc.Name, Version: sc.Revision, Path: base + "scenario.json", Network: sc.NetworkID,
			DependsOn: []string{fmt.Sprintf("%s:%s/%d", KindVersion, sc.NetworkID, sc.VersionNumber)}}
		if sc.ParentID != "" {
			obj.DependsOn = append(obj.DependsOn, KindScenario+":"+sc.ParentID)
		}
		for kind, ref := range demandFiles(sc) {
			if *ref == "" {
				continue
			}
			abs, err := p.Layout.Resolve(tenant, scope, sc.NetworkID, *ref)
			if err != nil {
				return nil, err
			}
			rel := base + "demand/" + kind + "-" + path.Base(*ref)
			if err := add(rel, abs); err != nil {
				return nil, fmt.Errorf("scenario %s: %w", sc.Name, err)
			}
			obj.Files = append(obj.Files, rel)
		}
		cmp, err := p.scenarioDoc(tenant, scope, *sc)
		if err != nil {
			return nil, err
		}
		obj.Hash = scenarioHash(cmp, versionHashes[fmt.Sprintf("%s/%d", sc.NetworkID, sc.VersionNumber)])
		if err := addJSON(obj.Path, sc); err != nil {
			return nil, err
		}
		m.Objects = append(m.Objects, obj)
	}
	// Incident templates.
	tpls, err := p.Store.ListIncidentTemplates(ctx, tenant, scope)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range sel.TemplateIDs {
		want[id] = true
	}
	for _, t := range tpls {
		if !sel.AllTemplates && !want[t.ID] {
			continue
		}
		delete(want, t.ID)
		doc := t
		doc.Revision = 0
		obj := Object{Kind: KindTemplate, ID: t.ID, Name: t.Name, Version: t.Revision, Hash: hashJSON(templateMeta(doc)), Path: "templates/" + t.ID + ".json"}
		if err := addJSON(obj.Path, doc); err != nil {
			return nil, err
		}
		m.Objects = append(m.Objects, obj)
	}
	for id := range want {
		return nil, fmt.Errorf("incident template %s was not found (built-in templates are on every installation)", id)
	}
	// Region profiles.
	for id := range profiles {
		pr, ok := model.Profiles[id]
		if !ok {
			continue
		}
		obj := Object{Kind: KindProfile, ID: id, Name: pr.Name, Hash: hashJSON(pr), Path: "profiles/" + id + ".json"}
		if err := addJSON(obj.Path, pr); err != nil {
			return nil, err
		}
		m.Objects = append(m.Objects, obj)
	}
	// Adapter registrations, without keys.
	ids := make([]string, 0, len(adapters))
	for id := range adapters {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		a, _, err := p.Store.GetAdapter(ctx, tenant, id)
		if err != nil {
			return nil, fmt.Errorf("adapter %s is used but not registered", id)
		}
		doc := *a
		doc.KeyHint = ""
		obj := Object{Kind: KindAdapter, ID: a.ID, Name: a.Name, Hash: hashJSON(adapterMeta(doc)), Path: "adapters/" + a.ID + ".json"}
		if err := addJSON(obj.Path, doc); err != nil {
			return nil, err
		}
		m.Objects = append(m.Objects, obj)
		m.Secrets = append(m.Secrets, Secret{Kind: KindAdapter, ID: a.ID, Name: a.Name, What: "Adapter key: rotate the key on the target and give it to the adapter's operator."})
	}
	if len(m.Objects) == 0 {
		return nil, fmt.Errorf("nothing to export")
	}
	m.Checksum = m.computeChecksum()
	if err := addJSON("manifest.json", m); err != nil {
		return nil, err
	}
	delete(m.Files, "manifest.json")
	if err := writeArchive(work, out); err != nil {
		os.Remove(out)
		return nil, err
	}
	return m, nil
}

// networkMeta is what a network's comparison covers: its configuration,
// not its versions or bookkeeping.
func networkMeta(n model.Network) map[string]any {
	return map[string]any{"name": n.Name, "description": n.Description, "device_name": n.DeviceName, "area": n.Area, "driving_side": n.DrivingSide,
		"region": n.Region, "time_zone": n.TimeZone, "corridors": n.Corridors, "default_scenario": n.DefaultScenario}
}

func templateMeta(t model.IncidentTemplate) map[string]any {
	return map[string]any{"name": t.Name, "description": t.Description, "category": t.Category, "incident": t.Incident}
}

func adapterMeta(a model.Adapter) map[string]any {
	return map[string]any{"name": a.Name, "description": a.Description}
}

// scenarioHash hashes a scenario document (demand files already replaced
// by their hashes) with its network version's hash.
func scenarioHash(sc model.Scenario, versionHash string) string {
	sc.Tenant, sc.Scope, sc.Revision, sc.CreatedAt, sc.UpdatedAt, sc.VersionNumber = "", "", 0, time.Time{}, time.Time{}, 0
	raw, _ := json.Marshal(sc)
	h := sha256.Sum256(append(raw, []byte(versionHash)...))
	return hex.EncodeToString(h[:])
}
