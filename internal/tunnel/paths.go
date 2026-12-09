// Machine-local tunnel state lives beside the hub's, under ~/.ogcode/tunnel:
// settings in state.json, hostname allocations in hosts.json, the running
// cloudflared's record in tunnel.state.json, and the generated cloudflared
// config in config.yml. tunnelDir is a package variable so tests point it at
// a temp dir and never read or write the real ~/.ogcode.
package tunnel

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	settingsFile = "state.json"
	hostsFile    = "hosts.json"
	stateFile    = "tunnel.state.json"
	configFile   = "config.yml"
)

// tunnelDir is the machine-local tunnel directory. It is a package variable
// so tests can swap it — mirror hubDir in internal/hub.
var tunnelDir = defaultTunnelDir

func defaultTunnelDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".ogcode", "tunnel")
}

func settingsPath() string { return filepath.Join(tunnelDir(), settingsFile) }
func hostsPath() string    { return filepath.Join(tunnelDir(), hostsFile) }
func statePath() string    { return filepath.Join(tunnelDir(), stateFile) }

// ConfigPath is the cloudflared config WriteConfig generates and Start hands
// to `cloudflared tunnel --config`.
func ConfigPath() string { return filepath.Join(tunnelDir(), configFile) }

// LogPath is the file a detached cloudflared writes its stdout and stderr to,
// so `ogcode tunnel logs` can show what it said.
func LogPath() string {
	return filepath.Join(filepath.Dir(tunnelDir()), "logs", "tunnel.log")
}

// writeFileAtomic writes name inside dir with mode 0644 through a temp file
// and a rename, so a crash mid-write cannot leave a truncated state file: a
// reader sees the previous contents or the new ones, never half of either.
// The tunnel's state files are machine-local configuration, not secrets, so
// 0644 (unlike the hub's 0600 key) is fine.
func writeFileAtomic(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("tunnel: create %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return fmt.Errorf("tunnel: create %s: %w", name, err)
	}
	tmp := f.Name()
	discard := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if err := f.Chmod(0o644); err != nil {
		discard()
		return fmt.Errorf("tunnel: chmod %s: %w", name, err)
	}
	if _, err := f.Write(data); err != nil {
		discard()
		return fmt.Errorf("tunnel: write %s: %w", name, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("tunnel: close %s: %w", name, err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("tunnel: rename %s: %w", name, err)
	}
	return nil
}

// canonicalDir resolves a project directory the way the port registry keys
// it: absolute, symlinks resolved, cleaned — so a project's identity (and
// therefore its hostname allocation) does not depend on how its path was
// spelled on the command line. Same canonicalization as hub.canonicalDir
// and portmap.key.
func canonicalDir(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return filepath.Clean(abs)
}
