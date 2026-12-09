package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestListPublicFiles pins the Artifacts page's listing: recursive, sorted,
// dotfiles hidden, symlinks that escape skipped, sizes and renderable flags
// reported per file.
func TestListPublicFiles(t *testing.T) {
	dir := t.TempDir()
	pub := filepath.Join(dir, "public")
	for _, p := range []string{
		"report.pdf", "photo.PNG", "page.html", "notes.md", "data.json",
		"archive.zip", "font.woff2", "binary", "my report &.pdf",
		".DS_Store", ".hidden.txt", "fonts/inter-var.woff2", "fonts/.hidden",
		"mockups/shot.png", ".secret/inside.txt",
	} {
		full := filepath.Join(pub, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", p, err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	// A symlink inside public/ pointing out of it must not be listed.
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(pub, "escape.txt")); err != nil {
		t.Fatal(err)
	}

	files, err := listPublicFiles(pub)
	if err != nil {
		t.Fatalf("listPublicFiles: %v", err)
	}
	byPath := map[string]publicFile{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	mustHave := []string{
		"report.pdf", "photo.PNG", "page.html", "notes.md", "data.json",
		"archive.zip", "font.woff2", "binary", "my report &.pdf",
		"fonts/inter-var.woff2", "mockups/shot.png",
	}
	for _, p := range mustHave {
		if _, ok := byPath[p]; !ok {
			t.Errorf("missing %q (have %v)", p, keys(byPath))
		}
	}
	mustNotHave := []string{".DS_Store", ".hidden.txt", "fonts/.hidden", ".secret/inside.txt", "escape.txt"}
	for _, p := range mustNotHave {
		if _, ok := byPath[p]; ok {
			t.Errorf("should not list %q", p)
		}
	}
	// Sorted by path.
	for i := 1; i < len(files); i++ {
		if files[i-1].Path >= files[i].Path {
			t.Fatalf("not sorted: %q >= %q", files[i-1].Path, files[i].Path)
		}
	}
	// Renderable: browser-displayable types open; archives, fonts and
	// unknown extensions download.
	renderable := map[string]bool{
		"report.pdf": true, "photo.PNG": true, "page.html": true,
		"notes.md": true, "data.json": true, "archive.zip": false,
		"font.woff2": false, "binary": false, "fonts/inter-var.woff2": false,
	}
	for p, want := range renderable {
		if f, ok := byPath[p]; ok && f.Renderable != want {
			t.Errorf("%s renderable = %v, want %v (contentType %q)", p, f.Renderable, want, f.ContentType)
		}
	}
	// URL escapes each segment; Name is the base; Size/ModTime populated.
	if f := byPath["my report &.pdf"]; f.URL == "" || !strings.Contains(f.URL, "my%20report") {
		t.Errorf("escaped URL = %q", f.URL)
	}
	if f := byPath["fonts/inter-var.woff2"]; f.Name != "inter-var.woff2" || f.URL != "/public/fonts/inter-var.woff2" {
		t.Errorf("nested file = %+v", f)
	}
	if f := byPath["report.pdf"]; f.Size != 1 || f.ModTime.IsZero() {
		t.Errorf("size/modtime not populated: %+v", f)
	}
}

func keys(m map[string]publicFile) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestListPublicFilesMissingDir(t *testing.T) {
	files, err := listPublicFiles(filepath.Join(t.TempDir(), "nope"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("want empty, got %v", files)
	}
}

// TestPublicFilesEndpointAndDownload pins the wire contract: the JSON list
// the Artifacts page renders, and ?download=1 forcing an attachment on
// /public while the plain URL stays inline.
func TestPublicFilesEndpointAndDownload(t *testing.T) {
	dir := t.TempDir()
	pub := filepath.Join(dir, "public")
	if err := os.MkdirAll(pub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pub, "archive.zip"), []byte("zipbytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pub, "photo.png"), []byte("pngbytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := NewWithOptions(0, dir, Options{Loopback: true, NoBrowser: true})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("Serve did not return after context cancel")
		}
	}()
	waitUp(t, srv)
	base := "http://127.0.0.1:" + itoa(srv.Port())

	resp, err := http.Get(base + "/api/public/files")
	if err != nil {
		t.Fatalf("GET /api/public/files: %v", err)
	}
	defer resp.Body.Close()
	var payload struct {
		Files []publicFile `json:"files"`
	}
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Files) != 2 {
		t.Fatalf("want 2 files, got %d: %s", len(payload.Files), body)
	}
	byPath := map[string]publicFile{}
	for _, f := range payload.Files {
		byPath[f.Path] = f
	}
	if byPath["archive.zip"].Renderable {
		t.Error("zip must not be renderable")
	}
	if !byPath["photo.png"].Renderable {
		t.Error("png must be renderable")
	}

	// Plain URL: inline (no attachment). ?download=1: attachment with the
	// file's name, so even a renderable type saves when asked to.
	for _, tc := range []struct {
		path string
		want string // substring of Content-Disposition, "" for none
	}{
		{"/public/archive.zip", ""},
		{"/public/archive.zip?download=1", "attachment"},
		{"/public/photo.png?download=1", "attachment"},
	} {
		r, err := http.Get(base + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		disp := r.Header.Get("Content-Disposition")
		r.Body.Close()
		if tc.want == "" && disp != "" {
			t.Errorf("GET %s Content-Disposition = %q, want none", tc.path, disp)
		}
		if tc.want != "" && !strings.Contains(disp, tc.want) {
			t.Errorf("GET %s Content-Disposition = %q, want %q", tc.path, disp, tc.want)
		}
	}
}
