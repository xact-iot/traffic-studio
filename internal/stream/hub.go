// Package stream serves the live WebSocket (spec §4.7): single-use tickets,
// per-viewer viewport filtering and change-only frames, and backpressure that
// never slows the simulation (STR-10). It does not use XACT's NATS or RTDB.
package stream

import (
	"sync"
	"time"

	"traffic-studio/internal/live"
)

// Hub holds the latest frame of every running session and its viewers.
type Hub struct {
	mu    sync.RWMutex
	feeds map[string]*feed
	// OnViewers is called when a run's viewer count changes.
	OnViewers func(runID string, n int)
}

type feed struct {
	mu      sync.RWMutex
	latest  *live.Frame
	clients map[*client]struct{}
	ended   bool
}

func NewHub() *Hub { return &Hub{feeds: map[string]*feed{}} }

func (h *Hub) feed(runID string, create bool) *feed {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.feeds[runID]
	if f == nil && create {
		f = &feed{clients: map[*client]struct{}{}}
		h.feeds[runID] = f
	}
	return f
}

// Publish replaces a run's latest frame. Clients pick it up at their own rate.
func (h *Hub) Publish(runID string, f *live.Frame) {
	fd := h.feed(runID, true)
	fd.mu.Lock()
	fd.latest = f
	for c := range fd.clients {
		c.notify()
	}
	fd.mu.Unlock()
}

// Event sends a run event to all its viewers immediately.
func (h *Hub) Event(runID string, e live.Event) {
	fd := h.feed(runID, false)
	if fd == nil {
		return
	}
	fd.mu.RLock()
	defer fd.mu.RUnlock()
	for c := range fd.clients {
		c.sendEvent(e)
	}
}

// End marks a run finished: viewers get the final status, then the feed is
// removed once they disconnect or after a grace period.
func (h *Hub) End(runID string, final *live.Frame) {
	fd := h.feed(runID, false)
	if fd == nil {
		return
	}
	fd.mu.Lock()
	if final != nil {
		fd.latest = final
	}
	fd.ended = true
	fd.mu.Unlock()
	time.AfterFunc(2*time.Minute, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if cur := h.feeds[runID]; cur == fd {
			fd.mu.RLock()
			n := len(fd.clients)
			fd.mu.RUnlock()
			if n == 0 {
				delete(h.feeds, runID)
			}
		}
	})
}

// Latest returns the latest frame of a run.
func (h *Hub) Latest(runID string) *live.Frame {
	fd := h.feed(runID, false)
	if fd == nil {
		return nil
	}
	fd.mu.RLock()
	defer fd.mu.RUnlock()
	return fd.latest
}

// Viewers returns the number of connected viewers of a run.
func (h *Hub) Viewers(runID string) int {
	fd := h.feed(runID, false)
	if fd == nil {
		return 0
	}
	fd.mu.RLock()
	defer fd.mu.RUnlock()
	return len(fd.clients)
}

func (h *Hub) attach(runID string, c *client) {
	fd := h.feed(runID, true)
	fd.mu.Lock()
	fd.clients[c] = struct{}{}
	n := len(fd.clients)
	fd.mu.Unlock()
	if h.OnViewers != nil {
		h.OnViewers(runID, n)
	}
}

func (h *Hub) detach(runID string, c *client) {
	fd := h.feed(runID, false)
	if fd == nil {
		return
	}
	fd.mu.Lock()
	delete(fd.clients, c)
	n := len(fd.clients)
	fd.mu.Unlock()
	if h.OnViewers != nil {
		h.OnViewers(runID, n)
	}
}

// CloseAll disconnects every viewer (shutdown).
func (h *Hub) CloseAll() {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, fd := range h.feeds {
		fd.mu.RLock()
		for c := range fd.clients {
			c.close("server shutting down")
		}
		fd.mu.RUnlock()
	}
}
