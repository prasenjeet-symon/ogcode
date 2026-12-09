package tunnel

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// roundTripFunc adapts a function to http.RoundTripper so Running can be
// answered without a listener (and without the network).
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeHealthClient(status int) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Body:       io.NopCloser(strings.NewReader("ready\n")),
			Header:     make(http.Header),
			Request:    r,
		}, nil
	})}
}

func testSettings() Settings {
	return Settings{Domain: "ogcode.in", TunnelID: "tid-1", CredentialsFile: "/c/tid-1.json", TunnelName: "ogcode"}
}

func fakeLookPathOk(name string) (string, error) { return "/fake/cloudflared", nil }

func TestRunningTrueViaSwappedClient(t *testing.T) {
	useTempTunnelDir(t)
	metricsClient = fakeHealthClient(http.StatusOK)
	if !Running(context.Background()) {
		t.Fatal("Running = false with a 200 /ready, want true")
	}
	// The alternate seam name works too.
	metricsClient = fakeHealthClient(http.StatusServiceUnavailable)
	healthClient = fakeHealthClient(http.StatusOK)
	if !Running(context.Background()) {
		t.Fatal("Running ignored the healthClient override")
	}
}

func TestStartRefusesWhenRunningAndRecordsState(t *testing.T) {
	useTempTunnelDir(t)
	lookPath = fakeLookPathOk
	spawned := 0
	spawnFn = func(bin string, s Settings) (int, error) {
		spawned++
		if bin != "/fake/cloudflared" {
			t.Errorf("spawn bin = %q, want /fake/cloudflared", bin)
		}
		return 4242, nil
	}
	s := testSettings()

	// Already answering /ready => refuse, no spawn.
	metricsClient = fakeHealthClient(http.StatusOK)
	if _, err := Start(context.Background(), s); err == nil || !strings.Contains(err.Error(), "tunnel:") {
		t.Fatalf("Start while running error = %v, want tunnel:-prefixed refusal", err)
	}
	if spawned != 0 {
		t.Fatalf("spawnFn called %d times while running, want 0", spawned)
	}

	// Not running => spawn, record state.
	metricsClient = fakeHealthClient(http.StatusInternalServerError)
	st, err := Start(context.Background(), s)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if spawned != 1 || st.PID != 4242 || st.TunnelID != "tid-1" || st.Domain != "ogcode.in" || st.StartedAt.IsZero() {
		t.Fatalf("Start state = %+v (spawns %d), want pid 4242 recorded", st, spawned)
	}
	if got, ok := LoadState(); !ok || got.PID != 4242 {
		t.Fatalf("LoadState = %+v, %v; want the recorded pid", got, ok)
	}
}

func TestStartValidatesAndNeedsCloudflared(t *testing.T) {
	useTempTunnelDir(t)
	metricsClient = fakeHealthClient(http.StatusInternalServerError)
	lookPath = fakeLookPathOk
	spawnFn = func(string, Settings) (int, error) { return 1, nil }
	if _, err := Start(context.Background(), Settings{}); err == nil {
		t.Fatal("Start accepted invalid settings")
	}
	lookPath = func(name string) (string, error) { return "", errors.New("not found") }
	_, err := Start(context.Background(), testSettings())
	if err == nil || !strings.Contains(err.Error(), "cloudflared not found") || !strings.Contains(err.Error(), "ogcode tunnel install") {
		t.Fatalf("Start without cloudflared error = %v, want the not-found + install-command hint", err)
	}
}

func TestStopNoStateIsNilAndKillsRecordedPID(t *testing.T) {
	useTempTunnelDir(t)
	if err := Stop(); err != nil {
		t.Fatalf("Stop with no state = %v, want nil", err)
	}
	if err := saveState(State{PID: 777, TunnelID: "tid-1"}); err != nil {
		t.Fatal(err)
	}
	killed := 0
	killFn = func(pid int) error {
		killed = pid
		return nil
	}
	if err := Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if killed != 777 {
		t.Fatalf("killFn pid = %d, want 777", killed)
	}
	if _, ok := LoadState(); ok {
		t.Fatal("state file still present after Stop")
	}
	// Second Stop is again nil ("not running").
	if err := Stop(); err != nil {
		t.Fatalf("second Stop = %v, want nil", err)
	}
}

func TestSyncRoutesDNSAndRestartsWhenRunning(t *testing.T) {
	useTempTunnelDir(t)
	t.Setenv("OGCODE_TUNNEL_DOMAIN", "ogcode.in")
	t.Setenv("OGCODE_TUNNEL_ID", "tid-1")
	lookPath = fakeLookPathOk

	a := t.TempDir()
	// Give the project a basename with a known slug by allocating via a subdir.
	proj := a + "/syncproj"
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := HostFor(proj); err != nil {
		t.Fatal(err)
	}
	portAll = func() map[string]int { return map[string]int{canonicalDir(proj): 9607} }

	var routed []string
	routeFn = func(ctx context.Context, s Settings, host string) error {
		routed = append(routed, host)
		return nil
	}
	killed, spawned := 0, 0
	killFn = func(pid int) error { killed = pid; return nil }
	spawnFn = func(bin string, s Settings) (int, error) { spawned++; return 5150, nil }
	if err := saveState(State{PID: 999}); err != nil {
		t.Fatal(err)
	}
	metricsClient = fakeHealthClient(http.StatusOK) // was running

	entries, err := Sync(context.Background(), testSettings(), true)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if len(entries) != 1 || entries[0].Port != 9607 {
		t.Fatalf("Sync entries = %+v, want one with port 9607", entries)
	}
	if len(routed) != 1 || routed[0] != "syncproj.ogcode.in" {
		t.Fatalf("routed = %v, want [syncproj.ogcode.in]", routed)
	}
	if killed != 999 || spawned != 1 {
		t.Fatalf("restart: killed=%d spawned=%d, want 999/1", killed, spawned)
	}
	if st, ok := LoadState(); !ok || st.PID != 5150 {
		t.Fatalf("state after Sync restart = %+v, %v; want pid 5150", st, ok)
	}
	data, err := os.ReadFile(ConfigPath())
	if err != nil || !strings.Contains(string(data), "syncproj.ogcode.in") {
		t.Fatalf("config.yml after Sync = %q, %v", data, err)
	}
}

func TestSyncRouteErrorCollectedAfterTryingAll(t *testing.T) {
	useTempTunnelDir(t)
	t.Setenv("OGCODE_TUNNEL_DOMAIN", "ogcode.in")
	t.Setenv("OGCODE_TUNNEL_ID", "tid-1")
	lookPath = fakeLookPathOk
	p1 := t.TempDir() + "/one"
	p2 := t.TempDir() + "/two"
	for _, p := range []string{p1, p2} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := HostFor(p); err != nil {
			t.Fatal(err)
		}
	}
	portAll = func() map[string]int {
		return map[string]int{canonicalDir(p1): 9601, canonicalDir(p2): 9602}
	}
	metricsClient = fakeHealthClient(http.StatusInternalServerError) // not running
	var routed []string
	routeFn = func(ctx context.Context, s Settings, host string) error {
		routed = append(routed, host)
		if host == "one.ogcode.in" {
			return errors.New("tunnel: route dns one.ogcode.in: boom")
		}
		return nil
	}
	spawned := 0
	spawnFn = func(string, Settings) (int, error) { spawned++; return 1, nil }

	entries, err := Sync(context.Background(), testSettings(), true)
	if err == nil || !strings.Contains(err.Error(), "one.ogcode.in") {
		t.Fatalf("Sync route error = %v, want first route error", err)
	}
	if len(entries) != 2 {
		t.Fatalf("Sync entries = %+v, want 2", entries)
	}
	if len(routed) != 2 {
		t.Fatalf("routed = %v, want both hosts attempted despite the first error", routed)
	}
	if spawned != 0 {
		t.Fatal("Sync started cloudflared while it was not running")
	}
}

func TestRouteDNSUsesRouteFnAndCloudflaredPath(t *testing.T) {
	useTempTunnelDir(t)
	lookPath = func(name string) (string, error) { return "", errors.New("nope") }
	if err := RouteDNS(context.Background(), testSettings(), "x.ogcode.in"); err == nil {
		t.Fatal("RouteDNS with no cloudflared succeeded (routeFn default should fail via CloudflaredPath)")
	}
	called := false
	routeFn = func(ctx context.Context, s Settings, host string) error {
		called = true
		return errors.New("tunnel: route dns " + host + ": boom")
	}
	err := RouteDNS(context.Background(), testSettings(), "x.ogcode.in")
	if !called || err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("RouteDNS via routeFn: called=%v err=%v", called, err)
	}
}

func TestCloudflaredPathHint(t *testing.T) {
	useTempTunnelDir(t)
	t.Setenv("OGCODE_CLOUDFLARED", "")
	lookPath = fakeLookPathOk
	p, err := CloudflaredPath()
	if err != nil || p != "/fake/cloudflared" {
		t.Fatalf("CloudflaredPath = %q, %v", p, err)
	}
	lookPath = func(name string) (string, error) { return "", errors.New("missing") }
	if _, err := CloudflaredPath(); err == nil || !strings.Contains(err.Error(), "ogcode tunnel install") {
		t.Fatalf("CloudflaredPath error = %v, want the install-command hint", err)
	}
}

func TestCloudflaredPathManagedFallbackAndEnv(t *testing.T) {
	useTempTunnelDir(t)
	lookPath = func(name string) (string, error) { return "", errors.New("missing") }
	// No PATH binary, no managed copy: the install hint.
	if _, err := CloudflaredPath(); err == nil || !strings.Contains(err.Error(), "ogcode tunnel install") {
		t.Fatalf("CloudflaredPath with nothing = %v, want install hint", err)
	}
	// Managed copy present: resolved when PATH has none.
	managed := ManagedBinPath()
	if err := os.MkdirAll(filepath.Dir(managed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(managed, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := CloudflaredPath()
	if err != nil || p != managed {
		t.Fatalf("CloudflaredPath = %q, %v; want managed %q", p, err, managed)
	}
	// PATH wins over managed.
	lookPath = fakeLookPathOk
	p, _ = CloudflaredPath()
	if p != "/fake/cloudflared" {
		t.Fatalf("CloudflaredPath with PATH binary = %q, want /fake/cloudflared", p)
	}
	// SystemCloudflaredPath ignores the managed copy.
	lookPath = func(name string) (string, error) { return "", errors.New("missing") }
	if _, err := SystemCloudflaredPath(); err == nil {
		t.Fatal("SystemCloudflaredPath found the managed copy")
	}
	// Env override wins over everything and must exist.
	t.Setenv("OGCODE_CLOUDFLARED", managed)
	p, err = CloudflaredPath()
	if err != nil || p != managed {
		t.Fatalf("CloudflaredPath with env = %q, %v", p, err)
	}
	t.Setenv("OGCODE_CLOUDFLARED", filepath.Join(filepath.Dir(managed), "nope"))
	if _, err := CloudflaredPath(); err == nil || !strings.Contains(err.Error(), "OGCODE_CLOUDFLARED") {
		t.Fatalf("CloudflaredPath with bad env = %v, want a named error", err)
	}
}
