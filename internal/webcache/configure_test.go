package webcache

import (
	"sync"
	"testing"
	"time"
)

// TestConfigureSwapsEnabledAndTTL pins the live-swap contract: Configure
// replaces Enabled and the TTL map outright, so a settings change applies
// without a restart — and a missing kind falls back to its default exactly
// as at Open.
func TestConfigureSwapsEnabledAndTTL(t *testing.T) {
	database := openTestDB(t)
	clock := newTestClock(time.Now())
	c := openTestCache(t, database, clock, Options{
		TTL: map[Kind]time.Duration{KindSearch: time.Minute},
	})
	if !c.Enabled() {
		t.Fatal("cache should start enabled")
	}
	if got := c.TTL(KindSearch); got != time.Minute {
		t.Fatalf("initial search TTL = %v, want 1m", got)
	}

	c.Configure(Options{
		Enabled: true,
		TTL:     map[Kind]time.Duration{KindSearch: 5 * time.Minute, KindPage: 2 * time.Hour},
	})
	if got := c.TTL(KindSearch); got != 5*time.Minute {
		t.Fatalf("after Configure search TTL = %v, want 5m", got)
	}
	if got := c.TTL(KindPage); got != 2*time.Hour {
		t.Fatalf("after Configure page TTL = %v, want 2h", got)
	}
	// A kind the new map does not name falls back to its default, not to
	// whatever the previous map held.
	if got := c.TTL(KindAnswer); got != DefaultAnswerTTL {
		t.Fatalf("unconfigured kind TTL = %v, want default %v", got, DefaultAnswerTTL)
	}

	// Disabling takes effect immediately: reads miss and writes store
	// nothing.
	c.Configure(Options{Enabled: false})
	if c.Enabled() {
		t.Fatal("cache should be disabled after Configure(false)")
	}
	key := Key(KindSearch, "query")
	if err := c.Put(KindSearch, key, []byte("body")); err != nil {
		t.Fatalf("put while disabled: %v", err)
	}
	if _, ok := c.Get(KindSearch, key); ok {
		t.Fatal("a disabled cache must not serve reads")
	}

	// Re-enabling serves again, and an entry written while enabled is
	// still there.
	c.Configure(Options{Enabled: true})
	if !c.Enabled() {
		t.Fatal("cache should be re-enabled after Configure(true)")
	}
	key2 := Key(KindSearch, "other")
	if err := c.Put(KindSearch, key2, []byte("body2")); err != nil {
		t.Fatalf("put: %v", err)
	}
	if _, ok := c.Get(KindSearch, key2); !ok {
		t.Fatal("re-enabled cache should serve the entry it just stored")
	}
}

// TestConfigureKeepsZeroCapacities pins the capacity rule: a Configure that
// carries only the toggle and TTLs (zero capacities) leaves the budgets
// from Open untouched, while a non-zero capacity replaces them.
func TestConfigureKeepsZeroCapacities(t *testing.T) {
	database := openTestDB(t)
	clock := newTestClock(time.Now())
	c := openTestCache(t, database, clock, Options{
		L1Entries: 3,
		L1Bytes:   1 << 20,
		L2Rows:    42,
		L2Bytes:   1 << 20,
	})

	c.Configure(Options{Enabled: true, TTL: map[Kind]time.Duration{KindSearch: time.Minute}})
	opts := c.currentOpts()
	if opts.L1Entries != 3 || opts.L1Bytes != 1<<20 || opts.L2Rows != 42 || opts.L2Bytes != 1<<20 {
		t.Fatalf("zero capacities reset the budgets: %+v", opts)
	}

	c.Configure(Options{Enabled: true, L1Entries: 7, L2Rows: 99})
	opts = c.currentOpts()
	if opts.L1Entries != 7 || opts.L2Rows != 99 {
		t.Fatalf("non-zero capacities did not replace: %+v", opts)
	}
	if opts.L1Bytes != 1<<20 || opts.L2Bytes != 1<<20 {
		t.Fatalf("untouched capacities changed: %+v", opts)
	}
}

// TestConfigureNilReceiver pins the cache-wide nil tolerance: Configure on a
// nil cache is a no-op rather than a panic.
func TestConfigureNilReceiver(t *testing.T) {
	var c *Cache
	c.Configure(Options{Enabled: true, TTL: map[Kind]time.Duration{KindSearch: time.Minute}})
	if c.Enabled() {
		t.Error("a nil cache must stay disabled")
	}
	if got := c.TTL(KindSearch); got != DefaultSearchTTL {
		t.Errorf("nil cache TTL = %v, want default %v", got, DefaultSearchTTL)
	}
}

// TestConfigureConcurrentAccess hammers Configure against Enabled/TTL/Get/
// Put so the race detector can prove the opts swap is properly guarded.
// Written to always terminate: the workers stop when the swapper is done.
func TestConfigureConcurrentAccess(t *testing.T) {
	database := openTestDB(t)
	clock := newTestClock(time.Now())
	c := openTestCache(t, database, clock, Options{
		TTL: map[Kind]time.Duration{KindSearch: time.Minute},
	})

	stop := make(chan struct{})
	var wg sync.WaitGroup
	// Readers: the hot paths a running turn exercises while a settings
	// write reconfigures the cache underneath it.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := Key(KindSearch, "race-query")
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = c.Enabled()
				_ = c.TTL(KindSearch)
				_ = c.TTL(KindPage)
				_, _ = c.Get(KindSearch, key)
				_ = c.Put(KindSearch, key, []byte("body"))
			}
		}()
	}
	// Mutating the caller's TTL map after handing it to Configure must not
	// race readers either: Configure clones it, which this loop exercises.
	ttl := map[Kind]time.Duration{KindSearch: time.Minute}
	for i := 0; i < 200; i++ {
		if i%2 == 0 {
			c.Configure(Options{Enabled: true, TTL: ttl})
		} else {
			c.Configure(Options{Enabled: false, TTL: map[Kind]time.Duration{KindPage: time.Hour}})
		}
		ttl[KindSearch] = time.Duration(i) * time.Second
	}
	close(stop)
	wg.Wait()
}
