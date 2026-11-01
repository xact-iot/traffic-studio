// Package sumotools locates the SUMO binaries, checks the pinned version
// (NFR-71) and runs them as child processes in their own process group with
// timeouts. Arguments are always passed as arrays, never through a shell.
package sumotools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Required binaries. polyconvert is optional (demographic demand, P3).
var required = []string{"sumo", "netconvert", "duarouter"}

type Tools struct {
	BinDir   string
	paths    map[string]string
	Versions map[string]string
	DataDir  string // SUMO data directory (typemaps), may be empty
}

var versionRe = regexp.MustCompile(`(?m)^Eclipse SUMO \S+ (?:Version )?v?([0-9]+\.[0-9]+(?:\.[0-9]+)?)`)

// ExeName returns a binary's file name on this platform ("sumo.exe" on
// Windows).
func ExeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// Locate finds the binaries in binDir, or on PATH when binDir is empty.
func Locate(binDir string) (*Tools, error) {
	t := &Tools{BinDir: binDir, paths: map[string]string{}, Versions: map[string]string{}}
	for _, name := range append(required, "polyconvert") {
		var p string
		if binDir != "" {
			cand := filepath.Join(binDir, ExeName(name))
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				p = cand
			}
		} else if found, err := exec.LookPath(name); err == nil {
			p = found
		}
		if p != "" {
			t.paths[name] = p
		}
	}
	var missing []string
	for _, name := range required {
		if t.paths[name] == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return t, fmt.Errorf("SUMO tools not found: %s (install SUMO and set TRAFFIC_SUMO_BIN or SUMO_HOME)", strings.Join(missing, ", "))
	}
	for _, dir := range []string{os.Getenv("SUMO_HOME"), "/usr/share/sumo", "/usr/local/share/sumo"} {
		if dir == "" {
			continue
		}
		if st, err := os.Stat(filepath.Join(dir, "data", "typemap")); err == nil && st.IsDir() {
			t.DataDir = filepath.Join(dir, "data")
			break
		}
	}
	return t, nil
}

// Path returns the absolute path of a binary, or "" when not found.
func (t *Tools) Path(name string) string { return t.paths[name] }

// Typemap returns the path of a SUMO typemap file when available.
func (t *Tools) Typemap(name string) string {
	if t.DataDir == "" {
		return ""
	}
	p := filepath.Join(t.DataDir, "typemap", name)
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// CheckVersions reads each binary's version and verifies the pinned release.
func (t *Tools) CheckVersions(ctx context.Context, pinned string) error {
	var errs []error
	for _, name := range required {
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		out, err := exec.CommandContext(c, t.paths[name], "--version").CombinedOutput()
		cancel()
		if err != nil && len(out) == 0 {
			errs = append(errs, fmt.Errorf("%s --version: %w", name, err))
			continue
		}
		m := versionRe.FindSubmatch(out)
		if m == nil {
			errs = append(errs, fmt.Errorf("%s: cannot read version", name))
			continue
		}
		v := string(m[1])
		t.Versions[name] = v
		if v != pinned && !strings.HasPrefix(v, pinned+".") {
			errs = append(errs, fmt.Errorf("%s version %s found; this release is pinned to SUMO %s", name, v, pinned))
		}
	}
	return errors.Join(errs...)
}

// Version returns the detected SUMO version.
func (t *Tools) Version() string { return t.Versions["sumo"] }

// RunError is returned when a tool fails; Log holds the end of its output.
type RunError struct {
	Tool string
	Err  error
	Log  string
}

func (e *RunError) Error() string { return fmt.Sprintf("%s failed: %v", e.Tool, e.Err) }
func (e *RunError) Unwrap() error { return e.Err }

// Run executes a tool to completion, writing combined output to logPath.
func (t *Tools) Run(ctx context.Context, name string, args []string, dir, logPath string, timeout time.Duration) error {
	bin := t.paths[name]
	if bin == "" {
		return fmt.Errorf("%s is not installed", name)
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	logFile, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer logFile.Close()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.Env = minimalEnv()
	setGroup(cmd)
	setCancel(cmd)
	err = cmd.Run()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			err = fmt.Errorf("timed out after %s", timeout)
		} else if ctx.Err() != nil {
			err = ctx.Err()
		}
		return &RunError{Tool: name, Err: err, Log: Tail(logPath, 4000)}
	}
	return nil
}

// Process is a running tool, used for SUMO simulations.
type Process struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
	once sync.Once
}

// Start launches a long-running tool.
func (t *Tools) Start(name string, args []string, dir, logPath string) (*Process, error) {
	bin := t.paths[name]
	if bin == "" {
		return nil, fmt.Errorf("%s is not installed", name)
	}
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.Env = minimalEnv()
	setGroup(cmd)
	if err := cmd.Start(); err != nil {
		logFile.Close()
		return nil, err
	}
	p := &Process{cmd: cmd, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		logFile.Close()
		close(p.done)
	}()
	return p, nil
}

// PID returns the process ID.
func (p *Process) PID() int { return p.cmd.Process.Pid }

// Done is closed when the process exits.
func (p *Process) Done() <-chan struct{} { return p.done }

// Err returns the exit error after Done is closed.
func (p *Process) Err() error { <-p.done; return p.err }

// Wait waits up to d for the process to exit, then kills its group.
func (p *Process) Wait(d time.Duration) error {
	select {
	case <-p.done:
		return p.err
	case <-time.After(d):
		p.Kill()
		<-p.done
		return errors.New("process did not exit in time and was killed")
	}
}

// Kill terminates the process group.
func (p *Process) Kill() {
	p.once.Do(func() { killGroup(p.cmd) })
}

// Tail returns up to n bytes from the end of a file.
func Tail(path string, n int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	off := st.Size() - n
	if off < 0 {
		off = 0
	}
	f.Seek(off, io.SeekStart)
	b, _ := io.ReadAll(f)
	if off > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return strings.TrimSpace(string(b))
}

// minimalEnv passes only what SUMO needs, so secrets in the service's
// environment (NATS passwords, API keys) never reach child processes.
func minimalEnv() []string {
	var env []string
	for _, k := range []string{"PATH", "HOME", "SUMO_HOME", "LANG", "LC_ALL", "TMPDIR"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}
