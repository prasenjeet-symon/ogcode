package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/proxy"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// TestProxyRoutes exercises the Settings→General proxy row: read the
// empty state, store a socks5 tunnel, see it applied to the live
// resolver, and refuse an unusable scheme.
func TestProxyRoutes(t *testing.T) {
	srv := newTestServer(t)
	h := srv.routes()

	for _, name := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(name, "")
	}
	defer proxy.Set(proxy.Config{})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/proxy", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/proxy = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var state struct {
		HTTP          string `json:"http"`
		HTTPS         string `json:"https"`
		All           string `json:"all"`
		NoProxy       string `json:"noProxy"`
		EnvSet        bool   `json:"envSet"`
		EnvNoProxySet bool   `json:"envNoProxySet"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if state.All != "" || state.NoProxy != "" || state.EnvSet || state.EnvNoProxySet {
		t.Fatalf("initial state = %+v, want all empty with no env", state)
	}

	// Store the reported fix: ssh -D's socks5 listener as the catch-all.
	rec = httptest.NewRecorder()
	body := strings.NewReader(`{"all":"socks5://127.0.0.1:1089","noProxy":"internal.local"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/proxy", body)
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/proxy = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if state.All != "socks5://127.0.0.1:1089" || state.NoProxy != "internal.local" {
		t.Fatalf("state after set = %+v, want the stored tunnel", state)
	}
	if stored, err := session.GetProxyConfig(srv.globalDB); err != nil || stored.All != "socks5://127.0.0.1:1089" {
		t.Fatalf("stored proxy = %+v, %v; want the socks5 tunnel", stored, err)
	}
	if cur := proxy.Current(); cur.All != "socks5://127.0.0.1:1089" {
		t.Fatalf("live resolver = %+v, want the tunnel applied without restart", cur)
	}

	// A scheme net/http cannot speak is refused, and the stored value
	// survives the refusal.
	rec = httptest.NewRecorder()
	body = strings.NewReader(`{"all":"ftp://proxy.example:21"}`)
	req = httptest.NewRequest(http.MethodPost, "/api/proxy", body)
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST bad scheme = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
	}
	if stored, err := session.GetProxyConfig(srv.globalDB); err != nil || stored.All != "socks5://127.0.0.1:1089" {
		t.Fatalf("stored proxy after refusal = %+v, %v; want unchanged", stored, err)
	}

	// Clearing returns to env-only.
	rec = httptest.NewRecorder()
	body = strings.NewReader(`{"all":"","noProxy":""}`)
	req = httptest.NewRequest(http.MethodPost, "/api/proxy", body)
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST clear = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if stored, err := session.GetProxyConfig(srv.globalDB); err != nil || !stored.Empty() {
		t.Fatalf("stored proxy after clear = %+v, %v; want empty", stored, err)
	}
}
