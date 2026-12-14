package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// CapabilityOffersKey is the result-metadata key carrying the concrete tool ids
// a match put on the turn's wire. The tool cannot touch the loop's toolset, so
// it reports them here and the loop offers them after the call completes.
const CapabilityOffersKey = "capabilityOffers"

// capabilityDescriptionChars bounds one match's description in the result. A
// grouped MCP server entry can list dozens of tool names; the agent needs enough
// to judge relevance, not a catalogue dump.
const capabilityDescriptionChars = 240

// CapabilityMatch is one catalogue entry the matcher paired with a request: a
// skill the agent can load, an MCP server whose tools it can call, or one of its
// own built-in tools that the wire withholds until something names it.
type CapabilityMatch struct {
	Kind        string `json:"kind"` // "skill", "mcp" or "tool"
	Name        string `json:"name"`
	Description string `json:"description"`
	// ToolIDs are the concrete tools this match puts on the wire — empty for a
	// skill, which is loaded through the skill tool rather than offered as one.
	ToolIDs []string `json:"-"`
}

// CapabilityMatchResult is one matcher answer.
type CapabilityMatchResult struct {
	Matches []CapabilityMatch
	// OfferIDs are the concrete tool ids the turn must offer for the matches to
	// be callable: an MCP server's tools, and each matched built-in tool with any
	// companion it needs.
	OfferIDs []string
	// Total is how many capabilities the description was compared against, so an
	// empty answer can say "none of the fourteen" rather than just "none".
	Total int
}

// CapabilityMatchFunc matches a description of the work in front of the agent
// against the capabilities it can reach. Implemented by
// agent.LoopRunner.MatchCapabilities and wired in from server.go and the CLI to
// avoid the tool→agent import cycle, exactly as DeepSearchFunc and
// AnalyzeImageFunc are.
type CapabilityMatchFunc func(ctx context.Context, tctx Context, description string) (CapabilityMatchResult, error)

// SkillMCPToolMatcher matches the task and plan in front of the agent against
// the skills, MCP servers and built-in tools it can reach — the pull-path twin
// of the plan matcher behind update_intent.
//
// The plan matcher is push-only: it reads the steps update_intent states, so
// work that emerges mid-turn (a library the agent did not expect, a task nobody
// planned for) never gets a suggestion. This tool is the way to ask. It returns
// names and descriptions only; a skill stays on disk until the agent loads it
// with the skill tool, while a matched MCP server's tools and matched built-in
// tools are offered on the wire by the loop for the rest of the turn.
type SkillMCPToolMatcher struct {
	Find CapabilityMatchFunc
	// WithoutSkills is set by a run that carries no skill tool (OGCODE_SKILLS_ENABLED
	// off, which the benchmark harness sets): the description must not send the
	// agent to load a matched skill with a tool it does not hold. The zero value
	// keeps the full description, so every existing caller is unchanged.
	WithoutSkills bool
}

func (SkillMCPToolMatcher) ID() string { return "skill_mcp_tool_matcher" }

func (m SkillMCPToolMatcher) Description() string {
	if m.WithoutSkills {
		return "Skill, MCP server and built-in tool matcher — the way you ask, as against the suggestions the system pushes. Stating a plan runs a matcher outside this conversation over its described steps and appends what fits to the update_intent result; this tool is the same question asked by you, for work no step described or a step whose suggestion came back empty. Use it instead of guessing or improvising: when the work changes direction mid-turn, or you are about to improvise on documents, spreadsheets, PDFs, video, a library or toolchain with its own conventions, or a procedure this project may already have written down. Pass a plain description of the work: what it produces, the file types, the library or service it needs, the procedure you are about to follow. One matcher call compares that description against every MCP server and built-in tool you can reach — the same catalogue the plan matcher uses — and returns the entries that plainly fit, most relevant first. A matched MCP server's tools and a matched built-in tool are put on your toolset for the rest of the turn. Favour a match — call the tool — and if one does not fit after all, say in one line why and continue. An empty answer is normal: nothing in the catalogue covers this work."
	}
	return "Skill, MCP server and built-in tool matcher — the way you ask, as against the suggestions the system pushes. Stating a plan runs a matcher outside this conversation over its described steps and appends what fits to the update_intent result; this tool is the same question asked by you, for work no step described or a step whose suggestion came back empty. Use it instead of guessing or improvising: when the work changes direction mid-turn, or you are about to improvise on documents, spreadsheets, PDFs, video, a library or toolchain with its own conventions, or a procedure this project may already have written down. Pass a plain description of the work: what it produces, the file types, the library or service it needs, the procedure you are about to follow. One matcher call compares that description against every skill, MCP server and built-in tool you can reach — the same catalogue the plan matcher uses — and returns the entries that plainly fit, most relevant first. A matched skill is the method for that work: load it with the skill tool before doing the work and follow its instructions rather than writing your own approach. A matched MCP server's tools and a matched built-in tool are put on your toolset for the rest of the turn. Favour a match — load and follow a skill, or call the tool — and if one does not fit after all, say in one line why and continue. An empty answer is normal: nothing in the catalogue covers this work."
}

func (SkillMCPToolMatcher) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"required": ["description"],
		"properties": {
			"description": {
				"type": "string",
				"description": "A plain description of the work you are about to do — what it produces, the file types, the library or service it needs, the procedure you will follow. One or two sentences; the concrete nouns are what the matcher keys on."
			}
		}
	}`)
}

func (t SkillMCPToolMatcher) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var input struct {
		Description string `json:"description"`
	}
	if err := DecodeArgs(args, &input); err != nil {
		return Result{}, fmt.Errorf("parse args: %w", err)
	}
	description := strings.TrimSpace(input.Description)
	if description == "" {
		// A bare call is a guess about the interface, not a reason to spend a
		// completion: the description is the whole question.
		return Result{
			Title:  "Skill, MCP and tool matches",
			Output: "Call skill_mcp_tool_matcher with a description of the work you are about to do — what it produces, the file types, the library or service, the procedure. Without it there is nothing to match.",
		}, nil
	}
	if t.Find == nil {
		return Result{
			Title:  "Skill, MCP and tool matches",
			Output: "Capability matching is unavailable in this session. Continue on your own judgement.",
		}, nil
	}

	res, err := t.Find(ctx, tctx, description)
	if err != nil {
		// Deliberately a normal result, not a tool error: a lookup that could not
		// run must leave the agent free to continue, not looking like a failed
		// call it has to recover from.
		return Result{
			Title:  "Skill, MCP and tool matches",
			Output: fmt.Sprintf("Could not match that description against the skills, MCP servers and tools available here (%v). Continue on your own judgement; if you know a skill's name, load it with the skill tool.", err),
		}, nil
	}

	result := Result{Title: "Skill, MCP and tool matches", Output: renderCapabilities(res)}
	if len(res.OfferIDs) > 0 {
		result.Metadata = map[string]any{CapabilityOffersKey: res.OfferIDs, "capabilityMatches": len(res.Matches)}
	}
	return result, nil
}

// renderCapabilities turns a matcher answer into the text the agent reads: one
// line per match with what it is and what to do about it, and a closing nudge to
// favour what matched. Every match is listed — the matcher is capped upstream —
// because dropping one here would silently undo a suggestion the model paid for.
func renderCapabilities(res CapabilityMatchResult) string {
	if res.Total == 0 {
		return "No skills, MCP servers or extra tools are configured in this project, so there is nothing to match. Continue on your own judgement."
	}
	if len(res.Matches) == 0 {
		return fmt.Sprintf("Nothing among the %d skills, MCP servers and tools available here matches that description. Continue on your own judgement — an empty answer is a normal result; if you know a skill's name, load it with the skill tool.", res.Total)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d of %d available skills, MCP servers and tools match.\n", len(res.Matches), res.Total)
	for _, m := range res.Matches {
		fmt.Fprintf(&b, "\n- %s %q", capabilityKindWord(m.Kind), m.Name)
		if d := clampCapabilityDescription(m.Description); d != "" {
			b.WriteString(" — " + d)
		}
		if m.Kind == "skill" {
			b.WriteString("\n  Load it with the skill tool before doing this work.")
		} else {
			b.WriteString("\n  Now on your toolset for the rest of this turn.")
		}
	}
	b.WriteString("\n\nFavour a match: load and follow a matched skill, or call a matched tool, rather than writing your own approach. If one does not fit after all, say in one line why and continue.")
	return b.String()
}

// capabilityKindWord names a catalogue kind the way the agent should read it.
func capabilityKindWord(kind string) string {
	switch kind {
	case "skill":
		return "skill"
	case "mcp":
		return "MCP server"
	default:
		return "built-in tool"
	}
}

// clampCapabilityDescription keeps one match's description short enough to scan,
// cutting on a rune boundary so a multi-byte character never leaves a broken
// tail in the result.
func clampCapabilityDescription(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= capabilityDescriptionChars {
		return s
	}
	cut := string([]rune(s)[:capabilityDescriptionChars])
	if i := strings.LastIndexAny(cut, " \n\t,.;:"); i > capabilityCharsFloor {
		cut = cut[:i]
	}
	return strings.TrimSpace(cut) + " …"
}

// capabilityCharsFloor keeps a clamped description from collapsing to a fragment
// when its only separator lands near the start.
const capabilityCharsFloor = 80
