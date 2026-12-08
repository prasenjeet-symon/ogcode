package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/version"
)

// healthClient and spawnHub are package variables so tests can answer health
// probes and observe spawns without touching a real process. Tests also swap
// hubDir, which the spawner and Info read.
var (
	healthClient = &http.Client{Timeout: 750 * time.Millisecond}
	spawnHub     = spawnDetached
)

const (
	// healthBudget bounds one probe: short enough to run on the boot path of
	// every `ogcode serve`.
	healthBudget = 750 * time.Millisecond
	// ensureBudget bounds how long Ensure waits for a just-spawned hub.
	ensureBudget = 2 * time.Second
)

// Health probes GET /api/hub/health on the loopback port. It is what decides
// whether an Info on disk names a live hub or a stale one.
func Health(ctx context.Context, port int) bool {
	if port <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, healthBudget)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://127.0.0.1:"+strconv.Itoa(port)+"/api/hub/health", nil)
	if err != nil {
		return false
	}
	resp, err := healthClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var body struct {
		Ok bool `json:"ok"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return false
	}
	return body.Ok
}

// Ensure returns a live hub, spawning `ogcode hub --quiet` when none answers.
// It is safe to call from several processes at once: the spawn races resolve
// in the hub's own single-instance lock, and every caller then polls health.
// Callers log the error and carry on — a missing hub only costs browser
// takeover, not the server.
func Ensure(ctx context.Context) (Info, error) {
	if info, ok := LoadInfo(); ok && Health(ctx, info.Port) {
		return info, nil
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
			info := Info{Port: DefaultPort, Version: version.Version}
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
