package agent

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/prasenjeet-symon/ogcode/internal/project"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
)

// A reply cut at the output cap is not prose: the summary value may have
// completed before the cut, so salvage it rather than storing the half-object.
func TestParseTurnSummaryResultTruncatedJSONSalvagesSummary(t *testing.T) {
	raw := `{"summary": "Edited the auth module and added tests.", "briefing":"The sign-`
	summary, briefing := parseTurnSummaryResult(raw)
	if summary != "Edited the auth module and added tests." {
		t.Errorf("summary = %q, want the completed value", summary)
	}
	if briefing != "" {
		t.Errorf("briefing = %q, want empty (it was cut off)", briefing)
	}
}

// A cut that never reached the summary value must store nothing, so the
// caller writes its request+response fallback instead of the literal JSON.
func TestParseTurnSummaryResultTruncatedJSONWithoutSummaryFallsBack(t *testing.T) {
	for _, raw := range []string{`{"summary":`, `{"summ`, `{"briefing":"b`} {
		if summary, _ := parseTurnSummaryResult(raw); summary != "" {
			t.Errorf("parse(%q) summary = %q, want empty so the caller falls back", raw, summary)
		}
	}
}

// The fallback continuity row carries the request, the response and the
// turn-ending note — and none of the digest's tool inputs.
func TestFallbackTurnSummaryKeepsRequestAndResponse(t *testing.T) {
	ending := "## How the turn ended\nThe turn was interrupted before it finished."
	body := fallbackTurnSummary("Fix the scribe\nand add a retry", "Retried, then fell back.", ending)
	for _, want := range []string{
		"Fix the scribe", "and add a retry", "Retried, then fell back.", "interrupted",
		"records the request and the agent's final response",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fallback summary is missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "## What was done") {
		t.Errorf("fallback summary must not carry the digest body:\n%s", body)
	}
	if got := fallbackTurnSummary("request", "", ""); !strings.Contains(got, "(the turn recorded no final response)") {
		t.Errorf("empty response should say so:\n%s", got)
	}
}

// A byte slice could cut a multi-byte rune in half; the digest (and any stored
// fallback) must stay valid UTF-8.
func TestTruncateForDigestNeverSplitsARune(t *testing.T) {
	long := strings.Repeat("é", digestInputCap+10)
	got := truncateForDigest(long)
	if !utf8.ValidString(got) {
		t.Fatal("truncated digest is not valid UTF-8")
	}
	if !strings.Contains(got, "+10 chars") {
		t.Errorf("expected a +10 chars note, got tail %q", got[len(got)-20:])
	}
}

// Once the call's deadline has passed, a retry can only fail instantly: the
// scribe must return the attempt's real error after one call, not log a retry
// and then report a bare context error.
func TestSynthClientDoesNotRetryAfterDeadline(t *testing.T) {
	defer collapseSynthBackoff(t)()
	p := &scribeScriptProvider{failures: 99, status: http.StatusInternalServerError}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, _, err := newSynthClient(p, "mock-model").Chat(ctx, "sys", "digest")
	if err == nil {
		t.Fatal("want the attempt's error")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("err = %v, want the attempt's 500, not the context error", err)
	}
	if got := atomic.LoadInt32(&p.calls); got != 1 {
		t.Errorf("calls = %d, want 1 (no retry after the deadline)", got)
	}
}

// orderedScribeProvider records when each scribe call starts and ends, and
// holds the summary open until the test releases it.
type orderedScribeProvider struct {
	mu      sync.Mutex
	events  []string
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *orderedScribeProvider) ID() string { return "mock" }
func (p *orderedScribeProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}

func (p *orderedScribeProvider) StreamChat(_ context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	isSummary := false
	for _, s := range req.System {
		if strings.Contains(s, "summarizing one completed turn") {
			isSummary = true
			break
		}
	}
	label := "memory"
	if isSummary {
		label = "summary"
	}
	p.mu.Lock()
	p.events = append(p.events, label+"-start")
	p.mu.Unlock()

	ch := make(chan provider.StreamEvent, 4)
	go func() {
		defer close(ch)
		if isSummary {
			p.once.Do(func() { close(p.started) })
			<-p.release
			p.mu.Lock()
			p.events = append(p.events, label+"-end")
			p.mu.Unlock()
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: `{"summary":"S.","briefing":""}`}
		} else {
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: "# Memory"}
		}
		fr := "stop"
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	}()
	return ch, nil
}

// The two turn-end scribes must not overlap: two completions streaming on the
// same digest is what draws the gateway's "too many completions in flight"
// 429, and a fixed stagger only moved one past the other's start.
func TestWriteTurnMemoryWaitsForTheSummary(t *testing.T) {
	defer collapseSynthBackoff(t)()
	lr, sess := scribeRunner(t)
	p := &orderedScribeProvider{started: make(chan struct{}), release: make(chan struct{})}
	msgs, idx, text, digest := turnWriteArgs(t, lr.Store, sess.ID, "")

	rem := newTurnRememberer(lr, sess.ID)
	lr.writeTurnSummary(context.Background(), sess.ID, p, "mock-model", msgs, idx, text, digest, rem)
	select {
	case <-p.started:
	case <-time.After(5 * time.Second):
		t.Fatal("summary synthesis never started")
	}

	lr.writeTurnMemory(context.Background(), sess.ID, sess, p, "mock-model", msgs, idx, text, digest, rem)
	// While the summary is still streaming, the memory call must not begin.
	time.Sleep(100 * time.Millisecond)
	p.mu.Lock()
	for _, e := range p.events {
		if e == "memory-start" {
			p.mu.Unlock()
			t.Fatal("memory synthesis started while the summary was still in flight")
		}
	}
	p.mu.Unlock()

	close(p.release)
	waitTurnSummary(context.Background(), sess.ID)
	lr.MemBarrier.Wait(context.Background(), project.Resolve(lr.Dir))

	p.mu.Lock()
	defer p.mu.Unlock()
	want := []string{"summary-start", "summary-end", "memory-start"}
	if len(p.events) < len(want) {
		t.Fatalf("events = %v, want %v", p.events, want)
	}
	for i, w := range want {
		if p.events[i] != w {
			t.Fatalf("events = %v, want the summary to finish before memory starts (%v)", p.events, want)
		}
	}
}
