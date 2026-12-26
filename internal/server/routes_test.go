package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
	"github.com/prasenjeet-symon/ogcode/internal/panebrowser"
)

// routeRequest drives the real router with a loopback peer and the given Host
// and Origin headers (an empty origin sends no Origin header).
func routeRequest(t *testing.T, h http.Handler, method, path, host, origin string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if method == http.MethodPost {
		req = httptest.NewRequest(method, path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.RemoteAddr = "127.0.0.1:52103"
	if host != "" {
		req.Host = host
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestCORSReflectsOnlySameHostOrigin pins contract C4's CORS half: an Origin
// is echoed only when it is the request's own host:port (defaults normalized),
// a foreign Origin gets no ACAO header, and its OPTIONS preflight is refused
// instead of answered 204.
func TestCORSReflectsOnlySameHostOrigin(t *testing.T) {
	srv := newTestServer(t)
	h := srv.routes()

	// Same-host preflight: 204 and the Origin echoed.
	rec := routeRequest(t, h, http.MethodOptions, "/api/models", "localhost:9595", "http://localhost:9595")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("same-host preflight = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:9595" {
		t.Errorf("same-host preflight ACAO = %q, want the origin echoed", got)
	}

	// A default port normalizes on both sides: Host localhost is port 80 for
	// an http request, and http://localhost names port 80 too.
	rec = routeRequest(t, h, http.MethodOptions, "/api/models", "localhost", "http://localhost")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("default-port preflight = %d, want 204", rec.Code)
	}

	// Foreign origins: no preflight grant and no ACAO header.
	foreign := []string{
		"https://evil.example",
		"http://localhost:5173", // a different port is a different origin
		"http://localhost.evil.example",
		"http://127.0.0.1:9595", // a different hostname is a different origin
		"null",
		"chrome-extension://ogcode-test",
	}
	for _, origin := range foreign {
		rec = routeRequest(t, h, http.MethodOptions, "/api/models", "localhost:9595", origin)
		if rec.Code != http.StatusForbidden {
			t.Errorf("OPTIONS with Origin %q = %d, want 403", origin, rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("OPTIONS with Origin %q echoed ACAO %q", origin, got)
		}
	}

	// On an ordinary request a foreign Origin is not stamped with ACAO (the
	// route still answers — the browser-control surface has its own gate).
	rec = routeRequest(t, h, http.MethodGet, "/api/models", "localhost:9595", "https://evil.example")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET with foreign Origin = %d, want 200 (no CORS grant, but not refused)", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("GET with foreign Origin echoed ACAO %q", got)
	}

	// Same-host request and a request with no Origin both pass, ACAO only on
	// the former.
	rec = routeRequest(t, h, http.MethodGet, "/api/models", "localhost:9595", "http://localhost:9595")
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:9595" {
		t.Errorf("same-host GET = %d ACAO %q, want 200 echoed", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}
	rec = routeRequest(t, h, http.MethodGet, "/api/models", "localhost:9595", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("Origin-less GET = %d ACAO %q, want 200 without ACAO", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}
}

// TestBrowserControlSurfaceHostOriginGate pins contract C4's gate on the
// browser-control surface: a foreign Origin, a non-loopback Host and a
// tunnel-style Host are refused 403, while a loopback Host with its own Origin
// (or none) reaches the handler. Routes outside the surface are not gated.
func TestBrowserControlSurfaceHostOriginGate(t *testing.T) {
	t.Setenv("OGCODE_ELECTRON_DIR", t.TempDir())
	srv := newTestServer(t)
	srv.browserBridge = browser.New()
	srv.paneBrowser = panebrowser.NewManager(t.TempDir(), nil)
	defer srv.paneBrowser.Close()
	h := srv.routes()

	gated := []struct{ method, path string }{
		{http.MethodGet, "/api/browser/pair"},
		{http.MethodPost, "/api/browser/pair"},
		{http.MethodGet, "/api/browser/status"},
		{http.MethodGet, "/api/pane-browser/status?session=ses_a"},
		{http.MethodGet, "/api/pane-browser/ws?session=ses_a"},
		{http.MethodPost, "/api/desktop/attach"},
		{http.MethodPost, "/api/desktop/detach"},
		{http.MethodGet, "/api/desktop/status"},
		{http.MethodPost, "/api/desktop/identity"},
	}

	// A foreign Origin on a loopback host is refused.
	for _, rt := range gated {
		rec := routeRequest(t, h, rt.method, rt.path, "localhost:9595", "http://localhost:5173")
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with foreign Origin = %d, want 403 (body: %s)", rt.method, rt.path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "token") {
			t.Errorf("%s %s leaked token material to a foreign Origin: %s", rt.method, rt.path, rec.Body.String())
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("%s %s with foreign Origin echoed ACAO %q", rt.method, rt.path, got)
		}
	}

	// A non-loopback Host — LAN address or a tunnel hostname — is refused even
	// with a loopback peer and no Origin.
	for _, host := range []string{"192.168.1.20:9595", "ogcode.example.com", "abc.trycloudflare.com", "example.com"} {
		for _, rt := range gated {
			rec := routeRequest(t, h, rt.method, rt.path, host, "")
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s %s with Host %q = %d, want 403 (body: %s)", rt.method, rt.path, host, rec.Code, rec.Body.String())
			}
		}
	}

	// A loopback Host — with its own Origin or with no Origin at all — passes
	// the gate and reaches the handler (whatever that answers).
	loopback := []struct{ host, origin string }{
		{"127.0.0.1:9595", "http://127.0.0.1:9595"},
		{"localhost:9595", "http://localhost:9595"},
		{"[::1]:9595", "http://[::1]:9595"},
		{"127.0.0.1:9595", ""},
		{"localhost:9595", ""},
	}
	for _, lh := range loopback {
		for _, rt := range gated {
			rec := routeRequest(t, h, rt.method, rt.path, lh.host, lh.origin)
			if rec.Code == http.StatusForbidden {
				t.Errorf("%s %s with loopback Host %q Origin %q = 403, want allowed (body: %s)", rt.method, rt.path, lh.host, lh.origin, rec.Body.String())
			}
		}
	}

	// Routes outside the browser-control surface keep working from a foreign
	// Host/Origin: the gate is scoped to the control routes.
	rec := routeRequest(t, h, http.MethodGet, "/api/models", "example.com", "https://evil.example")
	if rec.Code != http.StatusOK {
		t.Errorf("GET /api/models with foreign Host/Origin = %d, want 200", rec.Code)
	}
}

// TestBrowserStatusReportsConnectedOnAColdManager pins contract C3 (M1): the
// BrowserStatus closure at server.go builds
// panebrowser.OR{Primary: s.browserBridge, Fallback: s.paneBrowser} and calls
// Status() — the value the first turn's browser steer gates on. With no pane
// created yet (a fresh session) and no extension paired, that status must
// still report connected with a granted pane tab when a Chromium binary is
// available, or the steer is never emitted.
func TestBrowserStatusReportsConnectedOnAColdManager(t *testing.T) {
	if !panebrowser.Available() {
		t.Skip("no Chromium binary available for the built-in pane")
	}
	srv := newTestServer(t)
	srv.browserBridge = browser.New() // an unpaired bridge, as on a fresh boot
	srv.paneBrowser = panebrowser.NewManager(t.TempDir(), nil)
	defer srv.paneBrowser.Close()
	if p := srv.paneBrowser.ActivePane(); p != nil {
		t.Fatal("setup: the pane manager is not cold")
	}

	or := panebrowser.OR{Primary: srv.browserBridge, Fallback: srv.paneBrowser}
	st := or.Status()
	if !st.Connected {
		t.Fatalf("cold manager OR.Status().Connected = false (state %q); the first-turn browser steer would be skipped", st.State)
	}
	if st.GrantedCount() == 0 {
		t.Fatalf("cold manager OR.Status().GrantedCount() = 0, want a granted pane tab")
	}
	if st.Version != "built-in pane" {
		t.Errorf("cold manager OR.Status().Version = %q, want built-in pane", st.Version)
	}
}
