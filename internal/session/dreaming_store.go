package session

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

// DreamingInterval is how often the dreaming prompt may be offered: at most
// about once every 2 days, anchored to whichever of shown/dismissed/completed
// happened most recently. It is deliberately coarse — the prompt is checked
// at turn-end only, never from a timer, so "no turn for weeks" simply means
// the prompt appears at the very next turn-end after the interval passed.
const DreamingInterval = 48 * time.Hour

// dreamingState is the per-project dreaming throttle row (migration 103).
// Unix-milli timestamps; 0 means "never".
type dreamingState struct {
	LastShownAt     int64
	LastDismissedAt int64
	LastCompletedAt int64
}

// DreamingAnchor returns the newest of the three timestamps — the moment the
// 2-day clock runs from. Anything that resolves the prompt (showing it,
// dismissing it, completing a run) restarts the interval, so a user is never
// re-asked on the next turn.
func (st dreamingState) DreamingAnchor() int64 {
	anchor := st.LastShownAt
	if st.LastDismissedAt > anchor {
		anchor = st.LastDismissedAt
	}
	if st.LastCompletedAt > anchor {
		anchor = st.LastCompletedAt
	}
	return anchor
}

// DreamingDue reports whether the dreaming prompt may be shown at `now`:
// true when nothing was ever recorded, or the anchor is at least
// DreamingInterval in the past. A clock set backwards (anchor in the future)
// reads as not due rather than due-every-turn.
func DreamingDue(st dreamingState, now time.Time) bool {
	anchor := st.DreamingAnchor()
	if anchor <= 0 {
		return true
	}
	return now.Sub(time.UnixMilli(anchor)) >= DreamingInterval
}

func getDreamingState(database *db.DB) (dreamingState, error) {
	if database == nil {
		return dreamingState{}, nil
	}
	var st dreamingState
	err := database.QueryRow(`SELECT last_shown_at, last_dismissed_at, last_completed_at FROM dreaming_state WHERE id = 1`).Scan(
		&st.LastShownAt, &st.LastDismissedAt, &st.LastCompletedAt)
	if err == sql.ErrNoRows {
		return dreamingState{}, nil
	}
	if err != nil {
		return dreamingState{}, fmt.Errorf("get dreaming state: %w", err)
	}
	return st, nil
}

// DreamingDueNow reads the stored throttle and says whether the prompt is due
// at `now`. A nil DB (embedders without a project DB) reads as never-shown.
func DreamingDueNow(database *db.DB, now time.Time) (bool, error) {
	st, err := getDreamingState(database)
	if err != nil {
		return false, err
	}
	return DreamingDue(st, now), nil
}

// dreamingStamp upserts the singleton row setting one timestamp column to
// `at` (unix milli), leaving the other two untouched. The value rides in
// BOTH the INSERT and the ON CONFLICT update — inserting zeros and only
// updating on conflict silently drops the very first stamp (no row exists
// to conflict with), which is exactly the stamp that must throttle.
func dreamingStamp(database *db.DB, column string, at int64) error {
	if database == nil {
		return nil
	}
	// column is one of three literals from the wrappers below, never caller input.
	shown, dismissed, completed := int64(0), int64(0), int64(0)
	switch column {
	case "last_shown_at":
		shown = at
	case "last_dismissed_at":
		dismissed = at
	case "last_completed_at":
		completed = at
	}
	query := fmt.Sprintf(`
		INSERT INTO dreaming_state (id, last_shown_at, last_dismissed_at, last_completed_at, time_updated)
		VALUES (1, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			%s = ?,
			time_updated = ?`, column)
	_, err := database.Exec(query, shown, dismissed, completed, Now(), at, Now())
	if err != nil {
		return fmt.Errorf("stamp dreaming %s: %w", column, err)
	}
	return nil
}

// StampDreamingShown records that the prompt was just put in front of the
// user in `sessionID`'s project. Stamping at show-time is what throttles a
// prompt the user simply ignores: the next turn reads not-due.
func StampDreamingShown(database *db.DB, at time.Time) error {
	return dreamingStamp(database, "last_shown_at", at.UnixMilli())
}

// StampDreamingDismissed records a "Not now" — snoozing the full interval
// from the dismissal. `at` is the dismissal time.
func StampDreamingDismissed(database *db.DB, at time.Time) error {
	return dreamingStamp(database, "last_dismissed_at", at.UnixMilli())
}

// StampDreamingCompleted records that an accepted dreaming turn was started.
// It stamps at accept-time (not when that turn later finishes) so no second
// prompt can appear while the dreaming turn itself is running or right after.
func StampDreamingCompleted(database *db.DB, at time.Time) error {
	return dreamingStamp(database, "last_completed_at", at.UnixMilli())
}
