package session

import (
	"github.com/prasenjeet-symon/ogcode/internal/id"
)

type SessionID = id.SessionID
type MessageID = id.MessageID
type PartID = id.PartID
type PermissionID = id.PermissionID
type TurnSummaryID = id.TurnSummaryID

func NewSessionID() SessionID         { return id.NewSessionID() }
func NewMessageID() MessageID         { return id.NewMessageID() }
func NewPartID() PartID               { return id.NewPartID() }
func NewPermissionID() PermissionID   { return id.NewPermissionID() }
func NewTurnSummaryID() TurnSummaryID { return id.NewTurnSummaryID() }

type ModelPreference struct {
	ID          string `json:"id"`
	Enabled     bool   `json:"enabled"`
	ProviderID  string `json:"providerId"`
	DisplayName string `json:"displayName"`
	IsCustom    bool   `json:"isCustom"`
	// Collection is an optional group name for custom models so OpenAI-compatible
	// providers added through the OpenAI provider (Gemini, DeepSeek, Groq, …) can
	// be grouped together in the UI instead of all collapsing under "OpenAI".
	// Empty for built-in models and legacy custom models (falls back to providerId).
	Collection string `json:"collection"`
	// The rest is what the user told us about a custom model no catalogue knows.
	// Each zero value (or false) means "not configured", so that field falls
	// back to a catalogue or provider fact instead of overriding it.
	ContextWindow       int     `json:"contextWindow"`
	MaxOutputTokens     int     `json:"maxOutputTokens"`
	InputPricePerM      float64 `json:"inputPricePerM"`
	OutputPricePerM     float64 `json:"outputPricePerM"`
	CacheReadPricePerM  float64 `json:"cacheReadPricePerM"`
	CacheWritePricePerM float64 `json:"cacheWritePricePerM"`
	// SupportsImages can only ever force image support ON: a bool has no way to
	// say "yes" from "unconfigured", and catalogue facts outrank a false.
	SupportsImages bool `json:"supportsImages"`
	// SupportsAudio is the same force-ON-only flag for native audio input:
	// declarations live in their own column so an image-capable model is not
	// thereby an audio model (and vice versa).
	SupportsAudio bool `json:"supportsAudio"`
	// Efforts is the user-set reasoning ladder in ogcode vocabulary, lowest
	// first, comma-joined when persisted. Empty means unconfigured and falls
	// back to catalogue/host facts.
	Efforts []string `json:"efforts,omitempty"`
	// DefaultEffort is the level shown as selected before the user chooses.
	DefaultEffort string `json:"defaultEffort,omitempty"`
	// EffortField names which request field carries the level:
	// "reasoning_effort" (default), "thinking", "enable_thinking" or
	// "reasoning" (OpenRouter object). Empty means reasoning_effort.
	EffortField string `json:"effortField,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// ModelCapability is a probed/known capability record for a model, persisted so
// the image/audio probes run at most once per model (until manually refreshed).
// "At most once" includes inconclusive attempts: ImagesAttemptedAt /
// AudioAttemptedAt stamp the single allowed probe per modality even when it
// returned no verdict (rate limit, auth, timeout, unrecognised error text),
// so a boot sweep or the lazy loop probe never re-pings a model whose one
// attempt already burned. The stance is permanent until the manual clear
// deletes the row. A stamped attempt with no verdict is NOT an answer —
// readers fall through to catalogue/listing/heuristic for the capability
// itself; it only settles the PROBE decision (see ImagesSettled /
// AudioSettled).
// ContextWindow carries a window learned from a context-overflow error body
// (0 = unknown); see session.LearnModelContextWindow.
//
// The two modalities are verdicted INDEPENDENTLY on one row: ImagesProbed says an
// image verdict exists (supports_images answers), AudioProbedAt > 0 says the same
// for audio. The split matters — a background audio probe must never create a row
// that resolveImageSupport reads as a probed image "no", and vice versa. ProbedAt
// is the image verdict's timestamp (and shared freshness marker for the learned
// window); audio carries its own because a window-learn bumps ProbedAt without
// probing anything. ProviderID records the endpoint a verdict was probed on
// ("" = unknown/legacy); the row is still keyed by model alone.
type ModelCapability struct {
	ModelID        string `json:"modelId"`
	ProviderID     string `json:"providerId,omitempty"`
	SupportsImages bool   `json:"supportsImages"`
	ImagesProbed   bool   `json:"imagesProbed,omitempty"`
	ProbedAt       int64  `json:"probedAt"`
	SupportsAudio  bool   `json:"supportsAudio"`
	AudioProbedAt  int64  `json:"audioProbedAt,omitempty"`
	// AudioProbeMethod records HOW the audio verdict was reached:
	//
	//   "canary"  — the content-verified probe: the model repeated a code
	//               word + digits that existed only in the spoken clip.
	//   "refusal" — a capability refusal (definitive no), under either probe.
	//   ""        — legacy acceptance-only verdict (the old silent-sine
	//               probe: the endpoint tolerated the part). A legacy "yes"
	//               proves nothing about hearing and must not outrank
	//               catalogue/listing; the sweep re-probes it. A legacy "no"
	//               was backfilled to "refusal" by migration 096.
	//
	// See session.AudioVerdictVerified.
	AudioProbeMethod string `json:"audioProbeMethod,omitempty"`
	// ImagesAttemptedAt / AudioAttemptedAt stamp the one allowed probe
	// attempt per modality (migration 097), verdict or no verdict. Zero
	// means never probed; the manual clear is the only reset. A definitive
	// verdict always stamps its modality's attempt too.
	ImagesAttemptedAt int64 `json:"imagesAttemptedAt,omitempty"`
	AudioAttemptedAt  int64 `json:"audioAttemptedAt,omitempty"`
	ContextWindow     int   `json:"contextWindow"`
}

// Audio probe methods (ModelCapability.AudioProbeMethod).
const (
	AudioProbeMethodCanary  = "canary"
	AudioProbeMethodRefusal = "refusal"
)

// AudioVerdictVerified reports whether the row's audio verdict may outrank
// catalogue/listing: content-verified ("canary") and refusal ("refusal")
// verdicts are facts; a legacy acceptance-only verdict ("" — and any row
// written before migration 096) is advisory. The audio timestamp must also
// be set: a method without a verdict time is not a verdict at all.
func (c *ModelCapability) AudioVerdictVerified() bool {
	return c != nil && c.AudioProbedAt > 0 &&
		(c.AudioProbeMethod == AudioProbeMethodCanary || c.AudioProbeMethod == AudioProbeMethodRefusal)
}

// ImagesSettled reports whether the image question is closed for probing
// purposes: a definitive image verdict exists, or the one allowed image
// probe already ran (inconclusively) and stamped its attempt. Either way
// the model must never be probed for images again until the row is cleared.
// It says nothing about WHAT the answer is — an attempt-only row carries no
// verdict and readers fall through to catalogue/listing/heuristic.
func (c *ModelCapability) ImagesSettled() bool {
	return c != nil && (c.ImagesProbed || c.ImagesAttemptedAt > 0)
}

// AudioSettled reports whether the audio question is closed for probing
// purposes: a VERIFIED audio verdict (canary/refusal) exists, or the one
// allowed audio probe already ran and stamped its attempt. A legacy
// acceptance-only verdict (method "", pre-migration-096 rows) does NOT
// settle — it proved only that an endpoint tolerated an audio part, and it
// is still owed its one canary-probe attempt. That re-probe is itself the
// one attempt: once it runs (any outcome) AudioAttemptedAt is stamped and
// the modality settles.
func (c *ModelCapability) AudioSettled() bool {
	return c != nil && (c.AudioVerdictVerified() || c.AudioAttemptedAt > 0)
}
