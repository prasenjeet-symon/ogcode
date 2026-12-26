package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/desktop"
)

// The desktop shell asks the server for the project's window identity;
// picking a new accent colour re-renders the tinted icon set on disk so the
// open window can swap its icon without a relaunch.
func TestDesktopIdentityRoute(t *testing.T) {
	t.Setenv("OGCODE_ELECTRON_DIR", t.TempDir())
	s := newTestServer(t)

	// Foreign peers are refused before anything is rendered.
	rec := httptest.NewRecorder()
	s.handleDesktopIdentity(rec, desktopTestRequest(http.MethodPost, "/api/desktop/identity", "", "203.0.113.9:4444"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign identity status = %d, want 403", rec.Code)
	}

	rec = httptest.NewRecorder()
	s.handleDesktopIdentity(rec, desktopTestRequest(http.MethodPost, "/api/desktop/identity", "", "127.0.0.1:5555"))
	if rec.Code != http.StatusOK {
		t.Fatalf("identity status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Project     string `json:"project"`
		DisplayName string `json:"displayName"`
		Color       string `json:"color"`
		IconPng     string `json:"iconPng"`
		IconIcns    string `json:"iconIcns"`
		IconIco     string `json:"iconIco"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode identity: %v", err)
	}
	if want := filepath.Base(s.dir); got.Project != want {
		t.Errorf("project = %q, want %q", got.Project, want)
	}
	if want := "ogcode — " + filepath.Base(s.dir); got.DisplayName != want {
		t.Errorf("displayName = %q, want %q", got.DisplayName, want)
	}
	// Default accent (black) → the colour derived from the project directory.
	if want := desktop.DerivedProjectColor(s.dir); got.Color != want {
		t.Errorf("color = %q, want derived %q", got.Color, want)
	}
	for _, p := range []string{got.IconPng, got.IconIcns, got.IconIco} {
		if st, err := os.Stat(p); err != nil || st.Size() == 0 {
			t.Errorf("icon %s missing or empty: %v", p, err)
		}
	}
	pngBefore, err := os.ReadFile(got.IconPng)
	if err != nil {
		t.Fatal(err)
	}

	// The user picks an accent colour: the next poll returns it and re-renders
	// the icons in the new colour.
	body, _ := json.Marshal(map[string]string{"directory": s.dir, "primaryColor": "#3b82f6"})
	rec = httptest.NewRecorder()
	s.handleSetTheme(rec, httptest.NewRequest(http.MethodPost, "/api/theme", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("set theme status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.handleDesktopIdentity(rec, desktopTestRequest(http.MethodPost, "/api/desktop/identity", "", "127.0.0.1:5555"))
	if rec.Code != http.StatusOK {
		t.Fatalf("identity status = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode identity: %v", err)
	}
	if got.Color != "#3b82f6" {
		t.Errorf("color after accent change = %q, want #3b82f6", got.Color)
	}
	pngAfter, err := os.ReadFile(got.IconPng)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(pngAfter, pngBefore) {
		t.Error("icon PNG did not change after the accent colour changed")
	}
	if !strings.Contains(string(pngAfter), "PNG") {
		t.Error("refreshed icon is not a PNG")
	}
}
