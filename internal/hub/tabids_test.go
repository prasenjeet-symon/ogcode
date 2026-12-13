package hub

import (
	"encoding/json"
	"testing"
)

func TestTabTableCollisionKeepsFirstRaw(t *testing.T) {
	tab := newTabTable()
	a := tab.synthetic("chrome-extension://a", 7)
	if a != 7 {
		t.Fatalf("first browser's tab 7 mapped to %d, want 7", a)
	}
	b := tab.synthetic("moz-extension://b", 7)
	if b == 7 || b < 1_000_000 {
		t.Fatalf("colliding tab 7 mapped to %d, want a high-range id", b)
	}
	// Stable across calls, and owner() round-trips.
	if got := tab.synthetic("moz-extension://b", 7); got != b {
		t.Errorf("re-announce remapped: %d != %d", got, b)
	}
	if o, ok := tab.owner(b); !ok || o.origin != "moz-extension://b" || o.raw != 7 {
		t.Errorf("owner(%d) = %#v, %v", b, o, ok)
	}
	if _, ok := tab.owner(424242); ok {
		t.Error("owner() accepted an unknown id")
	}
	// A raw id at/below zero can never be kept verbatim.
	if got := tab.synthetic("chrome-extension://a", 0); got <= 0 {
		t.Errorf("raw 0 mapped to %d, want a positive synthetic id", got)
	}
}

func TestTabTableRemoveOrigin(t *testing.T) {
	tab := newTabTable()
	keep := tab.synthetic("chrome-extension://a", 7)
	gone := tab.synthetic("moz-extension://b", 7)
	tab.removeOrigin("moz-extension://b")
	if _, ok := tab.owner(gone); ok {
		t.Error("a removed origin's id still resolves")
	}
	if _, ok := tab.owner(keep); !ok {
		t.Error("removeOrigin dropped another browser's mapping")
	}
	// The freed id range is reusable: the same raw id now allocates cleanly.
	again := tab.synthetic("moz-extension://b", 7)
	if o, ok := tab.owner(again); !ok || o.origin != "moz-extension://b" {
		t.Errorf("re-announce after prune = %#v, %v", o, ok)
	}
	tab.removeOrigin("moz-extension://nobody") // unknown origin: no panic
}

func TestRestoreResultTabIDsSkipsSentinel(t *testing.T) {
	h := &Hub{tabs: newTabTable()}
	h.tabs.synthetic("chrome-extension://a", 7)

	// tabId 0 is the extension's "none" sentinel: the result must pass
	// through byte-identical and no mapping may be minted for it.
	raw := json.RawMessage(`{"tabId":0}`)
	if got := h.restoreResultTabIDsLocked(raw, "chrome-extension://a"); string(got) != string(raw) {
		t.Errorf("sentinel tabId rewritten: %s", got)
	}
	if len(h.tabs.bySyn) != 1 {
		t.Errorf("sentinel minted a mapping: bySyn = %v", h.tabs.bySyn)
	}

	// Negative ids are equally no-tab.
	raw = json.RawMessage(`{"tabId":-5}`)
	if got := h.restoreResultTabIDsLocked(raw, "chrome-extension://a"); string(got) != string(raw) {
		t.Errorf("negative tabId rewritten: %s", got)
	}

	// openedTabs: 0 stays 0, real ids map back.
	raw = json.RawMessage(`{"openedTabs":[0,7]}`)
	var data map[string]any
	if err := json.Unmarshal(h.restoreResultTabIDsLocked(raw, "chrome-extension://a"), &data); err != nil {
		t.Fatalf("decode restored: %v", err)
	}
	ids, _ := data["openedTabs"].([]any)
	if len(ids) != 2 || ids[0] != float64(0) || ids[1] != float64(7) {
		t.Errorf("openedTabs = %#v, want [0 7]", ids)
	}
}
