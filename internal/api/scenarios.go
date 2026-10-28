package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"traffic-studio/internal/control"
	"traffic-studio/internal/demand"
	"traffic-studio/internal/ids"
	"traffic-studio/internal/model"
	"traffic-studio/internal/scenario"
	"traffic-studio/internal/session"
	"traffic-studio/internal/store"
	"traffic-studio/internal/sumonet"
)

// scenarioView is a scenario as the Studio edits it: the stored document,
// the effective values after inheritance, and which sections are inherited.
type scenarioView struct {
	*model.Scenario
	Effective  *model.Scenario `json:"effective"`
	Inherited  []string        `json:"inherited"`
	ParentName string          `json:"parent_name,omitempty"`
	Children   []string        `json:"children,omitempty"`
	Overrides  map[string]any  `json:"intersection_timing_overrides,omitempty"`
}

func (s *Service) viewScenario(ctx context.Context, sc *model.Scenario, all []model.Scenario) (*scenarioView, error) {
	eff, lineage, err := scenario.Resolve(ctx, s.Store, sc)
	if err != nil {
		return nil, err
	}
	v := &scenarioView{Scenario: sc, Effective: eff, Inherited: scenario.Inherited(sc)}
	if len(lineage) > 1 {
		v.ParentName = lineage[1].Name
	}
	for _, o := range all {
		if o.ParentID == sc.ID {
			v.Children = append(v.Children, o.Name)
		}
	}
	return v, nil
}

func (s *Service) listScenarios(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID string `json:"network_id"`
		Query     string `json:"query"`
		Tag       string `json:"tag"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if _, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID); err != nil {
		return nil, err
	}
	list, err := s.Store.ListScenarios(ctx, c.Tenant, c.Scope, p.NetworkID)
	if err != nil {
		return nil, err
	}
	// Search (SCN-08): name, description and tags; tag filter is exact.
	q := strings.ToLower(strings.TrimSpace(p.Query))
	out := []model.Scenario{}
	tags := map[string]bool{}
	for _, sc := range list {
		for _, t := range sc.Tags {
			tags[t] = true
		}
		if p.Tag != "" && !contains(sc.Tags, p.Tag) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(sc.Name+" "+sc.Description+" "+strings.Join(sc.Tags, " ")), q) {
			continue
		}
		out = append(out, sc)
	}
	allTags := make([]string, 0, len(tags))
	for t := range tags {
		allTags = append(allTags, t)
	}
	sort.Strings(allTags)
	return map[string]any{"scenarios": out, "tags": allTags}, nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Service) getScenario(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	sc, err := s.Store.GetScenario(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, err
	}
	all, _ := s.Store.ListScenarios(ctx, c.Tenant, c.Scope, sc.NetworkID)
	return s.viewScenario(ctx, sc, all)
}

// createScenario duplicates a scenario, or derives one from a parent
// (SCN-02, SCN-03).
func (s *Service) createScenario(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		From        string   `json:"from"` // scenario to copy or derive from
		Derive      bool     `json:"derive"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Tags        []string `json:"tags"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	src, err := s.Store.GetScenario(ctx, c.Tenant, c.Scope, p.From)
	if err != nil {
		return nil, err
	}
	sc := *src
	sc.ID, sc.Revision = "", 0
	sc.Name = strings.TrimSpace(p.Name)
	sc.Description = p.Description
	if p.Tags != nil {
		sc.Tags = p.Tags
	}
	if p.Derive {
		eff, _, err := scenario.Resolve(ctx, s.Store, src)
		if err != nil {
			return nil, err
		}
		sc = *eff
		sc.ID, sc.Revision, sc.Name, sc.Description, sc.Tags = "", 0, strings.TrimSpace(p.Name), p.Description, p.Tags
		sc.ParentID, sc.Overrides = src.ID, nil
		if len(scenarioChain(ctx, s, src)) >= scenario.MaxDepth {
			return nil, errf("invalid", "Scenarios can be derived at most %d levels deep.", scenario.MaxDepth)
		}
	} else {
		// A duplicate is independent: freeze the effective values.
		eff, _, err := scenario.Resolve(ctx, s.Store, src)
		if err != nil {
			return nil, err
		}
		id, name, desc, tags := sc.ID, sc.Name, sc.Description, sc.Tags
		sc = *eff
		sc.ID, sc.Revision, sc.Name, sc.Description, sc.Tags = id, 0, name, desc, tags
		sc.ParentID, sc.Overrides = "", nil
	}
	if sc.Name == "" {
		return nil, errf("invalid", "Give the scenario a name.")
	}
	if len(sc.Tags) > 20 {
		return nil, errf("invalid", "At most 20 tags.")
	}
	if err := sc.Validate(); err != nil {
		return nil, errf("invalid", "%v", err)
	}
	if err := s.Store.CreateScenario(ctx, &sc); err != nil {
		return nil, err
	}
	how := "copy of"
	if p.Derive {
		how = "derived from"
	}
	s.audit(ctx, c, "create_scenario", sc.ID, "ok", how+" "+src.Name)
	all, _ := s.Store.ListScenarios(ctx, c.Tenant, c.Scope, sc.NetworkID)
	return s.viewScenario(ctx, &sc, all)
}

func scenarioChain(ctx context.Context, s *Service, sc *model.Scenario) []string {
	_, lineage, _ := scenario.Resolve(ctx, s.Store, sc)
	out := []string{}
	for _, l := range lineage {
		out = append(out, l.ID)
	}
	return out
}

func (s *Service) deleteScenario(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ID         string `json:"id"`
		DeleteRuns bool   `json:"delete_runs"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	sc, err := s.Store.GetScenario(ctx, c.Tenant, c.Scope, p.ID)
	if err != nil {
		return nil, err
	}
	all, _ := s.Store.ListScenarios(ctx, c.Tenant, c.Scope, sc.NetworkID)
	for _, o := range all {
		if o.ParentID == sc.ID {
			return nil, errf("conflict", "%s is derived from this scenario; delete or detach it first.", o.Name)
		}
	}
	if len(all) <= 1 {
		return nil, errf("conflict", "A network needs at least one scenario.")
	}
	n, _ := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, sc.NetworkID)
	runIDs, _ := s.Store.ScenarioRunIDs(ctx, c.Tenant, c.Scope, sc.ID)
	for _, id := range runIDs {
		if st, ok := s.Sessions.Status(c.Tenant, c.Scope, id); ok && model.RunActive(st.State) {
			return nil, errf("conflict", "A run of this scenario is active; stop it first.")
		}
	}
	var runs []*model.Run
	for _, id := range runIDs {
		if r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, id); err == nil {
			runs = append(runs, r)
		}
	}
	if err := s.Store.DeleteScenario(ctx, c.Tenant, c.Scope, sc.ID, p.DeleteRuns); err != nil {
		if errors.Is(err, store.ErrInUse) {
			return nil, errf("conflict", "%d runs use this scenario. Delete them too, or keep the scenario.", len(runIDs))
		}
		return nil, err
	}
	for _, r := range runs {
		s.Sessions.DeleteRunFiles(r)
	}
	if n != nil && n.DefaultScenario == sc.ID {
		for _, o := range all {
			if o.ID != sc.ID {
				n.DefaultScenario = o.ID
				s.Store.UpdateNetwork(ctx, n, n.Revision)
				break
			}
		}
	}
	s.audit(ctx, c, "delete_scenario", sc.ID, "ok", fmt.Sprintf("%s, %d runs deleted", sc.Name, len(runs)))
	return map[string]any{"deleted": sc.ID, "runs_deleted": len(runs)}, nil
}

type scenarioChanges struct {
	Name          *string                  `json:"name"`
	Description   *string                  `json:"description"`
	DayType       *string                  `json:"day_type"`
	Date          *string                  `json:"date"`
	StartTime     *string                  `json:"start_time"`
	DurationS     *int                     `json:"duration_s"`
	WarmupS       *int                     `json:"warmup_s"`
	Timing        *model.TimingDefaults    `json:"timing"`
	Seed          *int64                   `json:"seed"`
	StepLengthS   *float64                 `json:"step_length_s"`
	ControlS      *float64                 `json:"control_interval_s"`
	TeleportS     *int                     `json:"time_to_teleport_s"`
	RunScale      *float64                 `json:"demand_scale"`
	Tags          *[]string                `json:"tags"`
	Control       *model.ControlSettings   `json:"control"`
	Incidents     *[]model.Incident        `json:"incidents"`
	Observability *string                  `json:"observability"`
	Variants      *[]model.Variant         `json:"variants"`
	VehicleTypes  *[]model.VehicleTypeSpec `json:"vehicle_types"`
	Routes        *[]model.RouteFlow       `json:"routes"`
	Entries       *[]model.EntryFlow       `json:"entries"`
	Rerouting     *float64                 `json:"rerouting_share"`
	Emissions     *bool                    `json:"emissions"`
	// Inherit returns sections of a derived scenario to the parent's values.
	Inherit []string `json:"inherit"`
}

type updateScenarioPayload struct {
	ID       string          `json:"id"`
	Revision int64           `json:"revision"`
	Changes  scenarioChanges `json:"changes"`
}

func (s *Service) updateScenario(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p updateScenarioPayload
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	sc, err := s.Store.GetScenario(ctx, c.Tenant, c.Scope, p.ID)
	if err != nil {
		return nil, err
	}
	if p.Revision != sc.Revision {
		return nil, store.ErrConflict
	}
	// Edit the effective values, then keep only what the scenario owns.
	eff, _, err := scenario.Resolve(ctx, s.Store, sc)
	if err != nil {
		return nil, err
	}
	next := *eff
	next.Name, next.Description, next.Tags = sc.Name, sc.Description, sc.Tags
	next.ParentID, next.Overrides = sc.ParentID, append([]string(nil), sc.Overrides...)
	touched := map[string]bool{}
	ch := p.Changes
	// The time window is fixed by the generated demand until the demand
	// is regenerated with the demand editor.
	if (ch.StartTime != nil && *ch.StartTime != eff.StartTime) || (ch.DurationS != nil && *ch.DurationS != eff.DurationS) || (ch.WarmupS != nil && *ch.WarmupS != eff.WarmupS) {
		return nil, errf("invalid", "The time window is tied to the generated demand. Regenerate demand for a new window in the demand editor.")
	}
	if ch.Name != nil {
		next.Name = strings.TrimSpace(*ch.Name)
	}
	if ch.Description != nil {
		next.Description = *ch.Description
	}
	if ch.DayType != nil {
		next.DayType, touched["window"] = *ch.DayType, true
	}
	if ch.Date != nil {
		next.Date, touched["window"] = *ch.Date, true
	}
	if ch.Timing != nil {
		next.Timing, touched["timing"] = *ch.Timing, true
	}
	if ch.Seed != nil {
		next.Sim.Seed, touched["sim"] = *ch.Seed, true
	}
	if ch.StepLengthS != nil {
		next.Sim.StepLengthS, touched["sim"] = *ch.StepLengthS, true
		if next.Sim.ControlIntervalS < next.Sim.StepLengthS {
			next.Sim.ControlIntervalS = next.Sim.StepLengthS
		}
	}
	if ch.ControlS != nil {
		next.Sim.ControlIntervalS, touched["sim"] = *ch.ControlS, true
	}
	if ch.TeleportS != nil {
		next.Sim.TeleportS, touched["sim"] = *ch.TeleportS, true
	}
	if ch.RunScale != nil {
		if *ch.RunScale <= 0 || *ch.RunScale > 5 {
			return nil, errf("invalid", "Demand scale must be above 0 and at most 5.")
		}
		next.Demand.RunScale, touched["demand"] = *ch.RunScale, true
	}
	if ch.VehicleTypes != nil {
		next.Demand.Types, touched["demand"] = *ch.VehicleTypes, true
	}
	if ch.Routes != nil {
		next.Demand.Routes, touched["demand"] = *ch.Routes, true
	}
	if ch.Entries != nil {
		next.Demand.Entries, touched["demand"] = *ch.Entries, true
	}
	if ch.Rerouting != nil {
		next.Sim.ReroutingShare, touched["sim"] = *ch.Rerouting, true
	}
	if ch.Emissions != nil {
		next.Sim.Emissions, touched["sim"] = *ch.Emissions, true
	}
	if ch.Tags != nil {
		if len(*ch.Tags) > 20 {
			return nil, errf("invalid", "At most 20 tags.")
		}
		next.Tags = *ch.Tags
	}
	if ch.Control != nil {
		next.Control, touched["control"] = *ch.Control, true
	}
	if ch.Incidents != nil {
		next.Incidents, touched["incidents"] = *ch.Incidents, true
	}
	if ch.Observability != nil {
		next.Observability, touched["observability"] = *ch.Observability, true
	}
	if ch.Variants != nil {
		next.Variants, touched["variants"] = *ch.Variants, true
	}
	if err := s.checkScenarioSettings(ctx, c, &next); err != nil {
		return nil, err
	}
	if len(next.Description) > 2000 {
		return nil, errf("invalid", "The description is too long.")
	}
	if err := next.Validate(); err != nil {
		return nil, errf("invalid", "%v", err)
	}
	if next.ParentID != "" {
		for sec := range touched {
			if !contains(next.Overrides, sec) {
				next.Overrides = append(next.Overrides, sec)
			}
		}
		for _, sec := range ch.Inherit {
			if !contains(model.ScenarioSections, sec) {
				return nil, errf("invalid", "Unknown section %q.", sec)
			}
			out := next.Overrides[:0]
			for _, o := range next.Overrides {
				if o != sec {
					out = append(out, o)
				}
			}
			next.Overrides = out
		}
		sort.Strings(next.Overrides)
	} else if len(ch.Inherit) > 0 {
		return nil, errf("invalid", "This scenario has no parent to inherit from.")
	}
	next.ID, next.Tenant, next.Scope, next.NetworkID, next.CreatedAt = sc.ID, sc.Tenant, sc.Scope, sc.NetworkID, sc.CreatedAt
	if err := s.Store.UpdateScenario(ctx, &next, p.Revision); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "update_scenario", next.ID, "ok", fmt.Sprintf("revision %d", next.Revision))
	all, _ := s.Store.ListScenarios(ctx, c.Tenant, c.Scope, next.NetworkID)
	return s.viewScenario(ctx, &next, all)
}

// checkScenarioSettings validates control, variants, incidents and
// observability against the network and the adapter registry.
func (s *Service) checkScenarioSettings(ctx context.Context, c Caller, sc *model.Scenario) error {
	switch sc.Observability {
	case "", "detectors_only", "ground_truth":
	default:
		return errf("invalid", "Observability must be detectors_only or ground_truth.")
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, sc.NetworkID)
	if err != nil {
		return err
	}
	v, err := s.Store.GetVersion(ctx, n.ID, sc.VersionNumber)
	if err != nil {
		return err
	}
	inters, err := s.Store.ListIntersections(ctx, v.ID)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	detectors := map[string]bool{}
	for _, in := range inters {
		known[in.ID] = true
		for _, d := range in.Detectors {
			detectors[d.ID] = true
		}
	}
	adapters, _ := s.Store.ListAdapters(ctx, c.Tenant)
	isController := func(name string) bool {
		if _, native := control.NativePrograms[name]; native || control.Builtins[name] != nil {
			return true
		}
		for _, a := range adapters {
			if a.ID == name {
				return true
			}
		}
		return false
	}
	if err := scenario.ValidControl(sc.Control, isController, known); err != nil {
		return errf("invalid", "%v", err)
	}
	names := map[string]bool{}
	if len(sc.Variants) > 10 {
		return errf("invalid", "At most 10 control variants.")
	}
	for _, va := range sc.Variants {
		if va.Name == "" || len(va.Name) > 60 || names[va.Name] {
			return errf("invalid", "Each variant needs a unique name (max 60 characters).")
		}
		names[va.Name] = true
		if err := scenario.ValidControl(va.Control, isController, known); err != nil {
			return errf("invalid", "Variant %s: %v", va.Name, err)
		}
	}
	if err := s.checkDemand(ctx, n, sc); err != nil {
		return err
	}
	if len(sc.Incidents) > 100 {
		return errf("invalid", "At most 100 incidents per scenario.")
	}
	for i := range sc.Incidents {
		inc := &sc.Incidents[i]
		if inc.ID == "" {
			inc.ID = ids.New()
		}
		inc.Source = "planned"
		if inc.Intersection != "" && !known[inc.Intersection] {
			return errf("invalid", "Incident %s: unknown intersection.", inc.Name)
		}
		if inc.Detector != "" && !detectors[inc.Detector] {
			return errf("invalid", "Incident %s: unknown detector.", inc.Name)
		}
		if inc.StartS < -float64(sc.WarmupS) || inc.StartS > float64(sc.DurationS) {
			return errf("invalid", "Incident %s starts outside the scenario's time window.", inc.Name)
		}
		if !session.ValidIncidentType(inc.Type) {
			return errf("invalid", "Incident %s: unknown type %q.", inc.Name, inc.Type)
		}
	}
	return nil
}

// ---- Batches (SIM-06) ----

func (s *Service) startBatch(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ScenarioID string   `json:"scenario_id"`
		Name       string   `json:"name"`
		Seeds      []int64  `json:"seeds"`
		Variants   []string `json:"variants"` // "" = the scenario's own control
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	sc, err := s.Store.GetScenario(ctx, c.Tenant, c.Scope, p.ScenarioID)
	if err != nil {
		return nil, err
	}
	eff, _, err := scenario.Resolve(ctx, s.Store, sc)
	if err != nil {
		return nil, err
	}
	if len(p.Seeds) == 0 {
		p.Seeds = []int64{eff.Sim.Seed}
	}
	if len(p.Variants) == 0 {
		p.Variants = []string{""}
	}
	for _, v := range p.Variants {
		found := v == ""
		for _, sv := range eff.Variants {
			found = found || sv.Name == v
		}
		if !found {
			return nil, errf("invalid", "Unknown variant %q.", v)
		}
	}
	b := &model.Batch{Tenant: c.Tenant, Scope: c.Scope, NetworkID: sc.NetworkID, ScenarioID: sc.ID, Name: strings.TrimSpace(p.Name), CreatedBy: c.UserID}
	if b.Name == "" {
		b.Name = sc.Name
	}
	seen := map[int64]bool{}
	for _, seed := range p.Seeds {
		if seed < 0 || seen[seed] {
			return nil, errf("invalid", "Seeds must be distinct and not negative.")
		}
		seen[seed] = true
	}
	for _, v := range p.Variants {
		for _, seed := range p.Seeds {
			b.Items = append(b.Items, model.BatchItem{Variant: v, Seed: seed})
		}
	}
	if len(b.Items) > session.MaxBatchItems {
		return nil, errf("invalid", "A batch can have at most %d runs.", session.MaxBatchItems)
	}
	if err := s.Sessions.QueueBatch(ctx, b); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "start_batch", b.ID, "ok", fmt.Sprintf("%s: %d runs", b.Name, len(b.Items)))
	return s.batchView(b), nil
}

type batchOut struct {
	*model.Batch
	Done       int     `json:"done"`
	Total      int     `json:"total"`
	Position   int     `json:"queue_position"` // queued batches ahead of this one
	RemainingS float64 `json:"remaining_s,omitempty"`
}

func (s *Service) batchView(b *model.Batch) batchOut {
	s.Sessions.BatchView(b)
	out := batchOut{Batch: b, Total: len(b.Items)}
	var wall float64
	var finished int
	left := 0.0
	for _, it := range b.Items {
		switch it.State {
		case model.RunCompleted, model.RunFailed, session.BatchCancelled:
			out.Done++
			if it.WallS > 0 {
				wall += it.WallS
				finished++
			}
		default:
			left += 1 - it.Progress
		}
	}
	if finished > 0 {
		workers := math.Max(1, float64(s.Cfg.BatchWorkers))
		out.RemainingS = math.Round(wall / float64(finished) * left / math.Min(workers, math.Max(1, left)))
	}
	return out
}

func (s *Service) listBatches(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p networkRef
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	list, err := s.Store.ListBatches(ctx, c.Tenant, c.Scope, p.NetworkID)
	if err != nil {
		return nil, err
	}
	queued, _ := s.Store.ListBatches(ctx, "", "", "")
	out := []batchOut{}
	for i := range list {
		v := s.batchView(&list[i])
		for _, q := range queued {
			if q.ID == list[i].ID {
				break
			}
			v.Position++
		}
		if list[i].State != session.BatchQueued && list[i].State != session.BatchRunning {
			v.Position = 0
		}
		out = append(out, v)
	}
	return map[string]any{"batches": out}, nil
}

func (s *Service) cancelBatch(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	b, err := s.Sessions.CancelBatch(ctx, c.Tenant, c.Scope, id, c.UserID)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, c, "cancel_batch", id, "ok", "")
	return s.batchView(b), nil
}

// deleteBatch removes a finished batch and its runs.
func (s *Service) deleteBatch(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	b, err := s.Store.GetBatch(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, err
	}
	if b.State == session.BatchQueued || b.State == session.BatchRunning {
		return nil, errf("conflict", "Cancel the batch before deleting it.")
	}
	if b.CreatedBy != c.UserID && !c.Can(PermAdmin) {
		return nil, errf("forbidden", "Only the batch's creator or an administrator can delete it.")
	}
	runs := 0
	for _, it := range b.Items {
		if it.RunID == "" {
			continue
		}
		r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, it.RunID)
		if err != nil {
			continue // already deleted on its own
		}
		if err := s.Store.DeleteRun(ctx, c.Tenant, c.Scope, r.ID); err != nil {
			return nil, err
		}
		if err := s.Sessions.DeleteRunFiles(r); err != nil {
			s.Log.Warn("run files not removed", "run", r.ID, "err", err)
		}
		runs++
	}
	if err := s.Store.DeleteBatch(ctx, c.Tenant, c.Scope, b.ID); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "delete_batch", b.ID, "ok", fmt.Sprintf("%d runs", runs))
	return map[string]any{"deleted": b.ID, "runs": runs}, nil
}

// ---- Incidents (INC-01, INC-04, INC-06) ----

func (s *Service) incidentCommand(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		RunID    string         `json:"run_id"`
		Action   string         `json:"action"` // add, clear, extend
		Incident model.Incident `json:"incident"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	inc, err := s.Sessions.Incident(ctx, c.Tenant, c.Scope, p.RunID, p.Action, c.UserID, p.Incident)
	if err != nil {
		if errors.Is(err, session.ErrNotActive) {
			return nil, err
		}
		return nil, errf("invalid", "%v", err)
	}
	s.audit(ctx, c, "incident", p.RunID, "ok", p.Action+" "+inc.Type)
	return inc, nil
}

// saveRunIncidents creates a derived scenario holding the run's scenario
// incidents plus the ad-hoc ones, so the experiment can be repeated.
func (s *Service) saveRunIncidents(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		RunID string `json:"run_id"`
		Name  string `json:"name"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, p.RunID)
	if err != nil {
		return nil, err
	}
	if len(r.Incidents) == 0 {
		return nil, errf("invalid", "This run had no ad-hoc incidents.")
	}
	parent, err := s.Store.GetScenario(ctx, c.Tenant, c.Scope, r.ScenarioID)
	if err != nil {
		return nil, errf("not_found", "The run's scenario no longer exists.")
	}
	eff, _, err := scenario.Resolve(ctx, s.Store, parent)
	if err != nil {
		return nil, err
	}
	sc := *eff
	sc.ID, sc.Revision, sc.ParentID, sc.Overrides = "", 0, parent.ID, []string{"incidents"}
	sc.Name = strings.TrimSpace(p.Name)
	if sc.Name == "" {
		sc.Name = parent.Name + " + incidents"
	}
	sc.Description = "Incidents from run " + r.ID
	sc.Incidents = append([]model.Incident(nil), eff.Incidents...)
	for _, inc := range r.Incidents {
		inc.ID, inc.Source = ids.New(), "planned"
		sc.Incidents = append(sc.Incidents, inc)
	}
	if err := s.Store.CreateScenario(ctx, &sc); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "save_run_incidents", sc.ID, "ok", "from run "+r.ID)
	all, _ := s.Store.ListScenarios(ctx, c.Tenant, c.Scope, sc.NetworkID)
	return s.viewScenario(ctx, &sc, all)
}

// rerun starts a run's exact scenario revision and seed again (SIM-10).
func (s *Service) rerun(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		RunID string  `json:"run_id"`
		Speed float64 `json:"speed"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, p.RunID)
	if err != nil {
		return nil, err
	}
	seed := r.Seed
	opt := session.StartOptions{Speed: p.Speed, Revision: r.ScenarioRevision, Seed: &seed}
	var m session.Manifest
	if json.Unmarshal(r.Manifest, &m) == nil && m.Scenario != nil {
		ctl := m.Scenario.Control
		opt.Control = &ctl
	}
	run, err := s.Sessions.Start(ctx, c.Tenant, c.Scope, r.ScenarioID, c.UserID, opt)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, c, "rerun", run.ID, "ok", "of "+r.ID)
	return run, nil
}

// checkDemand validates run-time demand edits against the network.
func (s *Service) checkDemand(ctx context.Context, n *model.Network, sc *model.Scenario) error {
	d := &sc.Demand
	types := map[string]bool{}
	for _, t := range demand.Types {
		types[t.ID] = true
	}
	for _, t := range d.Types {
		if err := demand.ValidateType(t); err != nil {
			return errf("invalid", "%v", err)
		}
		types[t.ID] = true
	}
	if len(d.Routes)+len(d.Entries) == 0 {
		return nil
	}
	if len(d.Routes) > 50 || len(d.Entries) > 100 {
		return errf("invalid", "At most 50 routes and 100 entry flows.")
	}
	net, err := sumonet.ReadFile(filepath.Join(s.Layout.Version(n.Tenant, n.Scope, n.ID, sc.VersionNumber), "network.net.xml"))
	if err != nil {
		return err
	}
	edge := func(id string) bool { e := net.Edges[id]; return e != nil && e.Normal() }
	intervals := (sc.WarmupS + sc.DurationS + 899) / 900
	checkVPH := func(what string, v []float64) error {
		if len(v) > intervals {
			return errf("invalid", "%s has %d intervals; the scenario has %d.", what, len(v), intervals)
		}
		for _, x := range v {
			if x < 0 || x > 5000 {
				return errf("invalid", "%s: flows must be 0 to 5000 vehicles per hour.", what)
			}
		}
		return nil
	}
	for i := range d.Routes {
		r := &d.Routes[i]
		if r.ID == "" {
			r.ID = ids.New()[:8]
		}
		if len(r.Edges) < 2 {
			return errf("invalid", "Route %s needs at least a start and an end road.", r.Name)
		}
		for _, e := range r.Edges {
			if !edge(e) {
				return errf("invalid", "Route %s uses unknown road %s.", r.Name, e)
			}
		}
		if r.Type != "" && !types[r.Type] {
			return errf("invalid", "Route %s uses unknown vehicle type %s.", r.Name, r.Type)
		}
		if err := checkVPH("Route "+r.Name, r.VPH); err != nil {
			return err
		}
	}
	for _, e := range d.Entries {
		if !edge(e.Edge) || (e.To != "" && !edge(e.To)) {
			return errf("invalid", "Entry flow uses an unknown road.")
		}
		if e.Type != "" && !types[e.Type] {
			return errf("invalid", "Entry flow uses unknown vehicle type %s.", e.Type)
		}
		if err := checkVPH("Entry flow on "+e.Edge, e.VPH); err != nil {
			return err
		}
	}
	return nil
}

// regenerateDemand generates new demand for a scenario as a job, with an
// optional new time window and generation settings (DEM-01, DEM-02,
// DEM-09, DEM-10). The scenario gets a new revision when it succeeds.
func (s *Service) regenerateDemand(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ScenarioID  string                `json:"scenario_id"`
		Revision    int64                 `json:"revision"`
		StartTime   *string               `json:"start_time"`
		DurationS   *int                  `json:"duration_s"`
		WarmupS     *int                  `json:"warmup_s"`
		ThroughFrac *float64              `json:"through_share"`
		TargetVC    *float64              `json:"target_vc"`
		Mix         *[]model.VehicleShare `json:"vehicle_mix"`
		Profile     *[]float64            `json:"profile"`
		Seed        *int64                `json:"demand_seed"`
		LoadTest    bool                  `json:"load_test"`
		Method      *string               `json:"method"` // quick or od
		ODCellM     *float64              `json:"od_cell_m"`
		ODBeta      *float64              `json:"od_beta"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	sc, err := s.Store.GetScenario(ctx, c.Tenant, c.Scope, p.ScenarioID)
	if err != nil {
		return nil, err
	}
	if sc.Revision != p.Revision {
		return nil, store.ErrConflict
	}
	eff, _, err := scenario.Resolve(ctx, s.Store, sc)
	if err != nil {
		return nil, err
	}
	next := *eff
	if p.StartTime != nil {
		next.StartTime = *p.StartTime
	}
	if p.DurationS != nil {
		next.DurationS = *p.DurationS
	}
	if p.WarmupS != nil {
		next.WarmupS = *p.WarmupS
	}
	if p.ThroughFrac != nil {
		next.Demand.ThroughFrac = *p.ThroughFrac
	}
	if p.TargetVC != nil {
		next.Demand.TargetVC = *p.TargetVC
	}
	if p.Mix != nil {
		next.Demand.Mix = *p.Mix
	}
	if p.Profile != nil {
		next.Demand.Profile = *p.Profile
	}
	if p.Seed != nil {
		next.Demand.Seed = *p.Seed
	}
	if p.Method != nil {
		if *p.Method != "quick" && *p.Method != "od" {
			return nil, errf("invalid", "Method must be quick or od.")
		}
		if *p.Method != next.Demand.Method {
			next.Demand.ODFile = "" // rebuild the matrix for the new method
		}
		next.Demand.Method = *p.Method
	}
	if p.ODCellM != nil {
		if *p.ODCellM < 100 || *p.ODCellM > 3000 {
			return nil, errf("invalid", "Zone size must be 100 to 3000 m.")
		}
		next.Demand.ODCellM, next.Demand.ODFile = *p.ODCellM, ""
	}
	if p.ODBeta != nil {
		if *p.ODBeta <= 0 || *p.ODBeta > 1 {
			return nil, errf("invalid", "Gravity deterrence must be above 0 and at most 1 per minute.")
		}
		next.Demand.ODBeta, next.Demand.ODFile = *p.ODBeta, ""
	}
	if err := next.Validate(); err != nil {
		return nil, errf("invalid", "%v", err)
	}
	if next.Demand.ThroughFrac < 0 || next.Demand.ThroughFrac > 1 || next.Demand.TargetVC <= 0 || next.Demand.TargetVC > 1.5 {
		return nil, errf("invalid", "Through share must be 0 to 1 and target v/c above 0 and at most 1.5.")
	}
	types := map[string]bool{}
	for _, t := range demand.TypesWith(next.Demand.Types) {
		types[t.ID] = true
	}
	total := 0.0
	for _, m := range next.Demand.Mix {
		if !types[m.Type] || m.Share < 0 {
			return nil, errf("invalid", "Unknown vehicle type %s in the mix.", m.Type)
		}
		total += m.Share
	}
	if total <= 0 {
		return nil, errf("invalid", "The vehicle mix is empty.")
	}
	for _, f := range next.Demand.Profile {
		if f < 0 || f > 5 {
			return nil, errf("invalid", "Profile factors must be between 0 and 5.")
		}
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, sc.NetworkID)
	if err != nil {
		return nil, err
	}
	job := &model.Job{Tenant: c.Tenant, Scope: c.Scope, NetworkID: n.ID, Kind: "demand", State: "running", CreatedBy: c.UserID,
		Steps: []model.JobStep{{Name: "generate", Label: "Generate trips", State: "pending"}, {Name: "route", Label: "Route with duarouter", State: "pending"}}}
	if p.LoadTest {
		job.Steps = append(job.Steps, model.JobStep{Name: "load_test", Label: "Load-test demand levels in SUMO", State: "pending"})
	}
	if err := s.Store.SaveJob(ctx, job); err != nil {
		return nil, err
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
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
		d, logTail, err := s.Importer.RegenerateDemand(bg, n, &next, p.LoadTest, step)
		if err == nil {
			cur, gerr := s.Store.GetScenario(bg, c.Tenant, c.Scope, sc.ID)
			if gerr != nil {
				err = gerr
			} else {
				cur.Demand = d
				cur.StartTime, cur.DurationS, cur.WarmupS = next.StartTime, next.DurationS, next.WarmupS
				if cur.ParentID != "" {
					for _, sec := range []string{"demand", "window"} {
						if !contains(cur.Overrides, sec) {
							cur.Overrides = append(cur.Overrides, sec)
						}
					}
					sort.Strings(cur.Overrides)
				}
				err = s.Store.UpdateScenario(bg, cur, cur.Revision)
			}
		}
		if err != nil {
			job.State, job.Error, job.LogExcerpt = "failed", err.Error(), logTail
			for i := range job.Steps {
				if job.Steps[i].State == "running" {
					job.Steps[i].State = "failed"
				}
			}
		} else {
			job.State = "completed"
		}
		s.Store.SaveJob(bg, job)
		s.audit(bg, c, "regenerate_demand", sc.ID, job.State, job.Error)
	}()
	return job, nil
}

// ---- Save state and fork (SIM-08) ----

func (s *Service) saveState(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		RunID string `json:"run_id"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	st, err := s.Sessions.SaveState(ctx, c.Tenant, c.Scope, p.RunID, c.UserID)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, c, "save_state", p.RunID, "ok", fmt.Sprintf("at %.0f s", st.SimTime))
	return st, nil
}

// forkRun starts a new run from a saved state, optionally with different
// control and extra incidents, for like-for-like comparisons.
func (s *Service) forkRun(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		RunID     string                 `json:"run_id"`
		StateID   string                 `json:"state_id"`
		Control   *model.ControlSettings `json:"control"`
		Incidents []model.Incident       `json:"incidents"`
		Speed     float64                `json:"speed"`
		Headless  bool                   `json:"headless"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, p.RunID)
	if err != nil {
		return nil, err
	}
	var st *model.SavedState
	for i := range r.States {
		if r.States[i].ID == p.StateID {
			st = &r.States[i]
		}
	}
	if st == nil {
		return nil, errf("not_found", "No such saved state for this run.")
	}
	if err := s.checkControl(ctx, c, p.Control); err != nil {
		return nil, err
	}
	for i := range p.Incidents {
		if p.Incidents[i].ID == "" {
			p.Incidents[i].ID = ids.New()
		}
		if !session.ValidIncidentType(p.Incidents[i].Type) {
			return nil, errf("invalid", "Unknown incident type %q.", p.Incidents[i].Type)
		}
	}
	seed := r.Seed
	opt := session.StartOptions{Speed: p.Speed, Headless: p.Headless, Revision: r.ScenarioRevision, Seed: &seed, Control: p.Control,
		Fork: &model.ForkRef{RunID: r.ID, StateID: st.ID, SimTime: st.SimTime}, StateFile: s.Sessions.StatePath(r, *st), Incidents: p.Incidents}
	if opt.Control == nil {
		var m session.Manifest
		if json.Unmarshal(r.Manifest, &m) == nil && m.Scenario != nil {
			ctl := m.Scenario.Control
			opt.Control = &ctl
		}
	}
	run, err := s.Sessions.Start(ctx, c.Tenant, c.Scope, r.ScenarioID, c.UserID, opt)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, c, "fork_run", run.ID, "ok", fmt.Sprintf("from %s at %.0f s", r.ID, st.SimTime))
	return run, nil
}

func (s *Service) getBatch(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	b, err := s.Store.GetBatch(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, err
	}
	return s.batchView(b), nil
}
