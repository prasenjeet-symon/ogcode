package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/filechange"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// seedBaseline writes a session baseline the way Log.Record would (first
// touch of path), and returns the FileKey the store rows are keyed by.
func seedBaseline(t *testing.T, srv *Server, sess session.SessionID, rel string, existed bool, content string) string {
	t.Helper()
	key := tool.FileKey(srv.dir, rel)
	if err := srv.fileChanges.SaveBaseline(context.Background(), filechange.Baseline{
		Path: key, Session: sess, Existed: existed, Content: content, At: time.Now(),
	}); err != nil {
		t.Fatalf("save baseline %s: %v", rel, err)
	}
	return key
}

func writeProjFile(t *testing.T, srv *Server, rel, content string) {
	t.Helper()
	p := filepath.Join(srv.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", rel, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func appendChangeRow(t *testing.T, srv *Server, key string, sess session.SessionID, note string, at time.Time) {
	t.Helper()
	if err := srv.fileChanges.Append(context.Background(), filechange.Change{
		Path: key, Rev: 1, Session: sess, Agent: "build", Tool: "edit", Note: note, At: at,
	}); err != nil {
		t.Fatalf("append %s: %v", note, err)
	}
}

// TestSessionChangesRoute walks the panel's read: a created, a modified and a
// deleted file listed with counts, net-zero files omitted, newest first —
// then the ?file= detail for the modified one.
func TestSessionChangesRoute(t *testing.T) {
	srv := fileChangeTestServer(t)
	h := srv.routes()
	sess := session.SessionID("ses_changes")
	now := time.Now()

	// Created: baseline absent, file on disk now.
	seedBaseline(t, srv, sess, "new.go", false, "")
	writeProjFile(t, srv, "new.go", "package new\n\nvar X = 1\n")
	kNew := tool.FileKey(srv.dir, "new.go")
	appendChangeRow(t, srv, kNew, sess, "create", now.Add(-time.Minute))

	// Modified: two baseline lines, three now, one line replaced.
	seedBaseline(t, srv, sess, "pkg/mod.go", true, "alpha\nbeta\ngamma\n")
	writeProjFile(t, srv, "pkg/mod.go", "alpha\nBETA\ngamma\ndelta\n")
	kMod := tool.FileKey(srv.dir, "pkg/mod.go")
	appendChangeRow(t, srv, kMod, sess, "first", now.Add(-2*time.Minute))
	appendChangeRow(t, srv, kMod, sess, "second", now)

	// Deleted: baseline present, file gone.
	seedBaseline(t, srv, sess, "gone.go", true, "bye\nworld\n")
	kGone := tool.FileKey(srv.dir, "gone.go")
	appendChangeRow(t, srv, kGone, sess, "add then rm", now.Add(-3*time.Minute))

	// Net-zero: created then deleted (absent both sides) …
	seedBaseline(t, srv, sess, "temp.go", false, "")
	// … and modified back to exactly the baseline bytes.
	seedBaseline(t, srv, sess, "same.go", true, "unchanged\n")
	writeProjFile(t, srv, "same.go", "unchanged\n")

	rec := boardRequest(t, h, http.MethodGet, "/api/session/"+string(sess)+"/changes", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET changes = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var list struct {
		Changes []struct {
			Path        string    `json:"path"`
			Status      string    `json:"status"`
			Adds        int       `json:"adds"`
			Dels        int       `json:"dels"`
			DiffOmitted bool      `json:"diffOmitted"`
			Changes     int       `json:"changes"`
			LastAt      time.Time `json:"lastAt"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v (body: %s)", err, rec.Body.String())
	}
	if len(list.Changes) != 3 {
		t.Fatalf("list has %d entries, want 3 created/modified/deleted (%s)", len(list.Changes), rec.Body.String())
	}
	// Sorted by lastAt desc: modified (now), created (-1m), deleted (-3m).
	if list.Changes[0].Path != "pkg/mod.go" || list.Changes[0].Status != "modified" {
		t.Fatalf("first = %+v, want pkg/mod.go modified", list.Changes[0])
	}
	if list.Changes[0].Adds != 2 || list.Changes[0].Dels != 1 || list.Changes[0].Changes != 2 {
		t.Fatalf("modified counts = %+v, want adds 2 dels 1 changes 2", list.Changes[0])
	}
	if list.Changes[1].Path != "new.go" || list.Changes[1].Status != "created" ||
		list.Changes[1].Adds != 3 || list.Changes[1].Dels != 0 {
		t.Fatalf("second = %+v, want new.go created adds 3 dels 0", list.Changes[1])
	}
	if list.Changes[2].Path != "gone.go" || list.Changes[2].Status != "deleted" ||
		list.Changes[2].Adds != 0 || list.Changes[2].Dels != 2 {
		t.Fatalf("third = %+v, want gone.go deleted adds 0 dels 2", list.Changes[2])
	}
	for _, c := range list.Changes {
		if c.DiffOmitted {
			t.Fatalf("entry %+v flagged diffOmitted for small text files", c)
		}
	}

	// Detail for the modified file: texts and a standard unified diff.
	rec = boardRequest(t, h, http.MethodGet,
		"/api/session/"+string(sess)+"/changes?file="+url.QueryEscape("pkg/mod.go"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET detail = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var detail struct {
		Path    string `json:"path"`
		Status  string `json:"status"`
		OldText string `json:"oldText"`
		NewText string `json:"newText"`
		Diff    string `json:"diff"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Path != "pkg/mod.go" || detail.Status != "modified" ||
		detail.OldText != "alpha\nbeta\ngamma\n" || detail.NewText != "alpha\nBETA\ngamma\ndelta\n" {
		t.Fatalf("detail = %+v", detail)
	}
	if !strings.Contains(detail.Diff, "--- a/pkg/mod.go") || !strings.Contains(detail.Diff, "-beta") ||
		!strings.Contains(detail.Diff, "+BETA") || !strings.Contains(detail.Diff, "+delta") {
		t.Fatalf("diff = %q, want unified diff with the changed lines", detail.Diff)
	}

	// A file with no baseline in this session is a 404, not an empty diff.
	rec = boardRequest(t, h, http.MethodGet,
		"/api/session/"+string(sess)+"/changes?file="+url.QueryEscape("nope.go"), "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown detail = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}

	// Another session sees none of this session's baselines.
	rec = boardRequest(t, h, http.MethodGet, "/api/session/ses_other/changes", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"changes":[]`) {
		t.Fatalf("other session = %d %s, want empty list", rec.Code, rec.Body.String())
	}
}

// TestSessionChangesBinaryOmitted: a binary current side lists with
// diffOmitted and zero counts, and its detail carries no texts.
func TestSessionChangesBinaryOmitted(t *testing.T) {
	srv := fileChangeTestServer(t)
	h := srv.routes()
	sess := session.SessionID("ses_bin")
	seedBaseline(t, srv, sess, "bin.dat", true, "text\x00old\n")
	writeProjFile(t, srv, "bin.dat", "text\x00new\n")

	rec := boardRequest(t, h, http.MethodGet, "/api/session/"+string(sess)+"/changes", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d (body: %s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"diffOmitted":true`) ||
		!strings.Contains(rec.Body.String(), `"adds":0`) {
		t.Fatalf("list = %s, want diffOmitted with zero counts", rec.Body.String())
	}
	// Detail agrees: no texts, diffOmitted set.
	rec = boardRequest(t, h, http.MethodGet,
		"/api/session/"+string(sess)+"/changes?file="+url.QueryEscape("bin.dat"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET detail = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var detail struct {
		OldText     string `json:"oldText"`
		NewText     string `json:"newText"`
		Diff        string `json:"diff"`
		DiffOmitted bool   `json:"diffOmitted"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if !detail.DiffOmitted || detail.OldText != "" || detail.NewText != "" || detail.Diff != "" {
		t.Fatalf("detail = %+v, want omitted with no texts", detail)
	}
}
