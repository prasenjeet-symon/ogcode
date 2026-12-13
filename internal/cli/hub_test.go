package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/hub"
)

// hubInfoForTest builds the hub.Info hubRequest dials from an httptest
// server's loopback URL, so the tests stub the hub themselves and never
// depend on a real one being installed or running.
func hubInfoForTest(t *testing.T, srv *httptest.Server, key string) hub.Info {
	t.Helper()
	port, err := strconv.Atoi(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	if err != nil {
		t.Fatalf("parse test server port from %q: %v", srv.URL, err)
	}
	return hub.Info{Port: port, Key: key}
}

func TestHubRequestSendsBearerHeaderAndDecodes(t *testing.T) {
	type seen struct {
		authorization, path, rawQuery string
	}
	seenCh := make(chan seen, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCh <- seen{r.Header.Get("Authorization"), r.URL.Path, r.URL.RawQuery}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true,"servers":[{"server":"s1","project":"alpha","dir":"/tmp/alpha","port":4100,"status":"ready","version":"1.2.3"}]}`)
	}))
	defer srv.Close()

	info := hubInfoForTest(t, srv, "test-key-123")
	var status hubStatus
	if err := hubRequest(context.Background(), info, http.MethodGet, "/api/hub/status", &status); err != nil {
		t.Fatalf("hubRequest status: %v", err)
	}
	got := <-seenCh
	if got.authorization != "Bearer test-key-123" {
		t.Errorf("Authorization = %q, want %q", got.authorization, "Bearer test-key-123")
	}
	if got.path != "/api/hub/status" {
		t.Errorf("path = %q, want /api/hub/status", got.path)
	}
	if strings.Contains(got.rawQuery, "key=") {
		t.Errorf("raw query %q must not carry the key; it rides in the Authorization header", got.rawQuery)
	}
	if !status.Ok || len(status.Servers) != 1 {
		t.Fatalf("decoded status = %+v, want ok with one server", status)
	}
	if s := status.Servers[0]; s.Project != "alpha" || s.Port != 4100 || s.Status != "ready" || s.Version != "1.2.3" {
		t.Errorf("decoded server = %+v, want alpha/4100/ready/1.2.3", s)
	}

	// Rotate keeps its ?action=rotate query; only the key moves to the header.
	if err := hubRequest(context.Background(), info, http.MethodPost, "/api/hub/key?action=rotate", nil); err != nil {
		t.Fatalf("hubRequest rotate: %v", err)
	}
	got = <-seenCh
	if got.authorization != "Bearer test-key-123" {
		t.Errorf("rotate Authorization = %q, want the Bearer header too", got.authorization)
	}
	if got.rawQuery != "action=rotate" {
		t.Errorf("rotate raw query = %q, want action=rotate (no key=)", got.rawQuery)
	}
}

func TestHubRequestNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"error":"bad key"}`)
	}))
	defer srv.Close()

	err := hubRequest(context.Background(), hubInfoForTest(t, srv, "wrong-key"), http.MethodGet, "/api/hub/status", nil)
	if err == nil {
		t.Fatal("hubRequest against a 403 hub returned nil error")
	}
	if !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "bad key") {
		t.Errorf("error = %q, want it to name the 403 status and the hub's reply", err)
	}
}

func TestHubRequestDecodeIsBounded(t *testing.T) {
	// A reply larger than the 4MiB decode bound must fail, not be read whole.
	payload := `{"ok":true,"servers":[{"project":"` + strings.Repeat("a", 5<<20) + `"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, payload)
	}))
	defer srv.Close()

	var status hubStatus
	if err := hubRequest(context.Background(), hubInfoForTest(t, srv, "test-key-123"), http.MethodGet, "/api/hub/status", &status); err == nil {
		t.Fatal("hubRequest decoded a >4MiB reply without error; the decode bound is missing")
	}
}

func writeLogLines(t *testing.T, path string, n int) {
	t.Helper()
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line-%d\n", i)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write log fixture: %v", err)
	}
}

func TestTailFileLastN(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.log")
	writeLogLines(t, path, 10)

	var buf bytes.Buffer
	if err := tailFile(path, 3, &buf); err != nil {
		t.Fatalf("tailFile: %v", err)
	}
	if want := "line-8\nline-9\nline-10\n"; buf.String() != want {
		t.Errorf("tailFile(3) = %q, want %q", buf.String(), want)
	}

	// Asking for more lines than the file holds yields the whole file.
	buf.Reset()
	if err := tailFile(path, 50, &buf); err != nil {
		t.Fatalf("tailFile over-ask: %v", err)
	}
	var wantAll strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&wantAll, "line-%d\n", i)
	}
	if buf.String() != wantAll.String() {
		t.Errorf("tailFile(50) = %q, want the whole file %q", buf.String(), wantAll.String())
	}
}

func TestTailFileMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.log")
	var buf bytes.Buffer
	if err := tailFile(path, 50, &buf); err != nil {
		t.Fatalf("tailFile on a missing log must not be an error: %v", err)
	}
	if want := fmt.Sprintf("No hub log yet at %s.\n", path); buf.String() != want {
		t.Errorf("tailFile missing = %q, want %q", buf.String(), want)
	}
}

func TestTailFileEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.log")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("write empty log fixture: %v", err)
	}
	var buf bytes.Buffer
	if err := tailFile(path, 50, &buf); err != nil {
		t.Fatalf("tailFile empty: %v", err)
	}
	if want := fmt.Sprintf("The hub log at %s is empty.\n", path); buf.String() != want {
		t.Errorf("tailFile empty = %q, want %q", buf.String(), want)
	}
}

func TestTailFileManyLines(t *testing.T) {
	// Far more lines than the window: the ring wraps many times and must
	// still emit exactly the last N, in order.
	path := filepath.Join(t.TempDir(), "hub.log")
	writeLogLines(t, path, 10000)

	var buf bytes.Buffer
	if err := tailFile(path, 5, &buf); err != nil {
		t.Fatalf("tailFile: %v", err)
	}
	var want strings.Builder
	for i := 9996; i <= 10000; i++ {
		fmt.Fprintf(&want, "line-%d\n", i)
	}
	if buf.String() != want.String() {
		t.Errorf("tailFile(5) over 10000 lines = %q, want %q", buf.String(), want.String())
	}
}

func TestHubServiceFileLinux(t *testing.T) {
	path, content, err := hubServiceFile("/opt/ogcode", "linux")
	if err != nil {
		t.Fatalf("hubServiceFile linux: %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	if want := filepath.Join(home, ".config", "systemd", "user", "ogcode-hub.service"); path != want {
		t.Errorf("linux service path = %q, want %q", path, want)
	}
	logPath := hub.LogPath()
	for _, want := range []string{
		"ExecStart=/opt/ogcode hub --quiet",
		"ExecStartPre=/bin/mkdir -p " + filepath.Dir(logPath),
		"StandardOutput=append:" + logPath,
		"StandardError=append:" + logPath,
	} {
		if !strings.Contains(content, want) {
			t.Errorf("linux unit is missing %q:\n%s", want, content)
		}
	}
}

func TestHubServiceFileDarwin(t *testing.T) {
	path, content, err := hubServiceFile("/opt/ogcode", "darwin")
	if err != nil {
		t.Fatalf("hubServiceFile darwin: %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	if want := filepath.Join(home, "Library", "LaunchAgents", "com.ogcode.hub.plist"); path != want {
		t.Errorf("darwin service path = %q, want %q", path, want)
	}
	if !strings.Contains(content, "<string>/opt/ogcode</string>") {
		t.Errorf("darwin plist does not launch /opt/ogcode:\n%s", content)
	}
	if n := strings.Count(content, hub.LogPath()); n != 2 {
		t.Errorf("darwin plist mentions the log path %d times, want 2 (stdout + stderr):\n%s", n, content)
	}
}

func TestHubServiceFileUnsupported(t *testing.T) {
	path, content, err := hubServiceFile("/opt/ogcode", "windows")
	if err == nil {
		t.Fatal("hubServiceFile on windows returned nil error")
	}
	if path != "" || content != "" {
		t.Errorf("unsupported GOOS returned path=%q content=%q, want both empty", path, content)
	}
	if !strings.Contains(err.Error(), "windows") {
		t.Errorf("error = %q, want it to name the unsupported GOOS", err)
	}
}
