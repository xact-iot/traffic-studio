// Command cap-example runs the example vehicle-actuated adapter.
//
//	CAP_ADAPTER_ID=example CAP_ADAPTER_KEY=... NATS_URL=nats://127.0.0.1:4222 \
//	NATS_USER=app:traffic_cap_example NATS_PASSWORD=... cap-example
//
// With -replay FILE it instead replays a recorded run (cap-*.jsonl.gz from a
// run's outputs) and reports how its commands compare.
package main

import (
	"compress/gzip"
	"context"
	"flag"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/nats-io/nats.go"

	"traffic-studio/sdk/go/cap"
	"traffic-studio/sdk/go/cap/example"
)

func main() {
	replay := flag.String("replay", "", "replay a recorded cap-*.jsonl(.gz) file instead of connecting")
	flag.Parse()
	if *replay != "" {
		f, err := os.Open(*replay)
		if err != nil {
			log.Fatal(err)
		}
		var r io.Reader = f
		if strings.HasSuffix(*replay, ".gz") {
			if r, err = gzip.NewReader(f); err != nil {
				log.Fatal(err)
			}
		}
		res, err := cap.Replay(r, example.New, nil)
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("replayed %d ticks: %d commands, %d ticks differ from the recording", res.Ticks, res.Commands, res.Different)
		return
	}
	url := env("NATS_URL", "nats://127.0.0.1:4222")
	nc, err := nats.Connect(url, nats.UserInfo(os.Getenv("NATS_USER"), os.Getenv("NATS_PASSWORD")),
		nats.Name("cap-example"), nats.MaxReconnects(-1))
	if err != nil {
		log.Fatal(err)
	}
	defer nc.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := &cap.Client{Conn: nc, Tenant: env("XACT_TENANT", "default"), Scope: env("XACT_SCOPE", "default"),
		AdapterID: env("CAP_ADAPTER_ID", "example"), Key: os.Getenv("CAP_ADAPTER_KEY"),
		Name: "Example vehicle-actuated", Version: "1.0.0", Logf: log.Printf}
	if err := c.Run(ctx, example.New); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
