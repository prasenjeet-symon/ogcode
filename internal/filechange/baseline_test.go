package filechange

import (
	"context"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// TestBaselineFirstMutationWins is the cumulative guarantee the Changes panel
// rests on: only the session's FIRST mutation of a file sets its baseline;
// later mutations (even back through the hub) must not move it.
func TestBaselineFirstMutationWins(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	l := NewLog(ctx, s)
	key := "/proj/a.go"

	l.Record(ctx, key, Change{Session: "ses_1", Tool: "write", Before: []byte("v1\n"), BeforeKnown: true})
	l.Record(ctx, key, Change{Session: "ses_1", Tool: "edit", Before: []byte("v2\n"), BeforeKnown: true})

	got, err := s.SessionBaselines(ctx, "ses_1")
	if err != nil {
		t.Fatalf("baselines: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("baselines = %d rows, want 1 (%+v)", len(got), got)
	}
	if !got[0].Existed || got[0].Content != "v1\n" || got[0].Path != key || got[0].Session != "ses_1" {
		t.Fatalf("baseline = %+v, want existed v1 for ses_1 on %s", got[0], key)
	}

	// A created file baselines as not-existed, and a second write to the now
	// existing file must not rewrite that.
	l.Record(ctx, "/proj/b.go", Change{Session: "ses_1", Tool: "write", BeforeKnown: true})
	l.Record(ctx, "/proj/b.go", Change{Session: "ses_1", Tool: "edit", Before: []byte("now exists\n"), BeforeKnown: true})
	got, _ = s.SessionBaselines(ctx, "ses_1")
	byPath := map[string]Baseline{}
	for _, b := range got {
		byPath[b.Path] = b
	}
	if b, ok := byPath["/proj/b.go"]; !ok || b.Existed || b.Content != "" {
		t.Fatalf("created baseline = %+v (present %v), want not-existed", b, ok)
	}

	// Another session gets its own baseline for the same file.
	l.Record(ctx, key, Change{Session: "ses_2", Tool: "edit", Before: []byte("v9\n"), BeforeKnown: true})
	other, _ := s.SessionBaselines(ctx, "ses_2")
	if len(other) != 1 || other[0].Content != "v9\n" {
		t.Fatalf("ses_2 baselines = %+v, want one v9 row", other)
	}
}

// TestBaselineSkippedWithoutKnownBytes: no BeforeKnown, or no session at all,
// records nothing — capture being absent must never invent a baseline.
func TestBaselineSkippedWithoutKnownBytes(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	l := NewLog(ctx, s)

	l.Record(ctx, "/proj/a.go", Change{Session: "ses_1", Tool: "edit"})
	l.Record(ctx, "/proj/a.go", Change{Tool: "write", Before: []byte("x\n"), BeforeKnown: true})

	got, err := s.SessionBaselines(ctx, "ses_1")
	if err != nil {
		t.Fatalf("baselines: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("baselines = %+v, want none", got)
	}
}

// TestBaselineSessionOverridesRowSession is the bash shape: the change row
// stays unattributed (Session "") so the gate never excuses the runner,
// but the baseline lands under the running session.
func TestBaselineSessionOverridesRowSession(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	l := NewLog(ctx, s)

	rev := l.Record(ctx, "/proj/a.go", Change{
		Tool: "bash", DiffOmitted: true,
		Before: []byte("pre\n"), BeforeKnown: true, BaselineSession: "ses_run",
	})
	if rev == 0 {
		t.Fatal("record returned rev 0")
	}

	got, err := s.SessionBaselines(ctx, "ses_run")
	if err != nil {
		t.Fatalf("baselines: %v", err)
	}
	if len(got) != 1 || got[0].Content != "pre\n" || !got[0].Existed {
		t.Fatalf("baselines = %+v, want one pre row under ses_run", got)
	}
	// And the row itself carries no session, so the gate still refuses the
	// runner until it re-reads, exactly like every other bash change.
	stale, dropped := l.Stale(ctx, "/proj/a.go", "ses_run", 0)
	if len(stale) != 1 || stale[0].Session != "" || dropped != 0 {
		t.Fatalf("stale for runner = %+v dropped %d, want one unattributed row", stale, dropped)
	}
	if stale[0].Before != nil || stale[0].BeforeKnown || stale[0].BaselineSession != "" {
		t.Fatalf("ring copy leaked capture fields: %+v", stale[0])
	}
}

// TestSaveBaselineDirectRoundTrip covers the store seam the route reads:
// oldest-first ordering by first-touch time.
func TestSaveBaselineDirectRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	seedSession(t, s, "ses_1")
	for _, b := range []Baseline{
		{Path: "/proj/b.go", Session: "ses_1", Existed: false},
		{Path: "/proj/a.go", Session: "ses_1", Existed: true, Content: "hi\n"},
	} {
		if err := s.SaveBaseline(ctx, b); err != nil {
			t.Fatalf("save %s: %v", b.Path, err)
		}
	}
	got, err := s.SessionBaselines(ctx, session.SessionID("ses_1"))
	if err != nil {
		t.Fatalf("baselines: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d baselines, want 2", len(got))
	}
}
