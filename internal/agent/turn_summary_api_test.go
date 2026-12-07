package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
)

// recordingProvider captures the StreamRequest it is handed and returns a fixed
// reply, so a test can assert how synthClient shapes the request.
type recordingProvider struct {
	mu   sync.Mutex
	reqs []provider.StreamRequest
	text string
}

func (m *recordingProvider) ID() string { return "mock" }
func (m *recordingProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}

// EffortSpec gives the stub a ladder, so the turn-end writers' effort
// resolution (ResolveEffort) can accept a session level in a test.
func (m *recordingProvider) EffortSpec(string) provider.EffortSpec {
	return provider.EffortSpec{Levels: []string{provider.EffortNone, provider.EffortLow, provider.EffortMedium, provider.EffortHigh, provider.EffortMax}}
}

func (m *recordingProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	m.mu.Lock()
	m.reqs = append(m.reqs, req)
	m.mu.Unlock()
	ch := make(chan provider.StreamEvent, 2)
	ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: m.text}
	fr := "stop"
	ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	close(ch)
	return ch, nil
}
func (m *recordingProvider) last() provider.StreamRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reqs[len(m.reqs)-1]
}

// #9 — the prompt is JSON-encoded (not Go %q), so even invalid UTF-8, control
// characters, and high runes produce a message the provider can unmarshal.
func TestSynthClient_EncodesContentAsValidJSON(t *testing.T) {
	p := &recordingProvider{text: `{"summary":"s","briefing":"b"}`}
	// A nasty prompt: invalid UTF-8 byte, a NUL, an ANSI escape, a high rune.
	nasty := "edit \xe2 config\x00\x1b[31m 𝛁 done"
	if _, _, err := newSynthClient(p, "mock-model").Chat(context.Background(), "sys", nasty); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	content := p.last().Messages[0].Content
	var decoded string
	if err := json.Unmarshal(content, &decoded); err != nil {
		t.Fatalf("message content is not valid JSON: %v\ncontent: %s", err, content)
	}
	// Valid UTF-8 round-trips; the one invalid byte becomes the replacement rune.
	if !strings.Contains(decoded, "config") || !strings.Contains(decoded, "done") {
		t.Errorf("decoded content lost text: %q", decoded)
	}
}

// #5/#7/#8a — forSummary sets the distinct router task, JSON mode, and a
// bounded output budget (the answer plus reasoning headroom); both scribes ask
// for thinking at the model's default when no session level rides along. The
// memory default sends TaskMemory, no JSON mode, and no budget.
func TestSynthClient_RequestShape(t *testing.T) {
	p := &recordingProvider{text: `{"summary":"s","briefing":"b"}`}

	if _, _, err := newSynthClient(p, "mock-model").forSummary().Chat(context.Background(), "sys with JSON", "digest"); err != nil {
		t.Fatalf("summary Chat: %v", err)
	}
	s := p.last()
	if s.Task != provider.TaskTurnSummary {
		t.Errorf("summary task = %q, want %q", s.Task, provider.TaskTurnSummary)
	}
	if !s.JSONResponse {
		t.Error("summary request should set JSONResponse")
	}
	if !s.Thinking {
		t.Error("summary request should ask for thinking")
	}
	if s.Effort != "" {
		t.Errorf("summary effort = %q, want \"\" (no session level passed)", s.Effort)
	}
	if want := synthSummaryMaxTokens + synthThinkingHeadroom; s.MaxTokens != want {
		t.Errorf("summary MaxTokens = %d, want %d", s.MaxTokens, want)
	}

	if _, _, err := newSynthClient(p, "mock-model").Chat(context.Background(), "sys", "digest"); err != nil {
		t.Fatalf("memory Chat: %v", err)
	}
	mreq := p.last()
	if mreq.Task != provider.TaskMemory {
		t.Errorf("memory task = %q, want %q", mreq.Task, provider.TaskMemory)
	}
	if mreq.JSONResponse {
		t.Error("memory request must not set JSONResponse")
	}
	if !mreq.Thinking {
		t.Error("memory request should ask for thinking")
	}
	if mreq.Effort != "" {
		t.Errorf("memory effort = %q, want \"\" (no session level passed)", mreq.Effort)
	}
	if mreq.MaxTokens != 0 {
		t.Errorf("memory MaxTokens = %d, want 0 (provider default, no truncation)", mreq.MaxTokens)
	}
}

// The scribes carry the session's effort through to the request: a summary is
// the session's own work and is written at the depth the conversation runs at,
// not at a fixed effort of its own.
func TestSynthClient_CarriesRequestedEffort(t *testing.T) {
	p := &recordingProvider{text: `{"summary":"s","briefing":"b"}`}
	if _, _, err := newSynthClient(p, "mock-model").withEffort(provider.EffortHigh).forSummary().Chat(context.Background(), "sys", "digest"); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	s := p.last()
	if !s.Thinking {
		t.Error("request should ask for thinking")
	}
	if s.Effort != provider.EffortHigh {
		t.Errorf("effort = %q, want %q", s.Effort, provider.EffortHigh)
	}
}

// #8b — the parser recovers a reply split into two JSON objects (summary then
// briefing), the shape real logs showed, instead of storing the raw blob.
func TestParseTurnSummaryResult_SplitObjects(t *testing.T) {
	raw := `{"summary": "Edited the auth module."}` + "\n\n" + `{"briefing": "The sign-in flow changed."}`
	summary, briefing := parseTurnSummaryResult(raw)
	if summary != "Edited the auth module." {
		t.Errorf("summary = %q, want the first object's summary", summary)
	}
	if briefing != "The sign-in flow changed." {
		t.Errorf("briefing = %q, want the second object's briefing", briefing)
	}
}

// #8b — a valid object followed by trailing prose yields the object, not the blob.
func TestParseTurnSummaryResult_TrailingProse(t *testing.T) {
	raw := `{"summary": "Did the thing.", "briefing": "Done."}` + "\nHope that helps!"
	summary, briefing := parseTurnSummaryResult(raw)
	if summary != "Did the thing." {
		t.Errorf("summary = %q", summary)
	}
	if briefing != "Done." {
		t.Errorf("briefing = %q", briefing)
	}
}

// #8b — preamble before the object is tolerated.
func TestParseTurnSummaryResult_LeadingPreamble(t *testing.T) {
	raw := "Sure, here you go:\n" + `{"summary": "S.", "briefing": "B."}`
	summary, _ := parseTurnSummaryResult(raw)
	if summary != "S." {
		t.Errorf("summary = %q, want the object past the preamble", summary)
	}
}

// #8b — a stored summary is capped, so a runaway reply cannot bloat every later
// turn's system prompt.
func TestParseTurnSummaryResult_SummaryCapped(t *testing.T) {
	long := strings.Repeat("x", maxSummaryRunes+500)
	summary, _ := parseTurnSummaryResult(`{"summary": "` + long + `", "briefing": "b"}`)
	if n := len([]rune(summary)); n > maxSummaryRunes {
		t.Errorf("summary runes = %d, want <= %d", n, maxSummaryRunes)
	}
	// Even a non-JSON (raw-kept) reply is capped.
	rawLong := strings.Repeat("y", maxSummaryRunes+500)
	s2, _ := parseTurnSummaryResult(rawLong)
	if n := len([]rune(s2)); n > maxSummaryRunes {
		t.Errorf("raw-kept summary runes = %d, want <= %d", n, maxSummaryRunes)
	}
}
