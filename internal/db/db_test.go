package db

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestOpenLogsMigrations pins the migration logging path: goose's
// per-migration lines flow through the gooseLog adapter into the default slog
// handler, and Open reports the applied count. Losing these lines is what
// silently hid migration history before.
func TestOpenLogsMigrations(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open temp db: %v", err)
	}
	defer d.Close()

	out := buf.String()
	// A fresh database applies the full migration set, so goose's per-migration
	// line (emitted through the adapter as "goose: OK ...") must appear.
	if !strings.Contains(out, "goose: OK") {
		t.Errorf("per-migration goose output missing from log:\n%s", out)
	}
	if !strings.Contains(out, "migrations applied") {
		t.Errorf("applied-migration count line missing from log:\n%s", out)
	}
}

// TestBoardPostsMigrationUpAndDown pins migration 085: it adds the post log and
// the per-handle delivery cursor, and its Down puts the schema back exactly as
// 084 left it, so a rollback never strands a column or an index.
func TestBoardPostsMigrationUpAndDown(t *testing.T) {
	sqlDB, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	provider, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, embedMigrations)
	if err != nil {
		t.Fatalf("provider: %v", err)
	}
	ctx := context.Background()
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("up: %v", err)
	}

	columns := func(table string) map[string]bool {
		rows, err := sqlDB.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			t.Fatalf("table_info %s: %v", table, err)
		}
		defer rows.Close()
		out := map[string]bool{}
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				t.Fatal(err)
			}
			out[n] = true
		}
		return out
	}
	indexExists := func(name string) bool {
		var n int
		if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}

	post := columns("board_post")
	for _, c := range []string{"seq", "id", "directory", "topic", "from_handle", "to_handle", "text", "created_at"} {
		if !post[c] {
			t.Errorf("board_post is missing column %s: %v", c, post)
		}
	}
	for _, c := range []string{"kind", "path", "lease_until", "urgent"} {
		if post[c] {
			t.Errorf("board_post has the retired column %s", c)
		}
	}
	if !columns("board_agent")["last_seq"] {
		t.Error("board_agent has no last_seq after up")
	}
	if !indexExists("board_post_dir_seq") || !indexExists("board_post_dir_topic") {
		t.Error("board_post indexes missing after up")
	}

	if _, err := provider.DownTo(ctx, 84); err != nil {
		t.Fatalf("down: %v", err)
	}
	if len(columns("board_post")) != 0 {
		t.Error("board_post survives the down migration")
	}
	if columns("board_agent")["last_seq"] {
		t.Error("board_agent.last_seq survives the down migration")
	}
	if indexExists("board_post_dir_seq") || indexExists("board_post_dir_topic") {
		t.Error("board_post indexes survive the down migration")
	}

	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if !columns("board_agent")["last_seq"] {
		t.Error("board_agent.last_seq missing after re-applying")
	}
}
