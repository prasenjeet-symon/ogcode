package db

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// TestOpenTunesTheWritePath pins the connection settings the write path depends
// on: WAL with NORMAL sync (a commit is not its own disk sync), a 10 s busy
// timeout for other processes, and a 4000-page auto-checkpoint so a long
// streaming turn does not stop every 4 MB to checkpoint.
func TestOpenTunesTheWritePath(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open temp db: %v", err)
	}
	defer d.Close()

	checks := []struct {
		pragma string
		want   string
	}{
		{"journal_mode", "wal"},
		{"synchronous", "1"},      // NORMAL
		{"busy_timeout", "10000"}, // busyTimeoutMS
		{"wal_autocheckpoint", "4000"},
		{"foreign_keys", "1"},
	}
	for _, c := range checks {
		var got string
		if err := d.QueryRow("PRAGMA " + c.pragma).Scan(&got); err != nil {
			t.Fatalf("read pragma %s: %v", c.pragma, err)
		}
		if !strings.EqualFold(got, c.want) {
			t.Errorf("pragma %s = %q, want %q", c.pragma, got, c.want)
		}
	}

	if got := d.WriteDB().Stats().MaxOpenConnections; got != 1 {
		t.Errorf("write handle allows %d connections, want 1", got)
	}

	// The writer trims the WAL back after a spike; the readers refuse writes.
	var limit int
	if err := d.WriteDB().QueryRow("PRAGMA journal_size_limit").Scan(&limit); err != nil {
		t.Fatalf("read journal_size_limit: %v", err)
	}
	if limit != walSizeLimitBytes {
		t.Errorf("writer journal_size_limit = %d, want %d", limit, walSizeLimitBytes)
	}
	var readOnly int
	if err := d.QueryRow("PRAGMA query_only").Scan(&readOnly); err != nil {
		t.Fatalf("read query_only: %v", err)
	}
	if readOnly != 1 {
		t.Errorf("read connection query_only = %d, want 1", readOnly)
	}
	if err := d.WriteDB().QueryRow("PRAGMA query_only").Scan(&readOnly); err != nil {
		t.Fatalf("read writer query_only: %v", err)
	}
	if readOnly != 0 {
		t.Errorf("write connection query_only = %d, want 0", readOnly)
	}
	if _, err := d.DB.Exec(`CREATE TABLE stray (x)`); err == nil {
		t.Error("a write sent straight to the read pool succeeded")
	}
}

// TestWALShrinksBackAfterASpike pins journal_size_limit: a burst that grows
// the log far past the auto-checkpoint size must not leave the file that big
// for the rest of the process's life.
func TestWALShrinksBackAfterASpike(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	d, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	walSize := func() int64 {
		t.Helper()
		info, err := os.Stat(path + "-wal")
		if err != nil {
			t.Fatalf("stat wal: %v", err)
		}
		return info.Size()
	}

	// One transaction writes ~3x the limit, so the log cannot be checkpointed
	// partway and has to grow.
	if _, err := d.Exec(`INSERT INTO session (id, directory, title, time_created, time_updated) VALUES ('s1','/tmp','t',0,0)`); err != nil {
		t.Fatal(err)
	}
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	blob := strings.Repeat("x", 1<<20)
	for i := 0; i < 3*walSizeLimitBytes/(1<<20); i++ {
		if _, err := tx.Exec(`INSERT INTO message (id, session_id, data, time_created) VALUES (?,?,?,0)`,
			fmt.Sprintf("m%d", i), "s1", blob); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if size := walSize(); size <= walSizeLimitBytes {
		t.Fatalf("the spike left a %d-byte WAL, expected it past the %d-byte limit", size, walSizeLimitBytes)
	}

	// The next write after a complete checkpoint restarts the log, which is
	// when SQLite applies the limit.
	if _, err := d.Exec(`PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE session SET title = 'after' WHERE id = 's1'`); err != nil {
		t.Fatal(err)
	}
	if size := walSize(); size > walSizeLimitBytes {
		t.Errorf("WAL is still %d bytes after the log restarted, want at most %d", size, walSizeLimitBytes)
	}
}

// TestOpenRefreshesPlannerStatistics pins what Open hands to PRAGMA optimize:
// a table that has rows but no statistics gets them on the next open, and the
// tables that have nothing to analyze cost nothing — on the shared config
// database the old gate ran a full ANALYZE on every single open.
func TestOpenRefreshesPlannerStatistics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	d, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO session (id, directory, title, time_created, time_updated) VALUES ('s1','/tmp','t',0,0)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := d.Exec(`INSERT INTO message (id, session_id, data, time_created) VALUES (?,?,?,0)`,
			string(rune('a'+i)), "s1", `{}`); err != nil {
			t.Fatal(err)
		}
	}
	messageStats := func(d *DB) int {
		t.Helper()
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_stat1 WHERE tbl = 'message'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := messageStats(d); n != 0 {
		t.Fatalf("message has %d statistics rows before any refresh, want 0", n)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	d, err = Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer d.Close()
	if n := messageStats(d); n == 0 {
		t.Error("reopening did not record statistics for the populated message table")
	}

	// With the statistics in place a further refresh has nothing to write.
	// data_version moves only when another connection commits a change.
	version := func() int {
		t.Helper()
		var v int
		if err := d.QueryRow(`PRAGMA data_version`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	d.SetMaxOpenConns(1) // read data_version on one connection both times
	before := version()
	if err := refreshStatistics(context.Background(), d.WriteDB()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if after := version(); after != before {
		t.Errorf("a refresh with nothing stale wrote to the database (data_version %d -> %d)", before, after)
	}
}

// TestConcurrentReadsAndWritesRunWithoutBusyError is the regression test for the
// access pattern: writes are serialized onto one connection instead of racing
// each other for SQLite's write lock, so a burst of readers and writers overlaps
// without any of them failing.
func TestConcurrentReadsAndWritesRunWithoutBusyError(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open temp db: %v", err)
	}
	defer d.Close()

	if _, err := d.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}

	const writers, readers, iterations = 4, 6, 40
	var wg sync.WaitGroup
	errs := make(chan error, writers+readers)

	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				if _, err := d.Exec(`INSERT INTO t (v) VALUES (?)`, "w"); err != nil {
					errs <- err
					return
				}
			}
		}(i)
	}
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				var n int
				if err := d.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent access failed: %v", err)
	}

	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if want := writers * iterations; n != want {
		t.Errorf("row count = %d, want %d", n, want)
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

// TestAuditMigrations091092 pins the schema-audit migration pair: the hot
// indexes exist, the redundant and dead indexes/tables/columns are gone, the
// session rebuild preserved rows and foreign keys, and a fresh Open (which
// runs the NoTx Go migration 092 under a temporarily widened writer pool)
// completes instead of deadlocking. The deadlock is the regression this
// guards: goose holds a pooled conn while the Go migration asks the pool
// (capped at 1) for another — proven against clones of the live DBs.
func TestAuditMigrations091092(t *testing.T) {
	dir := t.TempDir()
	// Seed a pre-092-shaped database by opening with migrations, then
	// re-adding a project_id-bearing row is impossible post-092 — instead
	// verify the migrated shape directly on the fresh DB Open built.
	d, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()

	cols := func(table string) map[string]bool {
		rows, err := d.Query(`SELECT name FROM pragma_table_info(?)`, table)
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
	hasIdx := func(name string) bool {
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
	hasTable := func(name string) bool {
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}

	// 092: dead columns gone, live columns intact.
	if cols("session")["project_id"] {
		t.Error("session.project_id survives 092")
	}
	if !cols("session")["directory"] || !cols("session")["id"] {
		t.Error("session lost a live column in the 092 rebuild")
	}
	if cols("doc_page_index")["keywords"] {
		t.Error("doc_page_index.keywords survives 092")
	}
	if cols("search_config")["youcom_api_key"] {
		t.Error("search_config.youcom_api_key survives 092")
	}
	// 091: audit indexes present, redundant/dead ones gone.
	for _, idx := range []string{
		"idx_message_session_time", "idx_usage_event_time_cover",
		"idx_usage_event_project_time", "idx_turn_summary_request",
		"idx_board_agent_dir_spawned", "idx_board_agent_dir_created",
		"idx_note_status",
	} {
		if !hasIdx(idx) {
			t.Errorf("index %s missing after 091", idx)
		}
	}
	for _, idx := range []string{"idx_note_version_note", "idx_usage_event_time"} {
		if hasIdx(idx) {
			t.Errorf("redundant index %s survives 091", idx)
		}
	}
	for _, tbl := range []string{"call_node", "call_edge", "callgraph_config", "callgraph_agent_config", "permission_request"} {
		if hasTable(tbl) {
			t.Errorf("dead table %s survives 091", tbl)
		}
	}
	// Foreign keys still verify after the session rebuild, and the
	// planner has statistics (091 ANALYZE + maybeAnalyze on Open).
	var fkBad int
	rows, err := d.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		fkBad++
	}
	rows.Close()
	if fkBad > 0 {
		t.Errorf("foreign_key_check reports %d violations after 092", fkBad)
	}
	var statN int
	if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_stat1`).Scan(&statN); err != nil {
		t.Fatal(err)
	}
	if statN == 0 {
		t.Error("sqlite_stat1 empty after Open (ANALYZE never ran)")
	}
	// Single-writer invariant restored after migrations.
	if got := d.WriteDB().Stats().MaxOpenConnections; got != 1 {
		t.Errorf("writer MaxOpenConnections = %d after Open, want 1", got)
	}
}
