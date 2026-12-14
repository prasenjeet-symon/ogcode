package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// migrateTo opens a raw write handle on a new database migrated up to version.
func migrateTo(t *testing.T, path string, version int64) *sql.DB {
	t.Helper()
	w, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	w.SetMaxOpenConns(2) // the NoTx migration needs a connection beside goose's own
	p, err := newMigrationProvider(w)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(context.Background(), version); err != nil {
		t.Fatalf("migrate to %d: %v", version, err)
	}
	return w
}

// Migration 100 rebuilds idx_turn_summary_session as the unique index 082
// declares. A database that carried the plain index from an earlier draft may
// hold two summaries under one turn number: the rebuild must not fail on
// them, and must not delete either.
func TestMigration100RestoresUniqueTurnIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	w := migrateTo(t, path, 99)

	// Put the database in the drifted shape, with colliding rows.
	for _, stmt := range []string{
		`DROP INDEX idx_turn_summary_session`,
		`CREATE INDEX idx_turn_summary_session ON turn_summary(session_id, turn_index)`,
		`INSERT INTO session (id, directory, title, time_created, time_updated) VALUES ('s1','/p','t',0,0), ('s2','/p','t',0,0)`,
		`INSERT INTO turn_summary (id, session_id, turn_index, summary, time_created) VALUES
			('a', 's1', 1, 'one',          10),
			('b', 's1', 2, 'two',          20),
			('c', 's1', 2, 'two again',    30),
			('d', 's1', 2, 'two once more',40),
			('e', 's1', 3, 'three',        50),
			('f', 's2', 1, 'other one',    10),
			('g', 's2', 2, 'other two',    20)`,
	} {
		if _, err := w.Exec(stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	w.Close()

	d, err := Open(path)
	if err != nil {
		t.Fatalf("open across migration 100: %v", err)
	}
	defer d.Close()

	got := map[string]int{}
	rows, err := d.Query(`SELECT id, turn_index FROM turn_summary`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var idx int
		if err := rows.Scan(&id, &idx); err != nil {
			t.Fatal(err)
		}
		got[id] = idx
	}
	// The first row of each collision stays; the later ones go to the end of
	// their session in the order they were written. Nothing else moves.
	want := map[string]int{"a": 1, "b": 2, "e": 3, "c": 4, "d": 5, "f": 1, "g": 2}
	for id, idx := range want {
		if got[id] != idx {
			t.Errorf("summary %s has turn_index %d, want %d", id, got[id], idx)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d summaries survive, want %d", len(got), len(want))
	}

	var unique int
	if err := d.QueryRow(`SELECT "unique" FROM pragma_index_list('turn_summary') WHERE name = 'idx_turn_summary_session'`).Scan(&unique); err != nil {
		t.Fatalf("read index: %v", err)
	}
	if unique != 1 {
		t.Error("idx_turn_summary_session is not unique after migration 100")
	}
	if _, err := d.Exec(`INSERT INTO turn_summary (id, session_id, turn_index, summary, time_created) VALUES ('z', 's1', 1, 'dup', 0)`); err == nil {
		t.Error("a second summary under an existing turn number was accepted")
	}
}

// The change feed lists a directory's newest changes by id. With only the
// (directory, path, rev) and (directory, created_at) indexes that read sorted
// every row of the directory; migration 100's index hands them over in order.
func TestChangeFeedReadsWithoutSorting(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, q := range []string{
		`SELECT id, path, rev, session_id, agent, tool, note, diff, diff_omitted, created_at
		   FROM file_change WHERE directory = ? ORDER BY id DESC LIMIT ?`,
		`SELECT id, path, rev, session_id, agent, tool, note, diff, diff_omitted, created_at
		   FROM file_change WHERE directory = ? AND id < ? ORDER BY id DESC LIMIT ?`,
	} {
		args := []any{"/p", 50}
		if strings.Contains(q, "id < ?") {
			args = []any{"/p", 1000, 50}
		}
		rows, err := d.Query(`EXPLAIN QUERY PLAN `+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		joined := strings.Join(plan, " | ")
		if strings.Contains(joined, "TEMP B-TREE") || strings.Contains(joined, "SCAN") {
			t.Errorf("the change feed still sorts or scans: %s", joined)
		}
	}
}
