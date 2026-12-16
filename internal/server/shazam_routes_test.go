package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// A new session must start with Shazam off (compact_context offered), and a
// PATCH flip must persist both on the session and as the default the next
// new session inherits — the permission-mode convention.
func TestNewSessionInheritsStoredDefaultShazam(t *testing.T) {
	srv, h := newPermissionTestServer(t)

	if got := postSession(t, h, srv.dir).Shazam; got {
		t.Fatalf("default-mode session Shazam = true, want false")
	}

	sess := postSession(t, h, srv.dir)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/api/session/"+string(sess.ID),
		strings.NewReader(`{"shazam":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/session = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	// The next new session inherits Shazam on.
	if got := postSession(t, h, srv.dir).Shazam; !got {
		t.Fatalf("session after shazam flip = false, want true")
	}
}

// The stored default must survive a restart, which is a fresh server over
// the same global DB — the whole point of persisting it.
func TestStoredDefaultShazamSurvivesRestart(t *testing.T) {
	srv, h := newPermissionTestServer(t)
	sess := postSession(t, h, srv.dir)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/api/session/"+string(sess.ID),
		strings.NewReader(`{"shazam":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH = %d, want 200", rec.Code)
	}

	restarted := &Server{
		db:          srv.db,
		globalDB:    srv.globalDB,
		store:       session.NewStore(srv.db),
		bus:         bus.New(64),
		dir:         srv.dir,
		permissions: srv.permissions,
	}
	on, err := session.GetDefaultShazam(restarted.globalDB)
	if err != nil {
		t.Fatalf("get default shazam after restart: %v", err)
	}
	if !on {
		t.Fatalf("default Shazam after restart = false, want true")
	}
}
