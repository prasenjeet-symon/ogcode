package search

import (
	"fmt"
	"testing"
)

func TestMarkDowngradedCapsAt1024WithEpochReset(t *testing.T) {
	tr := &browserTransport{downgraded: make(map[string]bool)}
	for i := 0; i < browserTransportMaxDowngraded; i++ {
		tr.markDowngraded(fmt.Sprintf("h%d.example", i))
	}
	tr.mu.Lock()
	n := len(tr.downgraded)
	tr.mu.Unlock()
	if n != browserTransportMaxDowngraded {
		t.Fatalf("downgraded = %d; want %d", n, browserTransportMaxDowngraded)
	}
	// One more new host past the cap resets the epoch.
	tr.markDowngraded("overflow.example")
	tr.mu.Lock()
	n = len(tr.downgraded)
	_, hasOverflow := tr.downgraded["overflow.example"]
	_, hasOld := tr.downgraded["h0.example"]
	tr.mu.Unlock()
	if n != 1 || !hasOverflow {
		t.Errorf("after reset downgraded = %d entries, overflow present=%v; want 1,true", n, hasOverflow)
	}
	if hasOld {
		t.Error("epoch reset kept stale hosts")
	}
	// Re-marking an existing host at cap must not reset.
	for i := 1; i < browserTransportMaxDowngraded; i++ {
		tr.markDowngraded(fmt.Sprintf("x%d.example", i))
	}
	tr.markDowngraded("overflow.example")
	tr.mu.Lock()
	n = len(tr.downgraded)
	tr.mu.Unlock()
	if n != browserTransportMaxDowngraded {
		t.Errorf("re-marking existing host reset map: %d entries", n)
	}
}
