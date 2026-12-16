package agent

import (
	"encoding/json"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// compactionWatermark is the in-turn counterpart to the user-turn boundary that
// already narrows the model-facing history. It records how far into the current
// turn the agent has summarized its own work, so later steps stop re-sending
// what the summary now stands for.
//
// The zero value means nothing has been compacted this turn.
type compactionWatermark struct {
	// messageID is the assistant message the narrowed history resumes at. For
	// an agent-driven compact_context it is the oldest message of the verbatim
	// tail kept after the summary (see agentCompactBoundary); for proactive
	// and reactive compaction it is proactiveCompactionBoundary's cut. Either
	// way it points AT an assistant message rather than past it: that message's
	// tool_calls and the tool_result(s) answering them must stay together, or
	// the next request is structurally invalid.
	messageID session.MessageID
	// summary is what the agent wrote in place of everything before messageID.
	summary string
}

// set records a new watermark.
//
// It deliberately does NOT require messageID to be present in the working set.
// The loop folds each iteration's new messages in at the top of the following
// iteration, so the assistant message that carried the compact_context call —
// and often the whole tail agentCompactBoundary picks — is written to the
// store but not yet in the slice when this is called. Requiring presence here
// would reject every real compaction. The ID is resolved lazily instead, by
// sliceStart, once the fold has happened.
//
// It refuses to move backwards when both watermarks are resolvable: a summary
// can only ever describe more of the turn than the one before it, so an earlier
// messageID would silently readmit history the agent already discarded.
func (w *compactionWatermark) set(messageID session.MessageID, summary string, messages []*session.MessageWithParts) bool {
	if messageID == "" || summary == "" {
		return false
	}
	if w.messageID != "" {
		prev, next := indexOfMessage(messages, w.messageID), indexOfMessage(messages, messageID)
		if prev >= 0 && next >= 0 && next <= prev {
			return false
		}
	}
	w.messageID = messageID
	w.summary = summary
	return true
}

// active reports whether anything has been compacted this turn.
func (w compactionWatermark) active() bool { return w.messageID != "" && w.summary != "" }

// indexOfMessage returns the position of a message in the working set, or -1
// when it is not present. Watermarks are stored as IDs rather than indices
// because the working set is refolded on every iteration, so an index captured
// on one step does not necessarily mean the same thing on the next.
func indexOfMessage(messages []*session.MessageWithParts, id session.MessageID) int {
	for i, m := range messages {
		if m.Info.ID == id {
			return i
		}
	}
	return -1
}

// sliceStart returns the index the model-facing history should begin at, given
// the turn boundary already computed by the caller. The later of the two wins:
// a watermark inside the current turn narrows further, and a watermark from a
// turn that has since ended is ignored rather than reaching backwards.
func (w compactionWatermark) sliceStart(messages []*session.MessageWithParts, turnStart int) int {
	if !w.active() {
		return turnStart
	}
	idx := indexOfMessage(messages, w.messageID)
	if idx > turnStart {
		return idx
	}
	return turnStart
}

// sliceTurn returns the current turn's working-set messages as narrowed by the
// watermark. The turn's opening user message at turnStart is always kept at
// index 0 so the original user prompt (and any images attached to it) survives
// compaction; only the intermediate steps between turnStart and the watermark
// are dropped.
func (w compactionWatermark) sliceTurn(messages []*session.MessageWithParts, turnStart int) []*session.MessageWithParts {
	start := w.sliceStart(messages, turnStart)
	if start <= turnStart {
		return messages[turnStart:]
	}
	out := make([]*session.MessageWithParts, 0, 1+len(messages)-start)
	out = append(out, messages[turnStart])
	return append(out, messages[start:]...)
}

// prependSummary puts the agent's summary in front of the narrowed history as a
// user message.
//
// When the slice already opens with the turn's user message (kept by sliceTurn
// so the original user prompt and any attached images survive), the summary is
// appended to that message's content so the request still opens with a single
// user turn followed by the watermarked assistant message. When the slice opens
// with an assistant message, a synthetic user message is prepended so the
// conversation still opens with a user turn.
func prependCompactionSummary(messages []provider.ModelMessage, summary string) []provider.ModelMessage {
	if summary == "" {
		return messages
	}
	if len(messages) > 0 && messages[0].Role == "user" && messages[0].ToolCallID == "" {
		var existing string
		if messages[0].Content != nil {
			_ = json.Unmarshal(messages[0].Content, &existing)
		}
		combined := compactionSummaryPreamble + summary
		if existing != "" {
			combined = existing + "\n\n" + combined
		}
		content, err := json.Marshal(combined)
		if err != nil {
			return messages
		}
		out := make([]provider.ModelMessage, len(messages))
		copy(out, messages)
		out[0].Content = content
		return out
	}
	content, err := json.Marshal(compactionSummaryPreamble + summary)
	if err != nil {
		return messages
	}
	out := make([]provider.ModelMessage, 0, len(messages)+1)
	out = append(out, provider.ModelMessage{Role: "user", Content: content})
	return append(out, messages...)
}

// stripCompactionSummary removes a trailing or standalone mid-turn compaction
// summary block from a user message's text, returning the original user prompt.
func stripCompactionSummary(text string) string {
	if strings.HasPrefix(text, compactionSummaryPreamble) {
		return ""
	}
	if idx := strings.Index(text, "\n\n"+compactionSummaryPreamble); idx >= 0 {
		return text[:idx]
	}
	return text
}

// compactionSummaryPreamble labels the summary so the model reads it as its own
// compacted record of the turn rather than as a fresh instruction from the user.
const compactionSummaryPreamble = "[Earlier steps of this turn have been compacted to reclaim context. " +
	"The following is the summary you wrote of that work; the messages it replaces are no longer available to you.]\n\n"

// canCompactContext reports whether an agent is one whose context grows by
// accumulating tool output across steps, and which therefore has something to
// reclaim. The "read" tool is the discriminator: an agent that pulls file
// contents into its context is the one that fills it. Utility agents that make
// a single structured call have nothing to compact and should not be offered a
// tool that only adds a decision to make.
func canCompactContext(a Agent) bool { return a.HasTool("read") }

// proactiveCompactionBoundary returns the working-set index at which the
// model-facing history should resume after a proactive (size-triggered)
// compaction, or -1 when the current turn is too short to narrow safely.
//
// It keeps the last keep working-set messages verbatim and treats everything
// before the boundary as covered by the compaction summary. The boundary is
// pulled back to the nearest assistant message so the narrowed slice starts on
// the one front edge every provider accepts — an assistant message never
// depends on anything before it for tool-call pairing, whereas a tool result
// orphaned from its call is rejected. This is the same anchor the agent-driven
// compact_context watermark uses (it points at the assistant message that
// carried the call).
//
// Anchoring in working-set space rather than the summarizer's converted space
// is what makes it safe: convertMessages expands one working-set message into
// one OR MORE provider messages, so keeping the last keep working-set messages
// keeps at least keep provider messages — a superset of the last keep provider
// messages the summarizer kept verbatim. Everything the watermark then drops is
// therefore a subset of what the summary already covers; nothing goes missing.
func proactiveCompactionBoundary(messages []*session.MessageWithParts, turnStart, keep int) int {
	if turnStart < 0 || keep < 1 {
		return -1
	}
	b := len(messages) - keep
	if b <= turnStart {
		return -1
	}
	// Move the boundary earlier (keeping MORE recent context, never less) until
	// it lands on an assistant message. Bounded by turnStart, and assistant
	// messages are frequent — every step creates one — so this rarely moves far.
	for b > turnStart && messages[b].Info.Role != session.RoleAssistant {
		b--
	}
	if b <= turnStart {
		return -1
	}
	return b
}

// compactTailStepsEnv and compactTailTokensEnv override the verbatim tail's
// built-in step count and token ceiling. Read per call, so a long-lived server
// picks up an override and tests can drive it with t.Setenv.
const compactTailStepsEnv = "OGCODE_COMPACT_TAIL_STEPS"
const compactTailTokensEnv = "OGCODE_COMPACT_TAIL_TOKENS"

// agentCompactMaxSteps is how many assistant steps the agent-driven
// compact_context keeps verbatim after the summary: the current step's own
// working state (the exact paths, error text, and tool-result shape a paraphrase
// loses worst) without re-admitting the finished work the call exists to shed.
// Counted in assistant messages — one step — never raw working-set messages,
// so a step with many parallel tool results still counts once and its pairs
// can never be split by the cut. Override with OGCODE_COMPACT_TAIL_STEPS.
const agentCompactMaxSteps = 3

// agentCompactTailTokens is the verbatim tail's token budget ceiling on a known
// window: the steps just before a compaction call are often the largest reads
// the turn has produced, and a count-only tail would keep exactly the weight the
// model was trying to shed. An unknown window (0) keeps
// agentCompactTailTokensUnknown. Override the ceiling with
// OGCODE_COMPACT_TAIL_TOKENS.
const agentCompactTailTokens = 12000
const agentCompactTailTokensUnknown = 8000

// agentCompactTailStepsMin/Max and agentCompactTailTokensMin/Max clamp the env
// overrides so a mistyped value cannot disable the tail by accident or park it
// past any window. Steps 0 is a deliberate "no tail" (the watermark stays at
// the calling message).
const (
	agentCompactTailStepsMin  = 0
	agentCompactTailStepsMax  = 50
	agentCompactTailTokensMin = 1000
	agentCompactTailTokensMax = 2000000
)

// agentCompactTailSteps returns how many assistant steps the verbatim tail may
// keep: agentCompactMaxSteps, overridden by OGCODE_COMPACT_TAIL_STEPS and
// clamped into [agentCompactTailStepsMin, agentCompactTailStepsMax].
func agentCompactTailSteps() int {
	return envInt(compactTailStepsEnv, agentCompactMaxSteps,
		agentCompactTailStepsMin, agentCompactTailStepsMax)
}

// agentCompactTailBudget returns the token budget for the verbatim tail kept
// by an agent-driven compaction: a quarter of the model's window, capped at
// agentCompactTailTokens (or OGCODE_COMPACT_TAIL_TOKENS when set). Scaling with
// the window is what lets a small model keep a usable tail at all (a fixed 12k
// budget could never fit an 8k window); the cap stops a 200k model keeping a
// proportionally huge tail (50k), because the agent-driven path's reader chose
// to reclaim aggressively (the overflow path keeps more, 8–40 messages, because
// it must guarantee the request fits). An unknown window uses 8k, or the
// override itself when one is set — a model whose window could not be probed is
// exactly where the developer may need to raise the cap by hand.
func agentCompactTailBudget(contextWindow int) int {
	if contextWindow <= 0 {
		return envInt(compactTailTokensEnv, agentCompactTailTokensUnknown,
			agentCompactTailTokensMin, agentCompactTailTokensMax)
	}
	ceiling := envInt(compactTailTokensEnv, agentCompactTailTokens,
		agentCompactTailTokensMin, agentCompactTailTokensMax)
	budget := contextWindow / 4
	if budget > ceiling {
		budget = ceiling
	}
	return budget
}

// agentCompactBoundary returns the working-set index the model-facing history
// should resume at after an agent-driven compact_context, or -1 to keep the
// caller at the calling assistant message. Unlike the proactive path it does
// NOT keep a fixed count of the last messages; it keeps the newest few STEPS
// verbatim — up to agentCompactMaxSteps assistant messages walking back from
// the end of the working set — bounded by agentCompactTailBudget tokens.
//
// The working set at the call site does not yet hold the calling assistant
// message or its tool_result (both fold in next iteration), so the newest
// message in the slice is the previous step's tool_result. Walking back from
// the end therefore counts that previous step as the newest kept step, which
// is also the largest-read case the token budget exists for. If even the
// newest step busts the budget the tail is abandoned entirely (-1) and the
// watermark stays at the calling message: keeping one oversized step verbatim
// would defeat the compaction, and a cut inside it would split its pairs.
// A LATER step busting the budget merely stops the walk there — the steps
// already kept stay kept.
//
// Everything before the returned index is covered by the agent's summary;
// everything from it onward stays verbatim. The boundary is always an
// assistant message strictly after turnStart, for the same pairing reason as
// proactiveCompactionBoundary.
func agentCompactBoundary(messages []*session.MessageWithParts, turnStart, contextWindow int) int {
	if turnStart < 0 {
		return -1
	}
	budget := agentCompactTailBudget(contextWindow)
	maxSteps := agentCompactTailSteps()
	boundary := -1
	tokens := 0
	steps := 0
	for i := len(messages) - 1; i > turnStart && steps < maxSteps; i-- {
		if messages[i].Info.Role != session.RoleAssistant {
			continue
		}
		tokens += stepTokens(messages, i)
		if tokens > budget {
			if steps == 0 {
				return -1 // the newest step alone busts: no tail at all
			}
			break // keep the steps already collected; shed this one whole
		}
		steps++
		boundary = i
	}
	// Nothing before the boundary is dropped when the walk kept a single
	// step and it is the first one after turnStart (boundary == turnStart+1):
	// the tail would be that step alone, which the calling message's own
	// neighbourhood already keeps. A multi-step walk that reaches the first
	// step IS a tail — the calling step is still to come, and every folded
	// step stays verbatim after the summary.
	if boundary <= turnStart {
		return -1
	}
	if steps == 1 && boundary == turnStart+1 {
		return -1
	}
	return boundary
}

// stepTokens estimates the tokens of the one step anchored at messages[idx]:
// the assistant message itself plus every following non-assistant message up
// to the next assistant message (its tool_result(s), and any display-only
// rows in between, which convertMessages drops but which are counted here
// anyway — over-counting only shrinks the tail, the safe direction). It
// mirrors the parts convertMessages actually sends, using tokens.go's
// estimator, so the tail budget prices what the wire carries.
func stepTokens(messages []*session.MessageWithParts, idx int) int {
	tokens := 0
	for i := idx; i < len(messages); i++ {
		if i > idx && messages[i].Info.Role == session.RoleAssistant {
			break
		}
		tokens += messageTokens(messages[i])
	}
	return tokens
}

// messageTokens estimates one working-set message's wire cost. Text, tool
// inputs, tool outputs/errors, reasoning, and tool images are counted; user
// attachments are charged the flat imageTokenEstimate (their base64 is never
// sent as text). A PartFile on a user message is charged the same flat rate:
// convertMessages does not expand it into text today (attachmentOnlyRequest
// names it), but pricing it keeps a file-heavy step from sneaking past the
// budget if that ever changes.
func messageTokens(m *session.MessageWithParts) int {
	tokens := 1 // role + framing, as in estimateRequestTokens
	for _, p := range m.Parts {
		switch p.Type {
		case session.PartText:
			var data session.TextPartData
			if json.Unmarshal(p.Data, &data) == nil {
				tokens += estimateTokens(data.Text)
			}
		case session.PartTool:
			var data session.ToolPartData
			if json.Unmarshal(p.Data, &data) == nil {
				tokens += estimateTokens(data.Tool)
				tokens += estimateTokens(string(data.State.Input))
				if data.State.Output != nil {
					tokens += estimateTokens(*data.State.Output)
				}
				if data.State.Error != nil {
					tokens += estimateTokens(*data.State.Error)
				}
				if data.State.Image != nil {
					tokens += imageTokenEstimate
				}
				tokens += estimateTokens(string(data.Extra))
			}
		case session.PartReasoning:
			var data session.ReasoningPartData
			if json.Unmarshal(p.Data, &data) == nil {
				tokens += estimateTokens(data.Text)
				tokens += estimateTokens(data.RedactedData)
			}
		case session.PartImage, session.PartFile:
			tokens += imageTokenEstimate
		}
	}
	return tokens
}
