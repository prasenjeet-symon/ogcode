package server

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/pmezard/go-difflib/difflib"

	"github.com/prasenjeet-symon/ogcode/internal/filechange"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// sessionChangesMaxBytes is the per-side cap for a cumulative diff: either
// side larger (or binary) lists the file with diffOmitted instead of diffing
// it. Mirrors filechange.BaselineMaxBytes, the capture-side cap.
const sessionChangesMaxBytes = filechange.BaselineMaxBytes

// sessionChangeEntry is one file's cumulative state for the Changes panel:
// session-start baseline vs current disk, plus how many recorded changes the
// session made to it.
type sessionChangeEntry struct {
	Path            string    `json:"path"`
	Status          string    `json:"status"` // created | modified | deleted
	Adds            int       `json:"adds"`
	Dels            int       `json:"dels"`
	DiffOmitted     bool      `json:"diffOmitted"`
	Changes         int       `json:"changes"`
	LastAt          time.Time `json:"lastAt"`
	BaselineOmitted bool      `json:"baselineOmitted"`
}

// sessionChangeDetail is one file's before/after texts for the FileDiff
// renderer, plus the server-rendered unified diff.
type sessionChangeDetail struct {
	Path        string `json:"path"`
	Status      string `json:"status"`
	OldText     string `json:"oldText"`
	NewText     string `json:"newText"`
	Diff        string `json:"diff"`
	DiffOmitted bool   `json:"diffOmitted,omitempty"`
	Truncated   bool   `json:"truncated"`
}

// handleSessionChanges serves GET /api/session/{sessionID}/changes: the
// cumulative file changes for one session. Each baseline row (migration 106)
// is the bytes before the session's first mutation of that file; the current
// side is read from disk now. Files whose net state equals their baseline —
// created then deleted, modified then restored — are omitted entirely.
// ?file=<project-relative path> returns one file's detail instead of the list.
func (s *Server) handleSessionChanges(w http.ResponseWriter, r *http.Request) {
	if s.fileChanges == nil {
		writeError(w, http.StatusServiceUnavailable, "the file change log is not available")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), fileChangeOpTimeout)
	defer cancel()

	id := session.SessionID(chi.URLParam(r, "sessionID"))
	baselines, err := s.fileChanges.SessionBaselines(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	stats, err := s.fileChanges.SessionFileStats(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Join key: the project-relative display path, computed below for both
	// sides. A baseline keyed before its parent directory existed carries
	// the unresolved (/var) spelling while a change row keyed after carries
	// the resolved (/private/var) one — same file, two FileKeys — so the
	// absolute spelling cannot join them reliably.
	statsByDisplay := make(map[string]filechange.SessionChangeStats, len(stats))

	// Baselines are keyed by FileKey (absolute, symlink-resolved, case-folded
	// on case-insensitive filesystems). The root a stored key carries is
	// therefore neither s.dir as given nor FileKey(s.dir, ".") in general:
	// a key for a path whose parent exists is EvalSymlinks-resolved before
	// folding, a key for a file under a not-yet-existing parent is folded
	// unresolved. Try both spellings; the first that yields a clean relative
	// path wins.
	roots := []string{tool.FileKey(s.dir, "."), s.dir}
	display := func(abs string) string {
		for _, root := range roots {
			rel, err := filepath.Rel(root, abs)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			return filepath.ToSlash(rel)
		}
		// Last resort: align on the case-folded spelling of the raw dir.
		if rel := strings.TrimPrefix(strings.ToLower(abs), strings.ToLower(s.dir)+string(filepath.Separator)); rel != abs {
			return filepath.ToSlash(filepath.Clean(string(filepath.Separator) + rel))[1:]
		}
		return filepath.ToSlash(abs)
	}

	for p, st := range stats {
		statsByDisplay[display(p)] = st
	}

	var list []sessionChangeComputed
	fileParam := strings.TrimSpace(r.URL.Query().Get("file"))
	var wanted *sessionChangeComputed
	for _, b := range baselines {
		c, keep := computeSessionChange(b, statsByDisplay[display(b.Path)], display(b.Path))
		if !keep {
			continue
		}
		if fileParam != "" && (c.entry.Path == fileParam || b.Path == tool.FileKey(s.dir, fileParam)) {
			cc := c
			wanted = &cc
		}
		list = append(list, c)
	}

	if fileParam != "" {
		if wanted == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no session change for file: " + fileParam})
			return
		}
		writeJSON(w, http.StatusOK, wanted.detail)
		return
	}

	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].entry.LastAt.Equal(list[j].entry.LastAt) {
			return list[i].entry.LastAt.After(list[j].entry.LastAt)
		}
		return list[i].entry.Path < list[j].entry.Path
	})
	changes := make([]sessionChangeEntry, 0, len(list))
	for _, c := range list {
		changes = append(changes, c.entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"changes": changes})
}

// sessionChangeComputed is the per-file result of diffing one baseline
// against current disk. It lives beside the handler because the list and the
// ?file= detail share the whole computation.
type sessionChangeComputed struct {
	entry  sessionChangeEntry
	detail sessionChangeDetail
}

// computeSessionChange resolves one baseline path against current disk and
// returns its list entry and detail payload. keep is false for a net-zero
// file (baseline bytes == current bytes, including created-then-deleted).
func computeSessionChange(b filechange.Baseline, st filechange.SessionChangeStats, path string) (sessionChangeComputed, bool) {
	// Current side: stat first (existence is the question), then read at most
	// one byte past the cap so oversize is detected without loading it all.
	var (
		current   []byte
		exists    bool
		currentOK bool // bytes read fully, within cap
	)
	switch _, err := os.Stat(b.Path); {
	case err == nil:
		exists = true
		if data, rerr := readCapped(b.Path, sessionChangesMaxBytes); rerr == nil {
			current, currentOK = data, true
		}
	case os.IsNotExist(err):
		exists = false
	default:
		exists = true // present but unstatable/readable: listed, no diff
	}

	oldBytes := []byte(b.Content)
	if !b.Existed {
		oldBytes = nil
	}
	// Net-zero: same existence and same bytes (both absent, or equal bytes).
	if b.Existed == exists {
		if !exists {
			return sessionChangeComputed{}, false
		}
		if currentOK && bytes.Equal(oldBytes, current) {
			return sessionChangeComputed{}, false
		}
		// Bytes unreadable/oversize cannot prove net-zero (except an exact
		// oversize baseline, which capture never stores) — list it.
		if !currentOK && len(oldBytes) > sessionChangesMaxBytes {
			return sessionChangeComputed{}, false
		}
	}

	status := "modified"
	switch {
	case !b.Existed:
		status = "created"
	case !exists:
		status = "deleted"
	}

	// Deleted is not omitted: the current side is simply empty. Oversize on
	// either side, or binary on either side, omits the diff (counts stay 0).
	diffOmitted := len(oldBytes) > sessionChangesMaxBytes || isBinary(oldBytes) ||
		(exists && (!currentOK || isBinary(current)))

	lastAt := st.LastAt
	if lastAt.IsZero() {
		lastAt = b.At
	}
	entry := sessionChangeEntry{
		Path: path, Status: status, DiffOmitted: diffOmitted,
		Changes: st.Changes, LastAt: lastAt,
	}
	detail := sessionChangeDetail{Path: path, Status: status, DiffOmitted: diffOmitted, Truncated: diffOmitted}

	if !diffOmitted {
		oldText := string(oldBytes)
		newText := ""
		if exists {
			newText = string(current)
		}
		detail.OldText, detail.NewText = oldText, newText
		detail.Diff = unifiedDiff(oldText, newText, path)
		entry.Adds, entry.Dels = diffCounts(oldText, newText)
	}
	return sessionChangeComputed{entry: entry, detail: detail}, true
}

// readCapped reads path, refusing (with an error) anything over max bytes.
func readCapped(path string, max int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > max {
		return nil, io.ErrUnexpectedEOF
	}
	return data, nil
}

func isBinary(data []byte) bool { return bytes.Contains(data, []byte{0}) }

// diffLinesFor splits text into lines carrying their trailing newline, the
// shape difflib's unified writer expects. An empty side has no lines (the
// library's SplitLines would invent one blank line for it).
func diffLinesFor(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > 0 && !strings.HasSuffix(lines[len(lines)-1], "\n") {
		lines[len(lines)-1] += "\n"
	}
	return lines
}

// diffCounts counts added and removed lines between oldText and newText via
// difflib's opcodes — the same matching the unified diff below renders, so
// the counts and the diff can never disagree.
func diffCounts(oldText, newText string) (adds, dels int) {
	m := difflib.NewMatcher(diffLinesFor(oldText), diffLinesFor(newText))
	for _, op := range m.GetOpCodes() {
		switch op.Tag {
		case 'r':
			dels += op.I2 - op.I1
			adds += op.J2 - op.J1
		case 'd':
			dels += op.I2 - op.I1
		case 'i':
			adds += op.J2 - op.J1
		}
	}
	return adds, dels
}

func unifiedDiff(oldText, newText, path string) string {
	out, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A: diffLinesFor(oldText), B: diffLinesFor(newText),
		FromFile: "a/" + path, ToFile: "b/" + path,
		Context: 3, Eol: "\n",
	})
	if err != nil {
		return ""
	}
	return out
}
