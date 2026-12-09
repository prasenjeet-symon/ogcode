package tunnel

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeBinary is what the stub "cloudflared" does when run: print the
// version line the real one prints. Written as a shell script on unix; the
// windows test path is never exercised here (CI windows would need a .cmd).
const fakeBinary = "#!/bin/sh\necho 'cloudflared version 2099.1.2 (built 2099-01-01T00:00:00Z)'\n"

func TestAssetForTable(t *testing.T) {
	cases := []struct {
		goos, goarch, want string
		tgz, ok            bool
	}{
		{"darwin", "amd64", "cloudflared-darwin-amd64.tgz", true, true},
		{"darwin", "arm64", "cloudflared-darwin-arm64.tgz", true, true},
		{"linux", "amd64", "cloudflared-linux-amd64", false, true},
		{"linux", "arm64", "cloudflared-linux-arm64", false, true},
		{"linux", "arm", "cloudflared-linux-arm", false, true},
		{"linux", "386", "cloudflared-linux-386", false, true},
		{"windows", "amd64", "cloudflared-windows-amd64.exe", false, true},
		{"windows", "386", "cloudflared-windows-386.exe", false, true},
		{"windows", "arm64", "", false, false}, // Cloudflare ships no windows/arm64 binary
		{"linux", "riscv64", "", false, false}, // nor a riscv64 one
		{"freebsd", "amd64", "", false, false}, // nor freebsd
		{"darwin", "386", "", false, false},    // nor 32-bit macOS (long gone)
	}
	for _, c := range cases {
		name, tgz, ok := assetFor(c.goos, c.goarch)
		if name != c.want || tgz != c.tgz || ok != c.ok {
			t.Errorf("assetFor(%q,%q) = (%q,%v,%v), want (%q,%v,%v)", c.goos, c.goarch, name, tgz, ok, c.want, c.tgz, c.ok)
		}
	}
}

// makeTgz wraps payload in a tar.gz holding a single `cloudflared` entry,
// the shape of Cloudflare's darwin assets.
func makeTgz(t *testing.T, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "cloudflared", Mode: 0o755, Size: int64(len(payload))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// stubCloudflare serves a one-version release catalogue on both the API
// base and the download base: /latest and /tags/<tag> answer the release
// JSON (with the asset's real digest), /download/<tag>/<asset> answers the
// asset bytes. It serves the asset for THIS host, whatever the test runs on.
func stubCloudflare(t *testing.T, payload []byte, tgzPayload bool) (apiBase, dlBase string) {
	t.Helper()
	asset, _, ok := assetFor(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skipf("no cloudflared asset for %s/%s on this host", runtime.GOOS, runtime.GOARCH)
	}
	body := payload
	if tgzPayload {
		body = makeTgz(t, payload)
	}
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	const tag = "2099.1.2"

	mux := http.NewServeMux()
	release := map[string]any{
		"tag_name": tag,
		"assets": []map[string]any{
			{"name": asset, "digest": "sha256:" + digest},
			{"name": "cloudflared-linux-amd64", "digest": "sha256:00"},
		},
	}
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(release)
	})
	mux.HandleFunc("/tags/", func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.URL.Path, "/tags/")
		if got != tag {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(release)
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/download/"), "/")
		if len(parts) != 2 || parts[0] != tag || parts[1] != asset {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL, srv.URL + "/download"
}

func pointInstallerAt(t *testing.T, apiBase, dlBase string) {
	t.Helper()
	releasesAPI = apiBase
	downloadBase = dlBase
	installerClient = &http.Client{}
}

func TestInstallDownloadsVerifiesAndReuses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake binary is a shell script; windows asset mapping is covered by TestAssetForTable")
	}
	useTempTunnelDir(t)
	apiBase, dlBase := stubCloudflare(t, []byte(fakeBinary), runtime.GOOS == "darwin")
	pointInstallerAt(t, apiBase, dlBase)

	info, err := Install(context.Background(), InstallOptions{})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if info.Reused || info.Version != "2099.1.2" {
		t.Fatalf("Install info = %+v, want fresh 2099.1.2", info)
	}
	if info.Path != ManagedBinPath() {
		t.Fatalf("Path = %q, want managed %q", info.Path, ManagedBinPath())
	}
	got, err := os.ReadFile(info.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != fakeBinary {
		t.Fatalf("installed bytes = %q, want the fake binary", got)
	}
	if st, err := os.Stat(info.Path); err != nil || st.Mode().Perm()&0o100 == 0 {
		t.Fatalf("installed binary not executable: %v", err)
	}
	if info.SHA256 == "" {
		t.Fatal("Install returned no SHA-256")
	}

	// Second call reuses without downloading (server would still answer,
	// so Reused + empty URL is the proof).
	again, err := Install(context.Background(), InstallOptions{})
	if err != nil {
		t.Fatalf("Install again: %v", err)
	}
	if !again.Reused || again.URL != "" || again.Version != "2099.1.2" {
		t.Fatalf("second Install = %+v, want reuse of 2099.1.2", again)
	}

	// Pinned version resolves through /tags/<tag>.
	pinned, err := Install(context.Background(), InstallOptions{Version: "2099.1.2", Force: true})
	if err != nil {
		t.Fatalf("Install pinned: %v", err)
	}
	if pinned.Reused || !strings.Contains(pinned.URL, "/2099.1.2/") {
		t.Fatalf("pinned Install = %+v", pinned)
	}
	if _, err := Install(context.Background(), InstallOptions{Version: "1900.0.0", Force: true}); err == nil {
		t.Fatal("Install of a nonexistent tag succeeded")
	}
}

func TestInstallRejectsDigestMismatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake binary is a shell script")
	}
	useTempTunnelDir(t)
	apiBase, dlBase := stubCloudflare(t, []byte(fakeBinary), runtime.GOOS == "darwin")
	// Corrupt the advertised digest: the download must be refused and no
	// managed copy left behind.
	releasesAPI = apiBase
	downloadBase = dlBase
	installerClient = &http.Client{Transport: corruptDigestTransport{base: apiBase}}

	if _, err := Install(context.Background(), InstallOptions{}); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("Install with lying digest = %v, want SHA-256 refusal", err)
	}
	if _, err := os.Stat(ManagedBinPath()); !os.IsNotExist(err) {
		t.Fatalf("managed copy left behind after digest refusal (stat err = %v)", err)
	}
}

// corruptDigestTransport rewrites the advertised asset digest to zeroes on
// its way through, simulating a tampered/mismatched release payload.
type corruptDigestTransport struct{ base string }

func (c corruptDigestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err != nil || !strings.HasSuffix(r.URL.Path, "/latest") {
		return resp, err
	}
	defer resp.Body.Close()
	var rel map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, err
	}
	if assets, ok := rel["assets"].([]any); ok {
		for _, a := range assets {
			if m, ok := a.(map[string]any); ok {
				m["digest"] = "sha256:" + strings.Repeat("0", 64)
			}
		}
	}
	body := new(bytes.Buffer)
	if err := json.NewEncoder(body).Encode(rel); err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(body)
	resp.ContentLength = int64(body.Len())
	return resp, nil
}

func TestManagedInstalledAndBinaryVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake binary is a shell script")
	}
	useTempTunnelDir(t)
	if _, _, ok := ManagedInstalled(context.Background()); ok {
		t.Fatal("ManagedInstalled on an empty tunnel dir reported a copy")
	}
	p := ManagedBinPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(fakeBinary), 0o755); err != nil {
		t.Fatal(err)
	}
	path, version, ok := ManagedInstalled(context.Background())
	if !ok || path != p || version != "2099.1.2" {
		t.Fatalf("ManagedInstalled = (%q,%q,%v), want (%q,2099.1.2,true)", path, version, ok, p)
	}
	if v := BinaryVersion(context.Background(), fmt.Sprintf("%s-nonexistent", p)); v != "" {
		t.Fatalf("BinaryVersion of a missing binary = %q, want empty", v)
	}
}
