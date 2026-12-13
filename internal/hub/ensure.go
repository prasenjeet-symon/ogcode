package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/version"
)

// healthClient, spawnHub and stopHub are package variables so tests can
// answer health probes and observe spawns/stops without touching a real
// process. Tests also swap hubDir, which the spawner and Info read.
var (
	healthClient = &http.Client{Timeout: 750 * time.Millisecond}
	spawnHub     = spawnDetached
	stopHub      = stopDetachedHub
)

const (
	// healthBudget bounds one probe: short enough to run on the boot path of
	// every `ogcode serve`.
	healthBudget = 750 * time.Millisecond
	// ensureBudget bounds how long Ensure waits for a just-spawned hub.
	ensureBudget = 2 * time.Second
)

// healthBody is the hub's GET /api/hub/health payload.
type healthBody struct {
	Ok       bool   `json:"ok"`
	Protocol int    `json:"protocol"`
	Version  string `json:"version"`
}

// fetchHealth probes GET /api/hub/health on the loopback port and returns
// the decoded body. ok=false means nothing usable answered there.
func fetchHealth(ctx context.Context, port int) (healthBody, bool) {
	if port <= 0 {
		return healthBody{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, healthBudget)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://127.0.0.1:"+strconv.Itoa(port)+"/api/hub/health", nil)
	if err != nil {
		return healthBody{}, false
	}
	resp, err := healthClient.Do(req)
	if err != nil {
		return healthBody{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return healthBody{}, false
	}
	var body healthBody
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return healthBody{}, false
	}
	return body, true
}

// Health probes GET /api/hub/health on the loopback port. It is what decides
// whether an Info on disk names a live hub or a stale one, so it requires
// not just ok but the wire protocol this build speaks: a foreign or older
// listener on the port is not counted as a hub.
func Health(ctx context.Context, port int) bool {
	body, ok := fetchHealth(ctx, port)
	return ok && body.Ok && body.Protocol == Protocol
}

// stopDetachedHub asks the hub on port to stop, presenting key as a Bearer
// token. It is the version-bounce in Ensure: an old-binary hub is told to
// exit so a fresh spawn of this build can take its place.
func stopDetachedHub(ctx context.Context, port int, key string) error {
	ctx, cancel := context.WithTimeout(ctx, healthBudget)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://127.0.0.1:"+strconv.Itoa(port)+"/api/hub/stop", nil)
	if err != nil {
		return err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := healthClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("hub: stop on port %d answered %s", port, resp.Status)
	}
	return nil
}

// bounceStaleHub stops a protocol-matching hub whose build version differs
// from this binary's, so Ensure can spawn a current one. The version check
// is skipped when this build carries no version (a dev build). It reports
// whether a bounce happened. The old hub keeps the same key, so the
// replacement pairs with the same credentials.
func bounceStaleHub(ctx context.Context, info Info) bool {
	if version.Version == "" {
		return false
	}
	health, ok := fetchHealth(ctx, info.Port)
	if !ok || !health.Ok || health.Protocol != Protocol {
		return false
	}
	if health.Version == version.Version {
		return false
	}
	slog.Info("hub: stopping a stale hub to start the current build", "port", info.Port, "hubVersion", health.Version, "version", version.Version)
	key := info.Key
	if key == "" {
		key, _ = readKey()
	}
	if err := stopHub(ctx, info.Port, key); err != nil {
		slog.Warn("hub: could not stop the stale hub", "port", info.Port, "err", err)
		return false
	}
	// Brief wait for the old process to release the port before spawning;
	// the spawn races resolve in the new hub's own lock either way, but a
	// freed port avoids walking to the next one.
	for i := 0; i < 20; i++ {
		if !Health(ctx, info.Port) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	return true
}

// Ensure returns a live hub, spawning `ogcode hub --quiet` when none answers.
// It is safe to call from several processes at once: the spawn races resolve
// in the hub's own single-instance lock, and every caller then polls health.
// Callers log the error and carry on — a missing hub only costs browser
// takeover, not the server.
func Ensure(ctx context.Context) (Info, error) {
	if info, ok := LoadInfo(); ok && Health(ctx, info.Port) {
		if !bounceStaleHub(ctx, info) {
			return info, nil
		}
		// A stale-version hub was just stopped; fall through and spawn a
		// current one below.
	}
	if err := spawnHub(); err != nil {
		return Info{}, fmt.Errorf("hub: start: %w", err)
	}
	deadline := time.Now().Add(ensureBudget)
	for {
		if info, ok := LoadInfo(); ok && Health(ctx, info.Port) {
			return info, nil
		}
		// A hub can predate hub.json (it was deleted, or a previous boot won
		// the race and this spawn exited "already running"). If the default
		// port answers, that is the live hub.
		if Health(ctx, DefaultPort) {
			info := Info{Port: DefaultPort}
			if key, err := readKey(); err == nil {
				info.Key = key
			}
			return info, nil
		}
		if !time.Now().Before(deadline) {
			return Info{}, errors.New("hub: did not become healthy within 2s")
		}
		select {
		case <-ctx.Done():
			return Info{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// readKey reads the permanent key without minting one; Ensure only reports it.
func readKey() (string, error) {
	path := KeyPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(data))
	if !isKeyText(key) {
		return "", errors.New("hub: malformed key file")
	}
	return key, nil
}

// rotateHubLog renames hub.log to hub.log.1 (replacing any previous) once
// it grows past 5 MiB, so a long-lived hub's log cannot grow without bound.
// Called before appending a fresh spawn's output.
func rotateHubLog(logPath string) {
	info, err := os.Stat(logPath)
	if err != nil || info.Size() <= 5<<20 {
		return
	}
	if err := os.Rename(logPath, logPath+".1"); err != nil {
		slog.Warn("hub: rotating hub.log", "err", err)
	}
}

// spawnDetached starts `ogcode hub --quiet` in its own process group, with
// stdout and stderr appended to ~/.ogcode/logs/hub.log, and releases it: the
// hub outlives the server that first needed it.
func spawnDetached() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("hub: locate the executable: %w", err)
	}
	logPath := LogPath()
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return fmt.Errorf("hub: create the log directory: %w", err)
	}
	rotateHubLog(logPath)
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("hub: open %s: %w", logPath, err)
	}
	defer logFile.Close()

	cmd := exec.Command(exe, "hub", "--quiet")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = detachedSysProcAttr()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("hub: start: %w", err)
	}
	return cmd.Process.Release()
}
