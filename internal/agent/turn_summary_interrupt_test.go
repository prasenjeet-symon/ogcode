package agent

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/memfile"
	"github.com/prasenjeet-symon/ogcode/internal/project"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// turnWriteArgs mirrors what finishTurn prepares before calling the turn-end
// writers: it loads the session's messages, locates the request, and builds the
// ending-stamped digest, so a test can call writeTurnSummary/writeTurnMemory
// with the same inputs the production path passes.
func turnWriteArgs(t *testing.T, store *session.Store, sessID session.SessionID, ending string) ([]*session.MessageWithParts, int, string, string) {
	t.Helper()
	msgs, err := store.GetMessages(sessID, "", 1000)
	if err != nil {
		t.Fatalf("load messages: %v", err)
	}
	idx, text := findTurnRequest(msgs)
	digest := appendTurnEnding(buildTurnDigest(msgs, idx, text), ending)
	return msgs, idx, text, digest
}

// addMsg stores one message with a single text or tool part.
func addMsg(t *testing.T, store *session.Store, sessID session.SessionID, role session.MessageRole, part session.Part) {
	t.Helper()
	info := &session.MessageInfo{ID: session.NewMessageID(), SessionID: sessID, Role: role, CreatedAt: session.Now()}
	if err := store.CreateMessage(info); err != nil {
		t.Fatalf("create %s message: %v", role, err)
	}
	part.ID = session.NewPartID()
	part.MessageID = info.ID
	part.SessionID = sessID
	part.CreatedAt = session.Now()
	part.UpdatedAt = session.Now()
	if err := store.CreatePart(&part); err != nil {
		t.Fatalf("create %s part: %v", role, err)
	}
}

// #1 — a turn that was interrupted (stopped, errored, hit its step limit) still
// did real work, and because the next turn is sent only its own messages, the
// summary is the only record of it. writeTurnSummary must therefore store a row
// even when the turn did not finish cleanly, and the stored summary must carry
// the "interrupted" status so the next turn does not read the work as done.
func TestWriteTurnSummary_InterruptedTurnIsRecorded(t *testing.T) {
	defer collapseSynthBackoff(t)()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	store := session.NewStore(database)
	dir := t.TempDir()
	lr := &LoopRunner{Store: store, Bus: bus.New(16), Dir: dir}

	sess := &session.Session{
		ID: session.NewSessionID(), ProjectID: dir, Directory: dir,
		Title: "t", Model: "mock-model", SessionType: "build",
		CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}

	// A turn that did real work: a request plus an edit tool call, but no final
	// text reply (the agent was interrupted before it answered).
	addMsg(t, store, sess.ID, session.RoleUser, digestTextPart("Refactor the auth module"))
	addMsg(t, store, sess.ID, session.RoleAssistant, digestToolPart("edit", `{"path":"internal/auth/auth.go"}`, "ok"))

	// Synthesis always fails, so the head+tail fallback stores the digest
	// itself — which must carry the request and the interruption note.
	p := &scribeScriptProvider{failures: 99, status: http.StatusInternalServerError}
	msgs, idx, text, digest := turnWriteArgs(t, store, sess.ID, turnEnding("aborted", nil))
	rem := newTurnRememberer(lr, sess.ID)
	lr.writeTurnSummary(context.Background(), sess.ID, p, "mock-model", msgs, idx, text, digest, rem)
	waitTurnSummary(context.Background(), sess.ID)

	summaries, err := store.RecentTurnSummaries(sess.ID, 5)
	if err != nil {
		t.Fatalf("recent turn summaries: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("turn summaries = %d, want 1 (the interrupted turn must still be recorded)", len(summaries))
	}
	body := summaries[0].Summary
	if !strings.Contains(body, "Refactor the auth module") {
		t.Errorf("stored summary lost the request:\n%s", body)
	}
	if !strings.Contains(body, "How the turn ended") || !strings.Contains(body, "interrupted") {
		t.Errorf("stored summary does not record that the turn was interrupted:\n%s", body)
	}
}

// A turn that never ran a step (its request is the last message) has no work to
// summarize: writeTurnSummary must store nothing and leave no stray briefing.
func TestWriteTurnSummary_SkipsTurnWithNoWork(t *testing.T) {
	defer collapseSynthBackoff(t)()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	store := session.NewStore(database)
	dir := t.TempDir()
	lr := &LoopRunner{Store: store, Bus: bus.New(16), Dir: dir}
	sess := &session.Session{
		ID: session.NewSessionID(), ProjectID: dir, Directory: dir,
		Title: "t", Model: "mock-model", SessionType: "build",
		CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	addMsg(t, store, sess.ID, session.RoleUser, digestTextPart("a request with no agent work yet"))

	p := &scribeScriptProvider{failures: 0, status: http.StatusOK}
	msgs, idx, text, digest := turnWriteArgs(t, store, sess.ID, turnEnding("aborted", nil))
	rem := newTurnRememberer(lr, sess.ID)
	lr.writeTurnSummary(context.Background(), sess.ID, p, "mock-model", msgs, idx, text, digest, rem)
	waitTurnSummary(context.Background(), sess.ID)

	summaries, err := store.RecentTurnSummaries(sess.ID, 5)
	if err != nil {
		t.Fatalf("recent turn summaries: %v", err)
	}
	if len(summaries) != 0 {
		t.Fatalf("turn summaries = %d, want 0 (a turn with no work must not be summarized)", len(summaries))
	}

}

// scribeRunner builds the runner and session the turn-end writers need, with a
// scribeRunner builds the runner and session the turn-end writers need, with a
// real store and memory dir so they run their production path, plus a turn that
// did real work (a request and an edit tool call).
func scribeRunner(t *testing.T) (*LoopRunner, *session.Session) {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	store := session.NewStore(database)
	dir := t.TempDir()
	lr := &LoopRunner{
		Store: store, Bus: bus.New(16), Dir: dir,
		MemFiles: memfile.NewStore(database), MemBarrier: memfile.NewManager(),
	}
	sess := &session.Session{
		ID: session.NewSessionID(), ProjectID: dir, Directory: dir,
		Title: "t", Model: "mock-model", SessionType: "build",
		CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	addMsg(t, store, sess.ID, session.RoleUser, digestTextPart("Refactor the auth module"))
	addMsg(t, store, sess.ID, session.RoleAssistant, digestToolPart("edit", `{"path":"internal/auth/auth.go"}`, "ok"))
	return lr, sess
}

// The turn summary is the session's own work, so it is written at the effort
// the session runs at — the level finishTurn stamped on the context — rather
// than at a fixed effort of its own.
func TestWriteTurnSummary_CarriesSessionEffort(t *testing.T) {
	defer collapseSynthBackoff(t)()
	lr, sess := scribeRunner(t)
	p := &recordingProvider{text: `{"summary":"Did the work.","briefing":"Done."}`}
	msgs, idx, text, digest := turnWriteArgs(t, lr.Store, sess.ID, turnEnding("aborted", nil))
	rem := newTurnRememberer(lr, sess.ID)
	lr.writeTurnSummary(withRunEffort(context.Background(), provider.EffortHigh), sess.ID, p, "mock-model", msgs, idx, text, digest, rem)
	waitTurnSummary(context.Background(), sess.ID)

	req := p.last()
	if !req.Thinking {
		t.Error("turn-summary request should ask for thinking")
	}
	if req.Effort != provider.EffortHigh {
		t.Errorf("turn-summary effort = %q, want %q", req.Effort, provider.EffortHigh)
	}
	if want := synthSummaryMaxTokens + synthThinkingHeadroom; req.MaxTokens != want {
		t.Errorf("turn-summary MaxTokens = %d, want %d", req.MaxTokens, want)
	}
}

// The memory file describes the same turn, so it runs at the same effort.
func TestWriteTurnMemory_CarriesSessionEffort(t *testing.T) {
	defer collapseSynthBackoff(t)()
	lr, sess := scribeRunner(t)
	p := &recordingProvider{text: "# Turn memory\n\nDid the work."}
	msgs, idx, text, digest := turnWriteArgs(t, lr.Store, sess.ID, "")
	rem := newTurnRememberer(lr, sess.ID)
	lr.writeTurnMemory(withRunEffort(context.Background(), provider.EffortMedium), sess.ID, sess, p, "mock-model", msgs, idx, text, digest, rem)
	lr.MemBarrier.Wait(context.Background(), project.Resolve(lr.Dir))

	req := p.last()
	if !req.Thinking {
		t.Error("turn-memory request should ask for thinking")
	}
	if req.Effort != provider.EffortMedium {
		t.Errorf("turn-memory effort = %q, want %q", req.Effort, provider.EffortMedium)
	}
}
