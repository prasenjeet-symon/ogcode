package agent

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// gateProvider drives turns for the summary-gate tests. The first summary call
// is held until release is closed (when set); mainErr, when it returns an error
// for a main-loop call, fails that call before any stream opens.
type gateProvider struct {
	mu       sync.Mutex
	summarys int
	systems  []string
	release  chan struct{}
	mainErr  func(ctx context.Context) error
}

func (p *gateProvider) ID() string { return "mock" }
func (p *gateProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}

func (p *gateProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	text := "TURN_DONE"
	if req.Task == provider.TaskTurnSummary {
		p.mu.Lock()
		p.summarys++
		n := p.summarys
		p.mu.Unlock()
		if n == 1 && p.release != nil {
			<-p.release
		}
		text = `{"summary":"SUMMARY_` + string(rune('0'+n)) + `","briefing":""}`
	} else {
		if p.mainErr != nil {
			if err := p.mainErr(ctx); err != nil {
				return nil, err
			}
		}
		p.mu.Lock()
		p.systems = append(p.systems, strings.Join(req.System, "\n"))
		p.mu.Unlock()
	}
	ch := make(chan provider.StreamEvent, 2)
	ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: text}
	fr := "stop"
	ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	close(ch)
	return ch, nil
}

func (p *gateProvider) lastSystem() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.systems) == 0 {
		return ""
	}
	return p.systems[len(p.systems)-1]
}

func (p *gateProvider) summaryCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.summarys
}

func gateRunner(t *testing.T, p *gateProvider) (*LoopRunner, *session.Session) {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := session.SetModelCapability(database, &session.ModelCapability{ImagesProbed: true, ModelID: "mock-model", ProbedAt: session.Now()}); err != nil {
		t.Fatalf("set capability: %v", err)
	}
	store := session.NewStore(database)
	reg := provider.NewRegistry()
	reg.Register(p)
	dir := t.TempDir()
	lr := &LoopRunner{Store: store, Bus: bus.New(256), Registry: reg, Tools: tool.NewRegistry(), Dir: dir, MaxSteps: 5, TurnSummary: true}
	sess := &session.Session{
		ID: session.NewSessionID(), Directory: dir, Title: "t",
		Model: "mock-model", SessionType: "build", CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	return lr, sess
}

func gatePrompt(t *testing.T, lr *LoopRunner, id session.SessionID, text string) {
	t.Helper()
	// Message order is by millisecond, so keep consecutive rows apart.
	time.Sleep(2 * time.Millisecond)
	addMsg(t, lr.Store, id, session.RoleUser, digestTextPart(text))
}

func gateRows(t *testing.T, lr *LoopRunner, id session.SessionID) []*session.TurnSummary {
	t.Helper()
	waitTurnSummary(context.Background(), id)
	rows, err := lr.Store.RecentTurnSummaries(id, 10)
	if err != nil {
		t.Fatalf("recent turn summaries: %v", err)
	}
	return rows
}

// The next turn waits as long as the summary takes. The release comes after the
// three seconds the wait used to be cut off at.
func TestRunLoop_WaitsForASlowSummary(t *testing.T) {
	p := &gateProvider{release: make(chan struct{})}
	lr, sess := gateRunner(t, p)
	events := lr.Bus.SubscribeAll()
	defer lr.Bus.Unsubscribe(events)

	gatePrompt(t, lr, sess.ID, "turn one")
	if err := lr.RunLoop(context.Background(), sess.ID, "build", 0, 0); err != nil {
		t.Fatalf("turn one: %v", err)
	}
	gatePrompt(t, lr, sess.ID, "turn two")
	time.AfterFunc(3500*time.Millisecond, func() { close(p.release) })
	if err := lr.RunLoop(context.Background(), sess.ID, "build", 0, 0); err != nil {
		t.Fatalf("turn two: %v", err)
	}
	if !strings.Contains(p.lastSystem(), "SUMMARY_1") {
		t.Fatalf("turn two ran without turn one's summary:\n%s", p.lastSystem())
	}
	var statuses []string
	for {
		select {
		case evt := <-events:
			if evt.Type == "loop.summary_wait" {
				statuses = append(statuses, string(evt.Properties))
			}
			continue
		default:
		}
		break
	}
	if len(statuses) != 2 || !strings.Contains(statuses[0], "waiting") || !strings.Contains(statuses[1], "done") {
		t.Errorf("loop.summary_wait events = %v, want waiting then done", statuses)
	}
	rows := gateRows(t, lr, sess.ID)
	if len(rows) != 2 || rows[0].UserText != "turn one" || rows[1].UserText != "turn two" {
		t.Errorf("rows out of turn order: %+v", rows)
	}
}

// Stopping a turn that is still waiting is a stop, not a failure.
func TestRunLoop_StopDuringTheSummaryWaitIsAnAbort(t *testing.T) {
	p := &gateProvider{release: make(chan struct{})}
	lr, sess := gateRunner(t, p)

	gatePrompt(t, lr, sess.ID, "turn one")
	if err := lr.RunLoop(context.Background(), sess.ID, "build", 0, 0); err != nil {
		t.Fatalf("turn one: %v", err)
	}
	gatePrompt(t, lr, sess.ID, "turn two")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	if err := lr.RunLoop(ctx, sess.ID, "build", 0, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("turn two err = %v, want context.Canceled", err)
	}
	if got, err := lr.Store.Get(sess.ID); err != nil || got.Status == session.StatusFailed {
		t.Errorf("stopped session left failed (err=%v)", err)
	}
	close(p.release)
	if rows := gateRows(t, lr, sess.ID); len(rows) != 1 {
		t.Errorf("rows = %d, want only turn one's (turn two never ran)", len(rows))
	}
}

// A stop that lands while the request is being sent is recorded as an abort and
// summarized, without a model call for a turn that produced nothing.
func TestRunLoop_StopWhileSendingKeepsTheTurnRecord(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &gateProvider{mainErr: func(ctx context.Context) error { cancel(); return ctx.Err() }}
	lr, sess := gateRunner(t, p)
	gatePrompt(t, lr, sess.ID, "stopped request")
	if err := lr.RunLoop(ctx, sess.ID, "build", 0, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	rows := gateRows(t, lr, sess.ID)
	if len(rows) != 1 || rows[0].UserText != "stopped request" || !strings.Contains(rows[0].Summary, "interrupted") {
		t.Fatalf("stopped turn not recorded as interrupted: %+v", rows)
	}
	if n := p.summaryCalls(); n != 0 {
		t.Errorf("summary model calls = %d, want 0 for a turn with no output", n)
	}
	msgs, _ := lr.Store.GetMessages(sess.ID, "", 50)
	if lastAssistantResumable(msgs) {
		t.Error("a user stop was left resumable")
	}
}

// A resumable failure is summarized at once, so a developer who types instead of
// resuming keeps the record; resuming replaces it and is not shown its own.
func TestRunLoop_ResumableTurnIsRecordedAndReplacedByItsResume(t *testing.T) {
	fail := true
	p := &gateProvider{mainErr: func(context.Context) error {
		if fail {
			return &provider.APIError{StatusCode: 401, Body: "bad key"}
		}
		return nil
	}}
	lr, sess := gateRunner(t, p)
	gatePrompt(t, lr, sess.ID, "do the thing")
	if err := lr.RunLoop(context.Background(), sess.ID, "build", 0, 0); err == nil {
		t.Fatal("expected the provider failure")
	}
	rows := gateRows(t, lr, sess.ID)
	if len(rows) != 1 || rows[0].UserText != "do the thing" || rows[0].RequestID == "" {
		t.Fatalf("resumable turn not recorded: %+v", rows)
	}

	fail = false
	if ok, err := lr.PrepareResume(sess.ID); err != nil || !ok {
		t.Fatalf("PrepareResume = %v, %v", ok, err)
	}
	if err := lr.RunLoop(context.Background(), sess.ID, "build", 0, 0); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if strings.Contains(p.lastSystem(), "Recent turn continuity") {
		t.Errorf("the resumed turn was shown its own record:\n%s", p.lastSystem())
	}
	after := gateRows(t, lr, sess.ID)
	if len(after) != 1 || after[0].TurnIndex != rows[0].TurnIndex || after[0].Summary != "SUMMARY_1" {
		t.Fatalf("resume did not replace the row: %+v", after)
	}
}

// A loop that replaces a cancelled one starts only after it has returned.
func TestEnterTurnLoopWaitsForThePreviousLoop(t *testing.T) {
	id := session.NewSessionID()
	leaveFirst := enterTurnLoop(context.Background(), id)
	entered := make(chan struct{})
	go func() {
		defer enterTurnLoop(context.Background(), id)()
		close(entered)
	}()
	select {
	case <-entered:
		t.Fatal("second loop started while the first was still running")
	case <-time.After(100 * time.Millisecond):
	}
	leaveFirst()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("second loop never started")
	}
}

// A prompt stored while a turn unwinds is not part of that turn's record.
func TestThroughTurnEndStopsAtTheNextPrompt(t *testing.T) {
	lr, sess := gateRunner(t, &gateProvider{})
	gatePrompt(t, lr, sess.ID, "first")
	msgs, _ := lr.Store.GetMessages(sess.ID, "", 50)
	trigger := msgs[0].Info.ID
	time.Sleep(2 * time.Millisecond)
	addMsg(t, lr.Store, sess.ID, session.RoleAssistant, digestTextPart("first answer"))
	gatePrompt(t, lr, sess.ID, "second")
	time.Sleep(2 * time.Millisecond)
	addMsg(t, lr.Store, sess.ID, session.RoleAssistant, digestTextPart("second answer"))
	msgs, _ = lr.Store.GetMessages(sess.ID, "", 50)

	got := throughTurnEnd(msgs, trigger)
	digest := buildTurnDigest(got, 0, "first")
	if len(got) != 2 || strings.Contains(digest, "second") {
		t.Fatalf("the next turn leaked into the record (%d messages):\n%s", len(got), digest)
	}
}

// The summary budget is lowered to a small model's ceiling and never raised to a
// large one — unless reasoning used the whole budget and left no summary.
func TestWriteTurnSummaryBudget(t *testing.T) {
	cases := []struct {
		name    string
		replies []cutShortProvider
		budgets []int
	}{
		{name: "complete reply", replies: []cutShortProvider{{text: `{"summary":"ok"}`}}, budgets: []int{synthSummaryMaxTokens + synthThinkingHeadroom}},
		{
			name:    "cut before the summary",
			replies: []cutShortProvider{{text: "", finishLength: true}, {text: `{"summary":"ok"}`}},
			budgets: []int{synthSummaryMaxTokens + synthThinkingHeadroom, 131072},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lr, sess := scribeRunner(t)
			p := &sequencedProvider{replies: tc.replies}
			reg := provider.NewRegistry()
			reg.Register(p)
			reg.RegisterCustomModelInfo("mock-model", provider.CustomModelInfo{ProviderID: "mock", MaxOutputTokens: 131072})
			lr.Registry = reg
			msgs, idx, text, digest := turnWriteArgs(t, lr.Store, sess.ID, "")
			lr.writeTurnSummary(context.Background(), sess.ID, p, "mock-model", msgs, idx, text, digest, newTurnRememberer(lr, sess.ID))
			rows := gateRows(t, lr, sess.ID)
			if len(rows) != 1 || rows[0].Summary != "ok" {
				t.Fatalf("rows = %+v, want the synthesized summary", rows)
			}
			if len(p.budgets) != len(tc.budgets) {
				t.Fatalf("budgets = %v, want %v", p.budgets, tc.budgets)
			}
			for i, want := range tc.budgets {
				if p.budgets[i] != want {
					t.Errorf("call %d budget = %d, want %d", i+1, p.budgets[i], want)
				}
			}
		})
	}
}

// sequencedProvider answers each call with the next canned reply and records
// the output budget it was asked for.
type sequencedProvider struct {
	replies []cutShortProvider
	budgets []int
}

func (p *sequencedProvider) ID() string { return "mock" }
func (p *sequencedProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock"}}
}

func (p *sequencedProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	reply := p.replies[min(len(p.budgets), len(p.replies)-1)]
	p.budgets = append(p.budgets, req.MaxTokens)
	if !reply.finishLength {
		ch := make(chan provider.StreamEvent, 2)
		ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: reply.text}
		fr := "stop"
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
		close(ch)
		return ch, nil
	}
	return reply.StreamChat(ctx, req)
}

// Braces in a prose answer do not make it JSON.
func TestParseTurnSummaryResultKeepsProseWithBraces(t *testing.T) {
	for _, in := range []string{
		"Added func Foo() { return } to a.go; not verified.",
		"Asked the user to pick: 1) keep {} 2) drop it.",
		`Changed the config to {"retries": 3}.`,
	} {
		if got, _ := parseTurnSummaryResult(in); got != in {
			t.Errorf("parseTurnSummaryResult(%q) summary = %q, want it kept whole", in, got)
		}
	}
	got, _ := parseTurnSummaryResult("Here is the {requested} summary:\n{\"summary\":\"done\"}")
	if got != "done" {
		t.Errorf("summary after a preamble = %q, want %q", got, "done")
	}
}
