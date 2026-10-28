// Command traffic-mcp is an MCP server for setting up Traffic Studio
// networks after an OpenStreetMap import: reviewing them, fixing roads and
// signals, and matching them to a traffic agency's records. It talks to a
// Traffic Studio service over REST and serves MCP over stdio.
//
// Configuration (flags override the environment):
//
//	TRAFFIC_URL    service URL with its path prefix (default http://127.0.0.1:8094/traffic)
//	TRAFFIC_TOKEN  bearer token: an XACT session token, or "dev" (the default) for a development service
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"traffic-studio/internal/trafficmcp"
)

func main() {
	url := flag.String("url", env("TRAFFIC_URL", "http://127.0.0.1:8094/traffic"), "Traffic Studio service URL including the /traffic prefix")
	token := flag.String("token", env("TRAFFIC_TOKEN", "dev"), "bearer token (XACT session token, or dev for a development service)")
	check := flag.Bool("check", false, "check the connection to the service and exit")
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *version {
		fmt.Println("traffic-mcp", trafficmcp.Version)
		return
	}
	// stdout carries the MCP protocol; logs go to stderr.
	log.SetOutput(os.Stderr)
	log.SetPrefix("traffic-mcp: ")
	client := &trafficmcp.Client{Base: *url, Token: *token}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *check {
		var st map[string]any
		if err := client.Op(ctx, "get_status", nil, &st); err != nil {
			log.Fatalf("cannot reach Traffic Studio at %s: %v", *url, err)
		}
		fmt.Printf("connected to Traffic Studio %v at %s (permissions %v)\n", st["service_version"], *url, st["permissions"])
		return
	}
	if err := trafficmcp.NewServer(client).Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
