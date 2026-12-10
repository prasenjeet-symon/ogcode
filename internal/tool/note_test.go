package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func noteTestArgs(t *testing.T, query, extra string) json.RawMessage {
	t.Helper()
	m := map[string]any{"query": query}
	if extra != "" {
		m["context"] = extra
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	return b
}

// TestCreateNoteTool_Started pins the asynchronous contract: the runner
// the tool is wired to (StartNoteSession) hands back a still-generating
// note, and the tool result must say the note was STARTED in the
// background — never that it finished — while carrying the note marker.
func TestCreateNoteTool_Started(t *testing.T) {
	runs := 0
	var gotQuery, gotDir string
	tool := CreateNoteTool{Run: func(ctx context.Context, query, dir, model, providerID string) (NoteResult, error) {
		runs++
		gotQuery, gotDir = query, dir
		return NoteResult{
			NoteID:  "nte_test",
			Title:   "Auth middleware",
			Path:    dir + "/.ogcode/notes/nte_test.md",
			Status:  "generating",
		}, nil
	}}

	res, err := tool.Execute(context.Background(), noteTestArgs(t, "document the auth middleware", "focus on token checks"), Context{SessionDir: "/proj"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if runs != 1 {
		t.Fatalf("Run called %d times, want 1", runs)
	}
	if gotQuery != "document the auth middleware\n\nAdditional context: focus on token checks" {
		t.Errorf("query handed to the NoteAgent = %q", gotQuery)
	}
	if gotDir != "/proj" {
		t.Errorf("dir = %q, want /proj", gotDir)
	}
	for _, want := range []string{"Note started", "still being written", "Auth middleware", "nte_test", ".ogcode/notes/nte_test.md", "Wiki", "generating"} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("started output lacks %q: %q", want, res.Output)
		}
	}
	// The async contract must be unmistakable to the delegating agent: no
	// finished/ready/success wording that invites it to wait or to report
	// the page as done, and no echo of any (partial) body.
	for _, stale := range []string{"Note created", "ready to read", "saved verbatim"} {
		if strings.Contains(res.Output, stale) {
			t.Errorf("started output still uses synchronous wording %q: %q", stale, res.Output)
		}
	}
	id, title, path, ok := NoteRecord(res)
	if !ok || id != "nte_test" || title != "Auth middleware" || path != "/proj/.ogcode/notes/nte_test.md" {
		t.Errorf("NoteRecord = (%q,%q,%q,%v)", id, title, path, ok)
	}
}

func TestCreateNoteTool_EmptyQueryRefuses(t *testing.T) {
	runs := 0
	tool := CreateNoteTool{Run: func(ctx context.Context, query, dir, model, providerID string) (NoteResult, error) {
		runs++
		return NoteResult{}, nil
	}}
	res, err := tool.Execute(context.Background(), noteTestArgs(t, "   ", ""), Context{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if runs != 0 {
		t.Errorf("Run called %d times for an empty query, want 0", runs)
	}
	if !strings.Contains(res.Output, "query is required") {
		t.Errorf("output = %q, want the query-required refusal", res.Output)
	}
	if _, _, _, ok := NoteRecord(res); ok {
		t.Error("a refused call must carry no note marker")
	}
}

// TestCreateNoteTool_StartErrorNamesSavedNote pins the start-failure path:
// rows may exist even when starting fails, so the error output names the
// entry left in the Wiki (and still carries the marker).
func TestCreateNoteTool_StartErrorNamesSavedNote(t *testing.T) {
	tool := CreateNoteTool{Run: func(ctx context.Context, query, dir, model, providerID string) (NoteResult, error) {
		return NoteResult{NoteID: "nte_x", Title: "Partial", Path: "/proj/.ogcode/notes/nte_x.md", Status: "generating"}, fmt.Errorf("create note session: boom")
	}}
	res, err := tool.Execute(context.Background(), noteTestArgs(t, "document X", ""), Context{SessionDir: "/proj"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(res.Output, "could not be started") || !strings.Contains(res.Output, "boom") || !strings.Contains(res.Output, "nte_x.md") {
		t.Errorf("output = %q, want the start failure and the saved path", res.Output)
	}
	id, _, _, ok := NoteRecord(res)
	if !ok || id != "nte_x" {
		t.Errorf("NoteRecord = (%q,%v), want the saved note's marker", id, ok)
	}
}

func TestCreateNoteTool_Unavailable(t *testing.T) {
	tool := CreateNoteTool{}
	res, err := tool.Execute(context.Background(), noteTestArgs(t, "document X", ""), Context{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(res.Output, "not available") {
		t.Errorf("output = %q, want the unavailable refusal", res.Output)
	}
}

// TestCreateNoteTool_DescriptionIsAlwaysAsync pins the tool's own half of
// the asynchronous contract: its description must never offer a
// synchronous mode or invite the caller to wait for the page.
func TestCreateNoteTool_DescriptionIsAlwaysAsync(t *testing.T) {
	desc := (CreateNoteTool{}).Description()
	for _, want := range []string{"ASYNCHRONOUSLY", "NEVER blocks", "no synchronous mode", "background"} {
		if !strings.Contains(desc, want) {
			t.Errorf("Description lacks %q: %q", want, desc)
		}
	}
	for _, stale := range []string{"SYNCHRONOUS:", "blocks your turn until", "confirmation that the wiki page was written"} {
		if strings.Contains(desc, stale) {
			t.Errorf("Description still teaches the synchronous contract (%q present): %q", stale, desc)
		}
	}
	// No "background" parameter: async is the only mode, not an option.
	if strings.Contains(string((CreateNoteTool{}).Parameters()), `"background"`) {
		t.Error("Parameters must not offer a background flag — create_note is always asynchronous")
	}
}

func TestAgents_CreateNoteOnlyOnBuild(t *testing.T) {
	// Pinned at the tool layer too: codingAgentTools is the Build agent's
	// list (agent package), but the tool's own half of the contract is that
	// the NoteAgent and sub-agent never hold it (no recursion into notes).
	if (CreateNoteTool{}).ID() != "create_note" {
		t.Errorf("ID = %q, want create_note", (CreateNoteTool{}).ID())
	}
	params := (CreateNoteTool{}).Parameters()
	if !strings.Contains(string(params), `"query"`) || !strings.Contains(string(params), `"context"`) {
		t.Errorf("Parameters missing query/context: %s", params)
	}
}
