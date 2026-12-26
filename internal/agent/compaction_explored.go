package agent

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// The explored record: what a compaction keeps of the agent's exploration.
//
// A summarizer-driven compaction hands the summarizer a bounded excerpt of the
// trimmed history, with every tool result cut to a few hundred characters. On a
// long turn that excerpt is a small fraction of what was trimmed — and the part
// it leaves out is the part that took the most work to build: which folders the
// agent listed, which files it outlined and read, which it changed. Measured on
// a 13-file and a 20-file task in a 6,000-file repository (2026-12-19), the
// agent came out of each compaction knowing its last few steps and nothing of
// the map it had walked, and walked it again: the project root, an 81 KB folder
// level, some twenty-five folder listings and as many file outlines, twice per
// run. Between a third and a half of all the map output it paid for was a
// repeat of something it had already fetched.
//
// None of that needs a model to remember. The tool calls are in the trimmed
// messages, each with its arguments, so the record is built from them directly:
// exact, complete however long the history is, and free. It is appended to the
// summary, travels wherever the summary travels (the in-turn watermark, the
// session row, the next turn), and is merged — not re-summarized — when a later
// compaction folds the earlier summary in.

// exploredHeading opens the record. It is also the marker splitExplored looks
// for, so it must not change shape without that function changing with it.
const exploredHeading = "## Already explored (recorded from the trimmed tool calls)"

// exploredIntro tells the agent how to use the record. It names the way back to
// any one entry (file_map, read) because the point is to make re-listing
// unnecessary, not to forbid looking at something again.
const exploredIntro = "These tool calls were made earlier in this session and their results were acted on. " +
	"The results are no longer in view, but the folders and files below are the ones the work has already identified. " +
	"To look at one again, call file_map or read on it directly — do not list the project root or a folder again only to rediscover what is recorded here."

// exploredRootLabel stands for a codebase_map call with no subdir.
const exploredRootLabel = "(project root)"

// exploredTruncatedNote marks a list that lost its oldest entries to the cap.
const exploredTruncatedNote = "(earlier entries not listed)"

// maxExploredPerKind caps each list. A list keeps its most recent entries: on a
// turn long enough to overflow, the latest folders and files are the ones the
// next steps are about. 150 paths is a few kilobytes — set against the hundreds
// of kilobytes a re-walk costs, there is no reason to be tighter.
const maxExploredPerKind = 150

// exploredKinds fixes the order and the label of each list, for rendering and
// for parsing alike.
var exploredKinds = []struct {
	label string
	pick  func(*exploredRecord) *exploredList
}{
	{"Folders listed with codebase_map:", func(r *exploredRecord) *exploredList { return &r.listed }},
	{"Files outlined with file_map:", func(r *exploredRecord) *exploredList { return &r.outlined }},
	{"Files read:", func(r *exploredRecord) *exploredList { return &r.read }},
	{"Files changed (edit, write):", func(r *exploredRecord) *exploredList { return &r.changed }},
}

// exploredList is one list of the record: paths in first-seen order.
type exploredList struct {
	items     []string
	truncated bool
}

func (l *exploredList) add(item string) {
	if item == "" {
		return
	}
	for _, have := range l.items {
		if have == item {
			return
		}
	}
	l.items = append(l.items, item)
}

func (l *exploredList) remove(item string) {
	for i, have := range l.items {
		if have == item {
			l.items = append(l.items[:i], l.items[i+1:]...)
			return
		}
	}
}

// exploredRecord is the mechanical ledger of one or more compactions.
type exploredRecord struct {
	listed   exploredList // folders opened with codebase_map
	outlined exploredList // files outlined with file_map
	read     exploredList // files read
	changed  exploredList // files edited or written
}

func (r *exploredRecord) empty() bool {
	return len(r.listed.items) == 0 && len(r.outlined.items) == 0 &&
		len(r.read.items) == 0 && len(r.changed.items) == 0
}

// merge folds a later record into r, keeping first-seen order.
func (r *exploredRecord) merge(later exploredRecord) {
	for _, k := range exploredKinds {
		into, from := k.pick(r), k.pick(&later)
		for _, item := range from.items {
			into.add(item)
		}
		into.truncated = into.truncated || from.truncated
	}
}

// normalize makes the file lists disjoint and applies the cap.
//
// A file appears once, under the strongest thing that happened to it: changed
// outranks read, read outranks outlined. A changed file has necessarily been
// looked at, so listing it three times would spend the record's bytes on saying
// the same thing.
func (r *exploredRecord) normalize() {
	for _, item := range r.changed.items {
		r.read.remove(item)
		r.outlined.remove(item)
	}
	for _, item := range r.read.items {
		r.outlined.remove(item)
	}
	for _, k := range exploredKinds {
		l := k.pick(r)
		if over := len(l.items) - maxExploredPerKind; over > 0 {
			l.items = append([]string(nil), l.items[over:]...)
			l.truncated = true
		}
	}
}

// render writes the record as the section appended to a compaction summary, or
// "" when there is nothing to record.
func (r *exploredRecord) render() string {
	if r.empty() {
		return ""
	}
	var b strings.Builder
	b.WriteString(exploredHeading)
	b.WriteString("\n\n")
	b.WriteString(exploredIntro)
	b.WriteString("\n")
	b.WriteString(r.renderLists())
	return strings.TrimRight(b.String(), "\n")
}

// renderLists writes the lists alone — what the summarizer is shown as data.
func (r *exploredRecord) renderLists() string {
	var b strings.Builder
	for _, k := range exploredKinds {
		l := k.pick(r)
		if len(l.items) == 0 {
			continue
		}
		b.WriteString("\n")
		b.WriteString(k.label)
		b.WriteString("\n")
		if l.truncated {
			b.WriteString("- " + exploredTruncatedNote + "\n")
		}
		for _, item := range l.items {
			b.WriteString("- " + item + "\n")
		}
	}
	return b.String()
}

// splitExplored separates a stored compaction summary from the record appended
// to it. A summary without a record comes back unchanged with an empty record.
//
// The record is always the last section, so everything from the heading to the
// end is the record. The last occurrence is taken: should a summarizer ever
// echo the heading inside its own text, the real record is still the one at the
// end.
func splitExplored(summary string) (rest string, rec exploredRecord) {
	idx := strings.LastIndex(summary, exploredHeading)
	if idx < 0 || (idx > 0 && summary[idx-1] != '\n') {
		return summary, rec
	}
	rest = strings.TrimRight(summary[:idx], "\n")
	var current *exploredList
	for _, line := range strings.Split(summary[idx+len(exploredHeading):], "\n") {
		line = strings.TrimRight(line, "\r")
		if matched := exploredKindByLabel(&rec, line); matched != nil {
			current = matched
			continue
		}
		if current == nil || !strings.HasPrefix(line, "- ") {
			continue
		}
		item := strings.TrimSpace(strings.TrimPrefix(line, "- "))
		if item == exploredTruncatedNote {
			current.truncated = true
			continue
		}
		current.add(item)
	}
	return rest, rec
}

func exploredKindByLabel(rec *exploredRecord, line string) *exploredList {
	for _, k := range exploredKinds {
		if line == k.label {
			return k.pick(rec)
		}
	}
	return nil
}

// collectExplored builds the record of the tool calls in msgs.
//
// dir is the session's working directory: a path under it is recorded relative
// to it, which is how codebase_map's subdir is already written and a third the
// length. A call whose result came back as an error is skipped — a folder that
// could not be listed was not explored.
func collectExplored(msgs []provider.ModelMessage, dir string) exploredRecord {
	var rec exploredRecord

	failed := make(map[string]bool)
	for _, m := range msgs {
		if m.Role != "tool" || m.ToolCallID == "" || m.Content == nil {
			continue
		}
		var content string
		if json.Unmarshal(m.Content, &content) == nil && strings.HasPrefix(content, "Error: ") {
			failed[m.ToolCallID] = true
		}
	}

	for _, m := range msgs {
		for _, call := range decodeToolCalls(m.ToolCalls) {
			if failed[call.ID] {
				continue
			}
			args := json.RawMessage(call.Function.Arguments)
			switch call.Function.Name {
			case "codebase_map":
				var p struct {
					Subdir string `json:"subdir"`
				}
				if tool.DecodeArgs(args, &p) == nil {
					rec.listed.add(exploredFolder(p.Subdir, dir))
				}
			case "file_map":
				rec.outlined.add(exploredPath(argPath(args), dir))
			case "read":
				var p struct {
					Path  string `json:"path"`
					Files []struct {
						Path string `json:"path"`
					} `json:"files"`
				}
				if tool.DecodeArgs(args, &p) == nil {
					rec.read.add(exploredPath(p.Path, dir))
					for _, f := range p.Files {
						rec.read.add(exploredPath(f.Path, dir))
					}
				}
			case "edit", "write":
				rec.changed.add(exploredPath(argPath(args), dir))
			}
		}
	}
	return rec
}

// summaryToolCall is one entry of ModelMessage.ToolCalls as convertMessages
// writes it.
type summaryToolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func decodeToolCalls(raw json.RawMessage) []summaryToolCall {
	if len(raw) == 0 {
		return nil
	}
	var calls []summaryToolCall
	if json.Unmarshal(raw, &calls) != nil {
		return nil
	}
	return calls
}

func argPath(args json.RawMessage) string {
	var p struct {
		Path string `json:"path"`
	}
	if tool.DecodeArgs(args, &p) != nil {
		return ""
	}
	return p.Path
}

// exploredPath normalizes a file path for the record.
func exploredPath(path, dir string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	path = filepath.Clean(path)
	if dir != "" && filepath.IsAbs(path) {
		if rel, err := filepath.Rel(filepath.Clean(dir), path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			path = rel
		}
	}
	return filepath.ToSlash(path)
}

// exploredFolder normalizes a codebase_map subdir; the project root gets a
// label, since an empty line would read as nothing.
func exploredFolder(subdir, dir string) string {
	path := exploredPath(subdir, dir)
	if path == "" || path == "." {
		return exploredRootLabel
	}
	return path
}

// The summarizer's view of the trimmed history.

// summaryToolArgChars bounds one tool call's arguments in the summarizer's
// excerpt. Enough for a path and the opening of an edit; an edit's full old and
// new text, or a written file's whole content, would otherwise take the excerpt
// for itself.
const summaryToolArgChars = 400

// summaryHistoryHeadChars is how much of the START of the trimmed history a
// first compaction keeps for the summarizer. The opening steps are where the
// agent reads the task and says what it intends to do; on a first compaction
// no prior summary carries them, so keeping only the tail dropped them outright.
const summaryHistoryHeadChars = 6_000

// navigationResultStub replaces the result of a call the explored record
// already accounts for. What the summarizer was shown before — the first few
// hundred characters of a folder map — is the map's own header: no use for a
// summary, and the largest single item in the excerpt.
func navigationResultStub(toolName string) (string, bool) {
	switch toolName {
	case "codebase_map", "file_map":
		return "(output omitted here; the call is recorded in the tool-call record)", true
	}
	return "", false
}

// renderToolCallsForSummary writes an assistant message's tool calls one per
// line as name(arguments), each argument string bounded.
func renderToolCallsForSummary(raw json.RawMessage) string {
	calls := decodeToolCalls(raw)
	if len(calls) == 0 {
		return truncateHeadTail(string(raw), summaryToolArgChars, 0)
	}
	lines := make([]string, 0, len(calls))
	for _, call := range calls {
		lines = append(lines, call.Function.Name+"("+truncateHeadTail(call.Function.Arguments, summaryToolArgChars, 0)+")")
	}
	return strings.Join(lines, "\n")
}

// clipSummaryHistory bounds the excerpt handed to the summarizer.
//
// With a prior summary the oldest part is already summarized, so the most
// recent slice is the right one to keep. Without one — a first compaction —
// nothing else carries the opening steps, so the excerpt keeps the head as well
// and drops the middle.
func clipSummaryHistory(history string, maxChars int, hasPriorSummary bool) string {
	if len(history) <= maxChars {
		return history
	}
	if hasPriorSummary || maxChars <= 2*summaryHistoryHeadChars {
		return "...(older history omitted — see the prior summary)\n" + history[len(history)-maxChars:]
	}
	head := history[:summaryHistoryHeadChars]
	tail := history[len(history)-(maxChars-summaryHistoryHeadChars):]
	return head + "\n...(middle of the history omitted; the tool-call record lists what it explored and changed)...\n" + tail
}

// sessionWorkDir is the directory a session's tool calls resolve relative paths
// against: the session's own when it has one, else the runner's.
func (lr *LoopRunner) sessionWorkDir(sessionID session.SessionID) string {
	dir := lr.Dir
	if lr.Store != nil && sessionID != "" {
		if sess, err := lr.Store.Get(sessionID); err == nil && sess != nil && sess.Directory != "" {
			dir = sess.Directory
		}
	}
	return dir
}
