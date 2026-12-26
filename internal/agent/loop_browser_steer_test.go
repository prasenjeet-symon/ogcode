// Package agent: tests for the per-turn browser takeover steer. When the live
// bridge reports connected, RunLoop appends a system entry that makes the
// granted tab the research surface, with deep_search kept as the named
// fallback (and omitted entirely when the run built no search backend); when
// the bridge is dark (or no status source is wired, as in the CLI), the steer
// is absent and nothing else moves.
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
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// steerFakeDeepSearch stands in for the deep_search tool: never called (the
// provider answers with text at once), registered only so hasDeepSearch — the
// gate that keeps the steer off an agent with no search backend — passes.
type steerFakeDeepSearch struct{}

func (steerFakeDeepSearch) ID() string          { return "deep_search" }
func (steerFakeDeepSearch) Description() string { return "deep search (test)" }
func (steerFakeDeepSearch) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`)
}
func (steerFakeDeepSearch) Execute(_ context.Context, _ json.RawMessage, _ tool.Context) (tool.Result, error) {
	return tool.Result{Title: "deep_search", Output: "sources"}, nil
}

// steerRecordingProvider answers at once with a final text and records the
// system entries every request carried, so the test can watch the steer move
// on and off the wire.
type steerRecordingProvider struct {
	mu     sync.Mutex
	calls  int
	system []string
}

func (p *steerRecordingProvider) ID() string { return "mock" }

func (p *steerRecordingProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock", ContextWindow: 128000}}
}

func (p *steerRecordingProvider) StreamChat(_ context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	p.mu.Lock()
	p.calls++
	p.system = append([]string{strings.Join(req.System, "\n\n")}, p.system...)
	p.mu.Unlock()

	ch := make(chan provider.StreamEvent, 4)
	go func() {
		defer close(ch)
		ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: "done"}
		fr := "stop"
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	}()
	return ch, nil
}

// runSteerTurn boots a one-call build turn against the recording provider and
// returns the joined system prompt of the first request. runSteerTurnForAgent
// is the same rig for the note agent; the only other difference is the
// pre-seeded toolset (the note agent never calls tools in these turns, so
// runSteerTurn's minimal registry suffices for both — the wire narrowing a
// note turn does NOT do is pinned by the gate test and the allowlist seam
// in loop.go, not here).
func runSteerTurn(t *testing.T, status func() (bool, int)) string {
	return runSteerTurnForAgent(t, "build", status)
}

func runSteerTurnForAgent(t *testing.T, agentName string, status func() (bool, int)) string {
	t.Helper()

	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	// Pre-seed the capability record so resolveImageSupport doesn't spend a
	// probe StreamChat call, which would offset the first-recorded prompt.
	if err := session.SetModelCapability(database, &session.ModelCapability{ImagesProbed: true, ModelID: "mock-model", SupportsImages: false, ProbedAt: session.Now()}); err != nil {
		t.Fatalf("set capability: %v", err)
	}

	store := session.NewStore(database)
	reg := provider.NewRegistry()
	mock := &steerRecordingProvider{}
	reg.Register(mock)

	tools := tool.NewRegistry()
	tools.Register(steerFakeDeepSearch{})
	for _, bt := range tool.NewBrowserTools(nil) {
		tools.Register(bt)
	}

	lr := &LoopRunner{
		Store:    store,
		Bus:      bus.New(64),
		Registry: reg,
		Tools:    tools,
		Dir:      t.TempDir(),
		MaxSteps: 20,
	}
	if status != nil {
		lr.BrowserStatus = status
	}

	sessType := agentName
	if agentName == "note" {
		sessType = "note"
	}
	sess := &session.Session{
		ID:          session.NewSessionID(),
		Directory:   t.TempDir(),
		Title:       "t",
		Model:       "mock-model",
		SessionType: sessType,
		CreatedAt:   session.Now(),
		UpdatedAt:   session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	userMsg := &session.MessageInfo{ID: session.NewMessageID(), SessionID: sess.ID, Role: session.RoleUser, CreatedAt: session.Now()}
	if err := store.CreateMessage(userMsg); err != nil {
		t.Fatalf("create user msg: %v", err)
	}
	textData, _ := json.Marshal(session.TextPartData{Text: "check the news"})
	if err := store.CreatePart(&session.Part{ID: session.NewPartID(), MessageID: userMsg.ID, SessionID: sess.ID, Type: session.PartText, Data: textData, CreatedAt: session.Now(), UpdatedAt: session.Now()}); err != nil {
		t.Fatalf("create user part: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- lr.RunLoop(context.Background(), sess.ID, agentName, 0, 0) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunLoop returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RunLoop did not complete in time")
	}

	mock.mu.Lock()
	defer mock.mu.Unlock()
	return mock.system[0]
}

func TestRunLoop_BrowserSteerMarksAGrantedTab(t *testing.T) {
	got := runSteerTurn(t, func() (bool, int) { return true, 1 })

	if !strings.Contains(got, "## Browser at hand") {
		t.Errorf("no takeover steer in the system prompt:\n%s", got)
	}
	if !strings.Contains(got, "1 tab(s) are granted") {
		t.Errorf("steer does not report the granted count:\n%s", got)
	}
	if !strings.Contains(got, "browser_navigate") || !strings.Contains(got, "browser_snapshot") {
		t.Errorf("steer does not name the takeover ops:\n%s", got)
	}
	// The steer must refine deep_search, not hide it: the external-knowledge
	// section still stands beside it.
	if !strings.Contains(got, "deep_search") {
		t.Errorf("steer dropped deep_search from the prompt it steers:\n%s", got)
	}
}

func TestRunLoop_BrowserSteerConnectedWithoutAGrantedTab(t *testing.T) {
	got := runSteerTurn(t, func() (bool, int) { return true, 0 })

	if !strings.Contains(got, "## Browser at hand") {
		t.Errorf("a connected bridge with no granted tab still deserves the steer:\n%s", got)
	}
	if !strings.Contains(got, "newTab") {
		t.Errorf("steer does not point at the newTab auto-grant:\n%s", got)
	}
}

func TestRunLoop_BrowserSteerAbsentWhenBridgeDark(t *testing.T) {
	got := runSteerTurn(t, func() (bool, int) { return false, 0 })

	if strings.Contains(got, "## Browser at hand") {
		t.Errorf("unpaired bridge must not emit the steer:\n%s", got)
	}
	// deep_search keeps its own section regardless.
	if !strings.Contains(got, "deep_search") {
		t.Errorf("deep_search section missing alongside a dark bridge:\n%s", got)
	}
}

func TestRunLoop_BrowserSteerAbsentWithoutAStatusSource(t *testing.T) {
	// nil BrowserStatus is the CLI's wiring: no bridge there, so no steer.
	got := runSteerTurn(t, nil)

	if strings.Contains(got, "## Browser at hand") {
		t.Errorf("no status source wired but the steer was emitted:\n%s", got)
	}
}

// TestRunLoop_NoteTurnGetsNoBrowserSteerOrTools pins the exclusion end to
// end (2026-12-09, developer decision): even over a live bridge with a
// granted tab, a note turn carries no takeover steer and no browser_* tool
// on the wire — canControlBrowser is build-only, so browserOffered is
// false and the whole seam (allowlist append, steer) never fires. The Wiki
// is researched from the codebase and deep_search, never by driving Chrome.
func TestRunLoop_NoteTurnGetsNoBrowserSteerOrTools(t *testing.T) {
	got := runSteerTurnForAgent(t, "note", func() (bool, int) { return true, 1 })

	if strings.Contains(got, "## Browser at hand") {
		t.Errorf("note turn got a takeover steer although the browser seam is build-only:\n%s", got)
	}
	for _, id := range []string{"browser_navigate", "browser_snapshot", "browser_status"} {
		if strings.Contains(got, `"name":"`+id+`"`) || strings.Contains(got, `"name": "`+id+`"`) {
			t.Errorf("note turn prompt/wire advertises %q:\n%s", id, got)
		}
	}
	if !strings.Contains(got, "deep_search") {
		t.Errorf("note turn lost deep_search, its web-research path:\n%s", got)
	}
}

// TestBrowserSteerPromptVariants pins the two steer wordings at the unit
// level, so an edit that drops the browser-first research rule — or the
// deep_search fallback language that refines it — fails locally.
func TestBrowserSteerPromptVariants(t *testing.T) {
	// The browser.md pointer rides only when a file was discovered; with
	// none, neither wording carries it.
	plain := browserSteerPrompt("build", 2, true)
	if strings.Contains(plain, "browser.md") {
		t.Errorf("steer with no discovered browser.md still points at one: %s", plain)
	}
	withFile := browserSteerPrompt("build", 2, true, []string{"/tmp/proj/browser.md"})
	if !strings.Contains(withFile, "browser.md") || !strings.Contains(withFile, "/tmp/proj/browser.md") {
		t.Errorf("steer lost the browser.md pointer: %s", withFile)
	}
	if !strings.Contains(withFile, "Closest file wins") || !strings.Contains(withFile, "section 5") {
		t.Errorf("steer lost the closest-wins / skill-section rule: %s", withFile)
	}

	granted := browserSteerPrompt("build", 2, true)
	if !strings.Contains(granted, "2 tab(s)") {
		t.Errorf("granted steer lost the count: %s", granted)
	}
	if !strings.Contains(granted, "Do web research in the granted tab") {
		t.Errorf("granted steer lost the browser-first research rule: %s", granted)
	}
	if !strings.Contains(granted, "fallback, not the default") {
		t.Errorf("granted steer lost the deep_search fallback carve-out: %s", granted)
	}

	none := browserSteerPrompt("build", 0, true)
	if !strings.Contains(none, "newTab") {
		t.Errorf("no-grant steer lost the newTab auto-grant: %s", none)
	}
	if !strings.Contains(none, "Do web research in a tab you open yourself") {
		t.Errorf("no-grant steer lost the browser-first research rule: %s", none)
	}
	if strings.Contains(none, "tab(s) are granted") {
		t.Errorf("no-grant steer still claims tabs are granted: %s", none)
	}

	// With no search backend there is no deep_search tool to name, and the
	// external-knowledge section is absent — the tab is the only way to the
	// web, so the steer must say so instead of pointing at a tool that is not
	// on this run's wire.
	noSearch := browserSteerPrompt("build", 2, false)
	if strings.Contains(noSearch, "deep_search") {
		t.Errorf("steer names deep_search on a run that built none: %s", noSearch)
	}
	if !strings.Contains(noSearch, "no web-search backend") {
		t.Errorf("steer lost the no-search wording: %s", noSearch)
	}

	// There is no note wording any more: canControlBrowser is build-only, so
	// the NoteAgent never receives this steer (pinned end to end by
	// TestRunLoop_NoteTurnGetsNoBrowserSteerOrTools). The build wording
	// above is the only wording, in both grant states.
}

// TestBrowserSteerForSurfaceVariants pins the two pane surface wordings: the
// app panel default and the plain-web pane-only default must name their
// surface (and never claim a granted Chrome tab), while the extension
// wording stays byte-identical to browserSteerPrompt's — the wrapper's whole
// job is that the old calls cannot tell the difference.
func TestBrowserSteerForSurfaceVariants(t *testing.T) {
	if got, want := browserSteerFor("build", 2, SurfaceExtension, true), browserSteerPrompt("build", 2, true); got != want {
		t.Errorf("extension-surface steer differs from the legacy wording:\n%q\nvs\n%q", got, want)
	}

	app := browserSteerFor("build", 0, SurfacePaneApp, true)
	for _, want := range []string{"built-in Browser panel is this session's browser", "browser_panel", "negative ids", "fallback, not the default"} {
		if !strings.Contains(app, want) {
			t.Errorf("app-panel steer missing %q:\n%s", want, app)
		}
	}
	if strings.Contains(app, "tab(s) are granted") || strings.Contains(app, "Do web research in the granted tab") {
		t.Errorf("app-panel steer still claims the extension grant story:\n%s", app)
	}

	pane := browserSteerFor("build", 0, SurfacePaneOnly, true)
	for _, want := range []string{"invisibly", "plain-web", "desktop app", "negative ids"} {
		if !strings.Contains(pane, want) {
			t.Errorf("pane-only steer missing %q:\n%s", want, pane)
		}
	}
	if strings.Contains(pane, "tab(s) are granted") {
		t.Errorf("pane-only steer still claims tabs are granted:\n%s", pane)
	}

	// The browser.md pointer rides the surface wordings too.
	withFile := browserSteerFor("build", 0, SurfacePaneApp, true, []string{"/tmp/proj/browser.md"})
	if !strings.Contains(withFile, "/tmp/proj/browser.md") {
		t.Errorf("app-panel steer lost the browser.md pointer:\n%s", withFile)
	}
}

// TestDeepSearchPromptDefersToTheBrowserSteer pins the cross-reference: the
// static external-knowledge section is baked in without knowing whether a
// browser is connected, so the build wording points at the per-turn steer
// that decides where the research happens. The note and subagent agents never
// receive that steer, so their wording must not name it.
func TestDeepSearchPromptDefersToTheBrowserSteer(t *testing.T) {
	build := deepSearchPrompt("build")
	if !strings.Contains(build, "Browser at hand") {
		t.Errorf("build external-knowledge section does not defer to the browser steer:\n%s", build)
	}
	if !strings.Contains(build, "deep_search") {
		t.Errorf("build external-knowledge section lost deep_search:\n%s", build)
	}
	for _, role := range []string{"note", "subagent"} {
		if p := deepSearchPrompt(role); strings.Contains(p, "Browser at hand") {
			t.Errorf("%s names a browser steer it never receives:\n%s", role, p)
		}
	}
}
