package session

import (
	"fmt"
	"time"
)

// ActiveDays counts the distinct sessions with activity on each local day
// between from and to (unix ms; from inclusive, to exclusive), keyed
// YYYY-MM-DD as the server's local calendar day. A session is active on the
// day it was created and again on every day it has a message, but counts once
// per day however many messages it wrote. Note, index and search sessions are
// skipped, exactly as List skips them, and only sessions of this workspace
// directory count.
//
// Days with no activity are absent from the map: it is sparse.
//
// The day is cut in Go rather than by SQLite's strftime. The query returns
// session ids and timestamps, so the local-time conversion happens once per
// row in the runtime instead of once per row inside the driver — on a year of
// a large transcript that is the difference between reading the history and
// walking it twice.
//
// The two halves are joined with UNION ALL: the loop below already counts a
// session once per day, so a plain UNION only added a sort of every row to
// remove duplicates that are dropped here anyway.
func (s *Store) ActiveDays(directory string, from, to int64) (map[string]int, error) {
	rows, err := s.db.Query(`
		SELECT s.id, s.time_created
		FROM session s
		WHERE s.directory = ? AND s.session_type NOT IN ('note', 'index', 'search')
		  AND s.time_created >= ? AND s.time_created < ?
		UNION ALL
		SELECT m.session_id, m.time_created
		FROM message m JOIN session s ON s.id = m.session_id
		WHERE s.directory = ? AND s.session_type NOT IN ('note', 'index', 'search')
		  AND m.time_created >= ? AND m.time_created < ?`,
		directory, from, to, directory, from, to)
	if err != nil {
		return nil, fmt.Errorf("active days: %w", err)
	}
	defer rows.Close()

	seen := map[string]map[SessionID]struct{}{}
	for rows.Next() {
		var id SessionID
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		day := localDay(at)
		if seen[day] == nil {
			seen[day] = map[SessionID]struct{}{}
		}
		seen[day][id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	days := make(map[string]int, len(seen))
	for day, ids := range seen {
		days[day] = len(ids)
	}
	return days, nil
}

// localDay names the server's local calendar day an instant falls on.
func localDay(ms int64) string {
	return time.UnixMilli(ms).Format("2006-01-02")
}
