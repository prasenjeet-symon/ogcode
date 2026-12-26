package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestModelsBlockMergesAndModelWindows pins ogcode.json's "models" block: a
// declared contextWindow survives Load, a project value overrides the global
// one, another project-only model is kept, and a non-positive window declares
// nothing (it must not shadow the catalogue or the provider listing).
func TestModelsBlockMergesAndModelWindows(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".config", "ogcode")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(cfgDir, "config.json"), `{
		"models": {
			"muse-ember-1.1": {"contextWindow": 524288},
			"global-only": {"contextWindow": 200000},
			"zero": {"contextWindow": 0}
		}
	}`)

	dir := t.TempDir()
	writeJSON(t, filepath.Join(dir, "ogcode.json"), `{
		"models": {
			"muse-ember-1.1": {"contextWindow": 1048576},
			"project-only": {"contextWindow": 32000}
		}
	}`)

	cfg := Load(dir)
	got := cfg.ModelWindows()
	want := map[string]int{
		"muse-ember-1.1": 1048576,
		"global-only":    200000,
		"project-only":   32000,
	}
	if len(got) != len(want) {
		t.Fatalf("ModelWindows() = %v, want %v", got, want)
	}
	for id, window := range want {
		if got[id] != window {
			t.Errorf("ModelWindows()[%q] = %d, want %d", id, got[id], window)
		}
	}
	if _, ok := got["zero"]; ok {
		t.Error("a zero contextWindow must not be reported as declared")
	}
	if _, ok := got[""]; ok {
		t.Error("an empty model id must not be reported")
	}
}

// TestModelWindowsNilConfig pins the nil-receiver guard ApplyModelWindows
// relies on.
func TestModelWindowsNilConfig(t *testing.T) {
	var cfg *Config
	if got := cfg.ModelWindows(); got != nil {
		t.Fatalf("(*Config)(nil).ModelWindows() = %v, want nil", got)
	}
}

// TestProjectFileTemplateShowsModels pins the template's models block, so an
// explicit contextWindow declaration is discoverable in a fresh ogcode.json.
func TestProjectFileTemplateShowsModels(t *testing.T) {
	if !strings.Contains(projectFileTemplate, `"models"`) {
		t.Error(`template should show the models section so an explicit context window has a documented place`)
	}
}
