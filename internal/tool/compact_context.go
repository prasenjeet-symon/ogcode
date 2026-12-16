package tool

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// minCompactSummaryChars rejects a summary too short to be carrying anything.
// The agent is about to drop most of the earlier messages in the turn in
// exchange for this text (a small verbatim tail of the newest steps is kept —
// see internal/agent/compaction_watermark.go); a one-liner means the work that
// came before is simply lost.
const minCompactSummaryChars = 80

// CompactContextTool lets the agent reclaim its own context mid-turn: it drops
// the earlier steps of the turn in exchange for a summary the agent writes,
// keeping the newest few steps verbatim after it (token-budgeted). It is
// offered to every read-capable agent on every provider. Shedding finished work
// keeps the model's reasoning focused on what the task still needs and stops that
// work being re-sent every step; the token saving is largest where the endpoint
// does not cache a repeated prefix, but the focus it buys helps a long turn
// anywhere.
//
// The tool itself only validates. The agent loop does the work: seeing this
// call, it records a watermark at the oldest message of a short verbatim tail
// (or at the calling message itself when even the newest step busts the tail
// budget), and from the next step onward assembles the request as the summary
// plus everything after that watermark. Nothing is deleted — the session store keeps every
// message, so history and the UI are unaffected — only the model-facing slice
// narrows.
type CompactContextTool struct{}

func NewCompactContextTool() CompactContextTool { return CompactContextTool{} }

func (CompactContextTool) ID() string { return "compact_context" }

func (CompactContextTool) Description() string {
	return "Replace everything you have done so far in this turn with a summary you write (at least 80 characters — shorter is rejected, nothing is dropped), freeing the context it occupies. The turn's opening user message and the session store are retained; only the intermediate steps leave your context. The newest few steps stay verbatim after your summary within a token budget (an oversized newest step is dropped whole rather than kept), so write the summary for everything BEFORE that tail in full — no need to duplicate it in detail. Use it when earlier steps have served their purpose — large files you have extracted what you need from, searches whose answer you have recorded — and re-sending them on every remaining step is pure cost. The summary plus that kept tail are your only in-context record of that work for the rest of the turn, so the summary must carry every conclusion, file path, and decision you still need from before the tail, plus every ask_user answer and board contract item verbatim and each teammate's handle, task, and finished result or awaited state. Anything you leave out is gone and must be rediscovered from scratch."
}

func (CompactContextTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"required": ["summary"],
		"properties": {
			"summary": {
				"type": "string",
				"description": "A complete account of the turn so far, written for a reader who cannot see any of it. The newest few steps stay verbatim after your summary within a token budget, but still record the tail's verbatim items (ask_user answers, board contracts), because a later compaction swallows the tail. Include: the task and what remains; verbatim constraints — every ask_user question with the answer it got and any board contract posts preserved as written; each spawned teammate's handle, task, and finished result or awaited state; files you modified with test/build status; established facts with exact file paths and line ranges; decisions made and approaches ruled out; and the immediate next action. Omit raw file contents you have already drawn your conclusions from."
			}
		}
	}`)
}

// ParseCompactContextArgs extracts and validates the summary from a raw tool
// call. Exported so the agent loop reads the argument through exactly the same
// parser the tool validated it with, rather than a second, drifting copy.
func ParseCompactContextArgs(raw json.RawMessage) (string, error) {
	var params struct {
		Summary string `json:"summary"`
	}
	if err := DecodeArgs(raw, &params); err != nil {
		return "", err
	}
	summary := strings.TrimSpace(params.Summary)
	if summary == "" {
		return "", errors.New("summary is required")
	}
	if len(summary) < minCompactSummaryChars {
		return "", errors.New("summary is too short to stand in for the work it replaces")
	}
	return summary, nil
}

func (CompactContextTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	summary, err := ParseCompactContextArgs(args)
	if err != nil {
		// A validation failure must leave the context untouched. Returning the
		// reason as output (rather than an error) lets the agent correct itself
		// on the next step instead of failing the turn.
		return Result{
			Title:  "Compact Context",
			Output: "Context was NOT compacted: " + err.Error() + ". Nothing was dropped. Call compact_context again with a summary that fully stands in for the work so far, or carry on without compacting.",
		}, nil
	}

	return Result{
		Title: "Compact Context",
		// "compacted" is the agent loop's signal to record a watermark. It is set
		// only on this success path, so a rejected summary can never cause the
		// loop to drop context for a compaction that did not happen.
		Metadata: map[string]any{"compacted": true, "summaryChars": len(summary)},
		Output:   "Context compacted. Your summary now stands in for the earlier steps of this turn (kept: the turn's opening user message and the newest few steps verbatim within a token budget; retained in the session store but out of your context: the replaced steps) — from here on, that summary plus the kept tail is your only in-context record of that work. Continue the task; do not re-read what you already summarized unless the summary genuinely lacks something you now need.",
	}, nil
}
