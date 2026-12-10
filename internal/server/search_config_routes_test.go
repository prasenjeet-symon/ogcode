package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// searchConfigPostBody decodes a POST /api/search/config response generically
// so the tests assert the wire names (restartRequired/restartFields), not
// whatever struct the handler happens to write.
type searchConfigPostBody struct {
	RestartRequired bool     `json:"restartRequired"`
	RestartFields   []string `json:"restartFields"`
}

func postSearchConfig(t *testing.T, srv *Server, cfg session.SearchConfig) searchConfigPostBody {
	t.Helper()
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/search/config", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/search/config = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp searchConfigPostBody
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode POST /api/search/config response: %v (body: %s)", err, rec.Body.String())
	}
	return resp
}

// seedSearchConfig stores a known baseline the POSTs below diff against, so
// each test controls exactly which fields change.
func seedSearchConfig(t *testing.T, srv *Server) session.SearchConfig {
	t.Helper()
	cfg := session.SearchConfig{
		Enabled:        true,
		Provider:       session.SearchProviderNative,
		FetchTopK:      session.DefaultSearchFetchTopK,
		PageChars:      session.DefaultSearchPageChars,
		CacheEnabled:   true,
		CacheSearchTTL: session.DefaultCacheSearchTTL,
		CachePageTTL:   session.DefaultCachePageTTL,
		CacheAnswerTTL: session.DefaultCacheAnswerTTL,
	}
	if err := session.SetSearchConfig(srv.globalDB, &cfg); err != nil {
		t.Fatalf("seed search config: %v", err)
	}
	return cfg
}

func containsField(fields []string, want string) bool {
	for _, f := range fields {
		if f == want {
			return true
		}
	}
	return false
}

// TestSetSearchConfigFetchTopKNeedsRestart pins the honesty contract: a
// fetchTopK change rides a LoopRunner field fixed at startup, so the save must
// report restartRequired listing fetchTopK rather than implying it took effect.
func TestSetSearchConfigFetchTopKNeedsRestart(t *testing.T) {
	srv := newTestServer(t)
	cfg := seedSearchConfig(t, srv)

	cfg.FetchTopK = session.DefaultSearchFetchTopK + 1
	resp := postSearchConfig(t, srv, cfg)
	if !resp.RestartRequired {
		t.Fatalf("restartRequired = false, want true (fields %v)", resp.RestartFields)
	}
	if !containsField(resp.RestartFields, "fetchTopK") {
		t.Fatalf("restartFields = %v, want it to list fetchTopK", resp.RestartFields)
	}
}

// TestSetSearchConfigTTLAppliesLive pins the other half: cache TTLs (and the
// cache toggle) now apply live via webCache.Configure, so a TTL-only change
// must NOT claim a restart is needed.
func TestSetSearchConfigTTLAppliesLive(t *testing.T) {
	srv := newTestServer(t)
	cfg := seedSearchConfig(t, srv)

	cfg.CacheSearchTTL++
	cfg.CacheAnswerTTL++
	resp := postSearchConfig(t, srv, cfg)
	if resp.RestartRequired {
		t.Fatalf("restartRequired = true (fields %v), want false for a TTL-only change", resp.RestartFields)
	}
	if len(resp.RestartFields) != 0 {
		t.Fatalf("restartFields = %v, want empty", resp.RestartFields)
	}
}

// TestSetSearchConfigUnchangedNeedsNoRestart covers the no-op save: echoing
// the stored config back reports no restart and no fields.
func TestSetSearchConfigUnchangedNeedsNoRestart(t *testing.T) {
	srv := newTestServer(t)
	cfg := seedSearchConfig(t, srv)

	resp := postSearchConfig(t, srv, cfg)
	if resp.RestartRequired || len(resp.RestartFields) != 0 {
		t.Fatalf("restartRequired = %v fields = %v, want false/[] for an unchanged save", resp.RestartRequired, resp.RestartFields)
	}
}

// TestValidateSearchKeyEmptyKey pins the offline path of the validate
// endpoint: with no submitted key, no stored key and no env key, it answers
// 200 {ok:false} with the empty-key error — no network call is made.
func TestValidateSearchKeyEmptyKey(t *testing.T) {
	srv := newTestServer(t)
	t.Setenv("TAVILY_API_KEY", "")
	seedSearchConfig(t, srv) // stored TavilyAPIKey is empty

	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/search/config/validate",
		strings.NewReader(`{"tavilyApiKey":""}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST validate = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode validate response: %v (body: %s)", err, rec.Body.String())
	}
	if resp.OK {
		t.Fatalf("ok = true, want false for an empty key (body: %s)", rec.Body.String())
	}
	if !strings.Contains(resp.Error, "no API key") {
		t.Fatalf("error = %q, want the empty-key error", resp.Error)
	}
}

// TestValidateSearchKeyBodyTooLarge pins the 64 KiB cap: an oversized body is
// a 400 invalid request, rejected before any key handling or network call.
func TestValidateSearchKeyBodyTooLarge(t *testing.T) {
	srv := newTestServer(t)

	oversized := `{"tavilyApiKey":"` + strings.Repeat("k", 64<<10) + `"}`
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/search/config/validate",
		strings.NewReader(oversized)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST validate with oversized body = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
	}
}
