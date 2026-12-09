package tunnel

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// useTempTunnelDir points tunnelDir at a fresh temp dir and restores the
// package variables afterwards. Tests must never touch the real ~/.ogcode.
func useTempTunnelDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	oldDir, oldLook, oldSpawn, oldRoute, oldKill := tunnelDir, lookPath, spawnFn, routeFn, killFn
	oldMetrics, oldHealth, oldPortAll := metricsClient, healthClient, portAll
	oldAddr := metricsAddr
	oldRelAPI, oldDownloadBase, oldInstallerClient := releasesAPI, downloadBase, installerClient
	t.Cleanup(func() {
		tunnelDir, lookPath, spawnFn, routeFn, killFn = oldDir, oldLook, oldSpawn, oldRoute, oldKill
		metricsClient, healthClient, portAll = oldMetrics, oldHealth, oldPortAll
		metricsAddr = oldAddr
		releasesAPI, downloadBase, installerClient = oldRelAPI, oldDownloadBase, oldInstallerClient
	})
	tunnelDir = func() string { return dir }
	healthClient = nil
	portAll = func() map[string]int { return map[string]int{} }
	return dir
}

func TestSlugifyTable(t *testing.T) {
	cases := []struct{ in, want string }{
		{"myproject", "myproject"},
		{"My Project", "my-project"},
		{"my__project--x", "my-project-x"},
		{"hello.world", "hello-world"},
		{"__init__", "init"},
		{"-leading-and-trailing-", "leading-and-trailing"},
		{"Café Münchën", "caf-m-nch-n"}, // non-ASCII letters fold to separators
		{"a/b/c", "a-b-c"},
		{"123.numeric", "123-numeric"},
		{"", "project"},
		{"!!!", "project"},
		{strings.Repeat("a", 50), strings.Repeat("a", 40)},
		{strings.Repeat("a", 39) + "-" + strings.Repeat("b", 10), strings.Repeat("a", 39)},
		{strings.Repeat("a", 40) + "-b", strings.Repeat("a", 40)},
	}
	for _, tc := range cases {
		if got := slugify(tc.in); got != tc.want {
			t.Errorf("slugify(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidateBadDomains(t *testing.T) {
	good := Settings{Domain: "ogcode.in", TunnelID: "abc-123"}
	if err := good.Validate(); err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	bad := []string{"", "ogcode.in:8080", "https://ogcode.in", "ogcode.in/x", "1.2.3.4", "1.2.3.4.", "-bad.in", "bad-.in", "a..b", "bad_domain.in", "a." + strings.Repeat("b", 64) + ".in"}
	for _, d := range bad {
		s := Settings{Domain: d, TunnelID: "abc-123"}
		if err := s.Validate(); err == nil {
			t.Errorf("Validate(domain %q) succeeded, want error", d)
		}
	}
	if err := (Settings{Domain: "ogcode.in"}).Validate(); err == nil {
		t.Error("Validate with empty TunnelID succeeded, want error")
	}
	if err := (Settings{Domain: "  "}).Validate(); err == nil {
		t.Error("Validate with blank domain succeeded, want error")
	}
}

func TestLoadSettingsMissingEnvOverrideAndCorrupt(t *testing.T) {
	dir := useTempTunnelDir(t)

	// Missing file => zero settings, nil error.
	s, err := LoadSettings()
	if err != nil || s != (Settings{}) {
		t.Fatalf("LoadSettings missing = %+v, %v; want zero, nil", s, err)
	}

	// Env overrides win over the file (and fill a missing file).
	t.Setenv("OGCODE_TUNNEL_DOMAIN", "env.example.com")
	t.Setenv("OGCODE_TUNNEL_ID", "env-id")
	s, err = LoadSettings()
	if err != nil || s.Domain != "env.example.com" || s.TunnelID != "env-id" {
		t.Fatalf("LoadSettings env over missing = %+v, %v", s, err)
	}
	if err := os.WriteFile(settingsPath(), []byte(`{"domain":"file.example.com","tunnelId":"file-id","tunnelName":"ogcode"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err = LoadSettings()
	if err != nil || s.Domain != "env.example.com" || s.TunnelID != "env-id" || s.TunnelName != "ogcode" {
		t.Fatalf("LoadSettings env precedence = %+v, %v", s, err)
	}
	// Without env, the file values come back.
	t.Setenv("OGCODE_TUNNEL_DOMAIN", "")
	t.Setenv("OGCODE_TUNNEL_ID", "")
	s, err = LoadSettings()
	if err != nil || s.Domain != "file.example.com" || s.TunnelID != "file-id" {
		t.Fatalf("LoadSettings file = %+v, %v", s, err)
	}

	// Corrupt JSON => error prefixed tunnel:.
	if err := os.WriteFile(settingsPath(), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSettings(); err == nil || !strings.HasPrefix(err.Error(), "tunnel:") {
		t.Fatalf("LoadSettings corrupt error = %v, want tunnel:-prefixed error", err)
	}
	_ = dir
}

func TestSaveSettingsValidatesAndRoundTrips(t *testing.T) {
	useTempTunnelDir(t)
	if err := SaveSettings(Settings{}); err == nil {
		t.Fatal("SaveSettings accepted invalid settings")
	}
	s := Settings{Domain: "ogcode.in", TunnelID: "id-1", CredentialsFile: "/x/creds.json", TunnelName: "ogcode"}
	if err := SaveSettings(s); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	got, err := LoadSettings()
	if err != nil || got != s {
		t.Fatalf("LoadSettings round-trip = %+v, %v; want %+v", got, err, s)
	}
	if _, err := os.Stat(settingsPath()); err != nil {
		t.Fatalf("state.json not written: %v", err)
	}
}

func TestHostForAllocationLifecycle(t *testing.T) {
	useTempTunnelDir(t)
	t.Setenv("OGCODE_TUNNEL_DOMAIN", "ogcode.in")
	t.Setenv("OGCODE_TUNNEL_ID", "id-1")

	// First claim of a slug.
	a := filepath.Join(t.TempDir(), "myapp")
	if err := os.MkdirAll(a, 0o755); err != nil {
		t.Fatal(err)
	}
	host, err := HostFor(a)
	if err != nil || host != "myapp.ogcode.in" {
		t.Fatalf("HostFor first = %q, %v; want myapp.ogcode.in", host, err)
	}
	// Same dir again => same host, never renumbered.
	again, err := HostFor(a)
	if err != nil || again != host {
		t.Fatalf("HostFor re-request = %q, %v; want %q", again, err, host)
	}
	// A different dir with the same base gets -2, then -3.
	for _, want := range []string{"myapp-2.ogcode.in", "myapp-3.ogcode.in"} {
		b := filepath.Join(t.TempDir(), "myapp")
		if err := os.MkdirAll(b, 0o755); err != nil {
			t.Fatal(err)
		}
		got, err := HostFor(b)
		if err != nil || got != want {
			t.Fatalf("HostFor collision = %q, %v; want %q", got, err, want)
		}
	}
	// Persistence: a fresh read of hosts.json sees all three.
	allocs, err := Allocations()
	if err != nil || len(allocs) != 3 {
		t.Fatalf("Allocations = %v, %v; want 3 entries", allocs, err)
	}
	if allocs[canonicalDir(a)] != "myapp.ogcode.in" {
		t.Fatalf("Allocations[%s] = %q, want myapp.ogcode.in", canonicalDir(a), allocs[canonicalDir(a)])
	}
}

func TestHostForNoDomainError(t *testing.T) {
	useTempTunnelDir(t)
	t.Setenv("OGCODE_TUNNEL_DOMAIN", "")
	t.Setenv("OGCODE_TUNNEL_ID", "")
	if _, err := HostFor(t.TempDir()); err == nil || !strings.Contains(err.Error(), "tunnel: no domain configured") {
		t.Fatalf("HostFor without domain error = %v, want tunnel: no domain configured…", err)
	}
}

func TestEntriesJoinMarksMissingPortZero(t *testing.T) {
	useTempTunnelDir(t)
	t.Setenv("OGCODE_TUNNEL_DOMAIN", "ogcode.in")
	t.Setenv("OGCODE_TUNNEL_ID", "id-1")

	a := filepath.Join(t.TempDir(), "alpha-proj")
	b := filepath.Join(t.TempDir(), "beta-proj")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := HostFor(a); err != nil {
		t.Fatal(err)
	}
	if _, err := HostFor(b); err != nil {
		t.Fatal(err)
	}
	// Only alpha has a recorded port.
	portAll = func() map[string]int {
		return map[string]int{canonicalDir(a): 9601}
	}
	entries, err := Entries()
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("Entries = %d, want 2 (join drops nothing)", len(entries))
	}
	// Sorted by hostname: alpha-proj < beta-proj.
	if entries[0].Hostname != "alpha-proj.ogcode.in" || entries[0].Port != 9601 {
		t.Errorf("entries[0] = %+v, want alpha with port 9601", entries[0])
	}
	if entries[1].Hostname != "beta-proj.ogcode.in" || entries[1].Port != 0 {
		t.Errorf("entries[1] = %+v, want beta with port 0", entries[1])
	}
}

func TestRenderConfigOrderingSkipsAndCatchall(t *testing.T) {
	s := Settings{Domain: "ogcode.in", TunnelID: "tid-9", CredentialsFile: "/home/u/.cloudflared/tid-9.json", TunnelName: "ogcode"}
	entries := []Entry{
		{Dir: "/p/zeta", Hostname: "zeta.ogcode.in", Port: 9610},
		{Dir: "/p/alpha", Hostname: "alpha.ogcode.in", Port: 9601},
		{Dir: "/p/noport", Hostname: "noport.ogcode.in", Port: 0},
		{Dir: "/p/mid", Hostname: "mid.ogcode.in", Port: 9605},
	}
	got := RenderConfig(s, entries)
	want := "tunnel: tid-9\n" +
		"credentials-file: /home/u/.cloudflared/tid-9.json\n" +
		"ingress:\n" +
		"  - hostname: alpha.ogcode.in\n" +
		"    service: http://localhost:9601\n" +
		"  - hostname: mid.ogcode.in\n" +
		"    service: http://localhost:9605\n" +
		"  - hostname: zeta.ogcode.in\n" +
		"    service: http://localhost:9610\n" +
		"  - service: http_status:404\n"
	if got != want {
		t.Fatalf("RenderConfig =\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(got, "noport") {
		t.Error("RenderConfig included a Port==0 entry")
	}
	// Deterministic: same input, same output, regardless of entry order.
	shuffled := []Entry{entries[3], entries[2], entries[0], entries[1]}
	if RenderConfig(s, shuffled) != want {
		t.Error("RenderConfig is not order-independent")
	}
	// No routable entries: header + catchall only.
	empty := RenderConfig(s, nil)
	if empty != "tunnel: tid-9\ncredentials-file: /home/u/.cloudflared/tid-9.json\ningress:\n  - service: http_status:404\n" {
		t.Fatalf("RenderConfig empty =\n%s", empty)
	}
}

func TestWriteConfigWritesRenderedFile(t *testing.T) {
	dir := useTempTunnelDir(t)
	s := Settings{TunnelID: "tid-1", CredentialsFile: "/c.json"}
	entries := []Entry{{Dir: "/p/a", Hostname: "a.ogcode.in", Port: 9601}}
	if err := WriteConfig(s, entries); err != nil {
		t.Fatalf("WriteConfig: %v", err)
	}
	data, err := os.ReadFile(ConfigPath())
	if err != nil || string(data) != RenderConfig(s, entries) {
		t.Fatalf("config.yml = %q, %v", data, err)
	}
	if filepath.Dir(ConfigPath()) != dir {
		t.Fatalf("ConfigPath = %s, want inside %s", ConfigPath(), dir)
	}
	if !strings.HasPrefix(LogPath(), filepath.Dir(dir)) || !strings.HasSuffix(LogPath(), filepath.Join("logs", "tunnel.log")) {
		t.Fatalf("LogPath = %s, want <tunnelDir>/../logs/tunnel.log", LogPath())
	}
}

func TestRunningFalseWhenNothingListens(t *testing.T) {
	useTempTunnelDir(t)
	// Point the probe at a loopback port nothing serves (the default client
	// does a real dial, but to a port with no listener — never the network).
	metricsAddr = "127.0.0.1:1"
	if Running(context.Background()) {
		t.Fatal("Running = true with nothing listening, want false")
	}
}
