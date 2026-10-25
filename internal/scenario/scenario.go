// Package scenario resolves derived scenarios (SCN-03) and checks scenario
// settings that need the store or the network.
package scenario

import (
	"context"
	"errors"
	"fmt"

	"traffic-studio/internal/model"
	"traffic-studio/internal/store"
)

// MaxDepth limits chains of derived scenarios.
const MaxDepth = 5

// Ref names a scenario revision used to build an effective scenario.
type Ref struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Revision int64  `json:"revision"`
}

// Resolve returns the effective scenario: sc with the sections it does not
// override taken from its parents. Lineage lists sc and its ancestors.
func Resolve(ctx context.Context, st *store.Store, sc *model.Scenario) (*model.Scenario, []Ref, error) {
	lineage := []Ref{{sc.ID, sc.Name, sc.Revision}}
	if sc.ParentID == "" {
		return sc, lineage, nil
	}
	chain := []*model.Scenario{sc}
	seen := map[string]bool{sc.ID: true}
	cur := sc
	for cur.ParentID != "" {
		if len(chain) > MaxDepth {
			return nil, nil, fmt.Errorf("scenario %s is derived more than %d levels deep", sc.Name, MaxDepth)
		}
		if seen[cur.ParentID] {
			return nil, nil, errors.New("scenario derivation forms a loop")
		}
		p, err := st.GetScenario(ctx, sc.Tenant, sc.Scope, cur.ParentID)
		if err != nil {
			return nil, nil, fmt.Errorf("parent scenario of %s: %w", cur.Name, err)
		}
		seen[p.ID] = true
		chain = append(chain, p)
		lineage = append(lineage, Ref{p.ID, p.Name, p.Revision})
		cur = p
	}
	eff := chain[len(chain)-1]
	for i := len(chain) - 2; i >= 0; i-- {
		eff = model.Inherit(eff, chain[i])
	}
	return eff, lineage, nil
}

// Inherited lists the sections a scenario takes from its parent.
func Inherited(sc *model.Scenario) []string {
	if sc.ParentID == "" {
		return []string{}
	}
	own := map[string]bool{}
	for _, o := range sc.Overrides {
		own[o] = true
	}
	out := []string{}
	for _, s := range model.ScenarioSections {
		if !own[s] {
			out = append(out, s)
		}
	}
	return out
}

// ValidControl checks a control configuration: controllers must be
// fixed_time, a built-in strategy or a registered adapter, and each
// assigned intersection must exist.
func ValidControl(c model.ControlSettings, known func(string) bool, intersections map[string]bool) error {
	check := func(name string) error {
		if name == "" || name == "fixed_time" || known(name) {
			return nil
		}
		return fmt.Errorf("%q is not a built-in strategy or a registered adapter", name)
	}
	if err := check(c.Default); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, a := range c.Assignments {
		if !intersections[a.Intersection] {
			return fmt.Errorf("unknown intersection %s in control assignment", a.Intersection)
		}
		if seen[a.Intersection] {
			return fmt.Errorf("intersection %s is assigned twice", a.Intersection)
		}
		seen[a.Intersection] = true
		if err := check(a.Controller); err != nil {
			return err
		}
	}
	switch c.Sync {
	case "", "lockstep", "realtime":
	default:
		return errors.New("sync must be lockstep or realtime")
	}
	if c.DeadlineS < 0 || c.DeadlineS > 60 {
		return errors.New("deadline must be between 0 and 60 s")
	}
	if c.MissedLimit < 0 || c.MissedLimit > 100 {
		return errors.New("missed-deadline limit must be between 0 and 100")
	}
	return nil
}
