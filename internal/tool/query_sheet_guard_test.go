package tool

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// sheetSlowQuery never finishes on its own: an unbounded recursive count.
const sheetSlowQuery = "WITH RECURSIVE i(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM i) SELECT sum(x) FROM i"

// Each of these hides a second statement where a quote-aware scan that is not
// SQLite's own would lose sight of it. All of them must be refused before the
// workbook is opened, and none may leave a file behind.
func TestQuerySheetRefusesHiddenStatements(t *testing.T) {
	victim := filepath.Join(t.TempDir(), "victim.db")
	tail := "; PRAGMA query_only=OFF; ATTACH DATABASE '" + victim + "' AS v; CREATE TABLE v.pwned(x); INSERT INTO v.pwned VALUES (42)"
	cases := []struct {
		name string
		sql  string
	}{
		// `--` inside a quoted identifier is part of the name, not a comment.
		{"backtick identifier", "SELECT 1 AS `a--`" + tail},
		{"bracket identifier", "SELECT 1 AS [a--]" + tail},
		{"double-quoted identifier", `SELECT 1 AS "a--"` + tail},
		// SQLite reads $name(…) as one parameter token, whatever is inside.
		{"dollar parameter", "SELECT $a(--)" + tail},
		{"colon parameter", "SELECT :a(--)" + tail},
		{"at parameter", "SELECT @a(--)" + tail},
		// …so the quote inside it does not open a string for SQLite.
		{"quote inside parameter", "SELECT $a(')" + tail + " --'"},
		// A comment between two halves must not glue them into nothing.
		{"block comment splice", "SELECT 1 /* */" + tail},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := sheetFixtureFile(t, "hidden.csv")
			res, err := runQuerySheet(t, sheetToolFor(sheetFixtureProfiles()), file, tc.sql)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if !strings.Contains(res.Output, "sql rejected") {
				t.Errorf("expected a refusal, got:\n%s", res.Output)
			}
			if _, statErr := os.Stat(victim); statErr == nil {
				t.Fatalf("the hidden statements ran: %s was created", victim)
			}
		})
	}
}

// The guard judges the comment-stripped text, and that text is what runs.
func TestQuerySheetRunsTheStrippedText(t *testing.T) {
	file := sheetFixtureFile(t, "stripped.csv")
	cases := []struct {
		name string
		sql  string
		want string // the result's last line
	}{
		{"comment between tokens", "SELECT/* how many */count(*)/**/FROM Sheet1", "rows: 1 · cols: 1"},
		{"trailing line comment", "SELECT name FROM Sheet1 WHERE id = 2 -- just Bob", "rows: 1 · cols: 1"},
		{"comment marks inside a name", `SELECT id AS "a--b", name AS [c/*d*/] FROM Sheet1`, "rows: 3 · cols: 2"},
		{"dollar inside a bare name", "SELECT id AS price$usd FROM Sheet1", "rows: 3 · cols: 1"},
		{"values", "VALUES (1, 2)", "rows: 1 · cols: 2"},
		{"with", "WITH t AS (SELECT id FROM Sheet1) SELECT count(*) FROM t", "rows: 1 · cols: 1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := runQuerySheet(t, sheetToolFor(sheetFixtureProfiles()), file, tc.sql)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if !strings.HasSuffix(res.Output, tc.want) {
				t.Errorf("want a result ending %q, got:\n%s", tc.want, res.Output)
			}
		})
	}
}

func TestQuerySheetRefusesParametersAndNonQueries(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{"question mark", "SELECT ?", "bound parameters"},
		{"numbered", "SELECT ?1", "bound parameters"},
		{"named", "SELECT :id", "bound parameters"},
		{"dollar", "SELECT $id", "bound parameters"},
		{"begin", "BEGIN", "must start with SELECT, WITH, VALUES or EXPLAIN"},
		{"savepoint", "SAVEPOINT s", "must start with SELECT, WITH, VALUES or EXPLAIN"},
		{"analyze", "ANALYZE", "must start with SELECT, WITH, VALUES or EXPLAIN"},
		{"reindex", "REINDEX", "must start with SELECT, WITH, VALUES or EXPLAIN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := sheetFixtureFile(t, "nonquery.csv")
			res, err := runQuerySheet(t, sheetToolFor(sheetFixtureProfiles()), file, tc.sql)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if !strings.Contains(res.Output, "sql rejected") || !strings.Contains(res.Output, tc.want) {
				t.Errorf("expected a refusal mentioning %q, got:\n%s", tc.want, res.Output)
			}
		})
	}
}

func TestScanSQLRegionsFollowsSQLiteQuoting(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		strip string
		count int
	}{
		{"backtick hides dashes", "SELECT `a--`; SELECT 2", "SELECT `a--`; SELECT 2", 2},
		{"bracket hides dashes", "SELECT [a--]; SELECT 2", "SELECT [a--]; SELECT 2", 2},
		{"bracket has no escape", "SELECT [a]]; SELECT 2", "SELECT [a]]; SELECT 2", 2},
		{"semicolon in bracket", "SELECT [a;b]", "SELECT [a;b]", 1},
		{"semicolon in backtick", "SELECT `a;b`", "SELECT `a;b`", 1},
		{"doubled backtick stays inside", "SELECT `a``;b`", "SELECT `a``;b`", 1},
		{"block comment leaves a space", "SELECT/**/1", "SELECT 1", 1},
		{"comment opener inside a string", "SELECT '/*'; SELECT 2", "SELECT '/*'; SELECT 2", 2},
		{"unterminated block comment", "SELECT 1 /* ; SELECT 2", "SELECT 1  ", 1},
	}
	for _, tc := range cases {
		got := stripSQLComments(tc.in)
		if got != tc.strip {
			t.Errorf("%s: stripSQLComments(%q) = %q, want %q", tc.name, tc.in, got, tc.strip)
		}
		if n := countSQLStatements(got); n != tc.count {
			t.Errorf("%s: countSQLStatements(%q) = %d, want %d", tc.name, got, n, tc.count)
		}
	}
	if got := maskSQLLiterals("SELECT [delete] FROM t"); got != "SELECT [xxxxxx] FROM t" {
		t.Errorf("bracket identifier must be masked, got %q", got)
	}
}

// The backstop under the SQL guard: even with the guard out of the way (a
// statement run straight on the workbook's handle), the connection can neither
// write nor reach a second database file.
func TestQuerySheetDatabaseCannotAttachOrVacuumInto(t *testing.T) {
	db, _, err := buildSheetDatabase(context.Background(), sheetFixtureProfiles(), nil, nil, 0)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	defer db.Close()
	dir := t.TempDir()
	attached := filepath.Join(dir, "attached.db")
	dumped := filepath.Join(dir, "dumped.db")

	if _, err := db.Exec("PRAGMA query_only=OFF"); err != nil {
		t.Fatalf("turn query_only off: %v", err)
	}
	if _, err := db.Exec("ATTACH DATABASE '" + attached + "' AS v"); err == nil {
		t.Error("ATTACH must fail on a workbook connection")
	}
	if _, err := db.Exec("VACUUM INTO '" + dumped + "'"); err == nil {
		t.Error("VACUUM INTO must fail on a workbook connection")
	}
	for _, p := range []string{attached, dumped} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s was created", filepath.Base(p))
		}
	}
}

// A query that runs out of time must not leave an empty database behind the
// cached handle: the calls after it see the workbook's rows, whether the
// connection was recovered or the workbook rebuilt.
func TestQuerySheetRecoversAfterTimeout(t *testing.T) {
	file := sheetFixtureFile(t, "timeout.csv")
	qt := sheetToolFor(sheetFixtureProfiles())
	qt.queryTimeout = 50 * time.Millisecond

	if _, err := runQuerySheet(t, qt, file, "SELECT count(*) FROM Sheet1"); err != nil {
		t.Fatalf("first query: %v", err)
	}
	if _, err := runQuerySheet(t, qt, file, sheetSlowQuery); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected a timeout, got %v", err)
	}
	for i := 0; i < 3; i++ {
		res, err := runQuerySheet(t, qt, file, "SELECT count(*) FROM Sheet1")
		if err != nil {
			t.Fatalf("query %d after the timeout: %v", i+1, err)
		}
		if !strings.Contains(res.Output, "\n3\n") {
			t.Errorf("query %d after the timeout lost the rows:\n%s", i+1, res.Output)
		}
	}
}

// A cancelled turn interrupts the connection the same way a timeout does.
func TestQuerySheetRecoversAfterCancel(t *testing.T) {
	file := sheetFixtureFile(t, "cancel.csv")
	qt := sheetToolFor(sheetFixtureProfiles())
	if _, err := runQuerySheet(t, qt, file, "SELECT count(*) FROM Sheet1"); err != nil {
		t.Fatalf("first query: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := qt.Execute(ctx, sheetQueryArgs(t, file, sheetSlowQuery), Context{SessionDir: t.TempDir()}); err == nil {
		t.Fatal("expected the cancelled query to fail")
	}
	res, err := runQuerySheet(t, qt, file, "SELECT count(*) FROM Sheet1")
	if err != nil {
		t.Fatalf("query after the cancel: %v", err)
	}
	if !strings.Contains(res.Output, "\n3\n") {
		t.Errorf("query after the cancel lost the rows:\n%s", res.Output)
	}
}

// Calls queued behind a query that times out were already holding the entry
// it takes down. They must reload the workbook, not query what is left of it.
func TestQuerySheetWaitersSurviveATimeout(t *testing.T) {
	file := sheetFixtureFile(t, "waiters.csv")
	qt := sheetToolFor(sheetFixtureProfiles())
	qt.queryTimeout = 150 * time.Millisecond
	if _, err := runQuerySheet(t, qt, file, "SELECT count(*) FROM Sheet1"); err != nil {
		t.Fatalf("first query: %v", err)
	}

	const waiters = 4
	var wg sync.WaitGroup
	errs := make([]error, waiters)
	outs := make([]string, waiters)
	slowDone := make(chan error, 1)
	go func() {
		_, err := runQuerySheet(t, qt, file, sheetSlowQuery)
		slowDone <- err
	}()
	time.Sleep(30 * time.Millisecond) // let the slow query take the workbook
	for i := 0; i < waiters; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := runQuerySheet(t, qt, file, "SELECT count(*) FROM Sheet1")
			errs[i], outs[i] = err, res.Output
		}(i)
	}
	wg.Wait()
	if err := <-slowDone; err == nil {
		t.Fatal("expected the slow query to time out")
	}
	for i := range errs {
		if errs[i] != nil {
			t.Errorf("waiter %d: %v", i, errs[i])
		} else if !strings.Contains(outs[i], "\n3\n") {
			t.Errorf("waiter %d lost the rows:\n%s", i, outs[i])
		}
	}
}

// sheetSlowAfterFirstRow returns its first row at once and then spends seconds
// finding the second: the shape of a join whose matches are far apart. The
// counter is bounded, so a run that is never interrupted still ends.
const sheetSlowAfterFirstRow = `SELECT 0 UNION ALL
SELECT count(*) FROM (
  WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM c WHERE n < 40000000)
  SELECT n FROM c)`

// The time limit covers the whole query. The driver only watches a query's
// context until its first row arrives, so a query that is slow between later
// rows used to run for as long as it liked, holding the workbook's only
// connection and every call queued behind it.
func TestQuerySheetTimeoutCoversLaterRows(t *testing.T) {
	file := sheetFixtureFile(t, "laterrows.csv")
	qt := sheetToolFor(sheetFixtureProfiles())
	qt.queryTimeout = 200 * time.Millisecond

	start := time.Now()
	_, err := runQuerySheet(t, qt, file, sheetSlowAfterFirstRow)
	took := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected a timeout, got %v after %v", err, took)
	}
	if took > 2*time.Second {
		t.Fatalf("the query ran for %v past a %v limit", took, qt.queryTimeout)
	}

	// The workbook is still there, and still locked down.
	res, err := runQuerySheet(t, qt, file, "SELECT count(*) FROM Sheet1")
	if err != nil {
		t.Fatalf("query after the timeout: %v", err)
	}
	if !strings.Contains(res.Output, "\n3\n") {
		t.Errorf("query after the timeout lost the rows:\n%s", res.Output)
	}
}

// A cancelled turn stops a query between its later rows too.
func TestQuerySheetCancelCoversLaterRows(t *testing.T) {
	file := sheetFixtureFile(t, "latercancel.csv")
	qt := sheetToolFor(sheetFixtureProfiles())
	qt.queryTimeout = time.Minute

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	_, err := qt.Execute(ctx, sheetQueryArgs(t, file, sheetSlowAfterFirstRow), Context{SessionDir: t.TempDir()})
	if took := time.Since(start); err == nil || took > 2*time.Second {
		t.Fatalf("the cancelled query returned %v after %v", err, took)
	}
	res, err := runQuerySheet(t, qt, file, "SELECT count(*) FROM Sheet1")
	if err != nil {
		t.Fatalf("query after the cancel: %v", err)
	}
	if !strings.Contains(res.Output, "\n3\n") {
		t.Errorf("query after the cancel lost the rows:\n%s", res.Output)
	}
}

// A query that runs out of time no longer costs the workbook: the interrupt
// is cleared from the connection before it goes back to the pool, so the next
// call finds the tables it loaded, not a rebuild.
func TestQuerySheetKeepsTheWorkbookThroughATimeout(t *testing.T) {
	file := sheetFixtureFile(t, "kept.csv")
	rows := sheetFixtureRows()
	var loads atomic.Int32
	qt := &QuerySheetTool{profileLoader: func(string) ([]SheetProfile, SheetRowSource, error) {
		loads.Add(1)
		return sheetFixtureProfiles(), sheetRowSourceFromMaterialized(rows), nil
	}}
	qt.queryTimeout = 100 * time.Millisecond

	for _, slow := range []string{sheetSlowQuery, sheetSlowAfterFirstRow} {
		if _, err := runQuerySheet(t, qt, file, slow); err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("expected a timeout, got %v", err)
		}
		res, err := runQuerySheet(t, qt, file, "SELECT count(*) FROM Sheet1")
		if err != nil {
			t.Fatalf("query after the timeout: %v", err)
		}
		if !strings.Contains(res.Output, "\n3\n") {
			t.Errorf("query after the timeout lost the rows:\n%s", res.Output)
		}
	}
	if n := loads.Load(); n != 1 {
		t.Errorf("the workbook was loaded %d times, want once", n)
	}

	// The connection that survived is still the locked-down one.
	info, err := os.Stat(file)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	entry, _, err := qt.loadSheetEntry(context.Background(), file, file, info)
	if err != nil {
		t.Fatalf("load entry: %v", err)
	}
	if _, err := entry.db.Exec(`CREATE TABLE smuggled(x)`); err == nil {
		t.Error("the workbook accepted a write after a timeout")
	}
	if _, err := entry.db.Exec(`ATTACH DATABASE ':memory:' AS other`); err == nil {
		t.Error("the workbook attached a database after a timeout")
	}
}

// The interrupt reads two private fields of the driver's connection. A driver
// release that renames them must fail here, by name, not as a slow test.
func TestSheetInterrupterFitsTheDriver(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatalf("conn: %v", err)
	}
	defer conn.Close()
	interrupt, err := sheetInterrupter(conn)
	if err != nil {
		t.Fatalf("the driver's connection cannot be interrupted: %v", err)
	}
	// With nothing running, an interrupt is dropped when the next statement
	// starts: the connection must still answer.
	interrupt()
	var one int
	if err := conn.QueryRowContext(context.Background(), `SELECT 1`).Scan(&one); err != nil || one != 1 {
		t.Fatalf("query after an idle interrupt: %d, %v", one, err)
	}
}
