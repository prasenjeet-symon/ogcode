package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

func msgs(ids ...string) []*session.MessageWithParts {
	out := make([]*session.MessageWithParts, 0, len(ids))
	for _, id := range ids {
		out = append(out, &session.MessageWithParts{
			Info: session.MessageInfo{ID: session.MessageID(id)},
		})
	}
	return out
}

const goodSummary = "Explored the auth package: middleware/auth.go:40-120 holds the token check. " +
	"Ruled out changing the session store. Next: add the refresh path."

func TestWatermarkAcceptsAMessageNotYetInTheWorkingSet(t *testing.T) {
	// The loop folds an iteration's new messages into the working set at the top
	// of the FOLLOWING iteration, so the assistant message that carried the
	// compact_context call is not in the slice when the watermark is recorded.
	// Requiring presence here would reject every real compaction.
	var w compactionWatermark
	working := msgs("m1", "m2")

	if !w.set("m3-not-yet-folded", goodSummary, working) {
		t.Fatal("watermark rejected a message the working set has not folded in yet")
	}
	if !w.active() {
		t.Error("watermark should be active after being set")
	}
}

func TestWatermarkRejectsEmptyInput(t *testing.T) {
	var w compactionWatermark
	working := msgs("m1")

	if w.set("", goodSummary, working) {
		t.Error("accepted an empty message id")
	}
	if w.set("m1", "", working) {
		t.Error("accepted an empty summary")
	}
	if w.active() {
		t.Error("watermark must stay inactive after rejected sets")
	}
}

func TestWatermarkRefusesToMoveBackwards(t *testing.T) {
	working := msgs("m1", "m2", "m3", "m4")
	var w compactionWatermark

	if !w.set("m3", goodSummary, working) {
		t.Fatal("first set rejected")
	}
	// An earlier message would readmit history the agent already discarded.
	if w.set("m2", "an earlier summary that should not be allowed to take effect here", working) {
		t.Error("accepted a watermark earlier than the current one")
	}
	if w.messageID != "m3" {
		t.Errorf("watermark moved to %q, want it to stay at m3", w.messageID)
	}
	// Forward is fine — later summaries describe more of the turn.
	if !w.set("m4", goodSummary, working) {
		t.Error("rejected a watermark later than the current one")
	}
}

func TestSliceStartNarrowsWithinTheTurn(t *testing.T) {
	working := msgs("m1", "m2", "m3", "m4", "m5")
	var w compactionWatermark

	// No watermark: the turn boundary is untouched.
	if got := w.sliceStart(working, 1); got != 1 {
		t.Errorf("inactive watermark = %d, want the turn boundary 1", got)
	}

	w.set("m4", goodSummary, working)
	if got := w.sliceStart(working, 1); got != 3 {
		t.Errorf("active watermark = %d, want m4's index 3", got)
	}
}

func TestSliceTurnKeepsTheTurnPromptAtIndexZero(t *testing.T) {
	// m0 is an earlier turn; m1 is the current turn's user prompt; m2,m3 are
	// pre-compaction steps; m4 is the assistant message that called
	// compact_context; m5 is its tool_result.
	working := msgs("m0", "m1", "m2", "m3", "m4", "m5")
	var w compactionWatermark

	// Inactive watermark: sliceTurn is identical to working[turnStart:].
	uncompacted := w.sliceTurn(working, 1)
	if len(uncompacted) != 5 || uncompacted[0].Info.ID != "m1" {
		t.Fatalf("inactive sliceTurn = %d msgs starting at %q, want 5 starting at m1", len(uncompacted), uncompacted[0].Info.ID)
	}

	// Active watermark at m4: m1 (the original user prompt) must survive at
	// index 0 while m2 and m3 are dropped ahead of m4, m5.
	w.set("m4", goodSummary, working)
	narrowed := w.sliceTurn(working, 1)
	want := []session.MessageID{"m1", "m4", "m5"}
	if len(narrowed) != len(want) {
		t.Fatalf("active sliceTurn len = %d, want %d (%v)", len(narrowed), len(want), want)
	}
	for i, id := range want {
		if narrowed[i].Info.ID != id {
			t.Errorf("narrowed[%d] = %q, want %q", i, narrowed[i].Info.ID, id)
		}
	}
}

func TestSliceStartIgnoresAStaleWatermark(t *testing.T) {
	working := msgs("m1", "m2", "m3", "m4", "m5")
	var w compactionWatermark
	w.set("m2", goodSummary, working)

	// A new user turn starts at m4, past where the old watermark points. The
	// watermark must not reach backwards and readmit the previous turn.
	if got := w.sliceStart(working, 3); got != 3 {
		t.Errorf("stale watermark = %d, want the newer turn boundary 3", got)
	}
}

func TestSliceStartIgnoresAnUnresolvableWatermark(t *testing.T) {
	// Between recording and the next fold, the ID is not in the slice. Falling
	// back to the turn boundary sends more than necessary for one step, which is
	// strictly better than sending a structurally invalid request.
	working := msgs("m1", "m2")
	var w compactionWatermark
	w.set("m9", goodSummary, working)

	if got := w.sliceStart(working, 1); got != 1 {
		t.Errorf("unresolvable watermark = %d, want the turn boundary 1", got)
	}
}

func TestPrependCompactionSummaryOpensWithAUserTurn(t *testing.T) {
	// The narrowed slice begins at an assistant message; every provider requires
	// the conversation to open with a user turn, and ensureStartsWithUser would
	// otherwise drop that assistant message and orphan its tool_result.
	in := []provider.ModelMessage{{Role: "assistant"}, {Role: "user"}}
	out := prependCompactionSummary(in, goodSummary)

	if len(out) != len(in)+1 {
		t.Fatalf("got %d messages, want %d", len(out), len(in)+1)
	}
	if out[0].Role != "user" {
		t.Errorf("leading role = %q, want user", out[0].Role)
	}
	var text string
	if err := json.Unmarshal(out[0].Content, &text); err != nil {
		t.Fatalf("leading content is not a JSON string: %v", err)
	}
	if !strings.Contains(text, goodSummary) {
		t.Error("summary text missing from the prepended message")
	}
	if !strings.Contains(text, "compacted") {
		t.Error("summary is unlabeled — the model would read it as a fresh user instruction")
	}
	if survived := ensureStartsWithUser(out); len(survived) != len(out) {
		t.Errorf("ensureStartsWithUser dropped %d message(s); the prepend failed its purpose", len(out)-len(survived))
	}
}

func TestPrependCompactionSummaryIsANoOpWithoutASummary(t *testing.T) {
	in := []provider.ModelMessage{{Role: "user"}}
	if out := prependCompactionSummary(in, ""); len(out) != 1 {
		t.Errorf("got %d messages, want the input untouched", len(out))
	}
}

func TestPrependCompactionSummaryPreservesExistingTurnPromptAndImages(t *testing.T) {
	promptJSON, _ := json.Marshal("fix the login handler and keep its tests green")
	img := provider.MessageImage{MediaType: "image/png", Data: "YWJj"}
	in := []provider.ModelMessage{
		{Role: "user", Content: promptJSON, Images: []provider.MessageImage{img}},
		{Role: "assistant"},
		{Role: "tool", ToolCallID: "call_1"},
	}

	out := prependCompactionSummary(in, goodSummary)
	if len(out) != len(in) {
		t.Fatalf("got %d messages, want %d (summary should fold into the opening user prompt)", len(out), len(in))
	}
	if len(out[0].Images) != 1 || out[0].Images[0].Data != "YWJj" {
		t.Errorf("user-attached images were lost during prependCompactionSummary: %+v", out[0].Images)
	}
	var text string
	if err := json.Unmarshal(out[0].Content, &text); err != nil {
		t.Fatalf("leading content is not a JSON string: %v", err)
	}
	if !strings.HasPrefix(text, "fix the login handler and keep its tests green\n\n") {
		t.Errorf("original user prompt missing from start of leading message: %q", text)
	}
	if !strings.Contains(text, goodSummary) {
		t.Errorf("compaction summary missing from leading message: %q", text)
	}
	if got := stripCompactionSummary(text); got != "fix the login handler and keep its tests green" {
		t.Errorf("stripCompactionSummary = %q, want the clean original user prompt", got)
	}
}

// roledMsgs builds a working set from "id:role" specs, where role is "a"
// (assistant) or anything else (user — the role tool-result messages also carry).
func roledMsgs(spec ...string) []*session.MessageWithParts {
	out := make([]*session.MessageWithParts, 0, len(spec))
	for _, s := range spec {
		idPart, rolePart, _ := strings.Cut(s, ":")
		role := session.RoleUser
		if rolePart == "a" {
			role = session.RoleAssistant
		}
		out = append(out, &session.MessageWithParts{
			Info: session.MessageInfo{ID: session.MessageID(idPart), Role: role},
		})
	}
	return out
}

// A turn that opens with a user message at index 0 and then alternates
// assistant/user, so assistant messages sit at every odd index.
func alternatingTurn(n int) []*session.MessageWithParts {
	spec := make([]string, 0, n)
	for i := 0; i < n; i++ {
		role := "u"
		if i%2 == 1 {
			role = "a"
		}
		spec = append(spec, fmt.Sprintf("m%d:%s", i, role))
	}
	return roledMsgs(spec...)
}

func TestProactiveBoundaryKeepsRecentTailOnAnAssistantMessage(t *testing.T) {
	working := alternatingTurn(10) // assistants at 1,3,5,7,9
	// keep=3 targets index 7, which is already an assistant message.
	if got := proactiveCompactionBoundary(working, 0, 3); got != 7 {
		t.Errorf("boundary = %d, want 7 (the assistant message that keeps the last 3)", got)
	}
}

func TestProactiveBoundaryScansBackToTheNearestAssistant(t *testing.T) {
	working := alternatingTurn(10) // assistants at 1,3,5,7,9
	// keep=2 targets index 8 (a user/tool-result message); the boundary must move
	// earlier to the nearest assistant (7) so the narrowed slice never opens on a
	// tool_result orphaned from its call. Keeping one extra message is the safe side.
	if got := proactiveCompactionBoundary(working, 0, 2); got != 7 {
		t.Errorf("boundary = %d, want 7 (scanned back from the user message at 8)", got)
	}
}

func TestProactiveBoundaryReturnsMinusOneWhenTurnTooShort(t *testing.T) {
	working := alternatingTurn(4)
	// keep larger than the turn: nothing to narrow.
	if got := proactiveCompactionBoundary(working, 0, 8); got != -1 {
		t.Errorf("boundary = %d, want -1 when keep exceeds the turn length", got)
	}
	// keep would land the boundary exactly on the turn start: still nothing gained.
	if got := proactiveCompactionBoundary(working, 0, 4); got != -1 {
		t.Errorf("boundary = %d, want -1 when the boundary would be the turn start itself", got)
	}
}

func TestProactiveBoundaryNeverReachesIntoAnEarlierTurn(t *testing.T) {
	working := alternatingTurn(10) // assistants at 1,3,5,7,9
	// A new user turn began at index 3; the boundary must stay strictly after it.
	if got := proactiveCompactionBoundary(working, 3, 3); got != 7 {
		t.Errorf("boundary = %d, want 7", got)
	}
	// With a large keep the boundary would fall before the turn start — refuse.
	if got := proactiveCompactionBoundary(working, 3, 8); got != -1 {
		t.Errorf("boundary = %d, want -1 rather than a point in the previous turn", got)
	}
}

func TestProactiveBoundaryReturnsMinusOneWithNoAssistantInTurn(t *testing.T) {
	// A turn made only of user/tool-result messages has no safe assistant anchor.
	working := roledMsgs("m0:u", "m1:u", "m2:u", "m3:u", "m4:u")
	if got := proactiveCompactionBoundary(working, 0, 2); got != -1 {
		t.Errorf("boundary = %d, want -1 when the turn holds no assistant message", got)
	}
}

// TestProactiveBoundaryStopsTheRecompactionLoop is the regression guard for the
// runaway "context auto-compacted" banner. The proactive path used to summarize
// without advancing any boundary, so every following step re-sent the full turn
// and compacted again. The boundary + watermark must instead (a) narrow what the
// next step sends, and (b) move strictly forward as the turn grows — amortized
// re-compaction, never once-per-step.
func TestProactiveBoundaryStopsTheRecompactionLoop(t *testing.T) {
	// Step N: a 10-message turn trips the threshold. Compaction picks a boundary
	// and stamps the watermark there.
	working := alternatingTurn(10)
	bN := proactiveCompactionBoundary(working, 0, 3)
	if bN != 7 {
		t.Fatalf("boundary = %d, want 7", bN)
	}
	var w compactionWatermark
	if !w.set(working[bN].Info.ID, goodSummary, working) {
		t.Fatal("watermark rejected the proactive boundary")
	}
	// The next step now resumes from the boundary — a 3-message tail — instead of
	// re-sending all 10. That shrunk request is what breaks the every-step loop.
	if got := w.sliceStart(working, 0); got != bN {
		t.Errorf("sliceStart = %d, want the boundary %d (next step would re-send the full turn)", got, bN)
	}

	// Step N+k: four more messages have accumulated (total 14, assistants now also
	// at 11 and 13). The next compaction advances the boundary forward and the
	// watermark accepts it — history moves on, it does not thrash in place.
	grown := alternatingTurn(14)
	bNext := proactiveCompactionBoundary(grown, 0, 3)
	if bNext != 11 {
		t.Fatalf("advanced boundary = %d, want 11", bNext)
	}
	if bNext <= bN {
		t.Errorf("boundary did not advance: was %d, now %d", bN, bNext)
	}
	if !w.set(grown[bNext].Info.ID, goodSummary, grown) {
		t.Error("watermark refused to advance forward to the new boundary")
	}
}

// steppedMsgs builds a working set shaped like a real folding loop: m0 is the
// turn's user prompt, then per step an assistant message followed by `results`
// tool_result user messages. Each assistant carries a tiny tool call and each
// result a short output, so a step costs a handful of tokens unless a test
// inflates one via sizedMsgs.
func steppedMsgs(steps, results int) []*session.MessageWithParts {
	extra := func(id string, out string) session.Part {
		data, _ := json.Marshal(session.ToolPartData{
			Tool:   "grep",
			CallID: id,
			State:  session.ToolState{Output: &out},
		})
		return session.Part{Type: session.PartTool, Data: data}
	}
	call := func(id string) session.Part {
		data, _ := json.Marshal(session.ToolPartData{
			Tool:   "grep",
			CallID: id,
			State:  session.ToolState{Input: json.RawMessage(`{}`)},
		})
		return session.Part{Type: session.PartTool, Data: data}
	}
	prompt, _ := json.Marshal(session.TextPartData{Text: "do the task"})
	out := make([]*session.MessageWithParts, 0, 1+steps*(1+results))
	out = append(out, &session.MessageWithParts{
		Info:  session.MessageInfo{ID: "m0", Role: session.RoleUser},
		Parts: []session.Part{{Type: session.PartText, Data: prompt}},
	})
	for s := 0; s < steps; s++ {
		aid := fmt.Sprintf("a%d", s+1)
		parts := make([]session.Part, 0, results)
		for r := 0; r < results; r++ {
			parts = append(parts, call(fmt.Sprintf("c%d_%d", s+1, r)))
		}
		out = append(out, &session.MessageWithParts{
			Info:  session.MessageInfo{ID: session.MessageID(aid), Role: session.RoleAssistant},
			Parts: parts,
		})
		res := make([]session.Part, 0, results)
		for r := 0; r < results; r++ {
			res = append(res, extra(fmt.Sprintf("c%d_%d", s+1, r), "match"))
		}
		out = append(out, &session.MessageWithParts{
			Info:  session.MessageInfo{ID: session.MessageID(fmt.Sprintf("r%d", s+1)), Role: session.RoleUser},
			Parts: res,
		})
	}
	return out
}

// sizedMsgs is steppedMsgs with one result's output replaced by `filler`
// tokens of text (4 chars per byte-estimate token), so stepTokens prices that
// step at roughly filler tokens.
func sizedMsgs(steps, results, fillerStep int, filler int) []*session.MessageWithParts {
	msgs := steppedMsgs(steps, results)
	big := strings.Repeat("x", filler*4)
	for _, m := range msgs {
		if string(m.Info.ID) != fmt.Sprintf("r%d", fillerStep) {
			continue
		}
		for i, p := range m.Parts {
			var data session.ToolPartData
			json.Unmarshal(p.Data, &data)
			data.State.Output = &big
			raw, _ := json.Marshal(data)
			msgs[indexOfMessage(msgs, m.Info.ID)].Parts[i].Data = raw
		}
	}
	return msgs
}

func TestAgentCompactBoundaryKeepsTheNewestStepsVerbatim(t *testing.T) {
	// Five steps folded; the calling compact_context assistant is not among
	// them (it folds in next iteration), so the walk starts at r5/a5. With
	// tiny steps the tail is the newest agentCompactMaxSteps steps: a3..r5.
	working := steppedMsgs(5, 1)
	if got := agentCompactBoundary(working, 0, 200000); got != 5 {
		t.Errorf("boundary = %d, want 5 (a3), got %v", got, working[got].Info.ID)
	}
	if id := working[agentCompactBoundary(working, 0, 200000)].Info.ID; id != "a3" {
		t.Errorf("boundary message = %q, want a3", id)
	}
}

func TestAgentCompactBoundaryCountsStepsNotMessages(t *testing.T) {
	// Three parallel results per step: raw-message counting would keep a
	// different cut than step counting. The boundary must stay on an
	// assistant message with every result of its step after it.
	working := steppedMsgs(5, 3)
	b := agentCompactBoundary(working, 0, 200000)
	if b < 0 || working[b].Info.Role != session.RoleAssistant {
		t.Fatalf("boundary %d is not an assistant message", b)
	}
	if id := working[b].Info.ID; id != "a3" {
		t.Errorf("boundary message = %q, want a3 (3 steps back, pairs intact)", id)
	}
}

func TestAgentCompactBoundaryTokenBudgetStopsTheTail(t *testing.T) {
	// r4 prices at ~14k estimated tokens: a5 alone fits the 12k budget, but
	// a5+a4 does not, so the walk stops at a5 — the newest step alone.
	working := sizedMsgs(5, 1, 4, 28000)
	b := agentCompactBoundary(working, 0, 200000)
	if b < 0 || working[b].Info.ID != "a5" {
		t.Fatalf("boundary = %d, want a5 alone (index 9)", b)
	}
}

func TestAgentCompactBoundaryOversizedNewestStepKeepsNoTail(t *testing.T) {
	// The newest step alone busts the budget (~40k estimated tokens against
	// a 12k budget): no tail at all (-1), so the caller stays at the calling
	// message instead of keeping the very weight the compaction exists to
	// shed (or splitting the step's pairs).
	working := sizedMsgs(5, 1, 5, 56000)
	if got := agentCompactBoundary(working, 0, 200000); got != -1 {
		t.Errorf("boundary = %d, want -1 (oversized newest step sheds whole)", got)
	}
}

func TestAgentCompactBoundaryReturnsMinusOneWhenTurnTooShort(t *testing.T) {
	// One folded step: the only assistant is a1. Keeping it verbatim and
	// dropping everything before it drops nothing (only the turn prompt
	// precedes it, and sliceTurn keeps that anyway), so there is no tail to
	// take — -1 keeps the caller at the calling message and the summary
	// simply covers the one step.
	if got := agentCompactBoundary(steppedMsgs(1, 1), 0, 200000); got != -1 {
		t.Errorf("boundary = %d, want -1 for a one-step turn", got)
	}
	// Three folded steps: the walk keeps all three (the calling step is
	// still to come, so this is NOT a no-op — every folded step stays
	// verbatim after the summary and only the calling step is new).
	if b := agentCompactBoundary(steppedMsgs(3, 1), 0, 200000); b != 1 {
		t.Errorf("boundary = %d, want 1 (a1, all three folded steps kept)", b)
	}
	// Turn start only (the prompt itself): no assistant to anchor on.
	if got := agentCompactBoundary(steppedMsgs(0, 1), 0, 200000); got != -1 {
		t.Errorf("boundary = %d, want -1 with no steps", got)
	}
	if got := agentCompactBoundary(steppedMsgs(3, 1), -1, 200000); got != -1 {
		t.Errorf("boundary = %d, want -1 for a negative turn start", got)
	}
}

func TestAgentCompactBoundaryNeverReachesIntoAnEarlierTurn(t *testing.T) {
	// Turn start at index 5 (a3): only a4 and a5 lie after it. The walk may
	// keep both, but it must never step to a3 or earlier — the previous
	// turn's steps are the summary's to cover, not the tail's to re-admit.
	working := steppedMsgs(5, 1)
	b := agentCompactBoundary(working, 5, 200000)
	if b <= 5 {
		t.Fatalf("boundary = %d, want strictly after turn start 5", b)
	}
	if working[b].Info.ID != "a4" {
		t.Errorf("boundary message = %q, want a4 (the oldest step inside the turn)", working[b].Info.ID)
	}
	// Turn start at index 1 (a1): only a2 lies strictly after it. The walk
	// keeps that single step; the boundary (3) stays strictly after
	// turnStart — never at or before it, so the previous turn is never
	// re-admitted.
	if b := agentCompactBoundary(steppedMsgs(2, 1), 1, 200000); b <= 1 {
		t.Errorf("boundary = %d, want strictly after turn start 1", b)
	}
}

func TestAgentCompactBoundaryScalesWithTheWindow(t *testing.T) {
	for _, tc := range []struct {
		window int
		want   int
	}{
		{0, agentCompactTailTokensUnknown},
		{8000, 2000},     // quarter-window floor
		{32000, 8000},    // quarter-window floor (window/10 = 3200 < 8000)
		{128000, 12000},  // window/10 = 12800, capped at the fixed ceiling
		{200000, 12000},  // never grows past the ceiling
	} {
		if got := agentCompactTailBudget(tc.window); got != tc.want {
			t.Errorf("agentCompactTailBudget(%d) = %d, want %d", tc.window, got, tc.want)
		}
	}
	// An unknown window still keeps a small tail: tiny steps fit the 8k budget.
	working := steppedMsgs(5, 1)
	if b := agentCompactBoundary(working, 0, 0); b != 5 {
		t.Errorf("unknown-window boundary = %d, want 5", b)
	}
}

func TestAgentCompactTailStepsEnvOverride(t *testing.T) {
	// Two kept steps: the walk stops at a4 instead of a3.
	t.Setenv(compactTailStepsEnv, "2")
	working := steppedMsgs(5, 1)
	if b := agentCompactBoundary(working, 0, 200000); b < 0 || working[b].Info.ID != "a4" {
		t.Fatalf("boundary = %d, want a4 (2 steps)", b)
	}
	// Zero disables the tail entirely — the watermark stays at the caller.
	t.Setenv(compactTailStepsEnv, "0")
	if got := agentCompactBoundary(steppedMsgs(5, 1), 0, 200000); got != -1 {
		t.Errorf("boundary = %d, want -1 with %s=0", got, compactTailStepsEnv)
	}
	// An oversized value clamps to the max, which over a five-step turn keeps
	// every folded step (a1).
	t.Setenv(compactTailStepsEnv, "500")
	if b := agentCompactBoundary(steppedMsgs(5, 1), 0, 200000); b != 1 {
		t.Errorf("boundary = %d, want 1 (clamped to the default turn's five steps)", b)
	}
	// An unparseable value falls back to the built-in default of 3 steps.
	t.Setenv(compactTailStepsEnv, "not-a-number")
	if b := agentCompactBoundary(steppedMsgs(5, 1), 0, 200000); b != 5 {
		t.Errorf("boundary = %d, want 5 (default 3 steps)", b)
	}
}

func TestAgentCompactTailTokensEnvOverride(t *testing.T) {
	// r4 prices at ~14k estimated tokens: under the default 12k ceiling only
	// a5 fits (TestAgentCompactBoundaryTokenBudgetStopsTheTail); raising the
	// ceiling to 20k keeps all three steps the count cap allows (a3..a5).
	t.Setenv(compactTailTokensEnv, "20000")
	working := sizedMsgs(5, 1, 4, 28000)
	if b := agentCompactBoundary(working, 0, 200000); b < 0 || working[b].Info.ID != "a3" {
		t.Fatalf("boundary = %d, want a3 (raised token ceiling keeps three steps)", b)
	}
	// The override replaces the unknown-window 8k default too: a model whose
	// window could not be probed is where raising the cap by hand matters most.
	if got := agentCompactTailBudget(0); got != 20000 {
		t.Errorf("agentCompactTailBudget(0) = %d, want 20000", got)
	}
	// A too-small value clamps to the floor rather than shrinking to zero.
	t.Setenv(compactTailTokensEnv, "10")
	if got := agentCompactTailBudget(200000); got != agentCompactTailTokensMin {
		t.Errorf("agentCompactTailBudget(200000) = %d, want clamp floor %d", got, agentCompactTailTokensMin)
	}
}

func TestAgentCompactTailThroughWatermarkKeepsPromptAndPairs(t *testing.T) {
	// End to end at the watermark level: set at the boundary, sliceTurn keeps
	// the turn prompt at index 0 and every message from the boundary on
	// (pairs intact), dropping only what the summary covers.
	working := steppedMsgs(5, 1)
	b := agentCompactBoundary(working, 0, 200000)
	if b < 0 {
		t.Fatal("no boundary for a five-step turn")
	}
	var w compactionWatermark
	if !w.set(working[b].Info.ID, goodSummary, working) {
		t.Fatal("watermark rejected the boundary")
	}
	narrowed := w.sliceTurn(working, 0)
	want := []session.MessageID{"m0", "a3", "r3", "a4", "r4", "a5", "r5"}
	if len(narrowed) != len(want) {
		t.Fatalf("narrowed len = %d, want %d", len(narrowed), len(want))
	}
	for i, id := range want {
		if narrowed[i].Info.ID != id {
			t.Errorf("narrowed[%d] = %q, want %q", i, narrowed[i].Info.ID, id)
		}
	}
}

func TestCanCompactContextTracksTheToolThatFillsContext(t *testing.T) {
	if !canCompactContext(BuildAgent) {
		t.Error("build agent should be offered compaction")
	}
	if !canCompactContext(NoteAgent) {
		t.Error("note agent reads files too and should be offered compaction")
	}
	if canCompactContext(IndexAgent) {
		t.Error("index agent makes one structured call and has nothing to compact")
	}
}
