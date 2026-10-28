// Package devnats runs an embedded NATS server in development mode, so that
// Control Adapter Protocol (CAP) adapters can connect without XACT. In
// production, adapters use XACT's NATS with an account from the manifest
// (docs/cap/README.md).
//
// Every adapter logs in with the one development account AdapterUser /
// AdapterPassword, whatever its adapter ID; the adapter key still decides
// which registered adapter it is.
package devnats

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

const (
	AdapterUser     = "app:traffic_cap_dev"
	AdapterPassword = "dev"
)

// Start runs the server on addr (host:port) for the given tenant and scope,
// and returns the service's connection to it.
func Start(addr, tenant, scope string) (*server.Server, *nats.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, nil, fmt.Errorf("TRAFFIC_DEV_NATS: %w", err)
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		return nil, nil, fmt.Errorf("TRAFFIC_DEV_NATS port: %w", err)
	}
	if p == 0 {
		p = server.RANDOM_PORT
	}
	b := make([]byte, 16)
	rand.Read(b)
	svcPassword := hex.EncodeToString(b)
	prefix := "xact.app.v1." + tenant + ".traffic." + scope
	resp := &server.ResponsePermission{MaxMsgs: 1, Expires: 30 * time.Second}
	opts := &server.Options{Host: host, Port: p, NoLog: true, NoSigs: true,
		Users: []*server.User{
			{Username: "app:traffic", Password: svcPassword, Permissions: &server.Permissions{
				Publish:   &server.SubjectPermission{Allow: []string{prefix + ".request.*"}},
				Subscribe: &server.SubjectPermission{Allow: []string{prefix + ".ingest.*", "_INBOX.app_traffic.>"}},
				Response:  resp,
			}},
			{Username: AdapterUser, Password: AdapterPassword, Permissions: &server.Permissions{
				Publish:   &server.SubjectPermission{Allow: []string{prefix + ".ingest.*"}},
				Subscribe: &server.SubjectPermission{Allow: []string{prefix + ".request.*", "_INBOX.app_traffic_cap_dev.>"}}, // NATS wildcards match whole tokens, so not ctl_*
				Response:  resp,
			}},
		}}
	s, err := server.NewServer(opts)
	if err != nil {
		return nil, nil, err
	}
	go s.Start()
	if !s.ReadyForConnections(5 * time.Second) {
		s.Shutdown()
		return nil, nil, fmt.Errorf("development NATS on %s did not start", addr)
	}
	nc, err := nats.Connect(s.ClientURL(), nats.UserInfo("app:traffic", svcPassword), nats.CustomInboxPrefix("_INBOX.app_traffic"), nats.Name("traffic-studio"))
	if err != nil {
		s.Shutdown()
		return nil, nil, err
	}
	return s, nc, nil
}
