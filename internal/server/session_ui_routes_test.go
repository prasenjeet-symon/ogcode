package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/panebrowser"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// sessionUITestSession creates a session row with a fixed id so the UI-state
// routes (which now refuse an unknown session) have something to answer for.
func sessionUITestSession(t *testing.T, srv *Server, id session.SessionID) session.SessionID {
	t.Helper()
	if err := srv.store.Create(&session.Session{
		ID: id, Directory: srv.dir, Title: string(id),
		SessionType: "build", CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}); err != nil {
		t.Fatalf("create session %q: %v", id, err)
	}
	return id
}

// sessionUITestServer is newTestServer with a session store wired in.
func sessionUITestServer(t *testing.T) *Server {
	t.Helper()
	srv := newTestServer(t)
	srv.store = session.NewStore(srv.db)
	return srv
}

// TestSessionUIRoutes exercises the per-session Browser panel state: a fresh
// session reports the resting defaults, partial updates persist per session,
// a malformed or oversized body is refused, and an unknown session is a 404.
func TestSessionUIRoutes(t *testing.T) {
	srv := sessionUITestServer(t)
	sessionUITestSession(t, srv, "ses_a")
	sessionUITestSession(t, srv, "ses_b")
	h := srv.routes()

	var state session.SessionUIState
	do := func(method, path, body string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s = %d, want %d (body: %s)", method, path, rec.Code, want, rec.Body.String())
		}
		if want == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
				t.Fatalf("decode state: %v", err)
			}
		}
	}

	do(http.MethodGet, "/api/session/ses_a/ui", "", http.StatusOK)
	if !state.BrowserPanelCollapsed || state.BrowserPanelURL != "https://example.com/" {
		t.Fatalf("fresh session = %+v, want closed/example", state)
	}

	do(http.MethodPost, "/api/session/ses_a/ui", `{"browserPanelCollapsed":false}`, http.StatusOK)
	if state.BrowserPanelCollapsed {
		t.Fatalf("after open = %+v", state)
	}

	// One field at a time; the omitted fields keep their values.
	do(http.MethodPost, "/api/session/ses_a/ui", `{"browserPanelUrl":"https://example.com/page"}`, http.StatusOK)
	if state.BrowserPanelCollapsed || state.BrowserPanelURL != "https://example.com/page" {
		t.Fatalf("after url = %+v", state)
	}

	// Another session starts from the defaults.
	do(http.MethodGet, "/api/session/ses_b/ui", "", http.StatusOK)
	if !state.BrowserPanelCollapsed || state.BrowserPanelURL != "https://example.com/" {
		t.Fatalf("other session = %+v, want defaults", state)
	}

	do(http.MethodPost, "/api/session/ses_a/ui", `{"browserPanelCollapsed":`, http.StatusBadRequest)

	// The body is capped: a payload past 64 KiB is refused, not decoded.
	huge := `{"browserPanelUrl":"` + strings.Repeat("x", 70<<10) + `"}`
	do(http.MethodPost, "/api/session/ses_a/ui", huge, http.StatusRequestEntityTooLarge)

	// An unknown session is a 404 on both verbs, like the other
	// /api/session/{id} routes.
	do(http.MethodGet, "/api/session/ses_missing/ui", "", http.StatusNotFound)
	do(http.MethodPost, "/api/session/ses_missing/ui", `{"browserPanelCollapsed":true}`, http.StatusNotFound)
}

// TestSessionUIWritePublishes pins the live-apply path: every UI write
// broadcasts session.ui.updated carrying the full stored state, so the
// agent's browser_panel tool and a user's other tab converge on one state.
func TestSessionUIWritePublishes(t *testing.T) {
	srv := sessionUITestServer(t)
	sessionUITestSession(t, srv, "ses_a")
	srv.bus = bus.New(16)
	h := srv.routes()
	ch := srv.bus.SubscribeAll()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/session/ses_a/ui", strings.NewReader(`{"browserPanelCollapsed":false}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST ui = %d (body: %s)", rec.Code, rec.Body.String())
	}
	select {
	case ev := <-ch:
		if ev.Type != "session.ui.updated" {
			t.Fatalf("event = %q, want session.ui.updated", ev.Type)
		}
		var payload struct {
			SessionID string                 `json:"sessionId"`
			State     session.SessionUIState `json:"state"`
		}
		if err := json.Unmarshal(ev.Properties, &payload); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		if payload.SessionID != "ses_a" || payload.State.BrowserPanelCollapsed {
			t.Fatalf("payload = %+v, want ses_a open", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no session.ui.updated event published")
	}
}

// TestSessionUIPushesStateToPaneBrowser pins contract C2 (H2): the stored
// Browser panel state reaches the pane-browser Manager on a write AND on a
// read, so a user's header toggle ends the auto-open episode and the next pane
// op reopens the panel once.
func TestSessionUIPushesStateToPaneBrowser(t *testing.T) {
	srv := sessionUITestServer(t)
	srv.paneBrowser = panebrowser.NewManager(t.TempDir(), nil)
	defer srv.paneBrowser.Close()
	id := sessionUITestSession(t, srv, "ses_a")
	h := srv.routes()

	post := func(body string) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/session/"+string(id)+"/ui", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST ui %s = %d (body: %s)", body, rec.Code, rec.Body.String())
		}
	}
	get := func() {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/session/"+string(id)+"/ui", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET ui = %d (body: %s)", rec.Code, rec.Body.String())
		}
	}
	managerOpen := func() (open, known bool) { return srv.paneBrowser.PanelOpen(string(id)) }

	// User opens the panel: the Manager records open.
	post(`{"browserPanelCollapsed":false}`)
	if open, known := managerOpen(); !known || !open {
		t.Fatalf("after POST collapsed:false, PanelOpen = (%v, %v), want open+known", open, known)
	}

	// User closes it: the Manager records closed, ending the episode.
	post(`{"browserPanelCollapsed":true}`)
	if open, known := managerOpen(); !known || open {
		t.Fatalf("after POST collapsed:true, PanelOpen = (%v, %v), want closed+known", open, known)
	}

	// Reopen, then a read after an out-of-band persist syncs the Manager.
	post(`{"browserPanelCollapsed":false}`)
	if open, known := managerOpen(); !known || !open {
		t.Fatalf("after reopening, PanelOpen = (%v, %v), want open+known", open, known)
	}
	closed := true
	if _, err := session.SetSessionUIState(srv.db, id, &closed, nil, nil); err != nil {
		t.Fatalf("persist closed state: %v", err)
	}
	get()
	if open, known := managerOpen(); !known || open {
		t.Fatalf("after GET of a stored closed state, PanelOpen = (%v, %v), want closed+known", open, known)
	}

	// An open stored state read by GET is synced the same way.
	open := false
	if _, err := session.SetSessionUIState(srv.db, id, &open, nil, nil); err != nil {
		t.Fatalf("persist open state: %v", err)
	}
	get()
	if gotOpen, known := managerOpen(); !known || !gotOpen {
		t.Fatalf("after GET of a stored open state, PanelOpen = (%v, %v), want open+known", gotOpen, known)
	}
}
