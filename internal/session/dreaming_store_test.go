package session

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

func newDreamingTestDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

// TestDreamingDueNeverShown pins the first-run behaviour: with nothing ever
// stamped, dreaming is due — the first turn-end in a fresh project offers it.
func TestDreamingDueNeverShown(t *testing.T) {
	database := newDreamingTestDB(t)
	due, err := DreamingDueNow(database, time.Now())
	if err != nil {
		t.Fatalf("DreamingDueNow: %v", err)
	}
	if !due {
		t.Fatal("fresh project: dreaming not due, want due")
	}
}

// TestDreamingThrottleAnchor pins the 2-day rule: shown, dismissed, and
// completed each anchor the interval, and the newest of the three wins.
func TestDreamingThrottleAnchor(t *testing.T) {
	database := newDreamingTestDB(t)
	now := time.Now()

	if err := StampDreamingShown(database, now); err != nil {
		t.Fatalf("stamp shown: %v", err)
	}
	if due, _ := DreamingDueNow(database, now.Add(time.Hour)); due {
		t.Fatal("1h after shown: due, want not due")
	}
	if due, _ := DreamingDueNow(database, now.Add(47*time.Hour)); due {
		t.Fatal("47h after shown: due, want not due")
	}
	if due, _ := DreamingDueNow(database, now.Add(49*time.Hour)); !due {
		t.Fatal("49h after shown: not due, want due")
	}

	// A dismissal re-anchors: the clock runs from dismiss, not from shown.
	dismissedAt := now.Add(49 * time.Hour)
	if err := StampDreamingDismissed(database, dismissedAt); err != nil {
		t.Fatalf("stamp dismissed: %v", err)
	}
	if due, _ := DreamingDueNow(database, dismissedAt.Add(time.Hour)); due {
		t.Fatal("1h after dismissed (50h after shown): due, want not due — dismiss must re-anchor")
	}

	// Completion re-anchors the same way.
	completedAt := dismissedAt.Add(49 * time.Hour)
	if err := StampDreamingCompleted(database, completedAt); err != nil {
		t.Fatalf("stamp completed: %v", err)
	}
	if due, _ := DreamingDueNow(database, completedAt.Add(time.Hour)); due {
		t.Fatal("1h after completed: due, want not due")
	}
	if due, _ := DreamingDueNow(database, completedAt.Add(49*time.Hour)); !due {
		t.Fatal("49h after completed: not due, want due")
	}
}

// TestDreamingFutureAnchorNotDue pins the clock-skew guard: an anchor in the
// future (clock moved backwards) reads as not-due, never due-every-turn.
func TestDreamingFutureAnchorNotDue(t *testing.T) {
	st := dreamingState{LastShownAt: time.Now().Add(time.Hour).UnixMilli()}
	if DreamingDue(st, time.Now()) {
		t.Fatal("future anchor: due, want not due")
	}
}
