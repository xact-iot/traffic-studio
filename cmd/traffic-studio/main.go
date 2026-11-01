// Command traffic-studio is the Traffic Simulation Studio service for XACT.
// See docs/feature-specification.md and docs/installation-guide.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	"traffic-studio/internal/control"
	"traffic-studio/internal/devnats"

	nats "github.com/nats-io/nats.go"

	"traffic-studio/internal/api"
	"traffic-studio/internal/config"
	"traffic-studio/internal/files"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/metrics"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/session"
	"traffic-studio/internal/store"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/sumotools"
	"traffic-studio/internal/xact"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "0.1.0-dev"

func main() {
	if path := os.Getenv("TRAFFIC_ENV_FILE"); path != "" {
		if err := loadEnvFile(path); err != nil {
			fmt.Fprintln(os.Stderr, "traffic-studio: TRAFFIC_ENV_FILE:", err)
			os.Exit(1)
		}
	}
	if len(os.Args) > 1 {
		commands := map[string]func([]string) error{"backup": runBackup, "restore": runRestore, "setup": runSetup}
		if cmd, ok := commands[os.Args[1]]; ok {
			if err := cmd(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "traffic-studio %s: %v\n", os.Args[1], err)
				os.Exit(1)
			}
			return
		}
	}
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("traffic-studio", version)
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "traffic-studio:", err)
		os.Exit(1)
	}
}

func newLogger(cfg config.Config) *slog.Logger {
	level := slog.LevelInfo
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, opts))
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("configuration:\n%w", err)
	}
	log := newLogger(cfg)
	log.Info("starting", "version", version, "environment", cfg.Environment, "listen", cfg.ListenAddr, "tenant", cfg.Tenant, "scope", cfg.Scope)
	if cfg.DevMode {
		log.Warn("DEVELOPMENT MODE: the /traffic/dev request bridge bypasses XACT authorization; never use this in production")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	checks := map[string]string{}
	tools, toolErr := sumotools.Locate(cfg.SUMOBinDir)
	if toolErr == nil {
		toolErr = tools.CheckVersions(ctx, config.PinnedSUMOVersion)
	}
	if toolErr != nil {
		log.Error("SUMO check failed; the service will report not ready", "err", toolErr)
		checks["sumo"] = toolErr.Error()
	} else {
		log.Info("SUMO found", "version", tools.Version(), "bin", filepath.Dir(tools.Path("sumo")))
		checks["sumo"] = "ok " + tools.Version()
	}

	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return err
	}
	dataDir, _ := filepath.Abs(cfg.DataDir)
	layout := files.Layout{Root: dataDir}

	hub := stream.NewHub()
	tickets := stream.NewTickets()
	reg := metrics.New()

	sessions := session.NewManager(st, layout, tools, hub, log)
	sessions.MaxSessions, sessions.StreamHz, sessions.IdlePause, sessions.IdleStop, sessions.Version = cfg.MaxSessions, cfg.StreamHz, cfg.IdlePause, cfg.IdleStop, version
	if err := sessions.StartBatches(context.Background(), cfg.BatchWorkers); err != nil {
		return fmt.Errorf("batch runner: %w", err)
	}
	if err := sessions.RecoverOrphans(ctx); err != nil {
		return fmt.Errorf("recover runs: %w", err)
	}
	if n, err := st.InterruptJobs(ctx); err != nil {
		return err
	} else if n > 0 {
		log.Info("marked interrupted import jobs as failed", "count", n)
	}
	imp := importer.New(st, layout, tools, osm.Downloader{Endpoints: cfg.OverpassURLs}, log)

	// XACT connection. In development mode without credentials the service
	// runs without XACT (the dev bridge stands in for requests).
	var (
		nc        *nats.Conn
		publisher *xact.Publisher
		listener  *xact.Listener
	)
	auth := xact.NewAuthorizer(cfg.XACTAPIURL)
	svc := api.New(&api.Service{Cfg: cfg, Store: st, Layout: layout, Tools: tools, Importer: imp, Sessions: sessions, Tickets: tickets, Log: log, Version: version})
	if cfg.NATSPassword != "" || cfg.NATSCredsFile != "" {
		nc, err = xact.Connect(cfg, log, func() {
			if publisher != nil {
				publisher.Forget() // resend full device state after XACT restarts
			}
		})
		if err != nil {
			return fmt.Errorf("NATS: %w", err)
		}
		publisher = &xact.Publisher{NC: nc, Tenant: cfg.Tenant, Zone: cfg.Zone, NotificationID: cfg.EventNotificationID}
		imp.Events = publisher
		sessions.Publisher = publisher
		svc.Publisher = publisher
		listener = &xact.Listener{NC: nc, Cfg: cfg, Auth: auth, Handle: svc.HandleNATS, Ops: svc.Operations(), Log: log}
		if err := listener.Start(); err != nil {
			return fmt.Errorf("subscribe to operations: %w", err)
		}
		log.Info("listening for XACT requests", "subjects", cfg.SubjectPrefix()+".request.*", "operations", len(svc.Operations()))
		adapters := &control.Registry{NC: nc, Tenant: cfg.Tenant, Scope: cfg.Scope, Log: log,
			Lookup: func(ctx context.Context, tenant, id string) (*model.Adapter, string, error) {
				return st.GetAdapter(ctx, tenant, id)
			}}
		if err := adapters.Start(); err != nil {
			return fmt.Errorf("subscribe to adapter ingest: %w", err)
		}
		defer adapters.Stop()
		sessions.Adapters, svc.Adapters = adapters, adapters
	} else if cfg.DevNATS != "" {
		// Development: an embedded NATS server for CAP adapters only; the
		// dev bridge still stands in for XACT requests.
		ns, dnc, err := devnats.Start(cfg.DevNATS, cfg.Tenant, cfg.Scope)
		if err != nil {
			return err
		}
		defer ns.Shutdown()
		nc = dnc
		adapters := &control.Registry{NC: nc, Tenant: cfg.Tenant, Scope: cfg.Scope, Log: log,
			Lookup: func(ctx context.Context, tenant, id string) (*model.Adapter, string, error) {
				return st.GetAdapter(ctx, tenant, id)
			}}
		if err := adapters.Start(); err != nil {
			return fmt.Errorf("subscribe to adapter ingest: %w", err)
		}
		defer adapters.Stop()
		sessions.Adapters, svc.Adapters = adapters, adapters
		log.Warn("development NATS for CAP adapters (no XACT)", "url", "nats://"+cfg.DevNATS, "user", devnats.AdapterUser, "password", devnats.AdapterPassword)
	} else {
		log.Warn("no NATS credentials: running without XACT (development only)")
	}

	svc.Ready = func() (bool, map[string]string) {
		out := map[string]string{}
		ok := true
		for k, v := range checks {
			out[k] = v
		}
		if toolErr != nil {
			ok = false
		}
		pctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := st.Ping(pctx); err != nil {
			out["database"], ok = err.Error(), false
		} else {
			out["database"] = "ok"
		}
		switch {
		case nc == nil && cfg.DevMode:
			out["nats"] = "not configured (development)"
		case nc == nil:
			out["nats"], ok = "not configured", false
		case nc.IsConnected():
			out["nats"] = "ok"
		default:
			out["nats"], ok = "disconnected", false
		}
		return ok, out
	}

	reg.Gauge("traffic_sessions_running", "Running interactive simulations", func() float64 { return float64(sessions.Count()) })
	reg.Gauge("traffic_up", "Service is running", func() float64 { return 1 })
	reg.Gauge("traffic_nats_connected", "1 when connected to XACT NATS", func() float64 {
		if nc != nil && nc.IsConnected() {
			return 1
		}
		return 0
	})

	wsServer := &stream.Server{Hub: hub, Tickets: tickets, AllowedOrigins: cfg.AllowedOrigins, DefaultHz: cfg.StreamHz, Log: log,
		DevAllowAnyLocalOrigin: cfg.DevMode,
		Recheck: func(ctx context.Context, c stream.Claims) error {
			if cfg.DevMode && c.Token == "dev" {
				return nil
			}
			s, err := auth.Session(ctx, c.Token)
			if err != nil {
				return err
			}
			if !s.Permissions[api.PermView] && !s.Permissions[api.PermOperate] && !s.Permissions[api.PermEngineer] && !s.Permissions[api.PermAdmin] {
				return errors.New("permission revoked")
			}
			return nil
		}}
	devDir, _ := os.Getwd()
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           svc.Handler(api.HTTPDeps{Auth: auth, WS: wsServer, Metrics: reg, DevDir: devDir}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	httpErr := make(chan error, 1)
	go func() {
		log.Info("HTTP listening", "addr", cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			httpErr <- err
		}
	}()

	// Background: system health device (XI-11) and retention (RES-08).
	bg, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()
	if publisher != nil {
		go systemHealth(bg, publisher, sessions, tools, toolErr, log)
	}
	go retention(bg, st, sessions, cfg, log)

	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case err := <-httpErr:
		log.Error("HTTP server failed", "err", err)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if listener != nil {
		listener.Drain(shutdownCtx)
	}
	srv.Shutdown(shutdownCtx)
	imp.CancelAll()
	sessions.Shutdown(shutdownCtx)
	hub.CloseAll()
	imp.Wait()
	bgCancel()
	if nc != nil {
		nc.Drain()
	}
	log.Info("stopped")
	return nil
}

func systemHealth(ctx context.Context, p *xact.Publisher, sessions *session.Manager, tools *sumotools.Tools, toolErr error, log *slog.Logger) {
	publish := func() {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		lastErr := ""
		if toolErr != nil {
			lastErr = toolErr.Error()
		}
		err := p.PublishDevice(c, "TRAFFIC", "SYSTEM", map[string]map[string]any{
			"status": {"service_version": version, "sumo_version": tools.Version(), "sessions_running": sessions.Count(),
				"healthy": toolErr == nil, "last_error": lastErr, "heartbeat_unix": time.Now().Unix()},
		})
		if err != nil {
			log.Debug("system health publish failed", "err", err)
		}
	}
	publish()
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			publish()
		}
	}
}

// retention removes unpinned runs past the retention period and old
// idempotency records, once at startup and then daily (RES-08).
func retention(ctx context.Context, st *store.Store, sessions *session.Manager, cfg config.Config, log *slog.Logger) {
	prune := func() {
		cutoff := time.Now().AddDate(0, 0, -cfg.RunRetentionDays)
		runs, err := st.ExpiredRuns(ctx, cutoff)
		if err != nil {
			log.Warn("retention query failed", "err", err)
			return
		}
		for i := range runs {
			r := &runs[i]
			if model.RunActive(r.State) {
				continue
			}
			if err := st.DeleteRun(ctx, r.Tenant, r.Scope, r.ID); err == nil {
				sessions.DeleteRunFiles(r)
			}
		}
		if len(runs) > 0 {
			log.Info("retention removed runs", "count", len(runs), "older_than_days", cfg.RunRetentionDays)
		}
		st.PruneMutationResults(ctx, time.Now().AddDate(0, 0, -7))
	}
	prune()
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			prune()
		}
	}
}
