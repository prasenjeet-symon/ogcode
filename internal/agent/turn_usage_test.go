package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// usedSkillTool stands in for the skill tool's SUCCESS path: the loop records a
// skill from the result metadata's loaded flag and name, never the output text.
type usedSkillTool struct{}

func (usedSkillTool) ID() string          { return "skill" }
func (usedSkillTool) Description() string { return "noop skill (test)" }
func (usedSkillTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`)
}
func (usedSkillTool) Execute(_ context.Context, _ json.RawMessage, _ tool.Context) (tool.Result, error) {
	return tool.Result{
		Title:    "Skill: demo-knowledge",
		Output:   "skill content",
		Metadata: map[string]any{"name": "demo-knowledge", "loaded": true},
	}, nil
}

// resourceUsageProvider scripts one turn that uses a skill in its first step
// and an MCP tool in its second, then answers. The tools need not ride the
// wire: the loop executes a call the model emits as long as the agent's
// allowlist covers it.
type resourceUsageProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *resourceUsageProvider) ID() string { return "mock" }

func (p *resourceUsageProvider) Models() []provider.ModelInfo {
	return []provider.ModelInfo{{ID: "mock-model", ProviderID: "mock", ContextWindow: 128000}}
}

func (p *resourceUsageProvider) StreamChat(_ context.Context, _ provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()

	ch := make(chan provider.StreamEvent, 8)
	go func() {
		defer close(ch)
		fr := "stop"
		switch call {
		case 1:
			callID := "skill_call"
			ch <- provider.StreamEvent{Type: provider.EventToolCallStart, ToolCallID: callID, ToolName: "skill"}
			ch <- provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCallID: callID, ToolInput: []byte(`{"name":"demo-knowledge"}`)}
			ch <- provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCallID: callID}
			fr = "tool_use"
		case 2:
			callID := "mcp_call"
			ch <- provider.StreamEvent{Type: provider.EventToolCallStart, ToolCallID: callID, ToolName: "mcp_demo_lookup"}
			ch <- provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCallID: callID, ToolInput: []byte(`{}`)}
			ch <- provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCallID: callID}
			fr = "tool_use"
		default:
			ch <- provider.StreamEvent{Type: provider.EventTextDelta, Text: "done"}
		}
		ch <- provider.StreamEvent{Type: provider.EventFinish, FinishReason: &fr}
	}()
	return ch, nil
}

// A turn's footer reports what the turn used, and that is cumulative: the last
// answer must name the skill loaded in step 1 and the MCP server called in
// step 2, even though it is a different message from either of them.
func TestRunLoop_TurnUsageAccumulatesAcrossSteps(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	// Pre-seed the capability record so no probe call offsets the script.
	if err := session.SetModelCapability(database, &session.ModelCapability{ImagesProbed: true, ModelID: "mock-model", SupportsImages: false, ProbedAt: session.Now()}); err != nil {
		t.Fatalf("set capability: %v", err)
	}

	store := session.NewStore(database)
	reg := provider.NewRegistry()
	reg.Register(&resourceUsageProvider{})

	tools := tool.NewRegistry()
	tools.Register(usedSkillTool{})
	tools.Register(fakeCatalogTool{id: "mcp_demo_lookup", desc: "demo lookup (test)", server: "demo", fn: "lookup"})
	tools.Register(browserIntentTool{})

	lr := &LoopRunner{
		Store:    store,
		Bus:      bus.New(64),
		Registry: reg,
		Tools:    tools,
		Dir:      t.TempDir(),
		MaxSteps: 10,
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
	textData, _ := json.Marshal(session.TextPartData{Text: "load the skill and look it up"})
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
	case <-time.After(20 * time.Second):
		t.Fatal("RunLoop did not complete in time")
	}

	msgs, err := store.GetMessages(sess.ID, "", 100)
	if err != nil {
		t.Fatalf("get messages: %v", err)
	}
	var assistants []*session.MessageInfo
	for _, m := range msgs {
		if m.Info.Role == session.RoleAssistant {
			info := m.Info
			assistants = append(assistants, &info)
		}
	}
	if len(assistants) != 3 {
		t.Fatalf("expected 3 assistant steps, got %d", len(assistants))
	}

	// The step that emitted the skill call wrote before the call ran, so it has
	// nothing yet; the turn's last answer must carry both resources.
	if len(assistants[0].Skills) != 0 || len(assistants[0].MCPServers) != 0 {
		t.Errorf("first step stamped usage before any tool ran: skills=%v mcp=%v",
			assistants[0].Skills, assistants[0].MCPServers)
	}
	last := assistants[len(assistants)-1]
	if len(last.Skills) != 1 || last.Skills[0] != "demo-knowledge" {
		t.Errorf("Skills = %v, want [demo-knowledge]", last.Skills)
	}
	if len(last.MCPServers) != 1 || last.MCPServers[0] != "demo" {
		t.Errorf("MCPServers = %v, want [demo]", last.MCPServers)
	}
}
