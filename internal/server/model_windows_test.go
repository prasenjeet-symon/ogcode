package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/config"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
)

// TestApplyModelWindowsWiresConfigOntoRegistry pins the seam ogcode.json uses:
// a model.contextWindow in ogcode.json reaches Registry.ContextWindow, which
// is what agent.EffectiveContextWindow and the compaction threshold read.
func TestApplyModelWindowsWiresConfigOntoRegistry(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(dir, "ogcode.json"), []byte(`{
		"models": {"muse-ember-1.1": {"contextWindow": 1048576}}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := provider.NewRegistry()
	if got := reg.ContextWindow("muse-ember-1.1"); got != 0 {
		t.Fatalf("before ApplyModelWindows: ContextWindow = %d, want 0", got)
	}
	ApplyModelWindows(reg, config.Load(dir))
	if got := reg.ContextWindow("muse-ember-1.1"); got != 1048576 {
		t.Fatalf("after ApplyModelWindows: ContextWindow = %d, want 1048576", got)
	}
}
