package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

// `ogcode app` must only reuse a server that is serving THIS project: two
// projects sharing a port (or a stale remembered port) must not make the
// desktop window open someone else's UI.
func TestProbeAppServerRequiresProjectDirectory(t *testing.T) {
	dir := t.TempDir()
	other := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/config" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"directory": dir})
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	if !probeAppServer(dir, port) {
		t.Fatal("probeAppServer = false for the matching project directory")
	}
	if probeAppServer(other, port) {
		t.Fatal("probeAppServer = true for a different project directory")
	}
	if probeAppServer(dir, port+65000) {
		t.Fatal("probeAppServer = true for a closed port")
	}
}
