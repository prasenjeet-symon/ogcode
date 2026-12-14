package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/id"
	"github.com/prasenjeet-symon/ogcode/internal/note"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// noteRunTimeout bounds one detached note loop, the same 600s the
// synchronous tool call used to impose. It now rides the detached goroutine
// instead of the caller's context, so bounding the note no longer means
// parking the delegating turn behind it.
const noteRunTimeout = 600 * time.Second

// pendingNotes tracks the detached note loops a runner has started and not
// yet finished. The interactive server never needs it — the process outlives
// every note and the loop's finalizer publishes note.updated when a page
// lands — but a headless `ogcode run` exits when its own loop ends, and
// without a drain a create_note started there would die mid-write with its
// row stuck at "generating". Keyed by the long-lived shared runner beside
// it, for the same reason as boardReports: LoopRunner is copied by value
// for children, and the tracker must outlive every copy.
var pendingNotes sync.Map // *LoopRunner → *pendingNoteSet

type pendingNoteSet struct {
	mu sync.Mutex
	wg sync.WaitGroup
}

func (s *pendingNoteSet) add()  { s.wg.Add(1) }
func (s *pendingNoteSet) done() { s.wg.Done() }

// WaitPendingNotes blocks until every detached note this runner started has
// finished (or panicked out). A headless caller that delegated notes must
// call it before exiting the process; the interactive server never does.
func (lr *LoopRunner) WaitPendingNotes() {
	if v, ok := pendingNotes.Load(lr); ok {
		v.(*pendingNoteSet).wg.Wait()
	}
}

func pendingNoteSetFor(lr *LoopRunner) *pendingNoteSet {
	v, _ := pendingNotes.LoadOrStore(lr, &pendingNoteSet{})
	return v.(*pendingNoteSet)
}

// StartNoteSession starts the NoteAgent for one topic ASYNCHRONOUSLY and
// returns at once with the still-"generating" note. It is the only door the
// main agent has to the NoteAgent (the create_note tool): a note is a
// minutes-long research-and-write loop over a deliverable the user reads
// later in the Wiki, so it must never park the delegating turn — the caller
// keeps working and the finished page announces itself through the loop's
// note.updated bus event (the Wiki refreshes; no result is pushed into the
// delegating conversation, and none is needed, because the note's content
// was never destined for it).
//
// The session and note rows are created synchronously, before the return,
// so the caller always learns the note's id and path and a failure to even
// start one is an ordinary error rather than a silently lost page. Only
// the loop itself is detached: it runs on a context derived from
// Background — NOT the caller's, which dies with the delegating tool call
// or turn — stripped of the parent's LoopControl and questions (and, off
// the headless path, permissions) exactly as RunTaskSession's child is,
// bounded by
// noteRunTimeout, with the parent model inherited and the effort carried
// from the delegating run. A panic in the detached loop is recovered and
// logged rather than taking the process (and with it the delegating
// session) down; the loop's own defers still finalize the row.
//
// Unlike RunTaskSession the session and its note row PERSIST: the note is a
// deliverable the user reads in the Wiki, not a transient investigation.
// The loop's note finalizer (RunLoop's deferred FinalizeBySession for
// SessionType "note") writes the agent's markdown into the row and the
// .ogcode/notes/<id>.md file, then publishes note.updated.
//
// Called by tool.CreateNoteTool via the tool.NoteFunc contract.
func (lr *LoopRunner) StartNoteSession(ctx context.Context, query, dir, model, providerID string) (tool.NoteResult, error) {
	if dir == "" {
		dir = lr.Dir
	}
	model, providerID = lr.resolveBackgroundModel(model, providerID)
	if model == "" && lr.Registry != nil {
		dp := lr.Registry.DefaultUsable()
		if dp == nil {
			dp = lr.DefaultProvider
		}
		if dp != nil {
			if models := dp.Models(); len(models) > 0 {
				model = models[0].ID
			}
		}
	}
	if lr.NoteStore == nil {
		return tool.NoteResult{}, fmt.Errorf("notes are not available in this environment (no note store)")
	}

	sess := &session.Session{
		ID:          session.NewSessionID(),
		Directory:   dir,
		Title:       "Note: " + truncateText(query, 60),
		Model:       model,
		Provider:    providerID,
		Effort:      runEffortFrom(ctx),
		SessionType: "note",
		CreatedAt:   session.Now(),
		UpdatedAt:   session.Now(),
	}
	if err := lr.Store.Create(sess); err != nil {
		return tool.NoteResult{}, fmt.Errorf("create note session: %w", err)
	}

	n := &note.Note{
		ID:        id.NewNoteID(),
		Directory: dir,
		Title:     truncateText(query, 60),
		Query:     query,
		SessionID: string(sess.ID),
		Source:    note.SourceAI,
		Status:    note.StatusGenerating,
		CreatedAt: note.Now(),
		UpdatedAt: note.Now(),
	}
	if err := lr.NoteStore.Create(n); err != nil {
		return tool.NoteResult{}, fmt.Errorf("create note: %w", err)
	}
	if lr.Bus != nil {
		lr.Bus.Publish("note.created", n)
	}

	userMsg := &session.MessageInfo{
		ID:        session.NewMessageID(),
		SessionID: sess.ID,
		Role:      session.RoleUser,
		Agent:     "note",
		CreatedAt: session.Now(),
	}
	if err := lr.Store.CreateMessage(userMsg); err != nil {
		return noteResultOf(n, dir), fmt.Errorf("create note user message: %w", err)
	}
	textData, _ := json.Marshal(session.TextPartData{Text: query})
	if err := lr.Store.CreatePart(&session.Part{
		ID:        session.NewPartID(),
		MessageID: userMsg.ID,
		SessionID: sess.ID,
		Type:      session.PartText,
		Data:      textData,
		CreatedAt: session.Now(),
		UpdatedAt: session.Now(),
	}); err != nil {
		return noteResultOf(n, dir), fmt.Errorf("create note user part: %w", err)
	}

	// A delegated note loop, stripped like RunTaskSession's child: no parent
	// LoopControl (its guidance/cancel must not leak into the note) and no
	// Questions (there is no UI watching a headless prompt). Permissions are
	// the exception, and only headlessly (audit #2 #2): the NoteAgent's
	// toolset includes bash, and a headless run's stored Deny rules / Ask
	// posture must not be escapable by delegating — without --yes the main
	// agent's bash is denied while its create_note child's ran. So when the
	// delegating ctx is headless the child keeps the parent's manager (its
	// global grants carry the stored Deny rules to every session) and the
	// headless markers below; interactively the posture is unchanged
	// (Permissions=nil, gated ctx — the first gate branch needs a manager).
	// Uncapped steps like a sub-agent (subagentMaxSteps = the main default),
	// and no auto-resume: a runaway note must not silently extend itself.
	childRunner := *lr
	childRunner.MaxSteps = subagentMaxSteps
	childRunner.MaxAutoResumes = 0
	headlessParent := HeadlessPermissionsEnabled(ctx) || HeadlessPromptEnabled(ctx)
	if !headlessParent {
		childRunner.Permissions = nil
	}
	childRunner.Questions = nil

	// Detached: derived from Background, never from the caller's ctx — that
	// one is cancelled when the delegating tool call returns, which is the
	// whole point of starting asynchronously. WithoutLoopControl is still
	// applied so no guidance/cancel surface leaks in from any ancestor.
	pending := pendingNoteSetFor(lr)
	pending.add()
	go func() {
		defer pending.done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("note agent loop panicked", "note", n.ID, "err", r, "stack", string(debug.Stack()))
			}
		}()
		noteCtx, cancel := context.WithTimeout(WithoutLoopControl(context.Background()), noteRunTimeout)
		defer cancel()
		// Headless inheritance (above): the detached ctx must carry the same
		// markers the delegating turn had, or executeTool's headless branch
		// (manager != nil && marker) never fires for the child. With --yes the
		// prompt marker propagates but the gate marker does not — the child
		// keeps lr.Permissions=nil there anyway, so it stays ungated.
		if HeadlessPromptEnabled(ctx) {
			noteCtx = WithHeadlessPrompt(noteCtx)
		}
		if HeadlessPermissionsEnabled(ctx) {
			noteCtx = WithHeadlessPermissions(noteCtx)
		}
		if runErr := childRunner.RunLoop(noteCtx, sess.ID, "note", 0, 0); runErr != nil {
			slog.Warn("note agent loop ended with an error", "note", n.ID, "err", runErr)
		}
	}()

	return noteResultOf(n, dir), nil
}

// WaitNoteSession is the synchronous twin of StartNoteSession, kept for
// callers that genuinely must hold the finished page (tests, embedders):
// it starts the note, then blocks until the detached loop's finalizer has
// persisted it, and reads the row back as the source of truth. The main
// agent never takes this path — create_note is wired to StartNoteSession;
// this exists so the synchronous contract remains testable without a
// second implementation drifting beside the async one.
func (lr *LoopRunner) WaitNoteSession(ctx context.Context, query, dir, model, providerID string) (tool.NoteResult, error) {
	started, err := lr.StartNoteSession(ctx, query, dir, model, providerID)
	if err != nil {
		return started, err
	}
	if lr.NoteStore == nil {
		return started, fmt.Errorf("notes are not available in this environment (no note store)")
	}
	// Poll the row the finalizer writes: the loop flips it to done/error
	// exactly once, when its deferred finalizer commits, so this read never
	// observes a half-written note. The caller's ctx bounds the wait.
	for {
		saved, err := lr.NoteStore.Get(started.NoteID)
		if err != nil {
			return started, fmt.Errorf("load finished note: %w", err)
		}
		if saved != nil && saved.Status != note.StatusGenerating {
			if saved.Status == note.StatusError {
				return noteResultOf(saved, dir), fmt.Errorf("note agent produced no content")
			}
			return noteResultOf(saved, dir), nil
		}
		select {
		case <-ctx.Done():
			return started, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// RunNoteSession is WaitNoteSession under its original name: the
// synchronous form earlier callers and tests were written against.
func (lr *LoopRunner) RunNoteSession(ctx context.Context, query, dir, model, providerID string) (tool.NoteResult, error) {
	return lr.WaitNoteSession(ctx, query, dir, model, providerID)
}

// noteResultOf projects a stored note onto the tool contract: the
// confirmation the delegating agent gets back.
func noteResultOf(n *note.Note, dir string) tool.NoteResult {
	path := n.FilePath()
	if path == "" {
		path = filepath.Join(dir, ".ogcode", "notes", n.ID+".md")
	}
	return tool.NoteResult{
		NoteID:  n.ID,
		Title:   n.Title,
		Path:    path,
		Content: n.Content,
		Status:  n.Status,
	}
}
