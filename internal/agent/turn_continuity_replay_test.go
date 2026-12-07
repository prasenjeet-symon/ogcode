package agent

// Static replay benchmark for the continuity-injection decision.
//
// Side A (current): the next turn injects formatRecentTurnSummaries over the
// last session.RecentTurnSummariesWindow (= 2) persisted turn summaries —
// LLM-synthesized 3-5 sentence texts, or a 1500+1500 rune head+tail digest
// fallback when synthesis failed.
//
// Side B (proposed): the next turn injects the previous turn's last agent
// final message verbatim (extractLastAssistantText, 1 turn only).
//
// Method: read-only replay over the real project database
// (.ogcode/ogcode.db): for every session that has at least one persisted
// turn summary, rebuild the EXACT Side A block the next turn would inject
// and extract the Side B text from the transcript tail, then score both with
// estimateTokens (the same estimator the compaction trigger uses) and price
// the injected input tokens at deepseek-flash rates from
// benchmark/pricing.json (input 0.045 / cache_read 0.018 USD per 1M).
// No model calls, no fixtures, no writes — pure measurement.
//
// Run: go test ./internal/agent/ -run TestTurnContinuityReplayCost -v
// Recorded in HOWTO.md under "Continuity token-cost replay".

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/prasenjeet-symon/ogcode/internal/session"
)

const (
	replayDBPath         = "../../.ogcode/ogcode.db"
	replayDeepseekInput  = 0.045 // USD per 1M input tokens
	replayDeepseekCached = 0.018 // USD per 1M cache_read tokens
)

func TestTurnContinuityReplayCost(t *testing.T) {
	sqlDB, err := sql.Open("sqlite", "file:"+replayDBPath+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Skipf("open replay db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()
	if err := sqlDB.Ping(); err != nil {
		t.Skipf("replay db unreachable: %v", err)
	}

	type sumRow struct {
		turnIndex int
		summary   string
	}
	rows, err := sqlDB.Query(`SELECT session_id, turn_index, summary FROM turn_summary ORDER BY session_id, turn_index ASC`)
	if err != nil {
		t.Fatalf("query turn_summary: %v", err)
	}
	bySession := map[string][]sumRow{}
	for rows.Next() {
		var sid string
		var r sumRow
		if err := rows.Scan(&sid, &r.turnIndex, &r.summary); err != nil {
			t.Fatalf("scan: %v", err)
		}
		bySession[sid] = append(bySession[sid], r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if len(bySession) == 0 {
		t.Skip("no turn summaries in replay db")
	}

	window := session.RecentTurnSummariesWindow // 2, the production default
	var (
		n                   int
		aToks, bToks        []int
		aBytes, bBytes      []int
		aWins, bWins, ties  int
		skippedNoFinal      int
		sessionLines        []string
	)
	const tailLimit = 2000
	// Deterministic order: sort session ids.
	sids := make([]string, 0, len(bySession))
	for sid := range bySession {
		sids = append(sids, sid)
	}
	sort.Strings(sids)
	for _, sid := range sids {
		all := bySession[sid]
		// Side A: exact production block — last `window` summaries, oldest first.
		recent := all
		if len(recent) > window {
			recent = recent[len(recent)-window:]
		}
		summaries := make([]*session.TurnSummary, len(recent))
		for i, r := range recent {
			summaries[i] = &session.TurnSummary{
				SessionID: session.SessionID(sid),
				TurnIndex: r.turnIndex,
				Summary:   r.summary,
			}
		}
		blockA := formatRecentTurnSummaries(summaries)
		if blockA == "" {
			continue
		}
		// Side B: last final assistant message verbatim from the transcript tail.
		msgs := replayTailMessages(t, sqlDB, sid, tailLimit)
		blockB := extractLastAssistantText(msgs)
		if blockB == "" {
			skippedNoFinal++
			continue
		}
		n++
		at, bt := estimateTokens(blockA), estimateTokens(blockB)
		aToks = append(aToks, at)
		bToks = append(bToks, bt)
		aBytes = append(aBytes, len(blockA))
		bBytes = append(bBytes, len(blockB))
		switch {
		case at < bt:
			aWins++
		case bt < at:
			bWins++
		default:
			ties++
		}
		sessionLines = append(sessionLines, fmt.Sprintf("%s turns=%d A_tok=%d B_tok=%d A_b=%d B_b=%d",
			sid, len(all), at, bt, len(blockA), len(blockB)))
	}

	if n == 0 {
		t.Fatal("no replayable sessions (summary + final message)")
	}
	for _, l := range sessionLines {
		t.Logf("session %s", l)
	}
	t.Logf("replay sessions: %d (skipped %d with no final assistant message)", n, skippedNoFinal)
	t.Logf("Side A = last-%d turn-summary block | Side B = last final message verbatim | tokens via estimateTokens", window)
	t.Logf("--- tokens per injection ---")
	t.Logf("side A: %s", replayDist(aToks))
	t.Logf("side B: %s", replayDist(bToks))
	t.Logf("--- bytes per injection ---")
	t.Logf("side A: %s", replayDist(aBytes))
	t.Logf("side B: %s", replayDist(bBytes))
	t.Logf("cheaper block: A %d sessions, B %d sessions, tie %d", aWins, bWins, ties)
	sumA, sumB := replaySum(aToks), replaySum(bToks)
	t.Logf("total tokens across %d sessions: A=%d B=%d (B/A ratio %.2f)", n, sumA, sumB, float64(sumB)/float64(max(sumA, 1)))
	t.Logf("cost/injection @ deepseek-flash input $%.3f/1M: A median $%.6f | B median $%.6f",
		replayDeepseekInput,
		float64(replayMedian(aToks))*replayDeepseekInput/1e6,
		float64(replayMedian(bToks))*replayDeepseekInput/1e6)
	t.Logf("cost/injection @ cache_read $%.3f/1M (prefix-cached system prompt): A median $%.6f | B median $%.6f",
		replayDeepseekCached,
		float64(replayMedian(aToks))*replayDeepseekCached/1e6,
		float64(replayMedian(bToks))*replayDeepseekCached/1e6)
}

// replayTailMessages loads the newest `limit` messages (oldest-first) for a
// session with their parts, mirroring Store.GetMessages' tail semantics: the
// caller always sees the latest messages, which is all Side B needs (the most
// recent final assistant message).
func replayTailMessages(t *testing.T, sqlDB *sql.DB, sid string, limit int) []*session.MessageWithParts {
	t.Helper()
	rows, err := sqlDB.Query(`SELECT id, data FROM (SELECT id, data FROM message WHERE session_id = ? ORDER BY id DESC LIMIT ?) ORDER BY id ASC`, sid, limit)
	if err != nil {
		t.Fatalf("query messages: %v", err)
	}
	defer rows.Close()
	var out []*session.MessageWithParts
	var ids []string
	for rows.Next() {
		var id, data string
		if err := rows.Scan(&id, &data); err != nil {
			t.Fatalf("scan message: %v", err)
		}
		var mi session.MessageInfo
		if err := json.Unmarshal([]byte(data), &mi); err != nil {
			continue
		}
		out = append(out, &session.MessageWithParts{Info: mi})
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("message rows: %v", err)
	}
	if len(ids) == 0 {
		return nil
	}
	parts := replayPartsForMessages(t, sqlDB, ids)
	for i, id := range ids {
		if p := parts[id]; p != nil {
			out[i].Parts = p
		} else {
			out[i].Parts = []session.Part{}
		}
	}
	return out
}

// replayPartsForMessages mirrors Store.GetPartsForMessages: one query for the
// whole tail, parts in creation order. Each part row's data column holds the
// full Part JSON (id, messageId, sessionId, type, data, timestamps).
func replayPartsForMessages(t *testing.T, sqlDB *sql.DB, ids []string) map[string][]session.Part {
	t.Helper()
	out := map[string][]session.Part{}
	const chunkSize = 500
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		ph := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		rows, err := sqlDB.Query(`SELECT message_id, data FROM part WHERE message_id IN (`+ph+`) ORDER BY message_id ASC, id ASC`, args...)
		if err != nil {
			t.Fatalf("query parts: %v", err)
		}
		for rows.Next() {
			var mid, data string
			if err := rows.Scan(&mid, &data); err != nil {
				rows.Close()
				t.Fatalf("scan part: %v", err)
			}
			var p session.Part
			if err := json.Unmarshal([]byte(data), &p); err != nil {
				rows.Close()
				t.Fatalf("unmarshal part: %v", err)
			}
			out[mid] = append(out[mid], p)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatalf("part rows: %v", err)
		}
		rows.Close()
	}
	return out
}

func replaySum(xs []int) int {
	s := 0
	for _, x := range xs {
		s += x
	}
	return s
}

func replayMedian(xs []int) int {
	if len(xs) == 0 {
		return 0
	}
	cp := append([]int(nil), xs...)
	sort.Ints(cp)
	m := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[m]
	}
	return (cp[m-1] + cp[m]) / 2
}

func replayDist(xs []int) string {
	if len(xs) == 0 {
		return "n=0"
	}
	cp := append([]int(nil), xs...)
	sort.Ints(cp)
	pct := func(p float64) int { return cp[int(p*float64(len(cp)-1))] }
	return fmt.Sprintf("n=%d min=%d p25=%d median=%d p75=%d p90=%d max=%d mean=%.1f",
		len(cp), cp[0], pct(0.25), replayMedian(cp), pct(0.75), pct(0.90), cp[len(cp)-1],
		float64(replaySum(cp))/float64(len(cp)))
}
