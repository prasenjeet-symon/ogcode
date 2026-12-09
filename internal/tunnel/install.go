// The cross-platform cloudflared installer behind `ogcode tunnel install`.
//
// End users arrive with no cloudflared and no package manager assumed, so
// ogcode downloads Cloudflare's own release binary for the host OS/arch
// (https://github.com/cloudflare/cloudflared/releases) into a managed,
// per-user location — ~/.ogcode/tunnel/bin/cloudflared[.exe] — the same
// machine-local state tree the rest of the tunnel feature uses. No sudo, no
// system dirs, no admin rights on any OS.
//
// Resolution order (CloudflaredPath): $OGCODE_CLOUDFLARED, then PATH (a
// system install always wins — existing machines keep their brew/apt
// cloudflared untouched), then the managed copy. Installing never replaces
// a system binary; --force only re-downloads the managed copy.
package tunnel

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// releasesAPI answers "which version is latest" and carries each asset's
// published sha256 digest. A variable so tests point it at a stub server.
var releasesAPI = "https://api.github.com/repos/cloudflare/cloudflared/releases"

// downloadBase is where release assets hang off a resolved tag. A variable
// for the same reason; in tests both point at one httptest server.
var downloadBase = "https://github.com/cloudflare/cloudflared/releases/download"

// httpClient fetches release metadata and binaries. A variable so tests can
// swap transports; the default allows redirects (the CDN hop) and generous
// time for a ~20–55 MB binary on a slow link.
var installerClient = &http.Client{Timeout: 10 * time.Minute}

// binaryName is the managed binary's file name on this OS.
func binaryName() string {
	if runtime.GOOS == "windows" {
		return "cloudflared.exe"
	}
	return "cloudflared"
}

// ManagedBinPath is where `ogcode tunnel install` puts cloudflared:
// <tunnelDir>/bin/<binaryName>. Exported so `ogcode tunnel status` can show
// it and tests can assert on it.
func ManagedBinPath() string {
	return filepath.Join(tunnelDir(), "bin", binaryName())
}

// InstallInfo describes one install (or the already-installed managed copy).
type InstallInfo struct {
	Path    string // managed binary path that was written (or already there)
	Version string // cloudflared version, e.g. "2026.12.0"
	URL     string // download URL it came from ("" when already installed)
	SHA256  string // verified SHA-256 of the downloaded asset ("" when unavailable)
	Reused  bool   // true when an existing managed copy was kept
}

// assetFor maps a GOOS/GOARCH pair to Cloudflare's release asset name and
// whether that asset is a .tgz wrapping the binary (darwin) or the bare
// binary (linux/windows). The pkg/msi/deb/rpm/fips variants are deliberately
// not used: they need an OS installer and usually admin rights — exactly
// what a per-user managed install avoids.
func assetFor(goos, goarch string) (name string, tgz bool, ok bool) {
	switch goos {
	case "darwin":
		switch goarch {
		case "amd64":
			return "cloudflared-darwin-amd64.tgz", true, true
		case "arm64":
			return "cloudflared-darwin-arm64.tgz", true, true
		}
	case "linux":
		switch goarch {
		case "amd64":
			return "cloudflared-linux-amd64", false, true
		case "arm64":
			return "cloudflared-linux-arm64", false, true
		case "arm":
			return "cloudflared-linux-arm", false, true
		case "386":
			return "cloudflared-linux-386", false, true
		}
	case "windows":
		switch goarch {
		case "amd64":
			return "cloudflared-windows-amd64.exe", false, true
		case "386":
			return "cloudflared-windows-386.exe", false, true
		}
	}
	return "", false, false
}

// AssetName is assetFor for the running host — exported for status output
// and tests.
func AssetName() (string, bool) {
	name, _, ok := assetFor(runtime.GOOS, runtime.GOARCH)
	return name, ok
}

// githubRelease is the slice of the GitHub releases API install needs: the
// tag and each asset's name + digest ("sha256:<hex>").
type githubRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name   string `json:"name"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

// fetchRelease resolves version ("" = latest) through the releases API and
// returns the release plus the wanted asset's published digest ("" when the
// API carries none).
func fetchRelease(ctx context.Context, version, asset string) (githubRelease, string, error) {
	url := releasesAPI + "/latest"
	if strings.TrimSpace(version) != "" {
		url = releasesAPI + "/tags/" + strings.TrimSpace(version)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return githubRelease{}, "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ogcode-tunnel-install")
	resp, err := installerClient.Do(req)
	if err != nil {
		return githubRelease{}, "", fmt.Errorf("tunnel: look up cloudflared release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return githubRelease{}, "", fmt.Errorf("tunnel: look up cloudflared release: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var rel githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return githubRelease{}, "", fmt.Errorf("tunnel: parse cloudflared release: %w", err)
	}
	for _, a := range rel.Assets {
		if a.Name == asset {
			return rel, strings.TrimPrefix(a.Digest, "sha256:"), nil
		}
	}
	return githubRelease{}, "", fmt.Errorf("tunnel: cloudflared release %s has no %s asset", rel.TagName, asset)
}

// InstallOptions steers Install.
type InstallOptions struct {
	Version string // release tag, e.g. "2026.12.0"; "" = latest
	Force   bool   // re-download even when a managed copy already exists
	Stdout  io.Writer
}

// Install downloads the cloudflared release binary for this host into the
// managed bin dir and returns what landed. An existing managed copy is kept
// unless Force — its version line is read back so callers can report it
// without another download. The write is temp-file + rename (writeFileAtomic
// semantics, but streaming: the binary is up to ~55 MB and never needs to
// sit whole in memory), so a failed or interrupted download never clobbers
// a working managed copy.
func Install(ctx context.Context, opts InstallOptions) (InstallInfo, error) {
	asset, tgz, ok := assetFor(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return InstallInfo{}, fmt.Errorf("tunnel: no prebuilt cloudflared for %s/%s — install manually from https://github.com/cloudflare/cloudflared/releases", runtime.GOOS, runtime.GOARCH)
	}
	dest := ManagedBinPath()
	if !opts.Force {
		if _, err := os.Stat(dest); err == nil {
			return InstallInfo{Path: dest, Version: BinaryVersion(ctx, dest), Reused: true}, nil
		}
	}

	rel, wantDigest, err := fetchRelease(ctx, opts.Version, asset)
	if err != nil {
		return InstallInfo{}, err
	}
	if rel.TagName == "" {
		return InstallInfo{}, errors.New("tunnel: cloudflared release lookup returned no version tag")
	}
	url := downloadBase + "/" + rel.TagName + "/" + asset

	logf := func(format string, args ...any) {
		if opts.Stdout != nil {
			fmt.Fprintf(opts.Stdout, format+"\n", args...)
		}
	}
	logf("Downloading cloudflared %s for %s/%s (%s)…", rel.TagName, runtime.GOOS, runtime.GOARCH, asset)

	sum, err := downloadAsset(ctx, url, dest, tgz)
	if err != nil {
		return InstallInfo{}, err
	}
	if wantDigest != "" && !strings.EqualFold(sum, wantDigest) {
		_ = os.Remove(dest)
		return InstallInfo{}, fmt.Errorf("tunnel: downloaded cloudflared %s does not match its published SHA-256 (got %s, want %s) — refusing to install it", rel.TagName, sum, wantDigest)
	}
	if wantDigest == "" {
		logf("Note: no published SHA-256 for this asset; download checksum unverified.")
	}
	if runtime.GOOS == "darwin" {
		clearQuarantine(dest)
	}
	version := BinaryVersion(ctx, dest)
	if version == "" {
		logf("Installed %s (version check could not run it — try `%s --version`)", dest, dest)
	} else {
		logf("Installed cloudflared %s at %s", version, dest)
	}
	return InstallInfo{Path: dest, Version: version, URL: url, SHA256: sum}, nil
}

// downloadAsset streams url to dest (via a temp file in the same dir, then
// rename), hashing what arrives. A .tgz asset is untarred on the fly and
// only its `cloudflared` entry is kept. Returns the SHA-256 of the asset
// bytes as downloaded (for the darwin .tgz that is the tarball's digest,
// which is what GitHub publishes).
func downloadAsset(ctx context.Context, url, dest string, tgz bool) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "ogcode-tunnel-install")
	resp, err := installerClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("tunnel: download cloudflared: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("tunnel: download cloudflared: %s", resp.Status)
	}

	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("tunnel: create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".cloudflared.install-*")
	if err != nil {
		return "", fmt.Errorf("tunnel: create install temp file: %w", err)
	}
	tmpName := tmp.Name()
	abandon := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	hasher := sha256.New()
	src := io.TeeReader(resp.Body, hasher)
	if tgz {
		err = extractTgz(src, tmp)
	} else {
		_, err = io.Copy(tmp, src)
	}
	if err != nil {
		abandon()
		return "", fmt.Errorf("tunnel: download cloudflared: %w", err)
	}
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(0o755); err != nil {
			abandon()
			return "", fmt.Errorf("tunnel: chmod cloudflared: %w", err)
		}
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", fmt.Errorf("tunnel: close install temp file: %w", err)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		_ = os.Remove(tmpName)
		return "", fmt.Errorf("tunnel: install cloudflared to %s: %w", dest, err)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// extractTgz copies the `cloudflared` entry of a gzipped tar stream to w.
func extractTgz(r io.Reader, w io.Writer) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return errors.New("no cloudflared binary found in the darwin tarball")
		}
		if err != nil {
			return err
		}
		name := filepath.Base(hdr.Name)
		if hdr.Typeflag == tar.TypeReg && (name == "cloudflared" || name == "cloudflared.exe") {
			_, err := io.Copy(w, tr)
			return err
		}
	}
}

// clearQuarantine drops the macOS quarantine flag a downloaded binary
// inherits, so Gatekeeper does not kill it on first run ("damaged and can't
// be opened" for unsigned downloads). Best-effort: the file still runs
// where xattr is absent.
func clearQuarantine(path string) {
	_ = exec.Command("xattr", "-dr", "com.apple.quarantine", path).Run()
}

// BinaryVersion runs `<bin> --version` and returns the version token
// ("2026.12.0"), or "" when the binary cannot be run or its output is not
// recognised. cloudflared prints e.g.
// "cloudflared version 2026.12.0 (built 2026-12-03T14:32:29Z)".
func BinaryVersion(ctx context.Context, bin string) string {
	out, err := exec.CommandContext(ctx, bin, "--version").CombinedOutput()
	if err != nil {
		return ""
	}
	fields := strings.Fields(string(out))
	for i, f := range fields {
		if f == "version" && i+1 < len(fields) {
			return fields[i+1]
		}
	}
	return ""
}

// ManagedInstalled reports whether a managed copy exists, and its version
// when it can be run.
func ManagedInstalled(ctx context.Context) (path, version string, ok bool) {
	path = ManagedBinPath()
	if _, err := os.Stat(path); err != nil {
		return path, "", false
	}
	return path, BinaryVersion(ctx, path), true
}
