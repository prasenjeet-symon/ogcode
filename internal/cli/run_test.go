package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// priced returns what a catalogued model costs on the Claude API, so these
// tests follow the catalogue's prices instead of pinning numbers that change
// with it.
func priced(t *testing.T, id string) *provider.ModelPrice {
	t.Helper()
	price, ok := provider.NewRegistry().PriceOn("anthropic", id)
	if !ok || price.Input == 0 || price.Output == 0 {
		t.Fatalf("%s: want a priced catalogue entry", id)
	}
	return &price
}

func TestEstimateCost(t *testing.T) {
	price := priced(t, "claude-opus-4-7")
	tokens := runTokens{Input: 1_000_000, Output: 1_000_000, Total: 2_000_000}
	got := estimateCost(tokens, price)
	if got == nil {
		t.Fatal("want a price for a catalogued model, got nil")
	}
	if want := price.Input + price.Output; math.Abs(*got-want) > 1e-9 {
		t.Errorf("cost = %v, want %v", *got, want)
	}
}

// Cache traffic is priced at the published cache prices, or at the standard
// multiples of the input price when a model publishes none.
func TestEstimateCostPricesCacheTraffic(t *testing.T) {
	tokens := runTokens{CacheWrite: 1_000_000, CacheRead: 1_000_000, Total: 2_000_000}
	for name, price := range map[string]*provider.ModelPrice{
		"published": priced(t, "claude-opus-4-7"),
		"derived":   {Input: 2, Output: 8},
	} {
		read, write := price.CacheRead, price.CacheWrite
		if read == 0 {
			read = price.Input * cacheReadMultiplier
		}
		if write == 0 {
			write = price.Input * cacheWriteMultiplier
		}
		got := estimateCost(tokens, price)
		if got == nil {
			t.Fatalf("%s: want a price, got nil", name)
		}
		if want := read + write; math.Abs(*got-want) > 1e-9 {
			t.Errorf("%s: cost = %v, want %v", name, *got, want)
		}
	}
}

func TestEstimateCostReasoningIsNotBilledTwice(t *testing.T) {
	// Providers count reasoning inside the output total, so carrying it in the
	// breakdown must not move the price.
	price := priced(t, "claude-opus-4-7")
	base := runTokens{Output: 1_000_000, Total: 1_000_000}
	withReasoning := runTokens{Output: 1_000_000, Reasoning: 400_000, Total: 1_000_000}
	a, b := estimateCost(base, price), estimateCost(withReasoning, price)
	if a == nil || b == nil {
		t.Fatal("want prices, got nil")
	}
	if *a != *b {
		t.Errorf("reasoning tokens changed the price: %v vs %v", *a, *b)
	}
}

func TestEstimateCostUnknownIsNilNotZero(t *testing.T) {
	if got := estimateCost(runTokens{Input: 1_000_000, Output: 1_000_000}, nil); got != nil {
		t.Errorf("want nil for an unpriced run, got %v", *got)
	}
}

// A run that spent no tokens reports null cost, not $0 — even at a priced
// model — so a consumer can tell "nothing spent" from "free".
func TestEstimateCostZeroTokensIsNil(t *testing.T) {
	if got := estimateCost(runTokens{}, priced(t, "claude-opus-4-7")); got != nil {
		t.Errorf("want nil for a zero-token run, got %v", *got)
	}
}

// fixedProvider serves a fixed model list under a given provider id.
type fixedProvider struct {
	id     string
	models []provider.ModelInfo
}

func (p fixedProvider) ID() string                   { return p.id }
func (p fixedProvider) Models() []provider.ModelInfo { return p.models }
func (p fixedProvider) StreamChat(context.Context, provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	return nil, nil
}

// The run is priced where its model runs: a host's spelling of a catalogued
// model finds the catalogue's price, a local model costs nothing to quote, and
// a model with no --model or no price anywhere has no cost rather than $0.
func TestRunPriceFollowsTheServingProvider(t *testing.T) {
	want := priced(t, "claude-opus-4-7")
	reg := provider.NewRegistry()
	reg.Register(fixedProvider{id: "anthropic", models: []provider.ModelInfo{{ID: "claude-opus-4-7", InputPricePerM: want.Input, OutputPricePerM: want.Output}}})
	reg.Register(fixedProvider{id: "ollama", models: []provider.ModelInfo{{ID: "gpt-oss:20b"}}})

	if got := runPrice(reg, "claude-opus-4-7"); got == nil || *got != *want {
		t.Errorf("catalogued model = %+v, want %+v", got, want)
	}
	reg.RegisterCustomModel("anthropic/claude-opus-4.7", "anthropic")
	if got := runPrice(reg, "anthropic/claude-opus-4.7"); got == nil || *got != *want {
		t.Errorf("host alias = %+v, want %+v", got, want)
	}
	for _, id := range []string{"", "gpt-oss:20b", "some-openrouter/model-we-do-not-price"} {
		if got := runPrice(reg, id); got != nil {
			t.Errorf("%q: want no price, got %+v", id, *got)
		}
	}
}

func TestCollectUsageSumsAssistantTurnsOnly(t *testing.T) {
	database, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	store := session.NewStore(database)

	sess := &session.Session{
		ID:        session.NewSessionID(),
		CreatedAt: session.Now(),
		UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}

	add := func(role session.MessageRole, tokens *session.TokenCounts, finish string) {
		msg := &session.MessageInfo{
			ID:        session.NewMessageID(),
			SessionID: sess.ID,
			Role:      role,
			Tokens:    tokens,
			CreatedAt: session.Now(),
		}
		if finish != "" {
			msg.Finish = &finish
		}
		if err := store.CreateMessage(msg); err != nil {
			t.Fatalf("create message: %v", err)
		}
		if err := store.UpdateMessage(msg); err != nil {
			t.Fatalf("update message: %v", err)
		}
	}

	// A user turn carries no usage and must not count as a turn.
	add(session.RoleUser, nil, "")
	add(session.RoleAssistant, &session.TokenCounts{Input: 10, Output: 5, CacheRead: 100, Total: 115}, "tool_calls")
	// A turn whose usage the provider never reported must not crash the sum.
	add(session.RoleAssistant, nil, "")
	add(session.RoleAssistant, &session.TokenCounts{Input: 20, Output: 7, CacheWrite: 50, Total: 77}, "stop")

	tokens, turns, finish := collectUsage(store, sess.ID, loadRunMessages(store, sess.ID))
	if turns != 3 {
		t.Errorf("turns = %d, want 3", turns)
	}
	if finish != "stop" {
		t.Errorf("finish = %q, want the last turn's reason %q", finish, "stop")
	}
	// Total is every token consumed — cache reads and writes included — the same
	// figure providers report as total_tokens (see TokenCounts.Consumed).
	// Effective is Total without the 100 cache reads (see TokenCounts.Effective).
	want := runTokens{Input: 30, Output: 12, CacheRead: 100, CacheWrite: 50, Effective: 92, Total: 192}
	if tokens != want {
		t.Errorf("tokens = %+v, want %+v", tokens, want)
	}
}

// Utility calls (title, risk check, compaction) record their tokens on the
// session row, not on a message, so collectUsage must fold them in or a run
// that compacted repeatedly under-reports what it spent.
func TestCollectUsageIncludesUtilityTokens(t *testing.T) {
	database, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	store := session.NewStore(database)

	sess := &session.Session{
		ID:        session.NewSessionID(),
		CreatedAt: session.Now(),
		UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}

	msg := &session.MessageInfo{
		ID:        session.NewMessageID(),
		SessionID: sess.ID,
		Role:      session.RoleAssistant,
		Tokens:    &session.TokenCounts{Input: 10, Output: 5, Total: 15},
		CreatedAt: session.Now(),
	}
	if err := store.CreateMessage(msg); err != nil {
		t.Fatalf("create message: %v", err)
	}
	if err := store.UpdateMessage(msg); err != nil {
		t.Fatalf("update message: %v", err)
	}

	if err := store.AddUtilityUsage(sess.ID, session.TokenCounts{Input: 100, Output: 20, CacheRead: 5}); err != nil {
		t.Fatalf("add utility: %v", err)
	}

	tokens, _, _ := collectUsage(store, sess.ID, loadRunMessages(store, sess.ID))
	// Components are the sum of the message and the utility call; Utility reports
	// just the utility subtotal, counted the same way as every other total (cache
	// read included). Effective takes in the utility call too, minus its cache read.
	want := runTokens{Input: 110, Output: 25, CacheRead: 5, Utility: 125, Effective: 135, Total: 140}
	if tokens != want {
		t.Errorf("tokens = %+v, want %+v", tokens, want)
	}
}

// newRunTestStore opens a throwaway project DB and the session it holds, the
// fixture the stored-transcript helpers below read from.
func newRunTestStore(t *testing.T) (*session.Store, *session.Session) {
	t.Helper()
	database, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	store := session.NewStore(database)
	sess := &session.Session{
		ID:        session.NewSessionID(),
		CreatedAt: session.Now(),
		UpdatedAt: session.Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	return store, sess
}

// addRunMessage stores one message of role with the given part types; text and
// reasoning parts carry text, tool parts carry an empty call.
func addRunMessage(t *testing.T, store *session.Store, sess *session.Session, role session.MessageRole, finish, errMsg string, texts ...string) *session.MessageInfo {
	t.Helper()
	msg := &session.MessageInfo{
		ID:        session.NewMessageID(),
		SessionID: sess.ID,
		Role:      role,
		CreatedAt: session.Now(),
	}
	if finish != "" {
		msg.Finish = &finish
	}
	if errMsg != "" {
		msg.Error = &errMsg
	}
	if err := store.CreateMessage(msg); err != nil {
		t.Fatalf("create message: %v", err)
	}
	if finish != "" || errMsg != "" {
		if err := store.UpdateMessage(msg); err != nil {
			t.Fatalf("update message: %v", err)
		}
	}
	for _, text := range texts {
		if text == "\x00tool" {
			data, _ := json.Marshal(session.ToolPartData{Tool: "bash"})
			part := &session.Part{
				ID: session.NewPartID(), MessageID: msg.ID, SessionID: sess.ID,
				Type: session.PartTool, Data: data, CreatedAt: session.Now(), UpdatedAt: session.Now(),
			}
			if err := store.CreatePart(part); err != nil {
				t.Fatalf("create tool part: %v", err)
			}
			continue
		}
		data, _ := json.Marshal(session.TextPartData{Text: text})
		part := &session.Part{
			ID: session.NewPartID(), MessageID: msg.ID, SessionID: sess.ID,
			Type: session.PartText, Data: data, CreatedAt: session.Now(), UpdatedAt: session.Now(),
		}
		if err := store.CreatePart(part); err != nil {
			t.Fatalf("create text part: %v", err)
		}
	}
	return msg
}

// The JSON result is the stored final answer — the last assistant text after
// the user message with no tool parts — never the mid-loop narration the
// streamed builder accumulates. When the store holds no such text, the
// streamed text stands in.
func TestFinalResultTextPrefersStoredFinalAnswer(t *testing.T) {
	store, sess := newRunTestStore(t)
	addRunMessage(t, store, sess, session.RoleUser, "", "", "do the thing")
	addRunMessage(t, store, sess, session.RoleAssistant, "tool_calls", "", "Let me look first.", "\x00tool")
	addRunMessage(t, store, sess, session.RoleAssistant, "stop", "", "The final answer.")

	if got := finalResultTextFrom(loadRunMessages(store, sess.ID), "streamed narration"); got != "The final answer." {
		t.Errorf("finalResultTextFrom = %q, want the stored final answer", got)
	}
}

func TestFinalResultTextFallsBackToStreamed(t *testing.T) {
	store, sess := newRunTestStore(t)
	addRunMessage(t, store, sess, session.RoleUser, "", "", "do the thing")
	addRunMessage(t, store, sess, session.RoleAssistant, "tool_calls", "", "Let me look first.", "\x00tool")

	if got := finalResultTextFrom(loadRunMessages(store, sess.ID), "streamed narration"); got != "streamed narration" {
		t.Errorf("finalResultTextFrom = %q, want the streamed fallback", got)
	}
}

// runFinishError is what makes a failed run exit non-zero after its result has
// printed: an error finish is a failure, a clean finish is not, and a session
// with no assistant turn at all has nothing to report. The error wraps
// errRunReported so the wrapper stays silent — printResult already printed
// the one error line (audit #2 #8).
func TestRunFinishError(t *testing.T) {
	t.Run("error finish names the recorded failure", func(t *testing.T) {
		store, sess := newRunTestStore(t)
		addRunMessage(t, store, sess, session.RoleUser, "", "", "do the thing")
		addRunMessage(t, store, sess, session.RoleAssistant, "error", "provider exploded", "")

		err := runFinishError("error", runErrorFrom(loadRunMessages(store, sess.ID)))
		if err == nil {
			t.Fatal("want an error for an error finish, got nil")
		}
		if !strings.Contains(err.Error(), "provider exploded") {
			t.Errorf("error = %q, want it to name the recorded failure", err.Error())
		}
		if !errors.Is(err, errRunReported) {
			t.Errorf("error = %q, want it to wrap errRunReported (already printed)", err.Error())
		}
	})

	t.Run("error finish without a recorded failure still errors", func(t *testing.T) {
		store, sess := newRunTestStore(t)
		addRunMessage(t, store, sess, session.RoleAssistant, "error", "", "")

		if err := runFinishError("error", runErrorFrom(loadRunMessages(store, sess.ID))); err == nil {
			t.Fatal("want an error for an error finish, got nil")
		}
	})

	t.Run("clean and empty finishes are nil", func(t *testing.T) {
		store, sess := newRunTestStore(t)
		addRunMessage(t, store, sess, session.RoleAssistant, "stop", "", "done")
		if err := runFinishError("stop", runErrorFrom(loadRunMessages(store, sess.ID))); err != nil {
			t.Errorf("clean finish: want nil, got %v", err)
		}

		emptyStore, emptySess := newRunTestStore(t)
		if err := runFinishError("", runErrorFrom(loadRunMessages(emptyStore, emptySess.ID))); err != nil {
			t.Errorf("no assistant turn: want nil, got %v", err)
		}
	})
}

// --- End-to-end runPrompt coverage (audit #2 #14d) ---
//
// runProbeUpstream is a fake OpenAI-compatible endpoint, the cli-package twin
// of the server tests' stub: GET /models lists one model, POST scripts
// narration + a bash tool call + a final answer. Captured request bodies let
// a test assert on the SYSTEM PROMPT the run actually sent — the pin that
// catches the --yes prompt regression (#1) at the wire, where the static
// unit test cannot see it.
type runProbeUpstream struct {
	mu     sync.Mutex
	bodies [][]byte
	srv    *httptest.Server
}

func newRunProbeUpstream(t *testing.T) *runProbeUpstream {
	t.Helper()
	u := &runProbeUpstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"probe-1","object":"model","owned_by":"probe"}]}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.bodies = append(u.bodies, body)
		call := len(u.bodies)
		u.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if call == 1 {
			// Narration + a grep tool call, so the run takes two steps and the
			// final answer is a separate message (the JSON result must carry
			// the answer only, never the narration weld).
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Narration. \"},\"finish_reason\":null}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"grep\",\"arguments\":\"{\\\"pattern\\\":\\\"x\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"FINAL-ANSWER\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *runProbeUpstream) requestBodies() [][]byte {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([][]byte{}, u.bodies...)
}

// captureStdout swaps os.Stdout for a pipe while fn runs and returns what was
// written. printResult writes to os.Stdout directly, so this is the only way
// to assert on the JSON document in-process.
func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	orig := os.Stdout
	os.Stdout = w
	fnErr := fn()
	_ = w.Close()
	os.Stdout = orig
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatalf("read captured stdout: %v", err)
	}
	return buf.String(), fnErr
}

// setRunFlagsForTest pins the package-level run flags for one e2e call and
// restores them after. The agent is build; every other knob is a parameter
// so a case states exactly the posture it exercises.
func setRunFlagsForTest(t *testing.T, yes bool, model string, timeout time.Duration) {
	t.Helper()
	old := struct {
		a, o, m, e string
		mt         int
		y, ep      bool
		to         time.Duration
	}{runAgentName, runOutputFormat, runModel, runEffort, runMaxTurns, runYes, runEphemeral, runTimeout}
	t.Cleanup(func() {
		runAgentName, runOutputFormat, runModel, runEffort = old.a, old.o, old.m, old.e
		runMaxTurns, runYes, runEphemeral, runTimeout = old.mt, old.y, old.ep, old.to
	})
	runAgentName, runOutputFormat, runEffort = "build", "json", ""
	runMaxTurns, runYes, runEphemeral = 0, yes, false
	runModel, runTimeout = model, timeout
}

// TestRunPrompt_EndToEnd_YesStripsPromptAndReportsDuration drives the real
// runPrompt against the fake endpoint with --yes: the system prompt on the
// wire must be the stripped headless one (#1), and the JSON result must
// carry duration_ms and the final answer only.
func TestRunPrompt_EndToEnd_YesStripsPromptAndReportsDuration(t *testing.T) {
	up := newRunProbeUpstream(t)
	t.Setenv("OPENAI_API_KEY", "sk-test")
	t.Setenv("OPENAI_BASE_URL", up.srv.URL+"/v1")
	t.Setenv("OPENAI_MODEL", "probe-1")
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENROUTER_API_KEY", "XAI_API_KEY", "OLLAMA_BASE_URL", "OPENCODE_API_KEY", "OPENCODE_GO_API_KEY", "OPENCODE_ZEN_API_KEY"} {
		t.Setenv(k, "")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	setRunFlagsForTest(t, true, "probe-1", 0)

	out, err := captureStdout(t, func() error { return runPrompt(nil, []string{"say hi"}) })
	if err != nil {
		t.Fatalf("runPrompt: %v (stdout %q)", err, out)
	}
	var doc struct {
		Result     string `json:"result"`
		Finish     string `json:"finish"`
		DurationMs int64  `json:"duration_ms"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	if doc.Result != "FINAL-ANSWER" {
		t.Errorf("result = %q, want FINAL-ANSWER", doc.Result)
	}
	if doc.Finish != "stop" {
		t.Errorf("finish = %q, want stop", doc.Finish)
	}
	if doc.DurationMs <= 0 {
		t.Errorf("duration_ms = %d, want > 0", doc.DurationMs)
	}
	bodies := up.requestBodies()
	if len(bodies) == 0 {
		t.Fatal("endpoint saw no chat requests")
	}
	wire := string(bodies[0])
	for _, gone := range []string{"Public file hosting", "/public", "Live service preview", "Preview page", "preview.localhost"} {
		if strings.Contains(wire, gone) {
			t.Errorf("--yes system prompt on the wire still carries %q", gone)
		}
	}
	// A headless run arms neither turn-end writer (per-turn memory file,
	// continuity summary), so nothing is synthesized after the last work step —
	// the property the benchmark relies on to keep memory/summary cost out of
	// its measured window. Pin it on the wire: a scribe request can only arrive
	// after that step, before the result document the harness stamps work-end on.
	for i, body := range bodies {
		if strings.Contains(string(body), "You are a memory scribe") {
			t.Errorf("request %d is a turn-end synthesis; a headless run must not write turn memory or a summary", i+1)
		}
	}
	if _, statErr := os.Stat(filepath.Join(dir, ".ogcode", "memory")); statErr == nil {
		t.Error(".ogcode/memory exists after a headless run; no turn-end memory file may be written")
	} else if !os.IsNotExist(statErr) {
		t.Fatalf("stat .ogcode/memory: %v", statErr)
	}
	_ = filepath.Join // keep path/filepath honest if the fixture moves
}

// TestRunPrompt_EndToEnd_SkillsSwitch drives a headless run with
// OGCODE_SKILLS_ENABLED on and off. Off is the posture the benchmark harness
// measures in (benchlib/runner.py): the wire must carry no skill tool, no
// instruction telling the agent to load one, and no skill candidates — while
// skill_mcp_tool_matcher stays, because its MCP and built-in-tool half still
// applies. On is the unchanged interactive-equivalent posture.
func TestRunPrompt_EndToEnd_SkillsSwitch(t *testing.T) {
	up := newRunProbeUpstream(t)
	t.Setenv("OPENAI_API_KEY", "sk-test")
	t.Setenv("OPENAI_BASE_URL", up.srv.URL+"/v1")
	t.Setenv("OPENAI_MODEL", "probe-1")
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENROUTER_API_KEY", "XAI_API_KEY", "OLLAMA_BASE_URL", "OPENCODE_API_KEY", "OPENCODE_GO_API_KEY", "OPENCODE_ZEN_API_KEY"} {
		t.Setenv(k, "")
	}
	t.Chdir(t.TempDir())
	setRunFlagsForTest(t, true, "probe-1", 0)

	type wireTool struct {
		Type     string `json:"type"`
		Function struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"function"`
	}
	run := func(t *testing.T, env string) ([]string, string) {
		t.Helper()
		t.Setenv("OGCODE_SKILLS_ENABLED", env)
		before := len(up.requestBodies())
		out, err := captureStdout(t, func() error { return runPrompt(nil, []string{"say hi"}) })
		if err != nil {
			t.Fatalf("runPrompt: %v (stdout %q)", err, out)
		}
		bodies := up.requestBodies()
		if len(bodies) <= before {
			t.Fatal("endpoint saw no chat request")
		}
		var req struct {
			Tools []wireTool `json:"tools"`
		}
		if err := json.Unmarshal(bodies[before], &req); err != nil {
			t.Fatalf("request is not JSON: %v", err)
		}
		names := make([]string, 0, len(req.Tools))
		for _, tl := range req.Tools {
			names = append(names, tl.Function.Name)
		}
		return names, string(bodies[before])
	}

	t.Run("default keeps the skill tool", func(t *testing.T) {
		names, wire := run(t, "")
		if !slices.Contains(names, "skill") {
			t.Errorf("tools = %v, want the skill tool by default", names)
		}
		if !strings.Contains(wire, "load it with the skill tool") {
			t.Error("default prompt lost the rule that a matched skill is loaded with the skill tool")
		}
	})

	t.Run("off removes the skill machinery", func(t *testing.T) {
		names, wire := run(t, "off")
		if slices.Contains(names, "skill") {
			t.Errorf("tools = %v, want no skill tool with OGCODE_SKILLS_ENABLED=off", names)
		}
		if !slices.Contains(names, "skill_mcp_tool_matcher") {
			t.Errorf("tools = %v, want the matcher kept (it also matches MCP servers and built-in tools)", names)
		}
		for _, gone := range []string{"load it with the skill tool", "Never call \"skill\" with no name", "A matched skill"} {
			if strings.Contains(wire, gone) {
				t.Errorf("prompt still carries %q with no skill tool on the wire", gone)
			}
		}
	})
}

// TestRunPrompt_EndToEnd_IntentMatcherSwitch drives a headless run with
// OGCODE_INTENT_MATCHER on and off. Off is the posture the benchmark harness
// measures in (benchlib/runner.py): update_intent stays on the wire, the prompt
// stops promising a matcher suggestion, and — with no matcher to hand them back
// — the lazy tools ride the first request instead of being withheld. On is the
// unchanged posture, where they wait for a matched plan step.
func TestRunPrompt_EndToEnd_IntentMatcherSwitch(t *testing.T) {
	up := newRunProbeUpstream(t)
	t.Setenv("OPENAI_API_KEY", "sk-test")
	t.Setenv("OPENAI_BASE_URL", up.srv.URL+"/v1")
	t.Setenv("OPENAI_MODEL", "probe-1")
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENROUTER_API_KEY", "XAI_API_KEY", "OLLAMA_BASE_URL", "OPENCODE_API_KEY", "OPENCODE_GO_API_KEY", "OPENCODE_ZEN_API_KEY"} {
		t.Setenv(k, "")
	}
	t.Chdir(t.TempDir())
	setRunFlagsForTest(t, true, "probe-1", 0)

	// One first request per call: the probe answers with a tool call, so each
	// run's step one is captured at the index this helper starts from.
	run := func(t *testing.T, matcher string) ([]string, string) {
		t.Helper()
		t.Setenv("OGCODE_INTENT_MATCHER", matcher)
		before := len(up.requestBodies())
		out, err := captureStdout(t, func() error { return runPrompt(nil, []string{"say hi"}) })
		if err != nil {
			t.Fatalf("runPrompt: %v (stdout %q)", err, out)
		}
		bodies := up.requestBodies()
		if len(bodies) <= before {
			t.Fatal("endpoint saw no chat request")
		}
		var req struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(bodies[before], &req); err != nil {
			t.Fatalf("request is not JSON: %v", err)
		}
		names := make([]string, 0, len(req.Tools))
		for _, tl := range req.Tools {
			names = append(names, tl.Function.Name)
		}
		return names, string(bodies[before])
	}

	t.Run("default withholds the lazy tools and promises the matcher", func(t *testing.T) {
		names, wire := run(t, "")
		for _, id := range []string{"update_intent", "skill_mcp_tool_matcher"} {
			if !slices.Contains(names, id) {
				t.Errorf("tools = %v, want %q on the wire by default", names, id)
			}
		}
		if slices.Contains(names, "query_sheet") {
			t.Errorf("tools = %v, want the lazy tools withheld until a plan step names them", names)
		}
		if !strings.Contains(wire, "runs the matcher") {
			t.Error("default prompt lost the sentence describing the plan matcher")
		}
	})

	t.Run("off keeps update_intent and drops the matcher", func(t *testing.T) {
		names, wire := run(t, "off")
		for _, id := range []string{"update_intent", "skill_mcp_tool_matcher"} {
			if !slices.Contains(names, id) {
				t.Errorf("tools = %v, want %q kept with OGCODE_INTENT_MATCHER=off", names, id)
			}
		}
		if !slices.Contains(names, "query_sheet") {
			t.Errorf("tools = %v, want the lazy tools on the first wire when no matcher can offer them later", names)
		}
		for _, gone := range []string{"runs the matcher", "the plan matcher reads it"} {
			if strings.Contains(wire, gone) {
				t.Errorf("prompt still carries %q with the matcher off", gone)
			}
		}
		if !strings.Contains(wire, "skill_mcp_tool_matcher is how you ask") {
			t.Error("matcher-off prompt lost skill_mcp_tool_matcher as the way to ask")
		}
	})
}

// TestRunPrompt_EndToEnd_TimeoutAborts drives runPrompt with a --timeout
// against a slow endpoint: the run must end as aborted (never tool_calls)
// and exit non-zero, in bounded time rather than the endpoint's.
func TestRunPrompt_EndToEnd_TimeoutAborts(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"probe-1","object":"model"}]}`)
			return
		}
		select {
		case <-time.After(30 * time.Second):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"late\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	_ = srv
	t.Setenv("OPENAI_API_KEY", "sk-test")
	t.Setenv("OPENAI_BASE_URL", srv.URL+"/v1")
	t.Setenv("OPENAI_MODEL", "probe-1")
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENROUTER_API_KEY", "XAI_API_KEY", "OLLAMA_BASE_URL"} {
		t.Setenv(k, "")
	}
	t.Chdir(t.TempDir())
	setRunFlagsForTest(t, true, "probe-1", 1500*time.Millisecond)

	start := time.Now()
	out, err := captureStdout(t, func() error { return runPrompt(nil, []string{"say hi"}) })
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("timeout run: want non-zero exit, got nil (stdout %q)", out)
	}
	if elapsed > 20*time.Second {
		t.Errorf("timeout run took %s, want bounded well under the endpoint's 30s", elapsed)
	}
	var doc struct {
		Finish     string `json:"finish"`
		DurationMs int64  `json:"duration_ms"`
	}
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", jerr, out)
	}
	if doc.Finish != "aborted" {
		t.Errorf("finish = %q, want aborted (a timeout must not read as tool_calls)", doc.Finish)
	}
}

// validateRunModel (audit #2 #4): with a known catalogue an unlisted model
// errors naming close matches; without one it warns and proceeds, so a
// valid-but-uncatalogued custom-endpoint model never false-rejects.
func TestValidateRunModel(t *testing.T) {
	reg := provider.NewRegistry()
	reg.Register(fixedProvider{id: "anthropic", models: []provider.ModelInfo{{ID: "claude-sonnet-4-5"}, {ID: "claude-opus-4-7"}}})

	if err := validateRunModel(reg, "claude-sonnet-4-5", true); err != nil {
		t.Errorf("listed model: want nil, got %v", err)
	}
	if err := validateRunModel(reg, "claude-sonet-4-5", true); err == nil || !strings.Contains(err.Error(), "claude-sonnet-4-5") {
		t.Errorf("unlisted model with known catalogue: want error naming close match, got %v", err)
	}
	if err := validateRunModel(reg, "totally-unknown-xyz", false); err != nil {
		t.Errorf("unlisted model without known catalogue: want nil (warn-only), got %v", err)
	}
}

// catalogRefreshTarget (audit #2 #6): only an unseeded provider with a live
// catalogue is a target — seeded providers and compiled-in-only providers
// (no CatalogRefresher) are never fetched.
func TestCatalogRefreshTarget(t *testing.T) {
	reg := provider.NewRegistry()
	plain := fixedProvider{id: "anthropic", models: []provider.ModelInfo{{ID: "claude-sonnet-4-5"}}}
	reg.Register(plain)
	if got := catalogRefreshTarget(reg, "", map[string]bool{}); got != nil {
		t.Errorf("non-refresher default: want nil, got %v", got.ID())
	}
	// With only the refresher registered it is the default usable provider:
	// unseeded it is the target, seeded it is not. (A separate registry —
	// DefaultUsable would pick anthropic above.)
	reg2 := provider.NewRegistry()
	live := refreshingProvider{id: "openai", models: []provider.ModelInfo{{ID: "gpt-x"}}}
	reg2.Register(live.provider())
	if got := catalogRefreshTarget(reg2, "", map[string]bool{}); got == nil {
		t.Error("unseeded refresher default: want the provider, got nil")
	}
	if got := catalogRefreshTarget(reg2, "", map[string]bool{"openai": true}); got != nil {
		t.Errorf("seeded refresher: want nil, got %v", got.ID())
	}
}

type refreshingProvider struct {
	id     string
	models []provider.ModelInfo
}

func (r refreshingProvider) provider() provider.Provider  { return r }
func (r refreshingProvider) ID() string                   { return r.id }
func (r refreshingProvider) Models() []provider.ModelInfo { return r.models }
func (r refreshingProvider) StreamChat(context.Context, provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	return nil, nil
}
func (r refreshingProvider) RefreshCatalog(context.Context) []provider.ModelInfo { return r.models }

// deleteEphemeralSession (audit #2 #13) removes the session row and its
// session-keyed orphan rows, the same set the server's delete handler reaps.
func TestDeleteEphemeralSession(t *testing.T) {
	database, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer database.Close()
	store := session.NewStore(database)
	sess := &session.Session{ID: session.NewSessionID(), Directory: t.TempDir(), CreatedAt: session.Now(), UpdatedAt: session.Now()}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	deleteEphemeralSession(store, sess.ID)
	// Get returns (nil, nil) for a missing row, so presence is the session.
	if got, err := store.Get(sess.ID); err != nil || got != nil {
		t.Errorf("session row still present after ephemeral delete: got=%+v err=%v", got, err)
	}
}

func TestResolveRunAgent(t *testing.T) {
	for _, name := range []string{"build", "note", "index", "subagent", "memory-recall"} {
		if got, err := resolveRunAgent(name); err != nil || got != name {
			t.Errorf("resolveRunAgent(%q) = %q, %v; want %q, nil", name, got, err, name)
		}
	}
	// Case and surrounding space do not change the agent.
	for name, want := range map[string]string{" BUILD ": "build", "Note": "note", "MEMORY-Recall": "memory-recall"} {
		if got, err := resolveRunAgent(name); err != nil || got != want {
			t.Errorf("resolveRunAgent(%q) = %q, %v; want %q, nil", name, got, err, want)
		}
	}
	for _, name := range []string{"", "search", "builder", "build agent"} {
		got, err := resolveRunAgent(name)
		if err == nil {
			t.Errorf("resolveRunAgent(%q) = %q, nil; want an error listing the set", name, got)
		}
		if err != nil && !strings.Contains(err.Error(), "memory-recall") {
			t.Errorf("resolveRunAgent(%q) error %q does not list the valid set", name, err.Error())
		}
	}
}
