package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"traffic-studio/internal/config"
	"traffic-studio/internal/sumotools"
)

// The setup command installs a release into an XACT installation: it is
// what install.sh and install.bat run after the release archive has been
// unpacked into the XACT directory (see docs/installation-guide.md). It is
// safe to run again, and is run again after every upgrade.
//
// A plain unpack is not enough because the service and XACT share a NATS
// password, the manifest's subjects depend on the tenant, scope and zone,
// and an installed manifest may hold accounts the operator added for control
// adapters, which an upgrade must keep.

// manifest mirrors XACT's application manifest. XACT rejects unknown
// fields, so only these are written.
type manifest struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Widgets    []string        `json:"widgets"`
	Resource   json.RawMessage `json:"resource"`
	Operations []string        `json:"operations"`
	Services   []natsService   `json:"services,omitempty"`
	HTTP       *manifestHTTP   `json:"http,omitempty"`
}

type natsService struct {
	Username    string   `json:"username"`
	PasswordEnv string   `json:"password_env"`
	Publish     []string `json:"publish"`
	Subscribe   []string `json:"subscribe"`
}

type manifestHTTP struct {
	Prefix         string   `json:"prefix"`
	Upstream       string   `json:"upstream,omitempty"`
	MaxBodyMB      int      `json:"max_body_mb,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
	WebSocketPaths []string `json:"websocket_paths,omitempty"`
}

const (
	natsPasswordEnv = "TRAFFIC_NATS_PASSWORD"
	exampleSecret   = "change-me"
)

type setup struct {
	svcDir, xactDir string
	out             io.Writer
	now             time.Time
	restartXACT     bool
	warnings        []string
}

func runSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	svcDir := fs.String("dir", "", "Traffic Studio directory (default: the directory of this program)")
	xactDir := fs.String("xact", "", "XACT installation directory (default: the parent of -dir)")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: traffic-studio setup [-dir DIR] [-xact DIR]")
		fmt.Fprintln(fs.Output(), "Installs or upgrades Traffic Studio in an XACT installation. Safe to run again.")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() > 0 {
		fs.Usage()
		os.Exit(2)
	}
	if *svcDir == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if exe, err = filepath.EvalSymlinks(exe); err != nil {
			return err
		}
		*svcDir = filepath.Dir(exe)
	}
	s := &setup{out: os.Stdout, now: time.Now()}
	var err error
	if s.svcDir, err = filepath.Abs(*svcDir); err != nil {
		return err
	}
	if *xactDir == "" {
		*xactDir = filepath.Dir(s.svcDir)
	}
	if s.xactDir, err = filepath.Abs(*xactDir); err != nil {
		return err
	}
	return s.run(context.Background())
}

func (s *setup) logf(format string, a ...any) { fmt.Fprintf(s.out, format+"\n", a...) }

func (s *setup) warnf(format string, a ...any) {
	s.warnings = append(s.warnings, fmt.Sprintf(format, a...))
}

func (s *setup) run(ctx context.Context) error {
	s.logf("Traffic Studio %s setup", version)
	s.logf("  Traffic Studio: %s", s.svcDir)
	s.logf("  XACT:           %s", s.xactDir)

	xactEnvPath := filepath.Join(s.xactDir, ".env")
	if _, err := os.Stat(xactEnvPath); err != nil {
		return fmt.Errorf("XACT's .env was not found in %s. Unpack the release in the XACT installation directory, "+
			"start XACT once so that it creates .env, or pass -xact DIR", s.xactDir)
	}
	xactEnv, err := readEnvFile(xactEnvPath)
	if err != nil {
		return err
	}
	pluginDir := xactEnv["PLUGIN_DIR"]
	if pluginDir == "" {
		pluginDir = "plugins"
	}
	if !filepath.IsAbs(pluginDir) {
		pluginDir = filepath.Join(s.xactDir, pluginDir)
	}

	s.logf("\n1. Service settings (%s)", filepath.Join(s.svcDir, ".env"))
	if err := s.serviceEnv(xactEnv); err != nil {
		return err
	}

	s.logf("\n2. Shared NATS password")
	if err := s.sharedPassword(xactEnvPath, xactEnv); err != nil {
		return err
	}

	// The remaining steps read the service's settings as the service will.
	if err := loadEnvFile(filepath.Join(s.svcDir, ".env")); err != nil {
		return err
	}
	cfg, cfgErr := config.Load()
	if cfgErr != nil {
		return fmt.Errorf("the settings in %s are not valid:\n%w", filepath.Join(s.svcDir, ".env"), cfgErr)
	}

	s.logf("\n3. Widgets and map layer (%s)", pluginDir)
	if err := s.plugins(pluginDir); err != nil {
		return err
	}

	s.logf("\n4. Application manifest")
	if err := s.manifest(pluginDir, cfg); err != nil {
		return err
	}

	s.logf("\n5. SUMO")
	tools, err := sumotools.Locate(cfg.SUMOBinDir)
	if err == nil {
		err = tools.CheckVersions(ctx, config.PinnedSUMOVersion)
	}
	if err != nil {
		s.warnf("SUMO: %v. Install SUMO %s before starting Traffic Studio.", err, config.PinnedSUMOVersion)
		s.logf("   not ready: %v", err)
	} else {
		s.logf("   ok: SUMO %s in %s", tools.Version(), filepath.Dir(tools.Path("sumo")))
	}

	if runtime.GOOS == "linux" {
		s.logf("\n6. systemd unit")
		if err := s.systemdUnit(); err != nil {
			return err
		}
	}

	s.summary(cfg)
	return nil
}

// serviceEnv creates the service's .env from .env.example when it does not
// exist, pointed at this XACT installation's NATS and API ports.
func (s *setup) serviceEnv(xactEnv map[string]string) error {
	path := filepath.Join(s.svcDir, ".env")
	if _, err := os.Stat(path); err == nil {
		s.logf("   kept the existing file")
		return nil
	}
	tmpl, err := os.ReadFile(filepath.Join(s.svcDir, ".env.example"))
	if err != nil {
		return fmt.Errorf("cannot create .env: %w", err)
	}
	content := string(tmpl)
	natsHost := loopbackFor(valueOr(xactEnv["NATS_HOST"], "127.0.0.1"))
	content = setEnvValue(content, "NATS_URL", "nats://"+net.JoinHostPort(natsHost, valueOr(xactEnv["NATS_PORT"], "4222")))
	scheme := "http"
	if xactEnv["ENABLE_HTTPS"] == "yes" {
		scheme = "https"
		s.warnf("XACT uses HTTPS. The service checks sessions at XACT_API_URL in %s, so XACT's certificate must be trusted on this machine; "+
			"set TRAFFIC_ALLOWED_ORIGINS to the https origin users open XACT on.", path)
	}
	apiHost := loopbackFor(valueOr(xactEnv["API_HOST"], "127.0.0.1"))
	content = setEnvValue(content, "XACT_API_URL", scheme+"://"+net.JoinHostPort(apiHost, valueOr(xactEnv["API_PORT"], "8080"))+"/xact")
	if err := writeFileAtomic(path, []byte(content), 0o600); err != nil {
		return err
	}
	s.logf("   created from .env.example")
	return nil
}

// sharedPassword makes the service's NATS_PASSWORD and XACT's
// TRAFFIC_NATS_PASSWORD equal. An existing XACT value wins, so a
// reinstalled service joins the running XACT; otherwise a new random secret
// is written to both files.
func (s *setup) sharedPassword(xactEnvPath string, xactEnv map[string]string) error {
	svcPath := filepath.Join(s.svcDir, ".env")
	svcEnv, err := readEnvFile(svcPath)
	if err != nil {
		return err
	}
	if svcEnv["NATS_CREDS_FILE"] != "" {
		s.logf("   skipped: the service uses NATS_CREDS_FILE")
		return nil
	}
	xpw, spw := xactEnv[natsPasswordEnv], svcEnv["NATS_PASSWORD"]
	if spw == exampleSecret {
		spw = ""
	}
	switch {
	case xpw != "" && xpw == spw:
		s.logf("   ok: the service and XACT use the same password")
		return nil
	case xpw != "":
		if err := s.editEnv(svcPath, "NATS_PASSWORD", xpw, 0o600); err != nil {
			return err
		}
		s.logf("   set NATS_PASSWORD in the service's .env to XACT's %s", natsPasswordEnv)
		return nil
	}
	if spw == "" {
		spw = randomSecret()
		if err := s.editEnv(svcPath, "NATS_PASSWORD", spw, 0o600); err != nil {
			return err
		}
		s.logf("   generated a new password for the service's .env")
	}
	if err := s.backup(xactEnvPath); err != nil {
		return err
	}
	if err := s.editEnv(xactEnvPath, natsPasswordEnv, spw, 0); err != nil {
		return err
	}
	s.logf("   added %s to XACT's .env", natsPasswordEnv)
	s.restartXACT = true
	return nil
}

// editEnv sets one value in a .env file. A mode of 0 keeps the file's mode.
func (s *setup) editEnv(path, key, value string, mode os.FileMode) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if mode == 0 {
		st, err := os.Stat(path)
		if err != nil {
			return err
		}
		mode = st.Mode().Perm()
	}
	return writeFileAtomic(path, []byte(setEnvValue(string(b), key, value)), mode)
}

// plugins copies the release's widgets and map layer into XACT's plugin
// directory.
func (s *setup) plugins(pluginDir string) error {
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(pluginDir); err == nil && st.Mode().Perm()&0o002 != 0 {
			s.warnf("%s is world-writable, so XACT does not load plugins from it. Fix it with: chmod o-w %s", pluginDir, pluginDir)
		}
	}
	for _, category := range []string{"widgets", "map-layer"} {
		files, err := filepath.Glob(filepath.Join(s.svcDir, "plugins", category, "*.js"))
		if err != nil {
			return err
		}
		if len(files) == 0 {
			return fmt.Errorf("no plugin files in %s; is this an unpacked release?", filepath.Join(s.svcDir, "plugins", category))
		}
		dst := filepath.Join(pluginDir, category)
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return err
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				return err
			}
			target := filepath.Join(dst, filepath.Base(f))
			if old, err := os.ReadFile(target); err == nil && bytes.Equal(old, b) {
				s.logf("   unchanged: %s/%s", category, filepath.Base(f))
				continue
			}
			if err := writeFileAtomic(target, b, 0o644); err != nil {
				return err
			}
			s.logf("   installed: %s/%s", category, filepath.Base(f))
		}
	}
	return nil
}

// manifest writes plugins/applications/traffic.json from the release's
// template, with subjects for the configured tenant, scope and zone and the
// proxy pointed at the service's listen address. Accounts that the operator
// added for control adapters are kept.
func (s *setup) manifest(pluginDir string, cfg config.Config) error {
	b, err := os.ReadFile(filepath.Join(s.svcDir, "plugins", "applications", "traffic.json"))
	if err != nil {
		return err
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("release manifest: %w", err)
	}
	path := filepath.Join(pluginDir, "applications", "traffic.json")
	m.Services = []natsService{serviceAccount(cfg)}
	if old, err := os.ReadFile(path); err == nil {
		var installed manifest
		if err := json.Unmarshal(old, &installed); err != nil {
			return fmt.Errorf("installed manifest %s: %w", path, err)
		}
		for _, svc := range installed.Services {
			if svc.Username != cfg.NATSUser && svc.PasswordEnv != natsPasswordEnv {
				m.Services = append(m.Services, svc)
				s.logf("   kept the account %s (%s)", svc.Username, svc.PasswordEnv)
			}
		}
	}
	if m.HTTP == nil {
		return errors.New("release manifest has no http block")
	}
	host, port, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("TRAFFIC_LISTEN_ADDR: %w", err)
	}
	m.HTTP.Upstream = "http://" + net.JoinHostPort(loopbackFor(host), port)
	// XACT must accept uploads at least as large as the service does.
	if mb := int(cfg.MaxUploadBytes>>20) + 10; m.HTTP.MaxBodyMB < mb {
		m.HTTP.MaxBodyMB = mb
	}
	if cfg.ListenAddr != "127.0.0.1:8093" && !strings.HasPrefix(cfg.ListenAddr, "127.") && !strings.HasPrefix(cfg.ListenAddr, "localhost:") {
		s.warnf("TRAFFIC_LISTEN_ADDR is %s. Keep the service on loopback behind the XACT proxy unless XACT runs on another machine.", cfg.ListenAddr)
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // keep subjects such as TRAFFIC.> readable
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return err
	}
	out := buf.Bytes()
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, out) {
		s.logf("   unchanged: applications/traffic.json")
		return nil
	}
	if err := s.backup(path); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := writeFileAtomic(path, out, 0o644); err != nil {
		return err
	}
	s.logf("   installed: applications/traffic.json (tenant %s, scope %s%s)", cfg.Tenant, cfg.Scope, zoneNote(cfg.Zone))
	s.restartXACT = true
	return nil
}

// serviceAccount is the service's NATS account in the manifest. It must
// match the subjects the service uses (internal/xact and internal/control).
func serviceAccount(cfg config.Config) natsService {
	t, sc := cfg.Tenant, cfg.Scope
	rtdb := t
	if cfg.Zone != "" {
		rtdb += ".zone." + cfg.Zone
	}
	app := "xact.app.v1." + t + ".traffic." + sc
	return natsService{
		Username:    cfg.NATSUser,
		PasswordEnv: natsPasswordEnv,
		Publish: []string{
			"xact.internal.ingest_request." + rtdb + ".TRAFFIC.>",
			"xact.internal.delete_request." + rtdb + ".TRAFFIC.>",
			app + ".request.*",
			"xact.internal.event_request." + t + ".traffic",
		},
		Subscribe: []string{
			app + ".request.*",
			app + ".ingest.*",
			"_INBOX." + strings.ReplaceAll(cfg.NATSUser, ":", "_") + ".>",
		},
	}
}

// systemdUnit writes a unit file for the service next to it. Installing it
// needs root, so the summary prints the commands instead of running them.
func (s *setup) systemdUnit() error {
	userName := "xact"
	if u, err := user.Current(); err == nil {
		userName = u.Username
	}
	unit := fmt.Sprintf(`[Unit]
Description=Traffic Studio for XACT
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=%s
WorkingDirectory=%s
ExecStart=%s
Restart=on-failure
RestartSec=5
TimeoutStopSec=60

[Install]
WantedBy=multi-user.target
`, userName, s.svcDir, filepath.Join(s.svcDir, "start.sh"))
	path := filepath.Join(s.svcDir, "traffic-studio.service")
	if old, err := os.ReadFile(path); err == nil && string(old) == unit {
		s.logf("   unchanged: traffic-studio.service")
		return nil
	}
	if err := writeFileAtomic(path, []byte(unit), 0o644); err != nil {
		return err
	}
	s.logf("   wrote traffic-studio.service (runs as %s)", userName)
	return nil
}

func (s *setup) summary(cfg config.Config) {
	if len(s.warnings) > 0 {
		s.logf("\nWarnings:")
		for _, w := range s.warnings {
			s.logf("  - %s", w)
		}
	}
	start := "./start.sh"
	if runtime.GOOS == "windows" {
		start = "start.bat"
	}
	s.logf("\nNext steps:")
	step := 1
	if s.restartXACT {
		s.logf("  %d. Restart XACT so that it loads the manifest and the NATS password.", step)
		step++
	}
	s.logf("  %d. Start Traffic Studio from %s with: %s", step, s.svcDir, start)
	step++
	if runtime.GOOS == "linux" {
		s.logf("     or as a service: sudo cp %s /etc/systemd/system/ && sudo systemctl enable --now traffic-studio",
			filepath.Join(s.svcDir, "traffic-studio.service"))
	}
	s.logf("  %d. Check http://%s/ready, then in XACT grant roles the traffic-studio permissions", step, cfg.ListenAddr)
	s.logf("     and add the Traffic Studio widget to a dashboard (hard-refresh with Ctrl+Shift+R).")
	if os.Getenv("TRAFFIC_ALLOWED_ORIGINS") == "" {
		s.logf("  Users who open XACT on another address than %s need it in TRAFFIC_ALLOWED_ORIGINS in .env.", cfg.XACTAPIURL)
	}
}

// backup copies a file into install-backups before it is changed.
func (s *setup) backup(path string) error {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	dir := filepath.Join(s.svcDir, "install-backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	name := filepath.Base(path)
	if name == ".env" {
		name = "xact.env"
	}
	dst := filepath.Join(dir, name+"."+s.now.UTC().Format("20060102T150405Z"))
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		return err
	}
	s.logf("   saved the previous %s as %s", filepath.Base(path), dst)
	return nil
}

func writeFileAtomic(path string, b []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func randomSecret() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// loopbackFor turns a wildcard listen host into an address to connect to.
func loopbackFor(host string) string {
	if host == "" || host == "0.0.0.0" || host == "::" {
		return "127.0.0.1"
	}
	return host
}

func valueOr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func zoneNote(zone string) string {
	if zone == "" {
		return ""
	}
	return ", zone " + zone
}
