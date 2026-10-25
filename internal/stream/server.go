package stream

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"traffic-studio/internal/ids"
	"traffic-studio/internal/live"
)

// Claims identify the viewer a ticket was issued to.
type Claims struct {
	UserID string
	Tenant string
	Scope  string
	RunID  string
	Token  string // XACT bearer, kept in memory only for rechecks
}

// Tickets issues single-use, short-lived tickets (STR-01, STR-02). Only the
// SHA-256 of a ticket is held; tickets are never logged.
type Tickets struct {
	mu  sync.Mutex
	m   map[string]ticket
	ttl time.Duration
}

type ticket struct {
	claims  Claims
	expires time.Time
}

func NewTickets() *Tickets { return &Tickets{m: map[string]ticket{}, ttl: 30 * time.Second} }

// Issue returns a new ticket for claims.
func (t *Tickets) Issue(c Claims) (string, time.Duration) {
	raw := ids.Secret(32)
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	for k, v := range t.m {
		if now.After(v.expires) {
			delete(t.m, k)
		}
	}
	t.m[ids.Hash(raw)] = ticket{c, now.Add(t.ttl)}
	return raw, t.ttl
}

// Redeem consumes a ticket. It fails when unknown, used or expired.
func (t *Tickets) Redeem(raw string) (Claims, bool) {
	if len(raw) != 64 {
		return Claims{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	k := ids.Hash(raw)
	v, ok := t.m[k]
	delete(t.m, k)
	if !ok || time.Now().After(v.expires) {
		return Claims{}, false
	}
	return v.claims, true
}

// Rechecker verifies that a viewer's XACT session still grants access.
type Rechecker func(ctx context.Context, c Claims) error

// Server is the WebSocket endpoint.
type Server struct {
	Hub            *Hub
	Tickets        *Tickets
	AllowedOrigins []string
	Recheck        Rechecker
	RecheckEvery   time.Duration
	DefaultHz      int
	Log            *slog.Logger
	// DevAllowAnyLocalOrigin accepts loopback origins (development mode only).
	DevAllowAnyLocalOrigin bool
}

func (s *Server) originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	origin = strings.TrimRight(origin, "/")
	for _, o := range s.AllowedOrigins {
		if strings.EqualFold(o, origin) {
			return true
		}
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if s.DevAllowAnyLocalOrigin {
		h := u.Hostname()
		if h == "localhost" || h == "127.0.0.1" || h == "::1" {
			return true
		}
	}
	// Behind the XACT application proxy: XACT has already checked that the
	// Origin is its own and passes the host the browser used as
	// X-Forwarded-Host. Trust that only for connections from loopback, where
	// the proxy runs; the single-use ticket is still required.
	if fwd := r.Header.Get("X-Forwarded-Host"); fwd != "" && fromLoopback(r) && strings.EqualFold(u.Host, fwd) {
		return true
	}
	return false
}

func fromLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ServeHTTP upgrades /traffic/ws?ticket=... to a WebSocket.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.originAllowed(r) {
		s.Log.Warn("live stream refused: origin not allowed (set TRAFFIC_ALLOWED_ORIGINS)", "origin", r.Header.Get("Origin"), "forwarded_host", r.Header.Get("X-Forwarded-Host"))
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	claims, ok := s.Tickets.Redeem(r.URL.Query().Get("ticket"))
	if !ok {
		http.Error(w, "invalid or expired ticket", http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionContextTakeover})
	if err != nil {
		return
	}
	conn.SetReadLimit(64 << 10)
	ctx, cancel := context.WithCancel(context.Background())
	hz := s.DefaultHz
	if hz <= 0 {
		hz = 4
	}
	c := &client{conn: conn, hub: s.Hub, runID: claims.RunID, claims: claims, ctx: ctx, cancel: cancel, events: make(chan live.Event, 32), fresh: make(chan struct{}, 1), hz: hz, keyNeed: true}
	s.Hub.attach(claims.RunID, c)
	defer func() {
		s.Hub.detach(claims.RunID, c)
		cancel()
		conn.CloseNow()
	}()
	s.Log.Info("viewer connected", "run", claims.RunID, "user", claims.UserID)
	go c.run()
	go s.recheckLoop(c)
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			if !errors.Is(err, context.Canceled) && websocket.CloseStatus(err) == -1 {
				s.Log.Debug("viewer read ended", "run", claims.RunID, "err", err)
			}
			return
		}
		var msg struct {
			T    string     `json:"t"`
			VP   [4]float64 `json:"vp"`
			Zoom float64    `json:"z"`
			Hz   int        `json:"hz"`
		}
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		c.mu.Lock()
		switch msg.T {
		case "subscribe", "viewport":
			if msg.VP[2] > msg.VP[0] && msg.VP[3] > msg.VP[1] {
				c.vp = viewport{West: msg.VP[0], South: msg.VP[1], East: msg.VP[2], North: msg.VP[3], Zoom: msg.Zoom, set: true}
				c.keyNeed = true
				c.forceSend = true // resend the current frame for the new view now
				c.notify()
			}
			if msg.Hz >= 1 && msg.Hz <= 10 {
				c.hz = msg.Hz
			}
		case "rate":
			if msg.Hz >= 1 && msg.Hz <= 10 {
				c.hz = msg.Hz
			}
		}
		c.mu.Unlock()
	}
}

// recheckLoop closes the connection when the viewer's XACT session expires
// or loses permission (STR-03).
func (s *Server) recheckLoop(c *client) {
	every := s.RecheckEvery
	if every == 0 {
		every = 5 * time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
			if s.Recheck == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
			err := s.Recheck(ctx, c.claims)
			cancel()
			if err != nil {
				s.Log.Info("viewer session no longer valid", "run", c.runID, "user", c.claims.UserID, "err", err)
				c.conn.Close(4001, "session expired or permission revoked")
				c.cancel()
				return
			}
		}
	}
}
