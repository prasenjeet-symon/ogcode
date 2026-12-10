package agent

import (
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// The browser tools drive the user's real Chrome, and the extension grants
// every tab by a tick in its side panel that only the user can flip. The gate
// is therefore about accountability, not reachability: only an agent the
// user invoked — the interactive build agent (and a teammate running as
// "build") — can be held to a grant it used. The NoteAgent is locked out
// too (2026-12-09, developer decision): the Wiki is a knowledge base of the
// project source, researched from the codebase and deep_search, not a
// browsing session. The read-only agents (subagent, memory-recall, index)
// stay locked out as well. The pin is the gate (canControlBrowser) plus the
// shared list staying clean. The loop's per-turn append is what turns the
// gate into the actual offer; the board/teammate appends it mirrors are
// covered by the server's session-loop tests, and this pins the agent-id
// seam the same way TestScheduleIsOnlyTheBuildAgent pins its split.
func TestBrowserOpsAreOnlyTheBuildAgent(t *testing.T) {
	a := GetAgent("build")
	if !a.canControlBrowser() {
		t.Error("build agent: canControlBrowser() = false; the gate must pass for build")
	}
	for _, name := range []string{"note", "subagent", "memory-recall", "index"} {
		a := GetAgent(name)
		if a.canControlBrowser() {
			t.Errorf("agent %q passes canControlBrowser; only build can be held to the tab grants it uses", name)
		}
	}
	for _, id := range codingAgentTools {
		if strings.HasPrefix(id, "browser_") {
			t.Errorf("codingAgentTools carries %q; a headless session must never reach the user's Chrome", id)
		}
	}
}

// TestNoteAgentNeverGetsTheBrowserFamily pins the note exclusion one seam
// deeper than the gate: the loop appends browser_status + browser_* only
// when canControlBrowser passes (loop.go browserOffered), so a note turn's
// allowlist is exactly NoteAgent.Tools — and a non-matcher turn expands
// that bare list, which must resolve to none of the browser family even
// against a registry that holds every browser tool. It also pins that the
// note agent holds no skill tool, so no skill-load path can offer the
// family either (the load hook rides the same gate).
func TestNoteAgentNeverGetsTheBrowserFamily(t *testing.T) {
	note := GetAgent("note")
	if note.canControlBrowser() {
		t.Fatal("note agent passes canControlBrowser; the loop would append the family to a Wiki run")
	}
	if note.canUpdateIntent() {
		t.Fatal("note agent became a matcher agent; the wire assumptions below no longer hold")
	}
	if note.HasTool("skill") {
		t.Error("note agent holds the skill tool; the exclusion assumes it cannot load the takeover skill")
	}
	if ids := browserTakeoverOfferIDs(&LoopRunner{Tools: tool.NewRegistry()}, note); ids != nil {
		t.Errorf("matcher/capability offers for note = %v, want nil", ids)
	}

	reg := tool.NewRegistry()
	for _, bt := range tool.NewBrowserTools(nil) {
		reg.Register(bt)
	}
	// browserOffered is false for note, so the loop appends nothing: the
	// turn allowlist is the agent's own list, expanded on this non-matcher
	// turn exactly as newTurnToolset would.
	tt := newTurnToolset(note.Tools, note.canUpdateIntent())
	wire := make(map[string]bool)
	for _, td := range reg.ForAgent(tt.wireIDs()) {
		wire[td.ID()] = true
	}
	for _, id := range tool.BrowserToolIDs() {
		if wire[id] {
			t.Errorf("note wire carries %q; a Wiki run must never reach the user's Chrome", id)
		}
	}
}

// TestMatcherTurnKeepsTheBrowserSentinelOnly pins the sentinel rationale: a
// matcher turn on which the user never describes a browser step still has to
// be able to ask whether the bridge is paired, so browser_status rides the
// wire even though every other takeover op waits for the family to be
// offered.
func TestMatcherTurnKeepsTheBrowserSentinelOnly(t *testing.T) {
	tt := newTurnToolset([]string{"grep", "browser_*", "browser_status"}, true)
	if got := strings.Join(tt.wireIDs(), ","); got != "grep,browser_status" {
		t.Fatalf("wire = %q, want grep,browser_status", got)
	}

	before := tt.version
	tt.offer("browser_click")
	if got := strings.Join(tt.wireIDs(), ","); got != "grep,browser_status,browser_click" {
		t.Errorf("wire after offer = %q, want grep,browser_status,browser_click", got)
	}
	if tt.version == before {
		t.Error("offer did not bump the toolset version")
	}
}
