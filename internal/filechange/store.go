package filechange

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// Store is one project directory's mutation history and read bookmarks. Every
// query carries the directory, so a server in one project never reads another
// project's changes.
type Store struct {
	database *db.DB
	dir      string
}

// Open returns the store for dir. The schema comes from migration 066, which
// runs when the project database opens.
func Open(database *db.DB, dir string) *Store {
	return &Store{database: database, dir: dir}
}

// Dir is the project directory this store covers.
func (s *Store) Dir() string { return s.dir }

// Append writes one permanent history row. The revision is the caller's: the
// in-memory gate has already assigned it, and the table records what the gate
// acted on rather than inventing a second sequence.
func (s *Store) Append(ctx context.Context, c Change) error {
	c = c.capped()
	if c.At.IsZero() {
		c.At = time.Now()
	}
	omitted := 0
	if c.DiffOmitted {
		omitted = 1
	}
	_, err := s.database.ExecContext(ctx,
		`INSERT INTO file_change (directory, path, rev, session_id, agent, tool, note, diff, diff_omitted, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.dir, c.Path, c.Rev, string(c.Session), c.Agent, c.Tool, c.Note, c.Diff, omitted, c.At.Unix())
	if err != nil {
		return fmt.Errorf("record file change: %w", err)
	}
	return nil
}

// Query selects history rows. Path is a FileKey, empty for every file; Before
// pages backwards from a row id.
type Query struct {
	Path   string
	Before int64
	Limit  int
}

// SessionChangeStats is one file's row count and last-landed time for a
// session, over the file_change history. Bash rows carry no session_id, so
// a file a session only touched through bash reports zero rows — the stats
// the Changes panel shows are a count of recorded history, not a gate.
type SessionChangeStats struct {
	Changes int
	LastAt  time.Time
}

// SessionFileStats returns, per path, how many history rows sessionID left
// and when the newest one landed. Paths are FileKeys, like List.
func (s *Store) SessionFileStats(ctx context.Context, sessionID session.SessionID) (map[string]SessionChangeStats, error) {
	rows, err := s.database.QueryContext(ctx,
		`SELECT path, COUNT(*), MAX(created_at) FROM file_change
		 WHERE directory = ? AND session_id = ? GROUP BY path`,
		s.dir, string(sessionID))
	if err != nil {
		return nil, fmt.Errorf("read session file stats: %w", err)
	}
	defer rows.Close()

	out := map[string]SessionChangeStats{}
	for rows.Next() {
		var (
			path string
			n    int
			last int64
		)
		if err := rows.Scan(&path, &n, &last); err != nil {
			return nil, fmt.Errorf("scan session file stats: %w", err)
		}
		out[path] = SessionChangeStats{Changes: n, LastAt: time.Unix(last, 0)}
	}
	return out, rows.Err()
}

// List returns matching changes newest first. It is the review surface: the
// route serves it, and the agent's own catch-up comes from the ring instead.
func (s *Store) List(ctx context.Context, q Query) ([]Change, error) {
	limit := q.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := []string{"directory = ?"}
	args := []any{s.dir}
	if q.Path != "" {
		where = append(where, "path = ?")
		args = append(args, q.Path)
	}
	if q.Before > 0 {
		where = append(where, "id < ?")
		args = append(args, q.Before)
	}
	args = append(args, limit)

	rows, err := s.database.QueryContext(ctx,
		`SELECT id, path, rev, session_id, agent, tool, note, diff, diff_omitted, created_at
		 FROM file_change WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("read file changes: %w", err)
	}
	defer rows.Close()

	changes := []Change{}
	for rows.Next() {
		c, err := scanChange(rows, s.dir)
		if err != nil {
			return nil, err
		}
		changes = append(changes, c)
	}
	return changes, rows.Err()
}

// After returns the changes recorded above rev for one file, oldest first. It
// is the gate's fallback when its in-memory ring cannot cover the window it has
// to explain — after a restart, or more than RingPerFile changes ago.
func (s *Store) After(ctx context.Context, path string, rev int64, limit int) ([]Change, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	rows, err := s.database.QueryContext(ctx,
		`SELECT id, path, rev, session_id, agent, tool, note, diff, diff_omitted, created_at
		 FROM file_change WHERE directory = ? AND path = ? AND rev > ? ORDER BY rev ASC LIMIT ?`,
		s.dir, path, rev, limit)
	if err != nil {
		return nil, fmt.Errorf("read file changes after rev: %w", err)
	}
	defer rows.Close()

	changes := []Change{}
	for rows.Next() {
		c, err := scanChange(rows, s.dir)
		if err != nil {
			return nil, err
		}
		changes = append(changes, c)
	}
	return changes, rows.Err()
}

// scanChange reads one row of the shared file_change column list.
func scanChange(rows *sql.Rows, dir string) (Change, error) {
	var (
		c       Change
		sess    string
		omitted int
		created int64
	)
	if err := rows.Scan(&c.ID, &c.Path, &c.Rev, &sess, &c.Agent, &c.Tool,
		&c.Note, &c.Diff, &omitted, &created); err != nil {
		return Change{}, fmt.Errorf("scan file change: %w", err)
	}
	c.Directory = dir
	c.Session = session.SessionID(sess)
	c.DiffOmitted = omitted != 0
	c.At = time.Unix(created, 0)
	return c, nil
}

// SaveBookmark records the revision one session last read a file at. It is an
// idempotent upsert and does nothing when the row already carries that rev, so
// a repeat is free even if it slips past the caller's write-through check.
func (s *Store) SaveBookmark(ctx context.Context, b Bookmark) error {
	at := b.At
	if at.IsZero() {
		at = time.Now()
	}
	_, err := s.database.ExecContext(ctx,
		`INSERT INTO file_bookmark (directory, path, session_id, rev, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(directory, path, session_id)
		 DO UPDATE SET rev = excluded.rev, updated_at = excluded.updated_at
		 WHERE file_bookmark.rev <> excluded.rev`,
		s.dir, b.Path, string(b.Session), b.Rev, at.Unix())
	if err != nil {
		return fmt.Errorf("save read bookmark: %w", err)
	}
	return nil
}

// Bookmarks returns every stored bookmark as file → session → revision, which
// is the shape Log restores into.
func (s *Store) Bookmarks(ctx context.Context) (map[string]map[session.SessionID]int64, error) {
	rows, err := s.database.QueryContext(ctx,
		`SELECT path, session_id, rev FROM file_bookmark WHERE directory = ?`, s.dir)
	if err != nil {
		return nil, fmt.Errorf("read bookmarks: %w", err)
	}
	defer rows.Close()

	out := map[string]map[session.SessionID]int64{}
	for rows.Next() {
		var (
			path, sessionID string
			rev             int64
		)
		if err := rows.Scan(&path, &sessionID, &rev); err != nil {
			return nil, fmt.Errorf("scan bookmark: %w", err)
		}
		if out[path] == nil {
			out[path] = map[session.SessionID]int64{}
		}
		out[path][session.SessionID(sessionID)] = rev
	}
	return out, rows.Err()
}

// Revisions returns the highest revision recorded per file, which is what the
// gate re-seeds from so rev keeps counting up across restarts instead of
// repeating numbers in a table meant to be read later.
func (s *Store) Revisions(ctx context.Context) (map[string]int64, error) {
	rows, err := s.database.QueryContext(ctx,
		`SELECT path, MAX(rev) FROM file_change WHERE directory = ? GROUP BY path`, s.dir)
	if err != nil {
		return nil, fmt.Errorf("read revisions: %w", err)
	}
	defer rows.Close()

	out := map[string]int64{}
	for rows.Next() {
		var (
			path string
			rev  int64
		)
		if err := rows.Scan(&path, &rev); err != nil {
			return nil, fmt.Errorf("scan revision: %w", err)
		}
		out[path] = rev
	}
	return out, rows.Err()
}

// PruneBookmarks drops bookmarks whose session no longer exists. A change row
// is history and is never pruned; a bookmark can only protect a session that
// is still there, so keeping the rest would grow the table with the whole
// project's past rather than with its live work.
func (s *Store) PruneBookmarks(ctx context.Context) (int64, error) {
	res, err := s.database.ExecContext(ctx,
		`DELETE FROM file_bookmark
		 WHERE directory = ? AND session_id NOT IN (SELECT id FROM session)`, s.dir)
	if err != nil {
		return 0, fmt.Errorf("prune bookmarks: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// SaveBaseline records a session's first-touch before-state for one file.
// INSERT OR IGNORE: the first mutation's bytes are the session-start state
// by definition, so a later Record for the same (session, file) must never
// overwrite them — that is what makes the panel cumulative.
func (s *Store) SaveBaseline(ctx context.Context, b Baseline) error {
	at := b.At
	if at.IsZero() {
		at = time.Now()
	}
	existed := 0
	if b.Existed {
		existed = 1
	}
	_, err := s.database.ExecContext(ctx,
		`INSERT OR IGNORE INTO file_change_baseline (directory, session_id, path, existed, content, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		s.dir, string(b.Session), b.Path, existed, b.Content, at.Unix())
	if err != nil {
		return fmt.Errorf("save session baseline: %w", err)
	}
	return nil
}

// SessionBaselines returns every baseline recorded for one session, oldest
// first — the rows the session Changes panel diffs against current disk.
// A session with no baselines answers an empty slice, never an error.
func (s *Store) SessionBaselines(ctx context.Context, sessionID session.SessionID) ([]Baseline, error) {
	rows, err := s.database.QueryContext(ctx,
		`SELECT path, session_id, existed, content, created_at FROM file_change_baseline
		 WHERE directory = ? AND session_id = ? ORDER BY created_at ASC, path ASC`,
		s.dir, string(sessionID))
	if err != nil {
		return nil, fmt.Errorf("read session baselines: %w", err)
	}
	defer rows.Close()

	out := []Baseline{}
	for rows.Next() {
		var (
			b       Baseline
			existed int
			created int64
		)
		if err := rows.Scan(&b.Path, &b.Session, &existed, &b.Content, &created); err != nil {
			return nil, fmt.Errorf("scan baseline: %w", err)
		}
		b.Existed = existed != 0
		b.At = time.Unix(created, 0)
		out = append(out, b)
	}
	return out, rows.Err()
}
