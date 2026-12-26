package session

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

type Store struct {
	db *db.DB
}

func NewStore(database *db.DB) *Store {
	return &Store{db: database}
}

// DB returns the underlying database handle, used by helpers that operate on
// other tables (e.g. model capability records).
func (s *Store) DB() *db.DB { return s.db }

func (s *Store) Create(session *Session) error {
	_, err := s.db.Exec(
		`INSERT INTO session (id, directory, title, model, provider, effort, complexity, workload, session_type, permission, shazam, compaction_summary, time_created, time_updated)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		session.ID, session.Directory, session.Title, session.Model, session.Provider, session.Effort, session.Complexity, session.Workload, session.SessionType, session.Permission, boolToInt(session.Shazam), session.CompactionSummary, session.CreatedAt, session.UpdatedAt,
	)
	return err
}

func (s *Store) Get(id SessionID) (*Session, error) {
	row := s.db.QueryRow(
		`SELECT id, directory, title, model, provider, effort, complexity, workload, session_type, permission, shazam, compaction_summary,
		        utility_input, utility_output, utility_reasoning, utility_cache_read, utility_cache_write,
		        time_created, time_updated, status, intent
		 FROM session WHERE id = ?`, id,
	)
	var sess Session
	var uIn, uOut, uReason, uCacheRead, uCacheWrite int
	var shazam int
	var intentRaw string
	err := row.Scan(&sess.ID, &sess.Directory, &sess.Title, &sess.Model, &sess.Provider, &sess.Effort, &sess.Complexity, &sess.Workload, &sess.SessionType, &sess.Permission, &shazam, &sess.CompactionSummary,
		&uIn, &uOut, &uReason, &uCacheRead, &uCacheWrite, &sess.CreatedAt, &sess.UpdatedAt, &sess.Status, &intentRaw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}
	sess.Shazam = shazam != 0
	sess.UtilityTokens = utilityTokens(uIn, uOut, uReason, uCacheRead, uCacheWrite)
	sess.Intent = parseIntent(intentRaw)
	return &sess, nil
}

// boolToInt renders a stored boolean column's 0/1 value (the compact_turns
// convention): session.shazam is INTEGER, so writes go through here.
func boolToInt(on bool) int {
	if on {
		return 1
	}
	return 0
}

func (s *Store) List(directory string) ([]*Session, error) {
	rows, err := s.db.Query(
		`SELECT id, directory, title, model, provider, effort, complexity, workload, session_type, permission, shazam, compaction_summary,
		        utility_input, utility_output, utility_reasoning, utility_cache_read, utility_cache_write,
		        time_created, time_updated, status, intent
		 FROM session WHERE directory = ? AND session_type NOT IN ('note', 'index', 'search') ORDER BY time_updated DESC`, directory,
	)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()

	var sessions []*Session
	for rows.Next() {
		var sess Session
		var uIn, uOut, uReason, uCacheRead, uCacheWrite int
		var shazam int
		var intentRaw string
		if err := rows.Scan(&sess.ID, &sess.Directory, &sess.Title, &sess.Model, &sess.Provider, &sess.Effort, &sess.Complexity, &sess.Workload, &sess.SessionType, &sess.Permission, &shazam, &sess.CompactionSummary,
			&uIn, &uOut, &uReason, &uCacheRead, &uCacheWrite, &sess.CreatedAt, &sess.UpdatedAt, &sess.Status, &intentRaw); err != nil {
			return nil, err
		}
		sess.Shazam = shazam != 0
		sess.UtilityTokens = utilityTokens(uIn, uOut, uReason, uCacheRead, uCacheWrite)
		sess.Intent = parseIntent(intentRaw)
		sessions = append(sessions, &sess)
	}
	return sessions, rows.Err()
}

// ListAll returns every session row regardless of directory or type, including
// the note/index/search sessions List hides. Agentic memory uses it to backfill
// project identity onto nodes written before that column existed.
func (s *Store) ListAll() ([]*Session, error) {
	rows, err := s.db.Query(
		`SELECT id, directory, title, model, provider, effort, complexity, workload, session_type, permission, shazam, compaction_summary,
		        utility_input, utility_output, utility_reasoning, utility_cache_read, utility_cache_write,
		        time_created, time_updated, status, intent
		 FROM session ORDER BY time_updated DESC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list all sessions: %w", err)
	}
	defer rows.Close()

	var sessions []*Session
	for rows.Next() {
		var sess Session
		var uIn, uOut, uReason, uCacheRead, uCacheWrite int
		var shazam int
		var intentRaw string
		if err := rows.Scan(&sess.ID, &sess.Directory, &sess.Title, &sess.Model, &sess.Provider, &sess.Effort, &sess.Complexity, &sess.Workload, &sess.SessionType, &sess.Permission, &shazam, &sess.CompactionSummary,
			&uIn, &uOut, &uReason, &uCacheRead, &uCacheWrite, &sess.CreatedAt, &sess.UpdatedAt, &sess.Status, &intentRaw); err != nil {
			return nil, err
		}
		sess.Shazam = shazam != 0
		sess.UtilityTokens = utilityTokens(uIn, uOut, uReason, uCacheRead, uCacheWrite)
		sess.Intent = parseIntent(intentRaw)
		sessions = append(sessions, &sess)
	}
	return sessions, rows.Err()
}

// Update rewrites the mutable, user-visible columns of a session. It
// deliberately leaves the utility_* columns alone: those are written only by
// AddUtilityUsage, which increments them, so a read-modify-write here would
// clobber an increment that landed between the caller's Get and this Update.
// It likewise leaves compaction_summary alone — that column is owned solely
// by UpdateCompactionSummary, and writing it here reverted a summary that
// landed between the caller's Get and this Update. Prefer the column-scoped
// setters (SetTitle, SetModelProviderEffort) for single-field changes.
func (s *Store) Update(session *Session) error {
	_, err := s.db.Exec(
		`UPDATE session SET title = ?, model = ?, provider = ?, effort = ?, complexity = ?, workload = ?, session_type = ?, permission = ?, shazam = ?, time_updated = ? WHERE id = ?`,
		session.Title, session.Model, session.Provider, session.Effort, session.Complexity, session.Workload, session.SessionType, session.Permission, boolToInt(session.Shazam), session.UpdatedAt, session.ID,
	)
	return err
}

// SetTitle updates only the title (and time_updated) of a session, so it
// cannot clobber a concurrent model, provider, or compaction change the way
// a whole-row Update from a stale copy could.
func (s *Store) SetTitle(id SessionID, title string) error {
	_, err := s.db.Exec(`UPDATE session SET title = ?, time_updated = ? WHERE id = ?`, title, Now(), id)
	return err
}

// SetPermission updates only the permission mode (and time_updated) of a
// session, like SetTitle, so a mode toggle cannot clobber a concurrent
// model or compaction change from a stale whole-row copy.
func (s *Store) SetPermission(id SessionID, permission string) error {
	_, err := s.db.Exec(`UPDATE session SET permission = ?, time_updated = ? WHERE id = ?`, permission, Now(), id)
	return err
}

// SetShazam updates only the Shazam mode flag (and time_updated) of a
// session, like SetPermission, so a composer toggle cannot clobber a
// concurrent model or compaction change from a stale whole-row copy.
func (s *Store) SetShazam(id SessionID, shazam bool) error {
	_, err := s.db.Exec(`UPDATE session SET shazam = ?, time_updated = ? WHERE id = ?`, boolToInt(shazam), Now(), id)
	return err
}

// SetModelProviderEffort updates a session's model and provider, and its
// effort only when effort is non-nil (passing a pointer to the new value);
// a nil effort leaves the stored effort untouched, so a caller that has no
// effort to contribute cannot erase one another writer set. The SET clause
// is built only from these fixed columns.
func (s *Store) SetModelProviderEffort(id SessionID, model, provider string, effort *string) error {
	sets := []string{"model = ?", "provider = ?"}
	args := []any{model, provider}
	if effort != nil {
		sets = append(sets, "effort = ?")
		args = append(args, *effort)
	}
	sets = append(sets, "time_updated = ?")
	args = append(args, Now(), id)
	_, err := s.db.Exec(`UPDATE session SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	return err
}

// SetTitleIfDefault replaces the title only while it is still the default
// 'New session', so a generated title can never overwrite one the user (or
// an earlier generation) already set. It reports whether the row changed.
func (s *Store) SetTitleIfDefault(id SessionID, generated string) (bool, error) {
	res, err := s.db.Exec(
		`UPDATE session SET title = ?, time_updated = ? WHERE id = ? AND title = 'New session'`,
		generated, Now(), id,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// AddUtilityUsage adds the tokens a utility call spent to the session's running
// totals. Utility calls — title generation, command risk assessment, context
// compaction — stream their usage on a call the main-turn accounting never
// sees, so it accumulates here instead of on a message. The UPDATE increments
// rather than assigns, so concurrent calls cannot lose one another's tokens, and
// it leaves time_updated untouched: this is not a user-visible session change.
func (s *Store) AddUtilityUsage(id SessionID, u TokenCounts) error {
	if u.Input == 0 && u.Output == 0 && u.Reasoning == 0 && u.CacheRead == 0 && u.CacheWrite == 0 {
		return nil
	}
	_, err := s.db.Exec(
		`UPDATE session SET
		        utility_input = utility_input + ?,
		        utility_output = utility_output + ?,
		        utility_reasoning = utility_reasoning + ?,
		        utility_cache_read = utility_cache_read + ?,
		        utility_cache_write = utility_cache_write + ?
		 WHERE id = ?`,
		u.Input, u.Output, u.Reasoning, u.CacheRead, u.CacheWrite, id,
	)
	return err
}

// utilityTokens rebuilds the utility TokenCounts from the five stored columns,
// returning nil while every count is zero so an untouched session marshals
// without the field.
func utilityTokens(input, output, reasoning, cacheRead, cacheWrite int) *TokenCounts {
	if input == 0 && output == 0 && reasoning == 0 && cacheRead == 0 && cacheWrite == 0 {
		return nil
	}
	tc := &TokenCounts{
		Input:      input,
		Output:     output,
		Reasoning:  reasoning,
		CacheRead:  cacheRead,
		CacheWrite: cacheWrite,
	}
	tc.Total = tc.Consumed()
	return tc
}

// UpdateCompactionSummary updates only the compaction_summary column for a session,
// avoiding the race condition of overwriting other fields (e.g., title, model) that
// may have changed concurrently.
func (s *Store) UpdateCompactionSummary(id SessionID, summary string) error {
	_, err := s.db.Exec(
		`UPDATE session SET compaction_summary = ?, time_updated = ? WHERE id = ?`,
		summary, Now(), id,
	)
	return err
}

// SetStatus records the session's in-flight turn state (StatusRunning,
// StatusFailed, or "" for idle/clean). It touches only that column, like
// AddUtilityUsage, so it cannot clobber a concurrent title or model change, and
// it leaves time_updated alone: this is not a user-visible session change.
func (s *Store) SetStatus(id SessionID, status string) error {
	_, err := s.db.Exec(`UPDATE session SET status = ? WHERE id = ?`, status, id)
	return err
}

// ResetRunningStatuses clears the running marker from every session. Called
// once at startup: a turn clears its own marker when it finishes, so a process
// that stopped mid-turn leaves the marker behind and the session list would
// show a running dot for a session nothing is running. (Two servers sharing one
// project DB would clear each other's markers; that is accepted.)
func (s *Store) ResetRunningStatuses() error {
	_, err := s.db.Exec(`UPDATE session SET status = '' WHERE status = 'running'`)
	return err
}

// parseIntent rebuilds the session's current-turn plan from the stored JSON,
// returning nil for an empty or unreadable value so a session with no plan
// marshals without the field.
func parseIntent(raw string) *SessionIntent {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var intent SessionIntent
	if err := json.Unmarshal([]byte(raw), &intent); err != nil {
		return nil
	}
	if len(intent.Steps) == 0 {
		return nil
	}
	return &intent
}

// SetIntent records the agent's plan for the current turn. A nil intent (or one
// with no steps) clears the column. It touches only that column and leaves
// time_updated alone, like SetStatus, so it cannot clobber a concurrent title or
// model change.
func (s *Store) SetIntent(id SessionID, intent *SessionIntent) error {
	raw := ""
	if intent != nil && len(intent.Steps) > 0 {
		b, err := json.Marshal(intent)
		if err != nil {
			return fmt.Errorf("marshal intent: %w", err)
		}
		raw = string(b)
	}
	_, err := s.db.Exec(`UPDATE session SET intent = ? WHERE id = ?`, raw, id)
	return err
}

// sessionDependents are the rows keyed by a session id in tables that carry no
// foreign key to session, so the delete's cascade does not reach them. Order
// matters only for the search mirror: its FTS rows go first, because the
// statement after it removes the rowids its subquery matches on.
//
// file_change is deliberately absent: migration 066 keeps it as permanent
// mutation history that outlives its author. board_agent's only index on
// session_id is partial (it leaves out the empty id), and the redundant
// not-empty test is what lets SQLite use it for a bound value.
var sessionDependents = []string{
	`DELETE FROM board_agent WHERE session_id = ? AND session_id <> ''`,
	`DELETE FROM agent_timer WHERE session_id = ?`,
	`DELETE FROM memory_search_fts WHERE rowid IN (SELECT rowid FROM memory_search WHERE session_id = ?)`,
	`DELETE FROM memory_search WHERE session_id = ?`,
	`DELETE FROM memory_turn_index WHERE session_id = ?`,
	`DELETE FROM file_bookmark WHERE session_id = ?`,
	`DELETE FROM session_ui_prefs WHERE session_id = ?`,
}

// Delete removes a session, everything that cascades from it, and the rows
// other tables key by its id, in one transaction.
//
// The dependents used to be deleted by each caller, after the fact and one
// statement at a time: the HTTP handler ran them on the request's context, so
// a client that hung up left them behind, and the callers that delete a
// finished sub-agent's session did not run them at all. Here they commit with
// the session row or not at all, whoever calls.
//
// A dependent statement that fails is logged and skipped rather than failing
// the delete: one broken derived table must not make a session undeletable.
func (s *Store) Delete(id SessionID) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	defer tx.Rollback()

	for _, stmt := range sessionDependents {
		if _, err := tx.Exec(stmt, string(id)); err != nil {
			slog.Warn("delete session: dependent rows", "session", id, "err", err)
		}
	}
	if _, err := tx.Exec(`DELETE FROM session WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// Message operations

func (s *Store) CreateMessage(msg *MessageInfo) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal message: %w", err)
	}
	_, err = s.db.Exec(
		`INSERT INTO message (id, session_id, data, time_created) VALUES (?, ?, ?, ?)`,
		msg.ID, msg.SessionID, string(data), msg.CreatedAt,
	)
	return markDeleted(err)
}

func (s *Store) UpdateMessage(msg *MessageInfo) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal message: %w", err)
	}
	_, err = s.db.Exec(
		`UPDATE message SET data = ? WHERE id = ?`,
		string(data), msg.ID,
	)
	return markDeleted(err)
}

// MarkTurnContinuity stamps one half of a message's TurnContinuity —
// summarized when isSummary is true, memory otherwise — with at (unix
// millis), inside the stored JSON, and returns the updated MessageInfo for
// re-publication. The merge happens in SQL json_set over the CURRENT stored
// data, not over a copy a caller loaded earlier: the two turn-end writers
// land at different times and read-modify-write would let the later one
// resurrect the other's zero half. It also leaves every other field the loop
// may have written since the caller's snapshot (finish, delivery, tokens,
// skills) exactly as stored. Returns (nil, nil) when the message is gone —
// a session deleted while its writers were synthesizing is the expected
// case, not an error — so callers publish only a non-nil result.
func (s *Store) MarkTurnContinuity(id MessageID, isSummary bool, at int64) (*MessageInfo, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	key := "$.continuity.memoryAt"
	if isSummary {
		key = "$.continuity.summarizedAt"
	}
	// json_set on a path whose parent is missing creates it, and on a row
	// written before the field existed $.continuity is simply absent, so the
	// nested assignment materialises both halves at once.
	res, err := s.db.Exec(
		`UPDATE message SET data = json_set(data, ?, ?) WHERE id = ?`,
		key, at, id,
	)
	if err != nil {
		return nil, fmt.Errorf("mark turn continuity: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return nil, nil
	}
	row := s.db.QueryRow(`SELECT data FROM message WHERE id = ?`, id)
	var data string
	if err := row.Scan(&data); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("mark turn continuity: read back: %w", err)
	}
	var msg MessageInfo
	if err := json.Unmarshal([]byte(data), &msg); err != nil {
		return nil, fmt.Errorf("mark turn continuity: decode: %w", err)
	}
	// Carry both landed halves on the returned copy (never persisted): the
	// message.updated this enables is how a client learns the OTHER writer
	// already landed, even when that writer's own frame was burst-dropped.
	if msg.Continuity != nil {
		msg.ContinuityLanded = *msg.Continuity
	}
	return &msg, nil
}

// StepUsage is what one assistant step spent and on which endpoint: the part of
// a message a cost view needs, read without the message's parts.
type StepUsage struct {
	MessageID MessageID
	SessionID SessionID
	Model     string
	Provider  string
	Tokens    TokenCounts
	CreatedAt int64
}

// ListStepUsage returns every assistant step that reported usage, oldest first —
// one session's when sessionID is set, the whole project's when it is empty. It
// decodes only the message rows, never their parts, so pricing a long session
// does not load its transcript.
func (s *Store) ListStepUsage(sessionID SessionID) ([]StepUsage, error) {
	// Assistant/usage filtering happens in SQL via json_extract so a
	// whole-project backfill (sessionID == "") no longer Go-decodes all
	// ~168k message blobs to keep ~84k assistant rows. json_valid gates
	// the extract: malformed JSON raises in json_extract, so one corrupt
	// row would otherwise abort the whole scan — the old code skipped
	// unreadable rows individually ("One unreadable row must not hide the
	// rest of a project's spend"), and json_valid preserves exactly that.
	// coalesce mirrors TokenCounts' zero-value fields when a key is absent.
	query := `SELECT
		json_extract(data, '$.id'),
		json_extract(data, '$.sessionId'),
		coalesce(json_extract(data, '$.model'), ''),
		coalesce(json_extract(data, '$.provider'), ''),
		coalesce(json_extract(data, '$.createdAt'), 0),
		coalesce(json_extract(data, '$.tokens.total'), 0),
		coalesce(json_extract(data, '$.tokens.input'), 0),
		coalesce(json_extract(data, '$.tokens.output'), 0),
		coalesce(json_extract(data, '$.tokens.reasoning'), 0),
		coalesce(json_extract(data, '$.tokens.cacheRead'), 0),
		coalesce(json_extract(data, '$.tokens.cacheWrite'), 0)
	 FROM message
	 WHERE json_valid(data)
	   AND json_extract(data, '$.role') = 'assistant'
	   AND coalesce(json_extract(data, '$.tokens.input'), 0)
	     + coalesce(json_extract(data, '$.tokens.cacheRead'), 0)
	     + coalesce(json_extract(data, '$.tokens.cacheWrite'), 0)
	     + coalesce(json_extract(data, '$.tokens.output'), 0) > 0`
	var args []any
	if sessionID != "" {
		query += ` AND session_id = ?`
		args = append(args, sessionID)
	}
	query += ` ORDER BY time_created, id`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list step usage: %w", err)
	}
	defer rows.Close()

	var out []StepUsage
	for rows.Next() {
		var su StepUsage
		var tc TokenCounts
		if err := rows.Scan(&su.MessageID, &su.SessionID, &su.Model, &su.Provider, &su.CreatedAt,
			&tc.Total, &tc.Input, &tc.Output, &tc.Reasoning, &tc.CacheRead, &tc.CacheWrite); err != nil {
			return nil, err
		}
		su.Tokens = tc
		out = append(out, su)
	}
	return out, rows.Err()
}

// DeleteMessage removes a message and all of its parts. Foreign-key cascade
// handles part deletion automatically. Used to clean up partial assistant
// messages left behind when mid-loop guidance cancels a text-only stream —
// keeping them would produce two consecutive assistant role messages on the
// next prompt, which the Anthropic and OpenAI APIs reject with a 400.
func (s *Store) DeleteMessage(messageID MessageID) error {
	_, err := s.db.Exec(`DELETE FROM message WHERE id = ?`, messageID)
	return err
}

// maxGetMessagesLimit bounds a single GetMessages read. Callers pass a large
// int (1_000_000, or -1 for "all") to mean everything; without a ceiling that
// binds a LIMIT the caller chose blindly rather than the size of the transcript.
const maxGetMessagesLimit = 100_000

func (s *Store) GetMessages(sessionID SessionID, before MessageID, limit int) ([]*MessageWithParts, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > maxGetMessagesLimit {
		limit = maxGetMessagesLimit
	}
	var rows *sql.Rows
	var err error
	if before != "" {
		// Backward pagination: return the most recent `limit` messages
		// strictly older than the cursor, ascending. Like the first-page
		// branch, fetch DESC then re-sort ASC in a subquery — selecting
		// ASC LIMIT directly would return the OLDEST `limit` below the
		// cursor and leave a gap between pages.
		rows, err = s.db.Query(
			`SELECT id, session_id, data, time_created FROM (
			   SELECT id, session_id, data, time_created FROM message
			   WHERE session_id = ? AND id < ? ORDER BY id DESC LIMIT ?
			 ) ORDER BY id ASC`,
			sessionID, before, limit,
		)
	} else {
		// Return the most recent N messages in ascending order.
		// Fetching DESC then re-sorting ASC in a subquery ensures the caller
		// always sees the latest messages, not the oldest N.
		rows, err = s.db.Query(
			`SELECT id, session_id, data, time_created FROM (
			   SELECT id, session_id, data, time_created FROM message
			   WHERE session_id = ? ORDER BY id DESC LIMIT ?
			 ) ORDER BY id ASC`,
			sessionID, limit,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("get messages: %w", err)
	}
	defer rows.Close()

	var result []*MessageWithParts
	var ids []MessageID
	for rows.Next() {
		var id, sessionID, data string
		var timeCreated int64
		if err := rows.Scan(&id, &sessionID, &data, &timeCreated); err != nil {
			return nil, err
		}
		var msg MessageInfo
		if err := json.Unmarshal([]byte(data), &msg); err != nil {
			return nil, fmt.Errorf("unmarshal message: %w", err)
		}
		result = append(result, &MessageWithParts{Info: msg})
		ids = append(ids, MessageID(id))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Parts for the whole page in one query. The per-message loop this replaced
	// issued one SELECT per message — 300 round trips for a full transcript.
	partsByMessage, err := s.GetPartsForMessages(ids)
	if err != nil {
		return nil, err
	}
	for i, m := range result {
		// A message with no parts (an errored or aborted turn) is sent as
		// "parts": [] rather than null, so no client has to guard every read.
		if parts := partsByMessage[ids[i]]; parts != nil {
			m.Parts = parts
		} else {
			m.Parts = []Part{}
		}
	}
	return result, nil
}

// GetMessagesPage is GetMessages for a paginating reader: the newest `limit`
// messages older than `before` (or overall, when before is empty), oldest
// first, plus whether anything older remains. It reads one row past the page
// rather than issuing a second query — the extra row's presence is the answer,
// and it is dropped before returning — so a page that happens to end exactly
// at the first message still reports that nothing is left.
func (s *Store) GetMessagesPage(sessionID SessionID, before MessageID, limit int) ([]*MessageWithParts, bool, error) {
	// Clamp the page size before the +1 look-ahead row, so a caller cannot
	// inflate the read past the page cap HTTP enforces.
	if limit < 1 {
		limit = 1
	}
	if limit > 1000 {
		limit = 1000
	}
	msgs, err := s.GetMessages(sessionID, before, limit+1)
	if err != nil {
		return nil, false, err
	}
	if len(msgs) > limit {
		// Ascending order, so the surplus row is the oldest one.
		return msgs[len(msgs)-limit:], true, nil
	}
	return msgs, false, nil
}

func (s *Store) GetMessage(messageID MessageID) (*MessageWithParts, error) {
	row := s.db.QueryRow(
		`SELECT id, session_id, data, time_created FROM message WHERE id = ?`, messageID,
	)
	var id, sessionID, data string
	var timeCreated int64
	if err := row.Scan(&id, &sessionID, &data, &timeCreated); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	var msg MessageInfo
	if err := json.Unmarshal([]byte(data), &msg); err != nil {
		return nil, err
	}
	parts, err := s.GetParts(messageID)
	if err != nil {
		return nil, err
	}
	return &MessageWithParts{Info: msg, Parts: parts}, nil
}

// Part operations — store the full Part JSON (including type) in the data column.

func (s *Store) CreatePart(part *Part) error {
	// Marshal the full Part into the data column so type is preserved
	data, err := json.Marshal(part)
	if err != nil {
		return fmt.Errorf("marshal part: %w", err)
	}
	_, err = s.db.Exec(
		`INSERT INTO part (id, message_id, session_id, data, time_created, time_updated) VALUES (?, ?, ?, ?, ?, ?)`,
		part.ID, part.MessageID, part.SessionID, string(data), part.CreatedAt, part.UpdatedAt,
	)
	return markDeleted(err)
}

func (s *Store) UpdatePart(part *Part) error {
	data, err := json.Marshal(part)
	if err != nil {
		return fmt.Errorf("marshal part: %w", err)
	}
	_, err = s.db.Exec(
		`UPDATE part SET data = ?, time_updated = ? WHERE id = ?`,
		string(data), part.UpdatedAt, part.ID,
	)
	return markDeleted(err)
}

// GetPartsForMessages loads the parts of many messages in a single query,
// grouped by message id and preserving each message's creation order. The ids
// are chunked so a long page never exceeds SQLite's bound-parameter limit
// (SQLITE_MAX_VARIABLE_NUMBER, 999 on older builds).
func (s *Store) GetPartsForMessages(ids []MessageID) (map[MessageID][]Part, error) {
	out := make(map[MessageID][]Part, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	const chunkSize = 500
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = string(id)
		}
		rows, err := s.db.Query(
			`SELECT message_id, data FROM part WHERE message_id IN (`+placeholders+`) ORDER BY message_id ASC, id ASC`,
			args...,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var messageID, data string
			if err := rows.Scan(&messageID, &data); err != nil {
				rows.Close()
				return nil, err
			}
			var p Part
			if err := json.Unmarshal([]byte(data), &p); err != nil {
				rows.Close()
				return nil, fmt.Errorf("unmarshal part: %w", err)
			}
			id := MessageID(messageID)
			out[id] = append(out[id], p)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

func (s *Store) GetParts(messageID MessageID) ([]Part, error) {
	rows, err := s.db.Query(
		`SELECT data FROM part WHERE message_id = ? ORDER BY id ASC`, messageID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var parts []Part
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var p Part
		if err := json.Unmarshal([]byte(data), &p); err != nil {
			return nil, fmt.Errorf("unmarshal part: %w", err)
		}
		parts = append(parts, p)
	}
	return parts, rows.Err()
}

func (s *Store) GetPart(partID PartID) (*Part, error) {
	row := s.db.QueryRow(
		`SELECT data FROM part WHERE id = ?`, partID,
	)
	var data string
	err := row.Scan(&data)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Part
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		return nil, fmt.Errorf("unmarshal part: %w", err)
	}
	return &p, nil
}
