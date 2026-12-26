package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/panebrowser"
)

func desktopTestRequest(method, path, body, remote string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	r.RemoteAddr = remote
	return r
}

// The desktop shell registers its loopback control bridge with the server;
// while attached, status reports desktop:true and the headless screencast
// socket refuses so the panel and the agent both use the shell's native views.
func TestDesktopAttachDetachRoutes(t *testing.T) {
	// The shell answers /health (the liveness probe that keeps the attachment
	// live now — contract C1) and /state (its tab strip).
	shell := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		case "/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sessionId": r.URL.Query().Get("session"),
				"tabs":      []map[string]string{{"id": "tab-1", "url": "https://example.com/", "title": "Example Domain"}},
				"activeTab": "tab-1", "url": "https://example.com/", "title": "Example Domain",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer shell.Close()

	s := &Server{paneBrowser: panebrowser.NewManager(t.TempDir(), nil)}
	defer s.paneBrowser.Close()

	// A non-loopback caller is refused before the bridge is touched.
	rec := httptest.NewRecorder()
	s.handleDesktopAttach(rec, desktopTestRequest(http.MethodPost, "/api/desktop/attach",
		`{"controlUrl":"`+shell.URL+`"}`, "203.0.113.9:4444"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign attach status = %d, want 403", rec.Code)
	}
	if s.paneBrowser.DesktopAttached() {
		t.Fatal("foreign attach attached the desktop shell")
	}

	// A non-loopback control URL is refused with a clear 400.
	rec = httptest.NewRecorder()
	s.handleDesktopAttach(rec, desktopTestRequest(http.MethodPost, "/api/desktop/attach",
		`{"controlUrl":"http://example.com:9999"}`, "127.0.0.1:5555"))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "loopback") {
		t.Fatalf("non-loopback control URL: status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.handleDesktopAttach(rec, desktopTestRequest(http.MethodPost, "/api/desktop/attach",
		`{"controlUrl":"`+shell.URL+`"}`, "127.0.0.1:5555"))
	if rec.Code != http.StatusOK {
		t.Fatalf("attach status = %d body=%s", rec.Code, rec.Body.String())
	}
	var attached map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &attached)
	if attached["attached"] != true || attached["desktop"] != true {
		t.Fatalf("attach body = %v", attached)
	}

	// Status now reports the desktop browser for the session.
	rec = httptest.NewRecorder()
	s.handlePaneBrowserStatus(rec, desktopTestRequest(http.MethodGet, "/api/pane-browser/status?session=ses_1", "", "127.0.0.1:5555"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d", rec.Code)
	}
	var st map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if st["desktop"] != true || st["available"] != true || st["running"] != true || st["url"] != "https://example.com/" {
		t.Fatalf("desktop status = %v", st)
	}

	// The old screencast socket is refused while the shell owns the browser.
	rec = httptest.NewRecorder()
	s.handlePaneBrowserWS(rec, desktopTestRequest(http.MethodGet, "/api/pane-browser/ws?session=ses_1", "", "127.0.0.1:5555"))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "desktop app") {
		t.Fatalf("ws while desktop attached: status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.handleDesktopDetach(rec, desktopTestRequest(http.MethodPost, "/api/desktop/detach", "", "127.0.0.1:5555"))
	if rec.Code != http.StatusOK {
		t.Fatalf("detach status = %d", rec.Code)
	}
	if s.paneBrowser.DesktopAttached() {
		t.Fatal("desktop still attached after detach")
	}

	rec = httptest.NewRecorder()
	s.handlePaneBrowserStatus(rec, desktopTestRequest(http.MethodGet, "/api/pane-browser/status?session=ses_1", "", "127.0.0.1:5555"))
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if st["desktop"] != false {
		t.Fatalf("status after detach = %v, want desktop:false", st)
	}
}
