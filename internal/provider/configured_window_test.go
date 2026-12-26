package provider

import "testing"

// TestConfiguredContextWindowIsAuthoritative pins the explicit-declaration
// path: a window declared in config (ogcode.json "models") outranks the
// provider listing and the catalogue, exactly like a user-configured window,
// and clearing it restores the fallback to the listing.
func TestConfiguredContextWindowIsAuthoritative(t *testing.T) {
	const model = "muse-ember-1.1"
	r := NewRegistry()
	r.Register(&fakeProvider{id: "openai", models: []ModelInfo{{
		ID: model, ProviderID: "openai", ContextWindow: 64000,
	}}})

	if got := r.ContextWindow(model); got != 64000 {
		t.Fatalf("ContextWindow without a declaration = %d, want the listing's 64000", got)
	}
	r.SetConfiguredContextWindow(model, 1048576)
	if got := r.ContextWindow(model); got != 1048576 {
		t.Fatalf("ContextWindow with a declaration = %d, want 1048576", got)
	}

	r.SetConfiguredContextWindow(model, 0)
	if got := r.ContextWindow(model); got != 64000 {
		t.Fatalf("ContextWindow after clearing the declaration = %d, want the listing's 64000", got)
	}
}

// TestConfiguredContextWindowKeepsUserOverride records the layering: the
// declaration lives apart from the user's stored preference, so declaring a
// window neither replaces nor is erased by the user's other per-model facts,
// and both outrank the provider listing.
func TestConfiguredContextWindowKeepsUserOverride(t *testing.T) {
	const model = "acme-listed"
	r := NewRegistry()
	r.Register(&fakeProvider{id: "openrouter", models: []ModelInfo{{
		ID: model, ProviderID: "openrouter", ContextWindow: 64000, MaxOutputTokens: 4096,
	}}})
	r.SetModelOverride(model, CustomModelInfo{
		ProviderID: "openrouter", ContextWindow: 200000, MaxOutputTokens: 32000,
	})
	r.SetConfiguredContextWindow(model, 1048576)

	if got := r.ContextWindow(model); got != 1048576 {
		t.Errorf("ContextWindow = %d, want the declared 1048576", got)
	}
	info, ok := r.ModelOverride(model, "openrouter")
	if !ok || info.MaxOutputTokens != 32000 || info.ContextWindow != 200000 {
		t.Errorf("ModelOverride = %+v, %v; the declaration must not touch the user's stored record", info, ok)
	}
	if got := r.MaxOutputTokens(model); got != 32000 {
		t.Errorf("MaxOutputTokens = %d, want the user's 32000 still", got)
	}

	// Clearing the declaration falls back to the user's configured window.
	r.SetConfiguredContextWindow(model, 0)
	if got := r.ContextWindow(model); got != 200000 {
		t.Errorf("ContextWindow after clearing = %d, want the user's 200000", got)
	}
}

// TestConfiguredContextWindowUnknownModel pins that a declaration supplies the
// window for a model neither the catalogue nor any listing knows — the exact
// case an uncatalogued custom-endpoint model is in.
func TestConfiguredContextWindowUnknownModel(t *testing.T) {
	r := NewRegistry()
	if got := r.ContextWindow("muse-ember-1.1"); got != 0 {
		t.Fatalf("unknown model starts with window %d, want 0", got)
	}
	r.SetConfiguredContextWindow("muse-ember-1.1", 1048576)
	if got := r.ContextWindow("muse-ember-1.1"); got != 1048576 {
		t.Fatalf("ContextWindow = %d, want the declared 1048576", got)
	}
}
