package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func appearanceOf(t *testing.T, srv *Server) appearancePayload {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.handleGetAppearance(rec, httptest.NewRequest(http.MethodGet, "/api/appearance", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/appearance = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var got appearancePayload
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode appearance: %v", err)
	}
	return got
}

func postAppearance(t *testing.T, srv *Server, body string) appearancePayload {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.handleSetAppearance(rec, httptest.NewRequest(http.MethodPost, "/api/appearance", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/appearance %s = %d (body: %s)", body, rec.Code, rec.Body.String())
	}
	var got appearancePayload
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode appearance: %v", err)
	}
	return got
}

// TestAppearancePreferencesPatch pins the partial-update contract: the compact
// switch and the theme mode share one machine-wide row, and saving either must
// leave the other alone. The client sends only the field it changed.
func TestAppearancePreferencesPatch(t *testing.T) {
	srv := newTestServer(t)

	got := appearanceOf(t, srv)
	if got.Mode != "system" || !got.CompactTurns {
		t.Fatalf("defaults = %+v, want system/true", got)
	}

	got = postAppearance(t, srv, `{"compactTurns":false}`)
	if got.CompactTurns || got.Mode != "system" {
		t.Fatalf("after disabling compact = %+v, want system/false", got)
	}

	got = postAppearance(t, srv, `{"mode":"dark"}`)
	if got.Mode != "dark" || got.CompactTurns {
		t.Fatalf("after saving the theme = %+v, want dark/false", got)
	}

	// An unknown mode still normalises to "system" (the theme's own contract)
	// and must not disturb the compact switch.
	got = postAppearance(t, srv, `{"mode":"chartreuse"}`)
	if got.Mode != "system" || got.CompactTurns {
		t.Fatalf("after an unknown mode = %+v, want system/false", got)
	}

	got = postAppearance(t, srv, `{"compactTurns":true}`)
	if !got.CompactTurns || got.Mode != "system" {
		t.Fatalf("after enabling compact = %+v, want system/true", got)
	}
}
