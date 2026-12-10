package search

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestBoundedJarCapsAt512AndEvictsOldest(t *testing.T) {
	jar := newBoundedJar()
	u, _ := url.Parse("https://search.example/")
	for i := 0; i < boundedJarMaxCookies+50; i++ {
		jar.SetCookies(u, []*http.Cookie{{Name: fmt.Sprintf("c%d", i), Value: "v"}})
	}
	jar.mu.Lock()
	total := jar.total()
	jar.mu.Unlock()
	if total != boundedJarMaxCookies {
		t.Fatalf("jar holds %d cookies; want cap %d", total, boundedJarMaxCookies)
	}
	got := jar.Cookies(u)
	if len(got) != boundedJarMaxCookies {
		t.Fatalf("Cookies() = %d; want %d", len(got), boundedJarMaxCookies)
	}
	names := map[string]bool{}
	for _, c := range got {
		names[c.Name] = true
	}
	if names["c0"] {
		t.Error("oldest cookie c0 survived; eviction must be oldest-first")
	}
	if !names[fmt.Sprintf("c%d", boundedJarMaxCookies+49)] {
		t.Error("newest cookie missing after eviction")
	}
}

func TestBoundedJarPrunesExpiredOnSet(t *testing.T) {
	jar := newBoundedJar()
	u, _ := url.Parse("https://search.example/")
	jar.SetCookies(u, []*http.Cookie{{Name: "dead", Value: "v", Expires: time.Now().Add(-time.Hour)}})
	if got := jar.Cookies(u); len(got) != 0 {
		t.Errorf("expired cookie stored: %v", got)
	}
	jar.SetCookies(u, []*http.Cookie{{Name: "live", Value: "v"}})
	jar.SetCookies(u, []*http.Cookie{{Name: "live", Value: "", Expires: time.Now().Add(-time.Hour)}})
	if got := jar.Cookies(u); len(got) != 0 {
		t.Errorf("cookie deleted via expired set still present: %v", got)
	}
}

func TestHostLimiterCancelledWaitRollsBack(t *testing.T) {
	l := newHostLimiter(200*time.Millisecond, 0)
	ctx := context.Background()
	if err := l.wait(ctx, "h.example"); err != nil {
		t.Fatalf("first wait: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := l.wait(cancelled, "h.example"); err == nil {
		t.Fatal("cancelled wait should error")
	}
	// Without rollback the next slot would be ~400ms out; with rollback it
	// reuses the freed slot at ~200ms.
	start := time.Now()
	if err := l.wait(ctx, "h.example"); err != nil {
		t.Fatalf("third wait: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed > 350*time.Millisecond {
		t.Errorf("following wait took %v; cancelled waiter burned its slot (want <350ms)", elapsed)
	}
}

func TestTTLCacheByteBudgetEvictsNearestExpiry(t *testing.T) {
	c := newTTLCacheSized[string](time.Hour, func(s string) int { return len(s) })
	c.maxEntries = 0 // isolate byte budget
	// entrySize adds len(key)+64 overhead, so each 100-byte value costs ~165.
	c.maxBytes = 400
	c.set("a", strings.Repeat("a", 100))
	c.set("b", strings.Repeat("b", 100))
	// Pin distinct expiries: a is nearest expiry and must go first.
	c.mu.Lock()
	ea := c.entries["a"]
	ea.expiresAt = time.Now().Add(time.Minute)
	c.entries["a"] = ea
	c.mu.Unlock()
	c.set("c", strings.Repeat("c", 100))
	if _, ok := c.get("a"); ok {
		t.Error("nearest-expiry entry survived byte-budget eviction")
	}
	if _, ok := c.get("b"); !ok {
		t.Error("entry b wrongly evicted")
	}
	if _, ok := c.get("c"); !ok {
		t.Error("new entry c missing")
	}
}

func TestTTLCacheOversizedNotStored(t *testing.T) {
	c := newTTLCacheSized[string](time.Hour, func(s string) int { return len(s) })
	c.maxBytes = 100
	c.set("big", strings.Repeat("x", 200))
	if _, ok := c.get("big"); ok {
		t.Error("oversized entry was stored")
	}
	c.set("small", "ok")
	if _, ok := c.get("small"); !ok {
		t.Error("small entry missing after oversized rejection")
	}
}

func TestRefererOriginStripsQueryAndFragment(t *testing.T) {
	got := refererOrigin("https://html.duckduckgo.com/html/?q=secret+query#frag")
	if got != "https://html.duckduckgo.com/html/" {
		t.Errorf("refererOrigin = %q; want origin+path only", got)
	}
	if strings.Contains(got, "secret") || strings.Contains(got, "?") {
		t.Errorf("referer still carries query: %q", got)
	}
	if refererOrigin("") != "" || refererOrigin("/relative?q=1") != "" {
		t.Error("empty/relative referer must map to empty")
	}
}

func TestRememberRefererStoresStrippedOrigin(t *testing.T) {
	n := NewNativeBackend()
	n.rememberReferer([]SearchResult{{URL: "https://example.com/page"}},
		"https://www.bing.com/search?q=hunter2&form=QBLH")
	ref, ok := n.referers.get(dedupKey("https://example.com/page"))
	if !ok {
		t.Fatal("referer not stored")
	}
	if strings.Contains(ref, "hunter2") || strings.Contains(ref, "?") {
		t.Errorf("stored referer leaks query: %q", ref)
	}
	if ref != "https://www.bing.com/search" {
		t.Errorf("stored referer = %q; want https://www.bing.com/search", ref)
	}
}
