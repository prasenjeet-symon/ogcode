package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// openConcurrently opens one database file from n goroutines at once — each
// Open has connections of its own, exactly as n processes would — and returns
// the failures.
func openConcurrently(t *testing.T, path string, n int) []error {
	t.Helper()
	var wg sync.WaitGroup
	errs := make([]error, n)
	dbs := make([]*DB, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			dbs[i], errs[i] = Open(path)
		}(i)
	}
	close(start)
	wg.Wait()
	var failed []error
	for i := range dbs {
		if errs[i] != nil {
			failed = append(failed, errs[i])
		}
		if dbs[i] != nil {
			dbs[i].Close()
		}
	}
	return failed
}

// assertMigratedOnce fails when any migration version was recorded twice: the
// mark of two openers having both applied it.
func assertMigratedOnce(t *testing.T, path string) {
	t.Helper()
	d, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	rows, err := d.Query(`SELECT version_id, COUNT(*) FROM goose_db_version GROUP BY version_id HAVING COUNT(*) > 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var version, n int
		if err := rows.Scan(&version, &n); err != nil {
			t.Fatal(err)
		}
		t.Errorf("migration %d was recorded %d times", version, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// Several starters on a database that does not exist yet: the first start
// after install, with a server and a CLI run launched together.
func TestOpenConcurrentlyOnAFreshDatabase(t *testing.T) {
	for round := 0; round < 3; round++ {
		path := filepath.Join(t.TempDir(), "config.db")
		for _, err := range openConcurrently(t, path, 4) {
			t.Errorf("round %d: %v", round, err)
		}
		assertMigratedOnce(t, path)
	}
}

// Several starters on a database that is a few migrations behind the binary:
// every process that opens the shared config database right after an upgrade.
// Without the migration lock each of them lists the same migrations as
// pending, and all but one fail applying them a second time.
func TestOpenConcurrentlyWithMigrationsPending(t *testing.T) {
	for round := 0; round < 10; round++ {
		path := filepath.Join(t.TempDir(), "config.db")
		seedBehind(t, path, 2)
		for _, err := range openConcurrently(t, path, 4) {
			t.Errorf("round %d: %v", round, err)
		}
		assertMigratedOnce(t, path)
	}
}

// seedBehind migrates a new database up to `behind` versions short of the
// newest migration.
func seedBehind(t *testing.T, path string, behind int) {
	t.Helper()
	w, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.SetMaxOpenConns(2) // the NoTx migration needs a connection beside goose's own
	p, err := newMigrationProvider(w)
	if err != nil {
		t.Fatal(err)
	}
	sources := p.ListSources()
	if len(sources) <= behind {
		t.Fatalf("only %d migrations, cannot stop %d short", len(sources), behind)
	}
	target := sources[len(sources)-1-behind].Version
	if _, err := p.UpTo(context.Background(), target); err != nil {
		t.Fatalf("migrate to %d: %v", target, err)
	}
}

func TestMigrateLockPath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/data/config.db", "/data/config.db.migrate.lock"},
		{"file:/data/odd%3Fname.db", "/data/odd?name.db.migrate.lock"},
		{"file:/data/config.db?_pragma=x", "/data/config.db.migrate.lock"},
		{":memory:", ""},
		{"file::memory:?cache=shared", ""},
		{"file:shared?mode=memory", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := migrateLockPath(c.in); got != c.want {
			t.Errorf("migrateLockPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A second holder waits for the first instead of failing or barging in.
func TestLockMigrationsSerializes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	unlock, err := lockMigrations(path)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	var mu sync.Mutex
	note := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
	done := make(chan struct{})
	go func() {
		defer close(done)
		unlock2, err := lockMigrations(path)
		if err != nil {
			t.Errorf("second lock: %v", err)
			return
		}
		note("second acquired")
		unlock2()
	}()
	// The second holder polls from 10 ms up; let it try a few times while
	// checking that the lock really is held throughout.
	for i := 0; i < 5; i++ {
		openAndCloseLockProbe(t, path)
		time.Sleep(15 * time.Millisecond)
	}
	note("first releasing")
	unlock()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(order, ", "); got != "first releasing, second acquired" {
		t.Errorf("order = %q", got)
	}
}

// openAndCloseLockProbe asserts the lock is held right now.
func openAndCloseLockProbe(t *testing.T, path string) {
	t.Helper()
	f, err := os.OpenFile(migrateLockPath(path), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	held, err := tryLockFile(f)
	if err != nil {
		t.Fatal(err)
	}
	if !held {
		_ = unlockFile(f)
		t.Fatal("the migration lock was not held while its holder was still working")
	}
}
