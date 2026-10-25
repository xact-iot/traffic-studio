// Package xact integrates with the XACT server: live session checks through
// XACT's application session API, NATS request handling on the application
// subjects, and RTDB publishing through native ingest (XI-02, XI-03, XI-07).
package xact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	nats "github.com/nats-io/nats.go"

	"traffic-studio/internal/config"
	"traffic-studio/internal/ids"
)

// Session is XACT's answer for a bearer token, from
// GET {XACT_API_URL}/api/v1/applications/traffic/session.
type Session struct {
	ApplicationID string          `json:"application_id"`
	UserID        string          `json:"user_id"`
	Tenant        string          `json:"tenant"`
	Roles         []string        `json:"roles"`
	Resource      string          `json:"resource"`
	Permissions   map[string]bool `json:"permissions"`
	ExpiresAt     time.Time       `json:"expires_at"`
	InboxPrefix   string          `json:"inbox_prefix"`
}

// ErrUnauthorized means the token is missing, expired or not valid for the application.
var ErrUnauthorized = errors.New("session invalid or expired")

// Authorizer validates bearer tokens with XACT, caching answers for at most
// 30 seconds so revoked permissions take effect quickly (NFR-20).
type Authorizer struct {
	BaseURL string
	Client  *http.Client
	TTL     time.Duration

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	s       Session
	expires time.Time
}

func NewAuthorizer(baseURL string) *Authorizer {
	return &Authorizer{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Client:  &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		TTL:     30 * time.Second,
		cache:   map[string]cached{},
	}
}

// Session returns the validated XACT session for token.
func (a *Authorizer) Session(ctx context.Context, token string) (Session, error) {
	if token == "" || len(token) > 8192 {
		return Session{}, ErrUnauthorized
	}
	key := ids.Hash(token)
	now := time.Now()
	a.mu.Lock()
	if c, ok := a.cache[key]; ok && now.Before(c.expires) {
		a.mu.Unlock()
		return c.s, nil
	}
	a.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.BaseURL+"/api/v1/applications/"+config.ApplicationID+"/session", nil)
	if err != nil {
		return Session{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := a.Client.Do(req)
	if err != nil {
		return Session{}, errors.New("XACT authorization unavailable")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return Session{}, ErrUnauthorized
	default:
		return Session{}, fmt.Errorf("XACT authorization unavailable (HTTP %d)", res.StatusCode)
	}
	var s Session
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&s); err != nil {
		return Session{}, errors.New("invalid XACT session response")
	}
	if s.ApplicationID != config.ApplicationID || s.Resource != config.Resource || s.UserID == "" || !s.ExpiresAt.After(now) {
		return Session{}, ErrUnauthorized
	}
	exp := now.Add(a.TTL)
	if s.ExpiresAt.Before(exp) {
		exp = s.ExpiresAt
	}
	a.mu.Lock()
	if len(a.cache) > 10000 {
		a.cache = map[string]cached{}
	}
	a.cache[key] = cached{s, exp}
	a.mu.Unlock()
	return s, nil
}

// Request is the envelope XACT's browser helper sends.
type Request struct {
	Version  int             `json:"version"`
	ID       string          `json:"request_id"`
	Session  string          `json:"session"`
	Revision *int64          `json:"revision"`
	Payload  json.RawMessage `json:"payload"`
}

// Response is the envelope returned to the browser.
type Response struct {
	OK       bool      `json:"ok"`
	ID       string    `json:"request_id"`
	Revision int64     `json:"revision,omitempty"`
	Data     any       `json:"data,omitempty"`
	Error    *RPCError `json:"error,omitempty"`
}

type RPCError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Handler processes an authenticated operation.
type Handler func(ctx context.Context, s Session, op string, req Request) Response

// Listener subscribes to the application's operation subjects.
type Listener struct {
	NC        *nats.Conn
	Cfg       config.Config
	Auth      *Authorizer
	Handle    Handler
	Ops       []string
	Log       *slog.Logger
	inflight  sync.WaitGroup
	subs      []*nats.Subscription
	semaphore chan struct{}
}

// Start subscribes to each listed operation individually (so the service's
// own ctl_* adapter requests never reach it).
func (l *Listener) Start() error {
	l.semaphore = make(chan struct{}, 64)
	prefix := l.Cfg.SubjectPrefix() + ".request."
	for _, op := range l.Ops {
		op := op
		sub, err := l.NC.Subscribe(prefix+op, func(m *nats.Msg) {
			select {
			case l.semaphore <- struct{}{}:
			default:
				l.reply(m, Response{Error: &RPCError{"busy", "The traffic service is busy; try again."}})
				return
			}
			l.inflight.Add(1)
			go func() {
				defer func() { <-l.semaphore; l.inflight.Done() }()
				l.message(m, op)
			}()
		})
		if err != nil {
			return err
		}
		l.subs = append(l.subs, sub)
	}
	return nil
}

// Drain stops accepting requests and waits for in-flight ones.
func (l *Listener) Drain(ctx context.Context) {
	for _, s := range l.subs {
		s.Unsubscribe()
	}
	done := make(chan struct{})
	go func() { l.inflight.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (l *Listener) reply(m *nats.Msg, r Response) {
	if m.Reply == "" {
		return
	}
	b, _ := json.Marshal(r)
	if err := m.Respond(b); err != nil {
		l.Log.Warn("reply failed", "subject", m.Subject, "err", err)
	}
}

func (l *Listener) message(m *nats.Msg, op string) {
	var req Request
	if len(m.Data) > 1<<20 || json.Unmarshal(m.Data, &req) != nil {
		l.reply(m, Response{Error: &RPCError{"invalid", "Invalid request envelope"}})
		return
	}
	res := Response{ID: req.ID}
	if req.Version != 1 || req.ID == "" || len(req.ID) > 128 {
		res.Error = &RPCError{"invalid", "Invalid request envelope"}
		l.reply(m, res)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	s, err := l.Auth.Session(ctx, req.Session)
	if err != nil {
		res.Error = &RPCError{"unauthorized", err.Error()}
		l.reply(m, res)
		return
	}
	// The reply inbox must belong to the browser session that owns the token,
	// so a captured token cannot be replayed from another connection.
	if s.Tenant != l.Cfg.Tenant || s.InboxPrefix == "" || !strings.HasPrefix(m.Reply, s.InboxPrefix+".") {
		res.Error = &RPCError{"forbidden", "Session, tenant or reply inbox mismatch"}
		l.reply(m, res)
		return
	}
	l.reply(m, l.Handle(ctx, s, op, req))
}

var token = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

const ingestPrefix = "xact.internal.ingest_request."

// Publisher sends RTDB device snapshots through XACT's native ingest. It
// remembers what it sent and sends only changed tags (XI-07); XACT merges
// partial updates into the device.
type Publisher struct {
	NC     *nats.Conn
	Tenant string
	Zone   string
	// NotificationID is the XACT notification profile attached to events
	// (TRAFFIC_EVENT_NOTIFICATION_ID); 0 records events without notifying.
	NotificationID int

	mu   sync.Mutex
	last map[string]map[string]any // device -> "group.tag" -> value
}

type ingestEvent struct {
	Operation  string  `json:"operation,omitempty"`
	Tenant     string  `json:"tenant"`
	Zone       string  `json:"zone"`
	DeviceType string  `json:"device_type"`
	DeviceName string  `json:"device_name"`
	TagData    tagData `json:"tag_data"`
}

type tagData struct {
	Groups       map[string]map[string]any
	DirectTags   map[string]any
	TSUnixMilli  int64
	TemplateName string `json:",omitempty"`
}

func validPath(p string) bool {
	for _, t := range strings.Split(p, ".") {
		if !token.MatchString(t) {
			return false
		}
	}
	return true
}

func (p *Publisher) subject(kind, deviceType, name string) string {
	s := "xact.internal." + kind + "." + p.Tenant
	if p.Zone != "" {
		s += ".zone." + p.Zone
	}
	return s + "." + deviceType + "." + name
}

// PublishDevice publishes changed tags of a device.
func (p *Publisher) PublishDevice(ctx context.Context, deviceType, name string, groups map[string]map[string]any) error {
	if !validPath(deviceType) || !token.MatchString(name) || len(name) > ids.MaxDeviceName {
		return fmt.Errorf("invalid XACT device %s.%s", deviceType, name)
	}
	key := deviceType + "." + name
	p.mu.Lock()
	if p.last == nil {
		p.last = map[string]map[string]any{}
	}
	prev := p.last[key]
	changed := map[string]map[string]any{}
	next := map[string]any{}
	for g, tags := range groups {
		for t, v := range tags {
			k := g + "." + t
			next[k] = v
			if old, ok := prev[k]; !ok || fmt.Sprint(old) != fmt.Sprint(v) {
				if changed[g] == nil {
					changed[g] = map[string]any{}
				}
				changed[g][t] = v
			}
		}
	}
	p.mu.Unlock()
	if len(changed) == 0 {
		return nil
	}
	raw, err := json.Marshal(ingestEvent{Tenant: p.Tenant, Zone: p.Zone, DeviceType: deviceType, DeviceName: name,
		TagData: tagData{Groups: changed, TSUnixMilli: time.Now().UnixMilli()}})
	if err != nil {
		return err
	}
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	msg, err := p.NC.RequestWithContext(c, p.subject("ingest_request", deviceType, name), raw)
	if err != nil {
		return err
	}
	var reply struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		return fmt.Errorf("invalid ingest reply: %w", err)
	}
	if reply.Status != "accepted" {
		return fmt.Errorf("XACT ingest rejected: %s", reply.Error)
	}
	p.mu.Lock()
	merged := map[string]any{}
	for k, v := range prev {
		merged[k] = v
	}
	for k, v := range next {
		merged[k] = v
	}
	p.last[key] = merged
	p.mu.Unlock()
	return nil
}

// DeleteDevice removes a device from the RTDB.
func (p *Publisher) DeleteDevice(ctx context.Context, deviceType, name string) error {
	if !validPath(deviceType) || !token.MatchString(name) {
		return errors.New("invalid XACT device")
	}
	raw, _ := json.Marshal(ingestEvent{Operation: "delete", Tenant: p.Tenant, Zone: p.Zone, DeviceType: deviceType, DeviceName: name})
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	msg, err := p.NC.RequestWithContext(c, p.subject("delete_request", deviceType, name), raw)
	if err != nil {
		return err
	}
	var reply struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		return err
	}
	if reply.Status != "accepted" {
		return fmt.Errorf("XACT delete rejected: %s", reply.Error)
	}
	p.mu.Lock()
	delete(p.last, deviceType+"."+name)
	p.mu.Unlock()
	return nil
}

// Forget clears the change cache (after XACT reconnects, resend everything).
func (p *Publisher) Forget() {
	p.mu.Lock()
	p.last = nil
	p.mu.Unlock()
}

// Connect opens the scoped NATS connection with unlimited reconnects.
func Connect(cfg config.Config, log *slog.Logger, onReconnect func()) (*nats.Conn, error) {
	opts := []nats.Option{
		nats.Name("traffic-studio"),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2 * time.Second),
		nats.ReconnectJitter(500*time.Millisecond, 2*time.Second),
		nats.Timeout(5 * time.Second),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err != nil {
				log.Warn("NATS disconnected", "err", err)
			}
		}),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			log.Info("NATS reconnected", "url", nc.ConnectedUrlRedacted())
			if onReconnect != nil {
				onReconnect()
			}
		}),
		nats.ErrorHandler(func(_ *nats.Conn, sub *nats.Subscription, err error) {
			subject := ""
			if sub != nil {
				subject = sub.Subject
			}
			log.Warn("NATS error", "subject", subject, "err", err)
		}),
		nats.CustomInboxPrefix("_INBOX." + strings.ReplaceAll(cfg.NATSUser, ":", "_")),
	}
	if cfg.NATSCredsFile != "" {
		opts = append(opts, nats.UserCredentials(cfg.NATSCredsFile))
	} else {
		opts = append(opts, nats.UserInfo(cfg.NATSUser, cfg.NATSPassword))
	}
	// Keep trying at startup too: XACT may start after the service.
	opts = append(opts, nats.RetryOnFailedConnect(true))
	return nats.Connect(cfg.NATSURL, opts...)
}

// PublishEvent raises an XACT event (XI-10) through XACT's application
// event relay: it appears in the event log and can trigger notifications.
// Severity is DEBUG, INFO, WARN, ERROR or CRITICAL; device is an RTDB path.
func (p *Publisher) PublishEvent(severity, device, message string, params map[string]any) error {
	raw, err := json.Marshal(map[string]any{"severity": severity, "device": device, "message": message, "params": params,
		"notification_id": p.NotificationID, "timestamp": time.Now().UTC()})
	if err != nil {
		return err
	}
	return p.NC.Publish("xact.internal.event_request."+p.Tenant+".traffic", raw)
}
