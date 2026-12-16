// Package agent: the lazy tools (the document, picture and recording tools,
// schedule, create_note, task, board/teammate and cta_enumerate) ride the wire
// only once the intent matcher names them for a plan step. These tests pin the
// three seams that make that work — the per-tool catalogue entry, the turn
// toolset that withholds and then offers a named tool, and the end-to-end loop
// where a real update_intent call puts exactly the named tools on the NEXT
// provider request.
package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	bus "github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// TestTurnToolsetWithholdsLazyTools pins the wire side: on a matcher turn the
// document, schedule and create_note ids are not offered at step one, each is offered mid-turn
// when the matcher names it, and an agent without the matcher keeps the whole
// allowlist exactly as it always did.
func TestTurnToolsetWithholdsLazyTools(t *testing.T) {
	allow := append([]string{"grep", "update_intent", "schedule", "analyze_video", "analyze_audio", "create_note", "analyze_image", "view_image", "task", "board", "teammate", "cta_enumerate"}, documentToolIDs()...)

	matcher := newTurnToolset(allow, true)
	if got := strings.Join(matcher.wireIDs(), ","); got != "grep,update_intent" {
		t.Fatalf("a matcher turn must withhold the lazy tools, got %q", got)
	}
	v0 := matcher.version
	matcher.offer("pdf_index")
	matcher.offer("schedule")
	matcher.offer("analyze_video")
	matcher.offer("analyze_audio")
	matcher.offer("create_note")
	matcher.offer("analyze_image")
	matcher.offer("view_image")
	matcher.offer("task")
	matcher.offer("board")
	matcher.offer("teammate")
	matcher.offer("cta_enumerate")
	matcher.offer("pdf_index") // duplicate: no-op
	matcher.offer("read")      // outside every offered family: refused
	if got := strings.Join(matcher.wireIDs(), ","); got != "grep,update_intent,analyze_audio,analyze_image,analyze_video,board,create_note,cta_enumerate,pdf_index,schedule,task,teammate,view_image" {
		t.Errorf("offered lazy ids must land after the base, got %q", got)
	}
	if matcher.version != v0+11 {
		t.Errorf("eleven distinct offers must bump the version eleven times, got %d", matcher.version)
	}

	// Only the agent that runs the matcher narrows the wire.
	full := newTurnToolset(allow, false)
	for _, id := range allow {
		found := false
		for _, have := range full.wireIDs() {
			if have == id {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("an agent without the matcher lost %q from its wire", id)
		}
	}
}

// TestFormatIntentHintFollowsTheStepsGranularity pins the point of per-tool
// catalogue entries: what the wire gains follows what the step asked for. A
// spreadsheet step gets one tool, a PDF step gets the index/read pair, and a step
// that spans every document tool gets the whole set — the group is never implied.
func TestFormatIntentHintFollowsTheStepsGranularity(t *testing.T) {
	lr := &LoopRunner{Tools: tool.NewRegistry()}
	for _, id := range documentToolIDs() {
		lr.Tools.Register(fakeCatalogTool{id: id, desc: "document tool"})
	}
	catalogue := lr.intentCatalogue(Agent{ID: "build", Tools: documentToolIDs()}, lr.Dir)
	steps := []session.IntentStep{{Step: "Handle the paperwork", Status: session.IntentActive}}

	// One tool: querying a sheet needs query_sheet and nothing else.
	one := formatIntentHint(steps, catalogue, map[int][]string{0: {"query_sheet"}}, nil)
	if got := strings.Join(one.OfferIDs, ","); got != "query_sheet" {
		t.Errorf("a sheet step must offer only query_sheet, got %v", one.OfferIDs)
	}

	// Two: reading a PDF page brings the index that feeds it.
	two := formatIntentHint(steps, catalogue, map[int][]string{0: {"read_pdf_page"}}, nil)
	if got := strings.Join(two.OfferIDs, ","); got != "pdf_index,read_pdf_page" {
		t.Errorf("a PDF read must offer its pair, not the whole set, got %v", two.OfferIDs)
	}
	if !strings.Contains(two.Text, "read_pdf_page (tool)") {
		t.Errorf("hint does not label a named tool as a tool: %q", two.Text)
	}
	if got := two.Counts[0].Tools; got != 1 {
		t.Errorf("matched tools = %d, want the 1 tool the router named", got)
	}

	// The whole set: a step that names every document tool offers every one.
	all := formatIntentHint(steps, catalogue, map[int][]string{0: documentToolIDs()}, nil)
	if len(all.OfferIDs) != len(documentToolIDs()) {
		t.Fatalf("offered ids = %v, want all %d document tools", all.OfferIDs, len(documentToolIDs()))
	}
	for _, id := range documentToolIDs() {
		found := false
		for _, have := range all.OfferIDs {
			if have == id {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("document tool %q was not offered: %v", id, all.OfferIDs)
		}
	}
}

// TestNewLazyToolsTravelAsPairsAndWithBrowserFamily pins the routing half of
// the 2026-12-15 lazy expansion: board and teammate travel as one pair, the
// two picture tools as another, task stands alone, and the browser-takeover
// skill offers the whole browser family plus cta_enumerate on both the push
// and pull paths.
func TestNewLazyToolsTravelAsPairsAndWithBrowserFamily(t *testing.T) {
	lr := &LoopRunner{Tools: tool.NewRegistry()}
	allow := []string{"board", "teammate", "analyze_image", "view_image", "task", "cta_enumerate", "browser_status"}
	for _, id := range allow {
		lr.Tools.Register(fakeCatalogTool{id: id, desc: id + " (test)"})
	}
	catalogue := lr.intentCatalogue(Agent{ID: "build", Tools: allow}, lr.Dir)
	steps := []session.IntentStep{{Step: "Coordinate the work", Status: session.IntentActive}}

	for _, tc := range []struct{ name, want string }{
		{"teammate", "board,teammate"},
		{"board", "board,teammate"},
		{"analyze_image", "analyze_image,view_image"},
		{"view_image", "analyze_image,view_image"},
		{"task", "task"},
	} {
		hint := formatIntentHint(steps, catalogue, map[int][]string{0: {tc.name}}, nil)
		if got := strings.Join(hint.OfferIDs, ","); got != tc.want {
			t.Errorf("naming %s offered %q, want %q", tc.name, got, tc.want)
		}
	}

	// The pull path resolves the same pairs by name.
	pull := resolveCapabilityMatches(catalogue, []string{"task", "teammate"}, nil)
	if got := strings.Join(pull.OfferIDs, ","); got != "board,task,teammate" {
		t.Errorf("pull-path matches offered %q, want board,task,teammate", got)
	}

	// Naming the browser-takeover skill offers the takeover family and
	// cta_enumerate, which reads the same paired live tab.
	browserIDs := browserTakeoverOfferIDs(lr, Agent{ID: "build", Tools: allow})
	found := false
	for _, id := range browserIDs {
		if id == "cta_enumerate" {
			found = true
		}
	}
	if !found {
		t.Fatalf("browser takeover offer ids = %v, want cta_enumerate among them", browserIDs)
	}
	browserCatalogue := append(append([]intentCandidate{}, catalogue...), intentCandidate{Kind: "skill", Name: browserTakeoverSkillName, Description: "drive Chrome"})
	hint := formatIntentHint(steps, browserCatalogue, map[int][]string{0: {browserTakeoverSkillName}}, browserIDs)
	if got := strings.Join(hint.OfferIDs, ","); !strings.Contains(got, "cta_enumerate") || !strings.Contains(got, "browser_status") {
		t.Errorf("browser-takeover skill offered %q, want the browser family including cta_enumerate", got)
	}
	browserPull := resolveCapabilityMatches(browserCatalogue, []string{browserTakeoverSkillName}, browserIDs)
	if got := strings.Join(browserPull.OfferIDs, ","); !strings.Contains(got, "cta_enumerate") || !strings.Contains(got, "browser_status") {
		t.Errorf("browser-takeover pull offered %q, want the browser family including cta_enumerate", got)
	}
}

// TestIntentCatalogueListsLazyToolsOneByOne pins the catalogue side: every lazy
// tool the agent actually holds is its own entry, so the router can name one
// without implying the rest, and a tool the registry or the allowlist does not
// reach is never suggested.
func TestIntentCatalogueListsLazyToolsOneByOne(t *testing.T) {
	lr := &LoopRunner{Tools: tool.NewRegistry()}
	lr.Tools.Register(fakeCatalogTool{id: "pdf_index", desc: "pdf pages"})
	lr.Tools.Register(fakeCatalogTool{id: "schedule", desc: "reminder"})

	partial := Agent{ID: "build", Tools: append([]string{"schedule"}, documentToolIDs()...)}
	names := candidateNames(lr.intentCatalogue(partial, lr.Dir))
	if !strings.Contains(names, "pdf_index:tool") {
		t.Errorf("a held tool is missing from the catalogue: %v", names)
	}
	if !strings.Contains(names, "schedule:tool") {
		t.Errorf("a held lazy tool is missing from the catalogue: %v", names)
	}
	for _, absent := range []string{"docx_index", "latex_to_pdf", "query_sheet", "read_pdf_page"} {
		if strings.Contains(names, absent) {
			t.Errorf("a tool the registry does not hold was catalogued: %v", names)
		}
	}

	for _, id := range documentToolIDs() {
		lr.Tools.Register(fakeCatalogTool{id: id, desc: "document tool"})
	}
	names = candidateNames(lr.intentCatalogue(partial, lr.Dir))
	for _, id := range documentToolIDs() {
		if !strings.Contains(names, id+":tool") {
			t.Errorf("held tool %q is missing from the catalogue: %v", id, names)
		}
	}

	// The allowlist still gates it: a registry holding the tools says nothing
	// about an agent that was never offered them.
	headless := Agent{ID: "task", Tools: []string{"schedule"}}
	if names := candidateNames(lr.intentCatalogue(headless, lr.Dir)); strings.Contains(names, "pdf_index") {
		t.Errorf("a tool outside the allowlist was catalogued: %v", names)
	}
}

// TestLazyToolDescriptionsNameTheirArtifacts pins the matcher-facing side of a
// lazy tool's description: it is the only text the router reads, and it competes
// with skills and MCP servers on the words a plan step uses. A description that
// drops a file extension or a common alias silently stops matching the steps
// that name the tool's artifacts — the tool still works, it just never arrives.
// The tool's own ToolDef.Description() is a different text and is not pinned
// here; editing it changes nothing the router sees.
func TestLazyToolDescriptionsNameTheirArtifacts(t *testing.T) {
	want := map[string][]string{
		"docx_index":     {".docx", "Word"},
		"read_docx_page": {".docx", "Word"},
		"pdf_index":      {".pdf", "PDF"},
		"read_pdf_page":  {"PDF", "pdf_index"},
		"latex_to_pdf":   {".tex", "LaTeX", "PDF", "complete LaTeX source"},
		"query_sheet":    {".csv", ".tsv", ".xlsx", ".xlsm", "Excel", "SQL", "200 rows", "100,000"},
		"schedule":       {"reminder", "list", "cancel", "fireAt"},
		"create_note":    {"wiki", "NoteAgent", "markdown note"},
		"analyze_video":  {".mp4", "video", "screencast"},
		"analyze_audio":  {".mp3", ".wav", ".m4a", "meeting", "voice note", "audio", "reason", "does not identify songs"},
		"analyze_image":  {".png", ".jpg", "screenshot", "chart", "diagram", "view_image"},
		"view_image":     {".png", ".jpg", "screenshot", "photo", "analyze_image"},
		"task":           {"sub-agent", "read-only", "investigation", "trace", "research", "teammate", "background"},
		"teammate":       {"teammate", "spawn", "parallel", "wait", "stop", "status", "disjoint"},
		"board":          {"board", "roster", "agent tree", "teammate", "post", "read"},
		"cta_enumerate":  {"Chrome tab", "button", "link", "input", "coordinates", "viewport", "webpage"},
	}
	if len(want) != len(lazyTools) {
		t.Fatalf("the pin covers %d tools, lazyTools has %d — add the new tool's description terms", len(want), len(lazyTools))
	}
	// query_sheet returns CSV rows, not charts — the router must not promise one.
	for _, lt := range lazyTools {
		if lt.ID == "query_sheet" && strings.Contains(strings.ToLower(lt.Description), "chart") {
			t.Errorf("query_sheet router promises charting the tool does not do: %q", lt.Description)
		}
	}
	for _, lt := range lazyTools {
		terms, ok := want[lt.ID]
		if !ok {
			t.Errorf("lazy tool %q has no description pin", lt.ID)
			continue
		}
		for _, term := range terms {
			if !strings.Contains(lt.Description, term) {
				t.Errorf("%s: matcher description does not name %q, so a step about one will not match: %q", lt.ID, term, lt.Description)
			}
		}
	}
}

// TestUpdateIntentPromptListsEveryLazyTool pins the hand-written inventory of
// lazy built-in tools in the matcher-on update_intent prompt: every lazyTools
// entry is named with its one-liner, and the block is absent when the matcher is
// off (then the wire withholds nothing, so the on-demand claim would be false).
// Adding a lazy tool without a line here fails the test.
func TestUpdateIntentPromptListsEveryLazyTool(t *testing.T) {
	on := updateIntentPrompt(true, true)
	for _, want := range []string{
		"**Built-in tools that arrive on demand.**",
		"not on the wire yet",
		"Never call one before it is offered",
	} {
		if !strings.Contains(on, want) {
			t.Errorf("updateIntentPrompt(true, true) is missing %q", want)
		}
	}
	for _, lt := range lazyTools {
		if !strings.Contains(on, "\""+lt.ID+"\"") {
			t.Errorf("updateIntentPrompt(true, true) never names lazy tool %q — add its one-liner to the inventory", lt.ID)
		}
	}
	off := updateIntentPrompt(true, false)
	if strings.Contains(off, "**Built-in tools that arrive on demand.**") {
		t.Error("matcher-off updateIntentPrompt carries the on-demand inventory, but nothing is withheld there")
	}
	for _, lt := range lazyTools {
		if strings.Contains(off, "\""+lt.ID+"\"") {
			t.Errorf("matcher-off updateIntentPrompt names lazy tool %q, but it is on the wire there", lt.ID)
		}
	}
}

func candidateNames(cs []intentCandidate) string {
	names := make([]string, 0, len(cs))
	for _, c := range cs {
		names = append(names, c.Name+":"+c.Kind)
	}
	return strings.Join(names, ",")
}

// TestProjectIndexPrompt_KeepsTheVideoToolWithItsHolders pins both halves of
// the seam around analyze_video. It stays lazy for the build agent, whose
// prompt states how it arrives on demand, and the subagent holds it eagerly
// beside the two picture tools because it never runs the matcher, so its
// prompt carries the first-request wording. The note agent holds neither, so
// its prompt never names the tool.
func TestProjectIndexPrompt_KeepsTheVideoToolWithItsHolders(t *testing.T) {
	if build := projectIndexPrompt("build", true, true); !strings.Contains(build, "analyze_video") {
		t.Error("the build prompt does not name analyze_video, so the recording rule is never stated")
	}
	if note := projectIndexPrompt("note", true, true); strings.Contains(note, "analyze_video") {
		t.Error("projectIndexPrompt(\"note\") names analyze_video, but NoteAgent does not hold it")
	}
	sub := projectIndexPrompt("subagent", false, true)
	if !strings.Contains(sub, "analyze_video") {
		t.Error("the subagent prompt does not name analyze_video, so its recording rule is never stated")
	}
	if !strings.Contains(sub, "Both are on the wire from the first request") || strings.Contains(sub, "arrive on the wire") {
		t.Error("the subagent prompt must state the recording tools are eager, not promise an on-demand arrival")
	}
	for _, id := range NoteAgent.Tools {
		if id == "analyze_video" {
			t.Error("NoteAgent lists analyze_video; only build (matcher) and subagent (eager) hold it")
		}
	}
}

// TestProjectIndexPrompt_KeepsTheAudioToolWithItsHolders is the audio twin
// of the video pin above: lazy for build (its prompt sentence carries the
// on-demand clause), eager for the subagent (first-request wording), absent
// from the note agent.
func TestProjectIndexPrompt_KeepsTheAudioToolWithItsHolders(t *testing.T) {
	build := projectIndexPrompt("build", true, true)
	if !strings.Contains(build, "analyze_audio") {
		t.Error("the build prompt does not name analyze_audio, so the recording rule is never stated")
	}
	if !strings.Contains(build, "you can reason over") {
		t.Error("the build prompt frames analyze_audio as transcription only, so the main agent will not reach for it to analyze or reason over an audio file")
	}
	if !strings.Contains(build, "extracts a video file's audio track internally") {
		t.Error("the build prompt does not say analyze_audio accepts a video file and extracts its audio track internally, so the main agent will not reach for it to hear a video's audio")
	}
	if note := projectIndexPrompt("note", true, true); strings.Contains(note, "analyze_audio") {
		t.Error("projectIndexPrompt(\"note\") names analyze_audio, but NoteAgent does not hold it")
	}
	sub := projectIndexPrompt("subagent", false, true)
	if !strings.Contains(sub, "analyze_audio") {
		t.Error("the subagent prompt does not name analyze_audio, so its recording rule is never stated")
	}
	if !strings.Contains(sub, "you can reason over") || !strings.Contains(sub, "extracts a video file's audio track internally") {
		t.Error("the subagent prompt lost the audio analysis wording")
	}
	if !strings.Contains(sub, "Both are on the wire from the first request") || strings.Contains(sub, "arrive on the wire") {
		t.Error("the subagent prompt must state the recording tools are eager, not promise an on-demand arrival")
	}
	for _, id := range NoteAgent.Tools {
		if id == "analyze_audio" {
			t.Error("NoteAgent lists analyze_audio; only build (matcher) and subagent (eager) hold it")
		}
	}
}

// TestProjectIndexPrompt_TellsTheBuildAgentToolsArriveOnDemand pins the prompt in
// step with the wire: the build agent's document rule must say the tools arrive
// on demand with a plan step, because step one no longer carries them. A note
// agent holds them from the first request, so the same sentence would be false
// there.
func TestProjectIndexPrompt_TellsTheBuildAgentToolsArriveOnDemand(t *testing.T) {
	build := projectIndexPrompt("build", true, true)
	if !strings.Contains(build, "arrive on the wire on demand") {
		t.Error("the build prompt does not say the document tools arrive on demand with a plan step")
	}
	if note := projectIndexPrompt("note", true, true); strings.Contains(note, "arrive on the wire") {
		t.Error("the note prompt promises an on-demand arrival, but that agent holds the tools from step one")
	}
}

// TestProjectIndexPrompt_KeepsThePictureToolsWithTheirHolders pins the picture
// tools' move to lazy (2026-12-15): the build prompt tells the agent the pair
// arrives on demand, while the note and subagent prompts — eager holders that
// never run the matcher — keep the first-request wording and name both tools.
func TestProjectIndexPrompt_KeepsThePictureToolsWithTheirHolders(t *testing.T) {
	build := projectIndexPrompt("build", true, true)
	if strings.Contains(build, "\"analyze_image\" is on the wire from the first request") {
		t.Error("the build prompt still says analyze_image is on the wire from the first request")
	}
	if !strings.Contains(build, "\"analyze_image\" and \"view_image\" arrive on the wire on demand") {
		t.Error("the build prompt does not tell the agent the picture tools arrive on demand")
	}
	for _, role := range []string{"note", "subagent"} {
		p := projectIndexPrompt(role, true, true)
		if strings.Contains(p, "arrive on the wire") {
			t.Errorf("%s prompt promises an on-demand arrival, but it holds both picture tools from step one", role)
		}
		if !strings.Contains(p, "\"analyze_image\" is on the wire from the first request") || !strings.Contains(p, "\"view_image\"") {
			t.Errorf("%s prompt lost the first-request picture wording", role)
		}
	}
}

// TestBoardPromptTellsTheOrchestrationToolsArriveOnDemand pins the prompt half
// of the board/teammate/task move to lazy: the build agent's orchestration
// section names all three as on-demand and gives both ways to bring them in.
func TestBoardPromptTellsTheOrchestrationToolsArriveOnDemand(t *testing.T) {
	p := boardPrompt()
	for _, want := range []string{
		"`board`, `teammate` and `task` arrive on the wire on demand",
		"`skill_mcp_tool_matcher` query",
		"Once offered, they stay on the wire for the rest of the turn",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("board prompt missing %q", want)
		}
	}
}

// lazyDocProvider scripts one matcher turn: the first request answers with an
// update_intent call whose step describes a PDF, the routing completion (the
// only request that carries no tools) names read_pdf_page, and the rest finish.
// It records the tool names of every request that carried tools, so the test can
// watch exactly which tools arrive.
type lazyDocProvider struct {
	mu    sync.Mutex
	calls int
	names [][]string
}

func (p *lazyDocProvider) ID() string { return "mock" }

func (p *lazyDocProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock", ContextWindow: 128000}}
}

func (p *lazyDocProvider) StreamChat(_ context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	p.mu.Lock()
	call := p.calls
	p.calls++
	routing := len(req.Tools) == 0
	if !routing {
		names := make([]string, 0, len(req.Tools))
		for _, def := range req.Tools {
			names = append(names, def.Name)
		}
		p.names = append(p.names, names)
	}
	p.mu.Unlock()

	ch := make(chan provider.StreamEvent, 8)
	go func() {
		defer close(ch)
		switch {
		case routing:
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: `{"matches":[{"step":0,"names":["read_pdf_page"]}]}`}
			fr := "stop"
			ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
		case call == 0:
			callID := "intent_call"
			ch <- provider.StreamEvent{Type: provider.EventToolCallStart, ToolCallID: callID, ToolName: "update_intent"}
			input, _ := json.Marshal(map[string]any{"steps": []map[string]any{{
				"step":        "Read the invoice",
				"status":      session.IntentActive,
				"description": "Open invoice.pdf page by page and extract the line items",
			}}})
			ch <- provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCallID: callID, ToolInput: input}
			ch <- provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCallID: callID}
			fr := "tool_use"
			ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
		default:
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: "done"}
			fr := "stop"
			ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
		}
	}()
	return ch, nil
}

// TestRunLoop_PDFPairOfferedByMatcher is the end-to-end proof: a plan step that
// reads a PDF puts the PDF pair on the next provider request, while the rest of
// the document tools and schedule stay off it. The offer follows the step, not a
// fixed group. The picture pair (analyze_image/view_image) is lazy too — like
// the new orchestration tools it stays off the wire until a step describes it.
func TestRunLoop_PDFPairOfferedByMatcher(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	// Pre-seed the capability record so resolveImageSupport doesn't spend a
	// probe StreamChat call, which would offset the call counter.
	if err := session.SetModelCapability(database, &session.ModelCapability{ImagesProbed: true, ModelID: "mock-model", SupportsImages: false, ProbedAt: session.Now()}); err != nil {
		t.Fatalf("set capability: %v", err)
	}

	store := session.NewStore(database)
	reg := provider.NewRegistry()
	mock := &lazyDocProvider{}
	reg.Register(mock)

	tools := tool.NewRegistry()
	tools.Register(browserIntentTool{}) // the noop update_intent the browser lazy test uses
	for _, id := range documentToolIDs() {
		tools.Register(fakeCatalogTool{id: id, desc: "document tool (test)"})
	}
	tools.Register(fakeCatalogTool{id: "schedule", desc: "reminder (test)"})
	tools.Register(fakeCatalogTool{id: "analyze_image", desc: "vision (test)"})
	tools.Register(fakeCatalogTool{id: "view_image", desc: "image (test)"})
	tools.Register(fakeCatalogTool{id: "task", desc: "subagent (test)"})
	tools.Register(fakeCatalogTool{id: "cta_enumerate", desc: "cta (test)"})

	lr := &LoopRunner{
		Store:    store,
		Bus:      bus.New(64),
		Registry: reg,
		Tools:    tools,
		Dir:      t.TempDir(),
		MaxSteps: 20,
	}

	sess := &session.Session{
		ID:          session.NewSessionID(),
		Directory:   t.TempDir(),
		Title:       "t",
		Model:       "mock-model",
		SessionType: "build",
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
	textData, _ := json.Marshal(session.TextPartData{Text: "read the invoice PDF"})
	if err := store.CreatePart(&session.Part{ID: session.NewPartID(), MessageID: userMsg.ID, SessionID: sess.ID, Type: session.PartText, Data: textData, CreatedAt: session.Now(), UpdatedAt: session.Now()}); err != nil {
		t.Fatalf("create user part: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- lr.RunLoop(context.Background(), sess.ID, "build", 0, 0) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunLoop returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RunLoop did not complete in time")
	}

	mock.mu.Lock()
	names := make([][]string, len(mock.names))
	copy(names, mock.names)
	mock.mu.Unlock()

	if len(names) != 2 {
		t.Fatalf("expected 2 tool-bearing requests (plan step + answer), got %d: %v", len(names), names)
	}

	has := func(wire []string, id string) bool {
		for _, n := range wire {
			if n == id {
				return true
			}
		}
		return false
	}

	first := names[0]
	if !has(first, "update_intent") {
		t.Errorf("the plan tool is missing from the matcher turn's first request; wire = %v", first)
	}
	for _, id := range append(documentToolIDs(), "schedule", "analyze_video", "analyze_audio", "create_note", "analyze_image", "view_image", "task", "cta_enumerate") {
		if has(first, id) {
			t.Errorf("lazy tool %q rode the wire before a plan step named one", id)
		}
	}

	second := names[1]
	for _, id := range []string{"pdf_index", "read_pdf_page"} {
		if !has(second, id) {
			t.Errorf("the PDF pair member %q is missing from the post-match wire; wire = %v", id, second)
		}
	}
	for _, id := range []string{"docx_index", "latex_to_pdf", "query_sheet", "read_docx_page", "schedule", "analyze_image", "view_image", "task", "cta_enumerate"} {
		if has(second, id) {
			t.Errorf("a tool the step never named rode the wire: %q; wire = %v", id, second)
		}
	}
}

// capabilityLookupProvider scripts the pull path end to end: the agent's first
// step calls skill_mcp_tool_matcher, the matcher answers with the PDF reader, and the
// next step is a plain answer. A routing completion is the one request carrying
// no tools, so it is recognised wherever it falls in the sequence.
type capabilityLookupProvider struct {
	mu    sync.Mutex
	agent int
	names [][]string
}

func (p *capabilityLookupProvider) ID() string { return "mock" }

func (p *capabilityLookupProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock", ContextWindow: 128000}}
}

func (p *capabilityLookupProvider) StreamChat(_ context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	routing := len(req.Tools) == 0
	p.mu.Lock()
	step := p.agent
	if !routing {
		names := make([]string, 0, len(req.Tools))
		for _, def := range req.Tools {
			names = append(names, def.Name)
		}
		p.names = append(p.names, names)
		p.agent++
	}
	p.mu.Unlock()

	ch := make(chan provider.StreamEvent, 8)
	go func() {
		defer close(ch)
		fr := "stop"
		switch {
		case routing:
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: `{"matches":[{"step":0,"names":["read_pdf_page"]}]}`}
			fr = "stop"
		case step == 0:
			callID := "capability_call"
			ch <- provider.StreamEvent{Type: provider.EventToolCallStart, ToolCallID: callID, ToolName: "skill_mcp_tool_matcher"}
			input, _ := json.Marshal(map[string]any{"description": "read the invoice pdf page by page and extract the line items"})
			ch <- provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCallID: callID, ToolInput: input}
			ch <- provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCallID: callID}
			fr = "tool_use"
		default:
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: "done"}
			fr = "stop"
		}
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	}()
	return ch, nil
}

// TestRunLoop_SkillMCPToolMatcherOffersMatchedTools is the end-to-end proof of the
// pull path: a tool call the agent makes itself puts the matched tools on the
// NEXT provider request, while the rest of the lazy set stays off it. This is
// the seam the plan matcher cannot cover — no plan step ever described this work.
func TestRunLoop_SkillMCPToolMatcherOffersMatchedTools(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := session.SetModelCapability(database, &session.ModelCapability{ImagesProbed: true, ModelID: "mock-model", SupportsImages: false, ProbedAt: session.Now()}); err != nil {
		t.Fatalf("set capability: %v", err)
	}

	store := session.NewStore(database)
	reg := provider.NewRegistry()
	mock := &capabilityLookupProvider{}
	reg.Register(mock)

	tools := tool.NewRegistry()
	tools.Register(browserIntentTool{}) // the noop update_intent the other lazy tests use
	for _, id := range documentToolIDs() {
		tools.Register(fakeCatalogTool{id: id, desc: "document tool (test)"})
	}
	tools.Register(fakeCatalogTool{id: "schedule", desc: "reminder (test)"})
	tools.Register(fakeCatalogTool{id: "analyze_image", desc: "vision (test)"})

	lr := &LoopRunner{
		Store:    store,
		Bus:      bus.New(64),
		Registry: reg,
		Tools:    tools,
		Dir:      t.TempDir(),
		MaxSteps: 20,
	}
	tools.Register(tool.SkillMCPToolMatcher{Find: lr.MatchCapabilities})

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
	textData, _ := json.Marshal(session.TextPartData{Text: "pull the line items out of the invoice"})
	if err := store.CreatePart(&session.Part{ID: session.NewPartID(), MessageID: userMsg.ID, SessionID: sess.ID, Type: session.PartText, Data: textData, CreatedAt: session.Now(), UpdatedAt: session.Now()}); err != nil {
		t.Fatalf("create user part: %v", err)
	}

	// Warm the system prompt's cached LaTeX probe before the timer starts: a
	// cold scan runs kpsewhich dozens of times and would otherwise race the
	// deadline below.
	getLatexEnv()

	done := make(chan error, 1)
	go func() { done <- lr.RunLoop(context.Background(), sess.ID, "build", 0, 0) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunLoop returned error: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("RunLoop did not complete in time")
	}

	mock.mu.Lock()
	names := make([][]string, len(mock.names))
	copy(names, mock.names)
	mock.mu.Unlock()
	if len(names) != 2 {
		t.Fatalf("expected 2 tool-bearing requests (lookup + answer), got %d: %v", len(names), names)
	}

	has := func(wire []string, id string) bool {
		for _, n := range wire {
			if n == id {
				return true
			}
		}
		return false
	}
	first := names[0]
	if !has(first, "skill_mcp_tool_matcher") {
		t.Errorf("the lookup tool is missing from the first request; wire = %v", first)
	}
	for _, id := range []string{"pdf_index", "read_pdf_page", "query_sheet", "schedule", "analyze_image", "view_image", "task", "cta_enumerate"} {
		if has(first, id) {
			t.Errorf("lazy tool %q rode the wire before anything matched it", id)
		}
	}

	second := names[1]
	for _, id := range []string{"pdf_index", "read_pdf_page"} {
		if !has(second, id) {
			t.Errorf("the matched PDF pair member %q is missing from the post-lookup wire; wire = %v", id, second)
		}
	}
	for _, id := range []string{"docx_index", "latex_to_pdf", "query_sheet", "read_docx_page", "schedule", "analyze_image", "view_image", "task", "cta_enumerate"} {
		if has(second, id) {
			t.Errorf("a tool neither matched rode the wire: %q; wire = %v", id, second)
		}
	}
}
