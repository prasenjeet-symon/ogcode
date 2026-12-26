package desktop

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func pinPlatform(t *testing.T, key string) {
	t.Helper()
	old := currentPlatformKey
	currentPlatformKey = func() (string, error) { return key, nil }
	t.Cleanup(func() { currentPlatformKey = old })
}

func pinAssets(t *testing.T, m map[string]asset) {
	t.Helper()
	old := platformAssets
	platformAssets = m
	t.Cleanup(func() { platformAssets = old })
}

func pinReleaseBase(t *testing.T, base string) {
	t.Helper()
	old := releaseBaseURL
	releaseBaseURL = base
	t.Cleanup(func() { releaseBaseURL = old })
}

func pinEmbeddedFiles(t *testing.T, files map[string][]byte) {
	t.Helper()
	old := embeddedFiles
	embeddedFiles = func() map[string][]byte { return files }
	t.Cleanup(func() { embeddedFiles = old })
}

func shaHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type zipEntry struct {
	name string
	mode os.FileMode
	body string
	dir  bool
}

func makeZip(t *testing.T, entries []zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.dir {
			h.SetMode(os.ModeDir | e.mode)
		} else {
			h.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", e.name, err)
		}
		if !e.dir {
			if _, err := w.Write([]byte(e.body)); err != nil {
				t.Fatalf("write zip entry %s: %v", e.name, err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

// fakeRelease serves one asset zip and its SHASUMS256.txt, counting requests.
func fakeRelease(t *testing.T, assetName string, zipData []byte, sums string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + assetName:
			hits.Add(1)
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zipData)
		case "/SHASUMS256.txt":
			hits.Add(1)
			_, _ = w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func TestParseSHASums(t *testing.T) {
	good := strings.Repeat("a", 64)
	other := strings.Repeat("b", 64)
	data := []byte("# comment\n" +
		good + "  electron-v45.8.2.zip\n" +
		other + " *other.zip\n" +
		"not-a-hash  ignored.zip\n" +
		"short line\n" +
		"\n")
	got := parseSHASums(data)
	if len(got) != 2 {
		t.Fatalf("parsed %d entries, want 2: %v", len(got), got)
	}
	if got["electron-v45.8.2.zip"] != good {
		t.Errorf("two-space entry = %q, want %q", got["electron-v45.8.2.zip"], good)
	}
	if got["other.zip"] != other {
		t.Errorf("star entry = %q, want %q", got["other.zip"], other)
	}
}

func TestVerifyAssetSHA256(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "asset.zip")
	body := []byte("electron archive bytes")
	if err := os.WriteFile(zipPath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	good := shaHex(body)
	wrong := shaHex([]byte("different"))
	sums := []byte(fmt.Sprintf("%s *asset.zip\n", good))

	if err := verifyAssetSHA256(zipPath, "asset.zip", good, sums); err != nil {
		t.Fatalf("matching hash rejected: %v", err)
	}
	if err := verifyAssetSHA256(zipPath, "asset.zip", wrong, sums); err == nil {
		t.Fatal("pinned hash mismatch accepted")
	}
	badSums := []byte(fmt.Sprintf("%s *asset.zip\n", wrong))
	if err := verifyAssetSHA256(zipPath, "asset.zip", "", badSums); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("download mismatch error = %v, want sha256 mismatch", err)
	}
	if err := verifyAssetSHA256(zipPath, "asset.zip", good, []byte("")); err == nil {
		t.Fatal("missing SHASUMS entry accepted")
	}
}

func TestExtractZipPreservesModeDirectoriesAndSymlinks(t *testing.T) {
	entryMode := os.FileMode(0o755)
	entries := []zipEntry{
		{name: "bin/", mode: 0o755, dir: true},
		{name: "bin/tool", mode: entryMode, body: "#!/bin/sh\necho hi\n"},
		{name: "share/data.txt", mode: 0o644, body: "hello"},
	}
	if runtime.GOOS != "windows" {
		entries = append(entries, zipEntry{name: "bin/link", mode: os.ModeSymlink | 0o777, body: "tool"})
	}
	zipData := makeZip(t, entries)
	zipPath := filepath.Join(t.TempDir(), "test.zip")
	if err := os.WriteFile(zipPath, zipData, 0o644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "out")
	if err := extractZip(zipPath, dest); err != nil {
		t.Fatalf("extractZip: %v", err)
	}

	toolPath := filepath.Join(dest, "bin", "tool")
	body, err := os.ReadFile(toolPath)
	if err != nil {
		t.Fatalf("read extracted tool: %v", err)
	}
	if string(body) != "#!/bin/sh\necho hi\n" {
		t.Errorf("tool content = %q", body)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "share", "data.txt")); err != nil || string(data) != "hello" {
		t.Errorf("data.txt = %q, %v", data, err)
	}
	if st, err := os.Stat(filepath.Join(dest, "bin")); err != nil || !st.IsDir() {
		t.Errorf("bin directory missing: %v", err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(toolPath)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm()&0o111 == 0 {
			t.Errorf("executable bit lost: mode = %v", st.Mode().Perm())
		}
		link, err := os.Readlink(filepath.Join(dest, "bin", "link"))
		if err != nil {
			t.Fatalf("symlink not preserved: %v", err)
		}
		if link != "tool" {
			t.Errorf("symlink target = %q, want tool", link)
		}
	}
}

func TestExtractZipRejectsTraversal(t *testing.T) {
	zipData := makeZip(t, []zipEntry{{name: "../escape.txt", mode: 0o644, body: "nope"}})
	zipPath := filepath.Join(t.TempDir(), "evil.zip")
	if err := os.WriteFile(zipPath, zipData, 0o644); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	dest := filepath.Join(parent, "out")
	if err := extractZip(zipPath, dest); err == nil {
		t.Fatal("zip traversal accepted")
	}
	if _, err := os.Stat(filepath.Join(parent, "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("escaped file was written: %v", err)
	}
}

func TestPlatformAssetTable(t *testing.T) {
	want := map[string]asset{
		"darwin-arm64": {Name: "electron-v45.8.2-darwin-arm64.zip", SHA256: "4b70082b29acbb746d1a0d4f20290ca7f988f2c07a29a2082b2b3b88bac79b1e"},
		"linux-x64":    {Name: "electron-v45.8.2-linux-x64.zip", SHA256: "fac4e412c83c71d4fe78c098aba46486db84e76e7511bce28dfe914ee2c737a3"},
		"win32-x64":    {Name: "electron-v45.8.2-win32-x64.zip", SHA256: "995589212d0daceb6e37e828dcc565765c343aba9bf2b7acbc4f912c8b1be3b3"},
	}
	if Version != "45.8.2" {
		t.Fatalf("Version = %q, want 45.8.2", Version)
	}
	if len(platformAssets) != len(want) {
		t.Fatalf("asset table has %d entries, want %d", len(platformAssets), len(want))
	}
	for key, w := range want {
		got, ok := platformAssets[key]
		if !ok {
			t.Errorf("missing asset for %s", key)
			continue
		}
		if got != w {
			t.Errorf("asset %s = %+v, want %+v", key, got, w)
		}
	}

	keys := map[[2]string]string{
		{"darwin", "arm64"}:  "darwin-arm64",
		{"linux", "amd64"}:   "linux-x64",
		{"windows", "amd64"}: "win32-x64",
	}
	for in, wantKey := range keys {
		got, err := platformKeyFor(in[0], in[1])
		if err != nil || got != wantKey {
			t.Errorf("platformKeyFor(%s, %s) = %q, %v; want %q", in[0], in[1], got, err, wantKey)
		}
	}
	_, err := platformKeyFor("linux", "arm64")
	if err == nil {
		t.Fatal("unsupported platform accepted")
	}
	for _, name := range []string{"darwin-arm64", "linux-x64", "win32-x64"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("unsupported platform error %q does not name %s", err, name)
		}
	}

	exes := map[string]string{
		"darwin-arm64": filepath.Join("Electron.app", "Contents", "MacOS", "Electron"),
		"linux-x64":    "electron",
		"win32-x64":    "electron.exe",
	}
	for key, wantExe := range exes {
		got, err := executableRelativePath(key)
		if err != nil || got != wantExe {
			t.Errorf("executableRelativePath(%s) = %q, %v; want %q", key, got, err, wantExe)
		}
	}
	if _, err := executableRelativePath("plan9-mips"); err == nil {
		t.Error("unknown platform executable accepted")
	}
}

func TestDesktopPathsAndOverrides(t *testing.T) {
	pinPlatform(t, "darwin-arm64")
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")

	runtimeDir, err := RuntimeDir()
	if err != nil {
		t.Fatal(err)
	}
	wantRuntime := filepath.Join(home, "electron", "45.8.2", "darwin-arm64")
	if runtimeDir != wantRuntime {
		t.Errorf("RuntimeDir = %q, want %q", runtimeDir, wantRuntime)
	}
	appDir, err := AppDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "electron", "45.8.2", "app"); appDir != want {
		t.Errorf("AppDir = %q, want %q", appDir, want)
	}
	exe, err := ExecutablePath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(wantRuntime, "Electron.app", "Contents", "MacOS", "Electron"); exe != want {
		t.Errorf("ExecutablePath = %q, want %q", exe, want)
	}
	if Available() {
		t.Error("Available() true before the executable exists")
	}
	if !strings.HasPrefix(runtimeDir, home+string(filepath.Separator)) {
		t.Errorf("runtime dir %q escapes OGCODE_HOME %q", runtimeDir, home)
	}

	// OGCODE_ELECTRON_DIR replaces the whole electron directory.
	electronDir := filepath.Join(t.TempDir(), "electron-override")
	t.Setenv("OGCODE_ELECTRON_DIR", electronDir)
	runtimeDir, err = RuntimeDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(electronDir, "45.8.2", "darwin-arm64"); runtimeDir != want {
		t.Errorf("RuntimeDir override = %q, want %q", runtimeDir, want)
	}
	appDir, err = AppDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(electronDir, "45.8.2", "app"); appDir != want {
		t.Errorf("AppDir override = %q, want %q", appDir, want)
	}
}

func TestUserDataDirForProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")

	project := t.TempDir()
	first, err := UserDataDirForProject(project)
	if err != nil {
		t.Fatal(err)
	}
	second, err := UserDataDirForProject(project)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Errorf("same project gave %q then %q, want stable", first, second)
	}
	if !strings.HasPrefix(filepath.Base(first), "userdata-") || len(filepath.Base(first)) != len("userdata-")+16 {
		t.Errorf("profile dir = %q, want userdata-<16 hex>", first)
	}
	// A trailing slash / dot segment names the same project.
	if dotted, _ := UserDataDirForProject(project + string(filepath.Separator) + "."); dotted != first {
		t.Errorf("dotted project dir gave %q, want %q", dotted, first)
	}
	// A different project gets a different profile — that is the point:
	// project windows must never share one Chromium profile.
	other, err := UserDataDirForProject(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if other == first {
		t.Errorf("different projects share profile %q", first)
	}
	// No project identified: fall back to the universal profile.
	universal, err := UserDataDir()
	if err != nil {
		t.Fatal(err)
	}
	fallback, err := UserDataDirForProject("")
	if err != nil {
		t.Fatal(err)
	}
	if fallback != universal {
		t.Errorf("empty project gave %q, want universal %q", fallback, universal)
	}
}

func TestEnsureEndToEnd(t *testing.T) {
	pinPlatform(t, "linux-x64")
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")

	zipData := makeZip(t, []zipEntry{
		{name: "electron", mode: 0o755, body: "#!/bin/sh\nexit 0\n"},
		{name: "resources/", mode: 0o755, dir: true},
		{name: "resources/default_app.asar", mode: 0o644, body: "asar"},
	})
	sum := shaHex(zipData)
	const assetName = "electron-v45.8.2-linux-x64.zip"
	srv, hits := fakeRelease(t, assetName, zipData, fmt.Sprintf("%s *%s\n", sum, assetName))
	pinReleaseBase(t, srv.URL)
	pinAssets(t, map[string]asset{
		"linux-x64": {Name: assetName, SHA256: sum},
	})

	var lines []string
	exe, err := Ensure(context.Background(), func(line string) { lines = append(lines, line) })
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	wantExe := filepath.Join(home, "electron", "45.8.2", "linux-x64", "electron")
	if exe != wantExe {
		t.Errorf("Ensure exe = %q, want %q", exe, wantExe)
	}
	if !Available() {
		t.Error("Available() false after Ensure")
	}
	if st, err := os.Stat(exe); err != nil || st.IsDir() {
		t.Fatalf("stat extracted exe: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(home, "electron", "45.8.2", "linux-x64", "resources", "default_app.asar")); err != nil || string(data) != "asar" {
		t.Errorf("extracted resource = %q, %v", data, err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(exe)
		if st.Mode().Perm()&0o111 == 0 {
			t.Errorf("exe is not executable: %v", st.Mode().Perm())
		}
	}
	if hits.Load() != 3 {
		// The range probe (Range: bytes=0-0), the archive itself, and SHASUMS256.txt.
		t.Errorf("release server hits = %d, want 3 (range probe + zip + SHASUMS256.txt)", hits.Load())
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"Downloading " + assetName, "Extracting " + assetName, "ready"} {
		if !strings.Contains(joined, want) {
			t.Errorf("progress lines missing %q:\n%s", want, joined)
		}
	}

	// Already extracted: no network, no progress required.
	before := hits.Load()
	again, err := Ensure(context.Background(), nil)
	if err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	if again != exe {
		t.Errorf("second Ensure exe = %q, want %q", again, exe)
	}
	if hits.Load() != before {
		t.Errorf("second Ensure hit the release server (%d -> %d)", before, hits.Load())
	}

	// No temp download directories left behind.
	versionDir := filepath.Join(home, "electron", "45.8.2")
	entries, err := os.ReadDir(versionDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".download-") {
			t.Errorf("leftover temp dir %s", e.Name())
		}
	}
}

func TestEnsureRejectsSHAMismatchAndCleansUp(t *testing.T) {
	pinPlatform(t, "linux-x64")
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")

	zipData := makeZip(t, []zipEntry{{name: "electron", mode: 0o755, body: "real"}})
	const assetName = "electron-v45.8.2-linux-x64.zip"
	wrong := strings.Repeat("0", 64)
	srv, _ := fakeRelease(t, assetName, zipData, fmt.Sprintf("%s *%s\n", wrong, assetName))
	pinReleaseBase(t, srv.URL)
	// Pinned hash matches the (wrong) SHASUMS line so the download's own hash
	// is what rejects the archive.
	pinAssets(t, map[string]asset{"linux-x64": {Name: assetName, SHA256: wrong}})

	_, err := Ensure(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("Ensure error = %v, want sha256 mismatch", err)
	}
	if Available() {
		t.Error("Available() true after rejected download")
	}
	versionDir := filepath.Join(home, "electron", "45.8.2")
	entries, err := os.ReadDir(versionDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".download-") || e.Name() == "linux-x64" {
			t.Errorf("leftover after failed Ensure: %s", e.Name())
		}
	}

	// SHASUMS disagreeing with the pinned table is rejected too.
	sum := shaHex(zipData)
	srv2, _ := fakeRelease(t, assetName, zipData, fmt.Sprintf("%s *%s\n", wrong, assetName))
	pinReleaseBase(t, srv2.URL)
	pinAssets(t, map[string]asset{"linux-x64": {Name: assetName, SHA256: sum}})
	if _, err := Ensure(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("pinned mismatch error = %v, want pinned", err)
	}
}

func TestEnsureWaitsForDownloadLock(t *testing.T) {
	pinPlatform(t, "linux-x64")
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")
	oldPoll := pollInterval
	pollInterval = 10 * time.Millisecond
	t.Cleanup(func() { pollInterval = oldPoll })

	versionDir := filepath.Join(home, "electron", "45.8.2")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(versionDir, ".linux-x64.lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := tryLockFile(lockFile); err != nil {
		t.Fatalf("take lock: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	var sawWaiting atomic.Bool
	_, err = Ensure(ctx, func(line string) {
		if strings.Contains(line, "Waiting") {
			sawWaiting.Store(true)
		}
	})
	if err == nil {
		t.Fatal("Ensure succeeded while the lock was held")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Ensure error = %v, want context deadline", err)
	}
	if !sawWaiting.Load() {
		t.Error("progress did not report waiting for the download lock")
	}

	if err := unlockFile(lockFile); err != nil {
		t.Fatal(err)
	}
	_ = lockFile.Close()

	// Once the lock is released, Ensure proceeds.
	zipData := makeZip(t, []zipEntry{{name: "electron", mode: 0o755, body: "ok"}})
	const assetName = "electron-v45.8.2-linux-x64.zip"
	sum := shaHex(zipData)
	srv, _ := fakeRelease(t, assetName, zipData, fmt.Sprintf("%s *%s\n", sum, assetName))
	pinReleaseBase(t, srv.URL)
	pinAssets(t, map[string]asset{"linux-x64": {Name: assetName, SHA256: sum}})
	if _, err := Ensure(context.Background(), nil); err != nil {
		t.Fatalf("Ensure after unlock: %v", err)
	}
	if !Available() {
		t.Error("Available() false after Ensure succeeded")
	}
}

func TestEnsureAlreadyPresentSkipsServer(t *testing.T) {
	pinPlatform(t, "linux-x64")
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")

	exe, err := ExecutablePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("fake electron"), 0o755); err != nil {
		t.Fatal(err)
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	defer srv.Close()
	pinReleaseBase(t, srv.URL)

	got, err := Ensure(context.Background(), func(string) { t.Error("progress called for an already-present runtime") })
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if got != exe {
		t.Errorf("Ensure exe = %q, want %q", got, exe)
	}
	if hits.Load() != 0 {
		t.Errorf("server hit %d times for an already-present runtime", hits.Load())
	}
}

func TestSyncAppWritesEmbeddedFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")
	pinEmbeddedFiles(t, map[string][]byte{
		"main.js":      []byte("main-v1"),
		"preload.js":   []byte("preload-v1"),
		"package.json": []byte(`{"name":"ogcode-desktop"}`),
	})
	if err := SyncApp(); err != nil {
		t.Fatalf("SyncApp: %v", err)
	}
	appDir, err := AppDir()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"main.js":      "main-v1",
		"preload.js":   "preload-v1",
		"package.json": `{"name":"ogcode-desktop"}`,
	} {
		data, err := os.ReadFile(filepath.Join(appDir, name))
		if err != nil || string(data) != want {
			t.Errorf("%s = %q, %v; want %q", name, data, err, want)
		}
	}

	// A second SyncApp rewrites stale files.
	pinEmbeddedFiles(t, map[string][]byte{"main.js": []byte("main-v2")})
	if err := SyncApp(); err != nil {
		t.Fatalf("second SyncApp: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(appDir, "main.js")); err != nil || string(data) != "main-v2" {
		t.Errorf("main.js after rewrite = %q, %v", data, err)
	}

	// Path traversal in an embedded name is refused.
	pinEmbeddedFiles(t, map[string][]byte{"../escape.js": []byte("bad")})
	if err := SyncApp(); err == nil {
		t.Error("SyncApp accepted an embedded name escaping AppDir")
	}
}

func TestWaitControl(t *testing.T) {
	oldPoll := controlPollInterval
	controlPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { controlPollInterval = oldPoll })

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"ok":false}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"version":"45.8.2"}`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := WaitControl(ctx, srv.URL+"/"); err != nil {
		t.Fatalf("WaitControl: %v", err)
	}
	if calls.Load() < 3 {
		t.Errorf("health calls = %d, want >= 3 (retried until ok)", calls.Load())
	}

	// Never healthy: times out with a clear error.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"ok":false}`))
	}))
	defer bad.Close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel2()
	err := WaitControl(ctx2, bad.URL)
	if err == nil || !strings.Contains(err.Error(), "did not become ready") {
		t.Fatalf("WaitControl timeout error = %v", err)
	}
}

func TestStartLaunchesWithPinnedArgs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell script as a stand-in Electron binary")
	}
	pinPlatform(t, "linux-x64")
	if runtime.GOOS == "darwin" {
		// On macOS the launcher clones the shared runtime bundle into a
		// per-project bundle, so pin the real platform and lay out a stand-in
		// Electron.app there; elsewhere the shared binary runs directly.
		pinPlatform(t, "darwin-arm64")
	}
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")
	pinEmbeddedFiles(t, map[string][]byte{
		"main.js":          []byte("main"),
		"assets/icon.png":  brandIconPNG(t),
		"assets/icon.icns": []byte("BRAND-ICNS"),
	})

	exe, err := ExecutablePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		contents := filepath.Dir(filepath.Dir(exe))
		if err := os.MkdirAll(filepath.Join(contents, "Resources"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(electronInfoPlist), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(contents, "Resources", "ogcode.icns"), []byte("brand"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ARGS_OUT\"\nexit 0\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	argsOut := filepath.Join(t.TempDir(), "args.txt")
	projectDir := t.TempDir()
	proc, err := Start(context.Background(), LaunchOptions{
		URL:         "http://127.0.0.1:9595",
		ControlPort: 43210,
		ProjectDir:  projectDir,
		ExtraEnv:    []string{"ARGS_OUT=" + argsOut},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if proc.PID() <= 0 {
		t.Errorf("PID = %d, want > 0", proc.PID())
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	data, err := os.ReadFile(argsOut)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	appDir, err := AppDir()
	if err != nil {
		t.Fatal(err)
	}
	userDataDir, err := UserDataDirForProject(projectDir)
	if err != nil {
		t.Fatal(err)
	}
	assetsDir, err := ProjectAssetsDir(projectDir)
	if err != nil {
		t.Fatal(err)
	}
	wantExe := strings.Join([]string{
		appDir,
		"--ogcode-url=http://127.0.0.1:9595",
		"--ogcode-control-port=43210",
		"--ogcode-user-data=" + userDataDir,
		"--ogcode-project-name=" + filepath.Base(projectDir),
		"--ogcode-project-id=" + ProjectID(projectDir),
		"--ogcode-project-color=" + ProjectColor(projectDir, ""),
		"--ogcode-icon-png=" + filepath.Join(assetsDir, "icon.png"),
		"--ogcode-icon-icns=" + filepath.Join(assetsDir, "icon.icns"),
		"--ogcode-icon-ico=" + filepath.Join(assetsDir, "icon.ico"),
	}, "\n") + "\n"
	if string(data) != wantExe {
		t.Errorf("electron args =\n%s\nwant\n%s", data, wantExe)
	}
	// The per-project icon set was rendered before launch.
	for _, name := range []string{"icon.png", "icon.icns", "icon.ico"} {
		if st, err := os.Stat(filepath.Join(assetsDir, name)); err != nil || st.Size() == 0 {
			t.Errorf("project icon %s missing or empty: %v", name, err)
		}
	}
	// The embedded app files were synced before launch.
	if _, err := os.Stat(filepath.Join(appDir, "main.js")); err != nil {
		t.Errorf("app files not synced before launch: %v", err)
	}
}

// TestStartFallsBackToSharedIdentityWithoutIcon pins that a missing embedded
// master icon (or any other identity failure) never blocks launch: the shell
// still starts with the shared ogcode identity arguments only.
func TestStartFallsBackToSharedIdentityWithoutIcon(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell script as a stand-in Electron binary")
	}
	pinPlatform(t, "linux-x64")
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")
	pinEmbeddedFiles(t, map[string][]byte{"main.js": []byte("main")})

	exe, err := ExecutablePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ARGS_OUT\"\nexit 0\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	argsOut := filepath.Join(t.TempDir(), "args.txt")
	projectDir := t.TempDir()
	proc, err := Start(context.Background(), LaunchOptions{
		URL:         "http://127.0.0.1:9595",
		ControlPort: 43210,
		ProjectDir:  projectDir,
		ExtraEnv:    []string{"ARGS_OUT=" + argsOut},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	data, err := os.ReadFile(argsOut)
	if err != nil {
		t.Fatal(err)
	}
	appDir, _ := AppDir()
	userDataDir, _ := UserDataDirForProject(projectDir)
	want := strings.Join([]string{
		appDir,
		"--ogcode-url=http://127.0.0.1:9595",
		"--ogcode-control-port=43210",
		"--ogcode-user-data=" + userDataDir,
	}, "\n") + "\n"
	if string(data) != want {
		t.Errorf("electron args =\n%s\nwant shared-identity args\n%s", data, want)
	}
}

func TestStartMissingRuntime(t *testing.T) {
	pinPlatform(t, "linux-x64")
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")
	pinEmbeddedFiles(t, map[string][]byte{"main.js": []byte("main")})
	_, err := Start(context.Background(), LaunchOptions{URL: "http://127.0.0.1:9595", ControlPort: 1234})
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("Start error = %v, want not installed", err)
	}
}

// TestDesktopRuntimeDownload is the gated live download of the real pinned
// Electron release. It never runs unless OGCODE_DESKTOP_RUNTIME_DOWNLOAD=1.
func TestDesktopRuntimeDownload(t *testing.T) {
	if os.Getenv("OGCODE_DESKTOP_RUNTIME_DOWNLOAD") != "1" {
		t.Skip("set OGCODE_DESKTOP_RUNTIME_DOWNLOAD=1 to download the real Electron runtime")
	}
	if _, err := defaultPlatformKey(); err != nil {
		t.Skipf("unsupported platform: %v", err)
	}
	t.Setenv("OGCODE_HOME", t.TempDir())
	t.Setenv("OGCODE_ELECTRON_DIR", "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	exe, err := Ensure(ctx, func(line string) { t.Log(line) })
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatalf("downloaded executable missing: %v", err)
	}
	if !Available() {
		t.Fatal("Available() false after live Ensure")
	}
}
