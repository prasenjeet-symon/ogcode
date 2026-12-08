package usage

import (
	"fmt"
	"math"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

// DailyEffective totals the effective tokens the ledger spent on each local
// calendar day between from and to (unix ms; to <= 0 means now), keyed
// YYYY-MM-DD and scoped to one workspace exactly as Summarize narrows it: its
// own rows and those of its task worktrees.
//
// It is the activity heatmap's whole need — a per-day figure — so it skips
// what Summarize does for the spend views: pricing every model, counting the
// sessions behind each one and the ledger's own MIN(time_created) scan. The
// day is cut in Go for the same reason ActiveDays cuts it there: SQLite's
// strftime(..., 'localtime') costs a local-time conversion per row, and a year
// under one project is a hundred thousand rows.
func DailyEffective(global *db.DB, from, to int64, project string) (map[string]int, error) {
	upper := to
	if to <= 0 {
		upper = math.MaxInt64
	}
	days := map[string]int{}
	if global == nil {
		return days, nil
	}
	inProject, projectArgs := projectScope(project)
	args := append([]any{from, upper}, projectArgs...)
	rows, err := global.Query(`
		SELECT time_created, input + output + cache_write
		FROM usage_event
		WHERE time_created >= ? AND time_created < ?`+inProject, args...)
	if err != nil {
		return nil, fmt.Errorf("daily spend: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		var effective int
		if err := rows.Scan(&at, &effective); err != nil {
			return nil, err
		}
		days[dayKey(at)] += effective
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return days, nil
}

// dayKey names the local calendar day an instant falls on.
func dayKey(ms int64) string {
	return time.UnixMilli(ms).Format("2006-01-02")
}
