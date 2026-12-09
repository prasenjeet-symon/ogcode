package note

import (
	"path/filepath"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

func testStore(t *testing.T) (*Store, string) {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	dir := t.TempDir()
	n := &Note{
		ID: "note_test1", Directory: dir, Title: "T", Query: "q",
		Content: "# T\nv1", SessionID: "ses_1", Status: StatusGenerating,
		Version: 1, CreatedAt: Now(), UpdatedAt: Now(),
	}
	if err := NewStore(database).Create(n); err != nil {
		t.Fatalf("create note: %v", err)
	}
	return NewStore(database), dir
}

// TestSaveContentVersionsAtomically pins the transactional save: each save
// bumps the note version by exactly one and records exactly one snapshot
// row, with content, title and status all landing together.
func TestSaveContentVersionsAtomically(t *testing.T) {
	store, _ := testStore(t)

	if err := store.SaveContent("note_test1", "T2", "# T2\nv2"); err != nil {
		t.Fatalf("save 1: %v", err)
	}
	if err := store.SaveContent("note_test1", "T3", "# T3\nv3"); err != nil {
		t.Fatalf("save 2: %v", err)
	}

	n, err := store.Get("note_test1")
	if err != nil || n == nil {
		t.Fatalf("get: %v (nil=%v)", err, n == nil)
	}
	if n.Version != 3 {
		t.Errorf("version = %d, want 3 (create=1, two saves)", n.Version)
	}
	if n.Title != "T3" || n.Status != StatusDone {
		t.Errorf("title/status = %q/%q, want T3/done", n.Title, n.Status)
	}

	versions, err := store.ListVersions("note_test1")
	if err != nil {
		t.Fatalf("list versions: %v", err)
	}
	if len(versions) != 2 {
		t.Fatalf("snapshots = %d, want 2", len(versions))
	}
	seen := map[int]bool{}
	for _, v := range versions {
		if seen[v.Version] {
			t.Errorf("duplicate snapshot version %d", v.Version)
		}
		seen[v.Version] = true
	}
	if !seen[2] || !seen[3] {
		t.Errorf("snapshot versions = %v, want {2,3}", seen)
	}
}

// TestFinalizeBySessionVersionsAtomically pins the agent-loop completion
// path: finalize bumps the version once, stamps done (or error), extracts
// the title, and records exactly one snapshot.
func TestFinalizeBySessionVersionsAtomically(t *testing.T) {
	store, _ := testStore(t)

	if err := store.FinalizeBySession("ses_1", "# Shiny\nbody", ""); err != nil {
		t.Fatalf("finalize: %v", err)
	}
	n, err := store.Get("note_test1")
	if err != nil || n == nil {
		t.Fatalf("get: %v", err)
	}
	if n.Version != 2 || n.Status != StatusDone || n.Title != "Shiny" {
		t.Errorf("after finalize: version=%d status=%q title=%q, want 2/done/Shiny", n.Version, n.Status, n.Title)
	}
	versions, err := store.ListVersions("note_test1")
	if err != nil {
		t.Fatalf("list versions: %v", err)
	}
	if len(versions) != 1 || versions[0].Version != 2 {
		t.Errorf("snapshots = %+v, want one at version 2", versions)
	}
}
