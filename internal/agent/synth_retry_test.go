package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/memfile"
	"github.com/prasenjeet-symon/ogcode/internal/project"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// scribeScriptProvider fails its first `failures` calls with status, then
// answers with a short summary. streamErr delivers the same failure as an
// in-stream EventError (the shape a mid-response provider failure takes)
// instead of a StreamChat return error.
type scribeScriptProvider struct {
	failures  int32
	status    int
	streamErr bool
	calls     int32
}

func (p *scribeScriptProvider) ID() string { return "mock" }

func (p *scribeScriptProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}

func (p *scribeScriptProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	n := atomic.AddInt32(&p.calls, 1)
	fail := n <= p.failures
	apiErr := &provider.APIError{Provider: "ogx", StatusCode: p.status, Body: `{"error":"something went wrong"}`}
	if fail && !p.streamErr {
		return nil, apiErr
	}
	ch := make(chan provider.StreamEvent, 3)
	if fail {
		ch <- provider.StreamEvent{Type: provider.EventError, Err: apiErr, Error: apiErr.Error()}
		close(ch)
		return ch, nil
	}
	ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: "# Turn summary"}
	ch <- provider.StreamEvent{Type: provider.EventUsage, Usage: &provider.TokenUsage{InputTokens: 10, OutputTokens: 3}}
	close(ch)
	return ch, nil
}

// collapseSynthBackoff makes a retry wait milliseconds; the returned func puts
// the package default back.
func collapseSynthBackoff(t *testing.T) func() {
	t.Helper()
	prev := synthRetryBackoff
	synthRetryBackoff = time.Millisecond
	return func() { synthRetryBackoff = prev }
}

func TestSynthClientRetriesATransientFailure(t *testing.T) {
	defer collapseSynthBackoff(t)()
	p := &scribeScriptProvider{failures: 1, status: http.StatusInternalServerError}
	text, usage, err := newSynthClient(p, "mock-model").Chat(context.Background(), "sys", "digest")
	if err != nil || text != "# Turn summary" {
		t.Fatalf("Chat = %q, %v; want the retry's answer", text, err)
	}
	if got := atomic.LoadInt32(&p.calls); got != 2 {
		t.Errorf("calls = %d, want 2 (one 500, one retry)", got)
	}
	if usage == nil || usage.InputTokens != 10 {
		t.Errorf("usage = %+v, want the successful attempt's report", usage)
	}
}

func TestSynthClientRetriesAnInStreamTransientError(t *testing.T) {
	defer collapseSynthBackoff(t)()
	p := &scribeScriptProvider{failures: 1, status: http.StatusInternalServerError, streamErr: true}
	text, _, err := newSynthClient(p, "mock-model").Chat(context.Background(), "sys", "digest")
	if err != nil || text != "# Turn summary" {
		t.Fatalf("Chat = %q, %v; want the retry's answer", text, err)
	}
	if got := atomic.LoadInt32(&p.calls); got != 2 {
		t.Errorf("calls = %d, want 2", got)
	}
}

func TestSynthClientGivesUpAfterMaxAttempts(t *testing.T) {
	defer collapseSynthBackoff(t)()
	p := &scribeScriptProvider{failures: 99, status: http.StatusInternalServerError}
	if _, _, err := newSynthClient(p, "mock-model").Chat(context.Background(), "sys", "digest"); err == nil {
		t.Fatal("want the exhausted error")
	}
	if got := atomic.LoadInt32(&p.calls); got != synthMaxAttempts {
		t.Errorf("calls = %d, want %d", got, synthMaxAttempts)
	}
}

func TestSynthClientDoesNotRetryAPermanentFailure(t *testing.T) {
	defer collapseSynthBackoff(t)()
	p := &scribeScriptProvider{failures: 99, status: http.StatusBadRequest}
	if _, _, err := newSynthClient(p, "mock-model").Chat(context.Background(), "sys", "digest"); err == nil {
		t.Fatal("want the 400 error")
	}
	if got := atomic.LoadInt32(&p.calls); got != 1 {
		t.Errorf("calls = %d, want 1 (a 400 is not worth resending)", got)
	}
}

func TestFallbackTurnMemoryKeepsRequestAndResponse(t *testing.T) {
	body := fallbackTurnMemory("Fix the flaky scribe\nand add a retry", "Retried transient errors; fell back to request+response.")
	for _, want := range []string{
		"# Fix the flaky scribe",
		"## Request",
		"and add a retry",
		"## Response",
		"Retried transient errors; fell back to request+response.",
		"Memory synthesis was unavailable",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fallback body is missing %q:\n%s", want, body)
		}
	}
	if h1 := firstMarkdownH1(body); h1 != "Fix the flaky scribe" {
		t.Errorf("H1 = %q, want the request's first line", h1)
	}
	if got := fallbackTurnMemory("request", ""); !strings.Contains(got, "(the turn recorded no final response)") {
		t.Errorf("empty response should say so:\n%s", got)
	}
}

// A turn whose synthesis fails on every attempt must still leave a memory file:
// the request and the final response, without the digest's tool inputs.
func TestWriteTurnMemoryWritesAFallbackFileWhenSynthesisFails(t *testing.T) {
	defer collapseSynthBackoff(t)()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	store := session.NewStore(database)
	dir := t.TempDir()
	p := &scribeScriptProvider{failures: 99, status: http.StatusInternalServerError}
	lr := &LoopRunner{
		Store: store, Bus: bus.New(64), Dir: dir,
		MemFiles: memfile.NewStore(database), MemBarrier: memfile.NewManager(),
	}
	sess := &session.Session{
		ID: session.NewSessionID(), ProjectID: dir, Directory: dir,
		Title: "scribe", Model: "mock-model", SessionType: "build",
		CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	addMessage := func(role session.MessageRole, text string) {
		info := &session.MessageInfo{ID: session.NewMessageID(), SessionID: sess.ID, Role: role, CreatedAt: session.Now()}
		if err := store.CreateMessage(info); err != nil {
			t.Fatalf("create %s message: %v", role, err)
		}
		data, _ := json.Marshal(session.TextPartData{Text: text})
		if err := store.CreatePart(&session.Part{
			ID: session.NewPartID(), MessageID: info.ID, SessionID: sess.ID,
			Type: session.PartText, Data: data, CreatedAt: session.Now(), UpdatedAt: session.Now(),
		}); err != nil {
			t.Fatalf("create %s part: %v", role, err)
		}
	}
	addMessage(session.RoleUser, "Why does the scribe drop turns?")
	addMessage(session.RoleAssistant, "The gateway 500s on the turn-end burst; the scribe now retries.")

	msgs, idx, text, digest := turnWriteArgs(t, store, sess.ID, "")
	rem := newTurnRememberer(lr, sess.ID)
	lr.writeTurnMemory(context.Background(), sess.ID, sess, p, "mock-model", msgs, idx, text, digest, rem)
	lr.MemBarrier.Wait(context.Background(), project.Resolve(dir))

	entries, err := os.ReadDir(memfile.MemoryDir(dir))
	if err != nil {
		t.Fatalf("read memory dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("memory files = %d, want the fallback file", len(entries))
	}
	raw, err := os.ReadFile(filepath.Join(memfile.MemoryDir(dir), entries[0].Name()))
	if err != nil {
		t.Fatalf("read memory file: %v", err)
	}
	body := string(raw)
	for _, want := range []string{
		"# Why does the scribe drop turns?",
		"## Request",
		"## Response",
		"The gateway 500s on the turn-end burst; the scribe now retries.",
		"Memory synthesis was unavailable",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("memory file is missing %q:\n%s", want, body)
		}
	}
	if atomic.LoadInt32(&p.calls) != synthMaxAttempts {
		t.Errorf("scribe calls = %d, want %d retries before the fallback", p.calls, synthMaxAttempts)
	}
}
