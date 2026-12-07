package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// imageUserRow builds an image-only user message (an attachment with no caption).
// name is the optional original filename the client sent.
func imageUserRow(name ...string) *session.MessageWithParts {
	n := ""
	if len(name) > 0 {
		n = name[0]
	}
	data, _ := json.Marshal(session.ImagePartData{MediaType: "image/png", Data: "aGVsbG8=", Name: n})
	return &session.MessageWithParts{
		Info:  session.MessageInfo{Role: session.RoleUser},
		Parts: []session.Part{{Type: session.PartImage, Data: data}},
	}
}

// guidanceRow builds a display-only user message — what recordGuidanceMessage
// stores when the user types while the agent is running.
func guidanceRow(text string) *session.MessageWithParts {
	return &session.MessageWithParts{
		Info:  session.MessageInfo{Role: session.RoleUser, DisplayOnly: true},
		Parts: []session.Part{digestTextPart(text)},
	}
}

func userRow(text string) *session.MessageWithParts {
	return &session.MessageWithParts{
		Info:  session.MessageInfo{Role: session.RoleUser},
		Parts: []session.Part{digestTextPart(text)},
	}
}

func assistantToolRow(name, input string) *session.MessageWithParts {
	return &session.MessageWithParts{
		Info:  session.MessageInfo{Role: session.RoleAssistant},
		Parts: []session.Part{digestToolPart(name, input, "ignored output")},
	}
}

func assistantTextRow(text string) *session.MessageWithParts {
	return &session.MessageWithParts{
		Info:  session.MessageInfo{Role: session.RoleAssistant},
		Parts: []session.Part{digestTextPart(text)},
	}
}

// #2 — mid-turn guidance is recorded as a display-only user row. The turn's
// request is the real user message, not the guidance, so the summary must not
// mistake the guidance for the request and must keep the pre-guidance tools.
func TestFindTurnRequestSkipsGuidance(t *testing.T) {
	messages := []*session.MessageWithParts{
		userRow("Add a logout button"),
		assistantToolRow("read", `{"path":"app/nav.tsx"}`),
		guidanceRow("actually, put it in the sidebar"),
		assistantToolRow("edit", `{"path":"app/sidebar.tsx"}`),
		assistantTextRow("Added it to the sidebar."),
	}

	idx, text := findTurnRequest(messages)
	if idx != 0 {
		t.Fatalf("findTurnRequest idx = %d, want 0 (the real request, not the guidance)", idx)
	}
	if text != "Add a logout button" {
		t.Fatalf("findTurnRequest text = %q, want the real request", text)
	}

	digest := buildTurnDigest(messages, idx, text)
	if !strings.Contains(digest, "Add a logout button") {
		t.Errorf("digest lost the real request:\n%s", digest)
	}
	// The pre-guidance tool call must still be in the digest — a scan that
	// stopped at the guidance row would start the digest after it and drop this.
	if !strings.Contains(digest, `"path":"app/nav.tsx"`) {
		t.Errorf("digest dropped the pre-guidance tool call:\n%s", digest)
	}
	if strings.Contains(digest, "User request\nactually, put it in the sidebar") {
		t.Errorf("guidance was mistaken for the request:\n%s", digest)
	}
}

// findLastTextUserMessageIndex (the wire's turn-start) must also skip the
// display-only guidance row, or a full reload would slice the turn off at the
// guidance and send a request with no real user message.
func TestFindLastTextUserMessageIndexSkipsGuidance(t *testing.T) {
	messages := []*session.MessageWithParts{
		userRow("the real request"),
		assistantToolRow("bash", `{"command":"go test ./..."}`),
		guidanceRow("hang on, skip the slow tests"),
	}
	if got := findLastTextUserMessageIndex(messages); got != 0 {
		t.Fatalf("findLastTextUserMessageIndex = %d, want 0 (skip the guidance row)", got)
	}
}

// Image-only edge case — a turn the developer opens with an attachment and no
// caption is a real turn boundary. The request detection must land on it, not
// fall back to the PREVIOUS text turn (which would replay that turn on the wire
// and conflate two turns in the digest).
func TestFindTurnRequestImageOnlyTurn(t *testing.T) {
	messages := []*session.MessageWithParts{
		userRow("turn one: look at the code"),
		assistantTextRow("answer one"),
		imageUserRow(), // turn two: an image, no caption
		assistantToolRow("read", `{"path":"app/chart.tsx"}`),
		assistantTextRow("That chart renders the Q3 revenue."),
	}

	idx, text := findTurnRequest(messages)
	if idx != 2 {
		t.Fatalf("findTurnRequest idx = %d, want 2 (the image turn, not the previous text turn)", idx)
	}
	if text == "" {
		t.Fatal("findTurnRequest returned empty text for an image-only turn; the turn would be skipped")
	}
	if !strings.Contains(text, "image") {
		t.Errorf("stand-in request should mention the attachment, got %q", text)
	}

	// The wire's turn-start must also land on the image turn, not turn one.
	if got := findLastTextUserMessageIndex(messages); got != 2 {
		t.Fatalf("findLastTextUserMessageIndex = %d, want 2 (the image turn)", got)
	}

	// The digest must describe only turn two — turn one's request and answer
	// must not bleed in.
	digest := buildTurnDigest(messages, idx, text)
	if strings.Contains(digest, "turn one") || strings.Contains(digest, "answer one") {
		t.Errorf("digest conflated the previous turn into the image turn:\n%s", digest)
	}
	if !strings.Contains(digest, `"path":"app/chart.tsx"`) {
		t.Errorf("digest dropped the image turn's own tool call:\n%s", digest)
	}
}

// When the image carries an original filename, the stand-in request names it so
// the summary (and the next turn) can refer to the attachment by name.
func TestAttachmentOnlyRequestIncludesName(t *testing.T) {
	_, text := findTurnRequest([]*session.MessageWithParts{
		imageUserRow("invoice-q3.png"),
		assistantTextRow("That's the Q3 invoice."),
	})
	if !strings.Contains(text, "invoice-q3.png") {
		t.Errorf("stand-in request should name the image file, got %q", text)
	}
	// A nameless image falls back to the generic phrase (no empty parens).
	_, text = findTurnRequest([]*session.MessageWithParts{
		imageUserRow(),
		assistantTextRow("ok"),
	})
	if strings.Contains(text, "()") {
		t.Errorf("a nameless image must not render empty parens, got %q", text)
	}
	if !strings.Contains(text, "image") {
		t.Errorf("nameless image should still describe an image, got %q", text)
	}
}

// assistantResumableRow is an assistant message left in a resumable-interrupted
// state (a 429/network stop that offers Resume).
func assistantResumableRow() *session.MessageWithParts {
	return &session.MessageWithParts{
		Info:  session.MessageInfo{Role: session.RoleAssistant, Interrupted: &session.Interruption{Resumable: true}},
		Parts: []session.Part{digestToolPart("edit", `{"path":"x.go"}`, "")},
	}
}

// #1 — finishTurn skips writing continuity for a turn left resumable (the resume
// writes the authoritative record). lastAssistantResumable is the signal.
func TestLastAssistantResumable(t *testing.T) {
	if !lastAssistantResumable([]*session.MessageWithParts{userRow("go"), assistantResumableRow()}) {
		t.Error("a resumable last assistant message should report resumable")
	}
	if lastAssistantResumable([]*session.MessageWithParts{userRow("go"), assistantTextRow("done")}) {
		t.Error("a clean final must not report resumable")
	}
	// Only the LAST assistant message decides: a resumed turn's clean final wins.
	msgs := []*session.MessageWithParts{userRow("go"), assistantResumableRow(), assistantTextRow("recovered")}
	if lastAssistantResumable(msgs) {
		t.Error("an earlier resumable interruption must not count once a clean final follows")
	}
}

// Mid-turn guidance must reach the digest (it is part of what the developer
// asked), even though the wire and request-detection skip the display-only row.
func TestBuildTurnDigestIncludesGuidance(t *testing.T) {
	messages := []*session.MessageWithParts{
		userRow("add a logout button"),
		assistantToolRow("edit", `{"path":"nav.tsx"}`),
		guidanceRow("put it in the sidebar instead"),
		assistantToolRow("edit", `{"path":"sidebar.tsx"}`),
		assistantTextRow("Done, in the sidebar."),
	}
	digest := buildTurnDigest(messages, 0, "add a logout button")
	if !strings.Contains(digest, "Mid-turn guidance") || !strings.Contains(digest, "put it in the sidebar instead") {
		t.Errorf("digest dropped the mid-turn guidance:\n%s", digest)
	}
}

// An answer the agent gave that mid-turn guidance then superseded must survive
// into the digest (it becomes an intermediate text message), appearing once.
func TestBuildTurnDigestKeepsSupersededAnswer(t *testing.T) {
	messages := []*session.MessageWithParts{
		userRow("what is 2+2?"),
		assistantTextRow("It is 4."),
		guidanceRow("also, what is 3+3?"),
		assistantTextRow("And 3+3 is 6."),
	}
	digest := buildTurnDigest(messages, 0, "what is 2+2?")
	if !strings.Contains(digest, "It is 4.") {
		t.Errorf("the superseded answer was dropped from the digest:\n%s", digest)
	}
	if !strings.Contains(digest, "And 3+3 is 6.") {
		t.Errorf("the final answer is missing:\n%s", digest)
	}
	if n := strings.Count(digest, "And 3+3 is 6."); n != 1 {
		t.Errorf("the final answer should appear once, appeared %d times:\n%s", n, digest)
	}
}

func TestRedactSecrets(t *testing.T) {
	secrets := []string{
		"sk-ant-abcdef1234567890",
		"xyztoken12345abcde",
		"hunter2shhhhh",
		"AKIAIOSFODNN7EXAMPLE",
	}
	inputs := []string{
		"export API_KEY=sk-ant-abcdef1234567890",
		"Authorization: Bearer xyztoken12345abcde",
		`password = "hunter2shhhhh"`,
		"the key is AKIAIOSFODNN7EXAMPLE here",
	}
	for i, in := range inputs {
		out := redactSecrets(in)
		if strings.Contains(out, secrets[i]) {
			t.Errorf("redactSecrets left the secret in %q -> %q", in, out)
		}
		if !strings.Contains(out, "<redacted>") {
			t.Errorf("redactSecrets did not mark a redaction in %q -> %q", in, out)
		}
	}
	// Ordinary prose, including the word "token" used descriptively, is untouched.
	prose := "The function returns an error when the token count is high."
	if got := redactSecrets(prose); got != prose {
		t.Errorf("redactSecrets mangled prose: %q", got)
	}
}

// A tool-result user message (only tool parts) is NOT a turn the developer
// opened, so it must never be taken as the turn boundary.
func TestUserMessageHasContent(t *testing.T) {
	toolResult := &session.MessageWithParts{
		Info:  session.MessageInfo{Role: session.RoleUser},
		Parts: []session.Part{digestToolPart("read", `{"path":"x"}`, "contents")},
	}
	if userMessageHasContent(toolResult) {
		t.Error("a tool-result user message must not count as developer content")
	}
	if !userMessageHasContent(userRow("hi")) {
		t.Error("a text message must count as content")
	}
	if !userMessageHasContent(imageUserRow()) {
		t.Error("an image message must count as content")
	}
}

// The continuity block injected into the next turn now leads with the
// developer's own request (user_text), then the summary, so a back-reference
// like "do the second one" still resolves.
func TestFormatRecentTurnSummariesIncludesUserText(t *testing.T) {
	block := formatRecentTurnSummaries([]*session.TurnSummary{
		{TurnIndex: 3, UserText: "fix the login redirect", Summary: "Fixed it and added tests."},
	})
	if !strings.Contains(block, "fix the login redirect") {
		t.Errorf("continuity block should include the developer's request:\n%s", block)
	}
	if !strings.Contains(block, "Fixed it and added tests.") {
		t.Errorf("continuity block should include the summary:\n%s", block)
	}
	if !strings.Contains(block, "Turn 3") {
		t.Errorf("continuity block should label the turn:\n%s", block)
	}
}

// Rows with no stored user_text (older rows) fall back to the plain summary line.
func TestFormatRecentTurnSummariesFallsBackWithoutUserText(t *testing.T) {
	block := formatRecentTurnSummaries([]*session.TurnSummary{
		{TurnIndex: 1, Summary: "Did the thing."},
	})
	if strings.Contains(block, "the developer asked") {
		t.Errorf("empty user_text must not render an asked-line:\n%s", block)
	}
	if !strings.Contains(block, "- Turn 1: Did the thing.") {
		t.Errorf("fallback should be the plain summary line:\n%s", block)
	}
}

func TestCondenseUserText(t *testing.T) {
	// Newlines and tabs collapse to single spaces so the list format stays intact.
	if got := condenseUserText("line one\n\nline two\ttabbed"); got != "line one line two tabbed" {
		t.Errorf("condenseUserText = %q", got)
	}
	// A long request is capped (240 runes + one ellipsis rune).
	got := condenseUserText(strings.Repeat("x", 500))
	if n := len([]rune(got)); n > 241 {
		t.Errorf("condenseUserText len = %d runes, want <= 241", n)
	}
	if !strings.HasSuffix(got, "…") {
		t.Error("a capped request should end with an ellipsis")
	}
}

// #4 — turnFinalText is bounded to the current turn. A turn that ends without a
// plain-text reply (every assistant message carries a tool call) must NOT
// borrow the previous turn's answer.
func TestTurnFinalTextDoesNotLeakPreviousTurn(t *testing.T) {
	messages := []*session.MessageWithParts{
		userRow("turn one"),
		assistantTextRow("ANSWER TO TURN ONE"),
		userRow("turn two"),
		assistantToolRow("edit", `{"path":"x.go"}`), // tool-only: no final text this turn
	}
	// Turn two starts at index 2.
	if got := turnFinalText(messages, 2); got != "" {
		t.Fatalf("turnFinalText leaked across the turn boundary: %q", got)
	}

	digest := buildTurnDigest(messages, 2, "turn two")
	if strings.Contains(digest, "ANSWER TO TURN ONE") {
		t.Errorf("digest leaked the previous turn's answer:\n%s", digest)
	}
	if !strings.Contains(digest, "(no final text response)") {
		t.Errorf("digest should mark this turn as having no final response:\n%s", digest)
	}
}

// When this turn does have a final reply, turnFinalText returns it.
func TestTurnFinalTextReturnsThisTurnsReply(t *testing.T) {
	messages := []*session.MessageWithParts{
		userRow("turn one"),
		assistantTextRow("answer one"),
		userRow("turn two"),
		assistantToolRow("edit", `{"path":"x.go"}`),
		assistantTextRow("answer two"),
	}
	if got := turnFinalText(messages, 2); got != "answer two" {
		t.Fatalf("turnFinalText = %q, want %q", got, "answer two")
	}
}

// #1 — the digest tells the summarizer how the turn ended, so an interrupted or
// failed turn is not read as complete. A clean finish adds no note.
func TestTurnEndingNote(t *testing.T) {
	if n := turnEnding("stop", nil); n != "" {
		t.Errorf("a clean stop should add no ending note, got %q", n)
	}
	if n := turnEnding("end_turn", nil); n != "" {
		t.Errorf("end_turn should add no ending note, got %q", n)
	}
	for _, reason := range []string{"aborted", "step_limit", "panic", "error"} {
		if turnEnding(reason, nil) == "" {
			t.Errorf("exit reason %q should add an ending note", reason)
		}
	}
}

func TestAppendTurnEnding(t *testing.T) {
	base := "## Agent final response\n(no final text response)\n"
	withNote := appendTurnEnding(base, turnEnding("aborted", nil))
	if !strings.Contains(withNote, "## How the turn ended") {
		t.Errorf("appendTurnEnding dropped the section header:\n%s", withNote)
	}
	if !strings.Contains(withNote, "interrupted") {
		t.Errorf("appendTurnEnding dropped the interruption note:\n%s", withNote)
	}
	// An empty ending leaves the digest untouched (clean finishes).
	if got := appendTurnEnding(base, ""); got != base {
		t.Errorf("appendTurnEnding with no note changed the digest:\n%s", got)
	}
}
