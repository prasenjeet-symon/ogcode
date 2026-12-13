package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/permission"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// headlessProbeTool records whether it ran, so a denied headless call can
// prove the tool never executed rather than merely returning a denial.
type headlessProbeTool struct {
	ran *bool
}

func (headlessProbeTool) ID() string          { return "bash" }
func (headlessProbeTool) Description() string { return "headless probe (test)" }
func (headlessProbeTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`)
}
func (t headlessProbeTool) Execute(_ context.Context, args json.RawMessage, _ tool.Context) (tool.Result, error) {
	*t.ran = true
	return tool.Result{Title: "bash", Output: "ran: " + string(args)}, nil
}

// newHeadlessLoopRunner builds the minimum LoopRunner executeTool's headless
// branch needs: newPermissionLoopRunner's store+manager (see
// permission_grant_test.go), plus a registry holding the probe as "bash", the
// Build agent's permission pattern.
func newHeadlessLoopRunner(t *testing.T, sessPermission string) (*LoopRunner, session.SessionID, *permission.Manager, *bool) {
	t.Helper()
	lr, sessID, perm := newPermissionLoopRunner(t, sessPermission)
	ran := new(bool)
	tools := tool.NewRegistry()
	tools.Register(headlessProbeTool{ran: ran})
	lr.Tools = tools
	return lr, sessID, perm, ran
}

// runHeadlessBash drives one bash call through executeTool under a headless
// (non-gated) context and returns the result plus its outcome.
func runHeadlessBash(t *testing.T, lr *LoopRunner, sessID session.SessionID, command string) (tool.Result, string, error) {
	t.Helper()
	ctx := WithHeadlessPermissions(context.Background())
	return lr.executeTool(ctx, sessID, session.NewMessageID(), bashCall(t, command), BuildAgent, lr.Dir, false, "m", "p", "")
}

// A stored Deny rule denies headlessly and the tool never runs: --yes removes
// asking, not the configured refusals — and without --yes there is nobody to
// ask. This is the user decision behind the headless gate (audit finding 7).
func TestHeadless_DenyRuleDeniesAndToolNeverRuns(t *testing.T) {
	lr, sessID, perm, ran := newHeadlessLoopRunner(t, permission.ModeAsk)
	perm.EnsureRules(string(sessID), permission.Ruleset{
		{Permission: "bash", Pattern: "echo hi", Action: permission.Deny},
	})

	res, outcome, err := runHeadlessBash(t, lr, sessID, "echo hi")
	if err != nil {
		t.Fatalf("executeTool: %v", err)
	}
	if outcome != toolOutcomeDenied {
		t.Fatalf("outcome = %q, want %q", outcome, toolOutcomeDenied)
	}
	if !res.Denied {
		t.Fatal("result not marked denied")
	}
	if *ran {
		t.Fatal("denied tool executed headlessly")
	}
	if !strings.Contains(res.Output, "Permission denied headlessly") || !strings.Contains(res.Output, "--yes") {
		t.Fatalf("denial output = %q, want the headless reason naming --yes", res.Output)
	}
	if pending := perm.PendingForSession(string(sessID)); len(pending) != 0 {
		t.Fatalf("headless resolution raised a pending request: %+v", pending)
	}
}

// A Yolo session (what --yes stamps) runs the call headlessly — no prompt is
// ever raised, because there is nobody to raise it to.
func TestHeadless_YoloSessionAllows(t *testing.T) {
	lr, sessID, perm, ran := newHeadlessLoopRunner(t, permission.ModeYolo)

	res, outcome, err := runHeadlessBash(t, lr, sessID, "rm -rf ./build")
	if err != nil {
		t.Fatalf("executeTool: %v", err)
	}
	if outcome != toolOutcomeCompleted {
		t.Fatalf("outcome = %q, want %q (result %+v)", outcome, toolOutcomeCompleted, res)
	}
	if !*ran {
		t.Fatal("yolo headless call did not run")
	}
	if pending := perm.PendingForSession(string(sessID)); len(pending) != 0 {
		t.Fatalf("yolo headless resolution raised a pending request: %+v", pending)
	}
}

// In Auto mode a command the rules classify as safe (a bare "ls") runs
// headlessly; the risk gate is honoured, not skipped.
func TestHeadless_AutoSafeBashAllows(t *testing.T) {
	lr, sessID, perm, ran := newHeadlessLoopRunner(t, permission.ModeAuto)

	_, outcome, err := runHeadlessBash(t, lr, sessID, "ls")
	if err != nil {
		t.Fatalf("executeTool: %v", err)
	}
	if outcome != toolOutcomeCompleted {
		t.Fatalf("outcome = %q, want %q", outcome, toolOutcomeCompleted)
	}
	if !*ran {
		t.Fatal("auto-approved safe call did not run")
	}
	if pending := perm.PendingForSession(string(sessID)); len(pending) != 0 {
		t.Fatalf("auto headless resolution raised a pending request: %+v", pending)
	}
}

// The default (no session permission mode, Ask) denies headlessly instead of
// blocking on a prompt nobody can answer — and never creates one.
// The two headless markers are independent (audit #2 #1): --yes sets only
// the prompt marker, so the prompt is stripped while the gate stays open.
// Before the split, --yes skipped WithHeadlessPermissions and the prompt
// came back at full interactive size (65,866 chars vs 52,566) on every
// benchmark run.
func TestHeadlessMarkers_AreIndependent(t *testing.T) {
	yesCtx := WithHeadlessPrompt(context.Background())
	if !HeadlessPromptEnabled(yesCtx) {
		t.Error("--yes ctx (prompt marker only): HeadlessPromptEnabled = false, want true")
	}
	if HeadlessPermissionsEnabled(yesCtx) {
		t.Error("--yes ctx: HeadlessPermissionsEnabled = true, want false (gate stays open)")
	}
	gatedCtx := WithHeadlessPermissions(WithHeadlessPrompt(context.Background()))
	if !HeadlessPromptEnabled(gatedCtx) || !HeadlessPermissionsEnabled(gatedCtx) {
		t.Error("without --yes: both markers must be set")
	}
	plain := context.Background()
	if HeadlessPromptEnabled(plain) || HeadlessPermissionsEnabled(plain) {
		t.Error("interactive ctx: neither marker may be set")
	}
}

// A --yes run (prompt marker, nil manager) still gets the stripped prompt:
// buildSystemPromptEntries keys stripping on the prompt marker alone.
func TestHeadlessYes_PromptStillStripped(t *testing.T) {
	ctx := WithHeadlessPrompt(context.Background())
	entries := buildSystemPromptEntries(BuildAgent, t.TempDir(), false, memoryFiles{}, 0, 0, "", -1, true, HeadlessPromptEnabled(ctx))
	joined := strings.Join(entries, "\n")
	for _, gone := range []string{"Public file hosting", "Live service preview", "## Working alongside other agents"} {
		if strings.Contains(joined, gone) {
			t.Errorf("--yes prompt still carries %q", gone)
		}
	}
	// And the session-memory upkeep teach is trimmed headlessly (#12).
	if strings.Contains(joined, "How to maintain session memory") {
		t.Error("headless prompt still teaches session-memory upkeep")
	}
	if !strings.Contains(joined, "Session memory — this conversation") {
		t.Error("headless prompt lost the session-memory pointer entirely")
	}
}

func TestHeadless_AskDefaultDenies(t *testing.T) {
	lr, sessID, perm, ran := newHeadlessLoopRunner(t, "")

	res, outcome, err := runHeadlessBash(t, lr, sessID, "echo hello")
	if err != nil {
		t.Fatalf("executeTool: %v", err)
	}
	if outcome != toolOutcomeDenied {
		t.Fatalf("outcome = %q, want %q", outcome, toolOutcomeDenied)
	}
	if !res.Denied || *ran {
		t.Fatalf("ask-default headless call ran (denied=%v ran=%v)", res.Denied, *ran)
	}
	if pending := perm.PendingForSession(string(sessID)); len(pending) != 0 {
		t.Fatalf("ask-default headless resolution raised a pending request: %+v", pending)
	}
}
