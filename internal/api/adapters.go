package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	"traffic-studio/internal/control"
	"traffic-studio/internal/devnats"
	"traffic-studio/internal/field"
	"traffic-studio/internal/model"
)

var adapterID = regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)

// AdapterSetup tells an admin how to give an adapter its NATS account
// (CTL-05): XACT loads service accounts from the manifest at startup.
type AdapterSetup struct {
	NATSUser    string         `json:"nats_user"`
	PasswordEnv string         `json:"password_env"`
	Ingest      string         `json:"ingest_subject"`
	Control     string         `json:"control_subject"`
	Service     map[string]any `json:"manifest_service"`
	Note        string         `json:"note"`
}

func (s *Service) adapterSetup(tenant, id string) AdapterSetup {
	p := "xact.app.v1." + tenant + ".traffic." + s.Cfg.Scope
	user := "app:traffic_cap_" + id
	env := "TRAFFIC_CAP_" + strings.ToUpper(id) + "_PASSWORD"
	inbox := "_INBOX.app_traffic_cap_" + id + ".>"
	return AdapterSetup{
		NATSUser: user, PasswordEnv: env, Ingest: p + ".ingest." + id, Control: p + ".request.ctl_" + id,
		Service: map[string]any{"username": user, "password_env": env,
			"publish": []string{p + ".ingest." + id}, "subscribe": []string{p + ".request.ctl_" + id, inbox}},
		Note: "Add manifest_service to the services list in plugins/applications/traffic.json, set " + env +
			" in XACT's environment, and restart XACT. The adapter connects as " + user +
			" with inbox prefix _INBOX.app_traffic_cap_" + id + " and sends the adapter key in the X-Traffic-Adapter-Key header.",
	}
}

func newKey() string {
	b := make([]byte, 32)
	rand.Read(b)
	return "tsa_" + hex.EncodeToString(b)
}

type adapterView struct {
	model.Adapter
	Health control.Health `json:"health"`
	Setup  AdapterSetup   `json:"setup"`
}

func (s *Service) listAdapters(ctx context.Context, c Caller, _ json.RawMessage) (any, error) {
	list, err := s.Store.ListAdapters(ctx, c.Tenant)
	if err != nil {
		return nil, err
	}
	out := make([]adapterView, 0, len(list))
	for _, a := range list {
		v := adapterView{Adapter: a, Health: control.Health{AdapterID: a.ID}}
		if s.Adapters != nil {
			v.Health, _ = s.Adapters.Connected(a.ID)
		}
		if c.Can(PermAdmin) {
			v.Setup = s.adapterSetup(c.Tenant, a.ID)
		}
		out = append(out, v)
	}
	res := map[string]any{"adapters": out, "builtins": builtinNames(), "descriptions": control.BuiltinDescriptions, "nats": s.Adapters != nil}
	if s.Cfg.DevMode && s.Cfg.DevNATS != "" && s.Adapters != nil {
		// Development: how adapters reach the embedded NATS server.
		res["dev_nats"] = map[string]string{"url": "nats://" + s.Cfg.DevNATS, "user": devnats.AdapterUser, "password": devnats.AdapterPassword}
	}
	return res, nil
}

func builtinNames() []string {
	out := []string{control.FixedTime}
	for k := range control.Builtins {
		out = append(out, k)
	}
	for k := range control.NativePrograms {
		out = append(out, k)
	}
	sort.Strings(out[1:])
	return out
}

func (s *Service) createAdapter(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if !adapterID.MatchString(p.ID) {
		return nil, errf("invalid", "Adapter ID must be 2 to 40 lowercase letters, digits or underscores, starting with a letter.")
	}
	if _, native := control.NativePrograms[p.ID]; native || p.ID == control.FixedTime || control.Builtins[p.ID] != nil {
		return nil, errf("invalid", "%s is the name of a built-in strategy.", p.ID)
	}
	if len(p.Name) > 120 || len(p.Description) > 1000 {
		return nil, errf("invalid", "Name or description too long.")
	}
	if _, _, err := s.Store.GetAdapter(ctx, c.Tenant, p.ID); err == nil {
		return nil, errf("conflict", "An adapter with ID %s already exists.", p.ID)
	}
	if p.Name == "" {
		p.Name = p.ID
	}
	key := newKey()
	a := &model.Adapter{ID: p.ID, Tenant: c.Tenant, Name: p.Name, Description: p.Description, Enabled: true, KeyHint: key[:8], CreatedBy: c.UserID}
	if err := s.Store.SaveAdapter(ctx, a, control.HashKey(key)); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "create_adapter", a.ID, "ok", a.Name)
	return map[string]any{"adapter": a, "key": key, "setup": s.adapterSetup(c.Tenant, a.ID)}, nil
}

func (s *Service) updateAdapter(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ID          string  `json:"id"`
		Name        *string `json:"name"`
		Description *string `json:"description"`
		Enabled     *bool   `json:"enabled"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	a, _, err := s.Store.GetAdapter(ctx, c.Tenant, p.ID)
	if err != nil {
		return nil, err
	}
	if p.Name != nil {
		if *p.Name == "" || len(*p.Name) > 120 {
			return nil, errf("invalid", "Name is required (max 120 characters).")
		}
		a.Name = *p.Name
	}
	if p.Description != nil {
		a.Description = *p.Description
	}
	if p.Enabled != nil {
		a.Enabled = *p.Enabled
	}
	if err := s.Store.SaveAdapter(ctx, a, ""); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "update_adapter", a.ID, "ok", "")
	return a, nil
}

func (s *Service) rotateAdapterKey(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	a, _, err := s.Store.GetAdapter(ctx, c.Tenant, p.ID)
	if err != nil {
		return nil, err
	}
	key := newKey()
	a.KeyHint = key[:8]
	if err := s.Store.SaveAdapter(ctx, a, control.HashKey(key)); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "rotate_adapter_key", a.ID, "ok", "")
	return map[string]any{"adapter": a, "key": key}, nil
}

func (s *Service) deleteAdapter(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if err := s.Store.DeleteAdapter(ctx, c.Tenant, p.ID); err != nil {
		return nil, err
	}
	if s.Adapters != nil {
		s.Adapters.Forget(p.ID)
	}
	s.audit(ctx, c, "delete_adapter", p.ID, "ok", "")
	return map[string]any{"deleted": p.ID}, nil
}

// signalCommand is manual control of one intersection in a running session
// (CTL-08 manual, SIG-02): the command passes the safety rules and is logged.
func (s *Service) signalCommand(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		RunID        string  `json:"run_id"`
		Intersection string  `json:"intersection"`
		Action       string  `json:"action"`
		Stage        string  `json:"stage"`
		Plan         string  `json:"plan"`
		Seconds      float64 `json:"seconds"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	switch p.Action {
	case field.GotoStage, field.Hold, field.Release, field.Extend, field.SetPlan:
	default:
		return nil, errf("invalid", "Unknown action %q.", p.Action)
	}
	if p.Seconds < 0 || p.Seconds > 300 {
		return nil, errf("invalid", "Seconds must be between 0 and 300.")
	}
	r, err := s.Sessions.Signal(ctx, c.Tenant, c.Scope, p.RunID, c.UserID, true,
		field.Command{Site: p.Intersection, Action: p.Action, Stage: p.Stage, Plan: p.Plan, Seconds: p.Seconds})
	if err != nil {
		return nil, err
	}
	outcome := r.Status
	s.audit(ctx, c, "signal_command", p.Intersection, outcome, p.Action+" "+p.Stage+p.Plan+" "+r.Reason)
	return r, nil
}
