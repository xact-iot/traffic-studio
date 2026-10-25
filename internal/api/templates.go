package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"traffic-studio/internal/model"
	"traffic-studio/internal/scenario"
	"traffic-studio/internal/session"
)

// ---- Incident templates (INC-05) ----

func (s *Service) templates(ctx context.Context, c Caller) ([]model.IncidentTemplate, error) {
	stored, err := s.Store.ListIncidentTemplates(ctx, c.Tenant, c.Scope)
	if err != nil {
		return nil, err
	}
	out := append([]model.IncidentTemplate(nil), model.BuiltinIncidentTemplates...)
	for i := range out {
		out[i].Builtin = true
	}
	return append(out, stored...), nil
}

func (s *Service) listIncidentTemplates(ctx context.Context, c Caller, _ json.RawMessage) (any, error) {
	list, err := s.templates(ctx, c)
	if err != nil {
		return nil, err
	}
	type view struct {
		model.IncidentTemplate
		Placement string `json:"placement"`
	}
	out := make([]view, len(list))
	for i, t := range list {
		out[i] = view{t, t.Placement()}
	}
	return map[string]any{"templates": out}, nil
}

// templateIncident strips an incident's location and run-specific fields.
func templateIncident(inc model.Incident) model.Incident {
	inc.ID, inc.Edges, inc.Lanes, inc.Intersection, inc.Detector, inc.ToEdge = "", nil, nil, "", "", ""
	inc.PosM, inc.Lon, inc.Lat, inc.StartS, inc.Source, inc.CreatedBy, inc.Name = 0, 0, 0, 0, "", "", ""
	return inc
}

func (s *Service) saveIncidentTemplate(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		Template model.IncidentTemplate `json:"template"`
		Revision int64                  `json:"revision"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	t := p.Template
	t.Name, t.Description, t.Category = strings.TrimSpace(t.Name), strings.TrimSpace(t.Description), strings.TrimSpace(t.Category)
	if t.Name == "" || len(t.Name) > 120 || len(t.Description) > 2000 || len(t.Category) > 60 {
		return nil, errf("invalid", "A template needs a name (max 120 characters); keep the description and category short.")
	}
	if strings.HasPrefix(t.ID, "builtin-") {
		return nil, errf("invalid", "Built-in templates cannot be changed; save a copy under a new name.")
	}
	if !session.ValidIncidentType(t.Incident.Type) {
		return nil, errf("invalid", "Unknown incident type %q.", t.Incident.Type)
	}
	if t.Incident.DurationS < 0 || t.Incident.DurationS > 7*86400 {
		return nil, errf("invalid", "The duration must be between 0 (until the end) and 7 days.")
	}
	t.Incident = templateIncident(t.Incident)
	t.Tenant, t.Scope, t.Builtin = c.Tenant, c.Scope, false
	if t.ID == "" {
		t.CreatedBy = c.UserID
	} else if old, err := s.Store.GetIncidentTemplate(ctx, c.Tenant, c.Scope, t.ID); err == nil {
		t.CreatedBy = old.CreatedBy
	}
	if err := s.Store.SaveIncidentTemplate(ctx, &t, p.Revision); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "save_incident_template", t.ID, "ok", t.Name)
	return t, nil
}

func (s *Service) deleteIncidentTemplate(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p idPayload
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if err := s.Store.DeleteIncidentTemplate(ctx, c.Tenant, c.Scope, p.ID); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "delete_incident_template", p.ID, "ok", "")
	return map[string]any{"deleted": true}, nil
}

// applyIncidentTemplate places a template in a scenario.
func (s *Service) applyIncidentTemplate(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ScenarioID   string   `json:"scenario_id"`
		Revision     int64    `json:"revision"`
		TemplateID   string   `json:"template_id"`
		Name         string   `json:"name"`
		StartS       float64  `json:"start_s"`
		DurationS    *float64 `json:"duration_s"`
		Edges        []string `json:"edges"`
		Lanes        []string `json:"lanes"`
		Intersection string   `json:"intersection"`
		Detector     string   `json:"detector"`
		Lon          float64  `json:"lon"`
		Lat          float64  `json:"lat"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	list, err := s.templates(ctx, c)
	if err != nil {
		return nil, err
	}
	var t *model.IncidentTemplate
	for i := range list {
		if list[i].ID == p.TemplateID {
			t = &list[i]
		}
	}
	if t == nil {
		return nil, errf("not_found", "The template was not found.")
	}
	sc, err := s.Store.GetScenario(ctx, c.Tenant, c.Scope, p.ScenarioID)
	if err != nil {
		return nil, err
	}
	if p.Revision == 0 {
		p.Revision = sc.Revision
	}
	eff, _, err := scenario.Resolve(ctx, s.Store, sc)
	if err != nil {
		return nil, err
	}
	inc := t.Incident
	inc.Name = strings.TrimSpace(p.Name)
	if inc.Name == "" {
		inc.Name = t.Name
	}
	inc.StartS, inc.Edges, inc.Lanes, inc.Intersection, inc.Detector, inc.Lon, inc.Lat = p.StartS, p.Edges, p.Lanes, p.Intersection, p.Detector, p.Lon, p.Lat
	if p.DurationS != nil {
		inc.DurationS = *p.DurationS
	}
	switch t.Placement() {
	case "lanes":
		if len(inc.Lanes) == 0 {
			return nil, errf("invalid", "Choose the lanes for %s.", t.Name)
		}
	case "edges":
		if len(inc.Edges) == 0 {
			return nil, errf("invalid", "Choose the roads for %s.", t.Name)
		}
	case "intersection":
		if inc.Intersection == "" {
			return nil, errf("invalid", "Choose the intersection for %s.", t.Name)
		}
	case "detector":
		if inc.Detector == "" {
			return nil, errf("invalid", "Choose the detector for %s.", t.Name)
		}
	}
	incidents := append(append([]model.Incident(nil), eff.Incidents...), inc)
	body, _ := json.Marshal(updateScenarioPayload{ID: sc.ID, Revision: p.Revision, Changes: scenarioChanges{Incidents: &incidents}})
	res, err := s.updateScenario(ctx, c, body)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, c, "apply_incident_template", sc.ID, "ok", fmt.Sprintf("%s (%s)", t.Name, t.ID))
	return res, nil
}
