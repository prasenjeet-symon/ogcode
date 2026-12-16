package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// The tool finder behind update_intent. When the agent states a plan, each step
// may carry a description of what it involves; this lines those steps up with
// the skills, MCP servers and lazily loaded tools the agent can reach, and folds a short list into the tool
// result the agent reads on its next step. The agent decides whether to load a
// skill or call a tool; for an MCP tool the finder also adds it to the wire for
// the rest of the turn, so a candidate it names is one the agent can call.
//
// The match is one LLM call over the whole plan, not one call per step: the
// model sees every step at once, which is what lets it tell a step that needs
// the PDF skill from one that does not, and it costs a single utility call
// rather than one per step. The result is per-step regardless — a step's names
// belong to that step alone, because the agent may rewrite the plan at any time.

// intentMatchLLMTimeout bounds the routing call, like the risk check.
const intentMatchLLMTimeout = 12 * time.Second

// intentRouteSystem is the router's system prompt. It is deliberately rigid: the
// answer is parsed, so a model that chats instead of answering yields no hint
// rather than a wrong one.
const intentRouteSystem = `You route a coding agent's plan steps to tools that could carry them out, given the steps and a catalogue of the skills, MCP servers and individual tools the agent can reach. For each step, name the catalogue entries that would genuinely help with THAT step.

Rules:
- Answer with JSON only: {"matches":[{"step":<index>,"names":["<exact name>", ...]}]}
- "step" must be the step's own "index" field, echoed verbatim — not its position in the list; the list is filtered, so the two differ.
- Use names exactly as in the catalogue. Never invent one.
- "genuinely help" is a high bar: name only entries that plainly do what the step describes. Most coding steps match nothing in the catalogue at all — an empty answer is correct and expected, not a failure.
- A tool entry is ONE tool, not a group: name every tool the step plainly needs and no others — often one, sometimes a pair, all members when the step genuinely spans them.
- Include a step only when at least one entry clearly fits: a wrong suggestion costs the agent real work, so leave a step out when nothing fits.
- Do not explain or add prose outside the JSON.`

// intentCandidate is one entry the matcher may pick: a skill the agent can load,
// an MCP server whose tools it can call, or one of the agent's own tools (a
// "tool" entry) that the wire withholds until a step names it.
//
// For an MCP server, Name is the server name and ToolIDs holds the concrete
// "mcp_<server>_*" tool IDs registered for that server (absent from the router
// JSON payload via json:"-"). Grouping MCP tools by server keeps a 70-tool
// server (e.g. Cal.com) to a single compact catalogue entry, and matching that
// server offers all of its tools on the wire for the rest of the turn. A "tool"
// entry is the opposite: Name is one tool id, and ToolIDs is that tool plus any
// companion it is useless without — never a whole group.
type intentCandidate struct {
	Kind        string   `json:"kind"` // "skill", "mcp" or "tool"
	Name        string   `json:"name"`
	Description string   `json:"description"`
	ToolIDs     []string `json:"-"`
}

// lazyTool is one of the agent's own tools kept off the wire until the intent
// matcher names it for a plan step. Each tool is its own catalogue entry, so the
// wire follows the plan instead of a fixed group: a step about one PDF page gets
// the PDF pair, a step about a spreadsheet gets query_sheet alone, and a step
// that spans documents, sheets and a render gets all of them.
type lazyTool struct {
	ID string
	// Description is what the ROUTER sees, not what the model calling the tool
	// sees. It is hand-written to compete with skills and MCP servers, so it
	// names the artifacts (file types, extensions, common aliases) and the verbs
	// a plan step is likely to use. The tool's own ToolDef.Description() is a
	// separate text that explains the call to a model which has already picked
	// it; editing one never changes the other.
	Description string
	// PairsWith names the ids the wire offers alongside this one. An index tool
	// and the page reader it feeds are two halves of one job, so a step naming
	// either half gets both — otherwise the agent pays the index call and then
	// finds the reader was never offered.
	PairsWith []string
}

// documentTools are the document, spreadsheet and LaTeX tools. They are the
// genuinely task-specific tools of the coding loop: a turn that touches code
// pays for their definitions on every request and never calls one. Every id here
// must also sit in the agent's allowlist — the wire narrows, the allowlist does
// not, so executeTool still accepts a call once the tool is offered.
var documentTools = []lazyTool{
	{ID: "docx_index", Description: "Open or inspect a Word document (.docx, .docm or .dotx): list its pages with topic labels to pick which page to read. For specs, contracts, reports, proposals, resumes or any Word doc a step needs to summarize, search or pull content from.", PairsWith: []string{"read_docx_page"}},
	{ID: "latex_to_pdf", Description: "Compile complete LaTeX source (.tex) into a PDF with pdflatex: reports, papers, resumes, letters, invoices, certificates, any document a step must produce as a PDF. A match when a step builds, renders, compiles or typesets a LaTeX document from complete LaTeX source (documentclass and begin/end document), not for exporting arbitrary content to PDF."},
	{ID: "pdf_index", Description: "Open or inspect an existing PDF (.pdf): list its pages with topic labels to pick which page to read. For papers, reports, invoices, contracts, manuals, forms, scans or slide exports whose structure or content a step needs; producing a PDF is latex_to_pdf.", PairsWith: []string{"read_pdf_page"}},
	{ID: "query_sheet", Description: "Answer questions about a spreadsheet — .csv, .tsv, .xlsx or .xlsm, Excel workbook, single sheet, data table or CSV export — with read-only SQL, one table per sheet. Use when a step must open, inspect, profile, summarize, filter, count, aggregate or compare the file's rows (results capped at 200 rows; only the first 100,000 rows of a sheet load), including steps that write code around the file and first need to know what the rows hold; code that only reads or writes the format is not a match."},
	{ID: "read_docx_page", Description: "Read one page's text out of a Word document (.docx, .docm or .dotx): its requirements, clauses, tables or prose. Use when a step needs what is inside a Word file, a named or numbered page, or the content behind a page docx_index located.", PairsWith: []string{"docx_index"}},
	{ID: "read_pdf_page", Description: "Read one PDF page: its extracted text, or a rendered image when the page is a scan, chart, diagram or figure. Use when a step needs PDF content — quotes, tables, terms, line items, any page or figure of a report, a named or numbered page; find the page with pdf_index first, then read that single page here (one page per call).", PairsWith: []string{"pdf_index"}},
}

// lazyTools are every tool the wire withholds until the matcher names it. A
// tool the agent does not hold — a headless run has no schedule tool, for one —
// is left out of the catalogue rather than offered. These entries ride every
// agent that holds them, but only the interactive build agent runs the matcher,
// so only there do they change what the wire carries.
//
// The picture tools (analyze_image, view_image), the orchestration tools (task,
// board, teammate) and cta_enumerate are lazy here too — the 2026-12-15
// expansion, superseding the 2026-11-14 decision that kept analyze_image eager.
// Pictures and agents are described by a plan step like any other task-specific
// tool; board/teammate and analyze_image/view_image travel as PairsWith pairs.
// cta_enumerate is also offered with the browser-takeover family
// (browserTakeoverOfferIDs) because it drives the same paired Chrome tab.
var lazyTools = append(append([]lazyTool{}, documentTools...), lazyTool{
	ID:          "schedule",
	Description: "Arm, list or cancel a one-shot reminder for this conversation: create takes a note plus delaySeconds or a strictly-future RFC3339 fireAt clock time, list shows reminders still pending, cancel removes one by the id create returned. Use when a step says to remind, set a timer, check back later, follow up after a pause, or defer something to a later moment; it never starts a turn itself.",
}, lazyTool{
	ID:          "analyze_video",
	Description: "Read a screen recording or screencast (.mp4, .mov, .m4v, .webm, .mkv or .avi — a screen capture, demo, tutorial, walkthrough or slide-deck recording) and return a timestamped timeline of what happens on screen, the text it shows, or an answer about the footage. Use when a step needs what a recording shows, or the video itself is the thing being inspected, summarized or reviewed; code that handles a video format is not a match. It can also focus on one stretch — a dialog, menu or error that flashes by — by sampling that window more densely than the rest.",
}, lazyTool{
	ID:          "analyze_audio",
	Description: "Analyze and reason over any audio file (.mp3, .wav, .m4a, .ogg, .opus, .flac or .aac — a meeting recording, voice note, interview, lecture, call recording, music or any other sound) and return a timestamped transcript of what was said and sung, a summary, or an answer about what was said, sung and heard in it. Use when a step needs a recording understood: its words, a meeting summary, who decided what, what a voice note says, what the tone or other sounds convey; it does not identify songs or tracks by name — it reports the words, lyrics and sound it hears, not which recording they came from. Code that handles an audio format is not a match. It can hear one stretch of a long recording with a segment window, and can hear a video file's audio track.",
}, lazyTool{
	ID:          "create_note",
	Description: "Delegate a topic to the NoteAgent to write a durable wiki page — a markdown note in the project's Wiki (.ogcode/notes/) that future sessions and the user read as a lasting reference. Use when a step says to write a wiki page, document how something works, or summarize or explain a topic in depth as a note; the NoteAgent researches and writes it asynchronously in the background and never hands its contents back, so it does not fit an investigation that returns findings or a one-off web-researched answer.",
}, lazyTool{
	ID:          "analyze_image",
	Description: "Analyze or read an image file — a screenshot, .png, .jpg, .jpeg, .gif, .bmp or .webp picture, scanned page, photo of a document, chart, diagram or rendered interface — with a vision-capable model: the text shown, a description, or an answer about it. Covers OCR-style transcription, charts and diagrams, and debugging from a screenshot (visible evidence, what it indicates, what to check next). Works on any model, even when the session model cannot see images; to attach the picture itself to a vision model that is view_image.",
	PairsWith:   []string{"view_image"},
}, lazyTool{
	ID:          "view_image",
	Description: "View or inspect an image file from disk — .png, .jpg, .jpeg, .gif, .bmp or .webp, such as a screenshot, logo, diagram or photo — attaching the picture itself for a vision-capable model to see. Use when a step says to look at or inspect an image, picture or screenshot directly and the session model accepts image input; when the model cannot see images, or the work turns on what the text or failure in the picture says, analyze_image works on any model.",
	PairsWith:   []string{"analyze_image"},
}, lazyTool{
	ID:          "task",
	Description: "Delegate a focused, self-contained investigation to an autonomous read-only sub-agent and get back a written answer. Use when a step needs research, investigation, tracing or codebase exploration that would otherwise fill your context — find where something is wired up, trace where a value originates, answer a question from the project and web, or summarize findings — without editing files. The child works from a clean context and returns findings only; for parallel file-editing work use teammate; pass background:true to run the investigation without blocking your turn.",
}, lazyTool{
	ID:          "teammate",
	Description: "Spawn and supervise a teammate — another build agent working in parallel in this same project directory — with spawn, wait, stop and status actions. Use when a step says to spawn or delegate to a teammate (or writing sub-agent) that implements code in parallel, fan work out to agents on disjoint files, wait for a teammate's report, or stop or check a running teammate; a teammate can edit files and run shell commands, unlike the read-only task sub-agent.",
	PairsWith:   []string{"board"},
}, lazyTool{
	ID:          "board",
	Description: "Read the project board — the agent tree (roster) of agents working in this project directory, who spawned whom and each one's status (running, idle, finished) — and post or read short notes between agents. Use when a step needs to see which agents or teammates are working here, check on or look for a teammate, post a message or report to a peer or the team on a topic (contract, handoff, review, blocked), or read the board log. It is the agent tree, not a file; a board post reaches an agent at its next step.",
	PairsWith:   []string{"teammate"},
}, lazyTool{
	ID:          "cta_enumerate",
	Description: "Enumerate every call-to-action visible in the live Chrome tab the browser extension is paired to: one measure-only viewport snapshot of each visible button, link, input, select, textarea, tab, checkbox, radio and contenteditable element with its role, text, ref, viewport-relative rect and centre coordinates, and enabled/checked state. Use when a step needs the actionable elements of the current webpage — locating a button or link to click, listing on-screen form fields, or mapping what the user sees — without a full tab snapshot; it never clicks or types, and the companion extension must be paired with the tab granted.",
})

// documentToolIDs lists the document tools' ids in catalogue order, for tests
// and for anything that needs the group without the per-tool metadata.
func documentToolIDs() []string {
	ids := make([]string, 0, len(documentTools))
	for _, t := range documentTools {
		ids = append(ids, t.ID)
	}
	return ids
}

// intentCatalogue collects the skills, MCP servers and tool families the agent
// actually holds — the only entries worth suggesting. A skill the agent cannot
// load, an MCP tool its glob does not reach, or a tool family missing from its
// allowlist would be a suggestion it could not act on. MCP tools are grouped by
// their owning server so the router sees one entry per server rather than one
// per tool.
func (lr *LoopRunner) intentCatalogue(agent Agent, workDir string) []intentCandidate {
	var out []intentCandidate
	if lr.Skills != nil && agent.HasTool("skill") {
		for _, sk := range lr.Skills.Load(workDir).Visible() {
			out = append(out, intentCandidate{Kind: "skill", Name: sk.Name, Description: sk.Description})
		}
	}
	if lr.Tools != nil {
		type serverGroup struct {
			name    string
			desc    string
			tools   []mcpCatalogueTool
			toolIDs []string
		}
		var order []string
		byServer := make(map[string]*serverGroup)
		for _, t := range lr.Tools.List() {
			id := t.ID()
			if !strings.HasPrefix(id, "mcp_") || !agent.HasTool(id) {
				continue
			}
			server, serverDesc, rawName := mcpToolGrouping(t)
			g, ok := byServer[server]
			if !ok {
				g = &serverGroup{name: server, desc: serverDesc}
				byServer[server] = g
				order = append(order, server)
			} else if g.desc == "" && serverDesc != "" {
				g.desc = serverDesc
			}
			g.tools = append(g.tools, mcpCatalogueTool{name: rawName, desc: strings.TrimSpace(t.Description())})
			g.toolIDs = append(g.toolIDs, id)
		}
		sort.Strings(order)
		for _, srv := range order {
			g := byServer[srv]
			sort.Slice(g.tools, func(i, j int) bool { return g.tools[i].name < g.tools[j].name })
			sort.Strings(g.toolIDs)
			out = append(out, intentCandidate{
				Kind:        "mcp",
				Name:        g.name,
				Description: formatMCPServerCandidateDesc(g.desc, g.tools),
				ToolIDs:     g.toolIDs,
			})
		}
	}
	// The wire withholds these tools until the matcher names one, so each is a
	// catalogue entry of its own: a step about a PDF is offered the PDF tools,
	// not every document tool. Per-tool entries are what let the offer follow the
	// plan — one tool, a pair, or the whole set — instead of flipping a group as
	// soon as any member is mentioned.
	for _, lt := range lazyTools {
		if !lr.holdsTool(agent, lt.ID) {
			continue
		}
		ids := []string{lt.ID}
		for _, pair := range lt.PairsWith {
			if lr.holdsTool(agent, pair) && !slices.Contains(ids, pair) {
				ids = append(ids, pair)
			}
		}
		out = append(out, intentCandidate{
			Kind:        "tool",
			Name:        lt.ID,
			Description: lt.Description,
			ToolIDs:     ids,
		})
	}
	return out
}

// holdsTool reports whether the registry holds id AND the agent's allowlist
// reaches it. Both matter: a registry can carry a tool this agent is not offered
// (the schedule tool on a headless run), and an allowlist can name one the
// registry never built.
func (lr *LoopRunner) holdsTool(agent Agent, id string) bool {
	return lr.Tools != nil && id != "" && agent.HasTool(id) && lr.Tools.Get(id) != nil
}

// maxMCPServerToolNames caps how many raw tool names are listed in a single MCP
// server's router description so a server with hundreds of tools stays compact.
const maxMCPServerToolNames = 40

// maxMCPServerToolSnippets caps how many individual tool descriptions ride
// alongside the server summary in a router catalogue entry, and
// maxMCPServerToolDescRunes caps each one — enough for the router to see what
// the tools actually do when the handshake summary says something narrower.
const (
	maxMCPServerToolSnippets  = 5
	maxMCPServerToolDescRunes = 160
)

// mcpToolGrouping returns the server name, server handshake summary, and raw
// tool name for an MCP tool. Real MCP tools implement tool.MCPToolInfo; tests
// that register bare ToolDefs fall back to parsing the "mcp_<server>/<tool>" or
// "mcp_<server>_<tool>" ID.
func mcpToolGrouping(t tool.ToolDef) (server, serverDesc, rawName string) {
	if info, ok := t.(tool.MCPToolInfo); ok && info.MCPServer() != "" {
		raw := info.MCPToolName()
		if raw == "" {
			raw = t.ID()
		}
		return info.MCPServer(), info.MCPServerDescription(), raw
	}
	rest := strings.TrimPrefix(t.ID(), "mcp_")
	if i := strings.IndexByte(rest, '/'); i > 0 {
		return rest[:i], "", rest[i+1:]
	}
	if i := strings.IndexByte(rest, '_'); i > 0 {
		return rest[:i], "", rest[i+1:]
	}
	return rest, "", rest
}

// formatMCPServerCandidateDesc builds the compact description shown to the
// intent router for one MCP server: its handshake summary (when present) plus
// the list of tool names it exposes. When a server has only a handful of tools
// and no handshake summary, the first tool descriptions are included for context.
// mcpCatalogueTool is one MCP tool as the router catalogue carries it: its
// raw name and its own description, kept paired so a snippet never attaches
// one tool's description to another's name.
type mcpCatalogueTool struct {
	name string
	desc string
}

// truncateMCPRunes collapses whitespace and caps s at maxRunes runes with an
// ellipsis marker, rune-safe.
func truncateMCPRunes(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:maxRunes])) + "…"
}

func formatMCPServerCandidateDesc(serverDesc string, tools []mcpCatalogueTool) string {
	names := make([]string, 0, len(tools))
	for _, tl := range tools {
		names = append(names, tl.name)
	}
	listed := names
	extra := 0
	if len(listed) > maxMCPServerToolNames {
		extra = len(listed) - maxMCPServerToolNames
		listed = listed[:maxMCPServerToolNames]
	}
	toolsLine := "Tools: " + strings.Join(listed, ", ")
	if extra > 0 {
		toolsLine += fmt.Sprintf(" (+%d more)", extra)
	}
	if serverDesc != "" {
		out := serverDesc + ". " + toolsLine
		// The summary is what the router mostly reads; when it contradicts
		// the tools, the summary alone would win. Ride the first few tool
		// descriptions alongside it so the tools' own wording is in evidence.
		var notes []string
		for _, tl := range tools {
			if len(notes) >= maxMCPServerToolSnippets {
				break
			}
			if d := strings.TrimSpace(tl.desc); d != "" {
				notes = append(notes, tl.name+": "+truncateMCPRunes(d, maxMCPServerToolDescRunes))
			}
		}
		if len(notes) > 0 {
			out += ". Tool notes: " + strings.Join(notes, "; ")
		}
		return out
	}
	if len(tools) == 1 && strings.TrimSpace(tools[0].desc) != "" {
		return tools[0].desc + " (" + toolsLine + ")"
	}
	return toolsLine
}

// intentStepIn is one described step as the router sees it. The status stays
// behind: it decided that the step belongs in the list, and the router has no
// use for it.
type intentStepIn struct {
	Index       int    `json:"index"`
	Step        string `json:"step"`
	Description string `json:"description"`
}

// describedSteps keeps the steps still ahead of the agent that carry a
// description — the only ones a suggestion can help with. A step already done or
// dropped does not need a tool, and a step with no description gives the router
// nothing to match against.
func describedSteps(steps []session.IntentStep) []intentStepIn {
	var out []intentStepIn
	for i, s := range steps {
		if s.Status != session.IntentPending && s.Status != session.IntentActive {
			continue
		}
		if strings.TrimSpace(s.Description) == "" {
			continue
		}
		out = append(out, intentStepIn{Index: i, Step: s.Step, Description: s.Description})
	}
	return out
}

// intentFinder remembers what a turn has already routed. A long turn restates
// its plan many times, and each restatement used to be another completion — on a
// provider that caps completions in flight (OGX answers 429 "too many
// completions in flight") that is a 429 for work the agent already had an answer
// for.
//
// Two rules keep it from re-asking the same question — neither caps how many
// calls a turn may make, so every genuinely new step is routed:
//
//   - A call happens only when the plan holds a step this turn has not routed
//     yet. A status flip (pending → active), or a step leaving the described set,
//     brings no new step, so ordinary progress spends nothing.
//   - Steps are marked as seen when the call is DISPATCHED, not when it
//     succeeds, so a failed call cannot turn every later revision into a retry
//     of the same request.
//
// A nil finder always agrees, so a caller that keeps no memory keeps the
// unbudgeted behaviour.
type intentFinder struct {
	seen map[string]bool
	// matched keeps each routed step's counts by step identity, so a restated plan
	// — which spends no new call — still shows what its steps matched, even when
	// the model rewrote a description to record what the step produced.
	matched map[string]intentStepMatch
}

func newIntentFinder() *intentFinder {
	return &intentFinder{seen: make(map[string]bool), matched: make(map[string]intentStepMatch)}
}

// take reports whether this plan revision holds a step the turn has not routed
// yet, and records those steps as routed.
func (f *intentFinder) take(steps []intentStepIn) bool {
	if f == nil {
		return true
	}
	fresh := false
	for _, s := range steps {
		if !f.seen[intentStepIdentity(s.Step)] {
			fresh = true
			break
		}
	}
	if !fresh {
		return false
	}
	for _, s := range steps {
		f.seen[intentStepIdentity(s.Step)] = true
	}
	return true
}

// intentStepIdentity identifies a step across plan revisions. It is the label the
// user reads, not the description that explains it: a model rewrites a
// description to record what the step produced ("Read X, Y and measured Z"), so
// keying on the prose made the closing revision of a step look like a brand-new
// one — its matches vanished from the chip, and the turn spent a routing call
// re-reading text that had not changed the step. A genuinely reworded step has a
// new label and is routed afresh. The status is deliberately absent: only a new
// or reworded step is worth routing again. Folding case and spacing keeps a
// cosmetic edit from counting as a reword.
func intentStepIdentity(label string) string {
	return strings.ToLower(strings.Join(strings.Fields(label), " "))
}

// remember files a routing answer's per-step counts under the step keys they
// belong to, so a later restatement of the same plan can show them again without
// spending another call. A nil finder keeps nothing.
func (f *intentFinder) remember(steps []session.IntentStep, counts map[int]intentStepMatch) {
	if f == nil || len(counts) == 0 {
		return
	}
	if f.matched == nil {
		f.matched = make(map[string]intentStepMatch)
	}
	for i, c := range counts {
		if i < 0 || i >= len(steps) {
			continue
		}
		f.matched[intentStepIdentity(steps[i].Step)] = c
	}
}

// annotate stamps what this turn has matched onto a plan revision before it is
// persisted, so the session header draws the counts beside each step and can
// name them on hover. A step the turn never routed reads zero, and a reworded
// step starts from zero again rather than inheriting its predecessor's counts.
func (f *intentFinder) annotate(intent *session.SessionIntent) {
	if intent == nil {
		return
	}
	for i := range intent.Steps {
		s := &intent.Steps[i]
		var m intentStepMatch
		if f != nil {
			m = f.matched[intentStepIdentity(s.Step)]
		}
		s.MatchedSkills = m.Skills
		s.MatchedMCPs = m.MCPs
		s.MatchedSkillNames = m.SkillNames
		s.MatchedMCPNames = m.MCPNames
	}
}

// suggestIntentTools runs one routing call over the plan's described steps and
// returns a note to append to the update_intent tool result, plus the concrete
// tools the matcher named (an MCP server's tools, and the whole browser_*
// takeover family when it named the browser-takeover skill). The note is ""
// when there is nothing to say — no catalogue, no described step, nothing new
// to route, no match, or any failure; the ids are what the caller then offers
// on the wire. Every failure is a no-op: the finder is a nudge, and losing it
// must never cost the turn.
func (lr *LoopRunner) suggestIntentTools(ctx context.Context, sessionID session.SessionID, model, providerID string, agent Agent, workDir string, steps []session.IntentStep, finder *intentFinder) (string, []string) {
	catalogue := lr.intentCatalogue(agent, workDir)
	if len(catalogue) == 0 {
		return "", nil
	}

	described := describedSteps(steps)
	if len(described) == 0 {
		return "", nil
	}
	if !finder.take(described) {
		return "", nil
	}

	p, model, providerID := lr.routingProvider(model, providerID)
	if p == nil {
		return "", nil
	}

	payload, _ := json.Marshal(map[string]any{
		"steps":     described,
		"catalogue": catalogue,
	})
	userContent, _ := json.Marshal([]map[string]any{{"type": "text", "text": string(payload)}})

	reqCtx, cancel := context.WithTimeout(ctx, intentMatchLLMTimeout)
	defer cancel()
	// MaxTokens is deliberately unset: the number of matches per step is
	// uncapped, so the provider's own output limit applies rather than a local
	// cap truncating a long answer.
	ch, err := p.StreamChat(reqCtx, provider.StreamRequest{
		Model:    model,
		System:   []string{intentRouteSystem},
		Messages: []provider.ModelMessage{{Role: "user", Content: userContent}},
		Task:     provider.TaskIntent,
	})
	if err != nil {
		slog.Warn("intent tool finder failed", "err", err)
		return "", nil
	}
	var out strings.Builder
	var usage *provider.TokenUsage
	reasoningChars := 0
	for evt := range ch {
		switch evt.Type {
		case provider.EventTextDelta:
			out.WriteString(evt.Text)
		case provider.EventReasoning:
			reasoningChars += len(evt.Text)
		case provider.EventUsage:
			usage = evt.Usage
		}
	}
	lr.recordUtilityUsage(sessionID, p.ID(), model, usage)

	matches := parseIntentMatches(out.String())
	if len(matches) == 0 {
		slog.Debug("intent tool finder found nothing", "session", sessionID, "steps", len(described), "reasoningChars", reasoningChars)
		return "", nil
	}
	hint := formatIntentHint(steps, catalogue, matches, browserTakeoverOfferIDs(lr, agent))
	finder.remember(steps, hint.Counts)
	return hint.Text, hint.OfferIDs
}

// routingProvider resolves the provider and model for one routing completion.
// The background-task model wins when one is configured — the matcher is a
// utility call, not the user's own model — and a registry that can serve
// neither the resolved pair nor a default leaves the caller with no provider,
// which every routing path treats as a silent no-op.
func (lr *LoopRunner) routingProvider(model, providerID string) (provider.Provider, string, string) {
	model, providerID = lr.resolveBackgroundModel(model, providerID)
	var p provider.Provider
	if lr.Registry != nil {
		p = lr.Registry.ResolveProviderFor(model, providerID)
		if p == nil {
			p = lr.Registry.DefaultUsable()
		}
	}
	if p == nil {
		p = lr.DefaultProvider
	}
	return p, model, providerID
}

// capabilityRouteSystem is the router's system prompt for a PULL request: the
// agent asking mid-turn what fits the work in front of it. It deliberately
// mirrors intentRouteSystem — same answer shape, same high bar, same tolerance
// for an empty answer — so a name resolved on either path means the same thing.
// The differences are the ones the ask changes: one query rather than a list of
// steps, and a ranked short list rather than every match, because the result is
// read by an agent already mid-work.
const capabilityRouteSystem = `You match a coding agent's description of work against the capabilities it can reach. You are given a "query" — the agent's own description of the work it is about to do — and a "catalogue" of the skills, MCP servers and built-in tools it can reach.

Rules:
- Answer with JSON only: {"matches":[{"step":0,"names":["<exact name>", ...]}]}
- "step" is always 0.
- Use names exactly as in the catalogue. Never invent one.
- Rank names most relevant first, at most six.
- "genuinely help" is a high bar: name only entries that plainly do the work the query describes. Most requests match nothing in the catalogue at all — an empty answer is correct and expected, not a failure.
- A tool entry is ONE tool, not a group: name every tool the query plainly needs and no others.
- Do not explain or add prose outside the JSON.`

// maxCapabilityMatches caps one skill_mcp_tool_matcher answer. The router is asked for
// at most six, and the resolver enforces it, because a long list stops being a
// suggestion and becomes another catalogue for the agent to sift.
const maxCapabilityMatches = 6

// MatchCapabilities answers the skill_mcp_tool_matcher tool: the agent's own
// description of the work in front of it, matched against the same catalogue the
// plan matcher uses. It is the pull path beside update_intent's push path, for
// the work no plan step described.
//
// Every failure is returned to the tool, which turns it into an ordinary result
// telling the agent to continue on its own judgement: a lookup that cannot run
// must never look like a failed call the agent has to recover from.
func (lr *LoopRunner) MatchCapabilities(ctx context.Context, tctx tool.Context, description string) (tool.CapabilityMatchResult, error) {
	description = strings.TrimSpace(description)
	if description == "" {
		return tool.CapabilityMatchResult{}, fmt.Errorf("a description of the work is required")
	}
	// The turn's effective allowlist, not the static agent's: a tool the per-turn
	// gates stripped must not come back through a catalogue entry this turn would
	// refuse to execute.
	agent := Agent{ID: tctx.Agent, Tools: tctx.AgentTools}
	catalogue := lr.intentCatalogue(agent, tctx.SessionDir)
	if len(catalogue) == 0 {
		return tool.CapabilityMatchResult{}, nil
	}

	p, model, _ := lr.routingProvider(tctx.Model, tctx.Provider)
	if p == nil {
		return tool.CapabilityMatchResult{}, fmt.Errorf("no model is available to run the matcher")
	}

	payload, _ := json.Marshal(map[string]any{
		"query":     description,
		"catalogue": catalogue,
	})
	userContent, _ := json.Marshal([]map[string]any{{"type": "text", "text": string(payload)}})

	reqCtx, cancel := context.WithTimeout(ctx, intentMatchLLMTimeout)
	defer cancel()
	ch, err := p.StreamChat(reqCtx, provider.StreamRequest{
		Model:    model,
		System:   []string{capabilityRouteSystem},
		Messages: []provider.ModelMessage{{Role: "user", Content: userContent}},
		Task:     provider.TaskIntent,
	})
	if err != nil {
		return tool.CapabilityMatchResult{}, fmt.Errorf("matcher: %w", err)
	}
	var out strings.Builder
	var usage *provider.TokenUsage
	for evt := range ch {
		switch evt.Type {
		case provider.EventTextDelta:
			out.WriteString(evt.Text)
		case provider.EventUsage:
			usage = evt.Usage
		}
	}
	lr.recordUtilityUsage(tctx.SessionID, p.ID(), model, usage)

	names := parseIntentMatches(out.String())[0]
	return resolveCapabilityMatches(catalogue, names, browserTakeoverOfferIDs(lr, agent)), nil
}

// resolveCapabilityMatches turns the router's names into matches the tool can
// render and the loop can offer. Names are resolved against the catalogue — an
// invented one is dropped rather than suggested — a repeated name is kept once,
// and the answer is capped. A tool match carries the concrete ids it needs on
// the wire, and the browser-takeover skill carries the whole takeover family,
// the same as a plan step naming it does.
func resolveCapabilityMatches(catalogue []intentCandidate, names, browserTools []string) tool.CapabilityMatchResult {
	res := tool.CapabilityMatchResult{Total: len(catalogue)}
	byName := make(map[string]intentCandidate, len(catalogue))
	for _, c := range catalogue {
		byName[c.Name] = c
	}
	offered := map[string]bool{}
	seen := map[string]bool{}
	for _, n := range names {
		if len(res.Matches) >= maxCapabilityMatches {
			break
		}
		c, ok := byName[n]
		if !ok || seen[n] {
			continue
		}
		seen[n] = true
		res.Matches = append(res.Matches, tool.CapabilityMatch{
			Kind:        c.Kind,
			Name:        c.Name,
			Description: c.Description,
			ToolIDs:     c.ToolIDs,
		})
		for _, id := range c.ToolIDs {
			offered[id] = true
		}
		if c.Kind == "skill" && c.Name == browserTakeoverSkillName {
			for _, id := range browserTools {
				offered[id] = true
			}
		}
	}
	for id := range offered {
		res.OfferIDs = append(res.OfferIDs, id)
	}
	sort.Strings(res.OfferIDs)
	return res
}

// browserTakeoverSkillName is the embedded walkthrough skill for driving the
// user's Chrome. Naming it in a plan step — or loading it through the skill
// tool — is what puts the browser_* takeover ops on the wire for the turn.
const browserTakeoverSkillName = "browser-takeover"

// browserTakeoverOfferIDs reports the takeover tool ids the agent may put on
// the wire: nil unless this is an agent that may control the browser (build
// only — see canControlBrowser) whose registry actually holds the family
// (the same gate the loop uses to attach the glob). cta_enumerate rides with
// the family when the agent and registry reach it: it reads the same paired
// live tab the takeover ops drive, so a browser-takeover skill match that
// offers the family offers it too.
func browserTakeoverOfferIDs(lr *LoopRunner, agent Agent) []string {
	if !agent.canControlBrowser() || lr.Tools == nil || lr.Tools.Get("browser_status") == nil {
		return nil
	}
	ids := tool.BrowserToolIDs()
	if lr.holdsTool(agent, "cta_enumerate") {
		ids = append(ids, "cta_enumerate")
	}
	return ids
}

// intentMatchResult is the router's JSON answer.
type intentMatchResult struct {
	Matches []struct {
		Step  int      `json:"step"`
		Names []string `json:"names"`
	} `json:"matches"`
}

// parseIntentMatches pulls the router's JSON object out of its answer and turns
// it into step index → proposed names. A bare or fenced JSON blob parses the
// same way, because the object is found by its braces; unparseable output
// yields nil, which the caller treats as "no suggestion".
func parseIntentMatches(text string) map[int][]string {
	i := strings.IndexByte(text, '{')
	j := strings.LastIndexByte(text, '}')
	if i < 0 || j <= i {
		return nil
	}
	var res intentMatchResult
	if err := json.Unmarshal([]byte(text[i:j+1]), &res); err != nil {
		return nil
	}
	out := make(map[int][]string)
	for _, m := range res.Matches {
		if len(m.Names) == 0 {
			continue
		}
		out[m.Step] = m.Names
	}
	return out
}

// intentStepMatch is what the matcher paired with one step. The counts are what
// the plan chip shows beside the step; the names ride along so hovering a count
// can say which skill or MCP server it stands for. A lazy tool is counted here
// but not persisted onto the plan: the chip has no row for it, and the tool's
// arrival on the wire is the part the agent acts on.
type intentStepMatch struct {
	Skills     int
	MCPs       int
	Tools      int
	SkillNames []string
	MCPNames   []string
	ToolNames  []string
}

// intentHint is one routing answer after validation: the note to append to the
// tool result, the tools to offer on the wire (an MCP server's tools, the lazy
// tools the matcher named, plus the whole browser_* takeover family when the
// browser-takeover skill was named), and the per-step counts the loop stamps
// onto the persisted plan.
type intentHint struct {
	Text     string
	OfferIDs []string
	// Counts is keyed by the step's index in the plan.
	Counts map[int]intentStepMatch
}

// formatIntentHint turns the router's per-step names into the note appended to
// the tool result, and reports the tools it named so the caller can offer them
// on the wire. Names are resolved against the catalogue — a name the model
// invented is dropped rather than suggested — and a repeated name is listed
// once. Every surviving match is listed: there is no per-step cap, so a step
// that genuinely fits several skills and servers shows all of them — and a tool
// entry offers exactly what it names, so the wire gains one tool, a pair, or a
// whole group depending on the step. A tool's ToolIDs already carries the
// companions it needs. The counts and names it returns are over the matches
// that survived those filters. browserTools is the takeover family the agent may
// offer; when the router names the browser-takeover skill for a step, all of it
// is offered too.
func formatIntentHint(steps []session.IntentStep, catalogue []intentCandidate, matches map[int][]string, browserTools []string) intentHint {
	byName := make(map[string]intentCandidate, len(catalogue))
	for _, c := range catalogue {
		byName[c.Name] = c
	}
	var b strings.Builder
	offered := map[string]bool{}
	counts := map[int]intentStepMatch{}
	browserFamily := false
	for i, s := range steps {
		names := matches[i]
		if len(names) == 0 {
			continue
		}
		var picked []string
		var count intentStepMatch
		seen := map[string]bool{}
		for _, n := range names {
			c, ok := byName[n]
			if !ok || seen[n] {
				continue
			}
			seen[n] = true
			label := c.Name
			if c.Kind == "tool" {
				// One of the agent's own tools: naming it puts it — and any
				// companion it needs — on the wire for the rest of the turn. The
				// rest of its group stays off unless a step names it too.
				label += " (tool)"
				count.Tools++
				count.ToolNames = append(count.ToolNames, c.Name)
				for _, id := range c.ToolIDs {
					offered[id] = true
				}
			} else if c.Kind == "skill" {
				label += " (skill)"
				count.Skills++
				count.SkillNames = append(count.SkillNames, c.Name)
				if c.Name == browserTakeoverSkillName && len(browserTools) > 0 {
					// The plan naming the takeover skill is the turn deciding to
					// drive the user's Chrome: put the whole family on the wire
					// now rather than making the model load tools one op at a time.
					browserFamily = true
					for _, id := range browserTools {
						offered[id] = true
					}
				}
			} else {
				label += " (MCP server)"
				count.MCPs++
				count.MCPNames = append(count.MCPNames, c.Name)
				if len(c.ToolIDs) > 0 {
					for _, id := range c.ToolIDs {
						offered[id] = true
					}
				} else {
					offered[c.Name] = true
				}
			}
			picked = append(picked, label)
		}
		if len(picked) == 0 {
			continue
		}
		counts[i] = count
		fmt.Fprintf(&b, "- %s: %s\n", s.Step, strings.Join(picked, ", "))
	}
	if b.Len() == 0 {
		return intentHint{}
	}
	ids := make([]string, 0, len(offered))
	for id := range offered {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	text := "\n\nPossible tools for these steps — a matcher outside this conversation compared each step's description against the skills, MCP servers and tools you can reach and appended what fits. A tool named here is offered to you from now on, together with any companion it needs; a skill is loaded through the \"skill\" tool. Use a match when it fits the step; if you skip one, say in one line why it does not fit rather than ignoring it silently. For work no step describes, call skill_mcp_tool_matcher with a description of it.\n" + b.String()
	if browserFamily {
		text += "\nThe browser takeover tools are part of this app and are already on the wire for the rest of the turn; start with browser_status to check pairing before using them.\n"
	}
	return intentHint{
		Text:     text,
		OfferIDs: ids,
		Counts:   counts,
	}
}

// turnToolset is the set of tools offered on the wire for one turn.
//
// The agent's allowlist (Agent.Tools) is the authority on what it may call —
// executeTool checks it — and for the build agent it carries both the "mcp_*"
// and the "browser_*" glob. For the build agent the wire is narrower: a
// concrete MCP tool is offered only once the intent matcher has named it for
// the turn's plan, the browser takeover ops are offered once the matcher names
// the browser-takeover skill (or the agent loads it), and a lazy tool
// (lazyTools) is offered once the matcher names it for a step —
// browser_status stays on the wire from step one, so even a turn the matcher
// never routes can check whether the bridge is paired. Tools arrive with the
// task, not before it. Every other agent's turn list is its allowlist unchanged.
//
// version moves whenever the offered set changes, and the loop re-resolves the
// provider tool array on it exactly as it does on the registry's generation.
// Only RunLoop touches a turnToolset, so it needs no lock.
type turnToolset struct {
	base      []string
	suggested []string
	version   uint64
}

// newTurnToolset narrows an allowlist to the wire list a turn starts with.
//
// matcherTurn drops the ids the intent matcher keeps off step one: the globs
// whose expansion would be upfront knowledge (the "mcp_*" glob, which ForAgent
// would expand to every MCP tool the registry happens to hold, and the
// "browser_*" glob, whose ops ride the wire only once the family is offered),
// and every lazy tool (lazyTools) — a turn that never describes a document,
// recording, picture, agent delegation or reminder should not pay their
// definitions on every request.
// browser_status and the doc tools are concrete ids in the allowlist, so the
// allowlist keeps accepting a call either way; only the wire is narrower. Only
// an agent that runs the matcher can safely set it — with it false every id is
// kept, and the globs expand from the first step as they always did.
func newTurnToolset(allow []string, matcherTurn bool) *turnToolset {
	base := make([]string, 0, len(allow))
	for _, id := range allow {
		if matcherTurn {
			if strings.Contains(id, "*") &&
				(strings.HasPrefix(id, "mcp_") || strings.HasPrefix(id, "browser_")) {
				continue
			}
			if lazyToolID(id) {
				continue
			}
		}
		base = append(base, id)
	}
	return &turnToolset{base: base}
}

// lazyToolID reports whether id is one of the tools the wire withholds until
// the matcher names it for a plan step.
func lazyToolID(id string) bool {
	for _, lt := range lazyTools {
		if lt.ID == id {
			return true
		}
	}
	return false
}

// offer adds one concrete tool to the turn's wire list — an MCP tool or a lazy
// tool named by the intent matcher, or a browser takeover op
// surfaced when the matcher named the browser-takeover skill for the plan or the
// agent loaded that skill. A repeated id, a glob rather than a concrete id, an
// empty one, an id outside those families, or an id the base already covers
// (exactly, or through a glob it carries) is a no-op, so a matcher naming the
// same tool for two steps costs nothing.
func (t *turnToolset) offer(id string) {
	if id == "" || strings.Contains(id, "*") {
		return
	}
	if !strings.HasPrefix(id, "mcp_") && !strings.HasPrefix(id, "browser_") && !lazyToolID(id) {
		return
	}
	for _, have := range t.base {
		if have == id {
			return
		}
		if strings.HasSuffix(have, "*") && strings.HasPrefix(id, strings.TrimSuffix(have, "*")) {
			return
		}
	}
	for _, have := range t.suggested {
		if have == id {
			return
		}
	}
	t.suggested = append(t.suggested, id)
	sort.Strings(t.suggested)
	t.version++
}

// wireIDs is the list handed to ForAgent. It is a fresh copy each call, because
// the caller keeps it across steps.
func (t *turnToolset) wireIDs() []string {
	out := make([]string, 0, len(t.base)+len(t.suggested))
	out = append(out, t.base...)
	out = append(out, t.suggested...)
	return out
}
