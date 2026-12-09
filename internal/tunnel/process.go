package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Test seams, mirroring the hub's: package variables so tests answer health
// probes and observe spawns without touching a real cloudflared process or
// the network. Tests also swap tunnelDir.
var (
	// metricsClient answers Running's /ready probe.
	metricsClient = &http.Client{Timeout: 750 * time.Millisecond}
	// healthClient, when non-nil, overrides metricsClient: the spec names
	// the seam either way, and hub calls its probe client healthClient.
	healthClient *http.Client
	// lookPath resolves the cloudflared binary.
	lookPath = exec.LookPath
	// spawnFn starts cloudflared detached and returns its PID. The default
	// is spawnDetached; tests swap it to observe Start without spawning.
	spawnFn = spawnDetached
	// routeFn runs one `cloudflared tunnel route dns` invocation; tests swap
	// it so Sync/RouteDNS never exec a real cloudflared.
	routeFn = runRouteDNS
	// killFn terminates the remembered cloudflared (process group on unix,
	// taskkill on windows); tests swap it so Stop never signals a real PID.
	killFn = killPID
	// metricsAddr is the probe address Running dials. A variable (not the
	// MetricsAddr const) so tests can point it at a dead loopback port.
	metricsAddr = MetricsAddr
)

const healthBudget = 750 * time.Millisecond

// State mirrors tunnel.state.json: the record of the cloudflared process
// this package spawned — its PID and the settings it was started with.
type State struct {
	PID       int       `json:"pid"`
	TunnelID  string    `json:"tunnelId"`
	Domain    string    `json:"domain"`
	StartedAt time.Time `json:"startedAt"`
}

// LoadState reads tunnel.state.json. ok is false when there is no usable
// record — missing, unreadable, corrupt, or a non-positive PID — which
// callers read as "not running (as far as we know)".
func LoadState() (State, bool) {
	data, err := os.ReadFile(statePath())
	if err != nil {
		return State{}, false
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil || st.PID <= 0 {
		return State{}, false
	}
	return st, true
}

func saveState(st State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("tunnel: encode state: %w", err)
	}
	return writeFileAtomic(tunnelDir(), stateFile, append(data, '\n'))
}

// Running reports whether a cloudflared answers GET /ready on MetricsAddr
// with 200 — hub.Health's style: one short-budget probe, any failure is
// false. It does not check that the answering process is ours; the PID in
// LoadState is what Stop kills.
func Running(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, healthBudget)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+metricsAddr+"/ready", nil)
	if err != nil {
		return false
	}
	client := metricsClient
	if healthClient != nil {
		client = healthClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK
}

// Start spawns cloudflared detached —
//
//	cloudflared tunnel --config <ConfigPath> --metrics <MetricsAddr> run <TunnelID>
//
// — in its own process group with stdout+stderr appended to LogPath, writes
// the State record, and returns it. It refuses when a cloudflared is already
// answering /ready. The caller must WriteConfig first; Start renders nothing.
func Start(ctx context.Context, s Settings) (State, error) {
	if Running(ctx) {
		return State{}, errors.New("tunnel: already running — stop it first or run ogcode tunnel sync")
	}
	if err := s.Validate(); err != nil {
		return State{}, err
	}
	bin, err := CloudflaredPath()
	if err != nil {
		return State{}, err
	}
	pid, err := spawnFn(bin, s)
	if err != nil {
		return State{}, err
	}
	st := State{PID: pid, TunnelID: s.TunnelID, Domain: s.Domain, StartedAt: time.Now().UTC()}
	if err := saveState(st); err != nil {
		return State{}, fmt.Errorf("tunnel: record state: %w", err)
	}
	return st, nil
}

// Stop kills the cloudflared recorded by LoadState — its whole process group
// on unix (it was spawned Setpgid), the process tree on windows — and
// removes the state file. No state record is a nil error: "not running" is
// not a failure to stop.
func Stop() error {
	st, ok := LoadState()
	if !ok {
		return nil
	}
	if err := killFn(st.PID); err != nil {
		return fmt.Errorf("tunnel: stop cloudflared (pid %d): %w", st.PID, err)
	}
	if err := os.Remove(statePath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("tunnel: remove %s: %w", statePath(), err)
	}
	return nil
}

// Sync re-renders the config from the current allocations, optionally routes
// DNS for every entry that has a port, and — when a cloudflared was already
// running — restarts it so it picks the new config up. It returns the
// entries it wrote. Routing failures are collected: the first error is
// returned (wrapped, after every entry was attempted) only when s itself is
// usable; see the return contract in the code below.
func Sync(ctx context.Context, s Settings, route bool) ([]Entry, error) {
	entries, err := Entries()
	if err != nil {
		return nil, err
	}
	if err := WriteConfig(s, entries); err != nil {
		return entries, err
	}
	wasRunning := Running(ctx)
	if route {
		var firstErr error
		for _, e := range entries {
			if e.Port <= 0 || e.Hostname == "" {
				continue
			}
			if err := RouteDNS(ctx, s, e.Hostname); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if firstErr != nil {
			return entries, firstErr
		}
	}
	if wasRunning {
		if err := Stop(); err != nil {
			return entries, err
		}
		// Stop killed our process; a still-answering /ready here can only be
		// a foreign cloudflared's metrics endpoint (uuids share the port),
		// so bypass Start's Running refusal and spawn directly.
		if err := s.Validate(); err != nil {
			return entries, err
		}
		bin, err := CloudflaredPath()
		if err != nil {
			return entries, err
		}
		pid, err := spawnFn(bin, s)
		if err != nil {
			return entries, err
		}
		st := State{PID: pid, TunnelID: s.TunnelID, Domain: s.Domain, StartedAt: time.Now().UTC()}
		if err := saveState(st); err != nil {
			return entries, fmt.Errorf("tunnel: record state: %w", err)
		}
	}
	return entries, nil
}

// RouteDNS runs `cloudflared tunnel route dns <TunnelID> <host>` and folds
// the combined output into the error on failure, so `ogcode tunnel init` can
// show exactly what Cloudflare objected to.
func RouteDNS(ctx context.Context, s Settings, host string) error {
	return routeFn(ctx, s, host)
}

func runRouteDNS(ctx context.Context, s Settings, host string) error {
	bin, err := CloudflaredPath()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, "tunnel", "route", "dns", s.TunnelID, host)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("tunnel: route dns %s: %w: %s", host, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// cloudflaredEnv overrides binary resolution outright, for managed
// installs outside ~/.ogcode and for tests.
const cloudflaredEnv = "OGCODE_CLOUDFLARED"

// SystemCloudflaredPath resolves cloudflared the way the shell would —
// $OGCODE_CLOUDFLARED, then PATH — ignoring the managed copy. Status and
// install use it to report (and warn about) a system binary that will win
// over a managed download.
func SystemCloudflaredPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv(cloudflaredEnv)); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		return "", fmt.Errorf("tunnel: %s=%s does not exist", cloudflaredEnv, p)
	}
	if path, err := lookPath("cloudflared"); err == nil {
		return path, nil
	}
	return "", errors.New("tunnel: cloudflared not found in PATH")
}

// CloudflaredPath resolves the cloudflared binary, in order:
// $OGCODE_CLOUDFLARED, then PATH (a system install always wins, so existing
// machines keep their brew/apt/winget cloudflared untouched), then the
// managed copy `ogcode tunnel install` downloaded. The missing-binary
// error points at that command — the error the CLI prints verbatim.
func CloudflaredPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv(cloudflaredEnv)); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		return "", fmt.Errorf("tunnel: %s=%s does not exist", cloudflaredEnv, p)
	}
	if path, err := lookPath("cloudflared"); err == nil {
		return path, nil
	}
	if managed := ManagedBinPath(); managed != "" {
		if _, err := os.Stat(managed); err == nil {
			return managed, nil
		}
	}
	return "", errors.New("tunnel: cloudflared not found — run `ogcode tunnel install` (downloads the official binary for your OS) or install it yourself: brew install cloudflared / winget install Cloudflare.cloudflared / apt install cloudflared")
}

// spawnDetached starts cloudflared in its own process group, with stdout and
// stderr appended to LogPath, and releases it: cloudflared outlives the
// ogcode invocation that started it, exactly like the hub in hub.Ensure.
func spawnDetached(bin string, s Settings) (int, error) {
	logPath := LogPath()
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return 0, fmt.Errorf("tunnel: create the log directory: %w", err)
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, fmt.Errorf("tunnel: open %s: %w", logPath, err)
	}
	defer logFile.Close()

	cmd := exec.Command(bin, "tunnel", "--config", ConfigPath(), "--metrics", MetricsAddr, "run", s.TunnelID)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = detachedSysProcAttr()
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("tunnel: start cloudflared: %w", err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Process.Release(); err != nil {
		return 0, fmt.Errorf("tunnel: release cloudflared: %w", err)
	}
	return pid, nil
}
