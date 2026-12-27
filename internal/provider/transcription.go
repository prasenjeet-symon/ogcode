package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Audio transcription (the analyze_audio STT engine) rides an optional
// interface beside StreamChat, the house pattern for CatalogRefresher: only
// providers whose endpoint exposes POST /audio/transcriptions implement it.
// *OpenAIProvider is that provider in v1 — it fronts OpenAI itself and every
// OpenAI-compatible vendor/custom endpoint, so one implementation covers
// them all. Anthropic does not implement it; the audio pipeline names the
// fix when transcription is the only engine left.

// TranscriptionMaxBytes is the transcription endpoint's file-size ceiling
// (25 MB on OpenAI's API): a normalized clip past it must be chunked before
// upload, never sent whole to earn a 413. Hosts that accept more simply get
// smaller uploads.
const TranscriptionMaxBytes = 25 << 20

// DefaultTranscriptionModel is the id sent first when a caller names none:
// the current replacement for the deprecated whisper-1/gpt-4o-transcribe
// family (removal announced for 2027-02-26). An endpoint that does not serve
// it answers 404 naming the model, and the pipeline surfaces that rather
// than silently retrying on a legacy id.
const DefaultTranscriptionModel = "gpt-transcribe"

// TranscriptionProbeFilename is the multipart filename the STT probe
// uploads its tiny silent WAV under. The name is deliberately unlike any
// real clip a user might send, so an endpoint (or a log) that echoes the
// filename can never be mistaken for a genuine transcription request.
const TranscriptionProbeFilename = "__ogcode_probe__.wav"

// AudioTranscriptionRequest is one clip on its way to a Transcriber.
type AudioTranscriptionRequest struct {
	// File is the clip's bytes, already normalized/chunked by the caller.
	File []byte
	// Filename closes the multipart part; its extension is how most
	// endpoints infer the container.
	Filename string
	// Model is the transcription model id; empty means the provider's
	// default (see DefaultTranscriptionModel).
	Model string
	// Language pins the spoken language as an ISO 639-1 code; empty lets
	// the endpoint detect it.
	Language string
	// WordTimestamps asks the endpoint for word-level timing
	// (timestamp_granularities[]=word beside verbose_json). Only the
	// legacy whisper-1-class endpoints honour it; a model that rejects
	// the granularity is retried once without it (see
	// OpenAIProvider.TranscribeAudio), and the result then carries only
	// segments.
	WordTimestamps bool
}

// AudioTranscriptionSegment is one timestamped span of a verbose_json reply.
type AudioTranscriptionSegment struct {
	Start float64 // seconds, relative to the clip that was sent
	End   float64
	Text  string
}

// AudioTranscriptionWord is one word (or token) verbose_json's word
// granularity reports, timed in seconds relative to the clip sent.
type AudioTranscriptionWord struct {
	Word  string
	Start float64
	End   float64
}

// AudioTranscription is what a Transcriber heard in one clip.
type AudioTranscription struct {
	Text     string
	Language string // detected (or echoed pinned) language code
	Duration float64
	Segments []AudioTranscriptionSegment
	// Words is the word-level timing when WordTimestamps was asked for
	// and the endpoint returned it; empty otherwise.
	Words []AudioTranscriptionWord
}

// Transcriber is implemented by providers that can transcribe an audio clip
// to text on their endpoint, without a chat round trip.
type Transcriber interface {
	TranscribeAudio(ctx context.Context, req AudioTranscriptionRequest) (AudioTranscription, error)
}

// Transcribes reports whether p can transcribe audio on its endpoint.
func Transcribes(p Provider) bool {
	return AsTranscriber(p) != nil
}

// AsTranscriber returns p as a Transcriber, or nil when it is not one.
// Like AudioCapable it unwraps an embedding wrapper, so a provider wrapped
// for tests or routing still answers for the endpoint it fronts.
func AsTranscriber(p Provider) Transcriber {
	if p == nil {
		return nil
	}
	if t, ok := p.(Transcriber); ok && t != nil {
		return t
	}
	if u, ok := p.(interface{ Unwrap() Provider }); ok {
		return AsTranscriber(u.Unwrap())
	}
	return nil
}

// TranscriptionProber is implemented by Transcribers whose endpoint can be
// asked, cheaply and definitively, whether it serves a transcription model
// at all — one tiny silent clip instead of a real file's 404.
type TranscriptionProber interface {
	// ProbeTranscription reports whether the endpoint serves model: ok is
	// the verdict, definitive says the answer settles it (200, or a
	// model/endpoint-not-found refusal), and err carries an inconclusive
	// failure (auth, rate limit, network) worth retrying later and never
	// caching.
	ProbeTranscription(ctx context.Context, model string) (ok, definitive bool, err error)
}

// AsTranscriptionProber returns p as a TranscriptionProber, or nil when it
// is not one. Like AsTranscriber it unwraps an embedding wrapper, so a
// provider wrapped for tests or routing still answers for the endpoint it
// fronts.
func AsTranscriptionProber(p Provider) TranscriptionProber {
	if p == nil {
		return nil
	}
	if t, ok := p.(TranscriptionProber); ok && t != nil {
		return t
	}
	if u, ok := p.(interface{ Unwrap() Provider }); ok {
		return AsTranscriptionProber(u.Unwrap())
	}
	return nil
}

// TranscriptionModelsOn returns the transcription model ids providerID
// serves: the known ids (TranscriptionModels) this provider's endpoint is
// believed to serve. A provider that lists ids on /models answers with the
// intersection; one that lists nothing — the common case, since
// transcription ids ride chat listings untyped — answers with the known set,
// because the endpoint is the same POST /audio/transcriptions either way
// and a 404 there names the model. Empty when the provider is unknown or not
// a Transcriber. An id with a cached definitive not-ok verdict for this
// provider (see SetTranscriptionEndpointOK) is excluded — the endpoint
// already answered that it does not serve it, and offering it again would
// only earn the same 404 on a real file. The ids are chat-picker-invisible
// by construction: no provider listing includes them.
func (r *Registry) TranscriptionModelsOn(providerID string) []string {
	if r == nil {
		return nil
	}
	p := r.Get(providerID)
	if p == nil || !Transcribes(p) {
		return nil
	}
	listed := map[string]bool{}
	for _, m := range p.Models() {
		listed[strings.ToLower(m.ID)] = true
	}
	var out []string
	for _, m := range TranscriptionModels {
		// A cached definitive not-ok (the probe asked and the endpoint said
		// no) excludes the id for THIS provider only; an ok verdict or no
		// verdict at all leaves today's answer unchanged.
		if ok, known := r.TranscriptionEndpointOK(providerID, m.ID); known && !ok {
			continue
		}
		// The endpoint is the same POST /audio/transcriptions either way: a
		// listing that names some transcription ids answers with those, a
		// listing that names none (the common case — the ids ride chat
		// listings untyped, or not at all) answers with the known set, and
		// a picked id the endpoint does not serve 404s naming the model.
		if len(listed) == 0 || !hasAnyTranscription(listed) || listed[strings.ToLower(m.ID)] {
			out = append(out, m.ID)
		}
	}
	return out
}

// transcriptionKey keys a definitive transcription-endpoint verdict by
// provider and model. Both halves are trimmed (a stray space in a stored
// preference row must not split one verdict into two entries) but NOT
// case-folded: model ids are case-sensitive on the wire, and every other
// registry key (overrideKey) keeps the exact spelling too — folding here
// alone would merge ids the endpoint treats as distinct.
func transcriptionKey(providerID, model string) string {
	return overrideKey(strings.TrimSpace(model), strings.TrimSpace(providerID))
}

// TranscriptionEndpointOK reports the cached DEFINITIVE verdict for
// (providerID, model): ok says the endpoint serves that transcription
// model, known says a definitive verdict exists at all. Inconclusive probe
// results are never cached, so unknown is the common answer until a probe
// settles it.
func (r *Registry) TranscriptionEndpointOK(providerID, model string) (ok, known bool) {
	if r == nil || strings.TrimSpace(model) == "" {
		return false, false
	}
	r.sttMu.RLock()
	defer r.sttMu.RUnlock()
	ok, known = r.sttVerdicts[transcriptionKey(providerID, model)]
	return ok, known
}

// SetTranscriptionEndpointOK records a definitive transcription-endpoint
// verdict for (providerID, model). Callers cache only definitive probe
// outcomes (see ProbeTranscription); an inconclusive result must leave any
// prior verdict — or its absence — untouched.
func (r *Registry) SetTranscriptionEndpointOK(providerID, model string, ok bool) {
	if r == nil || strings.TrimSpace(model) == "" {
		return
	}
	r.sttMu.Lock()
	defer r.sttMu.Unlock()
	if r.sttVerdicts == nil {
		r.sttVerdicts = map[string]bool{}
	}
	r.sttVerdicts[transcriptionKey(providerID, model)] = ok
}

// clearTranscriptionVerdicts forgets every cached endpoint verdict.
// ReplaceProviders calls it: a swapped-in provider set may point the same
// id at a different endpoint or key, and a verdict earned against the old
// endpoint must not exclude models on the new one.
func (r *Registry) clearTranscriptionVerdicts() {
	if r == nil {
		return
	}
	r.sttMu.Lock()
	defer r.sttMu.Unlock()
	r.sttVerdicts = map[string]bool{}
}

// hasAnyTranscription reports whether a lowercased listing names any known
// transcription id.
func hasAnyTranscription(listed map[string]bool) bool {
	for _, m := range TranscriptionModels {
		if listed[strings.ToLower(m.ID)] {
			return true
		}
	}
	return false
}

// FirstTranscriber returns the highest-priority registered provider that
// implements Transcriber, or nil. It is the transcription engine's auto
// default: the first endpoint that can hear a file.
func (r *Registry) FirstTranscriber() Provider {
	if r == nil {
		return nil
	}
	for _, p := range r.orderedSnapshot() {
		if Transcribes(p) {
			return p
		}
	}
	return nil
}

// Transcribers returns every registered provider that can transcribe, in
// the registry's priority order (orderedSnapshot) — the failover list
// behind FirstTranscriber: when the first endpoint 404s a transcription
// model, the pipeline walks on to the next transcriber instead of giving
// up on the file.
func (r *Registry) Transcribers() []Provider {
	if r == nil {
		return nil
	}
	var out []Provider
	for _, p := range r.orderedSnapshot() {
		if Transcribes(p) {
			out = append(out, p)
		}
	}
	return out
}

// AudioCapable reports whether p renders native audio parts on the wire.
// *OpenAIProvider does (input_audio parts); Anthropic refuses them, so the
// pipeline checks here before building a native call. The check unwraps a
// Provider that embeds one (the wire-test wrappers do), by recursing into
// an Unwrap() Provider — a provider added later joins by rendering
// MessageAudio in its own transport.
func AudioCapable(p Provider) bool {
	if p == nil {
		return false
	}
	if _, ok := p.(*OpenAIProvider); ok {
		return true
	}
	if u, ok := p.(interface{ Unwrap() Provider }); ok {
		return AudioCapable(u.Unwrap())
	}
	return false
}

// ImageCapable reports whether p renders image parts on the wire — the image
// counterpart of AudioCapable. The background capability probe gates on it:
// a provider whose transport cannot carry an image part cannot be probed for
// vision support. Only *OpenAIProvider qualifies today (the same reason as
// audio); a later provider joins by rendering MessageImage in its transport.
// Skipping a provider here never loses a verdict — its listing (Ollama's
// /api/show capabilities, Anthropic's catalogued rows) already answers.
func ImageCapable(p Provider) bool {
	if p == nil {
		return false
	}
	if _, ok := p.(*OpenAIProvider); ok {
		return true
	}
	if u, ok := p.(interface{ Unwrap() Provider }); ok {
		return ImageCapable(u.Unwrap())
	}
	return false
}

// ErrNotTranscriber is returned by the audio pipeline's guards through a
// plain error string; this constructor keeps the refusal's shape in one
// place for the settings validation and the pipeline alike.
func ErrNotTranscriber(providerID string) error {
	return fmt.Errorf("provider %q cannot transcribe audio (it does not serve /audio/transcriptions)", providerID)
}

// TranscriptionHTTPError is a non-200 answer from POST
// /audio/transcriptions, returned by TranscribeAudio. The status is
// machine-readable (404/405 and model-not-found 400s mean "this endpoint
// does not serve that model" — see IsTranscriptionNotFound) while Error()
// keeps the long-standing message shape, so existing string checks and
// logs read exactly as they did before the status became a field. Body is
// the bounded endpoint excerpt the message carries; the clip's bytes and
// any transcript text are never part of it.
type TranscriptionHTTPError struct {
	StatusCode int
	ProviderID string
	Model      string
	Body       string
}

func (e *TranscriptionHTTPError) Error() string {
	body := strings.TrimSpace(e.Body)
	if len(body) > streamErrorBodyCap {
		body = body[:streamErrorBodyCap]
	}
	return fmt.Sprintf("transcribe via %s (model %s): endpoint returned %s: %s", e.ProviderID, e.Model, transcriptionStatusText(e.StatusCode), body)
}

// transcriptionStatusText renders a status code the way http.Response's
// Status field does ("404 Not Found"), for error messages built after the
// response is gone.
func transcriptionStatusText(code int) string {
	if text := http.StatusText(code); text != "" {
		return fmt.Sprintf("%d %s", code, text)
	}
	return fmt.Sprintf("%d", code)
}

// IsTranscriptionNotFound reports whether err is a transcription endpoint
// refusing the model outright — a TranscriptionHTTPError with 404/405, or
// a 400 whose body names the model as not found/not existing. That is the
// "try another model or another transcriber" signal; auth, rate-limit and
// server failures are not it and must not retire a model.
func IsTranscriptionNotFound(err error) bool {
	var he *TranscriptionHTTPError
	if !errors.As(err, &he) || he == nil {
		return false
	}
	switch he.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return true
	case http.StatusBadRequest:
		return transcriptionBodyNamesMissingModel(he.Body)
	}
	return false
}

// transcriptionBodyNamesMissingModel reports whether an endpoint error
// body says the requested model does not exist. Kept deliberately simple:
// the body names a missing model ("model not found", "the model does not
// exist"), which is how the OpenAI-compatible endpoints phrase it — a
// generic 400 (bad audio, bad format) must not read as a missing model or
// it would retire models the endpoint merely rejected this once.
func transcriptionBodyNamesMissingModel(body string) bool {
	b := strings.ToLower(body)
	if strings.Contains(b, "does not exist") {
		return true
	}
	return strings.Contains(b, "model") && strings.Contains(b, "not found")
}
