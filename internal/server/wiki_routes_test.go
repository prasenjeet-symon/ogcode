package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/note"
)

// TestWikiRoutes_MergedListingAndReader pins the Wiki surface: a stored
// note and a hand-written .ogcode/notes/*.md file list together (the stored
// row wins for its own file), disk pages read through the guarded endpoint,
// and paths escaping the notes directory are refused.
func TestWikiRoutes_MergedListingAndReader(t *testing.T) {
	srv := newTestServer(t)
	srv.noteStore = note.NewStore(srv.db)
	h := srv.routes()
	dir := srv.dir

	// A stored note: Create writes its file to .ogcode/notes/<id>.md.
	stored := &note.Note{
		ID: "nte_stored", Directory: dir, Title: "Stored page", Query: "stored q",
		Content: "# Stored page\n\nbody words here", Status: note.StatusDone,
		Source: note.SourceAI, Version: 1, CreatedAt: note.Now(), UpdatedAt: note.Now(),
	}
	if err := srv.noteStore.Create(stored); err != nil {
		t.Fatalf("create stored note: %v", err)
	}
	// A disk-only page, written by hand.
	notesDir := filepath.Join(dir, ".ogcode", "notes")
	if err := os.MkdirAll(notesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	handPath := filepath.Join(notesDir, "hand-written.md")
	if err := os.WriteFile(handPath, []byte("# Hand written\n\nsome words here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A non-markdown file in the same folder must never be listed/read.
	if err := os.WriteFile(filepath.Join(notesDir, "secret.txt"), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/wiki/?directory="+url.QueryEscape(dir), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/wiki/ = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var pages []wikiPage
	if err := json.Unmarshal(rec.Body.Bytes(), &pages); err != nil {
		t.Fatalf("decode wiki list: %v", err)
	}
	if len(pages) != 2 {
		t.Fatalf("wiki pages = %d, want 2 (stored + disk-only): %+v", len(pages), pages)
	}
	byID := map[string]wikiPage{}
	for _, p := range pages {
		byID[p.ID] = p
	}
	if p := byID["nte_stored"]; p.OnDisk || p.Title != "Stored page" || p.WordCount == 0 {
		t.Errorf("stored page = %+v, want a stored entry with words", p)
	}
	if p := byID["hand-written"]; !p.OnDisk || p.Title != "Hand written" {
		t.Errorf("disk page = %+v, want the hand-written file listed from disk", p)
	}

	// The reader serves the disk page verbatim.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/wiki/file?file="+url.QueryEscape(handPath)+"&directory="+url.QueryEscape(dir), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/wiki/file = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var got struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !strings.Contains(got.Content, "Hand written") {
		t.Errorf("wiki file body = %q (err %v)", got.Content, err)
	}

	// Escapes and non-markdown are refused.
	for _, file := range []string{
		filepath.Join(dir, "MEMORY.md"),
		"../outside.md",
		filepath.Join(notesDir, "secret.txt"),
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/wiki/file?file="+url.QueryEscape(file)+"&directory="+url.QueryEscape(dir), nil))
		if rec.Code < 400 {
			t.Errorf("GET /api/wiki/file?file=%q = %d, want refusal", file, rec.Code)
		}
	}
}
