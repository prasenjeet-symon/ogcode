package nativehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// manifestName is the manifest file's name inside each browser's
// NativeMessagingHosts directory — the host's name plus .json, per Chrome's
// native messaging docs.
const manifestName = NativeHostName + ".json"

// nativeHostDirName is the subfolder of every Chromium-based browser's
// profile root that holds native-messaging manifests. Firefox keeps one
// directory per platform instead, spelled below in defaultManifestDirs.
const nativeHostDirName = "NativeMessagingHosts"

// errWindowsUnsupported is Register/Uninstall's answer on Windows: Chrome
// there stores native-messaging hosts under the Windows registry, which is a
// different (registry-based) installation this installer does not manage.
var errWindowsUnsupported = errors.New("native host registration is not supported on Windows (registration is registry-based)")

// manifestDescription is the one-line description every manifest carries, so
// the two families cannot drift apart.
const manifestDescription = "ogcode browser takeover host"

// nativeManifest is the on-disk manifest shape Chrome reads.
type nativeManifest struct {
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Path           string   `json:"path"`
	Type           string   `json:"type"`
	AllowedOrigins []string `json:"allowed_origins"`
}

// firefoxManifest is the Gecko shape: Firefox reads allowed_extensions with
// gecko ids (the AMO extension's id), and a manifest carrying only
// allowed_origins is one it refuses to launch.
type firefoxManifest struct {
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Path              string   `json:"path"`
	Type              string   `json:"type"`
	AllowedExtensions []string `json:"allowed_extensions"`
}

// manifestDir is one browser's manifest folder plus the family whose manifest
// it expects: a Chromium profile reads allowed_origins, Firefox reads
// allowed_extensions.
type manifestDir struct {
	dir     string
	firefox bool
}

// manifestDirsFor lists the directories the manifest belongs in. A package
// var so tests redirect them into a t.TempDir() tree instead of the real
// browser profile folders.
var manifestDirsFor = defaultManifestDirs

// defaultManifestDirs lists every browser this binary supports, macOS paths
// first, then the Linux ones, each tagged with the manifest family it reads.
// Registering only ever writes into a dir whose parent profile folder already
// exists (Register's check), so the uninstalled browsers in the list cost
// nothing to attempt.
func defaultManifestDirs() []manifestDir {
	roots := []struct {
		path    string // relative to the home directory, /-separated
		firefox bool
	}{
		// macOS — Chrome and every fork keeps its profile under
		// ~/Library/Application Support.
		{"Library/Application Support/Google/Chrome/" + nativeHostDirName, false},
		{"Library/Application Support/Chromium/" + nativeHostDirName, false},
		{"Library/Application Support/BraveSoftware/Brave-Browser/" + nativeHostDirName, false},
		{"Library/Application Support/Microsoft Edge/" + nativeHostDirName, false},
		{"Library/Application Support/Vivaldi/" + nativeHostDirName, false},
		{"Library/Application Support/Arc/User Data/" + nativeHostDirName, false},
		// Linux — Chrome's own convention under ~/.config.
		{".config/google-chrome/" + nativeHostDirName, false},
		{".config/chromium/" + nativeHostDirName, false},
		{".config/BraveSoftware/Brave-Browser/" + nativeHostDirName, false},
		{".config/microsoft-edge/" + nativeHostDirName, false},
		// Firefox — one directory for every profile, created once Firefox has
		// run as the parent of this one, and spelled differently per platform:
		// NativeMessagingHosts on macOS, native-messaging-hosts on Linux.
		{"Library/Application Support/Mozilla/NativeMessagingHosts", true},
		{".mozilla/native-messaging-hosts", true},
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil // no home, no browser dirs; the caller installs nothing
	}
	dirs := make([]manifestDir, 0, len(roots))
	for _, root := range roots {
		dirs = append(dirs, manifestDir{
			dir:     filepath.Join(home, filepath.FromSlash(root.path)),
			firefox: root.firefox,
		})
	}
	return dirs
}

// Register writes the native-messaging manifest naming executablePath into
// every supported browser's NativeMessagingHosts directory whose browser
// profile folder exists — a browser the machine has never run installs
// nothing. It is idempotent: the same inputs rewrite the same file. Existing
// manifests of this host are overwritten; another host's file is left alone.
func Register(executablePath string, extensionIDs []string) error {
	if runtime.GOOS == "windows" {
		return errWindowsUnsupported
	}
	ids := dedup(extensionIDs)
	chromeIDs, geckoIDs := partitionIDs(ids)
	if len(chromeIDs) == 0 && len(geckoIDs) == 0 {
		return errors.New("native host: refusing to register without an extension id to allowlist")
	}
	exe, err := filepath.Abs(executablePath)
	if err != nil {
		return fmt.Errorf("native host: resolving the executable path: %w", err)
	}
	// One manifest per family: a Chrome manifest names origins, a Firefox one
	// names gecko ids, and neither is a file the other browser reads.
	chromeData, err := encodeManifest(exe, chromeIDs, false)
	if err != nil {
		return err
	}
	firefoxData, err := encodeManifest(exe, geckoIDs, true)
	if err != nil {
		return err
	}

	for _, target := range manifestDirsFor() {
		data := chromeData
		if target.firefox {
			data = firefoxData
		}
		if data == nil {
			continue // no ids of this family to allowlist
		}
		parent := filepath.Dir(target.dir)
		if info, err := os.Stat(parent); err != nil || !info.IsDir() {
			continue // the browser this profile belongs to was never run
		}
		if err := os.MkdirAll(target.dir, 0o755); err != nil {
			return fmt.Errorf("native host: creating %s: %w", target.dir, err)
		}
		if err := os.WriteFile(filepath.Join(target.dir, manifestName), data, 0o644); err != nil {
			return fmt.Errorf("native host: writing %s: %w", target.dir, err)
		}
	}
	return nil
}

// Uninstall removes every manifest this host wrote, wherever it found one. It
// is idempotent — running it with nothing installed succeeds.
func Uninstall() error {
	if runtime.GOOS == "windows" {
		return errWindowsUnsupported
	}
	for _, target := range manifestDirsFor() {
		path := filepath.Join(target.dir, manifestName)
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("native host: removing %s: %w", path, err)
		}
	}
	return nil
}

// ManifestPaths lists the manifest file paths registration would write right
// now — the supported browsers whose profile folder exists — so the CLI can
// report exactly what an install touches (and an uninstall clean up).
func ManifestPaths() []string {
	var paths []string
	for _, target := range manifestDirsFor() {
		if info, err := os.Stat(filepath.Dir(target.dir)); err != nil || !info.IsDir() {
			continue
		}
		paths = append(paths, filepath.Join(target.dir, manifestName))
	}
	return paths
}

// encodeManifest renders the manifest one browser family reads; an empty id
// list yields nil, which Register reads as "this family has nothing to
// allowlist".
func encodeManifest(exe string, ids []string, firefox bool) ([]byte, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var v any
	if firefox {
		v = firefoxManifest{
			Name:              NativeHostName,
			Description:       manifestDescription,
			Path:              exe,
			Type:              "stdio",
			AllowedExtensions: ids,
		}
	} else {
		v = nativeManifest{
			Name:           NativeHostName,
			Description:    manifestDescription,
			Path:           exe,
			Type:           "stdio",
			AllowedOrigins: originsFor(ids),
		}
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("native host: encoding the manifest: %w", err)
	}
	return append(data, '\n'), nil
}

// partitionIDs splits an allowlist by the manifest that can carry it: a gecko
// id contains "@" (ogweb@ogcode.in), a Chrome id is the 32-character a–p hash
// Chrome derives from the extension's path or assigns in the store — so any id
// without "@" stays a Chrome id, exactly where it went before Firefox.
// Order is preserved inside each half.
func partitionIDs(ids []string) (chromeIDs, geckoIDs []string) {
	for _, id := range ids {
		if strings.Contains(id, "@") {
			geckoIDs = append(geckoIDs, id)
			continue
		}
		chromeIDs = append(chromeIDs, id)
	}
	return chromeIDs, geckoIDs
}

// originsFor renders each id as the chrome-extension://<id>/ origin Chrome
// puts in an allowed_origins list.
func originsFor(ids []string) []string {
	origins := make([]string, 0, len(ids))
	for _, id := range ids {
		origins = append(origins, "chrome-extension://"+id+"/")
	}
	return origins
}

// UnpackedExtensionDir names the project folder the companion extension lives
// in while it is built, before the store publishes an id for it.
const UnpackedExtensionDir = "browser-extension"

// ExtensionIDsEnv is the process-wide env var of extra extension ids to
// allowlist, comma-separated.
const ExtensionIDsEnv = "OGCODE_EXTENSION_IDS"

// UnpackedIDFor returns the id Chrome would assign to projectDir's unpacked
// companion, and whether such an extension (a manifest.json) is present there
// at all — the two facts the CLI's install hint names.
func UnpackedIDFor(projectDir string) (string, bool) {
	if projectDir == "" {
		return "", false
	}
	dir := filepath.Join(projectDir, UnpackedExtensionDir)
	if info, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil || info.IsDir() {
		return "", false
	}
	return ExtensionIDForPath(dir), true
}

// installEnv is the kill switch on the server's automatic registration.
const installEnv = "OGCODE_NATIVE_HOST_INSTALL"

// DisabledByEnv reports whether OGCODE_NATIVE_HOST_INSTALL is set to a falsey
// value (0/false/no/off). It gates only the server's boot-time auto-install:
// an explicit `ogcode native-host install` runs regardless, and the way to
// refuse manifests for good is `native-host uninstall`.
func DisabledByEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(installEnv))) {
	case "0", "false", "no", "off":
		return true
	}
	return false
}

// CandidatesFor lists the extension ids projectDir is entitled to allowlist:
// the unpacked browser-extension/ directory when the project ships one, ids
// named in OGCODE_EXTENSION_IDS, the published web store id once the extension
// ships, and the AMO gecko id. Deduplicated in order, empty ids dropped.
func CandidatesFor(projectDir string) []string {
	var ids []string
	if id, ok := UnpackedIDFor(projectDir); ok {
		ids = append(ids, id)
	}
	for _, id := range strings.Split(os.Getenv(ExtensionIDsEnv), ",") {
		ids = append(ids, strings.TrimSpace(id))
	}
	if WebStoreExtensionID != "" {
		ids = append(ids, WebStoreExtensionID)
	}
	ids = append(ids, FirefoxExtensionID)
	return dedup(ids)
}

// DedupeExtensionIDs keeps each id's first occurrence, in order, dropping
// empty strings — the shape CandidatesFor returns and Register accepts.
func DedupeExtensionIDs(ids []string) []string {
	return dedup(ids)
}

// EnsureRegistered is the server's boot-time install: when this project
// entitles any extension id, keep every installed browser's manifest pointing
// at this ogcode executable, so a fresh extension install pairs itself
// without a manual paste. Idempotent — repeated boots rewrite the same bytes
// — and a no-op when there is nothing to allowlist. OGCODE_NATIVE_HOST_INSTALL
// falsey turns the whole thing off for a deployment that wants the manifests
// untouched.
func EnsureRegistered(projectDir string) error {
	if DisabledByEnv() {
		slog.Info("native host: registration skipped", "reason", installEnv+" is falsey")
		return nil
	}
	ids := CandidatesFor(projectDir)
	if len(ids) == 0 {
		slog.Info("native host: no extension id to allowlist; no manifest written",
			"expected", filepath.Join(projectDir, UnpackedExtensionDir, "manifest.json"),
			"or_env", ExtensionIDsEnv)
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("native host: locating the executable: %w", err)
	}
	return Register(exe, ids)
}

// dedup keeps the first occurrence of each id, in order, dropping empties.
func dedup(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}
