package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// TestLoadProviderMapXAIFirstPartySlot pins the xAI first-party slot: it
// registers from XAI_API_KEY (env) or its DB row, key and endpoint resolving
// independently like every other slot, and it serves the compiled Grok list
// before any fetch. A DB row saved by the older vendor-tab flow (id xai,
// api.x.ai endpoint) is claimed by the slot with its saved key/endpoint
// intact, and no second provider ever holds the id.
func TestLoadProviderMapXAIFirstPartySlot(t *testing.T) {
	newIsolatedServer := func(t *testing.T) *Server {
		t.Helper()
		srv := newTestServer(t)
		home := filepath.Join(srv.dir, "home")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatalf("mkdir home: %v", err)
		}
		t.Setenv("HOME", home)
		for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "OLLAMA_API_KEY", "OPENCODE_GO_API_KEY", "OPENCODE_ZEN_API_KEY", "OPENCODE_API_KEY"} {
			t.Setenv(k, "")
		}
		return srv
	}

	t.Run("env key registers the slot at the xAI default endpoint", func(t *testing.T) {
		srv := newIsolatedServer(t)
		t.Setenv("XAI_API_KEY", "xai-env-key")
		t.Setenv("XAI_BASE_URL", "")

		m := srv.loadProviderMap()
		p, ok := m[provider.XAIProviderID]
		if !ok {
			t.Fatalf("xai missing from map, got %v", m)
		}
		srv.registry.ReplaceProviders(m)
		if got := srv.effectiveBaseURL(provider.XAIProviderID); got != "https://api.x.ai/v1" {
			t.Errorf("endpoint = %q, want https://api.x.ai/v1", got)
		}
		if len(p.Models()) == 0 {
			t.Error("xai slot serves no models before first fetch; want the compiled Grok list")
		}
	})

	t.Run("saved vendor-tab row is claimed by the slot, key and endpoint intact", func(t *testing.T) {
		srv := newIsolatedServer(t)
		if err := session.SetProviderConfig(srv.globalDB, &session.ProviderConfig{
			ProviderID: provider.XAIProviderID,
			APIKey:     "saved-xai-key",
			BaseURL:    "https://api.x.ai/v1",
		}); err != nil {
			t.Fatalf("seed db row: %v", err)
		}
		t.Setenv("XAI_API_KEY", "")
		t.Setenv("XAI_BASE_URL", "")

		m := srv.loadProviderMap()
		p, ok := m[provider.XAIProviderID]
		if !ok {
			t.Fatalf("xai missing from map, got %v", m)
		}
		srv.registry.ReplaceProviders(m)
		if got := srv.effectiveBaseURL(provider.XAIProviderID); got != "https://api.x.ai/v1" {
			t.Errorf("endpoint = %q, want the saved https://api.x.ai/v1", got)
		}
		if len(p.Models()) == 0 {
			t.Error("claimed xai slot serves no models before first fetch")
		}
	})

	t.Run("env key does not discard a saved endpoint", func(t *testing.T) {
		srv := newIsolatedServer(t)
		if err := session.SetProviderConfig(srv.globalDB, &session.ProviderConfig{
			ProviderID: provider.XAIProviderID,
			BaseURL:    "https://proxy.example.com/v1",
		}); err != nil {
			t.Fatalf("seed db row: %v", err)
		}
		t.Setenv("XAI_API_KEY", "xai-env-key")
		t.Setenv("XAI_BASE_URL", "")

		m := srv.loadProviderMap()
		if _, ok := m[provider.XAIProviderID]; !ok {
			t.Fatalf("xai missing from map, got %v", m)
		}
		srv.registry.ReplaceProviders(m)
		if got := srv.effectiveBaseURL(provider.XAIProviderID); got != "https://proxy.example.com/v1" {
			t.Errorf("endpoint = %q, want the saved proxy endpoint", got)
		}
	})

	t.Run("no key anywhere registers nothing", func(t *testing.T) {
		srv := newIsolatedServer(t)
		t.Setenv("XAI_API_KEY", "")
		t.Setenv("XAI_BASE_URL", "")

		m := srv.loadProviderMap()
		if _, ok := m[provider.XAIProviderID]; ok {
			t.Error("xai registered with no key in env or DB")
		}
	})
}
