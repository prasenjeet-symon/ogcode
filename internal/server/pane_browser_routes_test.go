package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/prasenjeet-symon/ogcode/internal/panebrowser"
)

// TestPaneBrowserStatusIsLoopbackReadOnly pins M12: the pane status route
// refuses a non-loopback peer like its websocket sibling, and a poll for a
// session reads that session's pane without flipping the active session (or
// creating a pane for a session that has none).
func TestPaneBrowserStatusIsLoopbackReadOnly(t *testing.T) {
	mgr := panebrowser.NewManager(t.TempDir(), nil)
	defer mgr.Close()
	s := &Server{paneBrowser: mgr}

	// A foreign peer is refused before the manager is touched.
	rec := httptest.NewRecorder()
	s.handlePaneBrowserStatus(rec, desktopTestRequest(http.MethodGet, "/api/pane-browser/status?session=ses_a", "", "192.0.2.9:4444"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign pane status = %d, want 403 (body: %s)", rec.Code, rec.Body.String())
	}

	// ses_a becomes the active session (as a panel attach or an op would).
	active := mgr.Pane("ses_a")
	if mgr.ActivePane() != active {
		t.Fatal("setup: ses_a is not the active pane")
	}

	// A poll for another session must leave the active session alone.
	rec = httptest.NewRecorder()
	s.handlePaneBrowserStatus(rec, desktopTestRequest(http.MethodGet, "/api/pane-browser/status?session=ses_b", "", "127.0.0.1:5555"))
	if rec.Code != http.StatusOK {
		t.Fatalf("pane status for ses_b = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if got := mgr.ActivePane(); got != active {
		t.Fatalf("status poll for ses_b moved the active pane off ses_a (got %p, want %p)", got, active)
	}
	if p := mgr.Get("ses_b"); p != nil {
		t.Fatal("status poll for ses_b created a pane for it")
	}

	// No session named: the active pane is read and stays active.
	rec = httptest.NewRecorder()
	s.handlePaneBrowserStatus(rec, desktopTestRequest(http.MethodGet, "/api/pane-browser/status", "", "127.0.0.1:5555"))
	if rec.Code != http.StatusOK {
		t.Fatalf("pane status without session = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if got := mgr.ActivePane(); got != active {
		t.Fatalf("status poll without a session moved the active pane off ses_a")
	}

	// The named session's own pane is reported once one exists.
	mgr.Pane("ses_b")
	if mgr.ActivePane() != mgr.Get("ses_b") {
		t.Fatal("setup: ses_b is not the active pane")
	}
	rec = httptest.NewRecorder()
	s.handlePaneBrowserStatus(rec, desktopTestRequest(http.MethodGet, "/api/pane-browser/status?session=ses_a", "", "127.0.0.1:5555"))
	if rec.Code != http.StatusOK {
		t.Fatalf("pane status for ses_a = %d, want 200", rec.Code)
	}
	if got := mgr.ActivePane(); got != mgr.Get("ses_b") {
		t.Fatal("status poll for ses_a moved the active pane off ses_b")
	}
}

// TestPaneBrowserWSHandlerReturnsOnClientClose pins M8 (contract C4): the pane
// websocket handler must return — and so detach its viewer — when the client
// disconnects, instead of sitting on its writer loop until the next frame write
// fails. Needs a real Chromium binary to launch the pane; skipped without one
// and in -short runs.
func TestPaneBrowserWSHandlerReturnsOnClientClose(t *testing.T) {
	if testing.Short() {
		t.Skip("short: launches the built-in pane browser")
	}
	if !panebrowser.Available() {
		t.Skip("no Chromium binary available for the built-in pane")
	}
	srv := newTestServer(t)
	srv.paneBrowser = panebrowser.NewManager(t.TempDir(), nil)
	defer srv.paneBrowser.Close()

	handlerReturned := make(chan struct{})
	routes := srv.routes()
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routes.ServeHTTP(w, r)
		close(handlerReturned)
	}))
	defer live.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(live.URL, "http") + "/api/pane-browser/ws?session=ses_a"
	conn, resp, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		t.Fatalf("dial pane socket: %v", err)
	}
	// The first message is the state frame the handler writes once
	// AttachViewer succeeded (which launches the pane).
	msgType, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read first pane message: %v", err)
	}
	if msgType != websocket.MessageText || !strings.Contains(string(data), `"type":"state"`) {
		t.Fatalf("first pane message = %s, want a state message", data)
	}

	// Let any initial screencast frames flush, then drop the client abruptly:
	// on a static page no further frame arrives, so only the cancel-on-read-
	// error path can wake the writer loop.
	time.Sleep(500 * time.Millisecond)
	conn.CloseNow()
	select {
	case <-handlerReturned:
	case <-time.After(10 * time.Second):
		t.Fatal("pane websocket handler did not return after the client disconnected (viewer never detached)")
	}
}
