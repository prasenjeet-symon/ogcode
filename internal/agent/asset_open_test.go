package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

func writeAssetTestFile(t *testing.T, dir, rel, content string) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func assetResult() *tool.Result { return &tool.Result{Title: "ok", Output: "done"} }

// The core rule: a renderable file the turn created opens (wherever it
// landed), a file under public/ opens when the turn finished it, and the
// app's own pre-existing HTML merely edited outside public/ does not.
func TestOpenAssetTrackerCandidates(t *testing.T) {
	dir := t.TempDir()
	writeAssetTestFile(t, dir, "web/index.html", "<html>old</html>")      // pre-existing
	writeAssetTestFile(t, dir, "public/report.html", "<html>old</html>")  // pre-existing, on the shelf
	writeAssetTestFile(t, dir, "public/nested/chart.svg", "<svg/>")       // pre-existing, on the shelf
	writeAssetTestFile(t, dir, "public/untouched.html", "<html>x</html>") // pre-existing, never touched
	writeAssetTestFile(t, dir, "notes.md", "old")                         // pre-existing text

	tr := newOpenAssetTracker(true, dir)
	observe := func(name, path string) {
		input, _ := json.Marshal(map[string]string{"path": path})
		tr.observe(name, input, assetResult(), dir, nil)
	}
	observe("edit", "web/index.html")          // pre-existing outside public/: excluded
	observe("write", "public/report.html")     // shelf rewrite: included
	observe("edit", "public/nested/chart.svg") // shelf rewrite: included
	observe("write", "report.html")            // brand new at the root: included
	observe("write", "out/diagram.png")        // brand new image: included
	observe("write", "main.go")                // not renderable: ignored
	observe("read", "unrelated.html")          // not a mutating call: ignored

	want := []string{
		filepath.Join(dir, "out", "diagram.png"),
		filepath.Join(dir, "public", "nested", "chart.svg"),
		filepath.Join(dir, "public", "report.html"),
		filepath.Join(dir, "report.html"),
	}
	for i := range want {
		want[i] = filepath.ToSlash(want[i])
	}
	if got := tr.candidates(dir); !reflect.DeepEqual(got, want) {
		t.Errorf("candidates =\n%v\nwant\n%v", got, want)
	}
}

func TestOpenAssetTrackerLatexAlwaysCounts(t *testing.T) {
	dir := t.TempDir()
	// last turn's output.pdf already exists: only the success phrase (a
	// fresh compile this turn) may qualify it.
	pdf := writeAssetTestFile(t, dir, "output.pdf", "%PDF-old")
	tr := newOpenAssetTracker(true, dir)

	bad := &tool.Result{Output: "pdflatex compilation failed (pass 1): boom"}
	tr.observe("latex_to_pdf", json.RawMessage(`{"source":"x"}`), bad, dir, nil)
	if got := tr.candidates(dir); len(got) != 0 {
		t.Fatalf("failed compile candidates = %v, want none", got)
	}

	good := &tool.Result{Output: "PDF generated successfully: " + pdf + " (1.2 KB)\n\nYou can open this file."}
	tr.observe("latex_to_pdf", json.RawMessage(`{"source":"x"}`), good, dir, nil)
	want := filepath.ToSlash(pdf)
	if got := tr.candidates(dir); len(got) != 1 || got[0] != want {
		t.Errorf("candidates = %v, want [%s]", got, want)
	}
}

func TestOpenAssetTrackerDisabledAndErrors(t *testing.T) {
	dir := t.TempDir()
	tr := newOpenAssetTracker(false, dir)
	input, _ := json.Marshal(map[string]string{"path": "public/x.html"})
	res := assetResult()
	tr.observe("write", input, res, dir, errorsNew("boom"))
	tr.observe("write", input, res, dir, nil)
	if got := tr.candidates(dir); got != nil {
		t.Errorf("disabled tracker candidates = %v, want nil", got)
	}

	en := newOpenAssetTracker(true, dir)
	en.observe("write", input, assetResult(), dir, errorsNew("boom"))
	if got := en.candidates(dir); len(got) != 0 {
		t.Errorf("errored write candidates = %v, want none", got)
	}
	// A nil tracker is safe to touch (a turn that exits before arming).
	var nilTr *openAssetTracker
	nilTr.observe("write", input, assetResult(), dir, nil)
	if got := nilTr.candidates(dir); got != nil {
		t.Errorf("nil tracker candidates = %v, want nil", got)
	}
}

func errorsNew(s string) error { return &assetTestError{s} }

type assetTestError struct{ s string }

func (e *assetTestError) Error() string { return e.s }

// Files already under public/ stage at their own relative path; files
// elsewhere copy in under their base name, never overwriting a different
// file already on the shelf, and an identical copy reuses the staged name.
func TestStageAssetForPublic(t *testing.T) {
	dir := t.TempDir()
	shelved := writeAssetTestFile(t, dir, "public/report.html", "v1")
	if got := stageAssetForPublic(dir, filepath.ToSlash(shelved)); got != "report.html" {
		t.Errorf("shelved rel = %q, want report.html", got)
	}

	src := writeAssetTestFile(t, dir, "build/report.html", "v2")
	if got := stageAssetForPublic(dir, filepath.ToSlash(src)); got != "report-2.html" {
		t.Errorf("colliding rel = %q, want report-2.html", got)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "public", "report-2.html")); err != nil || string(data) != "v2" {
		t.Errorf("staged copy = %q, %v; want v2", data, err)
	}
	// The shelf's original is untouched, and re-staging identical bytes
	// reuses the staged copy instead of minting report-3.
	if data, _ := os.ReadFile(shelved); string(data) != "v1" {
		t.Errorf("shelf original overwritten: %q", data)
	}
	if got := stageAssetForPublic(dir, filepath.ToSlash(src)); got != "report-2.html" {
		t.Errorf("restaged rel = %q, want report-2.html", got)
	}
	// A vanished source stages nothing.
	if got := stageAssetForPublic(dir, filepath.ToSlash(filepath.Join(dir, "gone.pdf"))); got != "" {
		t.Errorf("missing rel = %q, want empty", got)
	}
}

// The turn-end opener hands the server closure the staged /public-relative
// paths, deduped and sorted, and only for the build agent with a closure.
func TestOpenAssetsTurnHandsStagedRelsToClosure(t *testing.T) {
	dir := t.TempDir()
	writeAssetTestFile(t, dir, "public/a.html", "a")
	tr := newOpenAssetTracker(true, dir)
	input := func(p string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"path": p})
		return b
	}
	tr.observe("write", input("public/a.html"), assetResult(), dir, nil)
	tr.observe("write", input("b.html"), assetResult(), dir, nil)
	tr.observe("write", input("b.html"), assetResult(), dir, nil) // dup must collapse
	writeAssetTestFile(t, dir, "b.html", "b")

	var gotRels []string
	lr := &LoopRunner{BrowserOpenAsset: func(_ session.SessionID, rels []string) { gotRels = rels }}
	lr.openAssetsTurn("build", "", tr, dir)
	if want := []string{"a.html", "b.html"}; !reflect.DeepEqual(gotRels, want) {
		t.Fatalf("rels = %v, want %v", gotRels, want)
	}

	// A non-build agent opens nothing even with candidates recorded.
	gotRels = nil
	lr.openAssetsTurn("subagent", "", tr, dir)
	if gotRels != nil {
		t.Errorf("subagent rels = %v, want nil", gotRels)
	}
	// And without the closure the whole feature is inert.
	gotRels = nil
	bare := &LoopRunner{}
	bare.openAssetsTurn("build", "", tr, dir)
	if gotRels != nil {
		t.Errorf("closureless rels = %v, want nil", gotRels)
	}
}

// The prompt sentence that keeps the agent from opening a second tab by
// hand beside the automatic one.
func TestPublicServingPromptTeachesAutoOpen(t *testing.T) {
	p := publicServingPrompt("/tmp/proj")
	for _, want := range []string{
		"opened for the user automatically",
		"new tab of the side Browser panel",
		"Do not open it yourself with browser_navigate as well",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("publicServingPrompt missing %q", want)
		}
	}
}
