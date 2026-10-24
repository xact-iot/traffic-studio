package metrics

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExposition(t *testing.T) {
	r := New()
	r.Gauge("traffic_up", "up", func() float64 { return 1 })
	r.Add("traffic_imports_total", "imports", 2, "result", "ok")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, nil)
	body := w.Body.String()
	for _, want := range []string{"# TYPE traffic_up gauge", "traffic_up 1", `traffic_imports_total{result="ok"} 2`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
}
