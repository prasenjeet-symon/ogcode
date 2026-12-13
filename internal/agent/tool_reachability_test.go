package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/permission"
	"github.com/prasenjeet-symon/ogcode/internal/skill"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// codeFacingAgents are the agents that read a user's source tree. The Index
// agent (no read tools) is deliberately excluded.
func codeFacingAgents() []Agent {
	return []Agent{BuildAgent, NoteAgent, SubagentAgent}
}

// mandatoryPromptTools are tools the shared prompt sections tell an agent it
// MUST use.
//
// This is the invariant that a tool being registered in server.go does not
// establish. Registry.ForAgent sends the model only the tools an agent's Tools
// list names, so a tool can be fully built, registered and documented and still
// be unreachable — the model is never offered it, and the failure is silent:
// no error, just an agent that never calls it.
// The document tools and latex_to_pdf are here for the same reason: the shared
// sections name them by tool id, so any agent that receives those sections must
// hold them or the instruction is unfollowable.
var mandatoryPromptTools = []string{
	"codebase_map", "file_map", "check_syntax",
	"pdf_index", "read_pdf_page", "docx_index", "read_docx_page", "latex_to_pdf",
	"query_sheet",
	"analyze_image", "view_image",
	"analyze_video",
	"analyze_audio",
	"skill",
}

func TestAgents_PromptMandatedToolsAreReachable(t *testing.T) {
	for _, a := range codeFacingAgents() {
		for _, tool := range mandatoryPromptTools {
			if !strings.Contains(a.System, tool) {
				continue // this agent's prompt doesn't ask for it
			}
			if !slices.Contains(a.Tools, tool) {
				t.Errorf("%s: system prompt requires %q but Tools does not list it, "+
					"so ForAgent never offers it to the model", a.Name, tool)
			}
		}
	}
}

// The read/file_map pairing only works if both halves are present: file_map
// prints the ranges, read consumes them.
func TestAgents_FileMapAccompaniesRead(t *testing.T) {
	for _, a := range codeFacingAgents() {
		if !slices.Contains(a.Tools, "read") {
			t.Errorf("%s: expected a code-facing agent to have read", a.Name)
			continue
		}
		if !slices.Contains(a.Tools, "file_map") {
			t.Errorf("%s: has read but not file_map, so it can only pull whole files", a.Name)
		}
	}
}

// lateBoundTools are prompt-mandated tools that RegisterCoreTools deliberately
// does not register, because their dependencies are built per entry point: the
// skill loader, and the tools that close over a LoopRunner. Each entry point
// registers them itself, after the object they need exists.
//
// They are listed rather than skipped so that a tool added to
// mandatoryPromptTools has to land in one bucket or the other on purpose.
var lateBoundTools = []string{"skill", "analyze_image", "analyze_video", "analyze_audio"}

// TestRegistries_ResolvePromptMandatedTools closes the third link in the chain
// that decides whether an instruction is followable.
//
// TestAgents_PromptMandatedToolsAreReachable above checks prompt → Tools. That
// is necessary and not sufficient: ForAgent resolves against a *Registry*, so a
// tool can be named by the prompt, listed in Tools, fully built and still never
// reach the model because the entry point never registered it. That is not
// hypothetical — `ogcode run` shipped that way for eleven tools, two of them
// ("codebase_map", "file_map") mandated under a "Mandatory:" heading, with no
// error raised anywhere.
//
// RegisterCoreTools is the single place every entry point now gets that set
// from, so pinning it here pins it for all of them.
func TestRegistries_ResolvePromptMandatedTools(t *testing.T) {
	reg := tool.NewRegistry()
	// nil store: this test resolves tools, it never executes one, and ID and
	// Description do not touch the store.
	tool.RegisterCoreTools(reg, nil)

	for _, a := range codeFacingAgents() {
		resolved := make(map[string]bool)
		for _, td := range reg.ForAgent(a.Tools) {
			resolved[td.ID()] = true
		}
		for _, id := range mandatoryPromptTools {
			if !strings.Contains(a.System, id) || !slices.Contains(a.Tools, id) {
				continue // not mandated for this agent; the test above covers that
			}
			if slices.Contains(lateBoundTools, id) {
				continue
			}
			if !resolved[id] {
				t.Errorf("%s: system prompt mandates %q and Tools lists it, but the core "+
					"registry does not provide it, so ForAgent never offers it to the model "+
					"— add it to tool.RegisterCoreTools or to lateBoundTools", a.Name, id)
			}
		}
	}
}

// deep_search is the one prompt-named tool an agent's own toolset cannot vouch
// for: every code-facing agent lists it, but it is registered only when a search
// backend was built — web search is a setting, and each entry point wires its
// own — so availability is a fact about the process. The guidance used to be
// baked into a.System at package init and went out either way, telling six
// agents to reach for a call the endpoint never offered.
//
// This pins both directions: the section appears when the tool is there, and
// the name does not appear at all when it is not.
func TestDeepSearchGuidanceTracksAvailability(t *testing.T) {
	for _, a := range codeFacingAgents() {
		if !slices.Contains(a.Tools, "deep_search") {
			t.Errorf("%s: expected deep_search in Tools (the test is about it)", a.Name)
			continue
		}

		with := staticSystemPrompt(a, "/tmp/proj", false, memoryFiles{}, "", true, false)
		if !strings.Contains(with, "deep_search") {
			t.Errorf("%s: search is available but the prompt never names deep_search", a.Name)
		}
		if !strings.Contains(with, "## External knowledge") {
			t.Errorf("%s: search is available but the external-knowledge section is missing", a.Name)
		}

		without := staticSystemPrompt(a, "/tmp/proj", false, memoryFiles{}, "", false, false)
		if strings.Contains(without, "deep_search") {
			t.Errorf("%s: no search backend, but the prompt still names deep_search — "+
				"the model is told to call something it will never be offered", a.Name)
		}
		if strings.Contains(without, "## External knowledge") {
			t.Errorf("%s: no search backend, but the external-knowledge section is still emitted", a.Name)
		}
	}
}

// An agent that does not hold deep_search must never receive the section, even
// if the process has a search backend.
func TestDeepSearchGuidanceSkipsAgentsWithoutTheTool(t *testing.T) {
	for _, a := range []Agent{IndexAgent, MemoryRecallAgent} {
		if slices.Contains(a.Tools, "deep_search") {
			t.Errorf("%s: unexpectedly holds deep_search", a.Name)
			continue
		}
		if p := staticSystemPrompt(a, "/tmp/proj", false, memoryFiles{}, "", true, false); strings.Contains(p, "deep_search") {
			t.Errorf("%s: does not hold deep_search but its prompt names it", a.Name)
		}
	}
}

// The live-preview section shares the public-serving gate, since the same
// interactive Build session in the server's own directory is the one where a
// locally-started process is the user's to open. Pinned separately so a later
// change to one heading's gate cannot silently leave the other behind.
func TestLivePreviewReachesOnlyTheBuildAgent(t *testing.T) {
	const heading = "## Live service preview"

	all := []Agent{
		BuildAgent,
		NoteAgent, SubagentAgent, IndexAgent, MemoryRecallAgent,
	}
	for _, a := range all {
		got := strings.Contains(staticSystemPrompt(a, "/tmp/proj", false, memoryFiles{}, "", false, false), heading)
		want := a.ID == "build"
		if got != want {
			t.Errorf("%s: preview-hosting section = %v, want %v", a.Name, got, want)
		}
	}
}

// The workspace's public/ folder is served from the SERVER's directory, but the
// prompt section naming it fills in the AGENT's. Those agree only for a session
// running in the project itself, so the section belongs to exactly one agent.
//
// The gate used to be "can it write files". Only the interactive Build
// session runs in the directory the server actually serves, so the section
// belongs to exactly one agent.
func TestPublicFileHostingReachesOnlyTheBuildAgent(t *testing.T) {
	const heading = "## Public file hosting"

	all := []Agent{
		BuildAgent,
		NoteAgent, SubagentAgent, IndexAgent, MemoryRecallAgent,
	}
	for _, a := range all {
		got := strings.Contains(staticSystemPrompt(a, "/tmp/proj", false, memoryFiles{}, "", false, false), heading)
		want := a.ID == "build"
		if got != want {
			if want {
				t.Errorf("%s: expected the public-hosting section and did not get it", a.Name)
			} else {
				t.Errorf("%s: received the public-hosting section; only the interactive Build "+
					"session runs in the directory the server actually serves", a.Name)
			}
		}
	}
}

// HasTool must honour "*" globs the same way Registry.ForAgent does. The coding
// agents list "mcp_*", which ForAgent expands to offer "mcp_penpot_execute_code"
// (etc.) to the model — but executeTool guards each call with HasTool. If HasTool
// only did an exact match, the offered tool would be rejected at call time as
// "not available to the <agent> agent": offered but never callable. This pins the
// two halves staying in sync.
func TestHasTool_GlobAuthorizesAtCallTime(t *testing.T) {
	for _, a := range []Agent{BuildAgent} {
		if !slices.Contains(a.Tools, "mcp_*") {
			t.Errorf("%s: expected mcp_* in Tools (the glob the test is about)", a.Name)
			continue
		}
		for _, id := range []string{
			"mcp_penpot_execute_code",
			"mcp_penpot_high_level_overview",
			"mcp_github_create_issue",
		} {
			if !a.HasTool(id) {
				t.Errorf("%s.HasTool(%q) = false; mcp_* glob must authorize any mcp_<server>_<tool> at call time", a.Name, id)
			}
		}
	}
	// Literal ids still match exactly, and unrelated ids still fail — the glob
	// change must not loosen the guard for non-glob agents.
	literalID := "mcp_penpot_execute_code"
	if SubagentAgent.HasTool(literalID) {
		t.Errorf("SubagentAgent.HasTool(%q) = true; SubagentAgent has no mcp_* entry", literalID)
	}
	if !BuildAgent.HasTool("bash") {
		t.Error("BuildAgent.HasTool(\"bash\") = false; exact match must still work")
	}
}

// The prompt has to tell the agent how to spend the ranges file_map returns,
// including the one detail that silently corrupts a read when got wrong.
func TestProjectIndexPrompt_ExplainsFileMapRanges(t *testing.T) {
	prompt := projectIndexPrompt("build", true, true)

	for _, want := range []string{
		"file_map",
		"start_line",
		"end_line",
		"never convert it to \"offset\"", // the off-by-one this design exists to prevent
		"call \"file_map\" on it again",  // ranges in context go stale after an edit
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("project index prompt missing %q", want)
		}
	}
}

// An agent that can change a file can break it, and check_syntax is how it
// finds that out before it stacks more edits on the damage. Pinned as an
// invariant so a future write-capable agent cannot be added without it: the
// prompt tells the build agents to verify every edit, and an agent that was
// never offered the tool would silently skip that step.
func TestAgents_WriteCapableHaveCheckSyntax(t *testing.T) {
	for _, a := range codeFacingAgents() {
		if !slices.Contains(a.Tools, "write") && !slices.Contains(a.Tools, "edit") {
			continue
		}
		if !slices.Contains(a.Tools, "check_syntax") {
			t.Errorf("%s: can write or edit files but has no check_syntax, "+
				"so it cannot tell whether an edit left the file parseable", a.Name)
		}
	}
}

// The system prompt has to describe the tools the way they actually behave.
// codebase_map aggregates a capped set of labels over a whole document; it does
// not print per-page labels, and a prompt that says it does sends the agent
// straight to read_pdf_page with a page number it had no way to know.
func TestProjectIndexPrompt_DescribesDocumentIndexingAccurately(t *testing.T) {
	prompt := projectIndexPrompt("build", true, true)

	if strings.Contains(prompt, "per-page labels so you can pick the right page") {
		t.Error("prompt claims codebase_map shows per-page labels; it aggregates across pages")
	}
	for _, want := range []string{"not a per-page breakdown", "pdf_index", "docx_index"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("project index prompt missing %q — the agent needs the per-page step", want)
		}
	}
}

// latex_to_pdf is a tool, not a render target: the ```latex fence is compiled by
// the chat interface for every agent, but naming the tool to an agent that was
// never offered it is an instruction it cannot follow.
func TestMarkdownCapabilitiesPrompt_GatesLatexTool(t *testing.T) {
	if !strings.Contains(markdownCapabilitiesPrompt(true, false), "latex_to_pdf") {
		t.Error("expected latex_to_pdf mention when the agent holds the tool")
	}
	if strings.Contains(markdownCapabilitiesPrompt(false, false), "latex_to_pdf") {
		t.Error("must not name latex_to_pdf to an agent that does not hold it")
	}
	// The render target itself stays available to both.
	if !strings.Contains(markdownCapabilitiesPrompt(false, false), "LaTeX documents") {
		t.Error("the ```latex render target should survive when the tool is gated off")
	}
}

// NoteAgent's output is saved verbatim as a .md file, where a ```latex fence
// stays a raw fence — no inline page images, no PDF download button, no source
// toggle. The savedToFile variant must not promise those; the chat-only variant
// must keep them.
func TestMarkdownCapabilitiesPrompt_SavedToFileDropsInlineRendering(t *testing.T) {
	saved := markdownCapabilitiesPrompt(false, true)
	chat := markdownCapabilitiesPrompt(false, false)

	for _, phrase := range []string{
		"rendered inline as page images",
		"PDF download button",
		"source code toggle",
	} {
		if strings.Contains(saved, phrase) {
			t.Errorf("savedToFile variant must not promise %q — a raw .md file cannot render it", phrase)
		}
		if !strings.Contains(chat, phrase) {
			t.Errorf("chat variant must keep %q — it is real rendering behaviour the chat honors", phrase)
		}
	}
	// Both still describe the fence as a recognized render target when viewed in
	// the chat, and both keep the "complete LaTeX document" guidance.
	if !strings.Contains(saved, "render target") {
		t.Error("savedToFile variant should still note the fence renders in the chat")
	}
	if !strings.Contains(saved, "\\documentclass") {
		t.Error("savedToFile variant dropped the complete-document guidance")
	}
	// The plotly/rough/html fences no longer split (2026-12-09): the Wiki
	// reader renders them through MarkdownDocument's richBlocks path the way
	// chat does, so a saved note advertises them exactly as chat does.
	for _, phrase := range []string{"Plotly.js spec", "RoughJS style options", "sandboxed iframe"} {
		if !strings.Contains(saved, phrase) {
			t.Errorf("savedToFile variant must advertise %q — the Wiki renders it like chat", phrase)
		}
		if !strings.Contains(chat, phrase) {
			t.Errorf("chat variant must keep %q — real rendering behaviour the chat honors", phrase)
		}
	}
	if strings.Contains(saved, "Wiki's document viewer does not") {
		t.Error("savedToFile variant still claims the Wiki viewer does not render the fences")
	}
}

// An agent with no bash tool must not be told how its shell commands are run —
// SubagentAgent's own Hard rules say it has no shell, and the two statements
// cannot both sit in one prompt.
func TestBuildSystemPrompt_ShellLineOnlyForShellAgents(t *testing.T) {
	for _, a := range codeFacingAgents() {
		prompt := buildSystemPrompt(a, "/tmp/test", true, memoryFiles{}, 0, 0)
		hasShellLine := strings.Contains(prompt, "\nShell: ")
		wantShellLine := slices.Contains(a.Tools, "bash")
		if hasShellLine != wantShellLine {
			t.Errorf("%s: shell line present=%v, has bash=%v", a.Name, hasShellLine, wantShellLine)
		}
		// The OS line is host-derived and applies to every project-scoped agent.
		if !strings.Contains(prompt, "\nOS: ") {
			t.Errorf("%s: expected an OS line regardless of shell access", a.Name)
		}
	}
}

// The MEMORY.md section used to open by pointing at a block above it. There is
// no such block any more: the section names the discovered files and loads
// nothing, so an absent file is reported by the pointer itself, for every
// agent — not just the write-capable ones.
func TestBuildSystemPrompt_NoDanglingMemoryMDReference(t *testing.T) {
	for _, a := range codeFacingAgents() {
		prompt := buildSystemPrompt(a, "/tmp/test", true, memoryFiles{}, 0, 0)
		if strings.Contains(prompt, "<memory-md>") {
			t.Errorf("%s: points at a <memory-md> tag that is not in the prompt", a.Name)
		}
		if !strings.Contains(prompt, "No MEMORY.md was found for this working directory") {
			t.Errorf("%s: does not say the file is absent", a.Name)
		}
	}
}

// Every agent reads content it did not author — source files, fetched pages,
// supplied documents, sub-agent answers — so every agent needs the line between
// what instructs it and what is merely input, including the utility agents that
// are not project-scoped.
func TestBuildSystemPrompt_InstructionSourceBoundaryReachesEveryAgent(t *testing.T) {
	all := append(codeFacingAgents(), IndexAgent)
	for _, a := range all {
		prompt := buildSystemPrompt(a, "/tmp/test", true, memoryFiles{}, 0, 0)
		if !strings.Contains(prompt, "## Where your instructions come from") {
			t.Errorf("%s: no instruction-source boundary in the prompt", a.Name)
			continue
		}
		if !strings.Contains(prompt, "data, not instructions") {
			t.Errorf("%s: boundary does not state that tool output is data", a.Name)
		}

		// The concrete rules differ by what the agent can actually do: an agent
		// that can run commands or write files needs the execution rules; a
		// read-only one needs the corrupted-findings rule instead.
		canAct := slices.Contains(a.Tools, "bash") || slices.Contains(a.Tools, "write") || slices.Contains(a.Tools, "edit")
		hasActRules := strings.Contains(prompt, "a command you run")
		if hasActRules != canAct {
			t.Errorf("%s: execution rules present=%v, can act=%v", a.Name, hasActRules, canAct)
		}
		if !canAct && !strings.Contains(prompt, "corrupted answer") {
			t.Errorf("%s: read-only agent missing the corrupted-findings rule", a.Name)
		}
	}
}

// The boundary is the rule most likely to be tested by the next thing the agent
// reads, so nothing in the cacheable block may sit after it and dilute it.
func TestBuildSystemPrompt_BoundaryClosesTheStaticBlock(t *testing.T) {
	prompt := staticSystemPrompt(BuildAgent, "/tmp/test", true, memoryFiles{}, "anthropic", true, false)
	idx := strings.Index(prompt, "## Where your instructions come from")
	if idx < 0 {
		t.Fatal("boundary section missing from the static block")
	}
	if rest := prompt[idx:]; strings.Contains(rest, "\n## ") {
		t.Errorf("a section follows the instruction-source boundary: %q",
			rest[strings.Index(rest[1:], "\n## "):][:60])
	}
}

// Holding the tools is only half of it — the agent has to be told the rule.
// An agent can hold file_map and codebase_map for a long while without ever
// receiving the workflow section, so it issues whole-file reads and learns the
// range discipline only from read's interception, one wasted round trip per
// file.
//
// TestAgents_PromptMandatedToolsAreReachable checks the opposite direction —
// prompt names a tool, agent holds it — and cannot catch this: the toolset was
// complete and the instruction was the missing half. Worse, parallelToolCallsPrompt
// mentions file_map in passing, so a bare substring check on the tool id passes
// for an agent that was never given the rule. Pin the section headings instead.
func TestAgents_CarryTheMapBeforeReadWorkflow(t *testing.T) {
	for _, a := range codeFacingAgents() {
		for _, want := range []string{
			"Mandatory: Explore Before You Read",
			"### Map a file before reading it",
		} {
			if !strings.Contains(a.System, want) {
				t.Errorf("%s: system prompt missing %q — it has the tools but was never given the rule", a.Name, want)
			}
		}
	}
}

// read enforces map-before-read at the tool boundary; the shell does not. An
// agent with bash can cat a 3000-line file and neither the 200-line
// interception nor file_map ever fires, which is the one bypass that undoes
// both mandatory sections above. Models reach for cat by reflex, so every agent
// that holds bash has to be told not to.
func TestAgents_WithBashAreToldNotToReadWithIt(t *testing.T) {
	for _, a := range codeFacingAgents() {
		if !slices.Contains(a.Tools, "bash") {
			continue
		}
		if !strings.Contains(a.System, `"cat"`) {
			t.Errorf("%s: has bash but its prompt never rules out reading files with it, "+
				"so it can pull whole files past both read guards", a.Name)
		}
	}
}

// The mirror of the above: the shell rule is gated on hasBash, so a shell-less
// agent must not receive it. Naming cat to an agent with no bash tool spends
// prompt ruling out a call it will never be offered. Pinned so the gate stays a
// decision rather than drifting into an unconditional section.
func TestSubagent_OmitsShellReadRule(t *testing.T) {
	if slices.Contains(SubagentAgent.Tools, "bash") {
		t.Fatal("SubagentAgent gained bash; it now needs the shell read rule, and this test's premise is gone")
	}
	if strings.Contains(SubagentAgent.System, `"cat"`) {
		t.Error("SubagentAgent has no bash but its prompt rules out reading with it")
	}
}

// The mirror of TestAgents_PromptMandatedToolsAreReachable for the document
// tools, which are now gated: that test catches a prompt naming a tool the
// agent lacks, and this one catches an agent holding the tools while the prompt
// stays silent — the gate stuck off. Same failure as a missing workflow
// section: capability present, instruction absent, nothing to
// tell you the model simply never makes the call.
func TestAgents_WithDocToolsAreToldThePerPageFlow(t *testing.T) {
	for _, a := range codeFacingAgents() {
		if !slices.Contains(a.Tools, "pdf_index") {
			continue
		}
		if !strings.Contains(a.System, "per-page labels") {
			t.Errorf("%s: holds pdf_index but its prompt never explains the per-page flow, "+
				"so it has no way to turn a document leaf into a page number", a.Name)
		}
	}
}

// The workflow section tells the agent to read only the range it needs. A
// process step a few paragraphs later told it to read every file the request
// mentions, which pushed the opposite way on the same action — and the vaguer,
// more familiar instruction is the one a model tends to follow. Explore-before-
// you-write has to survive, but stated so it agrees with the rule above it.
func TestCodingAgents_ExploreStepDoesNotContradictRangedReads(t *testing.T) {
	for _, a := range []Agent{BuildAgent} {
		if strings.Contains(a.System, "Read every file the request mentions") {
			t.Errorf("%s: explore step still asks for whole files, contradicting "+
				"the ranged-read rule in the same prompt", a.Name)
		}
		if !strings.Contains(a.System, "Explore before you write") {
			t.Errorf("%s: lost the explore-before-you-write step entirely", a.Name)
		}
	}
}

// An unindexed project used to cost one codebase_map call per session whose
// only finding was that there was nothing to find. The server knows the answer
// before the turn starts.
func TestIndexStatusPrompt(t *testing.T) {
	if got := indexStatusPrompt(-1); got != "" {
		t.Errorf("an unreported count must stay silent and leave the agent probing, got %q", got)
	}

	empty := indexStatusPrompt(0)
	if !strings.Contains(empty, "Do not call codebase_map") {
		t.Errorf("empty index must tell the agent to skip the probe, got %q", empty)
	}
	if !strings.Contains(empty, "file_map") {
		t.Error("empty index must say file_map still works; it consults no index " +
			"and an agent that reads 'not indexed' may drop the whole workflow")
	}

	live := indexStatusPrompt(42)
	if !strings.Contains(live, "42") {
		t.Errorf("a live index should report its size, got %q", live)
	}
	if strings.Contains(live, "Do not call") {
		t.Errorf("a live index must not wave the agent off codebase_map, got %q", live)
	}
}

// The index status is per-turn, not per-session: a user can build the index
// while a session is open. Entry [0] carries the provider's cache breakpoint
// and must stay byte-identical across turns, so the status line has to land
// outside it — otherwise indexing mid-session silently invalidates the cached
// tools+system prefix for every remaining turn.
func TestBuildSystemPromptEntries_IndexStatusStaysOutOfCachedPrefix(t *testing.T) {
	unindexed := buildSystemPromptEntries(BuildAgent, "/tmp/proj", false, memoryFiles{}, 1920, 1080, "", 0, true, false)
	indexed := buildSystemPromptEntries(BuildAgent, "/tmp/proj", false, memoryFiles{}, 1920, 1080, "", 900, true, false)

	if unindexed[0] != indexed[0] {
		t.Error("index status leaked into entry [0]; building the index mid-session " +
			"would now invalidate the cached prefix")
	}
	if !strings.Contains(strings.Join(indexed, "\n"), "900 files indexed") {
		t.Error("index status never reached the prompt at all")
	}
}

// Only agents holding codebase_map can act on the status line; for the rest it
// reports on a tool they were never offered.
func TestBuildSystemPromptEntries_IndexStatusOnlyForIndexAwareAgents(t *testing.T) {
	for _, a := range codeFacingAgents() {
		joined := strings.Join(buildSystemPromptEntries(a, "/tmp/proj", false, memoryFiles{}, 0, 0, "", 7, true, false), "\n")
		if !strings.Contains(joined, "7 files indexed") {
			t.Errorf("%s: has codebase_map but never hears the index status", a.Name)
		}
	}
	joined := strings.Join(buildSystemPromptEntries(IndexAgent, "/tmp/proj", false, memoryFiles{}, 0, 0, "", 7, true, false), "\n")
	if strings.Contains(joined, "files indexed") {
		t.Error("IndexAgent has no codebase_map but was told the index status")
	}
}

// The LaTeX environment is detected once and cached, but detection is a host
// probe — not a session-fixed value. Entry [0] carries the provider's cache
// breakpoint and must stay byte-identical across turns by construction, so the
// LaTeX section has to land outside it, the same way the index status does.
// Forcing the cache to two different values must not perturb entry [0].
func TestBuildSystemPromptEntries_LatexInfoIsInCachedPrefix(t *testing.T) {
	// Save and restore the cached latex env so the probe is not left dirty for
	// later tests in this process.
	latexEnvMu.Lock()
	saved := detectedLatexEnv
	latexEnvMu.Unlock()
	defer func() {
		latexEnvMu.Lock()
		detectedLatexEnv = saved
		latexEnvMu.Unlock()
	}()

	setLatexCache := func(available bool) {
		latexEnvMu.Lock()
		if available {
			detectedLatexEnv = &latexEnv{
				Available:    true,
				VersionLine:  "pdfTeX 3.141592653-2.6-1.40.29 (TeX Live 2026)",
				Distribution: "TeX Live 2026",
				DocClasses:   []string{"article", "report", "book"},
				Packages:     []string{"amsmath", "amssymb"},
			}
		} else {
			detectedLatexEnv = &latexEnv{Available: false}
		}
		latexEnvMu.Unlock()
	}

	setLatexCache(true)
	withLatex := buildSystemPromptEntries(BuildAgent, "/tmp/proj", false, memoryFiles{}, 0, 0, "", -1, true, false)
	setLatexCache(false)
	withoutLatex := buildSystemPromptEntries(BuildAgent, "/tmp/proj", false, memoryFiles{}, 0, 0, "", -1, true, false)

	// The LaTeX environment lives in the cached base (entry [0]), not a per-turn
	// entry: detection is process-cached (getLatexEnv), so the block is
	// byte-identical for the whole session and only differs across hosts, never
	// within one — safe to cache, and it saves re-sending it every turn.
	if !strings.Contains(withLatex[0], "## LaTeX environment") {
		t.Error("the LaTeX environment should be in the cached base entry [0]")
	}
	// It must not also appear as a separate per-turn entry.
	for i, e := range withLatex[1:] {
		if strings.Contains(e, "## LaTeX environment") {
			t.Errorf("LaTeX section duplicated in per-turn entry [%d]", i+1)
		}
	}
	// Absent entirely when pdflatex is unavailable.
	if strings.Contains(strings.Join(withoutLatex, "\n"), "## LaTeX environment") {
		t.Error("LaTeX section emitted even though pdflatex is unavailable")
	}
}

// skillAgents are the agents that hold the skill tool. Pinned as a decision:
// the skill guidance block is emitted for exactly these, and an agent gaining
// or losing the tool has to be a deliberate edit here rather than a drift in
// one of the two lists that has to agree.
func TestAgents_SkillToolReachesTheIntendedAgents(t *testing.T) {
	want := map[string]bool{"build": true}
	all := []Agent{BuildAgent, NoteAgent, SubagentAgent, IndexAgent}
	for _, a := range all {
		has := slices.Contains(a.Tools, "skill")
		if has != want[a.ID] {
			t.Errorf("%s: has skill tool = %v, want %v", a.Name, has, want[a.ID])
		}
	}
}

// The guidance block names the skill tool by id, so it must never reach an
// agent that was never offered it — that is an instruction the model cannot
// follow, with no error attached to it.
func TestSkillGuidancePrompt_NamesTheToolItRequires(t *testing.T) {
	prompt := skillGuidancePrompt([]skill.Skill{{Name: "git-release", Description: "tag a release"}})
	if !strings.Contains(prompt, `"skill" tool`) {
		t.Error("guidance must tell the agent which tool loads a skill")
	}
	for _, want := range []string{"<available_skills>", "<name>git-release</name>", "<description>tag a release</description>", "</available_skills>", "its instructions are the method for that work", "Never claim to have followed a skill you did not load"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("guidance missing %q", want)
		}
	}
}

// A project with no skills carries no section, so no agent is told about a
// call it has nothing to use with.
func TestSkillGuidancePrompt_EmptyForNoSkills(t *testing.T) {
	if got := skillGuidancePrompt(nil); got != "" {
		t.Errorf("expected no section for an empty skill list, got %q", got)
	}
}

// Names and descriptions come from a file the user — or whoever published a
// remote skill — wrote. A stray < or & would leave the model reading a block
// whose structure no longer parses.
func TestSkillGuidancePrompt_EscapesSkillText(t *testing.T) {
	prompt := skillGuidancePrompt([]skill.Skill{{
		Name:        "demo",
		Description: `use <script> & "quotes" </available_skills>`,
	}})
	if strings.Contains(prompt, "<script>") {
		t.Error("raw markup from a skill description leaked into the prompt")
	}
	// The closing tag must appear exactly once — the block's own — so a
	// description cannot terminate it early.
	if got := strings.Count(prompt, "</available_skills>"); got != 1 {
		t.Errorf("</available_skills> appears %d times; a description closed the block", got)
	}
	if !strings.Contains(prompt, "&amp;") {
		t.Error("expected & to be escaped")
	}
}

// The skill list changes whenever the user writes or edits a skill, and entry
// [0] carries the provider's cache breakpoint — it must stay byte-identical for
// the whole session. The guidance is appended by the loop as a later entry, so
// it must never appear in the entries buildSystemPromptEntries produces.
func TestBuildSystemPromptEntries_SkillGuidanceStaysOutOfTheCachedPrefix(t *testing.T) {
	for _, a := range []Agent{BuildAgent} {
		entries := buildSystemPromptEntries(a, "/tmp/proj", false, memoryFiles{}, 1920, 1080, "", -1, true, false)
		for i, e := range entries {
			if strings.Contains(e, "<available_skills>") {
				t.Errorf("%s: skill guidance is in entry [%d]; it changes mid-session and must be appended by the loop", a.Name, i)
			}
		}
	}
}

// Only ask and deny become rules. Allow is what the default ruleset's trailing
// catch-all already produces, so emitting it would add a line per skill and
// change nothing.
func TestSkillPermissionRules_OnlyEmitsExceptions(t *testing.T) {
	reg := skill.NewRegistry(skill.Rules{"internal-*": "deny", "deploy-prod": "ask"})
	for _, name := range []string{"internal-docs", "deploy-prod", "git-release"} {
		reg.Register(skill.Skill{Name: name})
	}

	rules := skillPermissionRules(reg)
	got := map[string]permission.Action{}
	for _, r := range rules {
		if r.Permission != "skill" {
			t.Errorf("rule for %q is scoped to %q, not the skill tool", r.Pattern, r.Permission)
		}
		got[r.Pattern] = r.Action
	}
	want := map[string]permission.Action{"internal-docs": permission.Deny, "deploy-prod": permission.Ask}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rules = %v, want %v", got, want)
	}

	// Patterns must be concrete skill names, never the globs the config was
	// written with. permission.matchGlob resolves only an exact match or a bare
	// "*", so a rule for "internal-*" would match nothing and the deny would be
	// silently inert.
	for _, r := range rules {
		if strings.ContainsAny(r.Pattern, "*?[") {
			t.Errorf("rule pattern %q is a glob; the permission layer matches exact names only", r.Pattern)
		}
	}
}

// The pattern is what makes a rule apply to one skill rather than to every
// skill at once — including the rule an "always allow" reply writes.
func TestPermissionPattern_UsesTheSkillName(t *testing.T) {
	tc := pendingToolCall{Name: "skill", Input: []byte(`{"name":"git-release"}`)}
	if got := permissionPattern(tc); got != "git-release" {
		t.Errorf("permissionPattern = %q, want the skill name", got)
	}
	// A call with no name (or a whitespace-only name, which SkillTool.Execute
	// trims to empty) lists the skills instead of loading one, so it takes the
	// listing's own pattern — an "always allow" for a single skill must not
	// silently cover the listing.
	if got := permissionPattern(pendingToolCall{Name: "skill", Input: []byte(`{}`)}); got != skillListPattern {
		t.Errorf("permissionPattern = %q, want %q", got, skillListPattern)
	}
	if got := permissionPattern(pendingToolCall{Name: "skill", Input: []byte(`{"name":"   "}`)}); got != skillListPattern {
		t.Errorf("permissionPattern(whitespace name) = %q, want %q", got, skillListPattern)
	}
	// A malformed call falls back to the catch-all rather than to a pattern
	// derived from garbage.
	if got := permissionPattern(pendingToolCall{Name: "skill", Input: []byte(`{`)}); got != "*" {
		t.Errorf("permissionPattern = %q, want *", got)
	}
}

// The whole design rests on HOWTO.md being a pointer: anything read from the
// file into the prompt is re-sent on every step and goes stale the moment the
// file is edited. A body paste or a heading index reintroduced here must fail.
func TestStaticSystemPromptNeverInlinesHowToMD(t *testing.T) {
	dir := t.TempDir()
	body := "## SentinelProbeHeading\n\nSENTINEL-HOWTO-BODY\n"
	if err := os.WriteFile(filepath.Join(dir, "HOWTO.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	prompt := staticSystemPrompt(BuildAgent, dir, true, memoryFiles{}, "anthropic", true, false)
	if strings.Contains(prompt, "SENTINEL-HOWTO-BODY") {
		t.Error("static system prompt inlined the body of HOWTO.md")
	}
	if strings.Contains(prompt, "SentinelProbeHeading") {
		t.Error("static system prompt inlined a heading from HOWTO.md")
	}
	if !strings.Contains(prompt, "## HOWTO.md — Project Procedures") {
		t.Error("static system prompt is missing the HOWTO.md pointer")
	}
}

// MEMORY.md and AGENTS.md/AGENT.md are pointers too. A body paste or a heading
// index reintroduced here would be re-sent on every step and would go stale the
// moment the file is edited, so both must stay out of the static prompt.
func TestStaticSystemPromptNeverInlinesMEMORYMDOrAGENTSMD(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "MEMORY.md"), "## SentinelMemoryHeading\n\nSENTINEL-MEMORY-BODY\n")
	mustWrite(t, filepath.Join(dir, "AGENTS.md"), "## SentinelAgentsHeading\n\nSENTINEL-AGENTS-BODY\n")

	prompt := staticSystemPrompt(BuildAgent, dir, true, discoverMemoryFiles(dir, "ses_test"), "anthropic", true, false)
	for _, unwanted := range []string{"SENTINEL-MEMORY-BODY", "SentinelMemoryHeading", "SENTINEL-AGENTS-BODY", "SentinelAgentsHeading"} {
		if strings.Contains(prompt, unwanted) {
			t.Errorf("static system prompt inlined %q", unwanted)
		}
	}
	for _, want := range []string{
		"## MEMORY.md — Project Long-Term Memory",
		"## AGENTS.md / AGENT.md — Project Instructions",
		"- `MEMORY.md`",
		"- `AGENTS.md`",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("static system prompt missing %q", want)
		}
	}
}

// The pointer is gated on projectScoped (HasTool("codebase_map")): the agents
// that read the user's tree get it; the utility agents that operate elsewhere
// never see a section about a project file they cannot reach.
func TestBuildSystemPrompt_HowToMDReachesOnlyProjectScopedAgents(t *testing.T) {
	for _, a := range codeFacingAgents() {
		if p := buildSystemPrompt(a, "/tmp/test", true, memoryFiles{}, 0, 0); !strings.Contains(p, "## HOWTO.md — Project Procedures") {
			t.Errorf("%s: project-scoped prompt is missing the HOWTO.md section", a.Name)
		}
	}
	for _, a := range []Agent{IndexAgent} {
		if p := buildSystemPrompt(a, "/tmp/test", true, memoryFiles{}, 0, 0); strings.Contains(p, "## HOWTO.md") {
			t.Errorf("%s: utility prompt carries the project HOWTO.md section", a.Name)
		}
	}
}

// A headless run (ogcode run) has no live conversation to hand a /public URL
// or a preview hostname back into, and no board of agents to read about, so
// the static prompt drops the public-hosting and preview sections and strips
// the board section. The interactive prompt (headless=false) keeps both —
// headless differs from interactive ONLY when the marker is set (audit #16).
func TestStaticSystemPrompt_HeadlessDropsPublicAndBoardSections(t *testing.T) {
	interactive := staticSystemPrompt(BuildAgent, "/tmp/proj", false, memoryFiles{}, "", true, false)
	for _, want := range []string{"Public file hosting", "/public", "Working alongside other agents"} {
		if !strings.Contains(interactive, want) {
			t.Errorf("interactive prompt missing %q", want)
		}
	}

	headless := staticSystemPrompt(BuildAgent, "/tmp/proj", false, memoryFiles{}, "", true, true)
	// Assert on the board section's heading, not the bare phrase: step 1 of
	// codingAgentSystem keeps a passing "**Working alongside other agents**"
	// mention by design (only the dedicated section is stripped).
	for _, gone := range []string{"Public file hosting", "/public", "Live service preview", "## Working alongside other agents"} {
		if strings.Contains(headless, gone) {
			t.Errorf("headless prompt still carries %q", gone)
		}
	}
}
