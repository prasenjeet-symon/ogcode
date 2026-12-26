package codemap

import (
	"strings"
	"testing"
)

const sqlSource = `-- +goose Up
-- Creates the widget table.
CREATE TABLE widgets (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL
);

-- Looks up a widget by name.
CREATE INDEX IF NOT EXISTS idx_widgets_name ON widgets (name);

/* Audit log for widgets. */
CREATE TRIGGER widgets_audit AFTER INSERT ON widgets FOR EACH ROW EXECUTE FUNCTION audit_fn();

CREATE VIEW active_widgets AS
SELECT * FROM widgets WHERE name IS NOT NULL;

ALTER TABLE gadgets ADD COLUMN color TEXT;

INSERT INTO widgets (name) VALUES ('x');
`

func TestOutlineSQL(t *testing.T) {
	fm, err := Outline(write(t, "001_widgets.sql", sqlSource))
	if err != nil {
		t.Fatal(err)
	}
	if fm.Lang != "sql" || fm.Fallback || fm.ParseError {
		t.Fatalf("lang=%q fallback=%v parseError=%v, want sql, parsed cleanly", fm.Lang, fm.Fallback, fm.ParseError)
	}

	cases := []struct {
		name, kind string
		start, end int
		depth      int
		sig, doc   string
	}{
		// The goose marker stays in the range but is filtered out of the doc.
		{"widgets", "table", 1, 6, 0, "CREATE TABLE widgets", "Creates the widget table."},
		{"idx_widgets_name", "index", 8, 9, 0, "CREATE INDEX IF NOT EXISTS idx_widgets_name ON widgets (name)", "Looks up a widget by name."},
		{"widgets_audit", "trigger", 11, 12, 0, "CREATE TRIGGER widgets_audit AFTER INSERT ON widgets FOR EACH ROW EXECUTE FUNCTION audit_fn()", "Audit log for widgets."},
		{"active_widgets", "view", 14, 15, 0, "CREATE VIEW active_widgets AS", ""},
		{"gadgets", "alter", 17, 17, 0, "ALTER TABLE gadgets ADD COLUMN color TEXT", ""},
	}
	for _, c := range cases {
		s := find(t, fm, c.name)
		if s.Kind != c.kind || s.StartLine != c.start || s.EndLine != c.end || s.Depth != c.depth || s.Signature != c.sig || s.Doc != c.doc {
			t.Errorf("%s = kind %q %d-%d depth %d %q doc %q, want kind %q %d-%d depth %d %q doc %q",
				c.name, s.Kind, s.StartLine, s.EndLine, s.Depth, s.Signature, s.Doc, c.kind, c.start, c.end, c.depth, c.sig, c.doc)
		}
	}

	// DML is not a declaration.
	for _, s := range fm.Symbols {
		if s.StartLine == 19 {
			t.Errorf("INSERT was captured as %q — DML belongs in no outline", s.Signature)
		}
	}
}

// DDL beyond the core table/view/index kinds: schemas, sequences, extensions,
// policies, roles and databases, the alter and drop variants, COMMENT ON,
// GRANT, REVOKE and REFRESH MATERIALIZED VIEW. A schema-qualified name keeps
// its schema and identifier quotes are stripped.
const sqlDDLSource = `CREATE SCHEMA IF NOT EXISTS analytics;
CREATE SEQUENCE public.widget_seq START 1;
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE POLICY user_isolation ON widgets FOR SELECT USING (true);
CREATE ROLE app_user;
CREATE DATABASE appdb;
CREATE TABLE public.widgets (id INTEGER PRIMARY KEY);
CREATE TABLE "Quoted Tbl" (id INTEGER);
CREATE INDEX idx_widgets_name ON public.widgets (id);
ALTER VIEW active_widgets RENAME TO active_widgets_v2;
ALTER INDEX idx_widgets_name RENAME TO idx_widgets_name_v2;
ALTER SEQUENCE widget_seq RESTART WITH 100;
ALTER TYPE status ADD VALUE 'archived';
ALTER ROLE app_user SET search_path TO public;
DROP TABLE public.widgets;
DROP INDEX public.idx_widgets_name;
DROP SCHEMA analytics;
DROP SEQUENCE widget_seq;
DROP EXTENSION pgcrypto;
DROP ROLE app_user;
DROP DATABASE appdb;
COMMENT ON TABLE widgets IS 'the widgets';
GRANT SELECT ON widgets TO app_user;
REVOKE SELECT ON widgets FROM app_user;
REFRESH MATERIALIZED VIEW mv_widgets;
`

func TestOutlineSQLDDLObjects(t *testing.T) {
	fm, err := Outline(write(t, "002_objects.sql", sqlDDLSource))
	if err != nil {
		t.Fatal(err)
	}
	if fm.Lang != "sql" || fm.Fallback || fm.ParseError {
		t.Fatalf("lang=%q fallback=%v parseError=%v, want sql, parsed cleanly", fm.Lang, fm.Fallback, fm.ParseError)
	}

	want := []struct{ name, kind string }{
		{"analytics", "schema"},
		{"public.widget_seq", "sequence"},
		{"pgcrypto", "extension"},
		{"user_isolation", "policy"},
		{"app_user", "role"},
		{"appdb", "database"},
		{"public.widgets", "table"},
		{"Quoted Tbl", "table"},
		{"idx_widgets_name", "index"},
		{"active_widgets", "alter"},
		{"idx_widgets_name", "alter"},
		{"widget_seq", "alter"},
		{"status", "alter"},
		{"app_user", "alter"},
		{"public.widgets", "drop"},
		{"public.idx_widgets_name", "drop"},
		{"analytics", "drop"},
		{"widget_seq", "drop"},
		{"pgcrypto", "drop"},
		{"app_user", "drop"},
		{"appdb", "drop"},
		{"widgets", "comment"},
		{"widgets", "grant"},
		{"widgets", "revoke"},
		{"mv_widgets", "refresh"},
	}
	if len(fm.Symbols) != len(want) {
		for _, s := range fm.Symbols {
			t.Logf("got %s %s", s.Kind, s.Name)
		}
		t.Fatalf("got %d symbols, want %d", len(fm.Symbols), len(want))
	}
	for i, w := range want {
		s := fm.Symbols[i]
		if s.Name != w.name || s.Kind != w.kind {
			t.Errorf("symbol %d = %s %q, want %s %q", i, s.Kind, s.Name, w.kind, w.name)
		}
	}
}

// The Postgres-shaped grammar reports SQLite dialect syntax as a parse error.
// SQL swaps the generic "syntax errors" note for dialect-specific wording, so
// a reader is not sent hunting for a mistake the file does not contain.
func TestSQLDialectParseErrorNote(t *testing.T) {
	src := "CREATE TABLE widgets (id INTEGER);\nCREATE VIRTUAL TABLE docs_fts USING fts5(title, body);\n"
	fm, err := Outline(write(t, "003_fts.sql", src))
	if err != nil {
		t.Fatal(err)
	}
	if !fm.ParseError {
		t.Fatal("ParseError = false for SQLite FTS5 syntax the Postgres grammar cannot parse")
	}
	out := Render(fm)
	if strings.Contains(out, "the file has syntax errors") {
		t.Errorf("generic syntax-error note survived for SQL:\n%s", out)
	}
	if !strings.Contains(out, "note: some SQL dialect syntax does not parse") {
		t.Errorf("SQL dialect note missing:\n%s", out)
	}
}

// SQL is for the outline only: the grammar is Postgres-shaped and dialect
// extensions (SQLite FTS5, goose markers) read as syntax errors.
func TestSQLIsNotSyntaxChecked(t *testing.T) {
	if lookup("x.sql") != nil {
		t.Error("x.sql resolves to a checked grammar")
	}
	if lookupForOutline("x.sql") == nil {
		t.Error("x.sql has no outline grammar")
	}
}
