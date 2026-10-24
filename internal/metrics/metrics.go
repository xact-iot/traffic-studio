// Package metrics exposes a small set of Prometheus metrics (NFR-31) in the
// text exposition format, without third-party dependencies.
package metrics

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// Registry holds gauges evaluated at scrape time and counters.
type Registry struct {
	mu       sync.Mutex
	gauges   map[string]gauge
	counters map[string]*counter
}

type gauge struct {
	help string
	fn   func() float64
}

type counter struct {
	help string
	mu   sync.Mutex
	vals map[string]float64 // label string -> value
}

func New() *Registry {
	return &Registry{gauges: map[string]gauge{}, counters: map[string]*counter{}}
}

// Gauge registers a gauge whose value is read at scrape time.
func (r *Registry) Gauge(name, help string, fn func() float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gauges[name] = gauge{help, fn}
}

// Add increments a counter with optional label pairs ("k", "v", ...).
func (r *Registry) Add(name, help string, v float64, labels ...string) {
	r.mu.Lock()
	c := r.counters[name]
	if c == nil {
		c = &counter{help: help, vals: map[string]float64{}}
		r.counters[name] = c
	}
	r.mu.Unlock()
	var parts []string
	for i := 0; i+1 < len(labels); i += 2 {
		parts = append(parts, fmt.Sprintf(`%s=%q`, labels[i], labels[i+1]))
	}
	key := strings.Join(parts, ",")
	c.mu.Lock()
	c.vals[key] += v
	c.mu.Unlock()
}

func (r *Registry) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	r.mu.Lock()
	names := make([]string, 0, len(r.gauges))
	for n := range r.gauges {
		names = append(names, n)
	}
	sort.Strings(names)
	gauges := make([]gauge, len(names))
	for i, n := range names {
		gauges[i] = r.gauges[n]
	}
	cnames := make([]string, 0, len(r.counters))
	for n := range r.counters {
		cnames = append(cnames, n)
	}
	sort.Strings(cnames)
	counters := make([]*counter, len(cnames))
	for i, n := range cnames {
		counters[i] = r.counters[n]
	}
	r.mu.Unlock()
	for i, n := range names {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n%s %g\n", n, gauges[i].help, n, n, gauges[i].fn())
	}
	for i, n := range cnames {
		c := counters[i]
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", n, c.help, n)
		c.mu.Lock()
		keys := make([]string, 0, len(c.vals))
		for k := range c.vals {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k == "" {
				fmt.Fprintf(w, "%s %g\n", n, c.vals[k])
			} else {
				fmt.Fprintf(w, "%s{%s} %g\n", n, k, c.vals[k])
			}
		}
		c.mu.Unlock()
	}
}
