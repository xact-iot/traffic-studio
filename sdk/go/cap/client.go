package cap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

// Episode is one run as seen by an adapter. Tick is called once per control
// interval, in order, and returns the commands for that interval.
type Episode interface {
	Tick(t *Tick) []Command
	End(e *End)
}

// Factory creates an episode when a run starts. Returning an error refuses
// the run's intersections (they run their fallback plans).
type Factory func(d *Describe) (Episode, error)

// Subjects returns the adapter's ingest and control subjects.
func Subjects(tenant, scope, adapterID string) (ingest, control string) {
	p := "xact.app.v1." + tenant + ".traffic." + scope
	return p + ".ingest." + adapterID, p + ".request.ctl_" + adapterID
}

// Client connects an adapter to the service.
type Client struct {
	Conn      *nats.Conn
	Tenant    string // default "default"
	Scope     string // default "default"
	AdapterID string
	Key       string
	Name      string
	Version   string
	Requires  []string
	// Logf receives progress messages; nil discards them.
	Logf func(format string, args ...any)

	mu       sync.Mutex
	episodes map[string]*episode
}

type episode struct {
	ep Episode
	in chan *nats.Msg
}

func (c *Client) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}

// Run says hello, then serves runs until ctx ends. It re-sends hello when
// the service restarts or the connection is re-established.
func (c *Client) Run(ctx context.Context, factory Factory) error {
	if c.Tenant == "" {
		c.Tenant = "default"
	}
	if c.Scope == "" {
		c.Scope = "default"
	}
	if c.AdapterID == "" || c.Key == "" {
		return errors.New("cap: AdapterID and Key are required")
	}
	c.episodes = map[string]*episode{}
	ingest, control := Subjects(c.Tenant, c.Scope, c.AdapterID)
	sub, err := c.Conn.Subscribe(control, func(m *nats.Msg) { c.dispatch(m, factory) })
	if err != nil {
		return err
	}
	defer sub.Unsubscribe()
	heartbeat := 10 * time.Second
	welcomed := false
	for {
		if !welcomed {
			w, err := c.hello(ingest)
			switch {
			case err != nil:
				c.logf("hello: %v (retrying)", err)
			case w.Type == TypeError:
				return fmt.Errorf("cap: service refused adapter: %s", w.Error)
			default:
				welcomed = true
				if w.HeartbeatS > 0 {
					heartbeat = time.Duration(w.HeartbeatS * float64(time.Second))
				}
				c.logf("connected as %s", c.AdapterID)
			}
		} else if err := c.publish(ingest, Heartbeat{Type: TypeHeartbeat, AdapterID: c.AdapterID}); err != nil {
			welcomed = false
		}
		wait := heartbeat
		if !welcomed {
			wait = 5 * time.Second
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (c *Client) hello(subject string) (Welcome, error) {
	data, _ := json.Marshal(Hello{Type: TypeHello, Protocol: Protocol, AdapterID: c.AdapterID, Name: c.Name,
		Version: c.Version, Modes: []string{"lockstep", "realtime"}, Requires: c.Requires})
	msg := nats.NewMsg(subject)
	msg.Header.Set(KeyHeader, c.Key)
	msg.Data = data
	resp, err := c.Conn.RequestMsg(msg, 5*time.Second)
	if err != nil {
		return Welcome{}, err
	}
	var w Welcome
	err = json.Unmarshal(resp.Data, &w)
	return w, err
}

func (c *Client) publish(subject string, v any) error {
	data, _ := json.Marshal(v)
	msg := nats.NewMsg(subject)
	msg.Header.Set(KeyHeader, c.Key)
	msg.Data = data
	return c.Conn.PublishMsg(msg)
}

func respond(m *nats.Msg, v any) {
	data, _ := json.Marshal(v)
	m.Respond(data)
}

// dispatch routes a service message to its run. Each run is served by its
// own goroutine, so parallel runs (batches) do not wait for each other.
func (c *Client) dispatch(m *nats.Msg, factory Factory) {
	var head struct {
		Type  string `json:"type"`
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(m.Data, &head); err != nil {
		return
	}
	switch head.Type {
	case TypeDescribe:
		var d Describe
		if err := json.Unmarshal(m.Data, &d); err != nil {
			respond(m, Ready{Type: TypeReady, Error: "invalid describe: " + err.Error()})
			return
		}
		ep, err := factory(&d)
		if err != nil {
			respond(m, Ready{Type: TypeReady, Error: err.Error()})
			return
		}
		e := &episode{ep: ep, in: make(chan *nats.Msg, 64)}
		c.mu.Lock()
		c.episodes[d.RunID] = e
		c.mu.Unlock()
		go c.serve(d.RunID, e)
		c.logf("run %s started: %d intersections, %s", d.RunID, len(d.Intersections), d.Sync)
		respond(m, Ready{Type: TypeReady})
	case TypeTick, TypeEnd:
		c.mu.Lock()
		e := c.episodes[head.RunID]
		c.mu.Unlock()
		if e == nil {
			if head.Type == TypeTick {
				respond(m, Commands{Type: TypeCommands})
			} else {
				respond(m, Ready{Type: TypeReady})
			}
			return
		}
		e.in <- m
	}
}

func (c *Client) serve(runID string, e *episode) {
	for m := range e.in {
		var head Envelope
		json.Unmarshal(m.Data, &head)
		if head.Type == TypeEnd {
			var end End
			json.Unmarshal(m.Data, &end)
			e.ep.End(&end)
			respond(m, Ready{Type: TypeReady})
			c.mu.Lock()
			delete(c.episodes, runID)
			c.mu.Unlock()
			c.logf("run %s ended: %s", runID, end.Reason)
			return
		}
		var t Tick
		if err := json.Unmarshal(m.Data, &t); err != nil {
			continue
		}
		cmds := e.ep.Tick(&t)
		if cmds == nil {
			cmds = []Command{}
		}
		respond(m, Commands{Type: TypeCommands, Seq: t.Seq, Commands: cmds})
	}
}
