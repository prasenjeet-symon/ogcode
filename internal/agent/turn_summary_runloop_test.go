package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/memfile"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// stepLimitProvider always emits a tool call on the main loop (so the turn does
// real work and never reaches a natural finish), and returns a summary line for
// the synthesis call. It drives RunLoop to a step_limit exit.
type stepLimitProvider struct {
	mu           sync.Mutex
	summaryCalls int
}

func (m *stepLimitProvider) ID() string { return "mock" }
func (m *stepLimitProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}

func (m *stepLimitProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	isSummary := false
	for _, s := range req.System {
		if strings.Contains(s, "summarizing one completed turn") {
			isSummary = true
			break
		}
	}
	ch := make(chan provider.StreamEvent, 8)
	go func() {
		defer close(ch)
		if isSummary {
			m.mu.Lock()
			m.summaryCalls++
			m.mu.Unlock()
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: `{"summary":"Interrupted mid-edit.","briefing":""}`}
			fr := "stop"
			ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
			return
		}
		callID := "call_1"
		ch <- provider.StreamEvent{Type: provider.EventToolCallStart, ToolCallID: callID, ToolName: "grep"}
		ch <- provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCallID: callID, ToolInput: []byte(`{}`)}
		ch <- provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCallID: callID}
		fr := "tool_use"
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	}()
	return ch, nil
}

// #1 at the RunLoop level — a turn that ends on step_limit (not a clean finish)
// still did work, so finishTurn must write a summary for it on the way out, and
// RunLoop must not crash doing so. The existing wait-test covers the clean exit
// through finishTurn; this covers the non-clean one.
func TestRunLoop_StepLimitExitWritesSummary(t *testing.T) {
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
	reg := provider.NewRegistry()
	mock := &stepLimitProvider{}
	reg.Register(mock)
	tools := tool.NewRegistry()
	tools.Register(noopGrepTool{})

	dir := t.TempDir()
	lr := &LoopRunner{
		Store: store, Bus: bus.New(64), Registry: reg, Tools: tools,
		Dir: dir, MaxSteps: 1,
		MemFiles: memfile.NewStore(database), MemBarrier: memfile.NewManager(), TurnMemory: true, TurnSummary: true,
	}
	sess := &session.Session{
		ID: session.NewSessionID(), Directory: dir,
		Title: "t", Model: "mock-model", SessionType: "build",
		CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}

	um := &session.MessageInfo{ID: session.NewMessageID(), SessionID: sess.ID, Role: session.RoleUser, CreatedAt: session.Now()}
	if err := store.CreateMessage(um); err != nil {
		t.Fatalf("create user msg: %v", err)
	}
	td, _ := json.Marshal(session.TextPartData{Text: "do a lot of work"})
	if err := store.CreatePart(&session.Part{
		ID: session.NewPartID(), MessageID: um.ID, SessionID: sess.ID,
		Type: session.PartText, Data: td, CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}); err != nil {
		t.Fatalf("create user part: %v", err)
	}

	// RunLoop must return nil on step_limit (the turn stays continuable) and must
	// not panic while finishTurn runs in a defer.
	if err := lr.RunLoop(context.Background(), sess.ID, "build", 0, 0); err != nil {
		t.Fatalf("RunLoop on step_limit should return nil, got %v", err)
	}

	// finishTurn ran on the step_limit exit: wait for the detached summary and
	// assert the row exists.
	waitTurnSummary(context.Background(), sess.ID)
	deadline := time.Now().Add(5 * time.Second)
	var summaries []*session.TurnSummary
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
		t.Fatalf("turn summaries = %d, want 1 (step_limit turn must be summarized via finishTurn)", len(summaries))
	}

	mock.mu.Lock()
	calls := mock.summaryCalls
	mock.mu.Unlock()
	if calls < 1 {
		t.Errorf("summary synthesis was never called on the step_limit exit")
	}
}

// Continuity must not depend on the markdown memory corpus: with the memory
// gate off (TurnMemory false, MemFiles nil, i.e. OGCODE_TURN_MEMORY=0) a turn
// still stores its summary row for the next turn.
func TestRunLoop_SummarySurvivesMemoryBeingOff(t *testing.T) {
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
	reg := provider.NewRegistry()
	mock := &stepLimitProvider{}
	reg.Register(mock)
	tools := tool.NewRegistry()
	tools.Register(noopGrepTool{})

	dir := t.TempDir()
	lr := &LoopRunner{
		Store: store, Bus: bus.New(64), Registry: reg, Tools: tools,
		Dir: dir, MaxSteps: 1,
		// Memory corpus off, continuity on.
		TurnMemory: false, MemFiles: nil, TurnSummary: true,
	}
	sess := &session.Session{
		ID: session.NewSessionID(), Directory: dir,
		Title: "t", Model: "mock-model", SessionType: "build",
		CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}

	um := &session.MessageInfo{ID: session.NewMessageID(), SessionID: sess.ID, Role: session.RoleUser, CreatedAt: session.Now()}
	if err := store.CreateMessage(um); err != nil {
		t.Fatalf("create user msg: %v", err)
	}
	td, _ := json.Marshal(session.TextPartData{Text: "do a lot of work"})
	if err := store.CreatePart(&session.Part{
		ID: session.NewPartID(), MessageID: um.ID, SessionID: sess.ID,
		Type: session.PartText, Data: td, CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}); err != nil {
		t.Fatalf("create user part: %v", err)
	}

	if err := lr.RunLoop(context.Background(), sess.ID, "build", 0, 0); err != nil {
		t.Fatalf("RunLoop: %v", err)
	}
	waitTurnSummary(context.Background(), sess.ID)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		summaries, err := store.RecentTurnSummaries(sess.ID, 5)
		if err != nil {
			t.Fatalf("recent turn summaries: %v", err)
		}
		if len(summaries) == 1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no summary row was stored with the memory corpus off")
}
