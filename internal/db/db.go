package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"

	"github.com/pressly/goose/v3"
)

//go:embed *.sql
var embedMigrations embed.FS

// Connection tuning. SQLite allows many readers alongside exactly one writer,
// so the database is opened twice: a small pool of read connections and a
// single write connection. Pinning every mutation to one connection means the
// process never contends with itself for the write lock — the streaming part
// flush, the file-change log and the board queue in Go instead of waking
// SQLite's busy handler — while a burst of reads (transcript page, session
// list, an index scan) still runs in parallel.
const (
	// idleReaders is how many read connections are kept open between bursts.
	// Open reads are deliberately NOT capped: several store reads hold a cursor
	// open while issuing a second query, and a hard cap turns that pattern into
	// a pool-self-starvation hang instead of one extra connection. Connections
	// above the idle mark are closed when they are returned.
	idleReaders = 8

	// busyTimeoutMS is how long SQLite itself waits for the write lock before
	// reporting SQLITE_BUSY. It only matters against another process (a second
	// server or a CLI run on a shared config DB); in-process writers are
	// already serialized by the single write connection.
	busyTimeoutMS = 10_000

	// autoCheckpointPages is the WAL size, in pages, at which a connection
	// checkpoints and restarts the log. The default of 1000 pages (~4 MB)
	// makes a long streaming turn stop to checkpoint over and over; 4000 pages
	// (~16 MB) trades a larger WAL for far fewer pauses.
	autoCheckpointPages = 4000

	// cacheSizeKB is the per-connection page cache, in KiB. Readers are not
	// capped, so a burst can briefly hold more than the idle pool; 4 MB each
	// is enough for the transcript reads without multiplying into GBs.
	cacheSizeKB = 4 * 1024

	// walSizeLimitBytes is what the WAL file is cut back to when the log
	// restarts after a checkpoint. SQLite reuses the file rather than
	// shrinking it, so without a limit one burst — a reader holding a snapshot
	// through a long turn, an index build — leaves it at its high-water mark
	// until a clean shutdown. Twice the auto-checkpoint size (4 KiB pages)
	// keeps the steady state untouched and only trims the spikes.
	walSizeLimitBytes = 2 * autoCheckpointPages * 4096

	// checkpointInterval is how often an idle process trims the WAL. The
	// auto-checkpoint cannot reset the log while a reader is holding an old
	// snapshot, so a periodic passive checkpoint keeps it from sitting at the
	// auto-checkpoint size for the lifetime of a busy session.
	checkpointInterval = 5 * time.Minute

	// optimizeInterval is how often a long-lived process lets SQLite refresh
	// its planner statistics (see refreshStatistics). Open does it once; a
	// server that stays up for weeks needs it again as its tables grow.
	optimizeInterval = time.Hour

	// Busy retry: even with one writer, a statement can lose the lock to
	// another process. SQLITE_BUSY means the statement never ran, so retrying
	// it as a whole is safe.
	maxBusyAttempts = 4
	busyBaseDelay   = 50 * time.Millisecond
	busyMaxDelay    = 1 * time.Second
)

// DB is one SQLite database behind two handles: the embedded *sql.DB is the
// read pool (anything reached through the embedded field, and Query/
// QueryRow calls that do not mutate), and every mutation — Exec, Begin,
// BeginTx, and a statement that writes through a query method — goes to a
// single write connection.
type DB struct {
	*sql.DB

	write *sql.DB

	closeOnce sync.Once
	closeErr  error
	stop      chan struct{}
	done      chan struct{}
}

// gooseLog adapts goose's Logger interface to slog, so migration output lands
// in the same log file everything else uses instead of being discarded. The
// interface requires both Printf and Fatalf; Fatalf is written at Error level
// and does NOT exit — a failed migration already returns an error from
// Provider.Up, which Open reports, and the server must not die inside Open.
type gooseLog struct{}

func (gooseLog) Printf(format string, v ...any) {
	slog.Info(fmt.Sprintf(format, v...))
}

func (gooseLog) Fatalf(format string, v ...any) {
	slog.Error(fmt.Sprintf(format, v...))
}

// dsnPath returns path unchanged unless it contains a '?' or '#', which a
// bare DSN would read as the parameter separator and a fragment. Those names
// go through a file: URI with the path percent-escaped, so SQLite opens the
// file the caller named instead of a truncated one. A path already written
// as a file: URI is passed through untouched.
func dsnPath(path string) string {
	if strings.HasPrefix(path, "file:") || !strings.ContainsAny(path, "?#") {
		return path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

// dsn builds the connection string. Every connection has to carry the pragmas
// itself: SQLite applies them per connection, and the pool opens connections
// lazily. The write handle additionally takes the write lock when a
// transaction begins (BEGIN IMMEDIATE) instead of on its first write, so a
// transaction that discovers it cannot write fails at BEGIN rather than
// halfway through, where SQLITE_BUSY would silently abandon its earlier work.
func dsn(path string, writer bool) string {
	var b strings.Builder
	b.WriteString(dsnPath(path))
	b.WriteString("?_pragma=journal_mode(WAL)")
	b.WriteString("&_pragma=busy_timeout(" + strconv.Itoa(busyTimeoutMS) + ")")
	// NORMAL is durable against application crashes and safe in WAL mode: the
	// WAL is fsynced at checkpoint, not on every commit. FULL made each of the
	// thousands of small writes in a turn its own disk sync.
	b.WriteString("&_pragma=synchronous(NORMAL)")
	b.WriteString("&_pragma=foreign_keys(1)")
	b.WriteString("&_pragma=temp_store(MEMORY)")
	b.WriteString("&_pragma=cache_size(-" + strconv.Itoa(cacheSizeKB) + ")")
	b.WriteString("&_pragma=wal_autocheckpoint(" + strconv.Itoa(autoCheckpointPages) + ")")
	if writer {
		// Only the writer checkpoints, so only it can trim the log.
		b.WriteString("&_pragma=journal_size_limit(" + strconv.Itoa(walSizeLimitBytes) + ")")
		b.WriteString("&_txlock=immediate")
	} else {
		// A read connection that is handed a write refuses it. Routing is by
		// statement text (mutates); this is what makes a statement the router
		// misjudged fail loudly instead of writing outside the one write
		// connection, without its lock ordering or its busy retry.
		b.WriteString("&_pragma=query_only(1)")
	}
	return b.String()
}

// newMigrationProvider builds the goose provider over the embedded migration
// set. The dialect is the provider's own: nothing here touches goose's
// package-level state, so concurrent Opens do not share any.
func newMigrationProvider(write *sql.DB) (*goose.Provider, error) {
	// WithVerbose(true) matters: the provider gates every log call behind
	// verbose even when a custom logger is attached, so without it no
	// migration output ever reaches the adapter.
	return goose.NewProvider(goose.DialectSQLite3, write, embedMigrations,
		goose.WithLogger(gooseLog{}), goose.WithVerbose(true),
		// 092 drops dead columns; its session rebuild must toggle
		// PRAGMA foreign_keys, which SQLite ignores inside a transaction,
		// so it is registered NoTx (drop_dead_columns.go). No .sql file
		// carries version 92 — goose refuses a Go+SQL pair at one version.
		goose.WithGoMigrations(goose.NewGoMigration(92,
			&goose.GoFunc{RunDB: migrate092Up, Mode: goose.TransactionDisabled},
			&goose.GoFunc{RunDB: migrate092Down, Mode: goose.TransactionDisabled})))
}

func Open(path string) (*DB, error) {
	write, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Exactly one connection, kept for the life of the process: this is the
	// serialization point, so it must not be closed and reopened between
	// writes, and a second connection could only ever wait on the first.
	write.SetMaxOpenConns(1)
	write.SetMaxIdleConns(1)
	write.SetConnMaxLifetime(0)

	gooseProvider, err := newMigrationProvider(write)
	if err != nil {
		write.Close()
		return nil, fmt.Errorf("create goose provider: %w", err)
	}

	// Goose holds one pooled connection (its session locker) while a NoTx
	// Go migration (092) asks the same *sql.DB for a connection of its
	// own. With the writer capped at 1 that deadlocks — goose's own
	// prepareMigration warns about exactly this — so allow a second
	// connection for the duration of Up() only, then restore the
	// single-connection writer before any application query runs.
	//
	// The migration lock makes list-pending-then-apply one critical section
	// across every process that opens this file (see lockMigrations).
	unlockMigrations, err := lockMigrations(path)
	if err != nil {
		write.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}
	write.SetMaxOpenConns(2)
	results, err := gooseProvider.Up(context.Background())
	write.SetMaxOpenConns(1)
	unlockMigrations()
	if err != nil {
		write.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}
	slog.Info("migrations applied", "count", len(results))

	// Statistics are an optimisation, not state: a failure warns.
	if err := refreshStatistics(context.Background(), write); err != nil {
		slog.Warn("refresh planner statistics", "err", err)
	}

	read, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		write.Close()
		return nil, fmt.Errorf("open sqlite readers: %w", err)
	}
	read.SetMaxIdleConns(idleReaders)

	d := &DB{DB: read, write: write, stop: make(chan struct{}), done: make(chan struct{})}
	go d.checkpointLoop()

	slog.Info("database opened", "path", path)
	return d, nil
}

// Exec runs a write statement on the single write connection, retrying
// SQLITE_BUSY with a jittered backoff. A busy statement never ran, so the
// retry cannot apply anything twice.
func (d *DB) Exec(query string, args ...any) (sql.Result, error) {
	return d.ExecContext(context.Background(), query, args...)
}

func (d *DB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	var res sql.Result
	err := d.retry(ctx, func() error {
		r, err := d.write.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		res = r
		return nil
	})
	return res, err
}

// Begin starts a write transaction. The write handle's _txlock=immediate takes
// the write lock up front, so two concurrent transactions cannot both begin and
// then have one fail on its first write.
func (d *DB) Begin() (*sql.Tx, error) {
	return d.BeginTx(context.Background(), nil)
}

func (d *DB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	var tx *sql.Tx
	err := d.retry(ctx, func() error {
		t, err := d.write.BeginTx(ctx, opts)
		if err != nil {
			return err
		}
		tx = t
		return nil
	})
	return tx, err
}

// WriteDB exposes the single write connection. Normal code should use Exec or
// Begin; this exists for tests that assert the handle's shape and for a caller
// that already needs a *sql.DB.
func (d *DB) WriteDB() *sql.DB { return d.write }

// Query is the context-free form of QueryContext.
func (d *DB) Query(query string, args ...any) (*sql.Rows, error) {
	return d.QueryContext(context.Background(), query, args...)
}

// QueryContext is the read path, except for a statement that mutates through a
// RETURNING clause (the timer claim). Those must not run on a read connection
// or they contend with the writer for the lock; route them to the writer.
func (d *DB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if mutates(query) {
		var rows *sql.Rows
		err := d.retry(ctx, func() error {
			r, err := d.write.QueryContext(ctx, query, args...)
			if err != nil {
				return err
			}
			rows = r
			return nil
		})
		return rows, err
	}
	return d.DB.QueryContext(ctx, query, args...)
}

// QueryRow is the context-free form of QueryRowContext.
func (d *DB) QueryRow(query string, args ...any) *sql.Row {
	return d.QueryRowContext(context.Background(), query, args...)
}

// QueryRowContext is the single-row form of QueryContext: a mutating
// statement goes to the writer, everything else to the read pool. QueryRow
// executes lazily on Scan, so a busy failure cannot surface here for the
// retry to catch — routing to the writer is what matters, and a busy Scan
// is the caller's to retry as a whole.
func (d *DB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if mutates(query) {
		var row *sql.Row
		_ = d.retry(ctx, func() error {
			row = d.write.QueryRowContext(ctx, query, args...)
			return nil
		})
		return row
	}
	return d.DB.QueryRowContext(ctx, query, args...)
}

// mutates reports whether a statement reached through a query method writes.
// Only the INSERT/UPDATE/DELETE ... RETURNING shape is relevant today; plain
// SELECT and PRAGMA reads stay on the pool. Leading line and block comments
// and parentheses are stripped first, and a statement starting with WITH is
// scanned for the INSERT/UPDATE/DELETE that follows the CTE, so a write
// cannot hide behind a comment or a CTE prefix and land on a read connection.
func mutates(query string) bool {
	s := query
	for {
		s = strings.TrimLeft(s, " \t\r\n\f\v(")
		if strings.HasPrefix(s, "--") {
			nl := strings.IndexByte(s, '\n')
			if nl < 0 {
				return false
			}
			s = s[nl+1:]
			continue
		}
		if strings.HasPrefix(s, "/*") {
			end := strings.Index(s[2:], "*/")
			if end < 0 {
				return false
			}
			s = s[2+end+2:]
			continue
		}
		break
	}
	// The first word decides, unless it is WITH: then the verb after the CTE
	// decides. Matching whole words keeps INSERTED, or a CTE named
	// insert_log, from reading as a write.
	i := 0
	for i < len(s) && isWordByte(s[i]) {
		i++
	}
	word := s[:i]
	for _, verb := range []string{"INSERT", "UPDATE", "DELETE", "REPLACE"} {
		if strings.EqualFold(word, verb) {
			return true
		}
	}
	if !strings.EqualFold(word, "WITH") {
		return false
	}
	for i < len(s) {
		for i < len(s) && !isWordByte(s[i]) {
			i++
		}
		start := i
		for i < len(s) && isWordByte(s[i]) {
			i++
		}
		for _, verb := range []string{"INSERT", "UPDATE", "DELETE"} {
			if strings.EqualFold(s[start:i], verb) {
				return true
			}
		}
	}
	return false
}

// isWordByte reports whether c can appear inside a SQL keyword: a letter, a
// digit, or underscore. A keyword match must end at a non-word byte, so
// INSERTED does not read as INSERT.
func isWordByte(c byte) bool {
	return c == '_' || '0' <= c && c <= '9' || 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z'
}

// retry runs fn, retrying a SQLITE_BUSY or SQLITE_LOCKED failure with a
// jittered exponential backoff bounded by maxBusyAttempts.
func (d *DB) retry(ctx context.Context, fn func() error) error {
	delay := busyBaseDelay
	var err error
	for attempt := 0; ; attempt++ {
		if err = fn(); err == nil || !isBusy(err) || attempt >= maxBusyAttempts {
			return err
		}
		wait := delay + time.Duration(rand.Int63n(int64(delay/2+1)))
		slog.Warn("sqlite busy, retrying", "attempt", attempt+1, "wait", wait, "err", err)
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (sqlite still busy: %v)", ctx.Err(), err)
		case <-time.After(wait):
		}
		if delay *= 2; delay > busyMaxDelay {
			delay = busyMaxDelay
		}
	}
}

// isBusy reports whether err is SQLite's "someone else holds the lock" family.
func isBusy(err error) bool {
	var serr *sqlite.Error
	if errors.As(err, &serr) {
		switch serr.Code() & 0xff {
		case 5, 6: // SQLITE_BUSY, SQLITE_LOCKED
			return true
		}
		return false
	}
	// The driver wraps some errors before they reach here; fall back to text.
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "database table is locked")
}

// optimizeStatement is PRAGMA optimize with three of its switches set:
//
//	0x00002  run ANALYZE on the tables that need it
//	0x00010  sample at most SQLite's optimize limit of rows per index, so one
//	         ANALYZE costs milliseconds whatever the table's size
//	0x10000  consider every table, not only those this connection has
//	         planned a read against — the write connection plans few
const optimizeStatement = `PRAGMA optimize=0x10012`

// refreshStatistics lets SQLite decide which tables need new planner
// statistics: a table with an index that has none, or one whose row count has
// moved tenfold since they were taken. Deciding costs one row-count estimate
// per table, so it is safe on every open and every hour after.
//
// It replaces a hand-rolled gate that compared the message table's row count
// with its recorded statistic. On the shared config database message is
// always empty, an empty table gets no statistics row, and so every process
// start ran a full ANALYZE over the whole usage ledger while holding the
// write lock every other process needs. On the project database the same
// gate only fired when message doubled, however much any other table grew.
func refreshStatistics(ctx context.Context, write *sql.DB) error {
	_, err := write.ExecContext(ctx, optimizeStatement)
	return err
}

// checkpointLoop trims the WAL every checkpointInterval. Without it a reader
// holding an old snapshot can keep the auto-checkpoint from ever resetting the
// log, leaving the file parked at autoCheckpointPages until the process exits.
// It also refreshes the planner statistics every optimizeInterval.
func (d *DB) checkpointLoop() {
	t := time.NewTicker(checkpointInterval)
	defer t.Stop()
	optimize := time.NewTicker(optimizeInterval)
	defer optimize.Stop()
	defer close(d.done)
	for {
		select {
		case <-d.stop:
			return
		case <-t.C:
			if _, err := d.Exec(`PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
				slog.Debug("wal checkpoint", "err", err)
			}
		case <-optimize.C:
			if _, err := d.Exec(optimizeStatement); err != nil {
				slog.Debug("refresh planner statistics", "err", err)
			}
		}
	}
}

// Close stops the checkpoint loop, truncates the WAL so the next process does
// not open a database with a log to replay, and closes both handles.
func (d *DB) Close() error {
	d.closeOnce.Do(func() {
		close(d.stop)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		// Drain the checkpoint loop before truncating on the same single
		// write connection, so the two checkpoints cannot race; the timeout
		// bounds the wait so a stuck loop cannot hang Close forever.
		select {
		case <-d.done:
		case <-ctx.Done():
			slog.Warn("timed out waiting for checkpoint loop to stop", "err", ctx.Err())
		}
		if _, err := d.write.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			slog.Warn("wal checkpoint on close", "err", err)
			if d.closeErr == nil {
				d.closeErr = err
			}
		}
		cancel()

		if err := d.write.Close(); err != nil {
			d.closeErr = err
		}
		if err := d.DB.Close(); err != nil && d.closeErr == nil {
			d.closeErr = err
		}
	})
	return d.closeErr
}
