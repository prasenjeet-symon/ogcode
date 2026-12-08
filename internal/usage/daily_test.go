package usage

import (
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// localDay is one calendar day as the heatmap buckets it: an instant at local
// midnight and one at its noon.
func localDay(offsetDays int) (day string, noon int64) {
	now := time.Now()
	start := time.Date(now.Year(), now.Month(), now.Day()+offsetDays, 0, 0, 0, 0, time.Local)
	return start.Format("2006-01-02"), start.Add(12 * time.Hour).UnixMilli()
}

// DailyEffective is the activity card's whole need: one figure per local day,
// effective tokens only (cache reads excluded), narrowed to the project and
// the task worktrees inside it.
func TestDailyEffective(t *testing.T) {
	d := openDB(t)
	yesterday, yesterdayNoon := localDay(-1)
	today, todayNoon := localDay(0)

	app := NewLedger(d, "/work/app")
	other := NewLedger(d, "/work/other")
	// Cache reads are the cheapest tokens and must not reach the heatmap.
	app.RecordStep("s1", "m1", "anthropic", "claude", session.TokenCounts{
		Input: 100, Output: 20, CacheWrite: 5, CacheRead: 999, Reasoning: 7,
	}, yesterdayNoon)
	app.RecordStep("s1", "m2", "anthropic", "claude", session.TokenCounts{Input: 10, Output: 1}, todayNoon)
	// A task worktree inside the project counts as the project.
	worktree := NewLedger(d, "/work/app/.ogcode/worktrees/branch")
	worktree.RecordUtility("s2", "ollama", "glm", session.TokenCounts{Input: 3, CacheWrite: 2}, todayNoon)
	// A sibling whose path merely starts like the project does not.
	other.RecordStep("s3", "m3", "openai", "gpt", session.TokenCounts{Input: 1_000}, todayNoon)

	got, err := DailyEffective(d, 0, 0, "/work/app")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{yesterday: 125, today: 16}
	if len(got) != len(want) {
		t.Fatalf("days = %v, want %v", got, want)
	}
	for day, tokens := range want {
		if got[day] != tokens {
			t.Errorf("%s = %d, want %d", day, got[day], tokens)
		}
	}

	// A window that ends before anything was spent is empty, and a nil ledger
	// DB answers an empty map rather than an error.
	if early, err := DailyEffective(d, 0, yesterdayNoon, "/work/app"); err != nil || len(early) != 0 {
		t.Errorf("early window = %v, %v; want no days", early, err)
	}
	if none, err := DailyEffective(nil, 0, 0, "/work/app"); err != nil || len(none) != 0 {
		t.Errorf("nil db = %v, %v; want no days", none, err)
	}
}
