package server

import (
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// publicFile is one file under the workspace's public/ folder as the
// Artifacts page lists it: where to fetch it, how big it is, and whether the
// browser can render it in place (open in a tab) or should save it
// (download).
type publicFile struct {
	// Path is the file's path relative to public/, slash-separated
	// ("fonts/inter-var.woff2"). It is also what /public/<path> serves.
	Path string `json:"path"`
	// Name is the file's base name, shown as the row's label.
	Name string `json:"name"`
	// URL is the same-origin address the browser opens or downloads from.
	URL string `json:"url"`
	// Size is the file's length in bytes.
	Size int64 `json:"size"`
	// ModTime is when the file was last modified.
	ModTime time.Time `json:"modTime"`
	// ContentType is the type mime.TypeByExtension reports for the name
	// ("" when unknown). The page and the /public handler both key off it.
	ContentType string `json:"contentType"`
	// Renderable is true when a browser can display the file in a tab —
	// HTML, PDF, images, video, audio, SVG, text, JSON and friends. False
	// means the click must download: archives, executables, fonts and
	// anything unknown. The page asks for the download with ?download=1,
	// which servePublic answers with Content-Disposition: attachment.
	Renderable bool `json:"renderable"`
}

// fallbackContentTypes covers extensions mime.TypeByExtension leaves blank
// on some systems (its table comes from the OS plus a small built-in set):
// markdown is a text type every editor emits, so a .md left in public/
// opens as text rather than downloading as an unknown blob.
var fallbackContentTypes = map[string]string{
	".md":       "text/markdown; charset=utf-8",
	".markdown": "text/markdown; charset=utf-8",
}

// contentTypeForExtension is mime.TypeByExtension with the fallback above.
func contentTypeForExtension(ext string) string {
	ext = strings.ToLower(ext)
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return fallbackContentTypes[ext]
}

// renderableContentType reports whether a browser tab can render content of
// this type. It keys off the extension-derived type, the same type
// http.FileServer will serve, so the list's promise and the response agree.
func renderableContentType(contentType string) bool {
	if contentType == "" {
		return false
	}
	mimeType := strings.TrimSpace(strings.Split(contentType, ";")[0])
	switch {
	case mimeType == "application/pdf",
		mimeType == "application/json",
		mimeType == "application/xml",
		mimeType == "text/html",
		mimeType == "text/plain",
		mimeType == "text/css",
		mimeType == "text/javascript",
		mimeType == "application/javascript",
		mimeType == "image/svg+xml":
		return true
	}
	for _, prefix := range []string{"text/", "image/", "video/", "audio/"} {
		if strings.HasPrefix(mimeType, prefix) {
			return true
		}
	}
	return false
}

// listPublicFiles walks dir (a workspace's public/) and returns every file
// in it, sorted by path. Dotfiles and dot-directories are skipped — they are
// machine noise (.DS_Store, .gitkeep) rather than assets a user asked to
// see — as are .DS_Store files wherever they sit. Symlinks are not followed
// into other trees: a link that resolves inside dir is listed under its
// link path, one that escapes is skipped, mirroring the doc-asset viewer's
// refusal to serve a secret through a symlink.
func listPublicFiles(dir string) ([]publicFile, error) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		// No public/ yet (or it vanished): the page shows its empty state
		// rather than an error. ensurePublicDir creates it at startup, so
		// this is only the race before that.
		return []publicFile{}, nil
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}

	var files []publicFile
	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// A vanished entry mid-walk must not blank the whole list.
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() && d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(root, resolved)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return nil
			}
		}
		fi, err := d.Info()
		if err != nil || !fi.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		contentType := contentTypeForExtension(filepath.Ext(name))
		files = append(files, publicFile{
			Path:        relSlash,
			Name:        name,
			URL:         "/public/" + escapePublicPath(relSlash),
			Size:        fi.Size(),
			ModTime:     fi.ModTime(),
			ContentType: contentType,
			Renderable:  renderableContentType(contentType),
		})
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	if files == nil {
		files = []publicFile{}
	}
	return files, nil
}

// escapePublicPath percent-escapes each segment of a slash path so a file
// named "my report &.pdf" round-trips through the URL the browser opens.
func escapePublicPath(relSlash string) string {
	parts := strings.Split(relSlash, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// handleListPublicFiles answers GET /api/public/files with every file under
// this workspace's public/ folder. ?directory= names another project, the
// same scoping the preview grid uses, so switching workspaces lists that
// project's assets rather than this server's own.
func (s *Server) handleListPublicFiles(w http.ResponseWriter, req *http.Request) {
	dir := req.URL.Query().Get("directory")
	if dir == "" {
		dir = s.dir
	}
	files, err := listPublicFiles(filepath.Join(dir, "public"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}
