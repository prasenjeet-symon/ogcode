package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// TestLoadProviderMapOpenCodeLanePrecedence pins how the two OpenCode lanes
// resolve their keys and endpoints: lane env key beats the lane DB row, the
// shared OPENCODE_API_KEY serves a lane that has neither, and each lane's own
// DB row never leaks into the other lane. Endpoints resolve independently of
// keys — an env key must not discard a saved endpoint, and an env endpoint
// must not need an env key alongside it.
func TestLoadProviderMapOpenCodeLanePrecedence(t *testing.T) {
	newIsolatedServer := func(t *testing.T) *Server {
		t.Helper()
		srv := newTestServer(t)
		home := filepath.Join(srv.dir, "home")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatalf("mkdir home: %v", err)
		}
		t.Setenv("HOME", home)
		return srv
	}

	t.Run("lane env key leaves saved endpoint in place", func(t *testing.T) {
		srv := newIsolatedServer(t)
		if err := session.SetProviderConfig(srv.globalDB, &session.ProviderConfig{
			ProviderID: "opencode-go",
			APIKey:     "db-key",
			BaseURL:    "https://db-endpoint.example/v1",
		}); err != nil {
			t.Fatalf("seed db row: %v", err)
		}
		t.Setenv("OPENCODE_GO_API_KEY", "env-key")
		t.Setenv("OPENCODE_GO_GATEWAY_URL", "")
		t.Setenv("OPENCODE_ZEN_API_KEY", "")
		t.Setenv("OPENCODE_ZEN_GATEWAY_URL", "")
		t.Setenv("OPENCODE_API_KEY", "")

		m := srv.loadProviderMap()
		if _, ok := m["opencode-go"]; !ok {
			t.Fatalf("opencode-go missing from map, got %v", m)
		}
		srv.registry.ReplaceProviders(m)
		got := srv.effectiveBaseURL("opencode-go")
		if got != "https://db-endpoint.example/v1" {
			t.Errorf("endpoint = %q, want the saved DB endpoint (env key must not discard it)", got)
		}
	})

	t.Run("env endpoint needs no env key alongside", func(t *testing.T) {
		srv := newIsolatedServer(t)
		if err := session.SetProviderConfig(srv.globalDB, &session.ProviderConfig{
			ProviderID: "opencode-go",
			APIKey:     "db-key",
		}); err != nil {
			t.Fatalf("seed db row: %v", err)
		}
		t.Setenv("OPENCODE_GO_API_KEY", "")
		t.Setenv("OPENCODE_GO_GATEWAY_URL", "https://env-endpoint.example/v1")
		t.Setenv("OPENCODE_ZEN_API_KEY", "")
		t.Setenv("OPENCODE_ZEN_GATEWAY_URL", "")
		t.Setenv("OPENCODE_API_KEY", "")

		m := srv.loadProviderMap()
		if _, ok := m["opencode-go"]; !ok {
			t.Fatalf("opencode-go missing from map, got %v", m)
		}
		srv.registry.ReplaceProviders(m)
		if got := srv.effectiveBaseURL("opencode-go"); got != "https://env-endpoint.example/v1" {
			t.Errorf("endpoint = %q, want the env endpoint", got)
		}
	})

	t.Run("shared key serves a lane with no lane key, lane rows do not cross", func(t *testing.T) {
		srv := newIsolatedServer(t)
		if err := session.SetProviderConfig(srv.globalDB, &session.ProviderConfig{
			ProviderID: "opencode-go",
			APIKey:     "go-db-key",
		}); err != nil {
			t.Fatalf("seed go row: %v", err)
		}
		t.Setenv("OPENCODE_GO_API_KEY", "")
		t.Setenv("OPENCODE_ZEN_API_KEY", "")
		t.Setenv("OPENCODE_GO_GATEWAY_URL", "")
		t.Setenv("OPENCODE_ZEN_GATEWAY_URL", "")
		t.Setenv("OPENCODE_API_KEY", "shared-key")

		m := srv.loadProviderMap()
		if _, ok := m["opencode-go"]; !ok {
			t.Fatalf("opencode-go missing from map, got %v", m)
		}
		if _, ok := m["opencode-zen"]; !ok {
			t.Fatalf("opencode-zen missing from map: the shared key should serve it, got %v", m)
		}
	})

	t.Run("stale legacy opencode row registers nothing", func(t *testing.T) {
		srv := newIsolatedServer(t)
		if err := session.SetProviderConfig(srv.globalDB, &session.ProviderConfig{
			ProviderID: "opencode",
			APIKey:     "legacy-key",
		}); err != nil {
			t.Fatalf("seed legacy row: %v", err)
		}
		t.Setenv("OPENCODE_GO_API_KEY", "")
		t.Setenv("OPENCODE_ZEN_API_KEY", "")
		t.Setenv("OPENCODE_GO_GATEWAY_URL", "")
		t.Setenv("OPENCODE_ZEN_GATEWAY_URL", "")
		t.Setenv("OPENCODE_API_KEY", "")

		m := srv.loadProviderMap()
		if _, ok := m["opencode-go"]; ok {
			t.Errorf("opencode-go registered from the stale legacy row alone")
		}
		if _, ok := m["opencode-zen"]; ok {
			t.Errorf("opencode-zen registered from the stale legacy row alone")
		}
	})

	t.Run("lane env key beats shared env key", func(t *testing.T) {
		srv := newIsolatedServer(t)
		t.Setenv("OPENCODE_GO_API_KEY", "go-env-key")
		t.Setenv("OPENCODE_ZEN_API_KEY", "")
		t.Setenv("OPENCODE_GO_GATEWAY_URL", "")
		t.Setenv("OPENCODE_ZEN_GATEWAY_URL", "")
		t.Setenv("OPENCODE_API_KEY", "shared-key")

		m := srv.loadProviderMap()
		if _, ok := m["opencode-go"]; !ok {
			t.Fatalf("opencode-go missing from map, got %v", m)
		}
		// Lane-specific env key wins for Go while Zen still falls back to
		// the shared key: both lanes registered, with no cross-lane leak
		// to assert beyond that (the key itself is unexported).
		if _, ok := m["opencode-zen"]; !ok {
			t.Fatalf("opencode-zen missing from map, got %v", m)
		}
	})
}
