package session

import (
	"slices"
	"strings"
	"testing"
)

// recoveryFixture adds a session of the given type with one message written
// at the given time, and returns its id.
func recoveryFixture(t *testing.T, store *Store, sessionType string, messageAt int64) SessionID {
	t.Helper()
	id := NewSessionID()
	if err := store.Create(&Session{
		ID: id, Directory: "/p", Title: "s", SessionType: sessionType,
		CreatedAt: messageAt, UpdatedAt: messageAt,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if messageAt > 0 {
		if err := store.CreateMessage(&MessageInfo{
			ID: NewMessageID(), SessionID: id, Role: RoleAssistant, CreatedAt: messageAt,
		}); err != nil {
			t.Fatalf("create message: %v", err)
		}
	}
	return id
}

func recoverySet(t *testing.T, store *Store) []SessionID {
	t.Helper()
	ids, err := store.SessionsToRecover("", "build")
	if err != nil {
		t.Fatalf("sessions to recover: %v", err)
	}
	return ids
}

// The first recovery looks at every interactive session that has a message;
// after it is marked done, only sessions written to since — or left marked
// running — come up again.
func TestSessionsToRecoverNarrowsAfterACompletedRecovery(t *testing.T) {
	store, first := utilityTestStore(t) // a build session with no messages
	now := Now()
	old := recoveryFixture(t, store, "build", now-48*60*60*1000)
	plain := recoveryFixture(t, store, "", now-47*60*60*1000)
	task := recoveryFixture(t, store, "task", now-46*60*60*1000)

	got := recoverySet(t, store)
	if !slices.Contains(got, old) || !slices.Contains(got, plain) {
		t.Errorf("the first recovery must cover every interactive session with messages, got %v", got)
	}
	if slices.Contains(got, task) {
		t.Error("a task session is not resumable and must not be recovered")
	}
	if slices.Contains(got, first) {
		t.Error("a session with no messages has nothing to recover")
	}

	if err := store.MarkRecovered(now - 60*60*1000); err != nil { // a recovery an hour ago
		t.Fatalf("mark: %v", err)
	}
	if got := recoverySet(t, store); len(got) != 0 {
		t.Errorf("nothing was written since the last recovery, yet %v came up", got)
	}

	// A turn after that recovery, finished or not, brings its session back.
	written := recoveryFixture(t, store, "build", now-5*60*1000)
	// A turn still marked running comes back whatever its message times say.
	if err := store.SetStatus(old, StatusRunning); err != nil {
		t.Fatalf("set running: %v", err)
	}
	got = recoverySet(t, store)
	slices.Sort(got)
	want := []SessionID{written, old}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("after new activity the recovery set = %v, want %v", got, want)
	}

	// Marking again moves the window forward; the running marker is cleared by
	// the reset that follows a recovery.
	if err := store.MarkRecovered(now); err != nil {
		t.Fatalf("mark: %v", err)
	}
	if err := store.ResetRunningStatuses(); err != nil {
		t.Fatalf("reset: %v", err)
	}
	// "written" is five minutes old: still inside the clock-skew margin.
	if got := recoverySet(t, store); !slices.Equal(got, []SessionID{written}) {
		t.Errorf("recovery set = %v, want only the session inside the skew margin", got)
	}
}

// A mark ahead of the clock means the clock moved back. Trusting it would hide
// everything written until the clock catches up, so it is ignored.
func TestSessionsToRecoverIgnoresAMarkFromTheFuture(t *testing.T) {
	store, _ := utilityTestStore(t)
	now := Now()
	old := recoveryFixture(t, store, "build", now-48*60*60*1000)
	if err := store.MarkRecovered(now + 24*60*60*1000); err != nil {
		t.Fatalf("mark: %v", err)
	}
	if got := recoverySet(t, store); !slices.Contains(got, old) {
		t.Errorf("a future mark hid a session: %v", got)
	}
}

// The candidate lookup must stay an index seek per session; it runs before the
// server listens, on databases with hundreds of thousands of messages.
func TestSessionsToRecoverSeeksTheMessageIndex(t *testing.T) {
	store, _ := utilityTestStore(t)
	rows, err := store.db.Query(`EXPLAIN QUERY PLAN
		SELECT s.id FROM session s
		 WHERE s.session_type IN (?, ?)
		   AND (s.status = ? OR EXISTS (SELECT 1 FROM message m WHERE m.session_id = s.id AND m.time_created >= ?))
		 ORDER BY s.time_updated DESC`, "", "build", StatusRunning, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	joined := strings.Join(plan, " | ")
	if !strings.Contains(joined, "SEARCH m USING") || strings.Contains(joined, "SCAN m") {
		t.Errorf("the message lookup is not an index seek: %s", joined)
	}
}
