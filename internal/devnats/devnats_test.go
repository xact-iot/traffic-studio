package devnats

import (
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

// TestAdapterCanServeControlRequests: with the development account, an
// adapter with any ID can answer the service's control requests and send
// to its ingest subject (NATS wildcards match whole tokens only, so a
// pattern such as request.ctl_* would match nothing).
func TestAdapterCanServeControlRequests(t *testing.T) {
	s, svc, err := Start("127.0.0.1:0", "default", "default")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown()
	defer svc.Close()
	ad, err := nats.Connect(s.ClientURL(), nats.UserInfo(AdapterUser, AdapterPassword), nats.CustomInboxPrefix("_INBOX.app_traffic_cap_dev"))
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()
	p := "xact.app.v1.default.traffic.default"
	if _, err := ad.Subscribe(p+".request.ctl_my_adapter", func(m *nats.Msg) { m.Respond([]byte("ready")) }); err != nil {
		t.Fatal(err)
	}
	ad.Flush()
	if m, err := svc.Request(p+".request.ctl_my_adapter", []byte("describe"), 2*time.Second); err != nil || string(m.Data) != "ready" {
		t.Fatalf("control request: %v", err)
	}
	if _, err := svc.Subscribe(p+".ingest.*", func(m *nats.Msg) { m.Respond([]byte("welcome")) }); err != nil {
		t.Fatal(err)
	}
	svc.Flush()
	if m, err := ad.Request(p+".ingest.my_adapter", []byte("hello"), 2*time.Second); err != nil || string(m.Data) != "welcome" {
		t.Fatalf("hello: %v", err)
	}
}
