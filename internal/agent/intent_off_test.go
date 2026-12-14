package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	bus "github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// planFirstProvider answers the first chat request with a call to update_intent
// stating one described step, answers any routing completion the plan matcher
// spends with a match for the catalogue's "a" MCP server, and ends the turn with
// a final answer. It records each request's task, wire tool names and messages,
// so a test can count the routing completions — and read the tool result the
// model saw next — without a live endpoint.
type planFirstProvider struct {
	mu     sync.Mutex
	calls  int
	tasks  []provider.Task
	names  [][]string
	bodies [][]byte
}

func (p *planFirstProvider) ID() string { return "mock" }

func (p *planFirstProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock", ContextWindow: 128000}}
}

func (p *planFirstProvider) StreamChat(_ context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.tasks = append(p.tasks, req.Task)
	if len(req.Tools) > 0 {
		names := make([]string, 0, len(req.Tools))
		for _, def := range req.Tools {
			names = append(names, def.Name)
		}
		p.names = append(p.names, names)
	}
	body, _ := json.Marshal(req.Messages)
	p.bodies = append(p.bodies, body)
	p.mu.Unlock()

	ch := make(chan provider.StreamEvent, 8)
	go func() {
		defer close(ch)
		fr := "stop"
		switch {
		case req.Task == provider.TaskIntent:
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: `{"matches":[{"step":0,"names":["a"]}]}`}
		case call == 1:
			callID := "intent_call"
			ch <- provider.StreamEvent{Type: provider.EventToolCallStart, ToolCallID: callID, ToolName: "update_intent"}
			ch <- provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCallID: callID, ToolInput: []byte(
				`{"steps":[{"step":"read the sheet","status":"active","description":"open the xlsx and list its sheet names"}]}`)}
			ch <- provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCallID: callID}
			fr = "tool_use"
		default:
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: "done"}
		}
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	}()
	return ch, nil
}

// runPlanFirstTurn drives one build turn that states a plan, with the matcher on
// or off, and hands back everything the provider saw.
func runPlanFirstTurn(t *testing.T, matcherOff bool) (*planFirstProvider, [][]string, [][]byte) {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	// Pre-seed the capability record so resolveImageSupport spends no probe call
	// of its own, which would offset the request counts this test asserts on.
	if err := session.SetModelCapability(database, &session.ModelCapability{ImagesProbed: true, ModelID: "mock-model", SupportsImages: false, ProbedAt: session.Now()}); err != nil {
		t.Fatalf("set capability: %v", err)
	}

	store := session.NewStore(database)
	reg := provider.NewRegistry()
	p := &planFirstProvider{}
	reg.Register(p)

	tools := tool.NewRegistry()
	tools.Register(browserIntentTool{})                            // update_intent, the matcher turn's trigger
	tools.Register(fakeCatalogTool{id: "mcp_a/x", desc: "does x"}) // a catalogue entry the routing can name
	tools.Register(fakeCatalogTool{id: "query_sheet", desc: "probe a spreadsheet"})

	lr := &LoopRunner{
		Store:            store,
		Bus:              bus.New(64),
		Registry:         reg,
		Tools:            tools,
		Dir:              t.TempDir(),
		MaxSteps:         20,
		IntentMatcherOff: matcherOff,
	}

	sess := &session.Session{
		ID: session.NewSessionID(), Directory: t.TempDir(),
		Title: "t", Model: "mock-model", SessionType: "build",
		CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	userMsg := &session.MessageInfo{ID: session.NewMessageID(), SessionID: sess.ID, Role: session.RoleUser, CreatedAt: session.Now()}
	if err := store.CreateMessage(userMsg); err != nil {
		t.Fatalf("create user msg: %v", err)
	}
	textData, _ := json.Marshal(session.TextPartData{Text: "pull the line items out of the sheet"})
	if err := store.CreatePart(&session.Part{ID: session.NewPartID(), MessageID: userMsg.ID, SessionID: sess.ID, Type: session.PartText, Data: textData, CreatedAt: session.Now(), UpdatedAt: session.Now()}); err != nil {
		t.Fatalf("create user part: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- lr.RunLoop(context.Background(), sess.ID, "build", 0, 0) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunLoop returned error: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("RunLoop did not complete in time")
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	names := make([][]string, len(p.names))
	copy(names, p.names)
	bodies := make([][]byte, len(p.bodies))
	copy(bodies, p.bodies)
	return p, names, bodies
}

// TestRunLoop_IntentMatcherOffSpendsNoRoutingCompletion pins the benchmark's
// posture (OGCODE_INTENT_MATCHER=off, wired as LoopRunner.IntentMatcherOff):
// update_intent still states, stores and shows the plan, but no TaskIntent
// routing completion is spent on it, no suggestion note rides the tool result,
// and — with no matcher to hand them back — the wire stops withholding the lazy
// tools. The on case is the control: same script, one routing completion, the
// hint, and the lazy tool held back until something matches it.
func TestRunLoop_IntentMatcherOffSpendsNoRoutingCompletion(t *testing.T) {
	for _, tc := range []struct {
		name        string
		off         bool
		calls       int
		routing     int
		wantHint    bool
		lazyOnFirst bool
	}{
		{name: "matcher on routes the stated plan", off: false, calls: 3, routing: 1, wantHint: true, lazyOnFirst: false},
		{name: "matcher off spends no routing completion", off: true, calls: 2, routing: 0, wantHint: false, lazyOnFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, names, bodies := runPlanFirstTurn(t, tc.off)

			if p.calls != tc.calls {
				t.Fatalf("provider saw %d requests, want %d (tasks %v)", p.calls, tc.calls, p.tasks)
			}
			routing := 0
			for _, task := range p.tasks {
				if task == provider.TaskIntent {
					routing++
				}
			}
			if routing != tc.routing {
				t.Errorf("routing completions = %d, want %d (tasks %v)", routing, tc.routing, p.tasks)
			}

			// The last request is the one after the plan was stored: it carries
			// the update_intent tool result the model reads.
			if len(bodies) == 0 || len(names) == 0 {
				t.Fatal("no tool-bearing request was recorded")
			}
			last := string(bodies[len(bodies)-1])
			if got := strings.Contains(last, "a (MCP server)"); got != tc.wantHint {
				t.Errorf("hint in the turn's later request = %v, want %v: %q", got, tc.wantHint, last)
			}

			first := names[0]
			has := func(id string) bool {
				for _, n := range first {
					if n == id {
						return true
					}
				}
				return false
			}
			if !has("update_intent") {
				t.Errorf("update_intent is missing from the first wire; wire = %v", first)
			}
			if got := has("query_sheet"); got != tc.lazyOnFirst {
				t.Errorf("lazy tool query_sheet on the first wire = %v, want %v; wire = %v", got, tc.lazyOnFirst, first)
			}
		})
	}
}
