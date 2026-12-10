package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/search"
)

type scriptedSearchProvider struct {
	events []provider.StreamEvent
	calls  *atomic.Int32
	last   *provider.StreamRequest
}

func (p scriptedSearchProvider) ID() string { return "test" }
func (p scriptedSearchProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "test-model"}}
}
func (p scriptedSearchProvider) StreamChat(_ context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	if p.calls != nil {
		p.calls.Add(1)
	}
	if p.last != nil {
		*p.last = req
	}
	ch := make(chan provider.StreamEvent, len(p.events))
	for _, evt := range p.events {
		ch <- evt
	}
	close(ch)
	return ch, nil
}

func TestOneShotLLMReturnsStreamErrors(t *testing.T) {
	p := scriptedSearchProvider{events: []provider.StreamEvent{
		{Type: provider.EventTextDelta, Text: "partial answer"},
		{Type: provider.EventError, Error: "stream disconnected"},
	}}

	got, _, err := oneShotLLM(context.Background(), p, "test-model", "system", "user", 100)
	if err == nil {
		t.Fatalf("oneShotLLM returned partial output without an error: %q", got)
	}
	if got != "" {
		t.Fatalf("oneShotLLM returned partial output on stream failure: %q", got)
	}
}

func TestTuning(t *testing.T) {
	// No override → the built-in defaults.
	lr := &LoopRunner{}
	if got := lr.tuning(); got.fetchTopK != defaultSearchFetchTopK ||
		got.pageChars != defaultSearchPageChars {
		t.Fatalf("no override: got %+v, want defaults", got)
	}

	// A configured value from the settings screen (carried on the runner) is the
	// default, so the database owns the value and the env is only an override.
	setup := &LoopRunner{SearchFetchTopK: 6, SearchPageChars: 7500}
	if got := setup.tuning(); got.fetchTopK != 6 || got.pageChars != 7500 {
		t.Fatalf("configured: got %+v, want {6,7500}", got)
	}

	// An environment override still beats the configured value, so a deployment
	// can tune the pipeline without a rebuild.
	t.Setenv(fetchTopKEnv, "8")
	t.Setenv(pageCharsEnv, "12000")
	if got := setup.tuning(); got.fetchTopK != 8 || got.pageChars != 12000 {
		t.Fatalf("env over configured: got %+v, want {8,12000}", got)
	}

	// Out-of-range values are clamped rather than handed to the pipeline.
	t.Setenv(fetchTopKEnv, "100")
	t.Setenv(pageCharsEnv, "50")
	if got := lr.tuning(); got.fetchTopK != maxSearchFetchTopK || got.pageChars != minSearchPageChars {
		t.Fatalf("clamped: got %+v, want {%d,%d}", got, maxSearchFetchTopK, minSearchPageChars)
	}

	// An unparseable value falls back to the default instead of failing the run.
	t.Setenv(fetchTopKEnv, "lots")
	t.Setenv(pageCharsEnv, "")
	if got := lr.tuning(); got.fetchTopK != defaultSearchFetchTopK ||
		got.pageChars != defaultSearchPageChars {
		t.Fatalf("unparseable: got %+v, want defaults", got)
	}
}

func TestExtractFirstURL(t *testing.T) {
	tests := map[string]string{
		"https://go.dev/doc":            "https://go.dev/doc",
		"1. https://go.dev/doc install": "https://go.dev/doc",
		"see [x](https://go.dev/x).":    "https://go.dev/x",
		"<http://a.b/c>":                "http://a.b/c",
		"no url here":                   "",
		"trailing http://a.b/c,":        "http://a.b/c",
	}
	for in, want := range tests {
		if got := extractFirstURL(in); got != want {
			t.Errorf("extractFirstURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFirstInt(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"3", 3, true},
		{"  12 ", 12, true},
		{"pick 7 please", 7, true},
		{"none", 0, false},
		{"", 0, false},
		// Overflow-safe: a huge digit run must not wrap into a small index.
		{"99999999999999999999", 0, false},
		{"pick 99999999999999999999 please", 0, false},
		{"1000001", 0, false},
		{"1000000", 1000000, true},
	}
	for _, c := range cases {
		got, ok := firstInt(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("firstInt(%q) = (%d,%v), want (%d,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestParsePickIndex(t *testing.T) {
	picks := []struct {
		in   string
		want int
	}{
		{"2", 2},
		{"2.", 2},
		{"- 3", 3},
		{"4)", 4},
		{"  1  ", 1},
		{"* 2", 2},
		{"3:", 3},
		{"2;", 2},
		{"2,", 2},
		{"12.", 12},
	}
	for _, c := range picks {
		if got, ok := parsePickIndex(c.in); !ok || got != c.want {
			t.Errorf("parsePickIndex(%q) = (%d,%v), want (%d,true)", c.in, got, ok, c.want)
		}
	}
	rejects := []string{
		"Source 3 says the 2024 numbers",
		"the 2024 report",
		"just some words 5 things",
		"",
		"-",
		"2 3",
		"99999999999999999999",
	}
	for _, in := range rejects {
		if got, ok := parsePickIndex(in); ok {
			t.Errorf("parsePickIndex(%q) = (%d,true), want rejection", in, got)
		}
	}
}

func TestURLKeyAndDomain(t *testing.T) {
	if urlKey(" https://a.b/c/ ") != "https://a.b/c" {
		t.Errorf("urlKey trailing-slash/space normalisation failed")
	}
	if domainOf("https://www.go.dev/doc/install") != "go.dev" {
		t.Errorf("domainOf should strip www and path")
	}
	if domainOf("not a url") != "not a url" {
		t.Errorf("domainOf should return input when unparseable")
	}
}

func TestIsJunkResultHost(t *testing.T) {
	junk := []string{
		"https://www.google.us/",
		"https://google.com/search?q=x",
		"https://accounts.google.com/signin",
		"https://maps.google.com/",
		"https://translate.google.com/",
		"https://bing.com/",
		"https://duckduckgo.com/",
	}
	for _, u := range junk {
		if !isJunkResultHost(u) {
			t.Errorf("isJunkResultHost(%q) = false, want true", u)
		}
	}
	good := []string{
		"https://go.dev/doc",
		"https://github.com/golang/go",
		"https://stackoverflow.com/q/1",
		"https://cloud.google.com/docs",
		"https://developers.google.com/apis",
		"https://firebase.google.com/docs",
		"https://support.google.com/chrome",
		"https://research.google.com/pubs",
	}
	for _, u := range good {
		if isJunkResultHost(u) {
			t.Errorf("isJunkResultHost(%q) = true, want false", u)
		}
	}
}

func TestPickFromLine(t *testing.T) {
	candidates := []search.SearchResult{
		{Title: "A", URL: "https://a.dev/x"},
		{Title: "B", URL: "https://b.dev/y"},
		{Title: "C", URL: "https://c.dev/z"},
	}
	byURL := map[string]search.SearchResult{}
	for _, c := range candidates {
		byURL[urlKey(c.URL)] = c
	}

	// by index
	if c, ok := pickFromLine("2", candidates, byURL); !ok || c.Title != "B" {
		t.Errorf("index pick failed: %+v ok=%v", c, ok)
	}
	// by real URL
	if c, ok := pickFromLine("https://c.dev/z", candidates, byURL); !ok || c.Title != "C" {
		t.Errorf("url pick failed: %+v ok=%v", c, ok)
	}
	// hallucinated URL is rejected (not in candidate set)
	if _, ok := pickFromLine("https://evil.example/hallucinated", candidates, byURL); ok {
		t.Errorf("hallucinated URL should be rejected")
	}
	// out-of-range index rejected
	if _, ok := pickFromLine("9", candidates, byURL); ok {
		t.Errorf("out-of-range index should be rejected")
	}
	// no signal
	if _, ok := pickFromLine("just some words", candidates, byURL); ok {
		t.Errorf("line with no number/url should be rejected")
	}
	// Strict pick shapes pick; prose carrying a number does not.
	for line, want := range map[string]string{"2.": "B", "- 3": "C", "1)": "A"} {
		if c, ok := pickFromLine(line, candidates, byURL); !ok || c.Title != want {
			t.Errorf("pickFromLine(%q) = %+v ok=%v, want candidate %s", line, c, ok, want)
		}
	}
	for _, line := range []string{
		"Source 3 says the 2024 numbers...",
		"the 2024 report",
		"just some words 5 things",
		"99999999999999999999",
	} {
		if _, ok := pickFromLine(line, candidates, byURL); ok {
			t.Errorf("pickFromLine(%q) should be rejected (prose/huge number)", line)
		}
	}
}

func TestAppendSourcesIfMissing(t *testing.T) {
	pages := []search.PageContent{{URL: "https://a.dev/x", Title: "A"}}
	picks := []search.SearchResult{{URL: "https://b.dev/y", Title: "B"}}

	// already has a section → unchanged
	withSection := "# Answer\n\n## Sources\n1. x"
	if got := appendSourcesIfMissing(withSection, picks, pages); got != withSection {
		t.Errorf("should not append when Sources already present")
	}

	// prefers fetched pages
	got := appendSourcesIfMissing("# Answer", picks, pages)
	if !containsAll(got, "## Sources", "https://a.dev/x", "A") {
		t.Errorf("expected sources from fetched pages, got:\n%s", got)
	}

	// falls back to picks when no pages were fetched
	got = appendSourcesIfMissing("# Answer", picks, nil)
	if !containsAll(got, "## Sources", "https://b.dev/y") {
		t.Errorf("expected sources from picks fallback, got:\n%s", got)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		found := false
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// TestSearchFetch_SurvivesAPanickingFetch pins the recover in searchFetch.
//
// The fetches run on their own goroutines, where an unrecovered panic is not
// this function's problem but the whole process's: it would take down every
// session the server is serving, not just this search. A nil SearchBridge gives
// a fetch that panics for real (calling FetchPage on a nil interface), so
// without the recover this test does not fail — it kills the test binary.
//
// The contract is that a panicking fetch is dropped like a failing one.
func TestSearchFetch_SurvivesAPanickingFetch(t *testing.T) {
	lr := &LoopRunner{} // nil SearchBridge → FetchPage panics on b.baseURL
	picks := []search.SearchResult{
		{URL: "https://example.com/one"},
		{URL: "https://example.com/two"},
	}

	pages := lr.searchFetch(context.Background(), picks)

	if len(pages) != 0 {
		t.Fatalf("panicking fetches should be dropped, got %d pages", len(pages))
	}
}

func TestSplitSearchQuery(t *testing.T) {
	q, full := splitSearchQuery("go 1.24 release notes\n\nAdditional context: focus on stdlib")
	if q != "go 1.24 release notes" {
		t.Errorf("searchQuery = %q, want %q", q, "go 1.24 release notes")
	}
	if full != "go 1.24 release notes\n\nAdditional context: focus on stdlib" {
		t.Errorf("fullQuery = %q", full)
	}

	q2, full2 := splitSearchQuery("  plain query  ")
	if q2 != "plain query" || full2 != "plain query" {
		t.Errorf("plain query split = (%q, %q)", q2, full2)
	}
}

func TestSearchRank_ShortCircuitsAndSetsLowEffort(t *testing.T) {
	var calls atomic.Int32
	var lastReq provider.StreamRequest
	p := scriptedSearchProvider{
		events: []provider.StreamEvent{{Type: provider.EventTextDelta, Text: "2\n1\n"}},
		calls:  &calls,
		last:   &lastReq,
	}
	lr := &LoopRunner{}
	tune := searchTuning{fetchTopK: 2, pageChars: 6000}

	// When len(candidates) <= fetchTopK, searchRank must short-circuit without
	// making an LLM round trip.
	two := []search.SearchResult{
		{Title: "One", URL: "https://a.dev/1"},
		{Title: "Two", URL: "https://b.dev/2"},
	}
	picks := lr.searchRank(context.Background(), p, "test-model", "q", two, tune)
	if len(picks) != 2 || calls.Load() != 0 {
		t.Fatalf("short-circuit: got %d picks and %d LLM calls, want 2 picks and 0 calls", len(picks), calls.Load())
	}

	// When len(candidates) > fetchTopK, searchRank calls the LLM with EffortLow
	// and searchRankMaxTokens.
	three := append(two, search.SearchResult{Title: "Three", URL: "https://c.dev/3"})
	picks = lr.searchRank(context.Background(), p, "test-model", "q", three, tune)
	if calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call, got %d", calls.Load())
	}
	if lastReq.Effort != provider.EffortLow {
		t.Errorf("Effort = %q, want %q", lastReq.Effort, provider.EffortLow)
	}
	if lastReq.MaxTokens != searchRankMaxTokens {
		t.Errorf("MaxTokens = %d, want %d", lastReq.MaxTokens, searchRankMaxTokens)
	}
	if len(picks) != 2 || picks[0].Title != "Two" || picks[1].Title != "One" {
		t.Errorf("ranked picks = %+v, want [Two, One]", picks)
	}
}

// TestSearchRank_TruncatedRankerFallsBackToTopResults pins the guard that turns
// a ranker which ran out of budget mid-thought into a failed call. The
// reasoning stream is number-shaped prose here — exactly what beam@low writes
// when the cap is spent before the first pick — so a regression would parse it
// as picks (Two, One) instead of falling back.
func TestSearchRank_TruncatedRankerFallsBackToTopResults(t *testing.T) {
	var calls atomic.Int32
	length := "length"
	p := scriptedSearchProvider{
		events: []provider.StreamEvent{
			{Type: provider.EventReasoning, Text: "2\n1\n"},
			{Type: provider.EventFinish, FinishReason: &length},
		},
		calls: &calls,
	}
	lr := &LoopRunner{}
	tune := searchTuning{fetchTopK: 2, pageChars: 6000}
	candidates := []search.SearchResult{
		{Title: "One", URL: "https://a.dev/1"},
		{Title: "Two", URL: "https://b.dev/2"},
		{Title: "Three", URL: "https://c.dev/3"},
	}

	picks := lr.searchRank(context.Background(), p, "test-model", "q", candidates, tune)
	if calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call, got %d", calls.Load())
	}
	if len(picks) != 2 || picks[0].Title != "One" || picks[1].Title != "Two" {
		t.Fatalf("picks = %+v, want the top-results fallback [One, Two]", picks)
	}
}

// TestSearchRank_ReasoningAnswerWithStopIsUsed keeps the reasoning fallback
// honest: a thinking model that genuinely answers as reasoning and stops on
// its own is still an answer. Without this, the guard above invites deleting
// the substitution altogether.
func TestSearchRank_ReasoningAnswerWithStopIsUsed(t *testing.T) {
	var calls atomic.Int32
	stop := "stop"
	p := scriptedSearchProvider{
		events: []provider.StreamEvent{
			{Type: provider.EventReasoning, Text: "2\n1\n"},
			{Type: provider.EventFinish, FinishReason: &stop},
		},
		calls: &calls,
	}
	lr := &LoopRunner{}
	tune := searchTuning{fetchTopK: 2, pageChars: 6000}
	candidates := []search.SearchResult{
		{Title: "One", URL: "https://a.dev/1"},
		{Title: "Two", URL: "https://b.dev/2"},
		{Title: "Three", URL: "https://c.dev/3"},
	}

	picks := lr.searchRank(context.Background(), p, "test-model", "q", candidates, tune)
	if calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call, got %d", calls.Load())
	}
	if len(picks) != 2 || picks[0].Title != "Two" || picks[1].Title != "One" {
		t.Fatalf("picks = %+v, want [Two, One] parsed from the reasoning stream", picks)
	}
}

// TestSearchRank_MissingFinishKeepsTheReasoningSubstitution pins the case an
// OpenAI-compatible endpoint that omits finish_reason on its last chunk
// produces: no finish event at all must behave exactly as before the guard.
func TestSearchRank_MissingFinishKeepsTheReasoningSubstitution(t *testing.T) {
	var calls atomic.Int32
	p := scriptedSearchProvider{
		events: []provider.StreamEvent{
			{Type: provider.EventReasoning, Text: "2\n1\n"},
		},
		calls: &calls,
	}
	lr := &LoopRunner{}
	tune := searchTuning{fetchTopK: 2, pageChars: 6000}
	candidates := []search.SearchResult{
		{Title: "One", URL: "https://a.dev/1"},
		{Title: "Two", URL: "https://b.dev/2"},
		{Title: "Three", URL: "https://c.dev/3"},
	}

	picks := lr.searchRank(context.Background(), p, "test-model", "q", candidates, tune)
	if calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call, got %d", calls.Load())
	}
	if len(picks) != 2 || picks[0].Title != "Two" || picks[1].Title != "One" {
		t.Fatalf("picks = %+v, want [Two, One] parsed from the reasoning stream", picks)
	}
}

// The webText limit counts RUNES, not bytes: pageChars is a character
// budget, so a multi-byte page gets its full character count rather than
// half of it, and the cut still lands on a rune boundary.
func TestWebTextLimitCountsRunes(t *testing.T) {
	got := webText(strings.Repeat("é", 100), 10, true)
	if n := utf8.RuneCountInString(got); n != 10 {
		t.Errorf("webText limit 10 over 100 é runes: got %d runes (%q), want 10", n, got)
	}
	if !utf8.ValidString(got) {
		t.Errorf("webText produced invalid UTF-8: %q", got)
	}
	if got := trimToRunes("hello", 100); got != "hello" {
		t.Errorf("trimToRunes over-long limit = %q, want untouched", got)
	}
	if got := trimToRunes("hello", 0); got != "" {
		t.Errorf("trimToRunes limit 0 = %q, want empty", got)
	}
}

// Titles are capped at 200 runes and the snippet fallback at 1000, on both the
// fetched-page and the snippet-only renderings, so a hostile title/snippet
// cannot bloat either prompt unbounded.
func TestBuildSourceMaterial_CapsTitlesAndSnippetFallback(t *testing.T) {
	longTitle := strings.Repeat("t", 300)
	got := buildSourceMaterial(nil, []search.PageContent{{
		Title: longTitle, URL: "https://x.example", Text: "body",
	}}, searchTuning{fetchTopK: 4, pageChars: 6000})
	if strings.Contains(got, strings.Repeat("t", 201)) {
		t.Errorf("page title was not capped at 200 runes")
	}
	got = buildSourceMaterial([]search.SearchResult{{
		Title: longTitle, URL: "https://x.example", Snippet: strings.Repeat("s", 1500),
	}}, nil, searchTuning{fetchTopK: 4, pageChars: 6000})
	if strings.Contains(got, strings.Repeat("t", 201)) {
		t.Errorf("fallback title was not capped at 200 runes")
	}
	if strings.Contains(got, strings.Repeat("s", 1001)) {
		t.Errorf("fallback snippet was not capped at 1000 runes")
	}
}

// A nil Registry (tests, partial wiring) must not panic: the immutable
// startup default answers, adopting its first model when none was named.
func TestResolveSearchProvider_NilRegistryUsesDefaultProvider(t *testing.T) {
	lr := &LoopRunner{DefaultProvider: scriptedSearchProvider{}}
	p, model := lr.resolveSearchProvider("", "")
	if p == nil || model != "test-model" {
		t.Fatalf("nil Registry, no model: got (%v,%q), want the default provider and its first model", p, model)
	}
	p, model = lr.resolveSearchProvider("named-model", "")
	if p == nil || model != "named-model" {
		t.Fatalf("nil Registry, named model: got (%v,%q), want the default provider and the named model", p, model)
	}
	p, model = (&LoopRunner{}).resolveSearchProvider("", "")
	if p != nil || model != "" {
		t.Fatalf("nil Registry and nil default: got (%v,%q), want (nil,\"\")", p, model)
	}
}

func TestBuildSourceMaterial_FallbackUsesRankedPicks(t *testing.T) {
	picks := []search.SearchResult{
		{Title: "RankedFirst", URL: "https://best.dev/doc", Snippet: "authoritative snippet"},
	}
	got := buildSourceMaterial(picks, nil, searchTuning{fetchTopK: 4, pageChars: 6000})
	if !containsAll(got, "RankedFirst", "https://best.dev/doc", "authoritative snippet") {
		t.Fatalf("fallback source material missing ranked pick:\n%s", got)
	}
}

type fakeFetchBackend struct {
	fetch func(ctx context.Context, url string) (search.PageContent, error)
}

func (f fakeFetchBackend) Name() string { return "fake" }
func (f fakeFetchBackend) Search(context.Context, string, int) ([]search.SearchResult, error) {
	return nil, nil
}
func (f fakeFetchBackend) FetchPage(ctx context.Context, u string) (search.PageContent, error) {
	return f.fetch(ctx, u)
}

func TestSearchFetch_CancelsStragglerAfterQuorum(t *testing.T) {
	lr := &LoopRunner{
		SearchBridge: fakeFetchBackend{
			fetch: func(ctx context.Context, u string) (search.PageContent, error) {
				if u == "https://slow.example/hang" {
					<-ctx.Done()
					return search.PageContent{}, ctx.Err()
				}
				return search.PageContent{URL: u, Title: u, Text: "ok"}, nil
			},
		},
	}
	picks := []search.SearchResult{
		{URL: "https://fast.example/1"},
		{URL: "https://fast.example/2"},
		{URL: "https://slow.example/hang"},
	}
	start := time.Now()
	pages := lr.searchFetch(context.Background(), picks)
	elapsed := time.Since(start)

	if len(pages) != 2 {
		t.Fatalf("got %d pages, want 2 fast pages", len(pages))
	}
	if elapsed >= searchFetchTimeout-time.Second {
		t.Fatalf("searchFetch waited %v (near full timeout %v) instead of cutting off straggler after quorum", elapsed, searchFetchTimeout)
	}
}
