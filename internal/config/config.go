// Package config loads and validates the service configuration from the
// environment. Every setting is listed in docs/feature-specification.md §7.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// PinnedSUMOVersion is the SUMO version this release is tested with (NFR-71).
const PinnedSUMOVersion = "1.28"

// ApplicationID and Resource match plugins/applications/traffic.json.
const (
	ApplicationID = "traffic"
	Resource      = "traffic-studio"
	PathPrefix    = "/traffic"
)

var token = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// ValidToken reports whether s is a valid XACT/NATS subject token.
func ValidToken(s string) bool { return token.MatchString(s) }

type Config struct {
	Environment string // production or development
	// Installation names this installation in promotion packages (PRM-03).
	Installation string
	DevMode      bool // development-only HTTP request bridge and harness

	NATSURL       string
	NATSUser      string
	NATSPassword  string
	NATSCredsFile string

	Tenant     string
	Scope      string
	Zone       string
	XACTAPIURL string

	ListenAddr  string
	DatabaseURL string
	DataDir     string
	SUMOBinDir  string

	MaxSessions      int
	BatchWorkers     int
	MaxImportKM2     float64
	MaxUploadBytes   int64
	OverpassURLs     []string
	RunRetentionDays int
	TenantQuotaBytes int64
	TomTomAPIKey     string
	// EventNotificationID is the XACT notification profile for events.
	EventNotificationID int

	AllowedOrigins []string
	PublicWSURL    string
	StreamHz       int

	IdlePause time.Duration
	IdleStop  time.Duration

	LogFormat string
	LogLevel  string

	// DevLeafletDir optionally serves a local Leaflet build to the dev harness.
	DevLeafletDir string
	// DevNATS (host:port) runs an embedded NATS server so CAP adapters can
	// connect without XACT (development only).
	DevNATS string
}

// Load reads the configuration from the process environment.
func Load() (Config, error) { return load(os.Getenv) }

func load(get func(string) string) (Config, error) {
	str := func(key, def string) string {
		if v := strings.TrimSpace(get(key)); v != "" {
			return v
		}
		return def
	}
	var errs []error
	integer := func(key string, def, min, max int) int {
		raw := str(key, "")
		if raw == "" {
			return def
		}
		v, err := strconv.Atoi(raw)
		if err != nil || v < min || v > max {
			errs = append(errs, fmt.Errorf("%s must be an integer from %d to %d", key, min, max))
			return def
		}
		return v
	}
	float := func(key string, def, min, max float64) float64 {
		raw := str(key, "")
		if raw == "" {
			return def
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v < min || v > max {
			errs = append(errs, fmt.Errorf("%s must be a number from %g to %g", key, min, max))
			return def
		}
		return v
	}
	duration := func(key string, def time.Duration) time.Duration {
		raw := str(key, "")
		if raw == "" {
			return def
		}
		v, err := time.ParseDuration(raw)
		if err != nil || v <= 0 {
			errs = append(errs, fmt.Errorf("%s must be a positive duration such as 10m", key))
			return def
		}
		return v
	}

	workers := runtime.NumCPU() - 2
	if workers < 1 {
		workers = 1
	}
	c := Config{
		Environment:         strings.ToLower(str("TRAFFIC_ENVIRONMENT", "production")),
		Installation:        str("TRAFFIC_INSTALLATION", hostname()),
		NATSURL:             str("NATS_URL", "nats://127.0.0.1:4222"),
		NATSUser:            str("NATS_USER", "app:traffic"),
		NATSPassword:        get("NATS_PASSWORD"),
		NATSCredsFile:       str("NATS_CREDS_FILE", ""),
		Tenant:              str("XACT_TENANT", "default"),
		Scope:               str("XACT_SCOPE", "default"),
		Zone:                str("XACT_ZONE", ""),
		XACTAPIURL:          strings.TrimRight(str("XACT_API_URL", "http://127.0.0.1:8080/xact"), "/"),
		ListenAddr:          str("TRAFFIC_LISTEN_ADDR", "127.0.0.1:8093"),
		DatabaseURL:         str("TRAFFIC_DATABASE_URL", "sqlite:./data/traffic.db"),
		DataDir:             str("TRAFFIC_DATA_DIR", "./data"),
		MaxSessions:         integer("TRAFFIC_MAX_SESSIONS", 2, 1, 64),
		BatchWorkers:        integer("TRAFFIC_BATCH_WORKERS", workers, 1, 256),
		MaxImportKM2:        float("TRAFFIC_MAX_IMPORT_KM2", 25, 0.01, 10000),
		MaxUploadBytes:      int64(integer("TRAFFIC_MAX_UPLOAD_MB", 200, 1, 10240)) << 20,
		RunRetentionDays:    integer("TRAFFIC_RUN_RETENTION_DAYS", 90, 1, 36500),
		TenantQuotaBytes:    int64(integer("TRAFFIC_TENANT_QUOTA_GB", 50, 1, 1<<20)) << 30,
		TomTomAPIKey:        get("TRAFFIC_TOMTOM_API_KEY"),
		EventNotificationID: integer("TRAFFIC_EVENT_NOTIFICATION_ID", 0, 0, 1<<30),
		PublicWSURL:         str("TRAFFIC_PUBLIC_WS_URL", ""),
		StreamHz:            integer("TRAFFIC_STREAM_HZ", 4, 1, 10),
		IdlePause:           duration("TRAFFIC_IDLE_PAUSE", 10*time.Minute),
		IdleStop:            duration("TRAFFIC_IDLE_STOP", 2*time.Hour),
		LogFormat:           strings.ToLower(str("TRAFFIC_LOG_FORMAT", "text")),
		LogLevel:            strings.ToLower(str("TRAFFIC_LOG_LEVEL", "info")),
		DevLeafletDir:       str("TRAFFIC_DEV_LEAFLET_DIR", ""),
		DevNATS:             str("TRAFFIC_DEV_NATS", ""),
	}
	for _, u := range strings.Split(str("TRAFFIC_OVERPASS_URL", "https://overpass-api.de/api/interpreter,https://overpass.kumi.systems/api/interpreter"), ",") {
		if u = strings.TrimSpace(u); u != "" {
			c.OverpassURLs = append(c.OverpassURLs, u)
		}
	}
	c.SUMOBinDir = str("TRAFFIC_SUMO_BIN", "")
	if c.SUMOBinDir == "" && get("SUMO_HOME") != "" {
		if dir := filepath.Join(get("SUMO_HOME"), "bin"); dirHas(dir, "sumo") {
			c.SUMOBinDir = dir
		}
	}
	for _, o := range strings.Split(str("TRAFFIC_ALLOWED_ORIGINS", ""), ",") {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" {
			c.AllowedOrigins = append(c.AllowedOrigins, o)
		}
	}
	if len(c.AllowedOrigins) == 0 {
		if u, err := url.Parse(c.XACTAPIURL); err == nil && u.Scheme != "" && u.Host != "" {
			c.AllowedOrigins = append(c.AllowedOrigins, u.Scheme+"://"+u.Host)
			// A local XACT is opened as localhost or 127.0.0.1; accept both.
			port := ""
			if u.Port() != "" {
				port = ":" + u.Port()
			}
			switch u.Hostname() {
			case "127.0.0.1":
				c.AllowedOrigins = append(c.AllowedOrigins, u.Scheme+"://localhost"+port)
			case "localhost":
				c.AllowedOrigins = append(c.AllowedOrigins, u.Scheme+"://127.0.0.1"+port)
			}
		}
	}

	switch c.Environment {
	case "production", "development":
	default:
		errs = append(errs, errors.New("TRAFFIC_ENVIRONMENT must be production or development"))
	}
	if strings.EqualFold(get("TRAFFIC_DEV_MODE"), "true") {
		// The development request bridge bypasses XACT authorization, so it is
		// refused unless explicitly in development and bound to loopback only.
		if c.Environment != "development" {
			errs = append(errs, errors.New("TRAFFIC_DEV_MODE requires TRAFFIC_ENVIRONMENT=development"))
		} else if !IsLoopbackAddr(c.ListenAddr) {
			errs = append(errs, errors.New("TRAFFIC_DEV_MODE requires TRAFFIC_LISTEN_ADDR on a loopback address"))
		} else {
			c.DevMode = true
		}
	}
	for name, v := range map[string]string{"XACT_TENANT": c.Tenant, "XACT_SCOPE": c.Scope} {
		if !ValidToken(v) {
			errs = append(errs, fmt.Errorf("%s contains invalid characters", name))
		}
	}
	if c.Zone != "" && !ValidToken(c.Zone) {
		errs = append(errs, errors.New("XACT_ZONE contains invalid characters"))
	}
	if !strings.HasPrefix(c.NATSUser, "app:") {
		errs = append(errs, errors.New("NATS_USER must be a scoped application account such as app:traffic"))
	}
	if c.DevNATS != "" && !c.DevMode {
		errs = append(errs, errors.New("TRAFFIC_DEV_NATS is for development mode only"))
	}
	if !c.DevMode && c.NATSPassword == "" && c.NATSCredsFile == "" {
		errs = append(errs, errors.New("NATS_PASSWORD or NATS_CREDS_FILE is required"))
	}
	if u, err := url.Parse(c.XACTAPIURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs = append(errs, errors.New("XACT_API_URL must be an http(s) URL"))
	}
	if _, _, err := net.SplitHostPort(c.ListenAddr); err != nil {
		errs = append(errs, errors.New("TRAFFIC_LISTEN_ADDR must be host:port"))
	}
	if !strings.HasPrefix(c.DatabaseURL, "sqlite:") && !strings.HasPrefix(c.DatabaseURL, "postgres://") && !strings.HasPrefix(c.DatabaseURL, "postgresql://") {
		errs = append(errs, errors.New("TRAFFIC_DATABASE_URL must start with sqlite: or postgres://"))
	}
	for _, u := range c.OverpassURLs {
		if p, err := url.Parse(u); err != nil || p.Scheme != "https" {
			errs = append(errs, fmt.Errorf("TRAFFIC_OVERPASS_URL entry %q must be an https URL", u))
		}
	}
	if c.PublicWSURL != "" {
		p, err := url.Parse(c.PublicWSURL)
		if err != nil || !(strings.HasPrefix(c.PublicWSURL, "/") || p.Scheme == "ws" || p.Scheme == "wss") {
			errs = append(errs, errors.New("TRAFFIC_PUBLIC_WS_URL must be a path or a ws(s) URL"))
		} else if c.Environment == "production" && p.Scheme == "ws" {
			errs = append(errs, errors.New("TRAFFIC_PUBLIC_WS_URL must use wss in production"))
		}
	}
	switch c.LogFormat {
	case "text", "json":
	default:
		errs = append(errs, errors.New("TRAFFIC_LOG_FORMAT must be text or json"))
	}
	return c, errors.Join(errs...)
}

// IsLoopbackAddr reports whether a host:port listens on loopback only.
func IsLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func dirHas(dir, name string) bool {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	st, err := os.Stat(filepath.Join(dir, name))
	return err == nil && !st.IsDir()
}

// SubjectPrefix is the application request namespace for this tenant/scope.
func (c Config) SubjectPrefix() string {
	return "xact.app.v1." + c.Tenant + "." + ApplicationID + "." + c.Scope
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "traffic-studio"
	}
	return h
}
