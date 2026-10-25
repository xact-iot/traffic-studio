package stream

import (
	"context"
	"encoding/json"
	"math"
	"sync"
	"time"

	"github.com/coder/websocket"

	"traffic-studio/internal/live"
)

// ProtocolVersion is carried in every message (STR-07).
const ProtocolVersion = 1

// VehicleZoom is the zoom level from which individual vehicles are sent
// (UI-08); below it viewers get link congestion only (STR-08).
const VehicleZoom = 15

const keyFrameInterval = 10 * time.Second

type viewport struct {
	West, South, East, North float64
	Zoom                     float64
	set                      bool
}

func (v viewport) contains(lon, lat float64) bool {
	if !v.set {
		return true
	}
	return lon >= v.West && lon <= v.East && lat >= v.South && lat <= v.North
}

// withMargin grows the viewport so vehicles entering the view are already known.
func (v viewport) withMargin() viewport {
	dx, dy := (v.East-v.West)*0.15, (v.North-v.South)*0.15
	v.West, v.East, v.South, v.North = v.West-dx, v.East+dx, v.South-dy, v.North+dy
	return v
}

type sent struct {
	x, y   int32
	h, s   int16
	f      uint8
	frameN uint64
}

type client struct {
	conn      *websocket.Conn
	hub       *Hub
	runID     string
	claims    Claims
	ctx       context.Context
	cancel    context.CancelFunc
	events    chan live.Event
	fresh     chan struct{} // signalled when the run publishes a frame
	forceSend bool          // the view changed: send the current frame again
	mu        sync.Mutex
	vp        viewport
	hz        int
	keyNeed   bool

	// writer state
	known     map[int]bool // keys whose names the client has
	last      map[int]sent
	sigSent   map[string]live.Signal
	lastKey   time.Time
	lastLinks time.Time
	lastSig   time.Time
	lastStat  time.Time
	lastSeq   uint64
	typesSent bool
	incSent   string
	origin    [2]float64
	frameN    uint64
}

func (c *client) sendEvent(e live.Event) {
	select {
	case c.events <- e:
	default: // drop events for a viewer that is not keeping up
	}
}

func (c *client) close(reason string) {
	c.conn.Close(websocket.StatusGoingAway, reason)
	c.cancel()
}

func (c *client) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	return c.conn.Write(ctx, websocket.MessageText, b)
}

// run writes frames at the client's rate until the connection ends. A slow
// connection simply sees fewer frames: each tick takes the newest frame, and
// a write that cannot complete forces a key frame next time.
// notify wakes the writer without blocking the publisher.
func (c *client) notify() {
	select {
	case c.fresh <- struct{}{}:
	default:
	}
}

// run sends each newly published frame as soon as it appears, at most hz
// times a second. Following the publisher instead of a separate timer keeps
// frame spacing even; the two timers drifting apart made gaps alternate
// between short and long, which showed as stop-start motion.
func (c *client) run() {
	var lastSent time.Time
	keepalive := time.NewTicker(time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case e := <-c.events:
			if err := c.write(map[string]any{"t": "event", "v": ProtocolVersion, "event": e}); err != nil {
				c.cancel()
				return
			}
			continue
		case <-c.fresh:
		case <-keepalive.C: // status refresh while paused or between frames
		}
		c.mu.Lock()
		hz, force := c.hz, c.forceSend
		c.forceSend = false
		c.mu.Unlock()
		if wait := time.Second/time.Duration(hz) - time.Since(lastSent); wait > 0 {
			select {
			case <-c.ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		f := c.hub.Latest(c.runID)
		if f == nil || (f.Seq == c.lastSeq && !force) {
			continue
		}
		c.lastSeq = f.Seq
		lastSent = time.Now()
		if err := c.writeFrame(f); err != nil {
			c.cancel()
			return
		}
	}
}

func (c *client) writeFrame(f *live.Frame) error {
	now := time.Now()
	c.mu.Lock()
	vp := c.vp
	key := c.keyNeed || now.Sub(c.lastKey) > keyFrameInterval
	c.keyNeed = false
	c.mu.Unlock()
	if !c.typesSent {
		if err := c.write(map[string]any{"t": "types", "v": ProtocolVersion, "types": f.Types}); err != nil {
			return err
		}
		c.typesSent = true
	}
	if now.Sub(c.lastStat) >= time.Second || f.Status.State != "running" {
		st := f.Status
		st.Viewers = c.hub.Viewers(c.runID)
		if err := c.write(map[string]any{"t": "status", "v": ProtocolVersion, "status": st}); err != nil {
			return err
		}
		c.lastStat = now
	}
	if err := c.writeSignals(f, now); err != nil {
		return err
	}
	if inc, _ := json.Marshal(f.Incidents); string(inc) != c.incSent {
		if err := c.write(map[string]any{"t": "inc", "v": ProtocolVersion, "time": f.SimTime, "incidents": f.Incidents}); err != nil {
			return err
		}
		c.incSent = string(inc)
	}
	if now.Sub(c.lastLinks) >= time.Second {
		if err := c.writeLinks(f); err != nil {
			return err
		}
		c.lastLinks = now
	}
	if !vp.set || vp.Zoom >= VehicleZoom {
		if err := c.writeVehicles(f, vp.withMargin(), key); err != nil {
			c.mu.Lock()
			c.keyNeed = true
			c.mu.Unlock()
			return err
		}
		if key {
			c.lastKey = now
		}
	} else if len(c.last) > 0 {
		// Zoomed out: tell the client to drop its vehicles.
		rm := make([]int, 0, len(c.last))
		for k := range c.last {
			rm = append(rm, k)
		}
		c.last = map[int]sent{}
		return c.write(map[string]any{"t": "veh", "v": ProtocolVersion, "seq": f.Seq, "time": f.SimTime, "key": true, "rm": rm})
	}
	return nil
}

func (c *client) writeSignals(f *live.Frame, now time.Time) error {
	full := now.Sub(c.lastSig) > 5*time.Second || c.sigSent == nil
	changed := map[string]live.Signal{}
	if c.sigSent == nil {
		c.sigSent = map[string]live.Signal{}
	}
	for id, s := range f.Signals {
		prev, ok := c.sigSent[id]
		if full || !ok || prev.State != s.State || prev.Stage != s.Stage || prev.Mode != s.Mode || prev.Plan != s.Plan {
			changed[id] = s
			c.sigSent[id] = s
		}
	}
	if len(changed) == 0 {
		return nil
	}
	if full {
		c.lastSig = now
	}
	return c.write(map[string]any{"t": "sig", "v": ProtocolVersion, "time": f.SimTime, "tl": changed})
}

func (c *client) writeLinks(f *live.Frame) error {
	n := len(f.Links)
	e, r, cnt, q := make([]int, 0, n), make([]int, 0, n), make([]int, 0, n), make([]int, 0, n)
	for _, l := range f.Links {
		e = append(e, l.Edge)
		r = append(r, int(math.Round(math.Min(l.Ratio, 2)*100)))
		cnt = append(cnt, l.Count)
		q = append(q, l.Halting)
	}
	return c.write(map[string]any{"t": "links", "v": ProtocolVersion, "time": f.SimTime, "e": e, "r": r, "n": cnt, "q": q})
}

// writeVehicles sends vehicles in the viewport as micro-degree offsets from an
// origin, either all of them (key frame) or only those that changed.
func (c *client) writeVehicles(f *live.Frame, vp viewport, key bool) error {
	if c.last == nil {
		c.last = map[int]sent{}
		c.known = map[int]bool{}
	}
	if key || c.origin == [2]float64{} {
		if vp.set {
			c.origin = [2]float64{math.Round((vp.West+vp.East)/2*1e4) / 1e4, math.Round((vp.South+vp.North)/2*1e4) / 1e4}
		} else if len(f.Vehicles) > 0 {
			c.origin = [2]float64{math.Round(f.Vehicles[0].Lon*1e4) / 1e4, math.Round(f.Vehicles[0].Lat*1e4) / 1e4}
		}
	}
	c.frameN++
	var (
		keys     []int
		xs, ys   []int32
		hs, ss   []int16
		fs       []uint8
		newNames [][3]any
	)
	for _, v := range f.Vehicles {
		if !vp.contains(v.Lon, v.Lat) {
			continue
		}
		st := sent{
			x: int32(math.Round((v.Lon - c.origin[0]) * 1e6)), y: int32(math.Round((v.Lat - c.origin[1]) * 1e6)),
			h: int16(math.Round(v.Heading)), s: int16(math.Round(v.Speed * 10)), f: v.Flags, frameN: c.frameN,
		}
		prev, had := c.last[v.Key]
		c.last[v.Key] = st
		if !key && had && prev.x == st.x && prev.y == st.y && prev.h == st.h && prev.s == st.s && prev.f == st.f {
			continue
		}
		if !c.known[v.Key] && f.Names != nil {
			id, typ := f.Names.Get(v.Key)
			newNames = append(newNames, [3]any{v.Key, id, typ})
			c.known[v.Key] = true
		}
		keys = append(keys, v.Key)
		xs, ys, hs, ss, fs = append(xs, st.x), append(ys, st.y), append(hs, st.h), append(ss, st.s), append(fs, st.f)
	}
	var rm []int
	for k, s := range c.last {
		if s.frameN != c.frameN {
			rm = append(rm, k)
			delete(c.last, k)
		}
	}
	if len(newNames) > 0 {
		if err := c.write(map[string]any{"t": "dict", "v": ProtocolVersion, "veh": newNames}); err != nil {
			return err
		}
	}
	if !key && len(keys) == 0 && len(rm) == 0 {
		return nil
	}
	return c.write(map[string]any{
		"t": "veh", "v": ProtocolVersion, "seq": f.Seq, "time": f.SimTime, "key": key, "o": c.origin,
		"k": keys, "x": xs, "y": ys, "h": hs, "s": ss, "f": fs, "rm": rm,
	})
}
