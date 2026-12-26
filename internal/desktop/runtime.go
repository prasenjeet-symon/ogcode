// Package desktop provisions and launches the ogcode desktop shell — the pinned
// Electron runtime that hosts the main UI and the native built-in browser
// views. Everything it downloads lives in the universal ogcode home
// (~/.ogcode/electron/<version>/…), never in the project directory; OGCODE_HOME
// replaces the ~/.ogcode base and OGCODE_ELECTRON_DIR replaces the whole
// electron directory for tests and isolated installs.
package desktop

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// Version is the pinned Electron release the desktop shell runs on.
	Version = "45.8.2"
	// ReleaseBaseURL is the pinned Electron release download directory.
	ReleaseBaseURL = "https://github.com/electron/electron/releases/download/v" + Version + "/"
)

// asset is one downloaded Electron archive and the SHA-256 pinned for it from
// the release's SHASUMS256.txt.
type asset struct {
	Name   string
	SHA256 string
}

// platformAssets maps "<platform>-<arch>" to its release archive. Only the
// three platform/arch pairs verified against the release are supported.
var platformAssets = map[string]asset{
	"darwin-arm64": {
		Name:   "electron-v45.8.2-darwin-arm64.zip",
		SHA256: "4b70082b29acbb746d1a0d4f20290ca7f988f2c07a29a2082b2b3b88bac79b1e",
	},
	"linux-x64": {
		Name:   "electron-v45.8.2-linux-x64.zip",
		SHA256: "fac4e412c83c71d4fe78c098aba46486db84e76e7511bce28dfe914ee2c737a3",
	},
	"win32-x64": {
		Name:   "electron-v45.8.2-win32-x64.zip",
		SHA256: "995589212d0daceb6e37e828dcc565765c343aba9bf2b7acbc4f912c8b1be3b3",
	},
}

var supportedPlatformList = []string{"darwin-arm64", "linux-x64", "win32-x64"}

// Seams: tests point the downloader at an httptest release server, swap the
// asset table, or pin a platform key.
var (
	releaseBaseURL     = ReleaseBaseURL
	httpClient         = &http.Client{}
	currentPlatformKey = defaultPlatformKey
	pollInterval       = 200 * time.Millisecond
)

func supportedPlatforms() string { return strings.Join(supportedPlatformList, ", ") }

func defaultPlatformKey() (string, error) {
	return platformKeyFor(runtime.GOOS, runtime.GOARCH)
}

// platformKeyFor maps a Go os/arch pair to the Electron release platform name.
func platformKeyFor(goos, goarch string) (string, error) {
	switch {
	case goos == "darwin" && goarch == "arm64":
		return "darwin-arm64", nil
	case goos == "linux" && goarch == "amd64":
		return "linux-x64", nil
	case goos == "windows" && goarch == "amd64":
		return "win32-x64", nil
	}
	return "", fmt.Errorf("unsupported platform %s-%s for the ogcode desktop runtime: supported platforms are %s", goos, goarch, supportedPlatforms())
}

// executableRelativePath is where the Electron binary sits inside the
// extracted runtime directory for a platform key.
func executableRelativePath(platform string) (string, error) {
	switch {
	case strings.HasPrefix(platform, "darwin-"):
		return filepath.Join("Electron.app", "Contents", "MacOS", "Electron"), nil
	case strings.HasPrefix(platform, "linux-"):
		return "electron", nil
	case strings.HasPrefix(platform, "win32-"):
		return "electron.exe", nil
	}
	return "", fmt.Errorf("unsupported platform %q for the ogcode desktop runtime: supported platforms are %s", platform, supportedPlatforms())
}

// ogcodeHome is the universal ogcode home (~/.ogcode). OGCODE_HOME replaces it.
func ogcodeHome() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("OGCODE_HOME")); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	return filepath.Join(home, ".ogcode"), nil
}

// electronBase is the directory holding every Electron version. It defaults to
// ~/.ogcode/electron; OGCODE_ELECTRON_DIR replaces the whole electron dir.
func electronBase() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("OGCODE_ELECTRON_DIR")); dir != "" {
		return dir, nil
	}
	home, err := ogcodeHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "electron"), nil
}

// RuntimeDir returns the extracted Electron runtime directory for this machine:
// <electron base>/<version>/<platform>-<arch>/.
func RuntimeDir() (string, error) {
	key, err := currentPlatformKey()
	if err != nil {
		return "", err
	}
	base, err := electronBase()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, Version, key), nil
}

// AppDir returns the directory holding the embedded desktop shell app files:
// <electron base>/<version>/app/.
func AppDir() (string, error) {
	base, err := electronBase()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, Version, "app"), nil
}

// UserDataDir returns the universal Electron user-data directory: browser
// partitions (cookies, logins, storage) and Electron's own caches live under
// <electron base>/userdata, beside the runtime — never in the project or in the
// OS application-support folder.
func UserDataDir() (string, error) {
	base, err := electronBase()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "userdata"), nil
}

// UserDataDirForProject returns the Electron user-data directory for one
// project's desktop window: <electron base>/userdata-<hash>, where <hash> is
// the first 16 hex chars of the SHA-256 of the canonical project directory.
// Chromium assumes a single process owns a profile, so two `ogcode app`
// windows sharing the universal dir corrupt/reset each other's storage
// (quota DB reset on the second launch); keying by project lets project
// windows coexist while keeping the same project's logins across restarts.
// An empty or unresolvable project falls back to the universal dir.
func UserDataDirForProject(projectDir string) (string, error) {
	base, err := electronBase()
	if err != nil {
		return "", err
	}
	hash := projectProfileHash(projectDir)
	if hash == "" {
		return filepath.Join(base, "userdata"), nil
	}
	return filepath.Join(base, "userdata-"+hash), nil
}

// projectProfileHash canonicalises projectDir (absolute, symlinks resolved
// where possible) and returns a short hash, or "" when no usable directory
// can be identified.
func projectProfileHash(projectDir string) string {
	projectDir = strings.TrimSpace(projectDir)
	if projectDir == "" {
		return ""
	}
	if abs, err := filepath.Abs(projectDir); err == nil {
		projectDir = abs
	}
	if resolved, err := filepath.EvalSymlinks(projectDir); err == nil {
		projectDir = resolved
	}
	projectDir = filepath.Clean(projectDir)
	if projectDir == "" || projectDir == "." {
		return ""
	}
	sum := sha256.Sum256([]byte(projectDir))
	return hex.EncodeToString(sum[:])[:16]
}

// ExecutablePath returns the path of the Electron executable inside RuntimeDir.
func ExecutablePath() (string, error) {
	key, err := currentPlatformKey()
	if err != nil {
		return "", err
	}
	dir, err := RuntimeDir()
	if err != nil {
		return "", err
	}
	rel, err := executableRelativePath(key)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, rel), nil
}

// Available reports whether the Electron executable is already on disk.
func Available() bool {
	exe, err := ExecutablePath()
	if err != nil {
		return false
	}
	st, err := os.Stat(exe)
	return err == nil && !st.IsDir()
}

// Ensure makes the pinned Electron runtime available and returns the path of
// its executable. An existing extraction is returned as-is. Otherwise it
// downloads the platform archive and the release SHASUMS256.txt, verifies the
// archive's SHA-256 against both the pinned value and the SHASUMS line,
// extracts it into a temp directory (preserving mode bits, directories and
// symlinks), and atomically renames it into RuntimeDir. Progress lines are
// passed to progress when non-nil.
func Ensure(ctx context.Context, progress func(string)) (string, error) {
	report := func(line string) {
		if progress != nil {
			progress(line)
		}
	}

	key, err := currentPlatformKey()
	if err != nil {
		return "", err
	}
	a, ok := platformAssets[key]
	if !ok {
		return "", fmt.Errorf("no Electron %s archive is pinned for platform %s", Version, key)
	}
	exe, err := ExecutablePath()
	if err != nil {
		return "", err
	}
	if Available() {
		return exe, nil
	}

	runtimeDir, err := RuntimeDir()
	if err != nil {
		return "", err
	}
	versionDir := filepath.Dir(runtimeDir) // <electron base>/<version>
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		return "", fmt.Errorf("create electron directory %s: %w", versionDir, err)
	}

	unlock, err := acquireLock(ctx, filepath.Join(versionDir, "."+key+".lock"), report)
	if err != nil {
		return "", err
	}
	defer unlock()

	// Another process may have finished the download while we waited.
	if Available() {
		return exe, nil
	}

	workDir, err := os.MkdirTemp(versionDir, ".download-"+key+"-")
	if err != nil {
		return "", fmt.Errorf("create download directory: %w", err)
	}
	defer os.RemoveAll(workDir)

	base := strings.TrimRight(releaseBaseURL, "/")
	report(fmt.Sprintf("Downloading %s…", a.Name))
	zipPath := filepath.Join(workDir, a.Name)
	if err := downloadLargeFile(ctx, base+"/"+a.Name, zipPath, func(pct int) {
		report(fmt.Sprintf("Downloading %s… %d%%", a.Name, pct))
	}); err != nil {
		return "", fmt.Errorf("download %s: %w", a.Name, err)
	}

	sumsPath := filepath.Join(workDir, "SHASUMS256.txt")
	if err := downloadFile(ctx, base+"/SHASUMS256.txt", sumsPath, nil); err != nil {
		return "", fmt.Errorf("download SHASUMS256.txt: %w", err)
	}
	sumsData, err := os.ReadFile(sumsPath)
	if err != nil {
		return "", fmt.Errorf("read SHASUMS256.txt: %w", err)
	}
	if err := verifyAssetSHA256(zipPath, a.Name, a.SHA256, sumsData); err != nil {
		return "", err
	}

	report(fmt.Sprintf("Extracting %s…", a.Name))
	extractDir := filepath.Join(workDir, "extract")
	if err := extractZip(zipPath, extractDir); err != nil {
		return "", fmt.Errorf("extract %s: %w", a.Name, err)
	}
	rel, err := executableRelativePath(key)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(filepath.Join(extractDir, rel)); err != nil || st.IsDir() {
		return "", fmt.Errorf("extracted Electron archive is missing %s", rel)
	}

	if err := os.RemoveAll(runtimeDir); err != nil {
		return "", fmt.Errorf("clear partial runtime %s: %w", runtimeDir, err)
	}
	if err := os.Rename(extractDir, runtimeDir); err != nil {
		return "", fmt.Errorf("install Electron runtime to %s: %w", runtimeDir, err)
	}
	report(fmt.Sprintf("ogcode desktop runtime %s ready", Version))
	return exe, nil
}

// acquireLock takes an exclusive lock on path, waiting for another process's
// download to finish. flock belongs to the open descriptor, so the lock file is
// safe to leave in place: a leftover file never reads as held.
func acquireLock(ctx context.Context, path string, report func(string)) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open download lock %s: %w", path, err)
	}
	announced := false
	for {
		err := tryLockFile(f)
		if err == nil {
			_ = f.Truncate(0)
			_, _ = f.WriteString(fmt.Sprintf("%d\n", os.Getpid()))
			return func() {
				_ = unlockFile(f)
				_ = f.Close()
			}, nil
		}
		if !isLockBusy(err) {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if !announced {
			announced = true
			report("Waiting for another ogcode desktop runtime download to finish…")
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("wait for desktop runtime download lock: %w", ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}

// downloadFile streams rawURL into dest. The request honors ctx; the client has
// no overall timeout because the Electron archive is ~100 MB. onPercent, when
// non-nil and the response carries a length, is called at each 25% step.
func downloadFile(ctx context.Context, rawURL, dest string, onPercent func(int)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("GET %s: unexpected status %s", rawURL, resp.Status)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	var w io.Writer = f
	if onPercent != nil && resp.ContentLength > 0 {
		w = &percentWriter{w: f, total: resp.ContentLength, lastStep: 0, onPercent: onPercent}
	}
	if _, err := io.Copy(w, resp.Body); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

type percentWriter struct {
	w         io.Writer
	total     int64
	written   int64
	lastStep  int
	onPercent func(int)
}

// Range-download tuning. A single Go HTTP/2 stream to the GitHub release CDN
// measured ~100 KB/s on this machine while six range streams together ran at
// ~1.7 MB/s, so archives above rangeMinBytes are fetched in parallel chunks.
const (
	rangeWorkers  = 6
	rangeMinBytes = 8 << 20
)

// downloadLargeFile fetches a large archive using parallel Range requests when
// the server supports them, and falls back to the single-stream downloadFile
// otherwise (small files, plain test servers, mirrors without Range support).
func downloadLargeFile(ctx context.Context, rawURL, dest string, onPercent func(int)) error {
	total, ok := probeRangeTotal(ctx, rawURL)
	if !ok || total < rangeMinBytes {
		return downloadFile(ctx, rawURL, dest, onPercent)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if err := f.Truncate(total); err != nil {
		_ = f.Close()
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	errCh := make(chan error, rangeWorkers)

	var mu sync.Mutex
	var written int64
	var lastStep int
	onChunk := func(n int64) {
		mu.Lock()
		defer mu.Unlock()
		written += n
		for lastStep < 4 {
			next := (lastStep + 1) * 25
			if written*100 < int64(next)*total {
				break
			}
			lastStep++
			if onPercent != nil {
				onPercent(next)
			}
		}
	}

	chunk := (total + rangeWorkers - 1) / rangeWorkers
	for i := 0; i < rangeWorkers; i++ {
		start := int64(i) * chunk
		if start >= total {
			break
		}
		end := start + chunk - 1
		if end >= total {
			end = total - 1
		}
		wg.Add(1)
		go func(start, end int64) {
			defer wg.Done()
			want := end - start + 1
			req, err := http.NewRequestWithContext(runCtx, http.MethodGet, rawURL, nil)
			if err != nil {
				errCh <- err
				cancel()
				return
			}
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
			resp, err := httpClient.Do(req)
			if err != nil {
				errCh <- err
				cancel()
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusPartialContent {
				errCh <- fmt.Errorf("GET %s range %d-%d: unexpected status %s", rawURL, start, end, resp.Status)
				cancel()
				return
			}
			n, err := io.Copy(io.NewOffsetWriter(f, start), io.LimitReader(resp.Body, want))
			if err == nil && n != want {
				err = fmt.Errorf("short range body: got %d of %d bytes", n, want)
			}
			if err != nil {
				errCh <- err
				cancel()
				return
			}
			onChunk(n)
		}(start, end)
	}
	wg.Wait()
	close(errCh)
	if err := <-errCh; err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// probeRangeTotal asks for the first byte (Range: bytes=0-0) and reads the
// total size from Content-Range. ok=false means ranges are unsupported or the
// size is unknown, and the caller should use the single-stream path.
func probeRangeTotal(ctx context.Context, rawURL string) (int64, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, false
	}
	req.Header.Set("Range", "bytes=0-0")
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	if resp.StatusCode != http.StatusPartialContent {
		return 0, false
	}
	cr := resp.Header.Get("Content-Range")
	slash := strings.LastIndex(cr, "/")
	if slash < 0 {
		return 0, false
	}
	total, err := strconv.ParseInt(strings.TrimSpace(cr[slash+1:]), 10, 64)
	if err != nil || total <= 0 {
		return 0, false
	}
	return total, true
}

func (p *percentWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.written += int64(n)
	for p.lastStep < 4 {
		next := (p.lastStep + 1) * 25
		if p.written*100 < int64(next)*p.total {
			break
		}
		p.lastStep++
		if next > 0 {
			p.onPercent(next)
		}
	}
	return n, err
}

// parseSHASums parses a sha256sum-style file ("<hash>  <name>" or
// "<hash> *<name>") into a file-name -> lowercase hash map.
func parseSHASums(data []byte) map[string]string {
	out := map[string]string{}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != sha256.Size*2 {
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			continue
		}
		name := filepath.Base(strings.TrimPrefix(fields[1], "*"))
		if name == "" || name == "." {
			continue
		}
		out[name] = sum
	}
	return out
}

// verifyAssetSHA256 checks the archive's SHA-256 against the matching
// SHASUMS256.txt line and, when pinned is non-empty, against the pinned value.
func verifyAssetSHA256(zipPath, assetName, pinned string, sumsData []byte) error {
	listed, ok := parseSHASums(sumsData)[assetName]
	if !ok {
		return fmt.Errorf("SHASUMS256.txt has no entry for %s", assetName)
	}
	if pinned != "" && listed != strings.ToLower(pinned) {
		return fmt.Errorf("SHASUMS256.txt sha256 for %s is %s, pinned %s", assetName, listed, pinned)
	}
	got, err := fileSHA256(zipPath)
	if err != nil {
		return fmt.Errorf("hash %s: %w", assetName, err)
	}
	if got != listed {
		return fmt.Errorf("sha256 mismatch for %s: downloaded %s, expected %s", assetName, got, listed)
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractZip extracts zipPath into dest, preserving Unix mode bits, directory
// entries and symlinks (the macOS .app bundle relies on all three). Entries
// that would escape dest are rejected.
func extractZip(zipPath, dest string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	root, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}

	type dirMode struct {
		path string
		mode os.FileMode
	}
	var dirs []dirMode

	for _, f := range r.File {
		target := filepath.Join(root, filepath.FromSlash(f.Name))
		if !withinDir(root, target) {
			return fmt.Errorf("zip entry %q escapes the extraction directory", f.Name)
		}
		mode := f.Mode()
		switch {
		case mode&os.ModeSymlink != 0:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			linkTarget, err := readZipEntry(f)
			if err != nil {
				return fmt.Errorf("read symlink %s: %w", f.Name, err)
			}
			_ = os.Remove(target)
			if err := os.Symlink(string(linkTarget), target); err != nil {
				return fmt.Errorf("create symlink %s: %w", target, err)
			}
		case f.FileInfo().IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			dirs = append(dirs, dirMode{path: target, mode: mode.Perm()})
		default:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := writeZipEntry(f, target); err != nil {
				return err
			}
			perm := mode.Perm()
			if perm == 0 {
				perm = 0o644
			}
			if err := os.Chmod(target, perm); err != nil {
				return err
			}
		}
	}
	// Directory modes last and deepest-first, so read-only parents never block
	// their children from being created.
	for i := len(dirs) - 1; i >= 0; i-- {
		if dirs[i].mode != 0 {
			if err := os.Chmod(dirs[i].path, dirs[i].mode); err != nil {
				return err
			}
		}
	}
	return nil
}

func readZipEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, 1<<16))
}

func writeZipEntry(f *zip.File, target string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, rc); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// withinDir reports whether target stays inside root.
func withinDir(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}
