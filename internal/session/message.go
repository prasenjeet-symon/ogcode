package session

import (
	"encoding/json"
	"time"
)

type Session struct {
	ID          SessionID `json:"id"`
	Directory   string    `json:"directory"`
	Title       string    `json:"title"`
	Model       string    `json:"model,omitempty"`
	Provider    string    `json:"provider,omitempty"`
	Effort      string    `json:"effort,omitempty"`     // reasoning effort the loop requests (internal/provider/effort.go); empty = the vendor's default
	Complexity  string    `json:"complexity,omitempty"` // spawner's prediction — easy, medium or hard (internal/provider/complexity.go); empty = not delegated
	Workload    string    `json:"workload,omitempty"`   // spawner's prediction — read-heavy or write-heavy (internal/provider/workload.go); empty = not delegated
	SessionType string    `json:"sessionType,omitempty"`
	Permission  string    `json:"permission,omitempty"`
	// Shazam is the session's mode switch beside Permission: on, the
	// agent-callable compact_context tool is withheld for this session's
	// turns; off (the default) it is offered automatically. Overflow
	// compaction is unaffected either way.
	Shazam            bool         `json:"shazam,omitempty"`
	CompactionSummary string       `json:"compactionSummary,omitempty"`
	UtilityTokens     *TokenCounts `json:"utilityTokens,omitempty"`
	// Status is the session's in-flight turn state, shown as a dot in the
	// session list: StatusRunning while a turn is running, StatusFailed if the
	// last turn ended in an error, and "" (idle or finished cleanly) otherwise.
	Status string `json:"status,omitempty"`
	// Intent is the forward-looking plan for the current turn: the steps the
	// agent is working through, each with a status. Written by the update_intent
	// tool and cleared when the next turn starts, so it describes the turn in
	// flight rather than the session's history.
	Intent    *SessionIntent `json:"intent,omitempty"`
	CreatedAt int64          `json:"createdAt"`
	UpdatedAt int64          `json:"updatedAt"`
}

// Turn-status values stored on Session.Status. Empty means no turn is in
// flight (idle, or the last turn finished cleanly) and draws no dot.
const (
	StatusRunning = "running"
	StatusFailed  = "failed"
)

// Intent-step statuses stored on IntentStep.Status. A step is pending until the
// agent starts it, active while it is being worked, done once it is finished,
// and dropped when it is no longer needed.
const (
	IntentPending = "pending"
	IntentActive  = "active"
	IntentDone    = "done"
	IntentDropped = "dropped"
)

// ValidIntentStatus reports whether s is one of the recognised IntentStep
// statuses.
func ValidIntentStatus(s string) bool {
	switch s {
	case IntentPending, IntentActive, IntentDone, IntentDropped:
		return true
	}
	return false
}

// SessionIntent is the agent's forward-looking plan for the current turn: an
// ordered list of the steps it means to take, each with a status. The whole list
// is replaced on every update_intent call (last write wins), so it always
// describes what remains as the agent understands it now.
type SessionIntent struct {
	Steps []IntentStep `json:"steps"`
}

// IntentStep is one item of a SessionIntent.
type IntentStep struct {
	Step   string `json:"step"`
	Status string `json:"status"` // one of the Intent* constants
	// Description says what the step actually involves — the files, the library,
	// the command. It is never shown to the user: a matcher reads it to suggest
	// the skills and MCP tools likely to help with the step. Optional, so a plan
	// written before the field existed still parses.
	Description string `json:"description,omitempty"`
	// MatchedSkills and MatchedMCPs count what the turn's plan matcher paired
	// with this step: skills it could load, MCP servers whose tools it could
	// call. Zero means nothing matched — or that the step was never routed,
	// which is what a step with no description gets. Written by the agent loop
	// from the routing answer, never by the tool the agent calls.
	MatchedSkills int `json:"matchedSkills,omitempty"`
	MatchedMCPs   int `json:"matchedMCPs,omitempty"`
	// MatchedSkillNames and MatchedMCPNames name what those counts stand for, so
	// the plan chip can say which skill or MCP server a count is about on hover.
	// They are the routed, capped set — one entry per counted match, in the
	// order the matcher named them. Absent when nothing matched.
	MatchedSkillNames []string `json:"matchedSkillNames,omitempty"`
	MatchedMCPNames   []string `json:"matchedMCPNames,omitempty"`
}

type MessageRole string

const (
	RoleUser      MessageRole = "user"
	RoleAssistant MessageRole = "assistant"
)

type MessageInfo struct {
	ID        MessageID    `json:"id"`
	SessionID SessionID    `json:"sessionId"`
	Role      MessageRole  `json:"role"`
	Agent     string       `json:"agent,omitempty"`
	ParentID  *MessageID   `json:"parentId,omitempty"`
	Finish    *string      `json:"finish,omitempty"`
	Cost      float64      `json:"cost,omitempty"`
	Tokens    *TokenCounts `json:"tokens,omitempty"`
	Error     *string      `json:"error,omitempty"`
	// Interrupted is set when a loop stopped part-way through this turn rather
	// than because the model finished. It is what a resume decides from.
	Interrupted *Interruption `json:"interrupted,omitempty"`
	// Delivery records how far this turn got on its way to the model and how
	// long the model took to start answering. Set on assistant messages only,
	// and nil on any written before the field existed.
	Delivery *Delivery `json:"delivery,omitempty"`
	// Skills are the skills the skill tool loaded during this turn, in the
	// order it first loaded each. Cumulative across the turn's steps and
	// stamped on every assistant message of the turn, so the transcript footer
	// can say what the turn used without walking its parts. Empty on any
	// written before the field existed.
	Skills []string `json:"skills,omitempty"`
	// MCPServers are the MCP servers whose tools this turn called, in
	// first-use order. The server is the unit the footer shows: one server may
	// contribute dozens of tools, and naming every call would drown the reading.
	MCPServers []string `json:"mcpServers,omitempty"`
	// Continuity records which of the turn's background continuity writes
	// have landed on disk: the turn_summary row (SummarizedAt) and the
	// markdown memory file (MemoryAt), each stamped by its own writer when it
	// stores. Nil until the first of them lands and on any message written
	// before the field existed. The transcript footer reads it beside
	// Skills/MCPServers, so a turn can show an empty slot only for a write
	// that is still running or that never ran — never for one that landed
	// and was then lost from view.
	Continuity *TurnContinuity `json:"continuity,omitempty"`
	// ContinuityLanded is the in-memory half of the same status, carried
	// only on the message.updated re-publication MarkTurnContinuity returns:
	// which halves have landed at publish time, including ones this process
	// did not stamp. It is never persisted (json:"-") — the stored halves
	// above are the durable record, and this exists so a client whose
	// message.updated frame for the OTHER writer's stamp arrived first (or
	// whose two stamps raced) still learns both landings from either frame.
	ContinuityLanded TurnContinuity `json:"-"`
	// DisplayOnly marks a message that belongs in the transcript but must never
	// be sent to a model. Mid-loop guidance is the case it exists for: the text
	// is already folded into the running turn's user message, so persisting it
	// as an ordinary message would deliver it twice on the next request and
	// insert a second user row beside one the model is still answering — which
	// both APIs reject as a break in user/assistant alternation. Recording it
	// display-only keeps the user's own words in the conversation they typed
	// them into without changing what any model receives.
	DisplayOnly bool  `json:"displayOnly,omitempty"`
	CreatedAt   int64 `json:"createdAt"`
	// Model and Provider are the endpoint that produced an assistant message,
	// stamped when its step starts. A session can switch models between turns,
	// so the session's own Model says only what it runs on now; pricing a turn
	// needs the one that answered it. Empty on messages written before the
	// fields existed, which are priced at the session's model instead.
	Model    string `json:"model,omitempty"`
	Provider string `json:"provider,omitempty"`
}

// TurnContinuity is the per-turn record of the background writes finishTurn
// runs after the model stops: the turn_summary row the next turn injects and
// the dated markdown memory file under .ogcode/memory/. Each writer stamps
// its own half the moment its record reaches disk (see
// Store.MarkTurnContinuity), so the two halves land independently and in
// either order — the summary first on the usual path, since the memory
// writer serializes behind it. A zero half means that writer has not landed
// (still synthesizing, bailed, or not armed on this install); a non-zero
// half is the unix-milli time the record was stored. It rides on the turn's
// last assistant message only — the one the footer renders — never on every
// step.
type TurnContinuity struct {
	SummarizedAt int64 `json:"summarizedAt,omitempty"`
	MemoryAt     int64 `json:"memoryAt,omitempty"`
}

// InterruptReason classifies why a turn stopped short.
type InterruptReason string

const (
	// InterruptRateLimit is a 429 or a provider quota, the case where waiting
	// is the whole fix. RetryAfter carries when waiting is over, where the
	// provider said.
	InterruptRateLimit InterruptReason = "rate_limit"
	// InterruptServerError is a 5xx or an overloaded provider.
	InterruptServerError InterruptReason = "server_error"
	// InterruptNetwork is a connection that dropped, timed out or was refused.
	InterruptNetwork InterruptReason = "network"
	// InterruptAuth is a rejected key, an expired token, an exhausted balance —
	// resumable, but only once a human has fixed the account behind it.
	InterruptAuth InterruptReason = "auth"
	// InterruptContext is a request too large for the model's window that
	// compaction could not bring back under it.
	InterruptContext InterruptReason = "context"
	// InterruptModelCapability is a 400 because the model lacks a capability the
	// request used (e.g. image input). Resumable: resume strips the offending
	// content and retries, or the user switches to a model that has the capability.
	InterruptModelCapability InterruptReason = "model_capability"
	// InterruptCrashed marks a turn found unfinished at startup: the process
	// died mid-stream and never got to record anything about why.
	InterruptCrashed InterruptReason = "crashed"
	// InterruptStalled marks a turn that recorded a finish reason but not one
	// the model chose — it asked for a tool and nothing ran it, or it hit the
	// output cap mid-answer. The loop that would have carried on is gone.
	InterruptStalled InterruptReason = "stalled"
	// InterruptFatal is everything a retry cannot help — a malformed request, a
	// model that does not exist, a provider rejecting the tool schema.
	InterruptFatal InterruptReason = "fatal"
)

// Interruption records why a turn stopped short of finishing and whether
// picking it up again is worth trying.
//
// It sits beside Error rather than replacing it. Error is the provider's own
// words, which a user needs to read; this is the classification the resume path
// acts on, and the two answer different questions.
type Interruption struct {
	Reason    InterruptReason `json:"reason"`
	Resumable bool            `json:"resumable"`
	// Detail is a short human-facing sentence naming what to do about it. The
	// raw provider error stays in Error.
	Detail string `json:"detail,omitempty"`
	// RetryAfter is the unix second the provider said to come back at, or 0
	// where it said nothing. Only a rate limit tends to carry one.
	RetryAfter int64 `json:"retryAfter,omitempty"`
	// Step is the loop step the turn died on, for the UI to say how far it got.
	Step int `json:"step,omitempty"`
}

// Delivery records how far a turn got on its way to the model, and how long the
// model took to say its first word.
//
// It hangs off the assistant message rather than the prompt that caused it: the
// loop owns that record from the moment it creates it, and ParentID already
// points back at the prompt, so the pairing costs nothing. Only the first step
// of a turn can point at a human prompt — from step 2 on, the preceding user
// message is the tool-result message the loop wrote itself — so a client
// reading Delivery through ParentID never has to reason about steps.
type Delivery struct {
	// DispatchedAt is when the StreamChat attempt that succeeded left for the
	// provider. Re-stamped on every attempt so that retry backoff, which can run
	// to seconds, never lands inside TTFTMs.
	DispatchedAt int64 `json:"dispatchedAt,omitempty"`
	// ConnectedAt is when the provider answered 200 and the stream opened. This
	// is the moment the request is known to have reached the model.
	ConnectedAt int64 `json:"connectedAt,omitempty"`
	// FirstTokenAt is when the first content event of any kind arrived — text,
	// reasoning or a tool call. Reasoning counts: on a thinking model it is what
	// arrives first, and waiting for text instead would report the whole
	// thinking phase as latency.
	FirstTokenAt int64 `json:"firstTokenAt,omitempty"`
	// TTFTMs is FirstTokenAt − DispatchedAt: time to first token, the model's
	// own queue and prefill, free of ogcode's prompt building and of backoff.
	TTFTMs int64 `json:"ttftMs,omitempty"`
	// QueuedMs is DispatchedAt − the prompt's CreatedAt: everything ogcode did
	// before the request left, which is prompt building, memory retrieval and
	// compaction. Kept apart from TTFTMs so a slow turn can be attributed.
	QueuedMs int64 `json:"queuedMs,omitempty"`
	// Attempts is how many StreamChat tries the connection took. Above 1 means
	// the stream was opened more than once before it held.
	Attempts int `json:"attempts,omitempty"`
	// FirstTokenKind is what opened the response: "text", "reasoning" or "tool".
	FirstTokenKind string `json:"firstTokenKind,omitempty"`
}

// FinishedNaturally reports whether a finish reason means the model was done.
//
// Only three are: the model saying it finished, and the user saying stop. Every
// other reason — none recorded at all, a request for tools that nothing ran, an
// error, the output cap — describes a turn that stopped without reaching an
// end, which is what makes it something to pick back up.
//
// The default is deliberately "not finished". A finish reason this code has
// never seen is far more likely to be a provider spelling one of the failures
// its own way than a fourth kind of success, and the cost of the two mistakes
// is not symmetric: offering a resume that turns out to be unnecessary wastes a
// click, while withholding one strands the conversation.
func FinishedNaturally(finish *string) bool {
	if finish == nil {
		return false
	}
	switch *finish {
	case "stop", "end_turn", "aborted":
		return true
	}
	return false
}

// CanResume reports whether a message is one a resume should act on.
func (m *MessageInfo) CanResume() bool {
	return m != nil && m.Role == RoleAssistant && m.Interrupted != nil && m.Interrupted.Resumable
}

type TokenCounts struct {
	Total      int `json:"total,omitempty"`
	Input      int `json:"input,omitempty"`
	Output     int `json:"output,omitempty"`
	Reasoning  int `json:"reasoning,omitempty"`
	CacheRead  int `json:"cacheRead,omitempty"`
	CacheWrite int `json:"cacheWrite,omitempty"`
}

// Consumed is the one definition of a total: every token the call(s) took in or
// produced — uncached input, both cache variants and output. It is what the
// providers themselves report as total_tokens, so a session's figure can be
// checked against their dashboards. Cache reads are included: they are
// processed and billed (at a discount) on every step that sends them. Reasoning
// is not added — it is billed inside output, and adding it would count it twice.
// Every surface that shows a total (per step, per session, utility, `ogcode run`,
// the web token pill's breakdown) must use this so they agree.
func (t TokenCounts) Consumed() int {
	return t.Input + t.CacheRead + t.CacheWrite + t.Output
}

// Effective is Consumed without cache reads: the tokens spent fresh — uncached
// input, cache writes and output. Cache reads are the cheapest tokens, and on a
// long session they are most of Consumed, so a headline built on it mostly
// counts how often the history was re-sent. Cache writes stay in: they are new
// input, billed at or above the full input price. Reasoning is inside output,
// as in Consumed. The web token pill leads with this figure and `ogcode run`
// reports it beside Total; both must use this so they agree.
func (t TokenCounts) Effective() int {
	return t.Input + t.CacheWrite + t.Output
}

type MessageWithParts struct {
	Info  MessageInfo `json:"info"`
	Parts []Part      `json:"parts"`
}

type PartType string

const (
	PartText      PartType = "text"
	PartTool      PartType = "tool"
	PartReasoning PartType = "reasoning"
	PartFile      PartType = "file"
	PartImage     PartType = "image"
	PartAgent     PartType = "agent"
)

type Part struct {
	ID        PartID          `json:"id"`
	MessageID MessageID       `json:"messageId"`
	SessionID SessionID       `json:"sessionId"`
	Type      PartType        `json:"type"`
	Data      json.RawMessage `json:"data"`
	CreatedAt int64           `json:"createdAt"`
	UpdatedAt int64           `json:"updatedAt"`
}

type TextPartData struct {
	Text string `json:"text"`
}

// AgentPartData is one board post on the transcript: written by this agent
// ("out") or delivered to it from a peer ("in"). It is a display-only receipt:
// the carrying message is DisplayOnly and never converted into a model message.
// The model sees a post only as the ephemeral tail notice built by
// board.Post.Notice (full once, then a one-line headline), never from this part.
// The text is stored unfenced for the UI.
type AgentPartData struct {
	Handle    string `json:"handle"`
	Direction string `json:"direction"` // "in" | "out"
	Seq       int64  `json:"seq"`
	Kind      string `json:"kind,omitempty"`
	Topic     string `json:"topic,omitempty"`
	Text      string `json:"text"`
	// To is the recipient handle for an outbound post; empty means everyone.
	To string `json:"to,omitempty"`
	// SessionID is the peer's session, so the UI can link to it.
	SessionID string `json:"sessionId,omitempty"`
}

// ImagePartData stores a user-uploaded image attachment. Data is base64-encoded
// image bytes; MediaType is e.g. "image/jpeg" or "image/png". The Name field
// carries the original filename (optional, for display only).
type ImagePartData struct {
	MediaType string `json:"mediaType"`
	Data      string `json:"data"`
	Name      string `json:"name,omitempty"`
}

type ToolStatus string

const (
	ToolPending   ToolStatus = "pending"
	ToolRunning   ToolStatus = "running"
	ToolCompleted ToolStatus = "completed"
	ToolError     ToolStatus = "error"
	ToolDenied    ToolStatus = "denied"
)

type ToolPartData struct {
	Tool   string `json:"tool"`
	CallID string `json:"callId"`
	// Extra is an opaque per-tool-call payload the host attached and requires
	// replayed verbatim on the assistant message (Gemini's
	// extra_content/thought_signature). Empty for every other host.
	Extra json.RawMessage `json:"extra,omitempty"`
	State ToolState       `json:"state"`
}

type ToolState struct {
	Status   ToolStatus      `json:"status"`
	Input    json.RawMessage `json:"input"`
	Output   *string         `json:"output,omitempty"`
	Error    *string         `json:"error,omitempty"`
	Title    *string         `json:"title,omitempty"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Image    *ToolImage      `json:"image,omitempty"`
	Time     ToolTime        `json:"time"`
}

// ToolImage is an image produced by a tool, persisted so the model can be
// re-sent the image on history replay. Data is base64-encoded image bytes.
type ToolImage struct {
	MediaType string `json:"mediaType"`
	Data      string `json:"data"`
}

type ToolTime struct {
	Start int64 `json:"start,omitempty"`
	End   int64 `json:"end,omitempty"`
}

type ReasoningPartData struct {
	Text      string `json:"text"`
	Signature string `json:"signature,omitempty"`
	// RedactedData is the opaque payload of an Anthropic redacted_thinking
	// block. Such a block has no readable text, and dropping it — or replaying
	// it as an ordinary thinking block — breaks the round-trip the API
	// requires within a tool-use turn.
	RedactedData string `json:"redactedData,omitempty"`
	// Model is the model that produced this block. Thinking blocks are tied to
	// the model that generated them: replayed to any other model they are
	// silently ignored but still billed as input, and an unsigned block from an
	// OpenAI-family model is rejected outright. Recording the origin lets the
	// conversion drop what the current model cannot use.
	Model string `json:"model,omitempty"`
}

func Now() int64 {
	return time.Now().UnixMilli()
}
