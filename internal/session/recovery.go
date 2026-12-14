package session

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// recoveryMarkName keys the session recovery's row in maintenance_mark.
const recoveryMarkName = "session_recovery"

// recoverySkewMS widens the "written since the last recovery" window. Message
// times come from the wall clock, which can step backwards between two runs;
// ten minutes of already-settled sessions is a cheap price for a slow clock
// never hiding an unsettled one.
const recoverySkewMS = 10 * 60 * 1000

// SessionsToRecover returns the sessions of the given types that a startup
// recovery still has to look at, most recently updated first: every one that
// is marked running — its turn was in flight when the last process stopped —
// or has a message written since the last recovery that ran to the end.
//
// A recovery only ever repairs the tail of a session, and repairing it twice
// changes nothing, so a session with no message newer than the last completed
// recovery is already at its fixed point. Before the mark existed every start
// re-read the last twenty messages, tool output included, of every interactive
// session the project had ever had.
//
// Read it before ResetRunningStatuses: that clears one of the two signals.
func (s *Store) SessionsToRecover(sessionTypes ...string) ([]SessionID, error) {
	if len(sessionTypes) == 0 {
		return nil, nil
	}
	var mark int64
	switch err := s.db.QueryRow(`SELECT time_done FROM maintenance_mark WHERE name = ?`, recoveryMarkName).Scan(&mark); {
	case errors.Is(err, sql.ErrNoRows):
		mark = 0 // never ran to the end: everything is a candidate
	case err != nil:
		return nil, fmt.Errorf("read recovery mark: %w", err)
	}
	since := mark - recoverySkewMS
	if mark > Now() {
		since = 0 // a mark from the future says the clock moved, not that nothing was written
	}

	args := make([]any, 0, len(sessionTypes)+2)
	for _, t := range sessionTypes {
		args = append(args, t)
	}
	args = append(args, StatusRunning, since)
	rows, err := s.db.Query(
		`SELECT s.id FROM session s
		  WHERE s.session_type IN (`+strings.TrimSuffix(strings.Repeat("?, ", len(sessionTypes)), ", ")+`)
		    AND (s.status = ?
		         OR EXISTS (SELECT 1 FROM message m WHERE m.session_id = s.id AND m.time_created >= ?))
		  ORDER BY s.time_updated DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("list sessions to recover: %w", err)
	}
	defer rows.Close()

	var ids []SessionID
	for rows.Next() {
		var id SessionID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list sessions to recover: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list sessions to recover: %w", err)
	}
	return ids, nil
}

// MarkRecovered records that a recovery which began at started (unix millis,
// taken before SessionsToRecover) settled every session it was handed. Call it
// only then: a session whose repair failed has to come up again next start.
func (s *Store) MarkRecovered(started int64) error {
	_, err := s.db.Exec(
		`INSERT INTO maintenance_mark (name, time_done) VALUES (?, ?)
		 ON CONFLICT(name) DO UPDATE SET time_done = excluded.time_done`,
		recoveryMarkName, started)
	if err != nil {
		return fmt.Errorf("record recovery mark: %w", err)
	}
	return nil
}
