package db

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestMutatesClassifiesStatements pins the routing predicate behind every
// query entry point: plain reads stay on the read pool, writes through any
// entry point (including comment- or CTE-prefixed ones) must reach the
// single writer or they contend with it for the write lock.
func TestMutatesClassifiesStatements(t *testing.T) {
	cases := []struct {
		query string
		want  bool
	}{
		{"SELECT id FROM t", false},
		{"  select 1", false},
		{"(SELECT 1)", false},
		{"PRAGMA journal_mode", false},
		{"INSERT INTO t VALUES (1)", true},
		{"update t set v = 1 RETURNING id", true},
		{"DELETE FROM t RETURNING id", true},
		{"REPLACE INTO t VALUES (1)", true},
		{"-- a leading comment\nINSERT INTO t VALUES (1)", true},
		{"/* block */ UPDATE t SET v = 1", true},
		{"-- one\n-- two\n DELETE FROM t", true},
		{"WITH x AS (SELECT 1) INSERT INTO t SELECT * FROM x", true},
		{"WITH x AS (SELECT 1) SELECT * FROM x", false},
		{"INSERTED INTO t", false}, // word boundary: not the INSERT verb
		{"/* unterminated INSERT", false},
	}
	for _, c := range cases {
		if got := mutates(c.query); got != c.want {
			t.Errorf("mutates(%q) = %v, want %v", c.query, got, c.want)
		}
	}
}

// TestQueryEntryPointsRouteWritesToTheWriter pins that Query/QueryRow — not
// just QueryContext — send a RETURNING write to the single writer: the
// mutation must land and be visible to a later read, whichever entry point
// issued it.
func TestQueryEntryPointsRouteWritesToTheWriter(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open temp db: %v", err)
	}
	defer d.Close()

	if _, err := d.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}

	// Query (no Context) with RETURNING.
	rows, err := d.Query(`INSERT INTO t (v) VALUES (?) RETURNING id`, "via-query")
	if err != nil {
		t.Fatalf("query insert: %v", err)
	}
	var id int64
	if !rows.Next() || rows.Scan(&id) != nil {
		t.Fatalf("scan returning id failed")
	}
	rows.Close()

	// QueryRow with a comment-prefixed UPDATE ... RETURNING.
	var v string
	if err := d.QueryRow("-- bump\nUPDATE t SET v = ? WHERE id = ? RETURNING v", "via-row", id).Scan(&v); err != nil {
		t.Fatalf("queryrow update: %v", err)
	}
	if v != "via-row" {
		t.Errorf("RETURNING v = %q, want via-row", v)
	}

	var stored string
	if err := d.QueryRow(`SELECT v FROM t WHERE id = ?`, id).Scan(&stored); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if stored != "via-row" {
		t.Errorf("stored v = %q, want via-row (write reached the database)", stored)
	}
}

// TestDsnPathEscapesSpecialChars pins that a project path containing '?' or
// '#' cannot corrupt DSN parsing: such paths become percent-escaped file:
// URIs, while plain paths pass through untouched.
func TestDsnPathEscapesSpecialChars(t *testing.T) {
	if got := dsnPath("/plain/project.db"); got != "/plain/project.db" {
		t.Errorf("plain path altered: %q", got)
	}
	for _, p := range []string{"/we?rd/project.db", "/we#rd/project.db"} {
		got := dsnPath(p)
		if strings.Contains(got, "?") || strings.Contains(got, "#") {
			t.Errorf("dsnPath(%q) = %q still carries a DSN metacharacter", p, got)
		}
		if !strings.HasPrefix(got, "file:") {
			t.Errorf("dsnPath(%q) = %q, want file: URI", p, got)
		}
	}
}
