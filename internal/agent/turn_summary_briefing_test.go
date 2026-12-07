package agent

import (
	"strings"
	"testing"
)

// The synthesis model is asked for {"summary","briefing"} JSON, but weaker
// models may answer in prose: the turn must still store a usable summary.
func TestParseTurnSummaryResultJSON(t *testing.T) {
	summary, briefing := parseTurnSummaryResult(`{"summary": "Fixed the login redirect and added tests.", "briefing": "Fixed the login redirect."}`)
	if summary != "Fixed the login redirect and added tests." {
		t.Errorf("summary = %q", summary)
	}
	if briefing != "Fixed the login redirect." {
		t.Errorf("briefing = %q", briefing)
	}
}

func TestParseTurnSummaryResultFenced(t *testing.T) {
	raw := "```json\n" + `{"summary": "Swept the intent registry.", "briefing": "Swept the reminder registry."}` + "\n```"
	summary, briefing := parseTurnSummaryResult(raw)
	if summary != "Swept the intent registry." {
		t.Errorf("summary = %q", summary)
	}
	if briefing != "Swept the reminder registry." {
		t.Errorf("briefing = %q", briefing)
	}
}

func TestParseTurnSummaryResultProseFallback(t *testing.T) {
	raw := "Did the thing in plain prose, no JSON shape."
	summary, briefing := parseTurnSummaryResult(raw)
	if summary != raw {
		t.Errorf("summary = %q, want raw text kept", summary)
	}
	if briefing != "" {
		t.Errorf("briefing = %q, want empty", briefing)
	}
}

// A valid JSON reply with no summary in it must not be stored as the turn's
// summary: the raw object ({"briefing": …}) would be injected into the next
// turns' continuity prompt as what the developer asked. An empty summary makes
// the writer store its request+response fallback instead; a briefing that did
// arrive is still worth speaking.
func TestParseTurnSummaryResultMissingSummary(t *testing.T) {
	raw := `{"briefing": "A line with no summary."}`
	summary, briefing := parseTurnSummaryResult(raw)
	if summary != "" {
		t.Errorf("summary = %q, want empty so the caller writes its fallback", summary)
	}
	if briefing != "A line with no summary." {
		t.Errorf("briefing = %q, want the spoken line kept", briefing)
	}

	if summary, _ := parseTurnSummaryResult(`{"summary": "", "briefing": "b"}`); summary != "" {
		t.Errorf("summary = %q, want empty for an explicit empty value", summary)
	}
}

func TestParseTurnSummaryResultBriefingCapped(t *testing.T) {
	long := strings.Repeat("word ", 400)
	_, briefing := parseTurnSummaryResult(`{"summary": "S.", "briefing": "` + long + `"}`)
	if n := len([]rune(briefing)); n > maxBriefingRunes {
		t.Errorf("briefing runes = %d, want <= %d", n, maxBriefingRunes)
	}
	if briefing == "" {
		t.Error("briefing must not be emptied by the cap")
	}
}

// The synthesis model may leak code talk into the spoken briefing despite the
// prompt: paths, line numbers, backticked symbols and URLs must not reach
// the voice announcement.
func TestParseTurnSummaryResultBriefingScrubbed(t *testing.T) {
	briefingRaw := "Fixed the redirect in `internal/agent/loop.go:123` (see https://example.com/x) at line 42."
	summary, briefing := parseTurnSummaryResult(`{"summary": "S.", "briefing": "` + briefingRaw + `"}`)
	if summary != "S." {
		t.Errorf("summary = %q", summary)
	}
	for _, want := range []string{"loop.go", "123", "line 42", "example.com"} {
		if strings.Contains(briefing, want) {
			t.Errorf("briefing = %q, want no %q", briefing, want)
		}
	}
	if !strings.Contains(briefing, "Fixed the redirect") {
		t.Errorf("briefing = %q, want the plain sentence kept", briefing)
	}
}
