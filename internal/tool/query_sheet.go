package tool

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"modernc.org/sqlite" // the "sqlite" driver for the in-memory sheet database
	sqlite3 "modernc.org/sqlite/lib"
)

// SheetColumn and SheetProfile mirror the sheet-profiling contract of
// internal/indexer (same field names, same meanings). They are re-declared
// here because internal/tool cannot import internal/indexer — indexer imports
// agent, which imports tool — so the entry-point packages (server, cli) that
// see both convert the profiles across the seam
// (server.SheetProfilesFromIndexer).
type SheetColumn struct {
	Name     string
	Type     string // "integer" | "number" | "date" | "boolean" | "text" | "empty"
	Affinity string // INTEGER | REAL | TEXT
	Min, Max string
	Distinct []string
}

// SheetProfile is one sheet of one workbook: its shape, the inferred column
// profiles, and the DDL (a bare CREATE TABLE) that executes as-is into an
// in-memory SQLite database. The data rows do NOT ride in the SQL — they
// stream through the SheetRowSource the loader hands back alongside the
// profiles, so a workbook of any size never materializes in the tool.
type SheetProfile struct {
	Name    string
	Rows    int
	Cols    int
	Headers []string
	Columns []SheetColumn
	SQL     string
	Total   int // decoded cell bytes, when the profiler reports them

	// Tool-side build state, not part of the profiling contract. TotalRows is
	// the profiler's TRUE data-row count (Rows is the sampling-capped count);
	// Table, Loaded and Truncated are set by buildSheetDatabase.
	TotalRows int
	Table     string
	Loaded    int
	Truncated bool
}

// SheetRowSource streams one sheet's data rows (header row excluded) to feed
// in reading order, one []string per row, each value normalized exactly as
// the profiler normalized it. A nil source is valid: the workbook loads with
// schema only. A feed error aborts the load.
type SheetRowSource func(sheet string, feed func(rows []string) error) error

// sheetProfileLoader turns a spreadsheet path into one profile per sheet
// plus the row source that streams each sheet's data rows for loading.
type sheetProfileLoader func(path string) ([]SheetProfile, SheetRowSource, error)

// globalSheetProfileLoader is the package-wide loader behind the zero-value
// QuerySheetTool. It stays nil until SetSheetProfileLoader is called at tool
// registration; a build that never wires it reports so on the first call
// rather than misbehaving.
var globalSheetProfileLoader sheetProfileLoader

// SetSheetProfileLoader wires the sheet profiler into the query_sheet tool.
// The entry points call it once, right after RegisterCoreTools, because the
// profiler lives in internal/indexer and this package cannot import it.
func SetSheetProfileLoader(loader sheetProfileLoader) {
	globalSheetProfileLoader = loader
}

// defaultSheetProfiles is what an unwired build answers.
func defaultSheetProfiles(path string) ([]SheetProfile, SheetRowSource, error) {
	return nil, nil, fmt.Errorf("query_sheet has no sheet profiler wired in this build")
}

// QuerySheetTool executes a single read-only SQL query against the sheets of one
// spreadsheet file (CSV, TSV, XLSX or XLSM). The tool is the SQL probe behind
// the spreadsheet index: the file is profiled once (one sheet = one SQLite
// table named after the sheet), the DDL runs and the data rows stream from
// the loader's row source into a per-workbook in-memory database, and the
// query runs against it.
//
// Everything is read-only and deterministic: the connection carries
// PRAGMA query_only=ON, the SQL is screened for writes and side-effecting
// statements, each query gets a 3s context timeout, the result is capped
// at 200 rows, and loading a workbook is bounded by a per-sheet row cap and
// a 30s deadline.
type QuerySheetTool struct {
	// profileLoader turns a file path into its sheet profiles and row source.
	// The zero-value tool uses the package loader seam
	// (globalSheetProfileLoader); tests inject hand-built profiles here, so
	// the suite does not depend on the indexer profiler having been wired.
	profileLoader func(path string) ([]SheetProfile, SheetRowSource, error)
	// queryTimeout is the per-query context timeout. Zero means the default.
	queryTimeout time.Duration
	// loadRowCap bounds the rows streamed into one table during the load
	// phase. Zero means the default (sheetLoadRowCap).
	loadRowCap int
}

// sheetQueryTimeout is the context timeout for one query.
const sheetQueryTimeout = 3 * time.Second

// sheetQueryRowCap is the maximum number of result rows returned before the
// tool truncates and tells the agent to add LIMIT/OFFSET.
const sheetQueryRowCap = 200

// sheetLoadRowCap bounds the rows streamed into one table: the load phase is
// not covered by the query timeout, so an uncapped load is where a 1M-row
// sheet would burn minutes on its first query. Rows past the cap stay out of
// the table; the result says so.
const sheetLoadRowCap = 100000

// sheetLoadTimeout bounds one workbook's whole load (DDL + row streaming).
// Failed loads are not cached, so the cap — not this deadline — is the
// ordinary bound; the deadline keeps a pathological load from hanging.
const sheetLoadTimeout = 30 * time.Second

// errSheetRowCapReached ends one sheet's row stream when its load cap lands.
// The streamers return feed errors unwrapped, so the fill path maps it to the
// profile's Truncated flag instead of failing the workbook.
var errSheetRowCapReached = errors.New("sheet row cap reached")

// sheetCacheCap and sheetCacheBytesBudget keep the cache modest: four
// workbooks, sixteen megabytes apiece — sixty-four megabytes total, least
// recently used evicted on overflow.
const (
	sheetCacheCap         = 4
	sheetByteBudgetPerDoc = 16 << 20
)

func (QuerySheetTool) ID() string { return "query_sheet" }

func (QuerySheetTool) Description() string {
	return "Run one read-only SQL query against a spreadsheet file (CSV, TSV, XLSX or XLSM). Every sheet becomes a SQLite table named after the sheet (a CSV is loaded as Sheet1), with column types inferred from the data. Use it for filtering, aggregating, counting or sampling structured data — far cheaper than reading a large file whole. The statement may open with SELECT, WITH, VALUES or EXPLAIN; bound parameters (?, $1, :name) and REPLACE( are refused — write literal values (quoted) into the query instead. The result lists each sheet's schema, then the query output as CSV, capped at 200 rows. At most the first 100,000 rows of a sheet are loaded into the tables (the result notes when rows past the cap stayed out), so an aggregate over a bigger sheet is an aggregate over its head."
}

func (QuerySheetTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"required": ["file", "sql"],
		"properties": {
			"file": {
				"type": "string",
				"description": "Path to the spreadsheet file (absolute or relative to session directory). Preferred spelling; 'path' is also accepted (the pdf_index/docx_index name)."
			},
			"sql": {
				"type": "string",
				"description": "A single read-only SQL statement opening with SELECT, WITH, VALUES or EXPLAIN. Tables are named after the sheets; one CSV file is 'Sheet1'. Writes, ATTACH, PRAGMA, REPLACE(, bound parameters (?, $1, :name) and multiple statements are refused."
			}
		}
	}`)
}

// sheetForbiddenSQL matches the write and side-effecting statements the guard
// refuses. Word boundaries keep legitimate reads containing `created_at` or
// `replaced` passing; `REPLACE(` the function is caught, per the guard's rule
// that any write-shaped token is refused rather than parsed.
var sheetForbiddenSQL = regexp.MustCompile(`(?i)\b(ATTACH|DETACH|PRAGMA|VACUUM|INSERT|UPDATE|DELETE|DROP|ALTER|CREATE|REPLACE)\b`)

// findForbiddenSQL returns the first forbidden token in the comment-stripped
// SQL text, or "" when the text is clean. `load_extension` is matched outside
// the word list because its underscore already breaks a word boundary pair.
func findForbiddenSQL(stripped string) string {
	if m := sheetForbiddenSQL.FindString(stripped); m != "" {
		return strings.ToUpper(m)
	}
	if strings.Contains(strings.ToLower(stripped), "load_extension") {
		return "load_extension"
	}
	return ""
}

// sqlRegion classifies one byte of SQL text the way SQLite's tokenizer reads
// it. Every guard helper below derives from this one scan, so the comment
// stripper, the statement counter and the literal mask cannot disagree with
// each other — or with SQLite — about where a quote or a comment ends.
type sqlRegion uint8

const (
	sqlCode    sqlRegion = iota // statement text: keywords, names, operators, whitespace
	sqlComment                  // a `--` line comment or a `/* */` block comment, marks included
	sqlDelim                    // the opening or closing mark of a quoted run
	sqlQuoted                   // the text between the marks, doubled-mark escapes included
)

// scanSQLRegions walks s once and labels every byte, following SQLite's own
// rules: '…', "…" and `…` close on their own mark, with a doubled mark as the
// escape; […] closes on the first `]` and has no escape; `--` runs to the
// newline (which stays statement text); `/*` runs to `*/`. An unterminated
// quote or comment covers the rest of the text.
//
// The identifier quotes matter as much as the string quotes: a scan that does
// not know `…` or […] reads the `--` in SELECT 1 AS `a--`; ATTACH … as a
// comment and never sees the second statement.
func scanSQLRegions(s string) []sqlRegion {
	out := make([]sqlRegion, len(s)) // sqlCode is the zero value
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			for i < len(s) && s[i] != '\n' {
				out[i] = sqlComment
				i++
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			out[i], out[i+1] = sqlComment, sqlComment
			i += 2
			for i < len(s) {
				if s[i] == '*' && i+1 < len(s) && s[i+1] == '/' {
					out[i], out[i+1] = sqlComment, sqlComment
					i += 2
					break
				}
				out[i] = sqlComment
				i++
			}
		case c == '\'' || c == '"' || c == '`':
			out[i] = sqlDelim
			i++
			for i < len(s) {
				if s[i] != c {
					out[i] = sqlQuoted
					i++
					continue
				}
				if i+1 < len(s) && s[i+1] == c {
					out[i], out[i+1] = sqlQuoted, sqlQuoted
					i += 2
					continue
				}
				out[i] = sqlDelim
				i++
				break
			}
		case c == '[':
			out[i] = sqlDelim
			i++
			for i < len(s) {
				if s[i] == ']' {
					out[i] = sqlDelim
					i++
					break
				}
				out[i] = sqlQuoted
				i++
			}
		default:
			i++
		}
	}
	return out
}

// stripSQLComments removes `--` line comments and `/* */` block comments so the
// guards look at the statement, not at commentary. Quoted literals and quoted
// identifiers are walked past (with the doubled-mark escape), so a `--` inside
// one does not cut the statement in half. Each comment leaves a single space
// behind: a comment separates tokens the way whitespace does, and the stripped
// text is what runs, so `SELECT/**/1` must not become `SELECT1`.
func stripSQLComments(s string) string {
	regions := scanSQLRegions(s)
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if regions[i] != sqlComment {
			b.WriteByte(s[i])
			continue
		}
		if i == 0 || regions[i-1] != sqlComment {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// isSQLSpace reports whether c is whitespace to SQLite's tokenizer.
func isSQLSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

// isSQLIdentByte reports whether c can continue a bare identifier in SQLite:
// letters, digits, `_`, `$`, and every byte of a multi-byte character.
func isSQLIdentByte(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 ||
		(c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// countSQLStatements reports how many non-empty `;`-terminated segments the
// comment-stripped SQL carries, walking past quoted runs so a `;` inside a
// string value ('a;b') or a quoted name is not counted as a second statement.
// One call, one statement: a second segment is a refuse.
func countSQLStatements(stripped string) int {
	regions := scanSQLRegions(stripped)
	n := 0
	empty := true
	for i := 0; i < len(stripped); i++ {
		c := stripped[i]
		switch {
		case regions[i] == sqlComment:
			// commentary is not a statement
		case regions[i] != sqlCode:
			empty = false
		case c == ';':
			if !empty {
				n++
				empty = true
			}
		case !isSQLSpace(c):
			empty = false
		}
	}
	if !empty {
		n++
	}
	return n
}

// maskSQLLiterals replaces the text inside quoted literals and quoted
// identifiers — '…', "…", `…` and […] — with a placeholder, keeping the marks,
// so the write-token scan only sees keywords that stand unquoted. A doubled
// mark is spent inside its run, never ending it, and SQLite has no backslash
// escape, so a mark always ends its run and the masking with it. An unbalanced
// quote masks to the end of the text, which can only widen the blank area: the
// statement itself fails against the driver anyway.
func maskSQLLiterals(s string) string {
	regions := scanSQLRegions(s)
	b := []byte(s)
	for i, r := range regions {
		if r == sqlQuoted {
			b[i] = 'x'
		}
	}
	return string(b)
}

// findSQLParameter returns the first bound-parameter marker standing in the
// statement text, or "" when there is none. The tool binds no values, so a
// parameter is never useful — and SQLite reads `$name(…)`, `:name(…)` and
// `@name(…)` as ONE token whatever the parentheses hold, which no quote-aware
// scan sees: SELECT $a(--); ATTACH … would hide its tail behind a comment that
// SQLite does not consider a comment. `$` is also a legal character inside a
// bare name (price$usd), so it is a parameter only where it starts a token.
func findSQLParameter(stripped string) string {
	regions := scanSQLRegions(stripped)
	for i := 0; i < len(stripped); i++ {
		if regions[i] != sqlCode {
			continue
		}
		switch c := stripped[i]; c {
		case '?', ':', '@', '#':
			return string(c)
		case '$':
			if i == 0 || regions[i-1] != sqlCode || !isSQLIdentByte(stripped[i-1]) {
				return "$"
			}
		}
	}
	return ""
}

// sheetReadVerbs are the keywords a query may open with. The forbidden-token
// scan names what is refused; this names what is accepted, so a statement the
// scan has no word for (BEGIN, SAVEPOINT, ANALYZE, REINDEX) is refused too
// instead of running against the cached connection.
var sheetReadVerbs = map[string]bool{"SELECT": true, "WITH": true, "VALUES": true, "EXPLAIN": true}

// leadingSQLKeyword returns the comment-stripped statement's first word,
// uppercased, or "" when it does not open with one.
func leadingSQLKeyword(stripped string) string {
	i := 0
	for i < len(stripped) && (isSQLSpace(stripped[i]) || stripped[i] == ';') {
		i++
	}
	start := i
	for i < len(stripped) && isSQLIdentByte(stripped[i]) {
		i++
	}
	return strings.ToUpper(stripped[start:i])
}

// sheetRefusal renders a guard rejection the way other tools reject bad input:
// a Result with the reason, and no error — the caller saw the message.
func sheetRefusal(output string) (Result, error) {
	return Result{Title: "Query Sheet", Output: output}, nil
}

// buildSheetDatabase creates the in-memory SQLite database for one workbook:
// one connection, every profile's DDL executed verbatim, the data rows
// streamed in through the row source (nil = schema-only tables), and only
// then query_only enforced. The profiles arrive together with their load
// error so both a loader failure and a DDL failure read the same way at the
// call site; tests hand-construct the profiles, which is why the construction
// is split from the file reading. rowCap <= 0 means sheetLoadRowCap.
func buildSheetDatabase(ctx context.Context, profiles []SheetProfile, rows SheetRowSource, profErr error, rowCap int) (*sql.DB, []SheetProfile, error) {
	if profErr != nil {
		return nil, nil, profErr
	}
	if len(profiles) == 0 {
		return nil, nil, fmt.Errorf("no sheets found in the file")
	}
	if rowCap <= 0 {
		rowCap = sheetLoadRowCap
	}
	for i, p := range profiles {
		if strings.TrimSpace(p.SQL) == "" {
			return nil, nil, fmt.Errorf("sheet profile %d (%q) carries no SQL DDL", i, p.Name)
		}
	}
	// The build records table names and load counts on the profiles, so it
	// works on its own copy: a loader that hands the same slice to two calls
	// must not see one build's bookkeeping in the other.
	profiles = append([]SheetProfile(nil), profiles...)

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, nil, fmt.Errorf("open in-memory sqlite: %w", err)
	}
	db.SetMaxOpenConns(1) // :memory: lives in one connection; the pool must not open a second, empty one
	db.SetMaxIdleConns(1)

	// The DDL goes in first, then the row data — INSERTs need a writable
	// connection. Once loading is done the single pooled connection is pinned
	// read-only for the queries.
	// Table names resolve before the DDL runs: a case-insensitive collision
	// ("Orders" / "orders") would otherwise fail the second CREATE TABLE and
	// take the whole workbook down with it.
	resolveSheetTableNames(profiles)
	for _, p := range profiles {
		if err := ctx.Err(); err != nil {
			db.Close()
			return nil, nil, err
		}
		if _, err := db.Exec(p.SQL); err != nil {
			db.Close()
			return nil, nil, fmt.Errorf("load sheet %q: %w", p.Name, err)
		}
	}
	if rows != nil {
		if err := fillSheetTables(ctx, db, profiles, rows, rowCap); err != nil {
			db.Close()
			return nil, nil, err
		}
	}
	if err := lockSheetDatabase(ctx, db); err != nil {
		db.Close()
		return nil, nil, err
	}
	return db, profiles, nil
}

// lockSheetDatabase pins the loaded workbook's one connection read-only and
// takes away its ability to open a second database. The SQL guard in Execute
// is what refuses a write or an ATTACH; these two settings are the backstop
// that holds if a statement ever slips past it. With no ATTACH (and so no
// VACUUM INTO, which attaches its target) a query cannot reach a file on disk.
func lockSheetDatabase(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("lock sheet database: %w", err)
	}
	defer conn.Close() // back to the pool: it is the only connection the pool has
	if _, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_ATTACHED, 0); err != nil {
		return fmt.Errorf("forbid attached databases: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "PRAGMA query_only=ON"); err != nil {
		return fmt.Errorf("enforce query_only: %w", err)
	}
	return nil
}

// fillSheetTables streams each profile's data rows into its table through one
// prepared INSERT. Values arrive as the profiler's normalized strings and go
// in as text — SQLite coerces them per the column affinities the DDL already
// declared. Rows are padded to or clipped at the table's column count, so a
// ragged source never fails the load; a columnless (rowid-only) sheet has
// nothing to receive.
//
// The load, unlike the queries, is not covered by the query timeout: a
// per-row ctx check keeps it responsive to cancellation, and rowCap bounds
// the time and memory one sheet can take — rows past the cap stay out of the
// table, with Loaded/Truncated recording the fact for the result text.
func fillSheetTables(ctx context.Context, db *sql.DB, profiles []SheetProfile, rows SheetRowSource, rowCap int) error {
	for pi := range profiles {
		p := &profiles[pi]
		if len(p.Columns) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		table := p.Name
		if p.Table != "" {
			table = p.Table
		}
		insert := fmt.Sprintf(`INSERT INTO %s VALUES (%s)`,
			sheetQuoteIdent(table), strings.TrimSuffix(strings.Repeat("?, ", len(p.Columns)), ", "))
		stmt, err := db.Prepare(insert)
		if err != nil {
			return fmt.Errorf("load sheet %q: %w", p.Name, err)
		}
		err = rows(p.Name, func(cells []string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if rowCap > 0 && p.Loaded >= rowCap {
				return errSheetRowCapReached
			}
			vals := make([]any, len(p.Columns))
			for i := range vals {
				if i < len(cells) {
					vals[i] = cells[i]
				} else {
					vals[i] = ""
				}
			}
			if _, err := stmt.Exec(vals...); err != nil {
				return err
			}
			p.Loaded++
			return nil
		})
		if cerr := stmt.Close(); err == nil {
			err = cerr
		}
		if errors.Is(err, errSheetRowCapReached) {
			p.Truncated = true
			continue
		}
		if err != nil {
			return fmt.Errorf("load sheet %q: %w", p.Name, err)
		}
	}
	return nil
}

// sheetQuoteIdent double-quotes a SQLite identifier, doubling embedded
// quotes — the local twin of the profiler's quoteIdent.
func sheetQuoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// resolveSheetTableNames gives each profile its effective SQLite table name,
// in place. SQLite identifiers compare case-insensitively — the DDL for
// "Orders" and the DDL for "orders" collide, and the second CREATE TABLE
// would fail the whole workbook — so a later colliding sheet is renamed with
// a _N suffix. Renaming rewrites the profile's DDL table name and sets
// Table; the schema listing shows the effective name, so the agent always
// queries the name it was shown.
func resolveSheetTableNames(profiles []SheetProfile) {
	seen := make(map[string]bool, len(profiles))
	for i := range profiles {
		p := &profiles[i]
		table := p.Name
		for n := 1; seen[strings.ToLower(table)]; n++ {
			table = fmt.Sprintf("%s_%d", p.Name, n)
		}
		seen[strings.ToLower(table)] = true
		if table == p.Name {
			continue
		}
		if renamed := renameSheetTable(p.SQL, p.Name, table); renamed != "" {
			p.SQL = renamed
			p.Table = table
		}
		// A DDL shape rewriteSheetTable could not touch: both sides keep the
		// original name, and a real collision surfaces as a load error naming
		// the sheet.
	}
}

// renameSheetTable rewrites the quoted table name at the head of the
// profiler's `CREATE TABLE "name" (...)` DDL, or "" when the DDL is not in
// that shape (buildTableSQL's only form).
func renameSheetTable(sqlText, from, to string) string {
	prefix := `CREATE TABLE ` + sheetQuoteIdent(from)
	if !strings.HasPrefix(sqlText, prefix) {
		return ""
	}
	return `CREATE TABLE ` + sheetQuoteIdent(to) + sqlText[len(prefix):]
}

// sheetCacheEntry is one cached workbook database with the identity its
// staleness is judged by.
type sheetCacheEntry struct {
	db       *sql.DB
	profiles []SheetProfile
	modTime  time.Time
	size     int64
	bytes    int64 // an in-memory footprint estimate for the byte budget
	lastUsed time.Time

	// gate admits one query at a time. The workbook is a single :memory:
	// connection, and a query that loses it (see sheetWorkbookIntact) must
	// retire the entry before the next caller can touch it.
	gate chan struct{}
	// retired is set once the database is closed: evicted, replaced, or lost
	// to an interrupted query. A caller already holding the entry reloads the
	// workbook instead of querying it.
	retired atomic.Bool
}

func newSheetCacheEntry(db *sql.DB, profiles []SheetProfile) *sheetCacheEntry {
	return &sheetCacheEntry{db: db, profiles: profiles, gate: make(chan struct{}, 1)}
}

// retire closes the entry's database, once.
func (e *sheetCacheEntry) retire() {
	if e.retired.CompareAndSwap(false, true) {
		e.db.Close()
	}
}

// errSheetEntryRetired reports that the entry's database was closed while the
// caller was waiting for its turn; the caller reloads the workbook.
var errSheetEntryRetired = errors.New("sheet database retired")

// query runs one statement against the workbook, one caller at a time. lost
// reports that the workbook did not survive the call: the entry is retired
// before the next caller gets its turn, and the caller drops it from the cache
// so the next call rebuilds it.
func (e *sheetCacheEntry) query(ctx context.Context, sqlText string, timeout time.Duration, rowCap int) (csvOut string, rows, cols int, truncated, lost bool, err error) {
	select {
	case e.gate <- struct{}{}:
	case <-ctx.Done():
		return "", 0, 0, false, false, ctx.Err()
	}
	defer func() { <-e.gate }()
	if e.retired.Load() {
		return "", 0, 0, false, false, errSheetEntryRetired
	}
	start := time.Now()
	csvOut, rows, cols, truncated, err = runSheetQuery(ctx, e.db, sqlText, timeout, rowCap)
	if err != nil && e.retired.Load() {
		// Evicted or replaced mid-query: the failure is the closed database's,
		// not the statement's.
		return "", 0, 0, false, false, errSheetEntryRetired
	}
	// A connection is only interrupted once the query's context has ended, so
	// a query that returned cleanly inside its budget cannot have lost the
	// workbook. Anything else is checked: the interrupt is normally cleared
	// before the connection is reused (settleSheetConn), and this is what
	// catches the time it was not.
	if err != nil || ctx.Err() != nil || time.Since(start) >= timeout {
		lost = !sheetWorkbookIntact(e.db)
	}
	if lost {
		// Retired while this call still holds the gate, so the next caller in
		// line finds the entry retired instead of the empty database.
		e.retire()
	}
	return csvOut, rows, cols, truncated, lost, err
}

// sheetWorkbookIntact reports whether db still holds the workbook's tables.
// The workbook lives in one :memory: connection, and the driver discards a
// connection that still carries an interrupt (a timeout, a cancelled turn)
// when it comes back to the pool. The pool then opens a new connection under
// the same handle — an empty database, with none of the tables and none of the
// read-only settings. runSheetQuery clears the interrupt first, so this is the
// backstop for the case where it could not.
func sheetWorkbookIntact(db *sql.DB) bool {
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table'`).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// sheetDatabaseCache caches profiled workbooks keyed by absolute path. An
// entry is valid only while the file's (mtime, size) pair is unchanged — any
// rewrite invalidates it. Eviction is least-recently-used, first past the
// entry cap (sheetCacheCap) and then past the byte budget
// (sheetByteBudgetPerDoc per hit, budgeted as the sum).
type sheetDatabaseCache struct {
	mu      sync.Mutex
	entries map[string]*sheetCacheEntry
	loading map[string]chan struct{} // closed when the path's in-flight load ends
	clock   func() time.Time         // injectable for LRU tests
}

func newSheetDatabaseCache() *sheetDatabaseCache {
	return &sheetDatabaseCache{
		entries: make(map[string]*sheetCacheEntry),
		loading: make(map[string]chan struct{}),
		clock:   time.Now,
	}
}

// acquireLoad makes the caller the one loader of path, waiting out a load that
// is already running. Callers that arrive together would otherwise each build
// the workbook and each close the copy the last one had just cached.
func (c *sheetDatabaseCache) acquireLoad(ctx context.Context, path string) (release func(), err error) {
	for {
		c.mu.Lock()
		running, busy := c.loading[path]
		if !busy {
			done := make(chan struct{})
			c.loading[path] = done
			c.mu.Unlock()
			return func() {
				c.mu.Lock()
				delete(c.loading, path)
				c.mu.Unlock()
				close(done)
			}, nil
		}
		c.mu.Unlock()
		select {
		case <-running:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (c *sheetDatabaseCache) budget() int64 { return sheetCacheCap * sheetByteBudgetPerDoc }

// get returns the cached entry for path when the file still carries the
// (mtime, size) it was built from. A stale or missing entry is dropped.
func (c *sheetDatabaseCache) get(path string, modTime time.Time, size int64) *sheetCacheEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[path]
	if !ok {
		return nil
	}
	if !e.modTime.Equal(modTime) || e.size != size {
		e.retire()
		delete(c.entries, path)
		return nil
	}
	e.lastUsed = c.clock()
	return e
}

// put installs a freshly built entry, evicting least-recently-used entries
// while the cache is past its cap or its byte budget. A workbook whose
// estimate alone busts the budget is not cached: the nil return is the
// caller's signal to close the database itself when the query is done.
func (c *sheetDatabaseCache) put(path string, db *sql.DB, profiles []SheetProfile, modTime time.Time, size int64, bytesEstimate int64) *sheetCacheEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		if bytesEstimate > sheetByteBudgetPerDoc {
			return nil // one workbook may not exceed its own budget; the caller holds the db
		}
		if old, ok := c.entries[path]; ok {
			old.retire()
			delete(c.entries, path)
		}
		total := bytesEstimate
		for _, e := range c.entries {
			total += e.bytes
		}
		if len(c.entries) < sheetCacheCap && total <= c.budget() {
			entry := newSheetCacheEntry(db, profiles)
			entry.modTime, entry.size = modTime, size
			entry.bytes, entry.lastUsed = bytesEstimate, c.clock()
			c.entries[path] = entry
			return entry
		}
		if len(c.entries) == 0 {
			return nil // oversized on its own; the caller holds the db
		}
		victim := ""
		var oldest time.Time
		for p, e := range c.entries {
			if victim == "" || e.lastUsed.Before(oldest) {
				victim, oldest = p, e.lastUsed
			}
		}
		c.entries[victim].retire()
		delete(c.entries, victim)
	}
}

// drop retires entry and forgets it, if it is still the one cached for path.
func (c *sheetDatabaseCache) drop(path string, entry *sheetCacheEntry) {
	c.mu.Lock()
	if c.entries[path] == entry {
		delete(c.entries, path)
	}
	c.mu.Unlock()
	entry.retire()
}

// sheetProfileBytes estimates a workbook's in-memory footprint. TotalRows
// carries the profiler's true data-row count when it reports one — Rows is
// the sampling-capped count (1000 + strides), so pricing Rows alone let a
// 1M-row workbook estimate ~0.5 MB and slip past its 16 MiB budget. Each
// cell bills a padded 64 bytes in the SQLite btree (record header + rowid +
// page fill, no index) and each sheet 4 KiB of page overhead; the loader's
// Total (decoded bytes, if it reports them) still takes precedence.
func sheetProfileBytes(profiles []SheetProfile) int64 {
	var n int64
	for _, p := range profiles {
		if p.Total > 0 {
			n += int64(p.Total)
			continue
		}
		rows := p.TotalRows
		if rows <= 0 {
			rows = p.Rows
		}
		cols := p.Cols
		if len(p.Columns) > cols {
			cols = len(p.Columns)
		}
		if cols == 0 {
			n += 4096 // a rowid-only sheet is one mostly-empty btree page
			continue
		}
		n += 4096 + int64(rows)*int64(cols)*64
	}
	if n < 1 {
		n = 1
	}
	return n
}

// sheetSchemaLine renders one table's loaded schema: name, column count, and
// the columns with their SQLite affinity — the header the agent reads to know
// the table names and what each holds.
func sheetSchemaLine(p SheetProfile) string {
	parts := make([]string, 0, len(p.Columns))
	for _, c := range p.Columns {
		affinity := c.Affinity
		if affinity == "" {
			affinity = "TEXT"
		}
		parts = append(parts, c.Name+" "+affinity)
	}
	if len(parts) == 0 {
		for _, h := range p.Headers {
			parts = append(parts, h+" TEXT")
		}
	}
	name := p.Name
	if p.Table != "" {
		name = p.Table // the effective table name is what the agent must query
	}
	return fmt.Sprintf("%s: %d cols — %s", name, len(parts), strings.Join(parts, ", "))
}

// sheetSQLValue renders one driver value as CSV cell text. SQL NULL becomes an
// empty cell; everything else prints its Go form.
func sheetSQLValue(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case []byte:
		return string(t)
	case time.Time:
		return t.UTC().Format(time.RFC3339)
	default:
		return fmt.Sprintf("%v", t)
	}
}

// runSheetQuery executes one query with a context timeout, streams up to
// rowCap rows into compact CSV (header row included), and reports whether the
// cap cut the result short. A timed-out query is an error naming the escape
// hatch (LIMIT/OFFSET), not a truncated result: the partial output of a query
// the engine was still solving is not a sample of anything.
func runSheetQuery(ctx context.Context, db *sql.DB, sqlText string, timeout time.Duration, rowCap int) (csvOut string, rows int, cols int, truncated bool, err error) {
	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	failed := func(doing string, err error) error {
		return sheetQueryFailure(ctx, qctx, doing, err, timeout)
	}

	// The workbook's one connection, held for the whole query: the limit is
	// enforced on it (watchSheetQuery), and an interrupt is cleared from it
	// before it goes back to the pool (settleSheetConn).
	conn, err := db.Conn(qctx)
	if err != nil {
		return "", 0, 0, false, failed("run query", err)
	}
	defer conn.Close()
	stop := watchSheetQuery(qctx, conn)
	defer func() {
		// Runs after the rows below are closed: the statement has to be
		// finished before another one can clear its interrupt.
		if stop() || qctx.Err() != nil {
			settleSheetConn(conn)
		}
	}()

	rs, err := conn.QueryContext(qctx, sqlText)
	if err != nil {
		return "", 0, 0, false, failed("run query", err)
	}
	defer rs.Close()

	names, err := rs.Columns()
	if err != nil {
		return "", 0, 0, false, failed("read result columns", err)
	}
	cols = len(names)

	var buf strings.Builder
	w := csv.NewWriter(&buf)
	if err := w.Write(names); err != nil {
		return "", 0, cols, false, fmt.Errorf("write csv header: %w", err)
	}

	vals := make([]any, cols)
	ptrs := make([]any, cols)
	for rows < rowCap && rs.Next() {
		for i := range ptrs {
			ptrs[i] = &vals[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			return "", rows, cols, false, failed("scan row", err)
		}
		record := make([]string, cols)
		for i, v := range vals {
			record[i] = sheetSQLValue(v)
		}
		if err := w.Write(record); err != nil {
			return "", rows, cols, false, fmt.Errorf("write csv row: %w", err)
		}
		rows++
	}
	if rows == rowCap && rs.Next() {
		truncated = true
	}
	if err := rs.Err(); err != nil {
		return "", rows, cols, truncated, failed("run query", err)
	}
	rs.Close()
	w.Flush()
	if err := w.Error(); err != nil {
		return "", rows, cols, truncated, fmt.Errorf("flush csv: %w", err)
	}
	return buf.String(), rows, cols, truncated, nil
}

// sheetQueryFailure words a query's failure by what ended it. A cancelled
// turn and a spent time limit reach this code as whatever the driver happened
// to be doing when the interrupt landed: its own "interrupted", the context's
// error, or a closed result set. The contexts say which it was.
func sheetQueryFailure(ctx, qctx context.Context, doing string, err error, timeout time.Duration) error {
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("%s: %w", doing, ctx.Err())
	case qctx.Err() != nil:
		return sheetQueryError(qctx.Err(), timeout)
	case doing == "run query":
		return sheetQueryError(err, timeout)
	}
	return fmt.Errorf("%s: %w", doing, err)
}

// sheetQueryError maps a driver error into an agent-readable error, calling out
// the timeout with its own escape hatch.
func sheetQueryError(err error, timeout time.Duration) error {
	if err == nil {
		return nil
	}
	if qctx := context.DeadlineExceeded; err == qctx || strings.Contains(err.Error(), "context deadline exceeded") || strings.Contains(err.Error(), "interrupted") {
		return fmt.Errorf("query timed out after %s — narrow the scan or add LIMIT/OFFSET", timeout)
	}
	return fmt.Errorf("run query: %w", err)
}

func (t QuerySheetTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var params struct {
		File string `json:"file"`
		Path string `json:"path"`
		SQL  string `json:"sql"`
	}
	if err := DecodeArgs(args, &params); err != nil {
		return Result{}, fmt.Errorf("parse query_sheet args: %w", err)
	}
	// 'file' is the canonical spelling; 'path' is accepted for the sibling pdf_index/docx_index vocabulary — canonical wins when both arrive.
	if params.File == "" {
		params.File = params.Path
	}
	if params.File == "" {
		return sheetRefusal("file is required")
	}
	if strings.TrimSpace(params.SQL) == "" {
		return sheetRefusal("sql is required")
	}

	// Guardrails run on the SQL text before anything is built or opened: one
	// statement, no writes, no side-effecting commands. Everything below
	// judges — and the query later runs — the comment-stripped text, never the
	// original: a statement the guard did not read cannot reach the database.
	stripped := stripSQLComments(params.SQL)
	if countSQLStatements(stripped) == 0 {
		return sheetRefusal("sql rejected: the statement is empty — comments only, no query")
	}
	// The scan runs on a copy whose string literals and quoted identifiers are
	// blanked: `WHERE name = 'DELETE'` is a plain read, but the raw scan saw
	// the keyword inside the literal and refused the statement. Every token
	// that can execute a write stands unquoted at the statement level, so
	// masking cannot hide a real write from the guard.
	if token := findForbiddenSQL(maskSQLLiterals(stripped)); token != "" {
		return sheetRefusal(fmt.Sprintf("sql rejected: %q is not allowed — query_sheet takes a single read-only query (opening with SELECT, WITH, VALUES or EXPLAIN)", token))
	}
	if n := countSQLStatements(stripped); n > 1 {
		return sheetRefusal(fmt.Sprintf("sql rejected: one statement per call (found %d) — run the rest as separate query_sheet calls", n))
	}
	if marker := findSQLParameter(stripped); marker != "" {
		return sheetRefusal(fmt.Sprintf("sql rejected: bound parameters (%q) are not supported — write the value into the query, and quote a column name that carries the character", marker))
	}
	if verb := leadingSQLKeyword(stripped); !sheetReadVerbs[verb] {
		return sheetRefusal(fmt.Sprintf("sql rejected: a query must start with SELECT, WITH, VALUES or EXPLAIN (found %q) — write the value into the query as a quoted literal where a value is needed", verb))
	}
	query := strings.TrimSpace(stripped)

	path := params.File
	if !filepath.IsAbs(path) {
		path = filepath.Join(tctx.SessionDir, path)
	}

	info, err := os.Stat(path)
	if err != nil {
		return Result{}, fmt.Errorf("open spreadsheet %s: %w", params.File, err)
	}

	timeout := t.queryTimeout
	if timeout <= 0 {
		timeout = sheetQueryTimeout
	}

	// A workbook another call retired while this one waited for its turn is
	// reloaded; the bound only keeps a pathological sequence from spinning.
	const maxSheetLoads = 3
	for load := 1; ; load++ {
		entry, cached, err := t.loadSheetEntry(ctx, path, params.File, info)
		if err != nil {
			return Result{}, err
		}
		csvOut, rows, cols, truncated, lost, err := entry.query(ctx, query, timeout, sheetQueryRowCap)
		switch {
		case !cached:
			entry.retire() // past the cache budget: it lived for this call only
		case lost:
			globalSheetCache.drop(path, entry)
		}
		if errors.Is(err, errSheetEntryRetired) && load < maxSheetLoads {
			continue
		}
		if err != nil {
			return Result{}, err
		}

		// The schema listing covers every sheet the file has — the agent needs
		// the table names as much as the query result.
		var out strings.Builder
		for _, p := range entry.profiles {
			out.WriteString(sheetSchemaLine(p))
			if p.Truncated {
				out.WriteString(fmt.Sprintf("\n  note: only the first %d rows loaded (load cap) — counts and aggregates see the loaded subset", p.Loaded))
			}
			out.WriteByte('\n')
		}
		out.WriteByte('\n')
		out.WriteString(csvOut)
		if truncated {
			out.WriteString(fmt.Sprintf("\n… truncated at %d rows — add LIMIT/OFFSET\n", sheetQueryRowCap))
		}
		out.WriteString(fmt.Sprintf("rows: %d · cols: %d", rows, cols))

		return Result{
			Title:  fmt.Sprintf("Query Sheet / %s", filepath.Base(path)),
			Output: out.String(),
		}, nil
	}
}

// loadSheetEntry returns the workbook for path: the cached entry while the
// file is unchanged, a freshly built one otherwise. cached reports whether the
// cache holds the entry; a workbook past the cache budget is not cached, and
// the caller retires it once its query is done.
func (t QuerySheetTool) loadSheetEntry(ctx context.Context, path, label string, info os.FileInfo) (entry *sheetCacheEntry, cached bool, err error) {
	if entry := globalSheetCache.get(path, info.ModTime(), info.Size()); entry != nil {
		return entry, true, nil
	}
	release, err := globalSheetCache.acquireLoad(ctx, path)
	if err != nil {
		return nil, false, err
	}
	defer release()
	// Another call may have loaded the workbook while this one waited.
	if entry := globalSheetCache.get(path, info.ModTime(), info.Size()); entry != nil {
		return entry, true, nil
	}
	loader := t.profileLoader
	if loader == nil {
		loader = globalSheetProfileLoader
		if loader == nil {
			loader = defaultSheetProfiles
		}
	}
	loadCtx, cancelLoad := context.WithTimeout(ctx, sheetLoadTimeout)
	defer cancelLoad()
	profiles, rowSource, perr := loader(path)
	db, profiles, berr := buildSheetDatabase(loadCtx, profiles, rowSource, perr, t.loadRowCap)
	if berr != nil {
		return nil, false, fmt.Errorf("load %s: %w", label, berr)
	}
	if entry := globalSheetCache.put(path, db, profiles, info.ModTime(), info.Size(), sheetProfileBytes(profiles)); entry != nil {
		return entry, true, nil
	}
	return newSheetCacheEntry(db, profiles), false, nil // too big for the cache: still usable for this call
}

// globalSheetCache caches workbooks across calls: profiling and DDL loading is
// the expensive part and an agent probes the same file repeatedly
// (schema first, then LIMIT samples, then aggregations).
var globalSheetCache = newSheetDatabaseCache()
