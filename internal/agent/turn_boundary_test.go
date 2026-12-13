package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/memfile"
	"github.com/prasenjeet-symon/ogcode/internal/project"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// The turn-end writers must describe the turn that just ended, and the request
// they name must be ITS request. A new prompt can be stored while the turn is
// still unwinding (a send starts a new turn and cancels the running loop), so
// "the last user message in the window" is the wrong question — turnRequest
// scopes the scan to the message that started the turn.
func TestTurnRequestScopesToTheTurnsTrigger(t *testing.T) {
	messages := []*session.MessageWithParts{
		userRow("the real request"),
		assistantToolRow("read", `{"path":"a.go"}`),
		assistantTextRow("done"),
		userRow("the next prompt"),
	}
	messages[0].Info.ID = "m1"
	messages[3].Info.ID = "m4"

	idx, text, scoped := turnRequest(messages, "m1")
	if !scoped {
		t.Fatal("the trigger message is in the slice; scoped must be true")
	}
	if idx != 0 || text != "the real request" {
		t.Errorf("turnRequest = (%d, %q), want the turn's own request (0, %q)", idx, text, "the real request")
	}

	// No trigger recorded (a caller from before the boundary was captured): the
	// historical last-request answer is unchanged.
	idx, text, scoped = turnRequest(messages, "")
	if !scoped || idx != 3 || text != "the next prompt" {
		t.Errorf("turnRequest(no trigger) = (%d, %q, %v), want (3, %q, true)", idx, text, scoped, "the next prompt")
	}

	// A turn that outgrew the load window: the trigger is gone, and the caller
	// must be told so it can use the request captured at turn start instead of
	// silently picking a request from a later turn.
	idx, text, scoped = turnRequest(messages, "m0-gone")
	if scoped || idx != -1 || text != "" {
		t.Errorf("turnRequest(missing trigger) = (%d, %q, %v), want (-1, \"\", false)", idx, text, scoped)
	}
}

// supersedeOnTurnProvider answers the main loop with a final text reply, and
// (once) stores a new user prompt first — what the server does when a prompt
// arrives while a turn is running: it writes the message then cancels the loop.
// It answers the summary synthesis with JSON.
type supersedeOnTurnProvider struct {
	store  *session.Store
	sessID session.SessionID
	once   sync.Once
}

func (p *supersedeOnTurnProvider) ID() string { return "mock" }
func (p *supersedeOnTurnProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}

func (p *supersedeOnTurnProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 8)
	go func() {
		defer close(ch)
		for _, s := range req.System {
			if strings.Contains(s, "summarizing one completed turn") {
				ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: `{"summary":"Did the work.","briefing":""}`}
				fr := "stop"
				ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
				return
			}
		}
		// The superseding prompt lands while this turn is still streaming.
		p.once.Do(func() {
			msg := &session.MessageInfo{ID: session.NewMessageID(), SessionID: p.sessID, Role: session.RoleUser, CreatedAt: session.Now()}
			if err := p.store.CreateMessage(msg); err != nil {
				return
			}
			data, _ := json.Marshal(session.TextPartData{Text: "the next prompt"})
			_ = p.store.CreatePart(&session.Part{
				ID: session.NewPartID(), MessageID: msg.ID, SessionID: p.sessID,
				Type: session.PartText, Data: data, CreatedAt: session.Now(), UpdatedAt: session.Now(),
			})
		})
		ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: "Done."}
		fr := "stop"
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	}()
	return ch, nil
}

// A prompt that supersedes a running turn is still in the transcript when the
// turn's finishTurn runs. The turn that just ended must be summarized as its OWN
// request — the old "last user message" scan took the new prompt as the request,
// found the digest empty, and (when the new prompt was the last message) skipped
// the record altogether.
func TestRunLoop_SupersedingPromptDoesNotStealTheTurnRecord(t *testing.T) {
	defer collapseSynthBackoff(t)()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	if err := session.SetModelCapability(database, &session.ModelCapability{
		ImagesProbed: true,
		ModelID:      "mock-model", SupportsImages: false, ProbedAt: session.Now(),
	}); err != nil {
		t.Fatalf("set capability: %v", err)
	}

	store := session.NewStore(database)
	mock := &supersedeOnTurnProvider{store: store}
	reg := provider.NewRegistry()
	reg.Register(mock)

	dir := t.TempDir()
	lr := &LoopRunner{
		Store: store, Bus: bus.New(64), Registry: reg, Tools: tool.NewRegistry(),
		Dir: dir, TurnSummary: true,
	}
	sess := &session.Session{
		ID: session.NewSessionID(), Directory: dir,
		Title: "t", Model: "mock-model", SessionType: "build",
		CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	mock.sessID = sess.ID
	addMsg(t, store, sess.ID, session.RoleUser, digestTextPart("the real request"))

	if err := lr.RunLoop(context.Background(), sess.ID, "build", 0, 0); err != nil {
		t.Fatalf("RunLoop: %v", err)
	}
	waitTurnSummary(context.Background(), sess.ID)

	var summaries []*session.TurnSummary
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		summaries, err = store.RecentTurnSummaries(sess.ID, 5)
		if err != nil {
			t.Fatalf("recent turn summaries: %v", err)
		}
		if len(summaries) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(summaries) != 1 {
		t.Fatalf("turn summaries = %d, want 1 (the finished turn must be recorded even though a new prompt arrived)", len(summaries))
	}
	if got := summaries[0].UserText; got != "the real request" {
		t.Errorf("stored user_text = %q, want the turn's own request (not the superseding prompt)", got)
	}
}

// cutShortProvider answers synthesis with text that the provider cuts at its
// output cap (finishLength), or with a stream that closes without any finish
// signal — both mean the reply may be a prefix.
type cutShortProvider struct {
	text         string
	finishLength bool
}

func (p *cutShortProvider) ID() string { return "mock" }
func (p *cutShortProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}

func (p *cutShortProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 2)
	ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: p.text}
	if p.finishLength {
		fr := "length"
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	}
	close(ch)
	return ch, nil
}

// A synthesis reply that stopped before the end of the turn must not be stored
// as the memory file: it usually ends before the outcome, which is the part a
// later reader needs. The request+response fallback is the complete record.
func TestWriteTurnMemoryFallsBackWhenSynthesisIsCutShort(t *testing.T) {
	cases := []struct {
		name     string
		provider *cutShortProvider
	}{
		{name: "output cap", provider: &cutShortProvider{text: "# Half a memory\n\nThe agent started", finishLength: true}},
		{name: "no finish signal", provider: &cutShortProvider{text: "# Half a memory\n\nThe agent started"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer collapseSynthBackoff(t)()
			lr, sess := scribeRunner(t)
			msgs, idx, text, digest := turnWriteArgs(t, lr.Store, sess.ID, "")
			rem := newTurnRememberer(lr, sess.ID)
			lr.writeTurnMemory(context.Background(), sess.ID, sess, tc.provider, "mock-model", msgs, idx, text, digest, rem)
			lr.MemBarrier.Wait(context.Background(), project.Resolve(lr.Dir))

			entries, err := os.ReadDir(memfile.MemoryDir(lr.Dir))
			if err != nil {
				t.Fatalf("read memory dir: %v", err)
			}
			if len(entries) != 1 {
				t.Fatalf("memory files = %d, want 1", len(entries))
			}
			raw, err := os.ReadFile(filepath.Join(memfile.MemoryDir(lr.Dir), entries[0].Name()))
			if err != nil {
				t.Fatalf("read memory file: %v", err)
			}
			body := string(raw)
			if !strings.Contains(body, "Memory synthesis was unavailable") {
				t.Errorf("memory file is not the complete fallback:\n%s", body)
			}
			if strings.Contains(body, "The agent started") {
				t.Errorf("the cut-off synthesis was stored as the memory file:\n%s", body)
			}
			if !strings.Contains(body, "Refactor the auth module") {
				t.Errorf("memory file lost the request:\n%s", body)
			}
		})
	}
}

// A model with its own small output ceiling rejects a request that asks for
// more, so the summary budget must fit the ceiling the registry knows. Without
// this, every turn on such a model stored the fallback and never a synthesis.
func TestWriteTurnSummaryFitsTheBudgetToTheModelCeiling(t *testing.T) {
	defer collapseSynthBackoff(t)()
	lr, sess := scribeRunner(t)
	p := &recordingProvider{text: `{"summary":"Did the work.","briefing":""}`}
	reg := provider.NewRegistry()
	reg.Register(p)
	reg.RegisterCustomModelInfo("mock-model", provider.CustomModelInfo{ProviderID: "mock", MaxOutputTokens: 1024})
	lr.Registry = reg

	msgs, idx, text, digest := turnWriteArgs(t, lr.Store, sess.ID, "")
	rem := newTurnRememberer(lr, sess.ID)
	lr.writeTurnSummary(context.Background(), sess.ID, p, "mock-model", msgs, idx, text, digest, rem)
	waitTurnSummary(context.Background(), sess.ID)

	if got := p.last().MaxTokens; got != 1024 {
		t.Errorf("summary MaxTokens = %d, want the model's 1024 ceiling", got)
	}
	summaries, err := lr.Store.RecentTurnSummaries(sess.ID, 5)
	if err != nil {
		t.Fatalf("recent turn summaries: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("turn summaries = %d, want 1", len(summaries))
	}
}
