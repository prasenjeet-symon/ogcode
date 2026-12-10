package search

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newTestTavily points a backend at a stub server instead of the real API.
func newTestTavily(url string) *TavilyBackend {
	b := NewTavilyBackend("tvly-test-key")
	b.baseURL = url
	return b
}

func TestTavilySearchParsesResults(t *testing.T) {
	var gotAuth, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		_, _ = io.WriteString(w, `{"results":[
			{"title":"First","url":"https://a.example","content":"snippet a"},
			{"title":"Second","url":"https://b.example","content":"snippet b"},
			{"title":"NoURL","url":"","content":"dropped"}
		]}`)
	}))
	defer srv.Close()

	results, err := newTestTavily(srv.URL).Search(context.Background(), "hello", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if gotAuth != "Bearer tvly-test-key" {
		t.Errorf("auth header = %q, want Bearer tvly-test-key", gotAuth)
	}
	if gotPath != "/search" {
		t.Errorf("path = %q, want /search", gotPath)
	}
	if gotBody["max_results"] != float64(5) {
		t.Errorf("max_results = %v, want 5", gotBody["max_results"])
	}
	// The result with an empty URL is dropped.
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}
	if results[0].Title != "First" || results[0].URL != "https://a.example" || results[0].Snippet != "snippet a" {
		t.Errorf("first result mapped wrong: %+v", results[0])
	}
}

func TestTavilySearchClampsLimit(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		_, _ = io.WriteString(w, `{"results":[]}`)
	}))
	defer srv.Close()

	if _, err := newTestTavily(srv.URL).Search(context.Background(), "q", 999); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if gotBody["max_results"] != float64(tavilyMaxResults) {
		t.Errorf("max_results = %v, want clamp to %d", gotBody["max_results"], tavilyMaxResults)
	}
}

func TestTavilyFetchPageParses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/extract" {
			t.Errorf("path = %q, want /extract", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"results":[{"url":"https://a.example/post","raw_content":"# Title\n\nBody text."}],"failed_results":[]}`)
	}))
	defer srv.Close()

	page, err := newTestTavily(srv.URL).FetchPage(context.Background(), "https://www.a.example/post")
	if err != nil {
		t.Fatalf("FetchPage: %v", err)
	}
	if !strings.Contains(page.Text, "Body text.") {
		t.Errorf("text missing body: %q", page.Text)
	}
	// Markdown structure (the blank line) is preserved, not flattened.
	if !strings.Contains(page.Text, "\n") {
		t.Errorf("expected newlines preserved, got %q", page.Text)
	}
	if page.Title != "a.example/post" {
		t.Errorf("title = %q, want a.example/post", page.Title)
	}
}

func TestTavilyFetchPageReportsFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"results":[],"failed_results":[{"url":"https://x","error":"paywall"}]}`)
	}))
	defer srv.Close()

	_, err := newTestTavily(srv.URL).FetchPage(context.Background(), "https://x")
	if err == nil || !strings.Contains(err.Error(), "paywall") {
		t.Fatalf("want error mentioning paywall, got %v", err)
	}
}

func TestTavilyRejectedKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"detail":"unauthorized"}`)
	}))
	defer srv.Close()

	_, err := newTestTavily(srv.URL).Search(context.Background(), "q", 3)
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("want a 'rejected' error on 401, got %v", err)
	}
}

func TestTavilyMissingKey(t *testing.T) {
	if err := ValidateTavilyKey(context.Background(), "   "); err == nil {
		t.Fatal("expected error for blank key")
	}
}

// A 401 trips the breaker: the first Search reports the rejected key, the
// second fails fast with ErrTavilyCooling and makes no HTTP request.
func TestTavilyBreakerTripsOnRejectedKey(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"detail":"unauthorized"}`)
	}))
	defer srv.Close()
	b := newTestTavily(srv.URL)
	ctx := context.Background()

	_, err := b.Search(ctx, "q", 3)
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("first Search: want rejected-key error, got %v", err)
	}
	if errors.Is(err, ErrTavilyCooling) {
		t.Fatalf("first Search must not wrap ErrTavilyCooling, got %v", err)
	}

	_, err = b.Search(ctx, "q2", 3)
	if !errors.Is(err, ErrTavilyCooling) {
		t.Fatalf("second Search: want ErrTavilyCooling, got %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("HTTP calls = %d, want 1 (breaker must fail fast)", got)
	}
}

// A 429 trips the breaker the same way.
func TestTavilyBreakerTripsOnRateLimit(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"detail":"rate limited"}`)
	}))
	defer srv.Close()
	b := newTestTavily(srv.URL)
	ctx := context.Background()

	_, err := b.Search(ctx, "q", 3)
	if err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("first Search: want rate-limit error, got %v", err)
	}

	_, err = b.Search(ctx, "q2", 3)
	if !errors.Is(err, ErrTavilyCooling) {
		t.Fatalf("second Search: want ErrTavilyCooling, got %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("HTTP calls = %d, want 1 (breaker must fail fast)", got)
	}
}

// After the cooldown deadline passes, a successful call clears the breaker
// and serves normally.
func TestTavilyBreakerClearsAfterCooldownAndSuccess(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, `{"results":[{"title":"Back","url":"https://a.example","content":"ok"}]}`)
	}))
	defer srv.Close()
	b := newTestTavily(srv.URL)
	ctx := context.Background()

	if _, err := b.Search(ctx, "q", 3); err == nil {
		t.Fatal("first Search (403): expected error")
	}
	if _, err := b.Search(ctx, "q", 3); !errors.Is(err, ErrTavilyCooling) {
		t.Fatalf("cooling Search: want ErrTavilyCooling, got %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("HTTP calls while cooling = %d, want 1", got)
	}

	// Expire the cooldown, then a success must serve and clear the breaker.
	b.coolUntil.Store(time.Now().Add(-time.Second).UnixNano())
	results, err := b.Search(ctx, "q", 3)
	if err != nil {
		t.Fatalf("Search after expiry: %v", err)
	}
	if len(results) != 1 || results[0].Title != "Back" {
		t.Fatalf("unexpected results after expiry: %+v", results)
	}
	if got := b.coolUntil.Load(); got != 0 {
		t.Fatalf("coolUntil = %d after success, want 0 (cleared)", got)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("HTTP calls = %d, want 2", got)
	}
}

// tavilyRetryAfterCooldown parses seconds/dates and clamps to [1m, 30m].
func TestTavilyRetryAfterCooldown(t *testing.T) {
	cases := []struct {
		header string
		want   time.Duration
	}{
		{"", tavilyCoolRateLimited},
		{"120", 2 * time.Minute},
		{"10", tavilyCoolMin},
		{"999999", tavilyCoolMax},
		{"nonsense", tavilyCoolRateLimited},
	}
	for _, tc := range cases {
		if got := tavilyRetryAfterCooldown(tc.header); got != tc.want {
			t.Errorf("tavilyRetryAfterCooldown(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
	// HTTP-date ~2m out lands inside the clamp, past the 1m floor.
	d := tavilyRetryAfterCooldown(time.Now().Add(2 * time.Minute).UTC().Format(http.TimeFormat))
	if d < tavilyCoolMin || d > tavilyCoolMax {
		t.Errorf("HTTP-date cooldown = %v, want within [%v, %v]", d, tavilyCoolMin, tavilyCoolMax)
	}
}

// Cached Search results are cloned on return: stamping Provider on a
// returned slice must not corrupt the cache entry.
func TestTavilySearchCacheCloneOnReturn(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"results":[{"title":"First","url":"https://a.example","content":"snippet"}]}`)
	}))
	defer srv.Close()
	b := newTestTavily(srv.URL)
	ctx := context.Background()

	first, err := b.Search(ctx, "q", 5)
	if err != nil {
		t.Fatalf("first Search: %v", err)
	}
	first[0].Provider = "mutated"
	first[0].Title = "mutated"

	second, err := b.Search(ctx, "q", 5)
	if err != nil {
		t.Fatalf("second Search: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("HTTP calls = %d, want 1 (cache hit)", got)
	}
	if second[0].Provider != ProviderTavily || second[0].Title != "First" {
		t.Errorf("cached result corrupted by caller mutation: %+v", second[0])
	}
}

// The provider stamp is how web_search and fetch_page show which backend
// answered; Tavily must leave it on both kinds of answer.
func TestTavilyStampsProvider(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"results":[{"title":"First","url":"https://a.example","content":"snippet a"}]}`)
	}))
	defer srv.Close()
	b := newTestTavily(srv.URL)

	results, err := b.Search(context.Background(), "q", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	for i, r := range results {
		if r.Provider != ProviderTavily {
			t.Errorf("result %d provider = %q, want %q", i, r.Provider, ProviderTavily)
		}
	}

	extract := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"results":[{"url":"https://a.example/post","raw_content":"Body text."}],"failed_results":[]}`)
	}))
	defer extract.Close()
	b = newTestTavily(extract.URL)

	page, err := b.FetchPage(context.Background(), "https://www.a.example/post")
	if err != nil {
		t.Fatalf("FetchPage: %v", err)
	}
	if page.Provider != ProviderTavily {
		t.Errorf("page provider = %q, want %q", page.Provider, ProviderTavily)
	}
	if b.Name() != ProviderTavily {
		t.Errorf("Name() = %q, want %q", b.Name(), ProviderTavily)
	}
}

func TestTavilyCachesSearchAndPrepopulatesFetchCache(t *testing.T) {
	var searchCalls, extractCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			searchCalls.Add(1)
			_, _ = io.WriteString(w, `{"results":[
				{"title":"Inline Page","url":"https://a.example/doc","content":"short snippet","raw_content":"# Full Markdown\n\nComplete body from search."},
				{"title":"Snippet Only","url":"https://b.example/doc","content":"only snippet"}
			]}`)
		case "/extract":
			extractCalls.Add(1)
			_, _ = io.WriteString(w, `{"results":[{"url":"https://b.example/doc","raw_content":"Extracted body."}],"failed_results":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	b := newTestTavily(srv.URL)
	ctx := context.Background()

	// First Search hits /search; second identical Search is served from cache.
	if _, err := b.Search(ctx, "golang", 5); err != nil {
		t.Fatalf("first Search: %v", err)
	}
	if _, err := b.Search(ctx, "golang", 5); err != nil {
		t.Fatalf("second Search: %v", err)
	}
	if got := searchCalls.Load(); got != 1 {
		t.Fatalf("searchCalls = %d, want 1 (cached)", got)
	}

	// FetchPage for a URL whose raw_content arrived in /search hits fetchCache
	// with zero /extract calls.
	pageA, err := b.FetchPage(ctx, "https://a.example/doc")
	if err != nil {
		t.Fatalf("FetchPage inline URL: %v", err)
	}
	if !strings.Contains(pageA.Text, "Complete body from search.") || pageA.Title != "Inline Page" {
		t.Errorf("unexpected cached pageA: %+v", pageA)
	}
	if got := extractCalls.Load(); got != 0 {
		t.Fatalf("extractCalls after inline hit = %d, want 0", got)
	}

	// FetchPage for a URL without inline raw_content calls /extract once and
	// caches the result for subsequent fetches.
	if _, err := b.FetchPage(ctx, "https://b.example/doc"); err != nil {
		t.Fatalf("first FetchPage extract URL: %v", err)
	}
	if _, err := b.FetchPage(ctx, "https://b.example/doc"); err != nil {
		t.Fatalf("second FetchPage extract URL: %v", err)
	}
	if got := extractCalls.Load(); got != 1 {
		t.Fatalf("extractCalls = %d, want 1 (cached)", got)
	}
}
