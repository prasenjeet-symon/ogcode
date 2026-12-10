package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// resetFlagCache clears the package-level decision cache between cases:
// featureFlags reuses an answer for half of featureFlagTTL, so a stale entry
// would leak one case's answer into the next.
func resetFlagCache(t *testing.T) {
	t.Helper()
	clear := func() {
		featureFlagCache.mu.Lock()
		featureFlagCache.flags = nil
		featureFlagCache.fetched = time.Time{}
		featureFlagCache.mu.Unlock()
	}
	clear()
	t.Cleanup(clear)
}

// stubDecide points the /decide call at a local server answering with the given
// status and body, and restores the real endpoint and client afterwards. It
// returns a counter of how many times the stub was hit, so a caching test can
// assert the flag is not re-fetched.
func stubDecide(t *testing.T, status int, body string) *int {
	t.Helper()
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	oldURL, oldClient := decideURL, featureFlagHTTPClient
	decideURL, featureFlagHTTPClient = srv.URL, srv.Client()
	t.Cleanup(func() {
		decideURL, featureFlagHTTPClient = oldURL, oldClient
		srv.Close()
	})
	return &hits
}

// TestDevicePanelEnabled pins the device-panel read: only a boolean true under the panel's key turns it on; an absent flag, or
// one carried for another feature, reads as off.
func TestDevicePanelEnabled(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"flag on", `{"featureFlags":{"device-panel":true}}`, true},
		{"flag off", `{"featureFlags":{"device-panel":false}}`, false},
		{"flag absent", `{"featureFlags":{}}`, false},
		{"only another flag", `{"featureFlags":{"some-other-flag":true}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetFlagCache(t)
			stubDecide(t, http.StatusOK, tc.body)
			if got := DevicePanelEnabled("install-abc", featureFlagHTTPTimeout); got != tc.want {
				t.Errorf("DevicePanelEnabled = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestDevicePanelRoutesGatedByFlag pins the HTTP gate: with the flag off the
// device endpoints answer as unknown endpoints and the /scrcpy proxy answers a
// plain 404, so no stream can be opened; with the flag on the endpoints serve
// and the proxy forwards to the configured target.
func TestDevicePanelRoutesGatedByFlag(t *testing.T) {
	srv := newTestServer(t)
	h := srv.routes()

	srv.devicePanelEnabled.Store(false)
	for _, path := range []string{"/api/scrcpy/status", "/api/scrcpy/devices"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s with flag off = %d, want 404 (body %s)", path, rec.Code, rec.Body.String())
		}
		if body := rec.Body.String(); !strings.Contains(body, "no such API endpoint") {
			t.Errorf("GET %s flag-off body = %q, want the unknown-endpoint 404", path, body)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/scrcpy/", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /scrcpy/ with flag off = %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	var cfg map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("decode /api/config: %v (body %s)", err, rec.Body.String())
	}
	if cfg["devicePanelEnabled"] != false {
		t.Errorf("/api/config devicePanelEnabled = %v, want false", cfg["devicePanelEnabled"])
	}

	// Flag on: the API endpoints serve, and the proxy forwards to the target.
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("device-ui"))
	}))
	t.Cleanup(backend.Close)
	setenvScrappyTargetForTest(t, backend.URL)

	srv.devicePanelEnabled.Store(true)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/scrcpy/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/scrcpy/status with flag on = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/scrcpy/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "device-ui") {
		t.Fatalf("GET /scrcpy/ with flag on = %d body %q, want the proxied backend", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("decode /api/config: %v (body %s)", err, rec.Body.String())
	}
	if cfg["devicePanelEnabled"] != true {
		t.Errorf("/api/config devicePanelEnabled = %v, want true", cfg["devicePanelEnabled"])
	}
}
