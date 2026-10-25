// Package session runs interactive simulations (SIM-01..SIM-10): it launches
// SUMO, drives the virtual controllers through TraCI, paces execution,
// publishes live frames and RTDB state, and records results.
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"traffic-studio/internal/control"
	"traffic-studio/internal/field"
	"traffic-studio/internal/files"
	"traffic-studio/internal/live"
	"traffic-studio/internal/model"
	"traffic-studio/internal/scenario"
	"traffic-studio/internal/store"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/sumotools"
)

// Publisher writes durable live state to the XACT RTDB (XI-03). Only the
// session holding a network's live binding publishes.
type Publisher interface {
	PublishDevice(ctx context.Context, deviceType, name string, groups map[string]map[string]any) error
}

// EventPublisher raises XACT events (XI-10).
type EventPublisher interface {
	PublishEvent(severity, device, message string, params map[string]any) error
}

// Errors returned to API callers.
var (
	ErrTooMany   = errors.New("the maximum number of running simulations has been reached; stop one first")
	ErrNotActive = errors.New("this run is not active")
	ErrNotReady  = errors.New("the network is not ready")
)

type Manager struct {
	Store     *store.Store
	Layout    files.Layout
	Tools     *sumotools.Tools
	Hub       *stream.Hub
	Publisher Publisher // may be nil
	Log       *slog.Logger
	Version   string // service version, recorded in manifests
	// Control receives external adapters; nil allows built-in strategies only.
	Adapters *control.Registry

	MaxSessions int
	StreamHz    int
	IdlePause   time.Duration
	IdleStop    time.Duration

	batches *batchRunner

	mu       sync.Mutex
	sessions map[string]*Session
	bindings map[string]string // network ID -> run ID holding the live binding
	wg       sync.WaitGroup
	closing  bool
}

func NewManager(st *store.Store, layout files.Layout, tools *sumotools.Tools, hub *stream.Hub, log *slog.Logger) *Manager {
	m := &Manager{Store: st, Layout: layout, Tools: tools, Hub: hub, Log: log, MaxSessions: 2, StreamHz: 4,
		IdlePause: 10 * time.Minute, IdleStop: 2 * time.Hour, sessions: map[string]*Session{}, bindings: map[string]string{}}
	hub.OnViewers = m.viewers
	return m
}

func (m *Manager) viewers(runID string, n int) {
	m.mu.Lock()
	s := m.sessions[runID]
	m.mu.Unlock()
	if s != nil {
		s.setViewers(n)
	}
}

// RecoverOrphans marks runs left active by a previous process as interrupted
// and kills any SUMO process they left behind (NFR-10).
func (m *Manager) RecoverOrphans(ctx context.Context) error {
	runs, err := m.Store.ActiveRuns(ctx)
	if err != nil {
		return err
	}
	for i := range runs {
		r := &runs[i]
		if r.PID > 0 && sumotools.Alive(r.PID) {
			m.Log.Warn("killing orphaned SUMO process", "run", r.ID, "pid", r.PID)
			sumotools.KillPID(r.PID)
		}
		now := time.Now().UTC()
		r.State, r.EndedAt, r.PID = model.RunInterrupted, &now, 0
		r.Error = "The service stopped while this run was active."
		if err := m.Store.SaveRun(ctx, r); err != nil {
			return err
		}
		m.Store.AddRunEvent(ctx, r.ID, &model.RunEvent{Kind: "interrupted", Message: r.Error})
	}
	if len(runs) > 0 {
		m.Log.Info("marked interrupted runs", "count", len(runs))
	}
	return nil
}

// StartOptions are chosen by the user when starting a session.
type StartOptions struct {
	Speed float64 // 0 = as fast as possible
	// Batch runs are headless: no live view, RTDB binding or idle stop,
	// and they use the batch worker pool instead of interactive slots.
	Headless bool
	BatchID  string
	Variant  string                 // variant name, recorded on the run
	Control  *model.ControlSettings // overrides the scenario's control
	Plans    map[string]model.Plan  // replaces intersections' plans
	// Fork starts from a saved state of another run (SIM-08); Incidents
	// are added to the scenario's.
	Fork      *model.ForkRef
	StateFile string
	Incidents []model.Incident
	Seed      *int64 // overrides the scenario's seed
	// Revision runs an exact past scenario revision (re-run); 0 = current.
	Revision int64
}

// Start launches an interactive session for a scenario (SIM-01).
func (m *Manager) Start(ctx context.Context, tenant, scope, scenarioID, actor string, opt StartOptions) (*model.Run, error) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil, errors.New("the service is shutting down")
	}
	interactive := 0
	for _, x := range m.sessions {
		if !x.headless {
			interactive++
		}
	}
	if !opt.Headless && interactive >= m.MaxSessions {
		m.mu.Unlock()
		return nil, ErrTooMany
	}
	// Reserve the slot while starting.
	placeholder := &Session{headless: opt.Headless}
	key := "starting-" + scenarioID + "-" + time.Now().String()
	m.sessions[key] = placeholder
	m.mu.Unlock()
	release := func() {
		m.mu.Lock()
		delete(m.sessions, key)
		m.mu.Unlock()
	}

	var sc *model.Scenario
	var err error
	if opt.Revision > 0 {
		sc, err = m.Store.GetScenarioRevision(ctx, tenant, scope, scenarioID, opt.Revision)
	} else {
		sc, err = m.Store.GetScenario(ctx, tenant, scope, scenarioID)
	}
	if err != nil {
		release()
		return nil, err
	}
	sc, lineage, err := scenario.Resolve(ctx, m.Store, sc)
	if err != nil {
		release()
		return nil, err
	}
	if opt.Control != nil {
		sc.Control = *opt.Control
	}
	if opt.Seed != nil {
		sc.Sim.Seed = *opt.Seed
	}
	n, err := m.Store.GetNetwork(ctx, tenant, scope, sc.NetworkID)
	if err != nil {
		release()
		return nil, err
	}
	if n.Status != "ready" {
		release()
		return nil, ErrNotReady
	}
	if err := sc.Validate(); err != nil {
		release()
		return nil, fmt.Errorf("scenario is invalid: %w", err)
	}
	run := &model.Run{
		Tenant: tenant, Scope: scope, NetworkID: n.ID, ScenarioID: sc.ID, ScenarioName: sc.Name, ScenarioRevision: sc.Revision,
		VersionNumber: sc.VersionNumber, Mode: "interactive", State: model.RunStarting, Seed: sc.Sim.Seed, CreatedBy: actor,
		BatchID: opt.BatchID, Variant: opt.Variant, ForkOf: opt.Fork,
	}
	if len(opt.Incidents) > 0 {
		sc.Incidents = append(append([]model.Incident(nil), sc.Incidents...), opt.Incidents...)
	}
	if opt.Headless {
		run.Mode = "batch"
	}
	if err := m.Store.SaveRun(ctx, run); err != nil {
		release()
		return nil, err
	}
	s := &Session{m: m, run: run, scenario: sc, lineage: lineage, network: n, actor: actor, cmds: make(chan command, 16), speed: opt.Speed,
		done: make(chan struct{}), headless: opt.Headless, planOverrides: opt.Plans, stateFile: opt.StateFile}
	if opt.Fork != nil {
		s.stateTime = opt.Fork.SimTime
	}
	if err := s.prepare(ctx); err != nil {
		release()
		now := time.Now().UTC()
		run.State, run.Error, run.EndedAt = model.RunFailed, err.Error(), &now
		m.Store.SaveRun(context.Background(), run)
		m.Store.AddRunEvent(context.Background(), run.ID, &model.RunEvent{Kind: "failed", Message: err.Error()})
		return run, err
	}
	m.mu.Lock()
	delete(m.sessions, key)
	m.sessions[run.ID] = s
	if !opt.Headless {
		m.bindings[n.ID] = run.ID
	}
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		s.loop()
		m.mu.Lock()
		delete(m.sessions, run.ID)
		if m.bindings[n.ID] == run.ID {
			delete(m.bindings, n.ID)
		}
		m.mu.Unlock()
	}()
	return run, nil
}

// holdsBinding reports whether run publishes the network's live state.
func (m *Manager) holdsBinding(networkID, runID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bindings[networkID] == runID
}

func (m *Manager) get(tenant, scope, runID string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[runID]
	if s == nil || s.run == nil || s.run.Tenant != tenant || s.run.Scope != scope {
		return nil, ErrNotActive
	}
	return s, nil
}

// Control applies a session command (SIM-02, SIM-03).
func (m *Manager) Control(ctx context.Context, tenant, scope, runID, action string, value float64, actor string) (live.Status, error) {
	s, err := m.get(tenant, scope, runID)
	if err != nil {
		return live.Status{}, err
	}
	switch action {
	case "pause", "resume", "stop":
	case "step":
		if value < 0 || value > 3600 {
			return live.Status{}, errors.New("step must be between 0 and 3600 seconds")
		}
	case "jump":
		if value <= 0 || value > 48*3600 {
			return live.Status{}, errors.New("jump needs a time of day in seconds")
		}
	case "speed":
		if value < 0 || value > 100 {
			return live.Status{}, errors.New("speed must be between 0 (as fast as possible) and 100")
		}
	default:
		return live.Status{}, fmt.Errorf("unknown action %q", action)
	}
	reply := make(chan live.Status, 1)
	select {
	case s.cmds <- command{action: action, value: value, actor: actor, reply: reply}:
	case <-ctx.Done():
		return live.Status{}, ctx.Err()
	case <-s.done:
		return live.Status{}, ErrNotActive
	}
	select {
	case st := <-reply:
		return st, nil
	case <-ctx.Done():
		return live.Status{}, ctx.Err()
	case <-s.done:
		return s.status(), nil
	}
}

// Signal applies a stage-level command to one intersection of a running
// session (CTL-08, CTL-09). Manual commands come from a user; others from a
// control strategy named by source.
func (m *Manager) Signal(ctx context.Context, tenant, scope, runID, source string, manual bool, cmd field.Command) (field.Result, error) {
	s, err := m.get(tenant, scope, runID)
	if err != nil {
		return field.Result{}, err
	}
	reply := make(chan field.Result, 1)
	select {
	case s.cmds <- command{action: "signal", actor: source, sig: cmd, manual: manual, sigReply: reply}:
	case <-ctx.Done():
		return field.Result{}, ctx.Err()
	case <-s.done:
		return field.Result{}, ErrNotActive
	}
	select {
	case r := <-reply:
		return r, nil
	case <-ctx.Done():
		return field.Result{}, ctx.Err()
	}
}

// Incident adds ("add"), clears or extends an incident in a running session
// (INC-01, INC-04).
func (m *Manager) Incident(ctx context.Context, tenant, scope, runID, action, actor string, inc model.Incident) (model.Incident, error) {
	s, err := m.get(tenant, scope, runID)
	if err != nil {
		return inc, err
	}
	reply := make(chan incidentReply, 1)
	select {
	case s.cmds <- command{action: "incident", actor: actor, incAction: action, incident: inc, incReply: reply}:
	case <-ctx.Done():
		return inc, ctx.Err()
	case <-s.done:
		return inc, ErrNotActive
	}
	select {
	case r := <-reply:
		return r.inc, r.err
	case <-ctx.Done():
		return inc, ctx.Err()
	}
}

// Status returns a live session's status.
func (m *Manager) Status(tenant, scope, runID string) (live.Status, bool) {
	s, err := m.get(tenant, scope, runID)
	if err != nil {
		return live.Status{}, false
	}
	return s.status(), true
}

// Active lists live sessions in a tenant/scope.
func (m *Manager) Active(tenant, scope string) []live.Status {
	m.mu.Lock()
	var list []*Session
	for _, s := range m.sessions {
		if s.run != nil && s.run.Tenant == tenant && s.run.Scope == scope {
			list = append(list, s)
		}
	}
	m.mu.Unlock()
	out := make([]live.Status, 0, len(list))
	for _, s := range list {
		out = append(out, s.status())
	}
	return out
}

// Count returns the number of running sessions (for health and metrics).
func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// Shutdown pauses and finalises every session: they are marked interrupted
// after their outputs are flushed (NFR-10).
func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	m.closing = true
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		if s.run != nil {
			list = append(list, s)
		}
	}
	m.mu.Unlock()
	for _, s := range list {
		select {
		case s.cmds <- command{action: "shutdown"}:
		case <-s.done:
		case <-ctx.Done():
		}
	}
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		for _, s := range list {
			if s.proc != nil {
				s.proc.Kill()
			}
		}
	}
}

// Manifest is the reproducibility record of a run (SIM-10).
type Manifest struct {
	RunID            string            `json:"run_id"`
	NetworkID        string            `json:"network_id"`
	NetworkName      string            `json:"network_name"`
	VersionNumber    int               `json:"network_version"`
	VersionFiles     map[string]string `json:"network_files_sha256"`
	ScenarioID       string            `json:"scenario_id"`
	ScenarioRevision int64             `json:"scenario_revision"`
	Scenario         *model.Scenario   `json:"scenario"`
	DemandFiles      map[string]string `json:"demand_files_sha256"`
	Seed             int64             `json:"seed"`
	SUMOVersion      string            `json:"sumo_version"`
	ServiceVersion   string            `json:"service_version"`
	Control          map[string]string `json:"control"` // tl -> controller description
	Lineage          []scenario.Ref    `json:"scenario_lineage,omitempty"`
	BatchID          string            `json:"batch_id,omitempty"`
	Variant          string            `json:"variant,omitempty"`
	ForkOf           *model.ForkRef    `json:"fork_of,omitempty"`
	StartedAt        time.Time         `json:"started_at"`
	EndedAt          *time.Time        `json:"ended_at,omitempty"`
	CreatedBy        string            `json:"created_by"`
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func (m *Manager) runDir(r *model.Run) string {
	return m.Layout.Run(r.Tenant, r.Scope, r.NetworkID, r.ID)
}

// DeleteRunFiles removes a run's directory.
func (m *Manager) DeleteRunFiles(r *model.Run) error {
	dir := m.runDir(r)
	if filepath.Base(dir) != r.ID {
		return errors.New("refusing to delete unexpected directory")
	}
	return os.RemoveAll(dir)
}

func jsonRaw(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	return json.RawMessage(b), err
}

func jsonUnmarshal(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return errors.New("empty")
	}
	return json.Unmarshal(raw, v)
}

// SaveState saves the SUMO state of a running session (SIM-08).
func (m *Manager) SaveState(ctx context.Context, tenant, scope, runID, actor string) (model.SavedState, error) {
	s, err := m.get(tenant, scope, runID)
	if err != nil {
		return model.SavedState{}, err
	}
	reply := make(chan stateReply, 1)
	select {
	case s.cmds <- command{action: "save_state", actor: actor, stateReply: reply}:
	case <-ctx.Done():
		return model.SavedState{}, ctx.Err()
	case <-s.done:
		return model.SavedState{}, ErrNotActive
	}
	select {
	case r := <-reply:
		return r.state, r.err
	case <-ctx.Done():
		return model.SavedState{}, ctx.Err()
	}
}

// StatePath returns the absolute path of a run's saved state.
func (m *Manager) StatePath(r *model.Run, st model.SavedState) string {
	return filepath.Join(m.runDir(r), st.File)
}
