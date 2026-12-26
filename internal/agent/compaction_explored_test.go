package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
)

// callMsg is an assistant message carrying tool calls in the shape
// convertMessages writes: id, function name, arguments as a JSON string.
func callMsg(text string, calls ...[3]string) provider.ModelMessage {
	type fn struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	type tc struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function fn     `json:"function"`
	}
	out := make([]tc, 0, len(calls))
	for _, c := range calls {
		out = append(out, tc{ID: c[0], Type: "function", Function: fn{Name: c[1], Arguments: c[2]}})
	}
	raw, _ := json.Marshal(out)
	m := provider.ModelMessage{Role: "assistant", ToolCalls: raw}
	if text != "" {
		m.Content = mustJSONString(text)
	}
	return m
}

func resultMsg(id, name, output string) provider.ModelMessage {
	return provider.ModelMessage{Role: "tool", ToolCallID: id, Name: name, Content: mustJSONString(output)}
}

func TestCollectExplored_ReadsEveryKindOfCallAndSkipsFailures(t *testing.T) {
	msgs := []provider.ModelMessage{
		{Role: "user", Content: mustJSONString("fix it")},
		callMsg("",
			[3]string{"c1", "codebase_map", `{}`},
			[3]string{"c2", "codebase_map", `{"subdir":"plugins/inputs/"}`},
			[3]string{"c3", "codebase_map", `{"subdir":"no/such/folder"}`},
		),
		resultMsg("c1", "codebase_map", "3573 files indexed"),
		resultMsg("c2", "codebase_map", "1965 files indexed"),
		resultMsg("c3", "codebase_map", "Error: subdir resolves outside the project directory"),
		callMsg("",
			[3]string{"c4", "file_map", `{"path":"/proj/plugins/inputs/nginx/nginx.go"}`},
			[3]string{"c5", "file_map", `{"path":"plugins/inputs/apache/apache.go","start_line":10}`},
			[3]string{"c6", "read", `{"path":"go.mod"}`},
			[3]string{"c7", "read", `{"files":[{"path":"/proj/a.go","ranges":[[1,9]]},{"path":"b.go"}]}`},
			// A model that stringifies the array is still read (tool.DecodeArgs).
			[3]string{"c8", "read", `{"files":"[{\"path\":\"c.go\"}]"}`},
			[3]string{"c9", "edit", `{"path":"/proj/plugins/inputs/nginx/nginx.go","old_string":"x","new_string":"y"}`},
			[3]string{"c10", "write", `{"path":"docs/new.md","content":"hello"}`},
			[3]string{"c11", "bash", `{"command":"go test ./..."}`},
			[3]string{"c12", "file_map", `{"path":"/elsewhere/outside.go"}`},
		),
	}

	rec := collectExplored(msgs, "/proj")

	want := map[string][]string{
		"listed":   {exploredRootLabel, "plugins/inputs"},
		"outlined": {"plugins/inputs/nginx/nginx.go", "plugins/inputs/apache/apache.go", "/elsewhere/outside.go"},
		"read":     {"go.mod", "a.go", "b.go", "c.go"},
		"changed":  {"plugins/inputs/nginx/nginx.go", "docs/new.md"},
	}
	got := map[string][]string{
		"listed": rec.listed.items, "outlined": rec.outlined.items, "read": rec.read.items, "changed": rec.changed.items,
	}
	for kind, items := range want {
		if strings.Join(got[kind], "|") != strings.Join(items, "|") {
			t.Errorf("%s = %q, want %q", kind, got[kind], items)
		}
	}
}

func TestExploredRecord_NormalizeKeepsAFileUnderItsStrongestKind(t *testing.T) {
	var rec exploredRecord
	for _, p := range []string{"a.go", "b.go", "c.go"} {
		rec.outlined.add(p)
	}
	rec.read.add("b.go")
	rec.read.add("c.go")
	rec.changed.add("c.go")

	rec.normalize()

	if got := strings.Join(rec.outlined.items, ","); got != "a.go" {
		t.Errorf("outlined = %q, want only the file that was never read or changed", got)
	}
	if got := strings.Join(rec.read.items, ","); got != "b.go" {
		t.Errorf("read = %q, want only the file that was not changed", got)
	}
	if got := strings.Join(rec.changed.items, ","); got != "c.go" {
		t.Errorf("changed = %q", got)
	}
}

func TestExploredRecord_CapKeepsTheMostRecentAndSaysSo(t *testing.T) {
	var rec exploredRecord
	for i := 0; i < maxExploredPerKind+25; i++ {
		rec.listed.add(fmt.Sprintf("pkg/f%03d", i))
	}
	rec.normalize()

	if len(rec.listed.items) != maxExploredPerKind {
		t.Fatalf("kept %d entries, want %d", len(rec.listed.items), maxExploredPerKind)
	}
	if rec.listed.items[0] != "pkg/f025" || rec.listed.items[maxExploredPerKind-1] != fmt.Sprintf("pkg/f%03d", maxExploredPerKind+24) {
		t.Errorf("the cap must drop the oldest entries; kept %q … %q", rec.listed.items[0], rec.listed.items[maxExploredPerKind-1])
	}
	rendered := rec.render()
	if !strings.Contains(rendered, "- "+exploredTruncatedNote) {
		t.Error("a capped list must say that earlier entries are not listed")
	}
	// The note survives a round trip and is not mistaken for a path.
	_, back := splitExplored("SUMMARY\n\n" + rendered)
	if !back.listed.truncated || len(back.listed.items) != maxExploredPerKind {
		t.Errorf("round trip lost the cap: truncated=%v items=%d", back.listed.truncated, len(back.listed.items))
	}
}

func TestSplitExplored_RoundTripsAndLeavesAPlainSummaryAlone(t *testing.T) {
	if rest, rec := splitExplored("just a summary\n\n## Next Steps\n- go on"); rest != "just a summary\n\n## Next Steps\n- go on" || !rec.empty() {
		t.Errorf("a summary without a record must come back unchanged, got %q / empty=%v", rest, rec.empty())
	}

	var rec exploredRecord
	rec.listed.add(exploredRootLabel)
	rec.listed.add("plugins/inputs")
	rec.outlined.add("a b/with space.go")
	rec.read.add("go.mod")
	rec.changed.add("plugins/inputs/nginx/nginx.go")
	stored := "HEADER\n\nthe summary text" + "\n\n" + rec.render()

	rest, back := splitExplored(stored)
	if rest != "HEADER\n\nthe summary text" {
		t.Errorf("summary part = %q", rest)
	}
	if back.render() != rec.render() {
		t.Errorf("record did not round-trip:\n%s\n--- want ---\n%s", back.render(), rec.render())
	}
	// A heading quoted mid-line is not a record.
	if rest, got := splitExplored("it said `" + exploredHeading + "` once"); !got.empty() || !strings.Contains(rest, "once") {
		t.Error("a heading that does not start a line must not be parsed as a record")
	}
}

// longTurn builds a turn shaped like the one that motivated the record: an
// opening exploration through the map, then enough shell work that the
// exploration is far outside the last 30,000 characters of history.
func longTurn(extraSteps int) []provider.ModelMessage {
	msgs := []provider.ModelMessage{
		{Role: "user", Content: mustJSONString("every input that polls several targets must keep going after a failure")},
		callMsg("OPENING-PLAN: shortlist the plugins that loop over several targets.",
			[3]string{"m1", "codebase_map", `{}`},
			[3]string{"m2", "codebase_map", `{"subdir":"plugins/inputs"}`}),
		resultMsg("m1", "codebase_map", "3573 files indexed in this project.\n"+strings.Repeat("ROOT-MAP-BODY ", 400)),
		resultMsg("m2", "codebase_map", "1965 files indexed under plugins/inputs.\n"+strings.Repeat("WIDE-LEVEL-BODY ", 4000)),
		callMsg("",
			[3]string{"m3", "codebase_map", `{"subdir":"plugins/inputs/nginx"}`},
			[3]string{"m4", "file_map", `{"path":"plugins/inputs/nginx/nginx.go"}`},
			[3]string{"m5", "edit", `{"path":"plugins/inputs/nginx/nginx.go","old_string":"` + strings.Repeat("o", 3000) + `","new_string":"n"}`}),
		resultMsg("m3", "codebase_map", strings.Repeat("FOLDER-BODY ", 200)),
		resultMsg("m4", "file_map", strings.Repeat("OUTLINE-BODY ", 100)),
		resultMsg("m5", "edit", "edited"),
	}
	for i := 0; i < extraSteps; i++ {
		id := fmt.Sprintf("b%d", i)
		msgs = append(msgs,
			callMsg("", [3]string{id, "bash", `{"command":"go test ./plugins/inputs/..."}`}),
			resultMsg(id, "bash", strings.Repeat("ok  \tgithub.com/x/y\t0.2s\n", 60)),
		)
	}
	return msgs
}

func TestLLMCompact_AppendsTheExploredRecordHoweverLongTheHistory(t *testing.T) {
	lr := &LoopRunner{}
	mock := &captureSummarizerProvider{summary: "THE SUMMARY"}
	msgs := longTurn(80) // ~70 KB of rendered history after the opening exploration

	addendum, _ := lr.llmCompact(context.Background(), "", mock, "mock-model", msgs, "", 0)

	if !strings.Contains(addendum, "THE SUMMARY") {
		t.Fatalf("no summary in addendum: %q", addendum)
	}
	_, rec := splitExplored(addendum)
	if got := strings.Join(rec.listed.items, "|"); got != exploredRootLabel+"|plugins/inputs|plugins/inputs/nginx" {
		t.Errorf("folders listed = %q; the opening exploration must be recorded even though it is far outside the summarizer's excerpt", got)
	}
	if got := strings.Join(rec.changed.items, "|"); got != "plugins/inputs/nginx/nginx.go" {
		t.Errorf("files changed = %q", got)
	}
	if len(rec.outlined.items) != 0 {
		t.Errorf("a changed file must not also be listed as outlined: %q", rec.outlined.items)
	}
	if !strings.Contains(addendum, exploredIntro) {
		t.Error("the record must say how to use it")
	}

	mock.mu.Lock()
	sent := mock.lastUserContent
	mock.mu.Unlock()
	// The summarizer is given the record as data…
	if !strings.Contains(sent, "### TOOL-CALL RECORD") || !strings.Contains(sent, "- plugins/inputs/nginx") {
		t.Errorf("summarizer prompt lacks the tool-call record")
	}
	// …the opening steps, which a first compaction has no prior summary for…
	if !strings.Contains(sent, "OPENING-PLAN: shortlist the plugins") {
		t.Error("summarizer prompt lost what the assistant said alongside its first tool calls")
	}
	// …and not the bodies of the maps the record already accounts for.
	for _, body := range []string{"ROOT-MAP-BODY", "WIDE-LEVEL-BODY", "FOLDER-BODY", "OUTLINE-BODY"} {
		if strings.Contains(sent, body) {
			t.Errorf("summarizer prompt still carries %s", body)
		}
	}
	// An edit's arguments are bounded: the path survives, the 3,000-character
	// old text does not.
	if !strings.Contains(sent, `edit({"path":"plugins/inputs/nginx/nginx.go"`) || strings.Contains(sent, strings.Repeat("o", summaryToolArgChars+50)) {
		t.Error("tool-call arguments in the excerpt must be kept short but keep their path")
	}
	if len(sent) > 45_000 {
		t.Errorf("summarizer prompt is %d characters; the excerpt bound no longer holds", len(sent))
	}
}

func TestLLMCompact_CarriesTheRecordAcrossCompactionsWithoutTheSummarizer(t *testing.T) {
	lr := &LoopRunner{}
	mock := &captureSummarizerProvider{summary: "FIRST SUMMARY"}
	first, _ := lr.llmCompact(context.Background(), "", mock, "mock-model", longTurn(20), "", 0)

	// A later stretch of the same turn explores and changes something else.
	later := []provider.ModelMessage{
		{Role: "user", Content: mustJSONString("continue")},
		callMsg("",
			[3]string{"n1", "codebase_map", `{"subdir":"plugins/inputs/apache"}`},
			[3]string{"n2", "read", `{"path":"plugins/inputs/apache/apache.go"}`},
			[3]string{"n3", "edit", `{"path":"plugins/inputs/apache/apache.go","old_string":"a","new_string":"b"}`}),
		resultMsg("n1", "codebase_map", "3 files indexed"),
		resultMsg("n2", "read", "package apache"),
		resultMsg("n3", "edit", "edited"),
	}
	for i := 0; i < 12; i++ {
		later = append(later, provider.ModelMessage{Role: "assistant", Content: mustJSONString(fmt.Sprintf("step %d", i))})
	}

	mock.summary = "SECOND SUMMARY"
	second, _ := lr.llmCompact(context.Background(), "", mock, "mock-model", later, first, 0)

	rest, rec := splitExplored(second)
	if !strings.Contains(rest, "SECOND SUMMARY") || strings.Contains(rest, exploredHeading) {
		t.Errorf("summary part wrong: %q", rest)
	}
	if strings.Count(second, exploredHeading) != 1 {
		t.Errorf("the addendum must carry exactly one record, found %d", strings.Count(second, exploredHeading))
	}
	if got := strings.Join(rec.listed.items, "|"); got != exploredRootLabel+"|plugins/inputs|plugins/inputs/nginx|plugins/inputs/apache" {
		t.Errorf("folders listed after the second compaction = %q; the first compaction's entries must survive", got)
	}
	if got := strings.Join(rec.changed.items, "|"); got != "plugins/inputs/nginx/nginx.go|plugins/inputs/apache/apache.go" {
		t.Errorf("files changed = %q", got)
	}
	if len(rec.read.items) != 0 {
		t.Errorf("apache.go was read and then changed; it belongs under changed only: %q", rec.read.items)
	}

	mock.mu.Lock()
	sent := mock.lastUserContent
	mock.mu.Unlock()
	// The summarizer merges the prior SUMMARY, and is never handed the prior
	// record to rewrite.
	if !strings.Contains(sent, "### PRIOR SUMMARY") || !strings.Contains(sent, "FIRST SUMMARY") {
		t.Error("prior summary was not folded in")
	}
	if strings.Contains(sent, exploredHeading) || strings.Contains(sent, exploredIntro) {
		t.Error("the prior record reached the summarizer; it must be merged mechanically instead")
	}
}

func TestLLMCompact_NoToolCallsLeavesTheAddendumAsItWas(t *testing.T) {
	lr := &LoopRunner{}
	mock := &captureSummarizerProvider{summary: "PLAIN"}

	addendum, _ := lr.llmCompact(context.Background(), "", mock, "mock-model", makeMessages(20), "", 0)

	if strings.Contains(addendum, exploredHeading) {
		t.Errorf("a history with no tool calls must not grow a record: %q", addendum)
	}
	mock.mu.Lock()
	sent := mock.lastUserContent
	mock.mu.Unlock()
	if strings.Contains(sent, "TOOL-CALL RECORD") {
		t.Error("an empty record must not be shown to the summarizer")
	}
}

func TestClipSummaryHistory(t *testing.T) {
	long := "HEAD-" + strings.Repeat("h", 9_995) + strings.Repeat("m", 40_000) + strings.Repeat("t", 9_995) + "-TAIL"

	first := clipSummaryHistory(long, 30_000, false)
	if !strings.HasPrefix(first, "HEAD-") || !strings.HasSuffix(first, "-TAIL") || !strings.Contains(first, "middle of the history omitted") {
		t.Error("a first compaction must keep the opening and the end of the history and mark the gap")
	}
	later := clipSummaryHistory(long, 30_000, true)
	if strings.Contains(later, "HEAD-") || !strings.HasSuffix(later, "-TAIL") || !strings.HasPrefix(later, "...(older history omitted") {
		t.Error("with a prior summary only the most recent slice is kept")
	}
	if got := clipSummaryHistory("short", 30_000, false); got != "short" {
		t.Errorf("a history within the bound must pass through, got %q", got)
	}
	for _, s := range []string{first, later} {
		if len(s) > 30_000+200 {
			t.Errorf("clipped history is %d characters", len(s))
		}
	}
}
