package hub

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

const (
	keyFile  = "hub-key"
	infoFile = "hub.json"
	lockFile = "hub.lock"

	// keyBytes is the raw entropy behind the hex key: 32 bytes, the same size
	// the project bridges mint their pairing tokens from.
	keyBytes = 32
)

// hubDir is the machine-local hub directory. It is a package variable so tests
// point it at a temp dir and never read or write the real ~/.ogcode.
var hubDir = defaultHubDir

func defaultHubDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".ogcode")
}

// KeyPath is where the hub keeps its permanent key. The CLI prints it, and
// the native host reads hub.json rather than this file.
func KeyPath() string {
	return filepath.Join(hubDir(), keyFile)
}

// LogPath is the file a detached hub writes its stdout and stderr to, so
// `ogcode hub logs` can show what it said.
func LogPath() string {
	return filepath.Join(hubDir(), "logs", "hub.log")
}

// Info mirrors ~/.ogcode/hub.json: the port the hub actually bound and the
// key the extension must present. The build version is deliberately NOT
// recorded here: a stale hub is detected by probing its health endpoint
// (which reports its version), never by trusting this file. PID stays so a
// stopping hub can remove only its own record.
type Info struct {
	Port int    `json:"port"`
	Key  string `json:"key,omitempty"`
	PID  int    `json:"pid,omitempty"`
}

// LoadInfo reads hub.json. A missing, unreadable or corrupt file reports
// ok=false — callers fall back to probing the default port or spawning a hub.
func LoadInfo() (Info, bool) {
	dir := hubDir()
	if dir == "" {
		return Info{}, false
	}
	data, err := os.ReadFile(filepath.Join(dir, infoFile))
	if err != nil {
		return Info{}, false
	}
	var info Info
	if err := json.Unmarshal(data, &info); err != nil || info.Port <= 0 {
		return Info{}, false
	}
	return info, true
}

// saveInfo writes hub.json atomically and 0600: a reader either sees the
// previous boot's record or this one, never half of either.
func saveInfo(dir string, info Info) error {
	data, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return writeFileAtomic(dir, infoFile, append(data, '\n'))
}

// tightenDir chmods dir to 0700 when it is wider, so the key material in it
// is never world-readable just because the directory pre-existed loose.
func tightenDir(dir string) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			slog.Warn("hub: could not tighten the hub directory", "dir", dir, "err", err)
		}
	}
}

// writeFileAtomic writes name inside dir with mode 0600 through a temp file
// and a rename, so a crash mid-write cannot leave a truncated secret. The
// file is fsynced before the rename and the directory after it (best
// effort), so the rename survives a crash rather than just the process.
func writeFileAtomic(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("hub: create %s: %w", dir, err)
	}
	tightenDir(dir)
	f, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return fmt.Errorf("hub: create %s: %w", name, err)
	}
	tmp := f.Name()
	discard := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if err := f.Chmod(0o600); err != nil {
		discard()
		return fmt.Errorf("hub: chmod %s: %w", name, err)
	}
	if _, err := f.Write(data); err != nil {
		discard()
		return fmt.Errorf("hub: write %s: %w", name, err)
	}
	if err := f.Sync(); err != nil {
		discard()
		return fmt.Errorf("hub: sync %s: %w", name, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("hub: close %s: %w", name, err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("hub: rename %s: %w", name, err)
	}
	// Best-effort: some filesystems cannot sync a directory.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// loadOrMintKey returns the permanent key, minting it on first run. A
// malformed file is replaced rather than trusted: the hub cannot authenticate
// an extension against bytes that are not a key.
func loadOrMintKey(dir string) (string, error) {
	path := filepath.Join(dir, keyFile)
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		key := strings.TrimSpace(string(data))
		if isKeyText(key) {
			return key, nil
		}
		slog.Warn("hub: replacing a malformed hub key", "path", path)
	case errors.Is(err, fs.ErrNotExist):
	default:
		slog.Warn("hub: reading the hub key; minting a new one", "path", path, "err", err)
	}
	return mintKey(dir)
}

// mintKey mints a fresh key and persists it 0600. It is the only writer of
// hub-key, so a rotate is the only way the key ever changes.
func mintKey(dir string) (string, error) {
	buf := make([]byte, keyBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("hub: mint a key: %w", err)
	}
	key := hex.EncodeToString(buf)
	if err := writeFileAtomic(dir, keyFile, []byte(key+"\n")); err != nil {
		return "", err
	}
	return key, nil
}

// isKeyText reports whether s is a 64-character hex key.
func isKeyText(s string) bool {
	if len(s) != keyBytes*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// canonicalDir resolves a project directory the way the port registry keys
// it: absolute, symlinks resolved, cleaned. The project id must not depend on
// how a path was spelled on the command line.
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

// serverID is the stable extension-facing identity of a project:
// hex(sha1(canonical dir))[:12]. It survives restarts, port changes and token
// rotations because it depends on nothing but the directory.
func serverID(dir string) string {
	sum := sha1.Sum([]byte(canonicalDir(dir)))
	return hex.EncodeToString(sum[:])[:12]
}
