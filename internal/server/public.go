package server

import (
	"mime"
	"net/http"
	"os"
	"path/filepath"
)

// publicDir returns the absolute path of the workspace's public folder, the one
// directory whose contents the running server exposes to the browser over HTTP.
func (s *Server) publicDir() string {
	return filepath.Join(s.dir, "public")
}

// ensurePublicDir creates the workspace's public/ folder at startup. It is the
// agreed place for the agent to leave assets (a built site, generated files)
// for the UI to fetch and display or the user to download. Creating it eagerly
// keeps the served route stable even while the folder is still empty.
func (s *Server) ensurePublicDir() error {
	return os.MkdirAll(s.publicDir(), 0o755)
}

// servePublic wires the workspace public/ directory onto /public. It is
// registered before the SPA fallback so an exact path like /public/foo.pdf hits
// this handler rather than the embedded index.html. http.FileServer (built on
// http.ServeContent) gives proper Last-Modified validators and Range support,
// so large assets stream and resume rather than loading wholesale. HEAD is
// mapped explicitly because chi does not auto-map HEAD onto Get routes.
func (s *Server) servePublic(r chiRouter) {
	// http.FileServer routes on the URL path, so strip the /public prefix before
	// it hits http.Dir — otherwise it looks for <dir>/public/<public-path>.
	fileServer := http.StripPrefix("/public", http.FileServer(http.Dir(s.publicDir())))
	// Mirror the doc-asset viewer headers (handleReadDocAsset): pin the
	// sniffed type and sandbox any HTML/SVG opened directly from /public.
	secured := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		// Always revalidate: without Cache-Control Chrome applies heuristic
		// freshness from Last-Modified and can show a stale copy of an asset the
		// agent just rewrote. no-cache still lets ServeContent answer 304.
		w.Header().Set("Cache-Control", "no-cache")
		// ?download=1 forces a save instead of an inline render: the
		// Artifacts page adds it for types a tab cannot render (archives,
		// executables, fonts), whose sniffed type would otherwise be
		// ignored by the browser and the file previewed as garbage — or,
		// for a renderable type the user still wants saved, opened not
		// downloaded. HEAD ignores the disposition like any header.
		if r.URL.Query().Has("download") {
			name := filepath.Base(r.URL.Path)
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		}
		fileServer.ServeHTTP(w, r)
	})
	r.Get("/public", secured.ServeHTTP)
	r.Get("/public/*", secured.ServeHTTP)
	r.Head("/public", secured.ServeHTTP)
	r.Head("/public/*", secured.ServeHTTP)
}
