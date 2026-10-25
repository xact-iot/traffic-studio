package control

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"traffic-studio/internal/model"
	"traffic-studio/sdk/go/cap"
)

// HashKey returns the stored form of an adapter key.
func HashKey(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

// Health is what the UI shows per adapter (CTL-12).
type Health struct {
	AdapterID     string    `json:"adapter_id"`
	Connected     bool      `json:"connected"`
	LastSeen      time.Time `json:"last_seen,omitempty"`
	Name          string    `json:"name,omitempty"`
	Version       string    `json:"version,omitempty"`
	Protocol      string    `json:"protocol,omitempty"`
	Requires      []string  `json:"requires,omitempty"`
	LatencyMS     float64   `json:"latency_ms"`
	Ticks         int64     `json:"ticks"`
	Missed        int64     `json:"missed_deadlines"`
	Interventions int64     `json:"interventions"`
	ActiveRuns    int       `json:"active_runs"`
	LastError     string    `json:"last_error,omitempty"`
}

// Lookup returns a registered adapter (with its key hash) or nil.
type Lookup func(ctx context.Context, tenant, id string) (*model.Adapter, string, error)

// Registry receives adapter hellos and heartbeats and tracks health.
type Registry struct {
	NC         *nats.Conn
	Tenant     string
	Scope      string
	Lookup     Lookup
	Log        *slog.Logger
	HeartbeatS float64

	mu     sync.Mutex
	health map[string]*Health
	sub    *nats.Subscription
}

func (r *Registry) prefix() string {
	return "xact.app.v1." + r.Tenant + ".traffic." + r.Scope
}

// Start subscribes to the ingest subjects.
func (r *Registry) Start() error {
	if r.HeartbeatS <= 0 {
		r.HeartbeatS = 10
	}
	r.mu.Lock()
	if r.health == nil {
		r.health = map[string]*Health{}
	}
	r.mu.Unlock()
	if r.NC == nil {
		return nil
	}
	sub, err := r.NC.Subscribe(r.prefix()+".ingest.*", r.ingest)
	r.sub = sub
	return err
}

func (r *Registry) Stop() {
	if r.sub != nil {
		r.sub.Unsubscribe()
	}
}

func (r *Registry) h(id string) *Health {
	if r.health == nil {
		r.health = map[string]*Health{}
	}
	h := r.health[id]
	if h == nil {
		h = &Health{AdapterID: id}
		r.health[id] = h
	}
	return h
}

func reply(m *nats.Msg, v any) {
	if m.Reply == "" {
		return
	}
	b, _ := json.Marshal(v)
	m.Respond(b)
}

func (r *Registry) ingest(m *nats.Msg) {
	id := m.Subject[strings.LastIndexByte(m.Subject, '.')+1:]
	if len(m.Data) > 64<<10 {
		return
	}
	var head cap.Envelope
	if json.Unmarshal(m.Data, &head) != nil {
		return
	}
	refuse := func(msg string) {
		if head.Type == cap.TypeHello {
			reply(m, cap.Welcome{Type: cap.TypeError, Error: msg})
		}
		r.Log.Warn("adapter refused", "adapter", id, "reason", msg)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a, hash, err := r.Lookup(ctx, r.Tenant, id)
	if err != nil || a == nil {
		refuse("adapter is not registered")
		return
	}
	key := m.Header.Get(cap.KeyHeader)
	if key == "" || subtle.ConstantTimeCompare([]byte(HashKey(key)), []byte(hash)) != 1 {
		refuse("invalid adapter key")
		return
	}
	if !a.Enabled {
		refuse("adapter is disabled")
		return
	}
	switch head.Type {
	case cap.TypeHello:
		var hello cap.Hello
		json.Unmarshal(m.Data, &hello)
		if hello.Protocol != cap.Protocol {
			refuse("unsupported protocol " + hello.Protocol + "; this service speaks " + cap.Protocol)
			return
		}
		r.mu.Lock()
		h := r.h(id)
		h.Connected, h.LastSeen = true, time.Now()
		h.Name, h.Version, h.Protocol, h.Requires = hello.Name, hello.Version, hello.Protocol, hello.Requires
		r.mu.Unlock()
		r.Log.Info("adapter connected", "adapter", id, "name", hello.Name, "version", hello.Version)
		reply(m, cap.Welcome{Type: cap.TypeWelcome, Protocol: cap.Protocol, HeartbeatS: r.HeartbeatS})
	case cap.TypeHeartbeat:
		r.mu.Lock()
		h := r.h(id)
		h.Connected, h.LastSeen = h.Protocol != "", time.Now()
		r.mu.Unlock()
	}
}

// Health returns health for the given adapter IDs (all known when nil).
func (r *Registry) Health(ids []string) []Health {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ids == nil {
		for id := range r.health {
			ids = append(ids, id)
		}
		sort.Strings(ids)
	}
	out := make([]Health, 0, len(ids))
	for _, id := range ids {
		h := *r.h(id)
		h.Connected = h.Connected && time.Since(h.LastSeen) < time.Duration(3*r.HeartbeatS*float64(time.Second))
		out = append(out, h)
	}
	return out
}

// Connected reports whether an adapter said hello and is still heard.
func (r *Registry) Connected(id string) (Health, bool) {
	h := r.Health([]string{id})[0]
	return h, h.Connected
}

// Forget drops health for a deleted adapter.
func (r *Registry) Forget(id string) {
	r.mu.Lock()
	delete(r.health, id)
	r.mu.Unlock()
}

// Remote returns a strategy that talks to an external adapter.
func (r *Registry) Remote(id string) Strategy {
	return &remote{r: r, id: id, subject: r.prefix() + ".request.ctl_" + id}
}

func (r *Registry) observe(id string, latency time.Duration, missed bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.h(id)
	h.Ticks++
	if missed {
		h.Missed++
	}
	if err != nil {
		h.LastError = err.Error()
	}
	ms := float64(latency.Microseconds()) / 1000
	if h.LatencyMS == 0 {
		h.LatencyMS = ms
	} else {
		h.LatencyMS = 0.9*h.LatencyMS + 0.1*ms
	}
}

func (r *Registry) runs(id string, delta int) {
	r.mu.Lock()
	r.h(id).ActiveRuns += delta
	r.mu.Unlock()
}

// AddInterventions records supervisor and controller interventions for an
// adapter's commands.
func (r *Registry) AddInterventions(id string, n int) {
	if n == 0 {
		return
	}
	r.mu.Lock()
	r.h(id).Interventions += int64(n)
	r.mu.Unlock()
}

// remote is a Strategy over NATS request/reply.
type remote struct {
	r       *Registry
	id      string
	subject string
}

func (s *remote) request(ctx context.Context, v any, out any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	msg, err := s.r.NC.RequestWithContext(ctx, s.subject, data)
	if err != nil {
		if ctx.Err() != nil {
			return ErrDeadline
		}
		return err
	}
	return json.Unmarshal(msg.Data, out)
}

func (s *remote) Start(ctx context.Context, d *cap.Describe) error {
	var ready cap.Ready
	if err := s.request(ctx, d, &ready); err != nil {
		return err
	}
	if ready.Error != "" {
		return &RefusedError{ready.Error}
	}
	s.r.runs(s.id, 1)
	return nil
}

// RefusedError is an adapter declining a run.
type RefusedError struct{ Reason string }

func (e *RefusedError) Error() string { return "adapter refused the run: " + e.Reason }

func (s *remote) Tick(ctx context.Context, t *cap.Tick) ([]cap.Command, error) {
	start := time.Now()
	var reply cap.Commands
	err := s.request(ctx, t, &reply)
	s.r.observe(s.id, time.Since(start), err == ErrDeadline, err)
	if err != nil {
		return nil, err
	}
	return reply.Commands, nil
}

func (s *remote) End(ctx context.Context, e *cap.End) {
	var ready cap.Ready
	s.request(ctx, e, &ready)
	s.r.runs(s.id, -1)
}
