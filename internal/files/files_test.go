package files

import (
	"strings"
	"testing"

	"traffic-studio/internal/ids"
)

func TestLayoutAndResolve(t *testing.T) {
	l := Layout{Root: "/data"}
	id := ids.New()
	if got := l.Version("default", "default", id, 1); got != "/data/default/default/networks/"+id+"/versions/1" {
		t.Fatal(got)
	}
	if _, err := l.Resolve("default", "default", id, "../../other/secret"); err == nil {
		t.Fatal("path traversal must be refused")
	}
	if p, err := l.Resolve("default", "default", id, "demand/default/1/routes.rou.xml"); err != nil || !strings.HasSuffix(p, "/routes.rou.xml") {
		t.Fatal(p, err)
	}
}

func TestLayoutRejectsBadTokens(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic for an invalid tenant")
		}
	}()
	Layout{Root: "/data"}.Network("../x", "default", ids.New())
}
