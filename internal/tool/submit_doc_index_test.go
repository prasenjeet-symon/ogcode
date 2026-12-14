package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/docindex"
)

// The label ceiling is advertised to the model as maxItems in the schema, and
// the constant is what the code enforces. If the two drift, the model is told a
// limit the tool does not have (or worse, the reverse) — the exact class of
// contradiction that had the prompt asking for "4-8" while the tool description
// said "2-5".
func TestSubmitDocIndex_LabelCeilingMatchesSchema(t *testing.T) {
	var schema struct {
		Properties struct {
			Pages struct {
				Items struct {
					Properties struct {
						Labels struct {
							MaxItems *int `json:"maxItems"`
						} `json:"labels"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"pages"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(SubmitDocIndexTool{}.Parameters(), &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}

	got := schema.Properties.Pages.Items.Properties.Labels.MaxItems
	if got == nil {
		t.Fatalf("labels has no maxItems — the ceiling is not advertised to the model")
	}
	if *got != MaxLabelsPerPage {
		t.Errorf("schema maxItems = %d, want MaxLabelsPerPage (%d)", *got, MaxLabelsPerPage)
	}
}

// The submit_doc_index tool's canonical parameter is doc_path, but the
// pdf_index and docx_index siblings take `path`, and models drift between the
// two spellings. The tool must accept the sibling spelling as a fallback — the
// canonical name preferred when both arrive, and doc_path-only callers
// unchanged.
func TestSubmitDocIndex_AcceptsSiblingPathSpelling(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	store := docindex.NewStore(database)
	tool := NewSubmitDocIndexTool(store)

	// A path-only call — the sibling spelling — must land the labels.
	args, _ := json.Marshal(map[string]any{
		"path":  "/proj/b.go",
		"pages": []map[string]any{{"page_num": 1, "labels": []string{"auth"}}},
	})
	if _, err := tool.Execute(context.Background(), args, Context{}); err != nil {
		t.Fatalf("path-only execute: %v", err)
	}
	if entries, err := store.GetByDoc("/proj/b.go"); err != nil || len(entries) != 1 {
		t.Fatalf("path-only call not stored: entries=%d err=%v", len(entries), err)
	}

	// When both spellings arrive the canonical doc_path wins.
	args, _ = json.Marshal(map[string]any{
		"doc_path": "/proj/c.go",
		"path":     "/proj/b.go",
		"pages":    []map[string]any{{"page_num": 1, "labels": []string{"auth"}}},
	})
	if _, err := tool.Execute(context.Background(), args, Context{}); err != nil {
		t.Fatalf("both-spellings execute: %v", err)
	}
	if entries, err := store.GetByDoc("/proj/c.go"); err != nil || len(entries) != 1 {
		t.Fatalf("canonical doc_path not preferred: entries under c.go=%d err=%v", len(entries), err)
	}
	if entries, err := store.GetByDoc("/proj/b.go"); err != nil || len(entries) != 1 {
		t.Fatalf("the both-spellings call must not have touched b.go's row: entries=%d err=%v", len(entries), err)
	}
}

// A page number below 1 is a hallucination, and it must never reach the store: a
// stored page 0 would be advertised by docx_index and refused by
// read_docx_page. The whole call is refused, so nothing from the batch lands.
func TestSubmitDocIndex_RejectsPagesBelowOne(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	store := docindex.NewStore(database)
	tool := NewSubmitDocIndexTool(store)

	for _, bad := range []int{0, -2} {
		args, _ := json.Marshal(map[string]any{
			"doc_path": "/proj/a.docx",
			"pages": []map[string]any{
				{"page_num": 1, "labels": []string{"kept out"}},
				{"page_num": bad, "labels": []string{"rejected"}},
			},
		})
		res, err := tool.Execute(context.Background(), args, Context{})
		if err != nil {
			t.Fatalf("execute with page_num %d: %v", bad, err)
		}
		want := fmt.Sprintf("page_num must be >= 1 (got %d); pages are 1-based pseudo-pages", bad)
		if res.Output != want {
			t.Errorf("page_num %d output = %q, want %q", bad, res.Output, want)
		}
		if entries, err := store.GetByDoc("/proj/a.docx"); err != nil || len(entries) != 0 {
			t.Fatalf("a rejected call (page_num %d) wrote %d rows (err=%v), want 0", bad, len(entries), err)
		}
	}
}

// Every label handed to the tool is stored — the tool is not a second, quieter
// cap beneath the schema's. A model that supplies labels up to the ceiling must
// find all of them on the row.
func TestSubmitDocIndex_StoresEveryLabel(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	store := docindex.NewStore(database)
	tool := NewSubmitDocIndexTool(store)

	labels := make([]string, MaxLabelsPerPage)
	for i := range labels {
		labels[i] = string(rune('a' + i%26))
	}

	args, _ := json.Marshal(map[string]any{
		"doc_path": "/proj/a.go",
		"pages":    []map[string]any{{"page_num": 1, "labels": labels}},
	})
	if _, err := tool.Execute(context.Background(), args, Context{}); err != nil {
		t.Fatalf("execute: %v", err)
	}

	entries, err := store.GetByDoc("/proj/a.go")
	if err != nil {
		t.Fatalf("get by doc: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("want 1 page entry, got %d", len(entries))
	}
	if len(entries[0].Labels) != len(labels) {
		t.Errorf("stored %d labels, want all %d — the tool dropped labels the schema allowed",
			len(entries[0].Labels), len(labels))
	}
}

// The ceiling the schema advertises is enforced in Execute: a page carrying
// more than MaxLabelsPerPage labels refuses the whole call and stores nothing.
// A partial submission (one page of a multi-page document) is accepted.
func TestSubmitDocIndex_EnforcesLabelCeilingAndAcceptsPartial(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	store := docindex.NewStore(database)
	tool := NewSubmitDocIndexTool(store)

	labels := make([]string, MaxLabelsPerPage+1)
	for i := range labels {
		labels[i] = fmt.Sprintf("topic%02d", i)
	}
	args, _ := json.Marshal(map[string]any{
		"doc_path": "/proj/big.go",
		"pages":    []map[string]any{{"page_num": 1, "labels": labels}},
	})
	res, err := tool.Execute(context.Background(), args, Context{})
	if err != nil {
		t.Fatalf("execute over-cap: %v", err)
	}
	want := fmt.Sprintf("page 1 carries %d labels — the ceiling is %d per page; send at most %d distinct topics for one page", MaxLabelsPerPage+1, MaxLabelsPerPage, MaxLabelsPerPage)
	if res.Output != want {
		t.Errorf("over-cap output = %q, want %q", res.Output, want)
	}
	if entries, err := store.GetByDoc("/proj/big.go"); err != nil || len(entries) != 0 {
		t.Fatalf("an over-cap call wrote %d rows (err=%v), want 0", len(entries), err)
	}

	// Partial: one page of a document submitted on its own lands.
	args, _ = json.Marshal(map[string]any{
		"doc_path": "/proj/big.go",
		"pages":    []map[string]any{{"page_num": 7, "labels": []string{"auth"}}},
	})
	if _, err := tool.Execute(context.Background(), args, Context{}); err != nil {
		t.Fatalf("partial execute: %v", err)
	}
	if entries, err := store.GetByDoc("/proj/big.go"); err != nil || len(entries) != 1 || entries[0].PageNum != 7 {
		t.Errorf("partial submission not stored: entries=%+v err=%v", entries, err)
	}
}

// End-to-end regression: the index tool's pages arrive as a stringified
// array ("pages": "[{...}]"). The decode unwraps it, so the pages are stored
// instead of erroring out of the submission.
func TestSubmitDocIndex_AcceptsStringifiedPages(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	store := docindex.NewStore(database)
	tool := NewSubmitDocIndexTool(store)

	args := json.RawMessage(`{"doc_path": "/proj/a.go", "pages": "[{\"page_num\": 1, \"labels\": [\"auth\", \"indexing\"]}]"}`)
	if _, err := tool.Execute(context.Background(), args, Context{}); err != nil {
		t.Fatalf("execute: %v", err)
	}

	entries, err := store.GetByDoc("/proj/a.go")
	if err != nil {
		t.Fatalf("get by doc: %v", err)
	}
	if len(entries) != 1 || len(entries[0].Labels) != 2 ||
		entries[0].Labels[0] != "auth" || entries[0].Labels[1] != "indexing" {
		t.Errorf("got %+v, want one entry with labels [auth indexing]", entries)
	}
}
