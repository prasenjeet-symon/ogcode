package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrRequestTooLarge marks a request refused before it was sent because its
// body exceeds the endpoint's limit. Resending the same conversation would
// produce the same oversized body, so it is never worth a retry.
var ErrRequestTooLarge = errors.New("request body too large")

// APIError is a structured error returned by a provider when the LLM API responds
// with a non-2xx status. It carries the HTTP status code and any Retry-After hint
// so the agent loop can classify the failure and back off precisely instead of
// sniffing the error string. Error() preserves the historical
// "<provider> API error <code>: <body>" format, so existing logs and the loop's
// string-matching fallbacks keep working for non-HTTP (stream/network) errors.
type APIError struct {
	Provider   string
	StatusCode int
	RetryAfter time.Duration // parsed from the Retry-After header; 0 if absent
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s API error %d: %s", e.Provider, e.StatusCode, e.Body)
}

// IsTransient reports whether the status is worth retrying: 408 (the server
// timed out waiting, so a resend may get through), 429 (rate limited),
// 529 (Anthropic overloaded), or a 5xx that describes a passing condition. 501
// (not implemented) and 505 (HTTP version not supported) are properties of the
// endpoint, not of the moment, so a re-send can only repeat them. A spent free
// allowance arrives as a 429 too, but is not transient: it refills with the UTC
// day, so retrying inside the same day cannot get further and only burns the
// wait.
func (e *APIError) IsTransient() bool {
	if e.IsFreeAllowance() {
		return false
	}
	switch e.StatusCode {
	case http.StatusNotImplemented, http.StatusHTTPVersionNotSupported:
		return false
	}
	return e.StatusCode == http.StatusTooManyRequests || e.StatusCode == http.StatusRequestTimeout || e.StatusCode >= 500
}

// RetriedError wraps the final failure of a request the provider already
// re-sent on its own schedule. The layers above retry too, and without this
// mark they cannot tell a first failure from one that has already waited out
// the provider's whole budget, so a persistent 429 multiplied into
// attempts-per-layer requests. It keeps the wrapped error's text and identity
// (errors.As still finds the APIError underneath).
type RetriedError struct {
	Err      error
	Attempts int // sends made, including the first
}

func (e *RetriedError) Error() string { return e.Err.Error() }
func (e *RetriedError) Unwrap() error { return e.Err }

// markRetried tags err as the outcome of a request that was re-sent. attempt is
// the zero-based index of the send that failed, so 0 means nothing was retried
// and the error is returned as it is.
func markRetried(err error, attempt int) error {
	if err == nil || attempt <= 0 {
		return err
	}
	return &RetriedError{Err: err, Attempts: attempt + 1}
}

// RetriesSpent reports whether err is the outcome of a request the provider
// already re-sent. A caller with its own retry loop should give such an error
// fewer attempts than a fresh one.
func RetriesSpent(err error) bool {
	var re *RetriedError
	return errors.As(err, &re)
}

// IsHeaderTimeout reports whether err is the transport giving up on response
// headers. The request reached the endpoint and was queued or is being served;
// the only thing a re-send adds is a second copy of the same work, so no layer
// retries it — the user decides whether to resume.
func IsHeaderTimeout(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "timeout awaiting response headers")
}

// freeAllowanceBody is the wire shape of the gateway's free-allowance 429. Only
// the fields the client reports are kept; anything else in the body is ignored.
type freeAllowanceBody struct {
	Free       bool    `json:"free"`
	DailyUsed  float64 `json:"daily_used"`
	DailyLimit float64 `json:"daily_limit"`
	DailyReset int64   `json:"daily_reset"` // unix seconds, the next UTC midnight
}

// freeAllowancePhrase is the body text the gateway words the refusal with. It is
// the fallback when the body does not parse as JSON — a proxy or a truncated
// read can still hand back the sentence without the object around it.
const freeAllowancePhrase = "free daily allowance exhausted"

// freeAllowanceFallback matches the gateway's refusal sentence when the body
// does not parse as JSON (proxy/truncated read). Word boundaries keep a body
// that merely mentions "free" (e.g. "free tier models are not enabled")
// from classifying as a spent allowance.
var freeAllowanceFallback = regexp.MustCompile(`(?i)\bfree\s+daily\s+allowance\s+exhausted\b`)

// IsFreeAllowance reports whether the error is the gateway refusing a model the
// account gets free because that free daily allowance is spent. It is a 429,
// but a different one from a plan budget: no window of minutes rolls it back,
// and the fix is to wait for the UTC day rather than to retry.
//
// The body is matched structurally — a parsed "free": true — because "free"
// alone appears in plenty of unrelated bodies. The phrase check is the fallback
// for a body that does not parse.
func (e *APIError) IsFreeAllowance() bool {
	if e.StatusCode != http.StatusTooManyRequests {
		return false
	}
	var body freeAllowanceBody
	if json.Unmarshal([]byte(e.Body), &body) == nil && body.Free {
		return true
	}
	return freeAllowanceFallback.MatchString(e.Body)
}

// FreeAllowance returns the reported consumption of the free daily allowance:
// how much the account used, the limit it used it against, and the unix second
// the allowance refills at. ok is false when this is not a free-allowance error
// or the body carries none of the figures.
func (e *APIError) FreeAllowance() (used, limit float64, resetUnix int64, ok bool) {
	if !e.IsFreeAllowance() {
		return 0, 0, 0, false
	}
	var body freeAllowanceBody
	if json.Unmarshal([]byte(e.Body), &body) != nil {
		return 0, 0, 0, false
	}
	if body.DailyUsed <= 0 && body.DailyLimit <= 0 && body.DailyReset <= 0 {
		return 0, 0, 0, false
	}
	return body.DailyUsed, body.DailyLimit, body.DailyReset, true
}

// IsContextLength reports whether the error is a context-window overflow. These
// arrive as 400s whose body mentions the context length. A bare 400 with an empty
// body counts too, but only from Ollama, which is the one endpoint that answers an
// overflowing prompt that way. Every other provider explains its 400s, so treating
// a body-less one as overflow there just mislabels an unrelated rejection — and
// sends the user off compacting a conversation that was never too big.
func (e *APIError) IsContextLength() bool {
	if e.StatusCode != http.StatusBadRequest {
		return false
	}
	if strings.TrimSpace(e.Body) == "" {
		return e.Provider == "ollama"
	}
	return IsContextLengthMessage(e.Body)
}

// IsImageRejection reports whether the error is a 400 caused by the model not
// accepting image input. The body of such a response mentions image/modality/
// vision support. Used by the agent loop to make these failures resumable
// (resume strips the offending images) instead of fatal, since a non-vision
// model producing a tool image is a capability mismatch, not a malformed
// request — switching models or retrying without images fixes it.
func (e *APIError) IsImageRejection() bool {
	if e.StatusCode != http.StatusBadRequest {
		return false
	}
	return IsImageRejectionMessage(e.Body)
}

// malformedBodyFallback matches the gateway's terse unreadable-body sentence.
// Word boundaries keep longer phrases from matching by accident.
var malformedBodyFallback = regexp.MustCompile(`(?i)\binvalid\s+request\s+body\b`)

// IsMalformedBody reports the gateway's terse 400 for a body it could not
// read: over its size cap, or not valid JSON. The body it sends back is
// exactly {"error":"invalid request body"}, which says nothing actionable on
// its own.
func (e *APIError) IsMalformedBody() bool {
	if e.StatusCode != http.StatusBadRequest {
		return false
	}
	return malformedBodyFallback.MatchString(e.Body)
}

// imageRejectionFallback is the last-resort text matcher for errors that carry
// no HTTP status (stream/probe text). It stays a strict subset of what a 400
// with the same body would classify via IsImageRejection: capability language
// only (support/image, modality/multimodal, vision, no-images). Removed: the
// bare "image" substring — any mention of an image (e.g. "image bytes too
// large") is not a capability refusal.
var imageRejectionFallback = regexp.MustCompile(`(?i)does\s+not\s+support\s+image|not\s+support[^\n]*image|image[^\n]*not\s+(supported|accepted)|no\s+images?\b|unsupported\s+modalit|\bmodalit|multimodal|\bvision\b`)

// IsImageRejectionMessage reports whether a message/body indicates the model
// does not accept image input. Shared by APIError.IsImageRejection and the
// loop's string-matching fallback so they never drift.
//
// Structured path first: callers with an HTTP status must gate on 400 via
// APIError.IsImageRejection and use this only for the body text. The fallback
// itself is the tight imageRejectionFallback regex above.
func IsImageRejectionMessage(s string) bool {
	return imageRejectionFallback.MatchString(s)
}

// audioRejectionFallback is the audio counterpart of imageRejectionFallback,
// with the same discipline: capability language only (support/audio,
// input_audio, modality in an audio sentence). The bare word "audio" never
// matches — "audio too large" or "invalid audio format" is a bad clip, not a
// capability refusal, and caching it as "no audio" would be wrong. Kept for
// classifying a refusal whose request carried ONLY an audio part, so an
// unsupported-modality refusal is about audio by construction.
var audioRejectionFallback = regexp.MustCompile(`(?i)does\s+not\s+support\s+audio|not\s+support[^\n]*audio|audio[^\n]*not\s+(supported|accepted)|input[_\s-]*audio|unsupported\s+modalit|audio[^\n]*modalit|modalit[^\n]*audio`)

// IsAudioRejectionMessage reports whether a message/body indicates the model
// does not accept audio input. Structured path first: callers with an HTTP
// status gate on 400 themselves; this is the body-text matcher.
func IsAudioRejectionMessage(s string) bool {
	return audioRejectionFallback.MatchString(s)
}

// effortFieldPattern names the request fields an effort writer sets. It is
// deliberately broad: a 400 that mentions one of them at all is about the
// effort, in either order — Meta names the field first ("reasoning_effort
// 'none' is not supported"), OpenAI names it last ("Unsupported value: 'max'
// ... for parameter 'reasoning_effort'").
var effortFieldPattern = regexp.MustCompile(`(?i)reasoning_effort|enable_thinking|reasoning|thinking`)

// effortRefusalPattern is the rejection half: the words a host uses when it
// will not take a parameter, or a level of one.
var effortRefusalPattern = regexp.MustCompile(`(?i)not\s+supported|unsupported|not\s+accepted|not\s+allowed|invalid|unknown`)

// IsUnsupportedEffortMessage reports whether a message/body says an effort
// field or level is not something the endpoint takes. Callers with an HTTP
// status gate on 400, the status an unsupported parameter arrives as.
func IsUnsupportedEffortMessage(s string) bool {
	return effortFieldPattern.MatchString(s) && effortRefusalPattern.MatchString(s)
}

// NewAPIError builds an APIError from a non-2xx HTTP response, parsing the
// Retry-After header. The caller supplies the already-read body. A nil
// response (no HTTP round trip happened) yields StatusCode 0, which no
// transient/context/image classifier matches.
func NewAPIError(providerID string, resp *http.Response, body string) *APIError {
	var retryAfter time.Duration
	statusCode := 0
	if resp != nil {
		retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
		statusCode = resp.StatusCode
	}
	return &APIError{
		Provider:   providerID,
		StatusCode: statusCode,
		RetryAfter: retryAfter,
		Body:       body,
	}
}

// contextLengthFallback is the last-resort text matcher for errors that carry
// no HTTP status. It must stay a superset of the phrasings
// contextWindowPatterns matches — the loop learns a window from exactly the
// bodies this function classifies, so a pattern whose sample body is not
// classified is dead code (pinned by
// TestParseContextWindowFromBody_PhrasingsClassifyAsOverflow). Removed: the bare
// "too long" substring — without a prompt/context/token anchor it matches
// unrelated rejections.
var contextLengthFallback = regexp.MustCompile(`(?i)context[_\s-]*length|maximum\s+context|maximum\s+of\s+\d+\s+tokens|tokens\s*>\s*\d+\s+maximum|maximum\s+number\s+of\s+tokens\s+allowed|prompt\s+is\s+too\s+long|context_length_exceeded|exceeds?\s+the\s+maximum`)

// IsContextLengthMessage reports whether a message/body indicates the prompt
// exceeded the model's context window. Shared by APIError.IsContextLength and the
// loop's string-matching fallback so the two never drift.
//
// Structured path first: callers with an HTTP status must gate on 400 via
// APIError.IsContextLength (with the Ollama empty-body carve-out) and use this
// only for the body text.
func IsContextLengthMessage(s string) bool {
	return contextLengthFallback.MatchString(s)
}

// minPlausibleContextWindow / maxPlausibleContextWindow bound the windows
// ParseContextWindowFromBody will accept: every shipped model has at least a
// 4k window, and no known endpoint ships a 10M-token window, so anything
// outside the range is a token count of something else (output cap, error id,
// timestamp) misread as a window.
const (
	minPlausibleContextWindow = 4096
	maxPlausibleContextWindow = 10_000_000
)

// ParseContextWindowFromBody extracts the model's context window from a
// context-overflow error body — the one message a provider reliably states the
// figure in ("maximum context length is 8192 tokens", "195000 tokens >
// 200000 maximum"). Returns 0 when nothing plausible is found; the caller
// knows the request that just overflowed, so the sanity check that the window
// exceeds the prompt size lives at the call site, not here. Shared seam: the
// loop calls this on exactly the errors isContextLengthError classified, so
// the phrasings below must stay a superset of IsContextLengthMessage's hints.
func ParseContextWindowFromBody(body string) int {
	lower := strings.ToLower(body)
	// Patterns are ordered most- to least-specific; the first match wins, so a
	// body stating both "8192 tokens" (the input) and "16385" (the cap) in one
	// sentence resolves to the phrase that names the cap, not the largest
	// number on the page.
	for _, p := range contextWindowPatterns {
		if m := p.re.FindStringSubmatch(lower); m != nil {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				continue
			}
			if n >= minPlausibleContextWindow && n <= maxPlausibleContextWindow {
				return n
			}
		}
	}
	return 0
}

// contextWindowPattern pairs a cap-stating phrasing with a real-world sample
// body it matches. The samples are load-bearing: the pin test
// (TestParseContextWindowFromBody_PhrasingsClassifyAsOverflow) asserts every
// sample still classifies as a context overflow via IsContextLengthMessage and
// still parses — the loop only learns from classified overflow errors, so a
// pattern whose sample is no longer classified is dead code, and a sample that
// no longer parses means the phrasing was changed without checking a real body.
type contextWindowPattern struct {
	re     *regexp.Regexp
	sample string
}

// contextWindowPatterns matches the cap-stating phrasings of the major
// providers (capture group 1 = the window in tokens). Compiled once.
var contextWindowPatterns = []contextWindowPattern{
	// OpenAI and Fireworks: "This model's maximum context length is 8192
	// tokens" / "... maximum context length of 131072 tokens. However, you
	// requested ...".
	{
		re:     regexp.MustCompile(`maximum context length (?:is|of) (\d+) tokens`),
		sample: "this model's maximum context length is 8192 tokens. however, you requested 9000 tokens (9001) in the messages",
	},
	// Anthropic: "prompt is too long: 195000 tokens > 200000 maximum".
	{
		re:     regexp.MustCompile(`tokens > (\d+) maximum`),
		sample: "prompt is too long: 195000 tokens > 200000 maximum",
	},
	// Gemini: "The input token count (250000) exceeds the maximum number of
	// tokens allowed (200000)."
	{
		re:     regexp.MustCompile(`maximum number of tokens allowed \((\d+)\)`),
		sample: "the input token count (250000) exceeds the maximum number of tokens allowed (200000)",
	},
	// Generic OpenAI-compatible mirrors: "prompt is too long: it exceeds the
	// maximum of 8192 tokens".
	{
		re:     regexp.MustCompile(`maximum of (\d+) tokens`),
		sample: "prompt is too long: it exceeds the maximum of 8192 tokens",
	},
	// Bare overflow statements seen from smaller endpoints: "context length
	// exceeds 4096 tokens".
	{
		re:     regexp.MustCompile(`context length exceeds (\d+)`),
		sample: "request failed: context length exceeds 4096 tokens",
	},
}

// parseRetryAfter parses a Retry-After header value, which per RFC 7231 is either
// an integer number of seconds or an HTTP-date. Returns 0 when absent, negative,
// or unparseable.
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}
