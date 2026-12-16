package session

import (
	"path/filepath"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

// newShazamTestDB opens a migrated temp database for the Shazam store pins.
func newShazamTestDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

func TestSessionShazamRoundTrips(t *testing.T) {
	database := newShazamTestDB(t)
	store := NewStore(database)

	sess := &Session{
		ID: NewSessionID(), Directory: t.TempDir(), Title: "t",
		SessionType: "build", Permission: "ask", Shazam: true,
		CreatedAt: Now(), UpdatedAt: Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	got, err := store.Get(sess.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if got == nil || !got.Shazam {
		t.Fatalf("stored Shazam = %v, want true (session: %+v)", got, got)
	}

	if err := store.SetShazam(sess.ID, false); err != nil {
		t.Fatalf("set shazam off: %v", err)
	}
	got, err = store.Get(sess.ID)
	if err != nil {
		t.Fatalf("get session after set: %v", err)
	}
	if got.Shazam {
		t.Fatalf("Shazam after SetShazam(false) = true, want false")
	}
	// The scoped setter must not have touched the neighbouring columns.
	if got.Permission != "ask" {
		t.Fatalf("Permission after SetShazam = %q, want ask", got.Permission)
	}
}

func TestDefaultShazamDefaultsOffAndPersists(t *testing.T) {
	database := newShazamTestDB(t)

	on, err := GetDefaultShazam(database)
	if err != nil {
		t.Fatalf("get default shazam: %v", err)
	}
	if on {
		t.Fatalf("default Shazam with nothing stored = true, want false (compact offered)")
	}

	if err := SetDefaultShazam(database, true); err != nil {
		t.Fatalf("set default shazam: %v", err)
	}
	on, err = GetDefaultShazam(database)
	if err != nil {
		t.Fatalf("get default shazam after set: %v", err)
	}
	if !on {
		t.Fatalf("default Shazam after SetDefaultShazam(true) = false, want true")
	}

	// The upsert writes only its own column: compact_turns keeps its default.
	compact, err := GetCompactTurns(database)
	if err != nil {
		t.Fatalf("get compact turns: %v", err)
	}
	if !compact {
		t.Fatalf("compact_turns clobbered by SetDefaultShazam: got false, want true (its default)")
	}
}
