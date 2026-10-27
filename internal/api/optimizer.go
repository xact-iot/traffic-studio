package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"traffic-studio/internal/kpi"
	"traffic-studio/internal/model"
	"traffic-studio/internal/scenario"
	"traffic-studio/internal/signal"
)

// Optimizer (UI-20): a parameter sweep over cycle length, split shift and
// offset for selected intersections, run as a batch with common random
// numbers, ranked by a measure; the best variant can be applied to the
// draft as new plans.

// sweepPlan rescales an intersection's plan to a cycle, moves shift
// seconds of green to the first stage, and adds an offset.
func sweepPlan(in *model.Intersection, base model.Plan, timing model.TimingDefaults, cycle, shift, offset float64) (model.Plan, error) {
	cp := *in
	cp.Schedule, cp.Plans = nil, []model.Plan{base}
	ctrl, err := signal.NewController(&cp, signal.ResolveTiming(timing, in.Timing), nil, 0)
	if err != nil {
		return base, err
	}
	inter, greens := 0.0, 0.0
	minG := make([]float64, len(base.Stages))
	for i, ps := range base.Stages {
		a, _ := ctrl.StageIndex(ps.Stage)
		b, _ := ctrl.StageIndex(base.Stages[(i+1)%len(base.Stages)].Stage)
		inter += ctrl.Interstage(a, b)
		greens += ps.GreenS
		minG[i], _, _ = ctrl.StageLimits(ps.Stage)
	}
	p := base
	p.Stages = append([]model.PlanStage(nil), base.Stages...)
	if cycle > 0 {
		avail := cycle - inter
		for i := range p.Stages {
			p.Stages[i].GreenS = math.Max(minG[i], math.Round(avail*base.Stages[i].GreenS/greens))
		}
	}
	if shift != 0 && len(p.Stages) > 1 {
		p.Stages[0].GreenS = math.Max(minG[0], p.Stages[0].GreenS+shift)
		each := shift / float64(len(p.Stages)-1)
		for i := 1; i < len(p.Stages); i++ {
			p.Stages[i].GreenS = math.Max(minG[i], math.Round(p.Stages[i].GreenS-each))
		}
	}
	// Rounding and minimum greens can leave the plan a second or two off the
	// target. Correct it, a second at a time, so every intersection in the
	// sweep really shares the cycle: coordination needs exactly the same
	// cycle everywhere. Seconds go to the longest green and come from the
	// green with most slack above its minimum.
	target := cycle
	if target <= 0 {
		target = inter + greens
	}
	total := inter
	for _, ps := range p.Stages {
		total += ps.GreenS
	}
	for guard := 0; math.Abs(target-total) >= 0.5 && guard < 1000; guard++ {
		pick := -1
		for i, ps := range p.Stages {
			if total < target && (pick < 0 || ps.GreenS > p.Stages[pick].GreenS) {
				pick = i
			}
			if total > target && ps.GreenS-1 >= minG[i] && (pick < 0 || ps.GreenS-minG[i] > p.Stages[pick].GreenS-minG[pick]) {
				pick = i
			}
		}
		if pick < 0 {
			break // the cycle is too short for the minimum greens
		}
		if total < target {
			p.Stages[pick].GreenS++
			total++
		} else {
			p.Stages[pick].GreenS--
			total--
		}
	}
	p.OffsetS = math.Mod(base.OffsetS+offset+10*total, total)
	p.Source = "optimizer"
	return p, nil
}

func (s *Service) startOptimizer(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ScenarioID    string    `json:"scenario_id"`
		Intersections []string  `json:"intersections"`
		CorridorID    string    `json:"corridor_id"`
		Cycles        []float64 `json:"cycles"`
		SplitShifts   []float64 `json:"split_shifts"`
		Offsets       []float64 `json:"offsets"`
		Seeds         []int64   `json:"seeds"`
		Measure       string    `json:"measure"`
		Name          string    `json:"name"`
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
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, sc.NetworkID)
	if err != nil {
		return nil, err
	}
	if p.CorridorID != "" {
		for _, cor := range n.Corridors {
			if cor.ID == p.CorridorID {
				p.Intersections = cor.Intersections
			}
		}
	}
	v, err := s.Store.GetVersion(ctx, n.ID, eff.VersionNumber)
	if err != nil {
		return nil, err
	}
	all, err := s.Store.ListIntersections(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	var inters []*model.Intersection
	if len(p.Intersections) == 0 && p.CorridorID == "" {
		// No selection: every controllable intersection (the widget's
		// "all controllable intersections").
		for i := range all {
			if all[i].Controllable && len(all[i].Plans) > 0 {
				inters = append(inters, &all[i])
			}
		}
	}
	for _, id := range p.Intersections {
		for i := range all {
			if all[i].ID == id && all[i].Controllable && len(all[i].Plans) > 0 {
				inters = append(inters, &all[i])
			}
		}
	}
	if len(inters) == 0 {
		return nil, errf("invalid", "Choose intersections with timing plans (or a corridor).")
	}
	if len(p.Cycles) == 0 {
		p.Cycles = []float64{0} // keep each plan's cycle
	}
	if len(p.SplitShifts) == 0 {
		p.SplitShifts = []float64{0}
	}
	if len(p.Offsets) == 0 {
		p.Offsets = []float64{0}
	}
	if len(p.Seeds) == 0 {
		p.Seeds = []int64{1, 2, 3}
	}
	if p.Measure == "" {
		p.Measure = "mean_delay_s"
	}
	combos := len(p.Cycles) * len(p.SplitShifts) * len(p.Offsets)
	if combos > 60 || (combos+1)*len(p.Seeds) > 200 {
		return nil, errf("invalid", "%d parameter combinations × %d seeds is too many (at most 60 combinations and 200 runs).", combos, len(p.Seeds))
	}
	b := &model.Batch{Tenant: c.Tenant, Scope: c.Scope, NetworkID: n.ID, ScenarioID: sc.ID, Name: strings.TrimSpace(p.Name), CreatedBy: c.UserID,
		Optimizer: &model.OptimizerSpec{Measure: p.Measure, Params: map[string]string{"base": "current plans"}}}
	if b.Name == "" {
		b.Name = "Optimizer: " + sc.Name
	}
	for _, in := range inters {
		b.Optimizer.Intersections = append(b.Optimizer.Intersections, in.ID)
	}
	b.Variants = append(b.Variants, model.Variant{Name: "base", Control: model.ControlSettings{Default: "fixed_time"}})
	for _, cyc := range p.Cycles {
		for _, sh := range p.SplitShifts {
			for _, off := range p.Offsets {
				name := fmt.Sprintf("C%s S%+g O%+g", cycleLabel(cyc), sh, off)
				va := model.Variant{Name: name, Control: model.ControlSettings{Default: "fixed_time"}, Plans: map[string]model.Plan{}}
				for _, in := range inters {
					pl, err := sweepPlan(in, in.Plans[0], eff.Timing, cyc, sh, off)
					if err != nil {
						return nil, errf("invalid", "%s: %v", in.Name, err)
					}
					va.Plans[in.ID] = pl
				}
				b.Variants = append(b.Variants, va)
				b.Optimizer.Params[name] = fmt.Sprintf("cycle %s, %+g s to the first stage, offset %+g s", cycleLabel(cyc), sh, off)
			}
		}
	}
	for _, va := range b.Variants {
		for _, seed := range p.Seeds {
			b.Items = append(b.Items, model.BatchItem{Variant: va.Name, Seed: seed})
		}
	}
	if err := s.Sessions.QueueBatch(ctx, b); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "start_optimizer", b.ID, "ok", fmt.Sprintf("%d variants × %d seeds", len(b.Variants), len(p.Seeds)))
	return s.batchView(b), nil
}

func cycleLabel(c float64) string {
	if c <= 0 {
		return "plan"
	}
	return fmt.Sprintf("%g", c)
}

var lowerBetter = map[string]bool{"mean_delay_s": true, "mean_travel_time_s": true, "p85_travel_time_s": true, "total_delay_h": true, "teleports": true, "vht": true, "co2_kg": true, "fuel_l": true}

func measureOf(sum *model.RunSummary, m string) float64 {
	switch m {
	case "mean_travel_time_s":
		return sum.MeanTravelTimeS
	case "p85_travel_time_s":
		return sum.P85TravelTimeS
	case "total_delay_h":
		return sum.TotalDelayH
	case "trips":
		return float64(sum.Trips)
	case "teleports":
		return float64(sum.Teleports)
	case "vht":
		return sum.VHT
	case "co2_kg":
		return sum.CO2Kg
	case "fuel_l":
		return sum.FuelL
	case "mean_speed_kmh":
		return sum.MeanSpeedKMH
	}
	return sum.MeanDelayS
}

func (s *Service) optimizerResults(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		BatchID string `json:"batch_id"`
		Measure string `json:"measure"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	b, err := s.Store.GetBatch(ctx, c.Tenant, c.Scope, p.BatchID)
	if err != nil {
		return nil, err
	}
	if b.Optimizer == nil {
		return nil, errf("invalid", "This batch is not an optimizer sweep.")
	}
	m := p.Measure
	if m == "" {
		m = b.Optimizer.Measure
	}
	vals := map[string][]float64{}
	for _, it := range b.Items {
		if it.State != model.RunCompleted {
			continue
		}
		r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, it.RunID)
		if err == nil && r.Summary != nil {
			vals[it.Variant] = append(vals[it.Variant], measureOf(r.Summary, m))
		}
	}
	type row struct {
		Variant string  `json:"variant"`
		Params  string  `json:"params"`
		Mean    float64 `json:"mean"`
		CI95    float64 `json:"ci95"`
		Runs    int     `json:"runs"`
		VsBase  float64 `json:"vs_base_pct"`
		P       float64 `json:"p"`
	}
	base := vals["base"]
	bm, _ := kpi.MeanCI(base)
	rows := []row{} // [] rather than null before any run has finished
	for _, va := range b.Variants {
		v := vals[va.Name]
		if len(v) == 0 {
			continue
		}
		mean, ci := kpi.MeanCI(v)
		r := row{Variant: va.Name, Params: b.Optimizer.Params[va.Name], Mean: round2f(mean), CI95: round2f(ci), Runs: len(v), P: round4(kpi.WelchP(v, base))}
		if bm != 0 {
			r.VsBase = round2f((mean - bm) / math.Abs(bm) * 100)
		}
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if lowerBetter[m] {
			return rows[i].Mean < rows[j].Mean
		}
		return rows[i].Mean > rows[j].Mean
	})
	return map[string]any{"measure": m, "lower_is_better": lowerBetter[m], "rows": rows, "batch": s.batchView(b)}, nil
}

func (s *Service) applyOptimizer(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		BatchID string `json:"batch_id"`
		Variant string `json:"variant"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	b, err := s.Store.GetBatch(ctx, c.Tenant, c.Scope, p.BatchID)
	if err != nil {
		return nil, err
	}
	var plans map[string]model.Plan
	for _, va := range b.Variants {
		if va.Name == p.Variant {
			plans = va.Plans
		}
	}
	if len(plans) == 0 {
		return nil, errf("invalid", "That variant has no plans to apply.")
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, b.NetworkID)
	if err != nil {
		return nil, err
	}
	_, inters, err := s.Editor.Draft(ctx, n)
	if err != nil {
		return nil, err
	}
	var edited []model.Intersection
	for _, in := range inters {
		pl, ok := plans[in.ID]
		if !ok {
			continue
		}
		pl.Name = "Optimized: " + p.Variant
		replaced := false
		for i := range in.Plans {
			if in.Plans[i].ID == pl.ID {
				in.Plans[i], replaced = pl, true
			}
		}
		if !replaced {
			in.Plans = append([]model.Plan{pl}, in.Plans...)
		}
		edited = append(edited, in)
	}
	// All or nothing: a problem at one intersection must not leave the
	// draft with only some of the plans.
	if _, err := s.Editor.SaveIntersections(ctx, n, edited, model.Profiles[n.Region].Timing); err != nil {
		return nil, editErr(err)
	}
	changed := len(edited)
	s.audit(ctx, c, "apply_optimizer", b.ID, "ok", fmt.Sprintf("%s to %d intersections (draft %d)", p.Variant, changed, n.DraftVersion))
	return map[string]any{"changed": changed, "draft_version": n.DraftVersion}, nil
}
