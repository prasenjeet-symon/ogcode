package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

const e2eSummary = "Task: wire the refresh path. Established that middleware/auth.go:40-120 holds " +
	"the token check and that the session store needs no change. Ruled out touching the store. " +
	"Remaining: write the refresh handler and its test."

// compactionScriptProvider drives a fixed four-step turn: two ordinary tool
// rounds, then a compact_context call, then a final text answer. It records the
// messages of every request so the test can compare the request made before the
// compaction with the one made after it.
type compactionScriptProvider struct {
	mu       sync.Mutex
	summary  string
	calls    int
	messages [][]provider.ModelMessage
	tools    [][]string
	systems  [][]string
}

func (m *compactionScriptProvider) ID() string { return "mock" }
func (m *compactionScriptProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}

func (m *compactionScriptProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	m.mu.Lock()
	m.calls++
	call := m.calls
	snapshot := make([]provider.ModelMessage, len(req.Messages))
	copy(snapshot, req.Messages)
	m.messages = append(m.messages, snapshot)
	names := make([]string, 0, len(req.Tools))
	for _, td := range req.Tools {
		names = append(names, td.Name)
	}
	m.tools = append(m.tools, names)
	m.systems = append(m.systems, append([]string{}, req.System...))
	m.mu.Unlock()

	ch := make(chan provider.StreamEvent, 8)
	go func() {
		defer close(ch)
		emit := func(name string, input string) {
			callID := fmt.Sprintf("call_%d", call)
			ch <- provider.StreamEvent{Type: provider.EventToolCallStart, ToolCallID: callID, ToolName: name}
			ch <- provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCallID: callID, ToolInput: []byte(input)}
			ch <- provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCallID: callID}
			fr := "tool_use"
			ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
		}
		switch call {
		case 1, 2:
			emit("grep", `{}`)
		case 3:
			args, _ := json.Marshal(map[string]string{"summary": m.summary})
			emit("compact_context", string(args))
		default:
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: "done"}
			fr := "stop"
			ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
		}
	}()
	return ch, nil
}

func TestRunLoop_CompactContextNarrowsTheNextRequest(t *testing.T) {
	t.Setenv(compactContextEnv, "true")
	reqs, toolLists := runCompactionScript(t)

	if len(reqs) != 4 {
		t.Fatalf("expected 4 provider calls, got %d", len(reqs))
	}

	// The tool must actually have been offered, or the whole turn proves nothing.
	if !containsString(toolLists[0], "compact_context") {
		t.Fatalf("compact_context was not offered; tools were %v", toolLists[0])
	}

	before, after := reqs[2], reqs[3]

	// The compact_context call must have actually RUN. executeTool applies the
	// agent's tool list as an allowlist, so a dynamically-offered tool that is
	// not in that list is rejected — the call appears to succeed while nothing
	// happens. Its tool_result carries the refusal text when that occurs.
	if refusal := toolResultText(reqs[3], "call_3"); strings.Contains(refusal, "not available") {
		t.Fatalf("compact_context was offered but rejected at execution: %q", refusal)
	}

	// Before compacting, the two earlier grep rounds are in the request.
	if got := len(toolUseIDs(before)); got != 2 {
		t.Fatalf("pre-compaction request should carry 2 tool_use blocks, got %d", got)
	}

	// After compacting: with only two folded steps before the call, both are
	// the newest-steps tail and stay verbatim after the summary (the tail
	// feature). Nothing before them exists to drop, so the watermark sits at
	// the first step and the summary covers... nothing yet — but the request
	// must still be structurally valid and carry the summary (asserted
	// below). The dropping half of the contract (oldest step gone, newest
	// kept) is pinned by TestRunLoop_CompactContextKeepsTheNewestStepsVerbatim
	// on a longer script.
	uses := toolUseIDs(after)
	for _, kept := range []string{"call_1", "call_2"} {
		if !containsString(uses, kept) {
			t.Errorf("kept-tail call %s was dropped; uses=%v", kept, uses)
		}
	}
	if !containsString(uses, "call_3") {
		t.Error("the compact_context call itself was dropped; its tool_result is now orphaned")
	}

	// Structural validity: the request must open with a user turn and pair every
	// tool_use with its tool_result, or a real provider rejects it outright.
	if after[0].Role != "user" {
		t.Errorf("post-compaction request opens with role %q, want user", after[0].Role)
	}
	var lead string
	if err := json.Unmarshal(after[0].Content, &lead); err != nil {
		t.Fatalf("leading message content is not a JSON string: %v", err)
	}
	if !strings.Contains(lead, "do the task") {
		t.Errorf("the user's original turn prompt was lost during compaction; leading message was:\n%s", lead)
	}
	if !strings.Contains(lead, e2eSummary) {
		t.Error("the agent's summary is missing from the narrowed request")
	}
	if strings.Index(lead, "do the task") > strings.Index(lead, e2eSummary) {
		t.Errorf("original user prompt should precede the compaction summary; got:\n%s", lead)
	}
	results := toolResultIDs(after)
	for _, id := range uses {
		if !results[id] {
			t.Errorf("tool_use %q has no tool_result in the post-compaction request", id)
		}
	}

}

// tailScriptProvider drives a longer turn than compactionScriptProvider:
// four ordinary grep rounds, then compact_context, then a final answer. The
// four folded steps before the call exceed the newest-3-steps tail, so
// call_2..call_4 must survive verbatim while call_1 (the oldest) is covered
// by the summary and dropped.
type tailScriptProvider struct {
	mu       sync.Mutex
	summary  string
	window   int
	calls    int
	messages [][]provider.ModelMessage
}

func (m *tailScriptProvider) ID() string { return "mock" }
func (m *tailScriptProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock", ContextWindow: m.window}}
}

func (m *tailScriptProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	m.mu.Lock()
	m.calls++
	call := m.calls
	snapshot := make([]provider.ModelMessage, len(req.Messages))
	copy(snapshot, req.Messages)
	m.messages = append(m.messages, snapshot)
	m.mu.Unlock()

	ch := make(chan provider.StreamEvent, 8)
	go func() {
		defer close(ch)
		emit := func(name string, input string) {
			callID := fmt.Sprintf("call_%d", call)
			ch <- provider.StreamEvent{Type: provider.EventToolCallStart, ToolCallID: callID, ToolName: name}
			ch <- provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCallID: callID, ToolInput: []byte(input)}
			ch <- provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCallID: callID}
			fr := "tool_use"
			ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
		}
		switch call {
		case 1, 2, 3, 4:
			emit("grep", `{}`)
		case 5:
			args, _ := json.Marshal(map[string]string{"summary": m.summary})
			emit("compact_context", string(args))
		default:
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: "done"}
			fr := "stop"
			ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
		}
	}()
	return ch, nil
}

func TestRunLoop_CompactContextKeepsTheNewestStepsVerbatim(t *testing.T) {
	t.Setenv(compactContextEnv, "true")
	reqs := runTailScript(t, 200000)

	if len(reqs) != 6 {
		t.Fatalf("expected 6 provider calls, got %d", len(reqs))
	}
	after := reqs[5]
	if refusal := toolResultText(after, "call_5"); strings.Contains(refusal, "not available") {
		t.Fatalf("compact_context was offered but rejected at execution: %q", refusal)
	}
	uses := toolUseIDs(after)
	// The kept tail: the three newest folded steps (call_2, call_3, call_4)
	// and the tool_results answering them stay verbatim; the compact_context
	// call itself (call_5) and its result stay too.
	for _, kept := range []string{"call_2", "call_3", "call_4", "call_5"} {
		if !containsString(uses, kept) {
			t.Errorf("kept-tail call %s was dropped; uses=%v", kept, uses)
		}
	}
	// The oldest step is covered by the summary and gone.
	if containsString(uses, "call_1") {
		t.Error("call_1 survived the compaction; the summary did not cover it")
	}
	// Structural validity on the real wire shape, as in the four-step test.
	if after[0].Role != "user" {
		t.Errorf("post-compaction request opens with role %q, want user", after[0].Role)
	}
	var lead string
	if err := json.Unmarshal(after[0].Content, &lead); err != nil {
		t.Fatalf("leading message content is not a JSON string: %v", err)
	}
	if !strings.Contains(lead, "do the task") || !strings.Contains(lead, e2eSummary) {
		t.Errorf("lead lost the prompt or the summary:\n%s", lead)
	}
	results := toolResultIDs(after)
	for _, id := range uses {
		if !results[id] {
			t.Errorf("tool_use %q has no tool_result in the post-compaction request", id)
		}
	}
}

func runTailScript(t *testing.T, window int) [][]provider.ModelMessage {
	t.Helper()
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
	mock := &tailScriptProvider{summary: e2eSummary, window: window}
	reg.Register(mock)
	tools := tool.NewRegistry()
	tools.Register(noopGrepTool{})
	tools.Register(tool.NewUpdateIntentTool())
	tools.Register(tool.NewCompactContextTool())
	lr := &LoopRunner{
		Store: store, Bus: bus.New(64), Registry: reg, Tools: tools,
		Dir: t.TempDir(), MaxSteps: 20,
	}
	sess := &session.Session{
		ID: session.NewSessionID(), Directory: t.TempDir(),
		Title: "t", Model: "mock-model", SessionType: "build",
		CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	userMsg := &session.MessageInfo{ID: session.NewMessageID(), SessionID: sess.ID, Role: session.RoleUser, CreatedAt: session.Now()}
	if err := store.CreateMessage(userMsg); err != nil {
		t.Fatalf("create user msg: %v", err)
	}
	textData, _ := json.Marshal(session.TextPartData{Text: "do the task"})
	if err := store.CreatePart(&session.Part{
		ID: session.NewPartID(), MessageID: userMsg.ID, SessionID: sess.ID,
		Type: session.PartText, Data: textData, CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}); err != nil {
		t.Fatalf("create user part: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- lr.RunLoop(context.Background(), sess.ID, "build", 0, 0) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunLoop returned error: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("RunLoop did not complete in time")
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	return mock.messages
}

func TestRunLoop_RejectedSummaryLeavesContextIntact(t *testing.T) {
	t.Setenv(compactContextEnv, "true")
	// A summary the tool refuses must not move the watermark. Dropping history
	// for a compaction that never happened would truncate the agent mid-turn
	// while it believes nothing changed.
	reqs, toolLists := runCompactionScriptWithSummary(t, "too short")

	if !containsString(toolLists[0], "compact_context") {
		t.Fatalf("compact_context was not offered; tools were %v", toolLists[0])
	}
	last := reqs[len(reqs)-1]
	uses := toolUseIDs(last)
	for _, kept := range []string{"call_1", "call_2"} {
		if !containsString(uses, kept) {
			t.Errorf("%s was dropped after a REJECTED compaction — context truncated for work that never happened", kept)
		}
	}
	var lead string
	if json.Unmarshal(last[0].Content, &lead) == nil && strings.Contains(lead, "compacted to reclaim context") {
		t.Error("a compaction summary was prepended even though the tool rejected it")
	}
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

// runCompactionScript drives a full four-step turn — two tool rounds, a
// compact_context call, then a final answer — and returns the messages and tool
// lists of every request.
func runCompactionScript(t *testing.T) ([][]provider.ModelMessage, [][]string) {
	t.Helper()
	return runCompactionScriptWithSummary(t, e2eSummary)
}

func runCompactionScriptWithSummary(t *testing.T, summary string) ([][]provider.ModelMessage, [][]string) {
	t.Helper()
	return runCompactionScriptFull(t, summary, true, nil)
}

// runCompactionScriptFull additionally controls whether compact_context is
// actually registered, so a test can drive the case where the tool is offered
// but its execution fails. tweak, when non-nil, adjusts the LoopRunner before
// the turn starts; presetSess, when non-nil, adjusts the session row before
// it is created (Shazam mode rides the row, so a test drives it from there).
func runCompactionScriptFull(t *testing.T, summary string, registerTool bool, tweak func(*LoopRunner), presetSess ...func(*session.Session)) ([][]provider.ModelMessage, [][]string) {
	t.Helper()

	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	// Pre-seed so no probe call offsets the request counter.
	if err := session.SetModelCapability(database, &session.ModelCapability{
		ImagesProbed: true,
		ModelID:      "mock-model", SupportsImages: false, ProbedAt: session.Now(),
	}); err != nil {
		t.Fatalf("set capability: %v", err)
	}
	store := session.NewStore(database)
	reg := provider.NewRegistry()
	mock := &compactionScriptProvider{summary: summary}
	reg.Register(mock)

	tools := tool.NewRegistry()
	tools.Register(noopGrepTool{})
	// Every real build turn carries update_intent (core register), and it is the
	// only channel that surfaces an MCP tool on the wire. Without it here the
	// harness would drive a build agent stripped of a capability it always has.
	tools.Register(tool.NewUpdateIntentTool())
	if registerTool {
		tools.Register(tool.NewCompactContextTool())
	}

	lr := &LoopRunner{
		Store: store, Bus: bus.New(64), Registry: reg, Tools: tools,
		Dir: t.TempDir(), MaxSteps: 20,
	}
	if tweak != nil {
		tweak(lr)
	}
	sess := &session.Session{
		ID: session.NewSessionID(), Directory: t.TempDir(),
		Title: "t", Model: "mock-model", SessionType: "build",
		CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	for _, preset := range presetSess {
		if preset != nil {
			preset(sess)
		}
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	userMsg := &session.MessageInfo{ID: session.NewMessageID(), SessionID: sess.ID, Role: session.RoleUser, CreatedAt: session.Now()}
	if err := store.CreateMessage(userMsg); err != nil {
		t.Fatalf("create user msg: %v", err)
	}
	textData, _ := json.Marshal(session.TextPartData{Text: "do the task"})
	if err := store.CreatePart(&session.Part{
		ID: session.NewPartID(), MessageID: userMsg.ID, SessionID: sess.ID,
		Type: session.PartText, Data: textData, CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}); err != nil {
		t.Fatalf("create user part: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- lr.RunLoop(context.Background(), sess.ID, "build", 0, 0) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunLoop returned error: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("RunLoop did not complete in time")
	}

	// Compaction narrows the model's view, never the record.
	msgs, gerr := store.GetMessages(sess.ID, "", 100)
	if gerr != nil {
		t.Fatalf("get messages: %v", gerr)
	}
	if len(msgs) < 6 {
		t.Errorf("stored conversation has %d messages; compaction must not delete history", len(msgs))
	}

	mock.mu.Lock()
	defer mock.mu.Unlock()
	lastSystems = mock.systems
	return mock.messages, mock.tools
}

// lastSystems holds the system-prompt entries of the most recent scripted run,
// so a test can assert on guidance without threading another return value
// through every call site.
var lastSystems [][]string

// systemMentions reports whether any system entry of step i contains s.
func systemMentions(step int, s string) bool {
	if step >= len(lastSystems) {
		return false
	}
	for _, entry := range lastSystems[step] {
		if strings.Contains(entry, s) {
			return true
		}
	}
	return false
}

// toolResultText returns the text of the tool_result answering a given call.
func toolResultText(msgs []provider.ModelMessage, callID string) string {
	for _, m := range msgs {
		if m.Role == "tool" && m.ToolCallID == callID {
			var text string
			if json.Unmarshal(m.Content, &text) == nil {
				return text
			}
			return string(m.Content)
		}
	}
	return ""
}

func TestRunLoop_WatermarkRequiresTheToolToHaveActuallyRun(t *testing.T) {
	t.Setenv(compactContextEnv, "true")
	// The summary here is perfectly valid, so the loop's own parse of the tool
	// arguments succeeds. What fails is the execution: compact_context is offered
	// but not registered, so executeTool errors and the call never runs.
	//
	// This is the case the "compacted" success marker exists for. Without it the
	// loop would record a watermark on the strength of the call having been made,
	// and drop the whole turn's history for a compaction that never happened —
	// truncating the agent mid-turn while it believes nothing changed.
	reqs, _ := runCompactionScriptFull(t, e2eSummary, false, nil)

	last := reqs[len(reqs)-1]
	uses := toolUseIDs(last)
	for _, kept := range []string{"call_1", "call_2"} {
		if !containsString(uses, kept) {
			t.Errorf("%s was dropped although compact_context never executed", kept)
		}
	}
	var lead string
	if json.Unmarshal(last[0].Content, &lead) == nil && strings.Contains(lead, "compacted to reclaim context") {
		t.Error("a compaction summary was prepended for a call that never ran")
	}
}

func TestRunLoop_CompactContextGuidanceShipsWithTheTool(t *testing.T) {
	t.Setenv(compactContextEnv, "true")
	// The tool and its guidance must travel together. A tool offered with no
	// explanation of when to use it, or guidance describing a tool the agent was
	// never given, are both worse than shipping neither.
	runCompactionScript(t)
	if !systemMentions(0, "Reclaiming Your Own Context") {
		t.Error("compact_context was offered without its guidance in the system prompt")
	}
	if !systemMentions(0, "leaves your context") {
		t.Error("guidance is present but missing the warning that carries the real risk")
	}
}

// TestRunLoop_CompactContextEnvWithholdsTheTool drives the same four-step
// script with OGCODE_COMPACT_CONTEXT turned off. The model still asks to
// compact — the script is fixed — and the turn must simply carry on with its
// full history, because the tool was never on the wire to begin with.
func TestRunLoop_CompactContextEnvWithholdsTheTool(t *testing.T) {
	t.Setenv(compactContextEnv, "false")
	reqs, toolLists := runCompactionScriptFull(t, e2eSummary, true, nil)

	for step, tools := range toolLists {
		if containsString(tools, "compact_context") {
			t.Errorf("step %d offered compact_context although the environment has it disabled: %v", step, tools)
		}
	}

	// The guidance names a tool the agent does not have; sending it would spend
	// context telling the model about something it cannot call.
	for step := range lastSystems {
		if systemMentions(step, "Reclaiming Your Own Context") {
			t.Errorf("step %d carried the compact_context guidance with the tool disabled", step)
		}
	}

	// Nothing was narrowed: the earlier rounds are still in the final request.
	last := reqs[len(reqs)-1]
	uses := toolUseIDs(last)
	for _, kept := range []string{"call_1", "call_2"} {
		if !containsString(uses, kept) {
			t.Errorf("%s was dropped even though compaction is disabled by the environment", kept)
		}
	}
	var lead string
	if json.Unmarshal(last[0].Content, &lead) == nil && strings.Contains(lead, "compacted to reclaim context") {
		t.Error("a compaction summary was prepended although the tool was never offered")
	}
}

// The default flipped with Shazam mode: no OGCODE_COMPACT_CONTEXT in the
// environment leaves compaction ON (normal mode offers compact_context
// automatically). Only an explicit falsey spelling vetoes it process-wide;
// a truthy or unrecognised value never forces anything — the per-session
// Shazam flag decides, and this helper only reports the veto's absence.
func TestCompactContextEnabledDefaultsToOff(t *testing.T) {
	for _, env := range []string{"", " ", "garbage", "1", "true", "yes", "on"} {
		t.Setenv(compactContextEnv, env)
		if !compactContextEnabled() {
			t.Errorf("OGCODE_COMPACT_CONTEXT=%q should leave compaction enabled (default on, truthy never forces)", env)
		}
		if compactContextEnvVetoes() {
			t.Errorf("OGCODE_COMPACT_CONTEXT=%q should not veto compaction", env)
		}
	}
	for _, env := range []string{"0", "false", "no", "off", "FALSE", " Off "} {
		t.Setenv(compactContextEnv, env)
		if compactContextEnabled() {
			t.Errorf("OGCODE_COMPACT_CONTEXT=%q should veto compaction", env)
		}
		if !compactContextEnvVetoes() {
			t.Errorf("OGCODE_COMPACT_CONTEXT=%q should report the explicit veto", env)
		}
	}
}

// TestRunLoop_ShazamWithholdsTheTool drives the same four-step script with
// the session in Shazam mode. The model still asks to compact — the script
// is fixed — and the turn must simply carry on with its full history,
// because the tool was never on the wire to begin with. This is the
// per-session twin of the environment veto above.
func TestRunLoop_ShazamWithholdsTheTool(t *testing.T) {
	reqs, toolLists := runCompactionScriptFull(t, e2eSummary, true, nil, func(sess *session.Session) {
		sess.Shazam = true
	})

	for step, tools := range toolLists {
		if containsString(tools, "compact_context") {
			t.Errorf("step %d offered compact_context although Shazam mode is on: %v", step, tools)
		}
	}

	for step := range lastSystems {
		if systemMentions(step, "Reclaiming Your Own Context") {
			t.Errorf("step %d carried the compact_context guidance although Shazam mode is on", step)
		}
	}

	last := reqs[len(reqs)-1]
	uses := toolUseIDs(last)
	for _, kept := range []string{"call_1", "call_2"} {
		if !containsString(uses, kept) {
			t.Errorf("%s was dropped even though Shazam mode withholds compaction", kept)
		}
	}
	var lead string
	if json.Unmarshal(last[0].Content, &lead) == nil && strings.Contains(lead, "compacted to reclaim context") {
		t.Error("a compaction summary was prepended although Shazam mode withheld the tool")
	}
}

// The cache-critical half of the contract: while the registry is unchanged, every
// step of a turn must be offered the byte-identical tool array. Tool definitions
// are part of the cached prompt prefix on every provider — on Anthropic they LEAD
// it (tools → system → messages), so any churn there invalidates the
// cache_control'd system block and the entire message history along with it.
//
// The array must also carry no MCP tool: those are registered and reachable in
// principle, yet offered only once the matcher names one for a plan step.
func TestRunLoop_ToolsetIsIdenticalAcrossStepsWhenRegistryIsUnchanged(t *testing.T) {
	t.Setenv(compactContextEnv, "true")
	_, toolLists := runCompactionScriptFull(t, e2eSummary, true, func(lr *LoopRunner) {
		// Several glob-matched tools, so any per-step expansion would be visible.
		for i := 0; i < 12; i++ {
			lr.Tools.Register(noopNamedTool{fmt.Sprintf("mcp_srv_%02d", i)})
		}
	})

	if len(toolLists) < 2 {
		t.Fatalf("need at least 2 steps to compare, got %d", len(toolLists))
	}
	// Non-vacuous: the turn does carry tools, just not the MCP ones.
	if !containsString(toolLists[0], "compact_context") || !containsString(toolLists[0], "grep") {
		t.Fatalf("expected the turn's own tools on the wire, got %v", toolLists[0])
	}

	want := strings.Join(toolLists[0], ",")
	for step, tools := range toolLists {
		if got := strings.Join(tools, ","); got != want {
			t.Errorf("step %d differs from step 0 with an unchanged registry\n  step 0: %s\n  step %d: %s",
				step, want, step, got)
		}
		// Registered and reachable in principle, yet none may appear before the
		// matcher names it for a plan step.
		for _, id := range tools {
			if strings.HasPrefix(id, "mcp_") {
				t.Errorf("step %d offered MCP tool %q before the matcher named it: %v", step, id, tools)
			}
		}
	}
}

// The availability half. A pure snapshot would have been wrong: mid-loop guidance
// does not start a new turn, so a user steering a working agent keeps feeding the
// same RunLoop — and a turn can run to 30,000 steps. A tool that is named on the
// wire and whose registration lands between two steps must be picked up mid-turn,
// exactly once.
//
// A bare MCP registration deliberately must NOT arrive this way: MCP tools reach
// the wire only through turnToolset.offer, when the matcher names them for a plan
// step.
func TestRunLoop_ToolsetPicksUpARegistryChangeMidTurn(t *testing.T) {
	t.Setenv(compactContextEnv, "true")
	const lateTool = "deep_search"

	_, toolLists := runCompactionScriptFull(t, e2eSummary, true, func(lr *LoopRunner) {
		lr.Tools.Register(noopNamedTool{"mcp_early"})
		// Overrides the harness's grep with one that registers a tool the first
		// time it runs — a deterministic stand-in for a registration landing between
		// two steps. The script calls grep on steps 1 and 2. lateTool is a real
		// codingAgentTools id the harness leaves unregistered, so it is absent at
		// turn start yet inside the allowlist.
		lr.Tools.Register(&registeringGrepTool{reg: lr.Tools, id: lateTool})
	})

	if len(toolLists) < 3 {
		t.Fatalf("need at least 3 steps, got %d", len(toolLists))
	}
	if containsString(toolLists[0], lateTool) {
		t.Fatalf("step 0 already had %s; the test cannot show it being picked up", lateTool)
	}
	last := toolLists[len(toolLists)-1]
	if !containsString(last, lateTool) {
		t.Errorf("a tool registered mid-turn never reached the agent: final step had %v", last)
	}
	// And the earlier tools must survive the re-resolve.
	for _, id := range []string{"grep", "compact_context"} {
		if !containsString(last, id) {
			t.Errorf("re-resolve dropped %q: %v", id, last)
		}
	}
	// A plain MCP registration is not enough to reach the wire.
	for step, tools := range toolLists {
		for _, id := range tools {
			if strings.HasPrefix(id, "mcp_") {
				t.Errorf("step %d offered MCP tool %q without the matcher naming it: %v", step, id, tools)
			}
		}
	}
}

// noopNamedTool is a registerable stand-in for an MCP-contributed tool.
type noopNamedTool struct{ id string }

func (n noopNamedTool) ID() string                  { return n.id }
func (n noopNamedTool) Description() string         { return "noop" }
func (n noopNamedTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (n noopNamedTool) Execute(ctx context.Context, args json.RawMessage, tctx tool.Context) (tool.Result, error) {
	return tool.Result{Output: "ok"}, nil
}

// registeringGrepTool answers "grep" and, on its first call only, registers a new
// tool — mimicking an MCP server that finishes connecting partway through a turn.
type registeringGrepTool struct {
	reg  *tool.Registry
	id   string
	once sync.Once
}

func (g *registeringGrepTool) ID() string          { return "grep" }
func (g *registeringGrepTool) Description() string { return "grep" }
func (g *registeringGrepTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (g *registeringGrepTool) Execute(ctx context.Context, args json.RawMessage, tctx tool.Context) (tool.Result, error) {
	g.once.Do(func() { g.reg.Register(noopNamedTool{g.id}) })
	return tool.Result{Output: "no matches"}, nil
}
