package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
)

// synthClient is a blocking, one-shot chat wrapper over a streaming provider: it
// sends a single system+user request and returns the full concatenated text. It
// backs the two turn-end writers — the continuity summary (via forSummary) and
// the memory file (the default config) — which differ in router task, JSON mode
// and output budget.
//
// It was relocated from the removed internal/memory package (its
// ChatClient/NewChatClient/Chat); recall goes through the read-only sub-agent,
// not a chat client.
type synthClient struct {
	provider provider.Provider
	model    string
	// task is the router hint for this call. It defaults to TaskMemory (the
	// memory-file writer); forSummary swaps in TaskTurnSummary.
	task provider.Task
	// jsonMode asks the provider for a single JSON object where the host
	// supports it; set only for the turn-summary call, which parses JSON.
	jsonMode bool
	// maxTokens caps the reply. Zero leaves the provider's own default (the
	// memory file can be long); the summary sets a small budget plus reasoning
	// headroom (see synthSummaryMaxTokens).
	maxTokens int
	// effort is the reasoning depth the call asks for: the level the session's
	// own turns run at. The caller checks it against the model that actually
	// writes the summary — a background model may not take the session's level —
	// and "" leaves the model's default, exactly as the agent loop's request
	// does.
	effort string
}

func newSynthClient(p provider.Provider, model string) *synthClient {
	return &synthClient{provider: p, model: model, task: provider.TaskMemory}
}

// withEffort sets the reasoning depth the call asks for. A summary is the
// session's own work, so it runs at the depth the user chose for the
// conversation rather than at a fixed effort of its own.
func (c *synthClient) withEffort(level string) *synthClient {
	c.effort = level
	return c
}

// synthSummaryMaxTokens bounds the answer half of the turn-summary reply: a
// short JSON object carrying a few-sentence summary plus a short briefing.
const synthSummaryMaxTokens = 2048

// synthThinkingHeadroom is added to the summary's output ceiling because the
// call carries the session's reasoning effort. Reasoning is billed and counted
// as output, and every provider shares one ceiling between it and the answer,
// so a deep-effort reply would otherwise be cut off before the JSON starts. It
// is a bound, not an allocation: nothing is charged for what goes unused.
const synthThinkingHeadroom = 4096

// forSummary configures the client for the turn-continuity summary rather than
// the memory file: a distinct router task (so a gateway need not send it to the
// slower memory-file model), JSON response mode, and a bounded output budget.
func (c *synthClient) forSummary() *synthClient {
	c.task = provider.TaskTurnSummary
	c.jsonMode = true
	c.maxTokens = synthSummaryMaxTokens + synthThinkingHeadroom
	return c
}

// withMaxTokens lowers the reply budget to a ceiling the caller knows the model
// enforces (Registry.MaxOutputTokens). A host rejects a request whose
// max_tokens exceeds the model's own maximum, so the request must fit it. It
// never raises the budget, and 0 (an unknown ceiling) leaves it alone.
func (c *synthClient) withMaxTokens(n int) *synthClient {
	if n > 0 && (c.maxTokens == 0 || n < c.maxTokens) {
		c.maxTokens = n
	}
	return c
}

// The turn-end writers (writeTurnSummary, writeTurnMemory) dispatch at the same
// instant as each other and as the project-index refresh, and the gateway
// mishandles that burst: on one log day 20 of 2054 streaming requests came back
// as a generic 500, but requests dispatched within a second of another failed
// at 6.5% versus 0.4% for a solo request. Re-sending a second later lands
// outside the burst — the main loop's retried 500s connect on the next attempt
// within ~150 ms — so a short retry here is what keeps a turn's memory file.
const synthMaxAttempts = 3

// synthMaxBackoff caps a single scribe retry wait: a server Retry-After can be
// large, and this call is background work behind a bounded context.
const synthMaxBackoff = 5 * time.Second

// synthRetryBackoff is the base wait between attempts, stepped linearly (1s,
// then 2s). A variable so tests can collapse it.
var synthRetryBackoff = time.Second

// synthTimeout bounds one detached scribe call. Both turn-end writers use it:
// the summary feeds the next turn, which waits for it to finish, and the memory
// file is written beside it.
// The budget must outlast the provider's own pre-stream retry schedule
// (2s + 5s + 10s, streamRetryBases) plus a slow completion — a 20s budget made
// any single retryable 429 or 500 a guaranteed fallback, while the memory
// writer already had this much.
const synthTimeout = 120 * time.Second

// Chat returns the concatenated text and the usage the provider reported (nil
// when none), so the caller can charge the summary to the session it describes.
// A transient failure (5xx, rate limit, dropped connection) is retried up to
// synthMaxAttempts in total; permanent failures and exhausted retries return
// the last error to the caller, which has its own fallback.
func (c *synthClient) Chat(ctx context.Context, system, prompt string) (string, *provider.TokenUsage, error) {
	text, usage, _, err := c.ChatFull(ctx, system, prompt)
	return text, usage, err
}

// ChatFull is Chat that also reports whether the reply may be a prefix of what
// the model meant to write: it hit the provider's output cap, or the stream
// ended without a finish signal. A caller that stores the reply as a record —
// the memory file — must not treat a prefix as complete, since the part that
// got cut is usually the end of the turn.
func (c *synthClient) ChatFull(ctx context.Context, system, prompt string) (text string, usage *provider.TokenUsage, incomplete bool, err error) {
	model := c.model
	if model == "" {
		models := c.provider.Models()
		if len(models) == 0 {
			return "", nil, false, fmt.Errorf("synth: provider %q has no models to synthesize with", c.provider.ID())
		}
		model = models[0].ID
	}
	// Encode the prompt with json.Marshal, not fmt %q: %q is Go string-literal
	// syntax, not JSON, and diverges on invalid UTF-8 (a digest can be cut mid
	// rune), control characters and runes above U+FFFF — producing a body the
	// provider cannot unmarshal, which both the OpenAI and Anthropic paths then
	// silently send as a raw Go-quoted string. json.Marshal always yields valid
	// JSON (invalid bytes become U+FFFD), so the model receives clean content.
	encoded, err := json.Marshal(prompt)
	if err != nil {
		return "", nil, false, fmt.Errorf("synth: encode prompt: %w", err)
	}
	req := provider.StreamRequest{
		Model:    model,
		System:   []string{system},
		Messages: []provider.ModelMessage{{Role: "user", Content: json.RawMessage(encoded)}},
		Task:     c.task,
		// The summary runs at the depth the session's own turns run at, and
		// asks for thinking exactly as the agent loop's request does: an
		// explicit level only rides on a thinking request (see applyEffort).
		// With no level the model keeps its default, and a flash-class model
		// still gets applyEffort's light hold.
		Thinking:     true,
		Effort:       c.effort,
		MaxTokens:    c.maxTokens,
		JSONResponse: c.jsonMode,
	}
	var lastUsage *provider.TokenUsage
	for attempt := 1; ; attempt++ {
		text, usage, partial, err := c.chatOnce(ctx, req)
		// A failed attempt can still have been billed, and providers may repeat
		// cumulative usage, so the last report is the one the caller charges.
		if usage != nil {
			lastUsage = usage
		}
		if err == nil {
			return text, lastUsage, partial, nil
		}
		// A provider that already re-sent the request has spent its retries.
		if attempt >= synthMaxAttempts || provider.RetriesSpent(err) || !isTransientError(err) {
			return text, lastUsage, false, err
		}
		// No retry can succeed once the call's deadline has passed: the
		// provider shares this context, so the next attempt would fail at
		// once. Report the attempt's own error (a real 429/500) rather than
		// the bare context error, which hides why the call failed.
		if ctx.Err() != nil {
			return text, lastUsage, false, err
		}
		backoff := time.Duration(attempt) * synthRetryBackoff
		if ra := retryAfterFromError(err); ra > 0 {
			backoff = ra
		}
		if backoff > synthMaxBackoff {
			backoff = synthMaxBackoff
		}
		backoff = jitterBackoff(backoff, retryAfterFromError(err) > 0)
		slog.Info("synth: retrying after transient error", "model", model, "attempt", attempt, "backoff", backoff, "err", err)
		select {
		case <-ctx.Done():
			return text, lastUsage, false, err
		case <-time.After(backoff):
		}
	}
}

// chatOnce sends one request and collects its text. A stream that fails after
// yielding partial text is a failed call, not a short answer: the text is
// discarded so a retry cannot concatenate two half-summaries. partial reports a
// reply that may be a prefix: it hit the output cap ("length"), or the stream
// closed with no finish signal at all — the shape the agent loop already treats
// as an interrupted response.
func (c *synthClient) chatOnce(ctx context.Context, req provider.StreamRequest) (string, *provider.TokenUsage, bool, error) {
	ch, err := c.provider.StreamChat(ctx, req)
	if err != nil {
		return "", nil, false, err
	}
	var parts []string
	var usage *provider.TokenUsage
	partial := false
	sawFinish := false
	for ev := range ch {
		switch ev.Type {
		case provider.EventTextDelta:
			parts = append(parts, ev.Text)
		case provider.EventUsage:
			usage = ev.Usage
		case provider.EventFinish:
			sawFinish = true
			// "length" means the reply hit the output cap, not that the
			// model chose to stop: a JSON answer is cut mid-object and the
			// caller must salvage or fall back instead of storing it raw.
			if ev.FinishReason != nil && *ev.FinishReason == "length" {
				partial = true
			}
		case provider.EventError:
			// Wrap the stream's own error so the transient classifier can see
			// through to a provider.APIError rather than matching on text.
			return "", usage, false, fmt.Errorf("chat error: %w", streamEventErr(ev))
		}
	}
	if partial {
		slog.Warn("synth: reply cut at the output cap", "model", req.Model, "task", req.Task)
	}
	if !sawFinish {
		// Neither providers nor gateways are supposed to close a healthy stream
		// without a finish signal; treat what arrived as a prefix.
		slog.Warn("synth: stream ended without a finish signal", "model", req.Model, "task", req.Task)
		partial = true
	}
	return strings.Join(parts, ""), usage, partial, nil
}
