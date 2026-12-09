package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// Migration 092 (Go half, registered in db.go Open as version 92): drops the
// two dead columns the 2026-12-09 schema audit measured, plus the config-only
// youcom_api_key. It runs outside a transaction (goose NoTx) because the
// session rebuild must toggle PRAGMA foreign_keys — SQLite silently ignores
// that pragma inside a transaction, and session is referenced by
// message/turn_summary FKs that a naive rebuild would orphan.
//
//   - session.project_id held a verbatim copy of directory on every row ever
//     written (3,304/3,304 measured equal; every creation site set both from
//     the same resolved dir) and its index died in 033 as "never a filter".
//     The Go Session struct no longer carries ProjectID (agent/loop.go's
//     worktree guard now compares the session directory against the runner's
//     own dir), so nothing selects or writes the column any more. Plain
//     DROP COLUMN postdates some installs' SQLite and, more importantly, was
//     not used for the identical drop in 045's cousins... in fact 045/067
//     use DROP COLUMN directly; session gets the rebuild because it is the
//     FK parent of the two largest tables and we verify foreign_key_check
//     afterwards rather than trusting the alter.
//   - doc_page_index.keywords was '[]' on all 1,902 live rows: the pipeline
//     stores keywords in PageCorpus/prompt text, submit_doc_index writes only
//     labels, and no reader consulted the column. PageEntry no longer
//     carries Keywords.
//   - search_config.youcom_api_key exists only on legacy config.db installs
//     (empty, zero Go references), so its drop probes table_info first — a
//     bare DROP COLUMN would fail every fresh DB where it never existed.
//
// Down is a no-op (columns are not recreated): recreating them would only
// reintroduce the duplication being removed, and a downgrade to a binary
// that still selects them must restore from backup instead.

func migrate092Up(ctx context.Context, sqldb *sql.DB) error {
	// Pin ONE connection for the whole migration: db.Open's writer pool is
	// SetMaxOpenConns(1), but goose hands this func the *sql.DB, not a
	// conn — and PRAGMA foreign_keys / BEGIN..COMMIT are per-connection
	// state. Without pinning, steps can scatter across pool connections
	// (the pragma lands on a conn that never sees the tx, and BEGIN on the
	// sole writer starves every later step). Observed on the live clones:
	// goose 91 applied, 92 hung forever with every goroutine idle-waiting.
	conn, err := sqldb.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration connection: %w", err)
	}
	defer conn.Close()
	if err := dropColumnIfExists(ctx, conn, "doc_page_index", "keywords"); err != nil {
		return fmt.Errorf("drop doc_page_index.keywords: %w", err)
	}
	if err := dropColumnIfExists(ctx, conn, "search_config", "youcom_api_key"); err != nil {
		return fmt.Errorf("drop search_config.youcom_api_key: %w", err)
	}
	return rebuildSessionWithoutProjectID(ctx, conn)
}

// connLike is the subset of *sql.Conn/*sql.DB this file needs, so the
// rebuild helpers run identically on a pinned connection.
type connLike interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func migrate092Down(_ context.Context, _ *sql.DB) error {
	return nil
}

func dropColumnIfExists(ctx context.Context, sqldb connLike, table, column string) error {
	exists, err := tableHasColumn(ctx, sqldb, table, column)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	_, err = sqldb.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE %s DROP COLUMN %s`, table, column))
	return err
}

func tableHasColumn(ctx context.Context, sqldb connLike, table, column string) (bool, error) {
	rows, err := sqldb.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// rebuildSessionWithoutProjectID performs the SQLite 12-step table rebuild
// for session minus project_id, preserving every other column and index.
// The new table is generated from the probed column list (pragma_table_info
// in declaration order) rather than a hardcoded copy of today's schema, so
// columns added by future ALTERs survive without editing this file. The
// inbound FKs (message.session_id, turn_summary.session_id) are preserved
// by the rename: with foreign_keys OFF during the swap, child tables keep
// pointing at the name `session`, which the renamed table then satisfies;
// foreign_key_check verifies that before we commit to it. Idempotent: a
// table already lacking project_id is left untouched.
func rebuildSessionWithoutProjectID(ctx context.Context, sqldb connLike) error {
	has, err := tableHasColumn(ctx, sqldb, "session", "project_id")
	if err != nil {
		return err
	}
	if !has {
		return nil
	}

	cols, err := tableColumns(ctx, sqldb, "session")
	if err != nil {
		return err
	}
	var keep []colDef
	for _, c := range cols {
		if c.name == "project_id" {
			continue
		}
		keep = append(keep, c)
	}
	if len(keep) == 0 {
		return fmt.Errorf("session rebuild: no columns would remain")
	}
	idxStmts, err := tableIndexStmts(ctx, sqldb, "session")
	if err != nil {
		return err
	}

	colList := make([]string, len(keep))
	defList := make([]string, len(keep))
	for i, c := range keep {
		colList[i] = c.name
		defList[i] = c.def
	}
	joinedCols := strings.Join(colList, ", ")

	steps := []string{
		`PRAGMA foreign_keys=OFF`,
		`BEGIN`,
		fmt.Sprintf(`CREATE TABLE session_new (%s)`, strings.Join(defList, ", ")),
		fmt.Sprintf(`INSERT INTO session_new (%s) SELECT %s FROM session`, joinedCols, joinedCols),
		`DROP TABLE session`,
		`ALTER TABLE session_new RENAME TO session`,
	}
	steps = append(steps, idxStmts...)

	for _, s := range steps {
		if _, err := sqldb.ExecContext(ctx, s); err != nil {
			_, _ = sqldb.ExecContext(ctx, `ROLLBACK`)
			_, _ = sqldb.ExecContext(ctx, `PRAGMA foreign_keys=ON`)
			return fmt.Errorf("session rebuild step %q: %w", truncateStmt(s), err)
		}
	}

	// Verify integrity before committing the swap: any FK violation aborts
	// with a rollback, leaving the original table (and goose version)
	// untouched so a fixed retry can run.
	if err := checkForeignKeys(ctx, sqldb); err != nil {
		_, _ = sqldb.ExecContext(ctx, `ROLLBACK`)
		_, _ = sqldb.ExecContext(ctx, `PRAGMA foreign_keys=ON`)
		return err
	}
	for _, s := range []string{`COMMIT`, `PRAGMA foreign_keys=ON`} {
		if _, err := sqldb.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("session rebuild step %q: %w", truncateStmt(s), err)
		}
	}
	return checkForeignKeys(ctx, sqldb)
}

func checkForeignKeys(ctx context.Context, sqldb connLike) error {
	rows, err := sqldb.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return fmt.Errorf("foreign_key_check reported violations after session rebuild")
	}
	return rows.Err()
}

type colDef struct {
	name string
	def  string
}

// tableColumns returns the table's columns in declaration order as
// recreate-ready definition fragments (`name TYPE [PRIMARY KEY] [NOT NULL]
// [DEFAULT …]`) from pragma_table_info.
func tableColumns(ctx context.Context, sqldb connLike, table string) ([]colDef, error) {
	rows, err := sqldb.QueryContext(ctx,
		`SELECT name, type, "notnull", dflt_value, pk FROM pragma_table_info(?) ORDER BY cid`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []colDef
	for rows.Next() {
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		var b strings.Builder
		b.WriteString(name)
		if typ != "" {
			b.WriteString(" " + typ)
		}
		if pk == 1 {
			// Single-column PK (session.id). A future composite PK must
			// extend this helper rather than silently lose the constraint.
			b.WriteString(" PRIMARY KEY")
		}
		if notnull == 1 && pk == 0 {
			b.WriteString(" NOT NULL")
		}
		if dflt.Valid {
			b.WriteString(" DEFAULT " + dflt.String)
		}
		out = append(out, colDef{name: name, def: b.String()})
	}
	return out, rows.Err()
}

func tableIndexStmts(ctx context.Context, sqldb connLike, table string) ([]string, error) {
	rows, err := sqldb.QueryContext(ctx,
		`SELECT sql FROM sqlite_master WHERE type='index' AND tbl_name=? AND sql IS NOT NULL ORDER BY name`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func truncateStmt(s string) string {
	if len(s) > 80 {
		return s[:80] + "…"
	}
	return s
}
