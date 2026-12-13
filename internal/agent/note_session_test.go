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
	"github.com/prasenjeet-symon/ogcode/internal/note"
	"github.com/prasenjeet-symon/ogcode/internal/permission"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// noteScriptProvider answers every call with a fixed markdown body, so a
// RunNoteSession test drives the real loop (prompt assembly, note
// finalizer, store write) without a live model.

// noteBlockingProvider holds its stream open until released, so a test can
// prove StartNoteSession returns while the note loop is still mid-flight —
// the asynchronous contract, not just its wording. entered is closed on
// the first StreamChat so the test knows the detached loop is truly inside
// the provider before it asserts the starter already returned.
type noteBlockingProvider struct {
	body    string
	release chan struct{}
	entered chan struct{}
	once    sync.Once
}

func (p *noteBlockingProvider) ID() string { return "mock" }
func (p *noteBlockingProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}
func (p *noteBlockingProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	p.once.Do(func() { close(p.entered) })
	ch := make(chan provider.StreamEvent, 4)
	go func() {
		defer close(ch)
		select {
		case <-p.release:
		case <-ctx.Done():
			return
		}
		ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: p.body}
		fr := "stop"
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	}()
	return ch, nil
}

type noteScriptProvider struct{ body string }

func (p noteScriptProvider) ID() string { return "mock" }
func (p noteScriptProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}
func (p noteScriptProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 4)
	go func() {
		defer close(ch)
		ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: p.body}
		fr := "stop"
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	}()
	return ch, nil
}

func noteSessionRunner(t *testing.T) (*LoopRunner, *note.Store, string) {
	return noteSessionRunnerWith(t, noteScriptProvider{body: "# Auth middleware\n\nTokens are checked in `auth.go`.\n"})
}

func noteSessionRunnerWith(t *testing.T, p provider.Provider) (*LoopRunner, *note.Store, string) {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := session.SetModelCapability(database, &session.ModelCapability{ImagesProbed: true, ModelID: "mock-model", SupportsImages: false, ProbedAt: session.Now()}); err != nil {
		t.Fatalf("set capability: %v", err)
	}
	store := session.NewStore(database)
	noteStore := note.NewStore(database)
	reg := provider.NewRegistry()
	reg.Register(p)
	dir := t.TempDir()
	lr := &LoopRunner{
		Store:     store,
		Bus:       bus.New(64),
		Registry:  reg,
		Tools:     tool.NewRegistry(),
		Dir:       dir,
		MaxSteps:  20,
		NoteStore: noteStore,
	}
	return lr, noteStore, dir
}

// TestRunNoteSession_PersistsWikiPage drives RunNoteSession end-to-end: the
// NoteAgent's markdown lands in the note row AND the .ogcode/notes/<id>.md
// file, the session persists (unlike a task child's), and the result the
// main agent gets back is the confirmation, not the document.
func TestRunNoteSession_PersistsWikiPage(t *testing.T) {
	lr, noteStore, dir := noteSessionRunner(t)

	type res struct {
		out tool.NoteResult
		err error
	}
	done := make(chan res, 1)
	go func() {
		out, err := lr.RunNoteSession(context.Background(), "document the auth middleware", dir, "mock-model", "")
		done <- res{out, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("RunNoteSession: %v", r.err)
		}
		if r.out.NoteID == "" || r.out.Title != "Auth middleware" || r.out.Status != note.StatusDone {
			t.Errorf("result = %+v, want a done note titled from its H1", r.out)
		}
		wantPath := filepath.Join(dir, ".ogcode", "notes", r.out.NoteID+".md")
		if r.out.Path != wantPath {
			t.Errorf("path = %q, want %q", r.out.Path, wantPath)
		}
		body, err := os.ReadFile(wantPath)
		if err != nil {
			t.Fatalf("read note file: %v", err)
		}
		if !strings.Contains(string(body), "Tokens are checked") {
			t.Errorf("file body = %q, want the agent's markdown", body)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("RunNoteSession did not complete in time")
	}

	// The session and note persist — they are the deliverable, unlike a
	// task child's ephemeral session.
	// lr.Store.List filters housekeeping session types (note included) out
	// of the sidebar list, so read the row back directly.
	notes0, err := lr.NoteStore.List(dir)
	if err != nil || len(notes0) != 1 {
		t.Fatalf("pre-check notes: %v (err %v)", len(notes0), err)
	}
	savedSess, err := lr.Store.Get(session.SessionID(notes0[0].SessionID))
	if err != nil || savedSess == nil || savedSess.SessionType != "note" {
		t.Errorf("saved session = %+v (err %v), want the persisted note session", savedSess, err)
	}
	notes, err := noteStore.List(dir)
	if err != nil || len(notes) != 1 {
		t.Errorf("notes = %d (err %v), want 1", len(notes), err)
	}
}

// TestStartNoteSession_ReturnsWhileLoopRuns pins the asynchronous
// contract end to end: with the provider blocked mid-stream, the starter
// must already have returned the generating note (and the row must read
// "generating"), and only after the provider is released does the page
// land — via WaitPendingNotes, the drain a headless caller relies on.
func TestStartNoteSession_ReturnsWhileLoopRuns(t *testing.T) {
	p := &noteBlockingProvider{
		body:    "# Auth middleware\n\nTokens are checked in `auth.go`.\n",
		release: make(chan struct{}),
		entered: make(chan struct{}),
	}
	lr, noteStore, dir := noteSessionRunnerWith(t, p)

	started, err := lr.StartNoteSession(context.Background(), "document the auth middleware", dir, "mock-model", "")
	if err != nil {
		t.Fatalf("StartNoteSession: %v", err)
	}
	if started.NoteID == "" || started.Status != note.StatusGenerating {
		t.Errorf("started = %+v, want a generating note with an id", started)
	}
	if wantPath := filepath.Join(dir, ".ogcode", "notes", started.NoteID+".md"); started.Path != wantPath {
		t.Errorf("path = %q, want %q", started.Path, wantPath)
	}

	// The detached loop must actually be inside the (blocked) provider:
	// proof the starter returned while the loop runs, not before it began.
	select {
	case <-p.entered:
	case <-time.After(15 * time.Second):
		t.Fatal("detached note loop never reached the provider")
	}
	mid, err := noteStore.Get(started.NoteID)
	if err != nil || mid == nil || mid.Status != note.StatusGenerating {
		t.Errorf("mid-flight note = %+v (err %v), want status generating", mid, err)
	}

	close(p.release)
	lr.WaitPendingNotes()

	saved, err := noteStore.Get(started.NoteID)
	if err != nil || saved == nil {
		t.Fatalf("load finished note: %v (note %v)", err, saved)
	}
	if saved.Status != note.StatusDone || !strings.Contains(saved.Content, "Tokens are checked") {
		t.Errorf("finished note = status %q content %q, want done with the agent's markdown", saved.Status, saved.Content)
	}
	if _, err := os.Stat(filepath.Join(dir, ".ogcode", "notes", started.NoteID+".md")); err != nil {
		t.Errorf("note file missing after drain: %v", err)
	}
}

// TestBuildAgent_CanDelegateToNoteAgent pins the activation: the Build
// agent holds create_note (the main agent can call the NoteAgent), while
// the NoteAgent and the read-only sub-agent do not — a note must never
// recurse into writing another note, and a delegated investigation must
// not spawn wiki pages behind the caller's back.
func TestBuildAgent_CanDelegateToNoteAgent(t *testing.T) {
	if !BuildAgent.HasTool("create_note") {
		t.Error("BuildAgent must hold create_note so the main agent can delegate to the NoteAgent")
	}
	for _, a := range []Agent{NoteAgent, SubagentAgent, IndexAgent, MemoryRecallAgent} {
		if a.HasTool("create_note") {
			t.Errorf("%s must NOT hold create_note (no note recursion, no surprise delegation)", a.ID)
		}
	}
	if got := GetAgent("note"); got.ID != "note" {
		t.Errorf("GetAgent(\"note\").ID = %q, want note", got.ID)
	}
}

// TestProjectNotesPrompt_TeachesCreateNoteToHolders pins the prompt half of
// the activation: the writable agent that holds create_note is told to use
// it (and told the directory is still read-only to it directly), while
// agents without the tool never see the name.
func TestProjectNotesPrompt_TeachesCreateNoteToHolders(t *testing.T) {
	withTool := projectNotesPromptFor(true, true)
	if !strings.Contains(withTool, "create_note") {
		t.Error("holders of create_note must be taught the tool in the project-notes section")
	}
	// And taught its ASYNCHRONOUS shape: returns at once with a generating
	// note, contents never handed back, never wait or poll.
	for _, want := range []string{"ASYNCHRONOUS", "returns at once", "still being written", "never handed back", "never wait for it, poll", "arrives on the wire on demand", "plan step or a", "skill_mcp_tool_matcher"} {
		if !strings.Contains(withTool, want) {
			t.Errorf("create_note teach lacks %q (the async contract): %q", want, withTool)
		}
	}
	if strings.Contains(withTool, "hands back a confirmation") {
		t.Errorf("create_note teach still describes the old synchronous confirmation: %q", withTool)
	}
	if !strings.Contains(withTool, "never create, modify or delete one") {
		t.Error("the direct-write restriction must survive beside the tool teach")
	}
	without := projectNotesPromptFor(true, false)
	if strings.Contains(without, "create_note") {
		t.Error("agents without create_note must not be told to call it")
	}
	if strings.Contains(projectNotesPromptFor(false, true), "create_note") {
		t.Error("a read-only agent must not be taught create_note even if the flag is set")
	}

	// And through the assembled prompt: Build (holds the tool) sees it,
	// the NoteAgent itself never does.
	build := buildSystemPromptForFamily(BuildAgent, "/tmp/proj", false, memoryFiles{}, 0, 0, "")
	if !strings.Contains(build, "create_note") {
		t.Error("Build prompt must teach create_note")
	}
	if !strings.Contains(build, "ASYNCHRONOUS") {
		t.Error("Build prompt must teach that create_note is asynchronous")
	}
	noteP := buildSystemPromptForFamily(NoteAgent, "/tmp/proj", false, memoryFiles{}, 0, 0, "")
	if strings.Contains(noteP, "create_note") {
		t.Error("NoteAgent prompt must not name create_note (it cannot call it)")
	}
}

// noteDenyProvider scripts one bash tool call, so a note-child permission
// test can prove the child's deny fired (or did not) through the real loop.
type noteDenyProvider struct{ ran *bool }

func (p noteDenyProvider) ID() string { return "mock" }
func (p noteDenyProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}
func (p noteDenyProvider) StreamChat(_ context.Context, _ provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 8)
	go func() {
		defer close(ch)
		ch <- provider.StreamEvent{Type: provider.EventToolCallStart, ToolCallID: "call_1", ToolName: "bash"}
		ch <- provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCallID: "call_1", ToolInput: json.RawMessage(`{"command":"echo hi"}`)}
		ch <- provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCallID: "call_1"}
		fr := "tool_use"
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	}()
	return ch, nil
}

// A headless run's create_note child must inherit the permission gate
// (audit #2 #2): StartNoteSession used to nil Permissions and run on a
// Background ctx, so a stored Deny — or the Ask posture — was escapable by
// delegating: the main agent's bash denied, its note child's ran. Driven
// through the real loop with a scripted bash call.
func TestStartNoteSession_HeadlessChildInheritsGate(t *testing.T) {
	ran := false
	lr, noteStore, dir := noteSessionRunnerWith(t, noteDenyProvider{})
	perm := permission.NewManager(permission.NewStore(nil))
	lr.Permissions = perm
	tools := tool.NewRegistry()
	tools.Register(headlessProbeTool{ran: &ran})
	lr.Tools = tools
	// The child session the loop creates must resolve Ask (its own row has
	// no Permission stamped, so requestPermissionHeadless denies) — and a
	// stored Deny on that fresh session id is impractical to pre-seed, so
	// the Ask-denies path is what this pins. The manager must reach the
	// child for the gate to fire at all.
	ctx := WithHeadlessPermissions(WithHeadlessPrompt(context.Background()))
	started, err := lr.StartNoteSession(ctx, "document permissions", dir, "mock-model", "")
	if err != nil {
		t.Fatalf("StartNoteSession: %v", err)
	}
	lr.WaitPendingNotes()
	if ran {
		t.Fatal("note child's bash ran despite the headless gate (delegation escape)")
	}
	saved, err := noteStore.Get(started.NoteID)
	if err != nil || saved == nil {
		t.Fatalf("load note: %v (note %v)", err, saved)
	}
	if saved.Status != note.StatusDone {
		t.Errorf("note status = %q, want done (the loop completes; only the call was denied)", saved.Status)
	}
	if pending := perm.PendingForSession(saved.SessionID); len(pending) != 0 {
		t.Fatalf("headless child raised a pending prompt: %+v", pending)
	}
}

// Interactively the note child keeps today's posture: Permissions nil'd,
// no headless markers — the gate never fires and the call runs.
func TestStartNoteSession_InteractiveChildStaysUngated(t *testing.T) {
	ran := false
	lr, _, dir := noteSessionRunnerWith(t, noteDenyProvider{})
	lr.Permissions = permission.NewManager(permission.NewStore(nil))
	tools := tool.NewRegistry()
	tools.Register(headlessProbeTool{ran: &ran})
	lr.Tools = tools
	if _, err := lr.StartNoteSession(context.Background(), "document permissions", dir, "mock-model", ""); err != nil {
		t.Fatalf("StartNoteSession: %v", err)
	}
	lr.WaitPendingNotes()
	if !ran {
		t.Fatal("interactive note child's bash did not run (posture changed)")
	}
}

// TestNoteAgent_SystemPrompt_FramesAsyncContract pins the NoteAgent's own
// framing: it must know it runs unsupervised in the background with no
// reader waiting on its reply — otherwise it may hedge, ask, or end with a
// status update instead of the finished page nobody will prompt it for.
func TestNoteAgent_SystemPrompt_FramesAsyncContract(t *testing.T) {
	for _, want := range []string{
		"ASYNCHRONOUS agent",
		"started you in the background",
		"not waiting for your answer",
		"will never read your reply",
		"no second pass",
		"completely autonomously",
		"never a status update",
	} {
		if !strings.Contains(NoteAgent.System, want) {
			t.Errorf("NoteAgent.System lacks %q (the async framing)", want)
		}
	}
}
