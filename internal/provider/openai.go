package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/prasenjeet-symon/ogcode/internal/version"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// OpenAIProvider implements Provider for the OpenAI Chat Completions API.
// Also used for OpenRouter and Ollama (same API format, different base URL).
// When configured for an OpenAI-compatible third party (DeepSeek, Gemini, Groq,
// …) via a custom base URL, the `collection` field tags dynamically-fetched
// models so the UI can group them instead of collapsing them under "openai".
type OpenAIProvider struct {
	id         string
	apiKey     string
	model      string
	baseURL    string
	collection string // grouping label for dynamically-fetched models ("" = none)

	// appID and appSecret, when both set, make this provider assert its
	// first-party identity to the router it calls (the OGX gateway). They are
	// empty for every other endpoint, which leaves its requests unasserted.
	appID     string
	appSecret string

	// cachedModels is the provider's model catalogue: the list last fetched from
	// the endpoint (or seeded from the persisted copy at startup). Models() is a
	// pure read of it and never touches the network. Nil means nothing has been
	// loaded yet, so Models() answers from the compiled-in fallback instead.
	cachedModels []ModelInfo
	modelsMu     sync.Mutex

	// modelExplicit records that `model` came from configuration rather than a
	// guess, so it is never overridden by what the endpoint turns out to serve.
	modelExplicit bool
	// resolvedModel holds a default inferred from the fetched model list
	// (string). Kept separate from `model`, which stays immutable after
	// construction so concurrent readers need no lock.
	resolvedModel atomic.Value
}

// resolveDefaultModel picks the model to use when a request names none, unless
// one was configured explicitly. Preference order: keep the configured value if
// the endpoint actually serves it, else the first enabled model, else the first
// model at all. This is what stops a proxied endpoint — which looks local but
// serves cloud models — from defaulting to a model that does not exist there.
func (p *OpenAIProvider) resolveDefaultModel(list []ModelInfo) {
	if p.modelExplicit || len(list) == 0 {
		return
	}
	for _, m := range list {
		if m.ID == p.model {
			return
		}
	}
	for _, m := range list {
		if m.ActiveByDefault {
			p.resolvedModel.Store(m.ID)
			return
		}
	}
	p.resolvedModel.Store(list[0].ID)
}

// defaultModel returns the model to use when a request does not name one: the
// configured value, or one inferred from the endpoint's actual model list.
func (p *OpenAIProvider) defaultModel() string {
	if v, ok := p.resolvedModel.Load().(string); ok && v != "" {
		return v
	}
	return p.model
}

// NewOpenAIProvider creates an OpenAIProvider from the OPENAI_* env vars.
func NewOpenAIProvider() *OpenAIProvider {
	apiKey := os.Getenv("OPENAI_API_KEY")
	model := os.Getenv("OPENAI_MODEL")
	if model == "" {
		model = "gpt-6-sol"
	}
	baseURL := os.Getenv("OPENAI_BASE_URL")
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	return &OpenAIProvider{id: "openai", apiKey: apiKey, model: model, baseURL: baseURL, collection: collectionFromBaseURL(baseURL)}
}

// xAICollection is the picker grouping the xAI slot's models carry.
const xAICollection = "xAI"

// NewXAIProvider creates an OpenAIProvider for xAI's own API (api.x.ai/v1)
// from the XAI_* env vars. The model defaults to the catalogue's flagship
// (grok-4.7); XAI_MODEL overrides it, XAI_BASE_URL repoints the slot (a
// proxy, say) while the collection stays xAI's.
func NewXAIProvider() *OpenAIProvider {
	apiKey := os.Getenv("XAI_API_KEY")
	model := os.Getenv("XAI_MODEL")
	if model == "" {
		model = "grok-4.7"
	}
	baseURL := os.Getenv("XAI_BASE_URL")
	if baseURL == "" {
		baseURL = "https://api.x.ai/v1"
	}
	coll := collectionFromBaseURL(baseURL)
	if coll == "" {
		coll = xAICollection
	}
	return &OpenAIProvider{id: XAIProviderID, apiKey: apiKey, model: model, baseURL: baseURL, collection: coll}
}

// NewOpenRouterProvider creates an OpenAI-compatible provider for OpenRouter.
func NewOpenRouterProvider() *OpenAIProvider {
	apiKey := os.Getenv("OPENROUTER_API_KEY")
	model := os.Getenv("OPENROUTER_MODEL")
	if model == "" {
		model = "anthropic/claude-sonnet-5"
	}
	return &OpenAIProvider{
		id:      "openrouter",
		apiKey:  apiKey,
		model:   model,
		baseURL: "https://openrouter.ai/api/v1",
	}
}

// NewOllamaProvider creates an OpenAI-compatible provider for Ollama.
// When OLLAMA_BASE_URL points to a cloud endpoint (not localhost), the model
// list is fetched dynamically from /v1/models. For local Ollama, a static
// fallback list is used.
func NewOllamaProvider() *OpenAIProvider {
	baseURL := os.Getenv("OLLAMA_BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:11434/v1"
	}
	apiKey := os.Getenv("OLLAMA_API_KEY")
	model := os.Getenv("OLLAMA_MODEL")
	explicit := model != ""
	if model == "" {
		// A placeholder only. This guess is frequently wrong — a proxied
		// endpoint looks local but serves cloud models — so Models() replaces
		// it with something the endpoint actually reports.
		if isCloudURL(baseURL) {
			model = "qwen3-coder-next"
		} else {
			model = "qwen3"
		}
	}
	return &OpenAIProvider{
		id:            "ollama",
		apiKey:        apiKey,
		model:         model,
		baseURL:       baseURL,
		modelExplicit: explicit,
	}
}

func (p *OpenAIProvider) ID() string { return p.id }

// BaseURL returns the API base URL the provider is configured to use. Exposed
// so callers can compare endpoints without reaching into the unexported field
// directly.
func (p *OpenAIProvider) BaseURL() string { return p.baseURL }

// SetCatalog seeds the in-memory catalogue from a persisted copy, so Models()
// answers with the last known list immediately on startup instead of waiting for
// a fetch that has not run yet. An empty list is ignored — it must never wipe a
// live catalogue a refresh has already installed.
func (p *OpenAIProvider) SetCatalog(models []ModelInfo) {
	if len(models) == 0 {
		return
	}
	p.storeCatalog(models)
}

// RefreshCatalog fetches the endpoint's live model list, installs it as the
// cached catalogue, and returns it so the caller can persist it. It is the ONLY
// path that talks to the network for models — Models() never does.
//
// A nil return means "no live catalogue": the fetch failed, or this provider has
// a compiled-in list that needs no fetch. The cached catalogue is left untouched
// in that case, so a transient failure never wipes a good list — Models() falls
// back to the compiled-in one. A non-nil (possibly empty) return is a real
// answer to persist, including an empty plan that grants nothing.
func (p *OpenAIProvider) RefreshCatalog(ctx context.Context) []ModelInfo {
	switch p.id {
	case "openrouter":
		// Fetch all live models; mark the curated subset active by default.
		fetched := p.fetchDynamicModels(ctx)
		if len(fetched) == 0 {
			return nil
		}
		for i := range fetched {
			fetched[i].ActiveByDefault = openRouterActiveDefaults[fetched[i].ID]
		}
		p.storeCatalog(fetched)
		return fetched

	case "ollama":
		// The instance's own /v1/models reports exactly what it serves:
		// locally pulled models, or a cloud endpoint's own list. Nothing is
		// merged in from outside, so a model absent from the endpoint is
		// absent from the picker.
		fetched := p.fetchDynamicModels(ctx)
		if len(fetched) == 0 {
			return nil
		}
		for i := range fetched {
			// Local: the user pulled these deliberately, so enable them.
			// A cloud endpoint returns a long list — curate instead.
			fetched[i].ActiveByDefault = !isCloudURL(p.baseURL)
		}
		// A local daemon describes its own models, cloud ones included: which
		// of them think, and at what levels.
		if !isCloudURL(p.baseURL) {
			ollamaShowFill(ctx, ollamaNativeBase(p.baseURL)+"/api/show", fetched,
				func(m ModelInfo) string { return m.ID }, p.setChatHeaders, false, true)
		}
		p.storeCatalog(fetched)
		return fetched

	case OGXProviderID, OpenCodeProviderID, OpenCodeZenProviderID:
		// The gateway's catalogue is the plan: it reports exactly what the
		// account can reach. Everything it lists is what the user paid for, so
		// all of it starts enabled, and there is no static fallback — an empty
		// or failed fetch means no models, not a guess at what might work.
		fetched := p.fetchDynamicModels(ctx)
		if fetched == nil {
			return nil // failed: keep the last known plan
		}
		for i := range fetched {
			fetched[i].ActiveByDefault = true
		}
		p.storeCatalog(fetched)
		return fetched

	default: // openai and every named slot built on it
		// A named slot (a vendor tab, a custom endpoint) has no compiled-in
		// list of its own: its endpoint is authoritative, local or cloud, and
		// the fetch is the only way its real models ever appear. The builtin
		// openai provider fetches only when the base URL points elsewhere
		// (e.g. DeepSeek, Gemini, Groq — OpenAI-compatible providers
		// configured via a custom OPENAI_BASE_URL): the canonical
		// api.openai.com endpoint has a compiled-in catalogue and fetches
		// nothing.
		if p.id != "openai" || (isCloudURL(p.baseURL) && p.baseURL != "https://api.openai.com/v1") {
			fetched := p.fetchDynamicModels(ctx)
			if len(fetched) > 0 {
				p.storeCatalog(fetched)
				return fetched
			}
		}
		return nil
	}
}

// RefreshCatalogDirect fetches the endpoint's /v1/models listing through the
// same path RefreshCatalog uses — the provider's auth headers and the full
// model parse, the reported context window included — without the openai
// slot's cloud-URL gate. A loopback base URL is not necessarily a local mock:
// pointed at a local proxy in front of a cloud endpoint (the benchmark's wire
// recorder) that listing is the only place the endpoint's real model facts
// come from. Returns nil when the fetch fails or lists nothing.
func (p *OpenAIProvider) RefreshCatalogDirect(ctx context.Context) []ModelInfo {
	fetched := p.fetchDynamicModels(ctx)
	if len(fetched) == 0 {
		return nil
	}
	p.storeCatalog(fetched)
	return fetched
}

// storeCatalog installs list as the cached catalogue and re-resolves the
// default model from it. The list is not copied: it is freshly built by the
// caller and owned by the provider from here on.
func (p *OpenAIProvider) storeCatalog(list []ModelInfo) {
	p.modelsMu.Lock()
	p.cachedModels = list
	p.resolveDefaultModel(list)
	p.modelsMu.Unlock()
}

// RunsLocally reports whether modelID runs on this machine: any model a local
// Ollama instance serves, except its ":cloud" / "-cloud" tags, which the
// instance forwards to ollama.com (see cloudModelID).
func (p *OpenAIProvider) RunsLocally(modelID string) bool {
	if p.id != "ollama" || isCloudURL(p.baseURL) {
		return false
	}
	id := strings.ToLower(modelID)
	return !strings.HasSuffix(id, ollamaCloudTag) && !strings.HasSuffix(id, ollamaCloudSuffix)
}

// isCloudOllama returns true if the base URL points to a remote/cloud endpoint
// (i.e. not localhost or a local network address).
func isCloudURL(baseURL string) bool {
	u := strings.ToLower(baseURL)
	if strings.Contains(u, "localhost") || strings.Contains(u, "127.0.0.1") || strings.Contains(u, "0.0.0.0") {
		return false
	}
	if strings.Contains(u, "://10.") || strings.Contains(u, "://192.168.") || strings.Contains(u, "://172.16.") || strings.Contains(u, "://172.17.") || strings.Contains(u, "://172.18.") || strings.Contains(u, "://172.19.") || strings.Contains(u, "://172.20.") || strings.Contains(u, "://172.21.") || strings.Contains(u, "://172.22.") || strings.Contains(u, "://172.23.") || strings.Contains(u, "://172.24.") || strings.Contains(u, "://172.25.") || strings.Contains(u, "://172.26.") || strings.Contains(u, "://172.27.") || strings.Contains(u, "://172.28.") || strings.Contains(u, "://172.29.") || strings.Contains(u, "://172.30.") || strings.Contains(u, "://172.31.") {
		return false
	}
	return true
}

// oaiModelsResponse is the response from GET /v1/models (OpenAI-compatible).
type oaiModelsResponse struct {
	Data []oaiModelEntry `json:"data"`
}

// oaiXAICapabilities is xAI's per-model capabilities object on GET
// /v1/models: the reasoning_effort values the model accepts and its
// default (docs.grok.com openapi.json, ModelCapabilities; verified
// 2026-12-10). Absent on models that do not reason.
type oaiXAICapabilities struct {
	ReasoningEffort        []string `json:"reasoning_effort"`
	DefaultReasoningEffort string   `json:"default_reasoning_effort"`
}

type oaiModelEntry struct {
	ID      string `json:"id"`
	Name    string `json:"name"` // populated by OpenRouter and the OpenCode gateways, empty for Ollama
	Object  string `json:"object"`
	OwnedBy string `json:"owned_by"`
	// Type is the OpenCode gateways' model kind: chat, decision, embedding,
	// image, video, realtime, transcription. Only chat models are offered —
	// decision and embedding calls never carry x-opencode-session and ride a
	// different endpoint.
	Type string `json:"type,omitempty"`
	// OpenCodeCost is the gateway's own metered price, in USD per 1M tokens —
	// what the account actually pays, unlike the vendor's catalogue price.
	OpenCodeCost *oaiOpenCodeCost `json:"cost,omitempty"`
	// OpenCodeLimit is the gateway's context envelope: {"context": N, ...}.
	OpenCodeLimit *oaiOpenCodeLimit `json:"limit,omitempty"`
	// OpenCodeModalities carries what the model reads at the listing's top
	// level: {"input": ["text", "image/jpeg", ...]}. An image input there
	// marks vision in the picker.
	OpenCodeModalities *oaiOpenCodeModalities `json:"modalities,omitempty"`
	// Capabilities is kept for shape tolerance; the gateway nests
	// tool/reasoning flags here, not modalities. The same JSON field carries
	// xAI's effort capabilities (oaiXAICapabilities), so one field serves
	// both shapes: the gateway's flags stay undecoded, xAI's are read.
	Capabilities *oaiXAICapabilities `json:"capabilities,omitempty"`
	// ContextLength is populated by OpenRouter's /models (and any other
	// OpenAI-compatible endpoint that mirrors the field); Ollama leaves it out.
	// Parsed leniently below — some mirrors send it as a string — and 0 means
	// "endpoint did not report one"; the caller must not guess.
	ContextLength any `json:"context_length,omitempty"`
	// Pricing is OpenRouter's per-token USD price; nil where an endpoint sends
	// none (OpenAI, DeepSeek, Ollama).
	Pricing *oaiModelPricing `json:"pricing,omitempty"`
	// Reasoning is OpenRouter's per-model reasoning metadata: the effort levels
	// it takes, its default, whether reasoning can be turned off. Absent for a
	// model that does not reason, and on every other endpoint.
	Reasoning *oaiModelReasoning `json:"reasoning,omitempty"`
	// xAI prices a /v1/models row in USD cents per 100M tokens, integer
	// fields beside the listing (docs.grok.com openapi.json, Model).
	// prompt_image_token_price > 0 marks an image-input (vision) model;
	// image_price > 0 marks a per-image generation model, never a chat
	// model, so such rows are not offered.
	PromptTextTokenPrice       any `json:"prompt_text_token_price,omitempty"`
	CachedPromptTextTokenPrice any `json:"cached_prompt_text_token_price,omitempty"`
	// CachedPromptTextTokenPriceLong is xAI's long-context cached-input rate
	// (0 falls back to the standard cached rate, per the listing docs).
	CachedPromptTextTokenPriceLong any `json:"cached_prompt_text_token_price_long_context,omitempty"`
	// InputModalities is xAI's /v1/language-models input list (["text",
	// "image"]). The /v1/models listing ogcode fetches does not carry it, but
	// a mirror that does is believed over the name hint.
	InputModalities              []string `json:"input_modalities,omitempty"`
	PromptImageTokenPrice        any      `json:"prompt_image_token_price,omitempty"`
	CompletionTextTokenPrice     any      `json:"completion_text_token_price,omitempty"`
	ImagePrice                   any      `json:"image_price,omitempty"`
	LongContextThreshold         any      `json:"long_context_threshold,omitempty"`
	PromptTextTokenPriceLong     any      `json:"prompt_text_token_price_long_context,omitempty"`
	CompletionTextTokenPriceLong any      `json:"completion_text_token_price_long_context,omitempty"`
}

// oaiModelReasoning is the reasoning object of an OpenRouter model listing.
type oaiModelReasoning struct {
	// SupportedEfforts lists the levels, highest first. JSON null means every
	// level is taken; a missing field, that the model only switches reasoning on
	// or off.
	SupportedEfforts json.RawMessage `json:"supported_efforts"`
	DefaultEffort    string          `json:"default_effort"`
	DefaultEnabled   *bool           `json:"default_enabled"`
	// Mandatory marks a model that always reasons: "none", or turning it off,
	// is a 400.
	Mandatory bool `json:"mandatory"`
}

// openRouterEfforts translates a listing's reasoning object into the levels a
// session may pick, lowest first, and the default. A model with fewer than two
// levels offers no choice and gets none.
func openRouterEfforts(r *oaiModelReasoning) (levels []string, def string) {
	if r == nil {
		return nil, ""
	}
	switch raw := strings.TrimSpace(string(r.SupportedEfforts)); raw {
	case "":
		// No levels: the switch is the only control, and a model that must
		// reason has none.
		if !r.Mandatory {
			levels = []string{EffortNone, EffortOn}
		}
	case "null":
		levels = []string{EffortNone, EffortLow, EffortMedium, EffortHigh}
	default:
		var listed []string
		if err := json.Unmarshal(r.SupportedEfforts, &listed); err != nil {
			return nil, ""
		}
		for _, l := range listed {
			if l != EffortOn && IsEffort(l) && !slices.Contains(levels, l) {
				levels = append(levels, l)
			}
		}
	}
	if r.Mandatory {
		levels = slices.DeleteFunc(levels, func(l string) bool { return l == EffortNone })
	}
	slices.SortFunc(levels, func(a, b string) int {
		return slices.Index(effortOrder, a) - slices.Index(effortOrder, b)
	})
	if len(levels) < 2 {
		return nil, ""
	}
	switch {
	case slices.Contains(levels, r.DefaultEffort):
		def = r.DefaultEffort
	case r.DefaultEnabled != nil && *r.DefaultEnabled && slices.Contains(levels, EffortOn):
		def = EffortOn
	case r.DefaultEnabled != nil && !*r.DefaultEnabled && slices.Contains(levels, EffortNone):
		def = EffortNone
	}
	return levels, def
}

// oaiModelPricing holds per-token prices as OpenRouter sends them: decimal
// strings ("0.000003"), with "-1" for a router whose price depends on the
// model it picks.
type oaiModelPricing struct {
	Prompt     any `json:"prompt"`
	Completion any `json:"completion"`
	// Cached-input prices, where the endpoint publishes them: OpenRouter and
	// the OGX gateway both send these ("-1" or absent = unknown). Without
	// them a self-metered gateway's cache-read rate would be dropped and the
	// biller would guess 0.1x the input price instead.
	InputCacheRead  any `json:"input_cache_read,omitempty"`
	InputCacheWrite any `json:"input_cache_write,omitempty"`
}

// oaiOpenCodeCost mirrors the gateway's cost object: {"text": {"input":
// {"price": N, "cache": {"read": N}}, "output": {"price": N}}}.
type oaiOpenCodeCost struct {
	Text *oaiOpenCodeCostText `json:"text,omitempty"`
}

type oaiOpenCodeCostText struct {
	Input  *oaiOpenCodeCostPrice `json:"input,omitempty"`
	Output *oaiOpenCodeCostPrice `json:"output,omitempty"`
}

type oaiOpenCodeCostPrice struct {
	Price any `json:"price,omitempty"`
	Cache *struct {
		Read any `json:"read,omitempty"`
	} `json:"cache,omitempty"`
}

// oaiOpenCodeLimit mirrors the gateway's limit object: {"context": N,
// "output": N, ...}. Only the context length is read; the output ceiling is
// left to the endpoint's own default.
type oaiOpenCodeLimit struct {
	Context any `json:"context,omitempty"`
}

// oaiOpenCodeModalities mirrors the gateway's top-level modalities object.
type oaiOpenCodeModalities struct {
	Input []string `json:"input,omitempty"`
}

// oaiOpenCodeCapabilities was kept for shape tolerance; superseded by
// oaiXAICapabilities, which now decodes the capabilities field.
type oaiOpenCodeCapabilities struct {
	Raw map[string]any `json:"-"`
}

var _ = oaiOpenCodeCapabilities{}

// ocPricePerM reads the gateway's own metered price, already quoted in USD
// per 1M tokens (unlike OpenRouter's per-token strings, which oaiPricePerM
// scales up). Anything non-positive or unparsable is 0 — unknown, never
// guessed.
func ocPricePerM(v any) float64 {
	switch n := v.(type) {
	case float64:
		if n > 0 && !math.IsInf(n, 0) {
			return math.Round(n*1e6) / 1e6
		}
	case float32:
		if f := float64(n); f > 0 && !math.IsInf(f, 0) {
			return math.Round(f*1e6) / 1e6
		}
	case int:
		if n > 0 {
			return float64(n)
		}
	case int64:
		if n > 0 {
			return float64(n)
		}
	case json.Number:
		if f, err := n.Float64(); err == nil && f > 0 && !math.IsInf(f, 0) {
			return math.Round(f*1e6) / 1e6
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil && f > 0 && !math.IsInf(f, 0) {
			return math.Round(f*1e6) / 1e6
		}
	}
	return 0
}

// oaiPricePerM converts a models-list per-token price to per million tokens.
// Anything unparsable, negative or zero is 0 — unknown, never guessed — and the
// result is rounded to a millionth of a dollar so "0.000003" reads back as
// exactly 3, not 2.9999999999999996.
func oaiPricePerM(v any) float64 {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case string:
		p, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err != nil {
			return 0
		}
		f = p
	default:
		return 0
	}
	if !(f > 0) || math.IsInf(f, 0) {
		return 0
	}
	return math.Round(f*1e12) / 1e6
}

// isXAIEndpoint reports whether the base URL points at xAI's own API
// (api.x.ai). xAI is a vendor of its own models, so — like DeepSeek or
// Groq — only its own models are trusted with its effort ladder, its
// reasoning_content echo and its listing prices.
func isXAIEndpoint(baseURL string) bool {
	return strings.Contains(strings.ToLower(baseURL), "api.x.ai")
}

// xaiPricePerM converts an xAI /v1/models price — USD cents per 100M
// tokens, as an integer tick count (e.g. 12500 = $1.25/1M) — to USD per
// 1M tokens. Anything non-positive or unparsable is 0 (unknown).
func xaiPricePerM(v any) float64 {
	f := oaiContextFloat(v)
	if !(f > 0) || math.IsInf(f, 0) {
		return 0
	}
	return f / 10000
}

// oaiContextFloat reads a JSON number (or its string spelling) leniently.
func oaiContextFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f
	}
	return 0
}

// oaiContextWindow coerces a models-list context_length into an int. OpenRouter
// sends a JSON number; some OpenAI-compatible mirrors send it as a string.
// Anything non-positive or unparsable is 0 — unknown, never guessed.
func oaiContextWindow(v any) int {
	switch n := v.(type) {
	case float64:
		if n > 0 && n <= float64(int(^uint(0)>>1)) {
			return int(n)
		}
	case string:
		s := strings.TrimSpace(n)
		if s != "" {
			if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 && f <= float64(int(^uint(0)>>1)) {
				return int(f)
			}
		}
	}
	return 0
}

// fetchDynamicModels fetches the model list from /v1/models for cloud providers.
// Returns nil if fetching fails (use static fallback). Returns an empty non-nil
// slice if the endpoint returns an empty list (cached to avoid re-fetching).
func (p *OpenAIProvider) fetchDynamicModels(ctx context.Context) []ModelInfo {
	url := strings.TrimRight(p.baseURL, "/") + "/models"

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		slog.Warn("failed to create models request", "provider", p.id, "err", err)
		return nil
	}
	p.setChatHeaders(req)
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: 10 * time.Second, Transport: proxyTransport()}
	resp, err := client.Do(req)
	if err != nil {
		slog.Warn("failed to fetch models from endpoint", "provider", p.id, "url", url, "err", err)
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		slog.Warn("models endpoint returned non-200", "provider", p.id, "status", resp.StatusCode, "body", string(body))
		return nil
	}

	var listResp oaiModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&listResp); err != nil {
		slog.Warn("failed to decode models response", "provider", p.id, "err", err)
		return nil
	}

	var models []ModelInfo
	for _, m := range listResp.Data {
		// The gateways list every kind they serve (chat, decision, embedding,
		// image, ...). Only chat models take the session header and ride the
		// completions endpoint below — the rest are never offered. Endpoints
		// without the field (everyone else) list chat models only.
		// xAI lists its image/video generation models beside the chat ones
		// (image_price > 0, no token prices); they ride other endpoints and
		// are never offered as chat models.
		if xaiPricePerM(m.ImagePrice) > 0 && xaiPricePerM(m.PromptTextTokenPrice) == 0 && xaiPricePerM(m.CompletionTextTokenPrice) == 0 {
			continue
		}
		if m.Type != "" && !strings.EqualFold(m.Type, "chat") {
			continue
		}
		// A transcription id is not a chat model even when an endpoint lists
		// it untyped beside the chat ones (OpenAI's /v1/models does): keep it
		// out of the chat picker — the server surfaces it separately, marked
		// Transcription, for the audio settings picker.
		if IsTranscriptionModel(m.ID) {
			continue
		}
		name := m.Name
		if name == "" && p.id != OGXProviderID && p.id != OpenCodeProviderID && p.id != OpenCodeZenProviderID {
			// Some endpoints (a local Ollama, say) report no human name,
			// only an id. Prefer the catalogue's curated name when we
			// recognise the id, so the model shows up as "DeepSeek V4.1
			// Flash" rather than "deepseek-v4.1-flash". OGX is skipped:
			// its gateway sends its own name for each model
			// ("DeepSeek V4.1 Flash" for "ogx-deepseek-v4.1-flash"), and
			// when it sends none the raw id is what its own listing calls
			// the model.
			if cm, ok := LookupCatalogModel(m.ID); ok {
				name = cm.Name
			}
		}
		if name == "" {
			name = m.ID
		}
		images := modelNameSuggestsVision(m.ID)
		// xAI prices image input tokens only on models that read images
		// (prompt_image_token_price > 0); a text-only model's is 0. On xAI's
		// own endpoint that figure — or the catalogue's explicit text-only
		// Grok rows — is authoritative, so the name hint ("grok-4" matches
		// every Grok) never promotes a text-only model to vision there. Off
		// xAI the hint stands, as it does for every other endpoint.
		if isXAIEndpoint(p.baseURL) {
			images = false
			if cm, ok := LookupCatalogModel(m.ID); ok && isCataloguedTextOnlyGrok(cm) {
				images = false
			} else if xaiPricePerM(m.PromptImageTokenPrice) > 0 {
				images = true
			} else if cm, ok := LookupCatalogModel(m.ID); ok && cm.SupportsImages {
				images = true
			}
			for _, mod := range m.InputModalities {
				if strings.EqualFold(strings.TrimSpace(mod), "image") {
					images = true
					break
				}
			}
		} else if xaiPricePerM(m.PromptImageTokenPrice) > 0 {
			images = true
		}
		// The gateway's modalities name what the model reads; an image input
		// there means vision even when the id hints at nothing.
		if mods := m.OpenCodeModalities; mods != nil {
			for _, in := range mods.Input {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(in)), "image/") {
					images = true
					break
				}
			}
		}
		// The gateway reports the window inside `limit.context`, not
		// `context_length` — prefer it where present.
		window := oaiContextWindow(m.ContextLength)
		if m.OpenCodeLimit != nil {
			if w := oaiContextWindow(m.OpenCodeLimit.Context); w > 0 {
				window = w
			}
		}
		info := ModelInfo{
			ID:             m.ID,
			Name:           name,
			ProviderID:     p.id,
			SupportsImages: images,
			// Audio support off a fetched listing is a catalogue fact or a
			// gateway modality ("audio/..."), never a name hint: promoting by
			// substring would offer audio parts a model then refuses.
			SupportsAudio: func() bool {
				if cm, ok := LookupCatalogModel(m.ID); ok && cm.SupportsAudio {
					return true
				}
				if mods := m.OpenCodeModalities; mods != nil {
					for _, in := range mods.Input {
						if strings.HasPrefix(strings.ToLower(strings.TrimSpace(in)), "audio/") {
							return true
						}
					}
				}
				return false
			}(),
			Collection: p.collection,
			// Only an endpoint-reported length is stored; 0 stays 0 so callers
			// keep treating the window as unknown rather than guessing.
			ContextWindow: window,
		}
		// The gateways publish prices in their own `cost` shape, already in USD
		// per 1M tokens (unlike OpenRouter's per-token strings). Where the
		// gateway publishes its own rate that is the bill — the catalogue's
		// first-party price is only a comparison yardstick (see
		// meteredByOwnListing). When the gateway publishes no usable rate, the
		// listing's own per-token price (when one is present) still quotes.
		if oc := m.OpenCodeCost; oc != nil && oc.Text != nil {
			if oc.Text.Input != nil {
				info.InputPricePerM = ocPricePerM(oc.Text.Input.Price)
				if oc.Text.Input.Cache != nil {
					info.CacheReadPricePerM = ocPricePerM(oc.Text.Input.Cache.Read)
				}
			}
			if oc.Text.Output != nil {
				info.OutputPricePerM = ocPricePerM(oc.Text.Output.Price)
			}
		}
		// xAI's own listing prices (cents per 100M tokens), short- and
		// long-context alike: ModelPrice.Cost applies the long tier whole-
		// request once the prompt reaches the threshold (xAI's docs: "Token
		// count at or above which the long context prices apply"; a 0 long
		// rate falls back to the standard rate for that side).
		if isXAIEndpoint(p.baseURL) {
			if v := xaiPricePerM(m.PromptTextTokenPrice); v > 0 {
				info.InputPricePerM = v
			}
			if v := xaiPricePerM(m.CompletionTextTokenPrice); v > 0 {
				info.OutputPricePerM = v
			}
			if v := xaiPricePerM(m.CachedPromptTextTokenPrice); v > 0 {
				info.CacheReadPricePerM = v
			}
			if th := int(oaiContextFloat(m.LongContextThreshold)); th > 0 {
				info.LongContextThreshold = th
				info.InputPricePerMLong = xaiPricePerM(m.PromptTextTokenPriceLong)
				info.OutputPricePerMLong = xaiPricePerM(m.CompletionTextTokenPriceLong)
				info.CacheReadPricePerMLong = xaiPricePerM(m.CachedPromptTextTokenPriceLong)
			}
		}
		if info.InputPricePerM == 0 && info.OutputPricePerM == 0 && m.Pricing != nil {
			info.InputPricePerM = oaiPricePerM(m.Pricing.Prompt)
			info.OutputPricePerM = oaiPricePerM(m.Pricing.Completion)
			info.CacheReadPricePerM = oaiPricePerM(m.Pricing.InputCacheRead)
			info.CacheWritePricePerM = oaiPricePerM(m.Pricing.InputCacheWrite)
		}
		info.Efforts, info.DefaultEffort = openRouterEfforts(m.Reasoning)
		// xAI's per-model ladder, straight from its listing: the values the
		// model accepts, lowest first (capabilities.reasoning_effort).
		if isXAIEndpoint(p.baseURL) && m.Capabilities != nil {
			info.Efforts, info.DefaultEffort = xaiEfforts(m.Capabilities)
		}
		models = append(models, info)
	}
	slog.Info("dynamically fetched models from endpoint", "provider", p.id, "count", len(models))
	// Ensure we return a non-nil (possibly empty) slice so the caller can cache it.
	if models == nil {
		models = []ModelInfo{}
	}
	return models
}

// openRouterActiveDefaults is the curated subset that starts enabled: the
// current generation of the catalogued families (see models_catalog.go).
// All other live-fetched OpenRouter models are fetched but disabled until the user enables them.
var openRouterActiveDefaults = map[string]bool{
	"anthropic/claude-sonnet-5":    true,
	"anthropic/claude-opus-5.5":    true,
	"anthropic/claude-haiku-4.5":   true,
	"openai/gpt-6-sol":             true,
	"google/gemini-3.8-flash":      true,
	"deepseek/deepseek-v4.1-flash": true,
	"z-ai/glm-5.3":                 true,
	"moonshotai/kimi-k3":           true,
}

// openRouterStaticCatalog is the compiled-in fallback used when the endpoint
// cannot be reached (or has not been reached yet). Every entry starts enabled,
// since it is the curated list the user sees on a fresh install.
var openRouterStaticCatalog = []ModelInfo{
	{ID: "anthropic/claude-sonnet-5", Name: "Anthropic: Claude Sonnet 5", ProviderID: "openrouter", ActiveByDefault: true, SupportsImages: true},
	{ID: "anthropic/claude-opus-5.5", Name: "Anthropic: Claude Opus 5.5", ProviderID: "openrouter", ActiveByDefault: true, SupportsImages: true},
	{ID: "anthropic/claude-haiku-4.5", Name: "Anthropic: Claude Haiku 4.5", ProviderID: "openrouter", ActiveByDefault: true, SupportsImages: true},
	{ID: "openai/gpt-6-sol", Name: "OpenAI: GPT-6 Sol", ProviderID: "openrouter", ActiveByDefault: true, SupportsImages: true},
	{ID: "google/gemini-3.8-flash", Name: "Google: Gemini 3.8 Flash", ProviderID: "openrouter", ActiveByDefault: true, SupportsImages: true, SupportsAudio: true},
	{ID: "deepseek/deepseek-v4.1-flash", Name: "DeepSeek: DeepSeek V4.1 Flash", ProviderID: "openrouter", ActiveByDefault: true, SupportsImages: true},
	{ID: "z-ai/glm-5.3", Name: "Z.ai: GLM 5.3", ProviderID: "openrouter", ActiveByDefault: true},
	{ID: "moonshotai/kimi-k3", Name: "MoonshotAI: Kimi K3", ProviderID: "openrouter", ActiveByDefault: true, SupportsImages: true},
	{ID: "qwen/qwen3.8-27b", Name: "Qwen: Qwen3.8 27B", ProviderID: "openrouter", ActiveByDefault: false, SupportsImages: true},
}

// visionModelHints are substrings of model IDs from known multimodal families.
// Used to infer image support for dynamically-fetched models (OpenRouter/Ollama)
// that carry no capability metadata. Conservative by design — unknown models
// stay text-only.
var visionModelHints = []string{
	"gpt-4o", "gpt-4.1", "gpt-5", "o1", "o3", "o4",
	"claude", "gemini", "grok-vision", "pixtral", "grok-4", "grok-imagine",
	"llava", "bakllava", "moondream", "minicpm-v",
	"-vision", "vision-", "qwen2-vl", "qwen2.5-vl", "llama-3.2-11b", "llama-3.2-90b",
}

// modelNameSuggestsVision reports whether a model ID looks like a multimodal model.
func modelNameSuggestsVision(modelID string) bool {
	id := strings.ToLower(modelID)
	for _, hint := range visionModelHints {
		if strings.Contains(id, hint) {
			return true
		}
	}
	return false
}

// Models returns the provider's model catalogue. It is a PURE READ: it never
// touches the network. The catalogue is populated by RefreshCatalog (the
// background refresh) or SetCatalog (the persisted copy seeded at startup), and
// callers get whatever is currently known — the compiled-in fallback until the
// first refresh lands.
//
// This used to fetch synchronously behind a sync.Once, which made every read
// block on a 10s network call — the source of the UI freeze. Nothing on a read
// path may block on a fetch now.
func (p *OpenAIProvider) Models() []ModelInfo {
	p.modelsMu.Lock()
	cached := p.cachedModels
	p.modelsMu.Unlock()

	list := cached
	if len(list) == 0 {
		list = p.staticFallback()
	}

	// Copy before stamping Default. The compiled-in fallbacks are package-level
	// slices shared by every provider instance, so mutating one in place would
	// both race and leak one provider's default onto another; the cached list is
	// the provider's own but is re-stamped on every read, so it must not be
	// edited either.
	out := make([]ModelInfo, len(list))
	copy(out, list)

	def := p.defaultModel()
	for i := range out {
		out[i].Default = out[i].ID == def
	}
	return out
}

// staticFallback returns the compiled-in list for this provider, used before any
// catalogue has been fetched or seeded. It is the same catalogue RefreshCatalog
// leaves in place on a failed fetch, so a cold start and a failed refresh show
// the user the same thing. Ollama and OGX deliberately have none: each lists
// only what its own account actually serves, and a guess at what might work is
// worse than an empty list.
func (p *OpenAIProvider) staticFallback() []ModelInfo {
	switch p.id {
	case XAIProviderID:
		return xaiCatalog()
	case "openrouter":
		return openRouterStaticCatalog
	case "ollama":
		// Show only what the endpoint actually serves. A cold start before the
		// first fetch shows nothing rather than a guess at the catalogue.
		return nil
	case OGXProviderID, OpenCodeProviderID, OpenCodeZenProviderID:
		return nil
	case "openai":
		return openAICatalog()
	}
	// A config-declared model (a custom provider entry with `model`) is a
	// promise the configuration made: serve it from the first read, before
	// any refresh has run, in place of the endpoint list the fetch will
	// replace it with. resolveDefaultModel already keeps such a declared
	// model as the default afterwards, so the row stays the default.
	if p.modelExplicit && p.model != "" {
		return []ModelInfo{{
			ID:              p.model,
			Name:            p.model,
			ProviderID:      p.id,
			Collection:      p.collection,
			ActiveByDefault: true,
		}}
	}
	return nil
}

// xaiCatalog renders the compiled-in Grok list for the xAI slot (and for a
// vendor tab pointed at api.x.ai, whose id is the same): every XGrokModels
// row, with the slot's own provider id and collection. Rows carry their
// catalogue prices, windows, long tiers and effort ladders, so the picker is
// useful — and prices are quotable — before the first fetch lands. The fetch
// replaces this wholesale whenever the endpoint answers.
func xaiCatalog() []ModelInfo {
	list := make([]ModelInfo, 0, len(XGrokModels))
	for _, m := range XGrokModels {
		list = append(list, ModelInfo{
			ID:                      m.ID,
			Name:                    m.Name,
			ProviderID:              XAIProviderID,
			ActiveByDefault:         m.ActiveByDefault,
			InputPricePerM:          m.InputPricePerM,
			OutputPricePerM:         m.OutputPricePerM,
			CacheReadPricePerM:      m.CacheReadPricePerM,
			CacheWritePricePerM:     m.CacheWritePricePerM,
			SupportsImages:          m.SupportsImages,
			SupportsAudio:           m.SupportsAudio,
			ContextWindow:           m.ContextWindow,
			MaxOutputTokens:         m.MaxOutputTokens,
			LongContextThreshold:    m.LongContextThreshold,
			InputPricePerMLong:      m.InputPricePerMLong,
			OutputPricePerMLong:     m.OutputPricePerMLong,
			CacheReadPricePerMLong:  m.CacheReadPricePerMLong,
			CacheWritePricePerMLong: m.CacheWritePricePerMLong,
			Efforts:                 m.Efforts,
			DefaultEffort:           m.DefaultEffort,
		})
	}
	return list
}

// openAICatalog renders the compiled-in OpenAI model list, minus the models
// whose tool calling needs the Responses API: every agent request carries
// tools over Chat Completions, so offering one would only offer a failure.
func openAICatalog() []ModelInfo {
	models := openAICatalogList()
	list := make([]ModelInfo, 0, len(models))
	for _, m := range models {
		if m.ResponsesOnly {
			continue
		}
		list = append(list, ModelInfo{
			ID:                      m.ID,
			Name:                    m.Name,
			ProviderID:              "openai",
			ActiveByDefault:         m.ActiveByDefault,
			InputPricePerM:          m.InputPricePerM,
			OutputPricePerM:         m.OutputPricePerM,
			CacheReadPricePerM:      m.CacheReadPricePerM,
			CacheWritePricePerM:     m.CacheWritePricePerM,
			LongContextThreshold:    m.LongContextThreshold,
			InputPricePerMLong:      m.InputPricePerMLong,
			OutputPricePerMLong:     m.OutputPricePerMLong,
			CacheReadPricePerMLong:  m.CacheReadPricePerMLong,
			CacheWritePricePerMLong: m.CacheWritePricePerMLong,
			SupportsImages:          m.SupportsImages,
			SupportsAudio:           m.SupportsAudio,
			ContextWindow:           m.ContextWindow,
			MaxOutputTokens:         m.MaxOutputTokens,
		})
	}
	return list
}

var openAICatalogMemo = catalogMemo{build: func() catalogIndex {
	return newCatalogIndex(openAICatalogList())
}}

// openAICatalogModel looks up an OpenAI model's catalogued facts under any of
// its spellings — a dated snapshot, a proxy's "openai/gpt-6-sol". Only OpenAI
// entries answer, so another vendor's model on a compatible endpoint keeps the
// request exactly as the caller built it.
func openAICatalogModel(id string) (CatalogModel, bool) {
	return openAICatalogMemo.lookup(id)
}

// shapeForOpenAIModel fits a Chat Completions request to what a catalogued
// OpenAI model accepts:
//
//   - max_completion_tokens replaces max_tokens, which the reasoning models
//     reject and OpenAI has deprecated for the rest. It bounds reasoning and
//     answer together.
//   - reasoning_effort "none" goes with tools to a model that takes tools on
//     Chat Completions only with reasoning off (GPT-5.4 and later). Otherwise a
//     call that did not ask for thinking gets the model's lowest effort, so a
//     utility call's small budget is not spent on reasoning it did not want.
//   - temperature is dropped whenever the model will reason, since a reasoning
//     model rejects it.
func shapeForOpenAIModel(body *oaiRequest, thinking bool) {
	m, ok := openAICatalogModel(body.Model)
	if !ok {
		return
	}
	body.MaxCompletionTokens, body.MaxTokens = body.MaxTokens, 0
	if m.EffortFloor == "" {
		return
	}
	switch {
	case len(body.Tools) > 0 && m.ToolsNeedNoReasoning:
		body.ReasoningEffort = "none"
	case !thinking:
		body.ReasoningEffort = m.EffortFloor
	}
	if body.ReasoningEffort != "none" {
		body.Temperature = 0
	}
}

// collectionFromBaseURL infers a grouping label from an OpenAI-compatible base
// URL so dynamically-fetched models can be grouped in the UI. Returns "" when
// the URL is the canonical OpenAI endpoint (no grouping needed).
//
// The web app mirrors this in collectionForBaseURL (web/src/lib/providers.ts),
// and every endpoint preset it offers must be a host recognised here.
func collectionFromBaseURL(baseURL string) string {
	u := strings.ToLower(baseURL)
	// OpenCode's Console gateways serve both lanes from one inference host, so
	// the lane path — not the host — names the collection: Go (the
	// subscription lane) and Zen (pay-as-you-go) group apart in the picker.
	if strings.Contains(u, "opencode.ai/inference/go") {
		return "Go"
	}
	if strings.Contains(u, "opencode.ai/inference") {
		return "Zen"
	}
	switch {
	case strings.Contains(u, "generativelanguage.googleapis.com"):
		return "Gemini"
	case strings.Contains(u, "deepseek.com"):
		return "DeepSeek"
	case strings.Contains(u, "groq.com"):
		return "Groq"
	case strings.Contains(u, "openrouter.ai"):
		return "OpenRouter"
	case strings.Contains(u, "cerebras.ai"):
		return "Cerebras"
	case strings.Contains(u, "sambanova"):
		return "SambaNova"
	case strings.Contains(u, "models.inference.ai.azure.com"):
		// GitHub Models was retired on 2026-07-30 and this host no longer
		// resolves, so nothing is fetched from it and it is no longer a preset.
		// It stays so this and the web mirror agree on the name of a slot that
		// is still saved against it.
		return "GitHub Models"
	case strings.Contains(u, "integrate.api.nvidia.com"):
		return "NVIDIA"
	case strings.Contains(u, "together.xyz"):
		return "Together"
	case strings.Contains(u, "mistral.ai"):
		return "Mistral"
	case strings.Contains(u, "ollama.com"):
		return "Ollama Cloud"
	case strings.Contains(u, "api.x.ai"):
		return "xAI"
	}
	return ""
}

// CollectionForBaseURL exposes collectionFromBaseURL to callers outside the
// package — the DB-driven vendor slots want the same grouping label this
// package would derive for an endpoint, so the models they register carry the
// name the URL implies rather than a second spelling of it.
func CollectionForBaseURL(baseURL string) string {
	return collectionFromBaseURL(baseURL)
}

// Prompt caching on this code path is two unrelated problems, because one
// struct serves every OpenAI-compatible endpoint.
//
// OpenAI caches automatically and needs no breakpoints, but its cache lives
// behind a pool of machines and routes by prefix hash; prompt_cache_key is the
// documented way to keep one conversation landing on the node that already
// holds its prefix. Without it, hit rate sags exactly when the service is busy.
//
// OpenRouter is a passthrough. For its OpenAI and Gemini models caching is
// automatic and there is nothing to do — but for its Anthropic models it
// forwards cache_control and invents nothing, so a request with no breakpoints
// gets NO caching at all. That is the default configuration: OpenRouter's
// default model here is anthropic/claude-sonnet-4.6 and three Claude models are
// active by default, so the untouched setup was paying full price for roughly
// 7.8k tokens of tools plus system on every step of every turn.
//
// Ollama gets the key too, matched by provider id rather than URL: its traffic
// rides addresses that name no vendor — the local daemon on :11434, or a relay
// such as the multi-account router on :8090 — so the URL says nothing. Ollama's
// decoder ignores unknown fields (its OpenAI compatibility layer is a
// non-strict Go decoder, end-to-end through the router included), and a relay
// between ogcode and ollama.com can read the key as a ready-made session
// identity for cache-preserving account affinity, instead of inventing one.
//
// Everything else is gated on the endpoint rather than sent everywhere. This
// struct also serves Groq, DeepSeek, Cerebras, SambaNova and anything a user
// points a base URL at; an unknown top-level field or an unexpected
// content-part shape is a 400 on a strict server, and breaking a request to
// save tokens is a bad trade.
//
// OGX is matched by id and by its gateway hostname. The field is not about
// caching there at all: OG Lab's gateway records prompt_cache_key as the
// session identity it attributes token spend to, so omitting it would leave the
// plan's usage unattributed rather than uncached.

// SessionHeaderName is the session identity the OpenCode gateways require on
// every chat request: a stable id for the conversation, so the gateway can
// optimize routing and prompt caching. Without it the account's calls count
// against restrictive anonymous limits. Decision and embedding requests never
// carry it (see openai.go: only StreamChat stamps it).
const SessionHeaderName = "x-opencode-session"

// isOpenCode reports whether this provider reaches an OpenCode gateway
// (Go or Zen), by id or by its inference hostname — a custom
// OpenAI-compatible slot can point straight at one.
func (p *OpenAIProvider) isOpenCode() bool {
	if p.id == OpenCodeProviderID || p.id == OpenCodeZenProviderID {
		return true
	}
	u := strings.ToLower(p.baseURL)
	return strings.Contains(u, "opencode.ai/inference")
}

// SessionHeaderCarrier reports whether this provider stamps the session
// identity header on chat requests. Callers skip session-scoped work (or
// fail closed) when the session id is missing on a carrier.
func SessionHeaderCarrier(p Provider) bool {
	c, ok := p.(interface{ isOpenCode() bool })
	return ok && c.isOpenCode()
}

// OpenCodeUserAgent is the client identity ogcode presents to the gateways.
// The vendor requires a product UA rather than a generic SDK or HTTP-library
// name for abuse monitoring. Version is appended at send time.
const OpenCodeUserAgent = "ogcode"

// sendsPromptCacheKey reports whether this endpoint understands
// prompt_cache_key. OpenRouter is included: it accepts the field for its
// OpenAI-backed models and ignores it elsewhere. Ollama is included by id (any
// base URL) and by its cloud hostname, for a custom slot pointed straight at
// ollama.com. OGX is included by id and by its gateway hostname, where the
// field is the session identity rather than a cache hint. The OpenCode lanes
// are included the same way: the gateway reads the field as the session
// identity for routing and prompt caching.
func (p *OpenAIProvider) sendsPromptCacheKey() bool {
	if p.id == "ollama" || p.id == OGXProviderID || p.isOpenCode() {
		return true
	}
	u := strings.ToLower(p.baseURL)
	return strings.Contains(u, "api.openai.com") ||
		strings.Contains(u, "api.x.ai") ||
		strings.Contains(u, "openrouter.ai") ||
		strings.Contains(u, "ollama.com") ||
		strings.Contains(u, "ogx.ogcode.in") ||
		strings.Contains(u, "opencode.ai/inference")
}

// sendsParallelToolCalls reports whether this endpoint documents
// parallel_tool_calls — the request-side switch that lets one assistant turn
// carry the several tool calls it wants run at once. A strict server that does
// not list the field answers 400 on it, so it goes only to the hosts that
// document it: OpenAI itself, and the OpenAI-compatible hosts known to
// forward it.
func (p *OpenAIProvider) sendsParallelToolCalls() bool {
	if p.id == "openai" {
		return true
	}
	u := strings.ToLower(p.baseURL)
	return strings.Contains(u, "api.openai.com") ||
		strings.Contains(u, "api.x.ai") ||
		strings.Contains(u, "openrouter.ai")
}

// sendsJSONResponseFormat reports whether this host accepts
// response_format:{type:"json_object"}. The OpenAI API and the compatible hosts
// below document it; local Ollama ignores an unknown field harmlessly. OGX is
// left out on purpose — it routes to a model chosen per request, so json_object
// support cannot be assumed there, and the tolerant parser covers it instead.
func (p *OpenAIProvider) sendsJSONResponseFormat() bool {
	if p.id == "openai" || p.id == "ollama" {
		return true
	}
	u := strings.ToLower(p.baseURL)
	return strings.Contains(u, "api.openai.com") ||
		strings.Contains(u, "api.x.ai") ||
		strings.Contains(u, "openrouter.ai") ||
		strings.Contains(u, "ollama.com") ||
		strings.Contains(u, "api.deepseek.com") ||
		strings.Contains(u, "api.groq.com") ||
		strings.Contains(u, "generativelanguage.googleapis.com")
}

// needsExplicitCacheBreakpoints reports whether this request must carry
// Anthropic-style cache_control markers to be cached at all: an Anthropic model
// reached through OpenRouter's passthrough.
func (p *OpenAIProvider) needsExplicitCacheBreakpoints(model string) bool {
	return p.isOpenRouter() && strings.HasPrefix(strings.ToLower(model), "anthropic/")
}

// cachedTextPart renders one string as a content part carrying a cache
// breakpoint, in the shape OpenRouter forwards to Anthropic.
func cachedTextPart(text string) map[string]any {
	return map[string]any{
		"type":          "text",
		"text":          text,
		"cache_control": map[string]any{"type": "ephemeral"},
	}
}

// systemMessageFor builds the system message, with a cache breakpoint when the
// endpoint needs one.
//
// The breakpoint goes at the end of entry [0] — the session-static base — and
// never later. Entries [1:] are the per-turn tail (viewport, index status, the
// date, the skill list, a compaction summary), so a breakpoint past them would
// be invalidated by the very content it was meant to protect. This mirrors what
// the Anthropic provider does with the same entries.
func systemMessageFor(system []string, breakpoints bool) (oaiMessage, bool) {
	if len(system) == 0 {
		return oaiMessage{}, false
	}
	if !breakpoints {
		return oaiMessage{Role: "system", Content: strings.Join(system, "\n\n")}, true
	}
	parts := []any{cachedTextPart(system[0])}
	if rest := strings.Join(system[1:], "\n\n"); rest != "" {
		parts = append(parts, map[string]any{"type": "text", "text": rest})
	}
	return oaiMessage{Role: "system", Content: parts}, true
}

// attachOAIMessageBreakpoint marks the conversation prefix so a turn's history
// is cached across its steps, not just the tools and system block.
//
// It walks back to the last user or assistant message carrying plain string
// content. A tool-result message is skipped deliberately: it is the last message
// on most steps of an agent loop, and its content maps to an Anthropic
// tool_result block whose part shape is not the one this marker belongs on.
// Stopping at the message before it still caches nearly all of the history and
// cannot produce a request the passthrough rejects.
func attachOAIMessageBreakpoint(messages []oaiMessage) {
	for i := len(messages) - 1; i >= 0; i-- {
		m := &messages[i]
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		if m.ToolCallID != "" {
			continue
		}
		text, ok := m.Content.(string)
		if !ok || text == "" {
			continue
		}
		m.Content = []any{cachedTextPart(text)}
		return
	}
}

// streamRetryBases is the schedule pre-stream retries wait on: how long to
// hold before re-sending a request that never produced a stream. The
// OpenAI-compatible and Anthropic providers draw from the same schedule, so a
// 429 on either endpoint waits the same way. Three re-sends is the whole
// budget — the agent loop above retries exhausted responses too, and the user
// is watching.
var streamRetryBases = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}

// streamRetryMaxBackoff caps a single pre-stream wait, so a server-provided
// Retry-After (which can be large) can never stall a turn for minutes. It
// mirrors the agent loop's own cap (maxRetryBackoff in internal/agent/loop.go).
const streamRetryMaxBackoff = 120 * time.Second

// streamErrorBodyCap bounds how much of a non-200 response body is read into
// the APIError: enough for the provider's message and every classifier, without
// persisting a large body into session.db. It mirrors the gateway probe's bound
// (ogx.go).
const streamErrorBodyCap = 4 << 10

// streamRetryBackoff returns how long to wait before re-sending a streaming
// request for attempt (0-based). A server-provided Retry-After wins over the
// fixed schedule — the server knows its rate-limit window — clamped to
// streamRetryMaxBackoff, and jittered upward by up to 20% so agents sharing a
// limit do not wake together. The fixed schedule uses equal jitter (~50%): half
// the wait is fixed and the other half is uniform in [0, base/2].
func streamRetryBackoff(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		// The server named its window. Waking before it ends only buys another
		// refusal, so jitter goes on top of the hint, never under it.
		base := min(retryAfter, streamRetryMaxBackoff)
		return base + time.Duration(rand.Int64N(int64(base)/5+1))
	}
	if attempt < 0 {
		attempt = 0
	}
	if attempt >= len(streamRetryBases) {
		attempt = len(streamRetryBases) - 1
	}
	base := streamRetryBases[attempt]
	half := int64(base) / 2
	if half <= 0 {
		return base
	}
	return time.Duration(half + rand.Int64N(half+1))
}

// isTransientTransportError reports whether a request that never got a
// response is worth re-sending: the connection died, not the request. A
// malformed request or an auth failure never surfaces as one of these. A reset
// can still land after the endpoint accepted the request, so a re-send may be
// billed twice; that is the price of papering over a blipped path, which is why
// a header timeout (the request is demonstrably being served) is excluded.
func isTransientTransportError(err error) bool {
	if err == nil || IsHeaderTimeout(err) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	for _, errno := range []syscall.Errno{
		syscall.ECONNRESET, syscall.ECONNABORTED, syscall.ECONNREFUSED,
		syscall.EPIPE, syscall.ETIMEDOUT,
		syscall.EHOSTUNREACH, syscall.EHOSTDOWN,
		syscall.ENETUNREACH, syscall.ENETDOWN, syscall.ENETRESET,
	} {
		if errors.Is(err, errno) {
			return true
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}

// streamRetryDecision reports whether a streaming response with a non-200
// status is worth re-sending, with the server's Retry-After hint when it sent
// one. Transient is what APIError.IsTransient says: 429 (rate limited) and
// 529/5xx (overloaded or broken) — but never a spent free allowance or a
// context-window overflow — plus the legacy "failed to read request body" 400
// some cloud endpoints answer when they drop a request before reading it. The
// body is read and restored, so the APIError built below still carries it.
func streamRetryDecision(providerID string, resp *http.Response) (bool, time.Duration) {
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, streamErrorBodyCap))
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	if apiErr := NewAPIError(providerID, resp, string(bodyBytes)); apiErr.IsTransient() {
		return true, apiErr.RetryAfter
	}
	if resp.StatusCode == http.StatusBadRequest &&
		strings.Contains(string(bodyBytes), "failed to read request body") {
		return true, 0
	}
	return false, 0
}

// refusesEffort reports whether a response is a 400 whose body names an effort
// field or level as unsupported, so StreamChat can resend the request without
// one (see clearEffort). The body is read and restored, so the error path below
// still carries it — the same contract as streamRetryDecision.
func refusesEffort(resp *http.Response) bool {
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, streamErrorBodyCap))
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	return IsUnsupportedEffortMessage(string(bodyBytes))
}

func (p *OpenAIProvider) StreamChat(ctx context.Context, req StreamRequest) (<-chan StreamEvent, error) {
	model := req.Model
	if model == "" {
		model = p.defaultModel()
	}

	explicitBreakpoints := p.needsExplicitCacheBreakpoints(model)

	messages := make([]oaiMessage, 0, len(req.Messages)+len(req.System))
	if sysMsg, ok := systemMessageFor(req.System, explicitBreakpoints); ok {
		messages = append(messages, sysMsg)
	}
	// OpenAI-compatible APIs reject images inside a tool result. Buffer any
	// images attached to tool results and emit them as a follow-up user message
	// once all of the turn's consecutive tool messages have been appended.
	var pendingImages []MessageImage
	// Every image part on the wire, in order, so an over-limit body can shed the
	// oldest frames instead of failing the turn (see dropOldestImage).
	var wireImages []wireImage
	flushImages := func() {
		if len(pendingImages) == 0 {
			return
		}
		parts := []any{map[string]any{
			"type": "text",
			"text": "Rendered image(s) for the preceding tool result:",
		}}
		at := len(messages)
		for _, img := range pendingImages {
			wireImages = append(wireImages, wireImage{message: at, part: len(parts), tool: true, bytes: len(img.Data)})
			parts = append(parts, imageURLPart(img))
		}
		messages = append(messages, oaiMessage{Role: "user", Content: parts})
		pendingImages = nil
	}

	echo := p.reasoningEcho()
	for _, m := range req.Messages {
		// A non-tool message ends the run of tool results; flush buffered images first.
		if m.ToolCallID == "" {
			flushImages()
		}
		msg := oaiMessage{Role: m.Role}
		if m.Role == "assistant" {
			echo.write(&msg, m.ReasoningText)
		}
		if m.ToolCallID != "" {
			// Tool result message: role=tool, content=output, tool_call_id, name
			msg.ToolCallID = m.ToolCallID
			msg.Name = m.Name
			var content any
			if err := json.Unmarshal(m.Content, &content); err != nil {
				content = string(m.Content)
			}
			msg.Content = content
			if len(m.Images) > 0 {
				pendingImages = append(pendingImages, m.Images...)
			}
		} else if len(m.ToolCalls) > 0 {
			// Assistant message with tool calls
			msg.ToolCalls = m.ToolCalls
			if len(m.Content) > 0 {
				var content any
				if err := json.Unmarshal(m.Content, &content); err != nil {
					msg.Content = string(m.Content)
				} else {
					msg.Content = content
				}
			} else {
				// OpenAI requires content to be null (not omitted) when only tool calls
				msg.Content = nil
			}
		} else if len(m.Images) > 0 || len(m.Audio) > 0 {
			// Plain message with image and/or audio attachments (a capability
			// probe, a user-supplied image, a native analyze_audio clip):
			// content is an array of text + image_url + input_audio parts.
			// Audio parts are recorded in wireImages like image parts: an
			// over-limit body can shed them under the same newest-first rule,
			// never silently — dropImageAt replaces the part in place either
			// way, and the omission note names the gateway limit not the
			// media kind, so it reads true for a shed clip too.
			var text string
			json.Unmarshal(m.Content, &text)
			parts := []any{}
			if text != "" {
				parts = append(parts, map[string]any{"type": "text", "text": text})
			}
			at := len(messages)
			for _, img := range m.Images {
				wireImages = append(wireImages, wireImage{message: at, part: len(parts), bytes: len(img.Data)})
				parts = append(parts, imageURLPart(img))
			}
			for _, clip := range m.Audio {
				wireImages = append(wireImages, wireImage{message: at, part: len(parts), bytes: len(clip.Data)})
				parts = append(parts, audioURLPart(clip))
			}
			msg.Content = parts
		} else {
			var content any
			if err := json.Unmarshal(m.Content, &content); err != nil {
				content = string(m.Content)
			}
			msg.Content = content
		}
		messages = append(messages, msg)
	}
	// Flush any images from a trailing run of tool results (e.g. the current turn).
	flushImages()

	if explicitBreakpoints {
		attachOAIMessageBreakpoint(messages)
	}

	tools := make([]oaiTool, 0, len(req.Tools))
	toolNames := make(map[string]bool, len(req.Tools))
	for _, t := range req.Tools {
		tools = append(tools, oaiTool{
			Type: "function",
			Function: oaiFunction{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  t.Parameters,
			},
		})
		toolNames[t.Name] = true
	}

	body := oaiRequest{
		Model:       model,
		Messages:    messages,
		Tools:       tools,
		Stream:      true,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
	}
	if p.id == "openai" {
		shapeForOpenAIModel(&body, req.Thinking)
	}
	// The session's chosen effort, in this host's own terms. After the shaping
	// above, so a level the user picked replaces the model's default — and never
	// the "none" a tool step forces on GPT-5.4 and later, which offer no levels.
	p.applyEffort(&body, req)
	// A model that refuses sampling parameters — Kimi's current models, Claude
	// Opus 4.7 and later behind a compatible host — fails the whole request
	// over a temperature it would not have honoured anyway.
	if cm, ok := LookupCatalogModel(model); ok && cm.RejectsSampling {
		body.Temperature = 0
	}
	// JSON mode for the callers that parse the reply as JSON, on the hosts that
	// accept response_format. An unsupported host could 400 the request, so it
	// is gated rather than sent everywhere; where it is not sent, the caller's
	// tolerant parser still handles a stray fence or trailing object.
	if req.JSONResponse && p.sendsJSONResponseFormat() {
		body.ResponseFormat = &oaiResponseFormat{Type: "json_object"}
	}
	if p.sendsPromptCacheKey() {
		body.PromptCacheKey = req.CacheKey
	}
	if p.sendsParallelToolCalls() && len(tools) > 0 {
		enabled := true
		body.ParallelToolCalls = &enabled
	}
	// stream_options.include_usage is supported by OpenAI, OpenRouter, and Ollama (v0.5+).
	// The final chunk will contain a usage object alongside an empty choices array.
	body.StreamOptions = &oaiStreamOptions{IncludeUsage: true}

	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	if err := p.checkBodyFits(len(jsonBody)); err != nil {
		// A body the gateway would refuse is usually one long turn carrying a
		// screenshot per step: browser_screenshot alone adds ~400 KB of base64
		// each time. Keep the newest frames and send what remains rather than
		// failing the turn — the newest frames are the ones this step reasons
		// about, and the note left in their place tells the model what is gone.
		// Keeping a window instead of shedding the minimum is what holds the
		// boundary still from step to step (see shedOldestImages).
		// body.Messages aliases messages, so a shed part reaches the marshal.
		dropped := shedOldestImages(messages, wireImages, ogxShedRetainBytes)
		if jsonBody, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		// Text that fills the cap on its own, or an attachment too large to sit
		// beside the window, can leave the body over it still: shed
		// oldest-first until it fits. This is the path that has no headroom to
		// trade for cache stability, so it stays a last resort.
		for p.overBodyLimit(len(jsonBody)) && dropOldestImage(messages, wireImages) {
			dropped++
			if jsonBody, err = json.Marshal(body); err != nil {
				return nil, fmt.Errorf("marshal request: %w", err)
			}
		}
		if dropped > 0 {
			slog.Warn("shed images to fit the gateway body limit", "provider", p.id, "model", model, "images", dropped, "body_bytes", len(jsonBody))
		}
		if err := p.checkBodyFits(len(jsonBody)); err != nil {
			return nil, err
		}
	}

	url := strings.TrimRight(p.baseURL, "/") + "/chat/completions"
	slog.Info("streaming chat request", "provider", p.id, "model", model, "url", url, "body_bytes", len(jsonBody))

	// Derive a cancellable request context so the idle watchdog in streamEvents
	// can abort a silently-stalled stream. On any early return (before the reader
	// goroutine takes ownership) the deferred guard cancels it so it never leaks.
	reqCtx, reqCancel := context.WithCancel(ctx)
	streamStarted := false
	defer func() {
		if !streamStarted {
			reqCancel()
		}
	}()

	// buildRequest renders the request from the still-in-memory body. A send
	// consumes the body, so every attempt that must reach the wire again — a
	// rate-limit retry, or the fresh-connection retry on a locally rejected
	// write — needs a request of its own.
	task := req.Task
	complexity := req.Complexity
	workload := req.Workload
	// The conversation this request belongs to. The agent loop sets it to the
	// session id; the OpenCode gateways require it on every chat request.
	sessionID := req.CacheKey
	buildRequest := func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(reqCtx, "POST", url, bytes.NewReader(jsonBody))
		if err != nil {
			return nil, err
		}
		req.ContentLength = int64(len(jsonBody))
		p.setChatHeaders(req)
		p.setSessionHeader(req, sessionID)
		setTaskHeader(req, task)
		setComplexityHeader(req, complexity)
		setWorkloadHeader(req, workload)
		return req, nil
	}

	httpReq, err := buildRequest()
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	client := streamHTTPClient

	// Take a place in the process-wide in-flight budget before the first send,
	// and hold it for the whole request. A request made by a background index
	// session waits for room the user's own work leaves; everything else goes
	// ahead of it and never queues behind indexing.
	releaseSlot, err := acquireRequest(reqCtx)
	if err != nil {
		return nil, fmt.Errorf("wait for request slot: %w", err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			releaseSlot()
		}
	}
	// Until a reader goroutine owns the slot, release it on every return: the
	// retry loop and the API-error path below both leave without one.
	defer func() {
		if !streamStarted {
			release()
		}
	}()

	var resp *http.Response
	var attempt int
	effortStripped := false
	for attempt = 0; ; attempt++ {
		var reqErr error
		resp, reqErr = sendStreamingRequest(client, httpReq, buildRequest)
		if reqErr != nil {
			// The request never got a response, so a re-send cannot duplicate
			// work — but only while no stream output exists. This loop runs
			// pre-stream, before any reader goroutine takes ownership of the
			// body, so that guard holds by construction.
			if attempt >= len(streamRetryBases) || !isTransientTransportError(reqErr) {
				return nil, markRetried(fmt.Errorf("send request: %w", reqErr), attempt)
			}
			delay := streamRetryBackoff(attempt, 0)
			slog.Warn("transient transport error, retrying", "provider", p.id, "attempt", attempt+1, "delay", delay, "err", reqErr)
			releaseSlot, err = waitForRetrySlot(reqCtx, release, delay)
			if err != nil {
				return nil, err
			}
			released = false
			httpReq, err = buildRequest()
			if err != nil {
				return nil, fmt.Errorf("create retry request: %w", err)
			}
			continue
		}
		// A host that refuses the effort field — or the level it carries —
		// answers 400 and names it. The level was ogcode's to choose, so drop
		// every effort field, remember the refusal, and send the same request
		// once more instead of failing the turn over a parameter the endpoint
		// would have defaulted anyway. effortStripped bounds it to one resend.
		if resp.StatusCode == http.StatusBadRequest && !effortStripped && refusesEffort(resp) {
			level := clearEffort(&body)
			effortStripped = true
			if level != "" {
				markEffortRejected(p.id, model, level)
			}
			if jsonBody, err = json.Marshal(body); err != nil {
				return nil, fmt.Errorf("marshal request: %w", err)
			}
			resp.Body.Close()
			slog.Warn("refused effort, retrying without it", "provider", p.id, "model", model, "effort", level)
			httpReq, err = buildRequest()
			if err != nil {
				return nil, fmt.Errorf("create retry request: %w", err)
			}
			continue
		}
		// streamRetryDecision reads the body (bounded) and restores it, so the
		// error path below still sees it. Only pre-stream responses are
		// eligible: once the reader goroutine owns a 200 body there is output
		// to lose, and this loop never runs again.
		if resp.StatusCode != http.StatusOK && attempt < len(streamRetryBases) {
			retry, retryAfter := streamRetryDecision(p.id, resp)
			if retry {
				resp.Body.Close()
				delay := streamRetryBackoff(attempt, retryAfter)
				slog.Warn("retrying request", "provider", p.id, "attempt", attempt+1, "status", resp.StatusCode, "delay", delay)
				releaseSlot, err = waitForRetrySlot(reqCtx, release, delay)
				if err != nil {
					return nil, err
				}
				released = false
				httpReq, err = buildRequest()
				if err != nil {
					return nil, fmt.Errorf("create retry request: %w", err)
				}
				continue
			}
		}
		break
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, streamErrorBodyCap))
		resp.Body.Close()
		slog.Error("API error response", "provider", p.id, "status", resp.StatusCode, "body", string(body))
		return nil, markRetried(NewAPIError(p.id, resp, string(body)), attempt)
	}
	slog.Info("stream connected", "provider", p.id, "model", model)

	ch := make(chan StreamEvent, 256)
	// The router names the engine that served the request. Report it first, so a
	// caller that keeps state per response (the Auto-mode risk gate's cache) can
	// see it before any content arrives. Absent from providers that do not send
	// it, in which case no event is emitted at all.
	if engine := reportedEngine(resp.Header.Get(engineHeader)); engine != "" {
		ch <- StreamEvent{Type: EventEngine, Engine: engine}
	}
	streamStarted = true
	// The reservation is released when this body is closed, at the end of the
	// stream rather than at the first byte: the generation still holds the
	// endpoint's attention while the body is being drained.
	go p.streamEvents(&budgetBody{ReadCloser: resp.Body, release: release}, ch, reqCancel, toolNames)
	return ch, nil
}

// engineHeader is the response header a router in front of the provider uses to
// name the engine that served the completion. It rides beside the client
// assertion headers (appassertion.go), which the same gateway reads.
const engineHeader = "X-Ogx-Engine"

// reportedEngine normalises an engine header value into what an EventEngine
// carries: trimmed and lower-cased, so "  CLEF " and "clef" are the same engine
// to a caller that keys on it. "" means nobody reported one; no event is
// emitted then, and a caller keeps whatever fail-safe it has.
func reportedEngine(v string) string {
	return strings.ToLower(strings.TrimSpace(v))
}

// isOGX reports whether this provider reaches OG Lab's gateway, by id or by
// hostname — a custom OpenAI-compatible slot can point straight at it.
func (p *OpenAIProvider) isOGX() bool {
	return p.id == OGXProviderID || strings.Contains(strings.ToLower(p.baseURL), "ogx.ogcode.in")
}

// ogxMaxRequestBytes is the outermost ceiling on an inbound completion body:
// nginx's client_max_body_size 20m on the gateway vhost. The hops underneath
// are the router's 16 MiB read (oglab internal/router/chat.go
// maxChatBodyBytes), which answers a terse 400 for anything above it, and
// nginx's own 413 past 20m. Mirroring the nginx hop keeps the pre-flight
// refusal aligned with what the edge will carry.
const ogxMaxRequestBytes = 20 << 20

// ogxShedRetainBytes is how much of the newest screenshot payload a shed body
// keeps. Prompt caching bills the longest leading run of the request it has
// already seen, so the shed boundary decides how much of each step is billed as
// fresh input: everything from the first rewritten image to the end. The body is
// re-assembled from the session's full history on every step, so a rule that
// sheds only what it must to fit pushes that boundary one frame forward as the
// turn grows — and the boundary is the oldest surviving frame, near the front,
// which leaves nearly the whole turn uncached. Keeping a fixed newest-frames
// window puts the boundary at the tail instead: the uncached remainder is the
// window, not the turn, and it stops growing with the conversation.
//
// 4 MiB is roughly ten browser frames — more history than a step reasons about
// — while keeping the per-step uncached tail small against the 20 MiB body.
const ogxShedRetainBytes = 4 << 20

// OGXBodyLimitMiB names that ceiling in whole MiB, for user-facing text that
// must not restate the number.
func OGXBodyLimitMiB() int { return ogxMaxRequestBytes >> 20 }

// overBodyLimit reports whether a marshalled body is past the gateway's cap.
func (p *OpenAIProvider) overBodyLimit(n int) bool {
	return p.isOGX() && n > ogxMaxRequestBytes
}

// checkBodyFits refuses a marshalled request the gateway would reject for
// size. It says what to do instead of leaving the user with "invalid request
// body", which is all the gateway itself can say.
func (p *OpenAIProvider) checkBodyFits(n int) error {
	if !p.overBodyLimit(n) {
		return nil
	}
	return fmt.Errorf("%w: this request is %.1f MiB, over the gateway's %d MiB limit — older images are already dropped, so start a new session or shorten the conversation",
		ErrRequestTooLarge, float64(n)/(1<<20), OGXBodyLimitMiB())
}

// wireImage locates one image part in the assembled request: the message it
// rides, its index inside that message's content array, whether it is a tool
// result's rendered frame rather than a user attachment, and how many base64
// bytes it carries.
type wireImage struct {
	message int
	part    int
	tool    bool
	dropped bool
	// bytes is the image's base64 payload — the part of the body a window of
	// frames is measured in (see shedOldestImages).
	bytes int
}

// omittedImageNote stands in for a shed image, so the model reads why a frame it
// may still refer to is no longer attached.
func omittedImageNote() string {
	return fmt.Sprintf("(older image omitted: the request exceeded the gateway's %d MiB limit)", OGXBodyLimitMiB())
}

// audioURLPart renders one audio clip as an OpenAI input_audio content
// part — the shape the audio-input chat models document:
// {type:"input_audio", input_audio:{data:<base64>, format:<ext>}}. The
// format is the container extension the endpoint keys on ("wav", "mp3",
// "opus", ...); it is derived from the MIME type when the caller left it
// blank.
func audioURLPart(clip MessageAudio) map[string]any {
	format := strings.ToLower(strings.TrimSpace(clip.Format))
	if format == "" {
		format = audioFormatFromMediaType(clip.MediaType)
	}
	return map[string]any{
		"type": "input_audio",
		"input_audio": map[string]any{
			"data":   clip.Data,
			"format": format,
		},
	}
}

// audioFormatFromMediaType maps a MIME type to the container extension an
// input_audio part names. Unknown types keep their subtype, which is the
// best guess the endpoint gets either way.
func audioFormatFromMediaType(mediaType string) string {
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	mt, _, _ = strings.Cut(mt, ";")
	switch strings.TrimSpace(mt) {
	case "audio/wav", "audio/x-wav", "audio/wave":
		return "wav"
	case "audio/mpeg", "audio/mp3":
		return "mp3"
	case "audio/ogg", "application/ogg":
		return "ogg"
	case "audio/opus":
		return "opus"
	case "audio/mp4", "audio/x-m4a", "audio/m4a":
		return "m4a"
	case "audio/flac", "audio/x-flac":
		return "flac"
	case "audio/aac", "audio/x-aac":
		return "aac"
	}
	if _, sub, ok := strings.Cut(mt, "/"); ok && sub != "" {
		return sub
	}
	return "wav"
}

// imageURLPart renders one image as an OpenAI content part.
func imageURLPart(img MessageImage) map[string]any {
	return map[string]any{
		"type": "image_url",
		"image_url": map[string]any{
			"url": fmt.Sprintf("data:%s;base64,%s", img.MediaType, img.Data),
		},
	}
}

// shedOldestImages keeps the body's newest tool-result frames up to budget
// bytes of base64 and replaces every older frame with omittedImageNote,
// returning how many it shed. User attachments are left alone: they are what
// the turn was asked about, so dropOldestImage sheds them only when the body
// still will not fit.
//
// The window, rather than "shed the minimum that fits", is what makes the shed
// decision STABLE. Session history keeps every screenshot, so the body is
// rebuilt from the full turn on every step: a minimum-to-fit rule moves its
// boundary one frame forward as the turn grows, and because that boundary is
// the oldest surviving frame it sits near the front of the request — where a
// single replaced part invalidates the provider's cached prefix for everything
// after it. A newest-frames window keeps the boundary at the tail, so each step
// re-reads only the window instead of the whole turn.
func shedOldestImages(messages []oaiMessage, images []wireImage, budget int) int {
	shed, kept := 0, 0
	full := false
	for i := len(images) - 1; i >= 0; i-- {
		img := &images[i]
		if img.dropped || !img.tool {
			continue
		}
		// Always keep the newest frame, however large: it is the page the step
		// is looking at. The budget sets how far back the window reaches.
		if !full && (kept == 0 || kept+img.bytes <= budget) {
			kept += img.bytes
			continue
		}
		full = true
		if dropImageAt(messages, img) {
			shed++
		}
	}
	return shed
}

// dropOldestImage sheds one image from the assembled messages — the oldest
// tool-result frame first, and a user attachment only once none is left — and
// reports whether it shed one.
//
// shedOldestImages has already brought the body down to the newest-frames
// window; this covers what the window cannot — text that fills the cap on its
// own, or an attachment too large to sit beside it. The newest frames are the
// ones the current step is reasoning about, so the oldest go first: the same
// choice a person would make scrolling a thread. The part is REPLACED in place,
// not removed, so the part indexes recorded in wireImages stay valid for the
// next call.
func dropOldestImage(messages []oaiMessage, images []wireImage) bool {
	shed := func(toolOnly bool) bool {
		for i := range images {
			img := &images[i]
			if img.dropped || (toolOnly && !img.tool) {
				continue
			}
			if dropImageAt(messages, img) {
				return true
			}
		}
		return false
	}
	return shed(true) || shed(false)
}

// dropImageAt replaces one recorded image part with the omission note and marks
// it dropped. The part is REPLACED in place, not removed, so the part indexes
// recorded in wireImages stay valid for the next call.
func dropImageAt(messages []oaiMessage, img *wireImage) bool {
	img.dropped = true
	if img.message >= len(messages) {
		return false
	}
	parts, ok := messages[img.message].Content.([]any)
	if !ok || img.part >= len(parts) {
		return false
	}
	parts[img.part] = map[string]any{"type": "text", "text": omittedImageNote()}
	return true
}

// isOpenRouter reports whether this provider's endpoint is OpenRouter. The gate
// is the base URL rather than the provider id because OpenRouter is reached
// under two different ids: the user's own "openrouter", and a generic "openai"
// provider pointed at openrouter.ai by custom base URL. Keying on id attributed
// only the first.
func (p *OpenAIProvider) isOpenRouter() bool {
	return strings.Contains(strings.ToLower(p.baseURL), "openrouter.ai")
}

// setChatHeaders applies the headers every /chat/completions request needs. The
// initial attempt and each retry build a fresh *http.Request, so this lives in
// one place to keep those copies from drifting apart.
// setSessionHeader stamps req with the conversation's session identity. The
// OpenCode gateways require it on every chat request; without it the call
// counts against restrictive anonymous limits. Empty leaves the request
// untouched, so utility probes and callers with no session behave as before.
func (p *OpenAIProvider) setSessionHeader(req *http.Request, sessionID string) {
	if sessionID == "" || !p.isOpenCode() {
		return
	}
	req.Header.Set(SessionHeaderName, sessionID)
}

// openCodeUserAgent is the client identity ogcode presents to the OpenCode
// gateways: its own product name and version, never a generic SDK or
// HTTP-library name — the vendor monitors abuse by it.
func openCodeUserAgent() string {
	return "ogcode/" + version.Version
}

// TranscribeAudio posts one clip to {baseURL}/audio/transcriptions as
// multipart/form-data with response_format=verbose_json, and parses the
// text, detected language and segments back — plus words when
// req.WordTimestamps asked for timestamp_granularities[]=word and the
// endpoint returned them. It is the STT engine behind
// analyze_audio: one call per (already chunked) clip, auth and identity
// assertion exactly as a chat call's — setChatHeaders also stamps
// Content-Type: application/json, so the multipart writer's own content
// type is set after it, never before. The clip's bytes and text are never
// logged; a failure names the endpoint status and a bounded body excerpt,
// like the models fetch.
func (p *OpenAIProvider) TranscribeAudio(ctx context.Context, req AudioTranscriptionRequest) (AudioTranscription, error) {
	if len(req.File) == 0 {
		return AudioTranscription{}, fmt.Errorf("transcribe: no audio bytes")
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = DefaultTranscriptionModel
	}
	filename := strings.TrimSpace(req.Filename)
	if filename == "" {
		filename = "audio.wav"
	}

	// withWords asks the endpoint for word-level timing. An endpoint or
	// model that rejects timestamp_granularities[] with a 400 (the newer
	// transcribe models accept only json/text) is retried once without
	// it, so the caller gets a segment-only transcription instead of a
	// failed chunk, and the pipeline falls back to segment timestamps.
	withWords := req.WordTimestamps
	var respBody []byte
	client := &http.Client{Transport: proxyTransport()}
	for attempt := 0; ; attempt++ {
		body, contentType, err := buildTranscriptionBody(filename, req.File, model, req.Language, withWords)
		if err != nil {
			return AudioTranscription{}, fmt.Errorf("transcribe: build upload: %w", err)
		}
		url := strings.TrimRight(p.baseURL, "/") + "/audio/transcriptions"
		httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
		if err != nil {
			return AudioTranscription{}, fmt.Errorf("transcribe: create request: %w", err)
		}
		p.setChatHeaders(httpReq)
		httpReq.Header.Set("Content-Type", contentType)
		httpReq.Header.Set("Accept", "application/json")

		resp, err := client.Do(httpReq)
		if err != nil {
			return AudioTranscription{}, fmt.Errorf("transcribe via %s (model %s): %w", p.id, model, err)
		}
		respBody, err = io.ReadAll(io.LimitReader(resp.Body, streamErrorBodyCap+(1<<20)))
		resp.Body.Close()
		if err != nil {
			return AudioTranscription{}, fmt.Errorf("transcribe via %s (model %s): read response: %w", p.id, model, err)
		}
		if resp.StatusCode == http.StatusOK {
			break
		}
		if withWords && attempt == 0 && resp.StatusCode == http.StatusBadRequest {
			withWords = false
			continue
		}
		excerpt := strings.TrimSpace(string(respBody))
		if len(excerpt) > streamErrorBodyCap {
			excerpt = excerpt[:streamErrorBodyCap]
		}
		return AudioTranscription{}, &TranscriptionHTTPError{StatusCode: resp.StatusCode, ProviderID: p.id, Model: model, Body: excerpt}
	}
	var wire struct {
		Text     string  `json:"text"`
		Language string  `json:"language"`
		Duration float64 `json:"duration"`
		Segments []struct {
			Start float64 `json:"start"`
			End   float64 `json:"end"`
			Text  string  `json:"text"`
		} `json:"segments"`
		Words []struct {
			Word  string  `json:"word"`
			Start float64 `json:"start"`
			End   float64 `json:"end"`
		} `json:"words"`
	}
	if err := json.Unmarshal(respBody, &wire); err != nil {
		return AudioTranscription{}, fmt.Errorf("transcribe via %s (model %s): decode response: %w", p.id, model, err)
	}
	out := AudioTranscription{Text: strings.TrimSpace(wire.Text), Language: strings.TrimSpace(wire.Language), Duration: wire.Duration}
	for _, s := range wire.Segments {
		if text := strings.TrimSpace(s.Text); text != "" {
			out.Segments = append(out.Segments, AudioTranscriptionSegment{Start: s.Start, End: s.End, Text: text})
		}
	}
	for _, w := range wire.Words {
		if word := strings.TrimSpace(w.Word); word != "" {
			out.Words = append(out.Words, AudioTranscriptionWord{Word: word, Start: w.Start, End: w.End})
		}
	}
	return out, nil
}

// buildTranscriptionBody assembles the multipart upload for one
// /audio/transcriptions call: the clip under filename, then the model,
// response_format=verbose_json, the pinned language when set, and
// timestamp_granularities[]=word when word timing was asked for. It
// returns the body bytes and the multipart content type.
func buildTranscriptionBody(filename string, file []byte, model, language string, withWords bool) ([]byte, string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write(file); err != nil {
		return nil, "", err
	}
	fields := map[string]string{
		"model":           model,
		"response_format": "verbose_json",
	}
	if lang := strings.TrimSpace(language); lang != "" {
		fields["language"] = lang
	}
	if withWords {
		fields["timestamp_granularities[]"] = "word"
	}
	for _, k := range []string{"model", "response_format", "language", "timestamp_granularities[]"} {
		if v, ok := fields[k]; ok {
			if err := mw.WriteField(k, v); err != nil {
				return nil, "", err
			}
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), mw.FormDataContentType(), nil
}

// ProbeTranscription asks {baseURL}/audio/transcriptions whether it serves
// model (the arg, or DefaultTranscriptionModel) by uploading a tiny silent
// WAV — the cheapest definitive answer an endpoint can give: 200 means the
// model transcribed (silence transcribes to empty text, which is fine), a
// 404/405 or a 400 naming the model as not found means it will never serve
// that id here, and anything else (401, 429, 5xx, network) is inconclusive
// and must not be cached as a verdict. The clip is generated silence, never
// logged; an inconclusive failure names the status and a bounded body
// excerpt like TranscribeAudio's.
func (p *OpenAIProvider) ProbeTranscription(ctx context.Context, model string) (bool, bool, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		model = DefaultTranscriptionModel
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", TranscriptionProbeFilename)
	if err != nil {
		return false, false, fmt.Errorf("probe transcription via %s (model %s): build upload: %w", p.id, model, err)
	}
	if _, err := part.Write(silentProbeWAV()); err != nil {
		return false, false, fmt.Errorf("probe transcription via %s (model %s): build upload: %w", p.id, model, err)
	}
	if err := mw.WriteField("model", model); err != nil {
		return false, false, fmt.Errorf("probe transcription via %s (model %s): build upload: %w", p.id, model, err)
	}
	if err := mw.WriteField("response_format", "verbose_json"); err != nil {
		return false, false, fmt.Errorf("probe transcription via %s (model %s): build upload: %w", p.id, model, err)
	}
	if err := mw.Close(); err != nil {
		return false, false, fmt.Errorf("probe transcription via %s (model %s): build upload: %w", p.id, model, err)
	}

	url := strings.TrimRight(p.baseURL, "/") + "/audio/transcriptions"
	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body.Bytes()))
	if err != nil {
		return false, false, fmt.Errorf("probe transcription via %s (model %s): create request: %w", p.id, model, err)
	}
	p.setChatHeaders(httpReq)
	httpReq.Header.Set("Content-Type", mw.FormDataContentType())
	httpReq.Header.Set("Accept", "application/json")

	client := &http.Client{Transport: proxyTransport()}
	resp, err := client.Do(httpReq)
	if err != nil {
		return false, false, fmt.Errorf("probe transcription via %s (model %s): %w", p.id, model, err)
	}
	defer resp.Body.Close()
	// Bounded read, only ever classified on — an endpoint's error body is
	// diagnostic text, never transcript content (the probe clip is silent).
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, streamErrorBodyCap+(1<<20)))
	switch {
	case resp.StatusCode == http.StatusOK:
		return true, true, nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
		return false, true, nil
	case resp.StatusCode == http.StatusBadRequest && transcriptionBodyNamesMissingModel(string(respBody)):
		return false, true, nil
	}
	excerpt := strings.TrimSpace(string(respBody))
	if len(excerpt) > streamErrorBodyCap {
		excerpt = excerpt[:streamErrorBodyCap]
	}
	return false, false, fmt.Errorf("probe transcription via %s (model %s): endpoint returned %s: %s", p.id, model, resp.Status, excerpt)
}

// silentProbeWAV builds the ~0.25 s silent 16 kHz mono WAV the
// transcription probe uploads: silence needs no synthesis, transcribes to
// empty text on every endpoint that serves the model, and is far too small
// to trip a size or rate refusal that a real clip would earn.
func silentProbeWAV() []byte {
	const (
		sampleRate = 16000
		frames     = sampleRate / 4 // 0.25 s
		bytesPer   = 2              // 16-bit PCM, mono
		dataBytes  = frames * bytesPer
	)
	var b bytes.Buffer
	// bytes.Buffer writes never fail; their errors are ignored rather than
	// threaded through a helper whose caller has nothing useful to do with
	// one.
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+dataBytes))
	b.WriteString("WAVE")
	b.WriteString("fmt ")
	_ = binary.Write(&b, binary.LittleEndian, uint32(16))                  // fmt chunk size
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))                   // PCM
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))                   // mono
	_ = binary.Write(&b, binary.LittleEndian, uint32(sampleRate))          // sample rate
	_ = binary.Write(&b, binary.LittleEndian, uint32(sampleRate*bytesPer)) // byte rate
	_ = binary.Write(&b, binary.LittleEndian, uint16(bytesPer))            // block align
	_ = binary.Write(&b, binary.LittleEndian, uint16(16))                  // bits per sample
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(dataBytes))
	b.Write(make([]byte, dataBytes)) // silence: every sample zero
	return b.Bytes()
}

func (p *OpenAIProvider) setChatHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	// The gateways require a product UA for abuse monitoring — Go's default
	// would read "Go-http-client/1.1".
	if p.isOpenCode() {
		req.Header.Set("User-Agent", openCodeUserAgent())
	}
	if p.apiKey != "" {
		token := p.apiKey
		if !strings.Contains(token, " ") {
			token = "Bearer " + token
		}
		req.Header.Set("Authorization", token)
	}
	if p.isOpenRouter() {
		// OpenRouter credits an app for its traffic via these headers. Without
		// them the request is anonymous on the dashboard and the leaderboard.
		req.Header.Set("HTTP-Referer", "https://ogcode.in")
		req.Header.Set("X-Title", "ogcode")
	}
	// The gateway refuses an unasserted request once it has been given any
	// app secret, so a provider carrying an identity signs every call.
	signRequestAssertion(req, p.appID, p.appSecret)
}

// idleTimeout is how long this endpoint may go silent before its stream is
// treated as dead. This one Provider type fronts OpenAI, OpenRouter, Ollama and
// any custom OpenAI-compatible endpoint, and they do not behave alike: OpenAI
// streams tool-call arguments incrementally, while Ollama sends the finished
// call in a single frame and says nothing at all until the model stops writing.
// Holding both to the same budget aborts healthy long-file turns on the latter.
func (p *OpenAIProvider) idleTimeout() time.Duration {
	if p.id == "ollama" || isLocalEndpoint(p.baseURL) {
		return resolveIdleTimeout(streamIdleTimeoutBuffered)
	}
	return resolveIdleTimeout(streamIdleTimeout)
}

func (p *OpenAIProvider) streamEvents(body io.ReadCloser, ch chan<- StreamEvent, cancel context.CancelFunc, toolNames map[string]bool) {
	// The order is load-bearing, because deferred calls run last in, first out:
	// cancel, then close the body, and only then close the channel. The consumer
	// wakes on the channel close and may start the next completion immediately;
	// with the body still open its reservation would still be held, and a gateway
	// that caps completions in flight (OGX answers 429 "too many completions in
	// flight") would fail the call that the agent was entitled to make.
	defer close(ch)
	defer body.Close()
	defer cancel()

	// Idle watchdog: if the stream goes silent for streamIdleTimeout, cancel the
	// request context so the blocked read unblocks and the stream ends instead of
	// hanging. It wraps the body so it resets on bytes read off the wire, not on
	// lines handed downstream — see idleWatchdog.
	idle := newIdleWatchdog(body, cancel, p.idleTimeout())
	defer idle.Stop()

	scanner := bufio.NewScanner(idle)
	scanner.Buffer(make([]byte, 0, 64*1024), streamMaxLineBytes)

	// Track active tool calls by index so we can match deltas. lastToolID is the
	// fallback when a provider sends argument deltas without a usable index.
	activeToolCalls := make(map[int]string) // index -> callID
	var lastToolID string

	// Whether this host attaches a per-tool-call extra that must be replayed
	// (Gemini's thought_signature). Captured only then, so other hosts never
	// store a blob they would ignore.
	echoToolExtra := p.EchoesToolExtra()

	// Weak/open models (e.g. many served via Ollama) sometimes emit a tool call
	// as plain text — a JSON object in the content — instead of via the structured
	// tool_calls field. That leaves the agent with nothing to execute, so the turn
	// stops mid-task. Accumulate the text content and, if the stream produced no
	// structured tool call, try to recover one from the text at the end.
	var contentBuf strings.Builder
	sawToolCall := false

	// sawDone records that the server sent its own terminator. It is the one
	// case the drain at the end of this function may run: a stream that ended at
	// EOF has nothing left to read, and one that failed has no terminator to
	// reach.
	sawDone := false

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			sawDone = true
			break
		}

		var evt oaiStreamResponse
		if err := json.Unmarshal([]byte(data), &evt); err != nil {
			continue
		}

		// Usage chunks (with stream_options.include_usage) typically arrive
		// in the final SSE chunk and may have zero choices. Surface them as
		// a separate event before the stream closes.
		if evt.Usage != nil {
			ch <- StreamEvent{Type: EventUsage, Usage: usageFromOAI(evt.Usage)}
		}

		if len(evt.Choices) == 0 {
			continue
		}

		choice := evt.Choices[0]
		delta := choice.Delta

		if delta == nil {
			// Still check finish_reason
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				ch <- StreamEvent{Type: EventFinish, FinishReason: choice.FinishReason}
			}
			continue
		}

		if delta.Content != "" {
			contentBuf.WriteString(delta.Content)
			ch <- StreamEvent{Type: EventTextDelta, Text: delta.Content}
		}

		if len(delta.ToolCalls) > 0 {
			sawToolCall = true
			for _, tc := range delta.ToolCalls {
				if tc.ID != "" {
					// New tool call starting
					activeToolCalls[tc.Index] = tc.ID
					lastToolID = tc.ID
					start := StreamEvent{
						Type:       EventToolCallStart,
						ToolCallID: tc.ID,
						ToolName:   tc.Function.Name,
						ToolInput:  []byte(tc.Function.Arguments),
					}
					if echoToolExtra {
						start.ToolExtra = tc.ExtraContent
					}
					ch <- start
				} else if tc.Function.Arguments != "" {
					// Argument delta. Route by index to the call it belongs to, but
					// fall back to the most recently started call when the provider
					// omitted or mismatched the index (some non-conforming endpoints
					// send every delta at index 0). Never emit a delta with an empty
					// id: the agent matches deltas to a call by id, so an unroutable
					// one silently drops the bytes and truncates the arguments.
					callID := activeToolCalls[tc.Index]
					if callID == "" {
						callID = lastToolID
					}
					if callID == "" {
						continue
					}
					ch <- StreamEvent{
						Type:       EventToolCallDelta,
						ToolCallID: callID,
						ToolInput:  []byte(tc.Function.Arguments),
					}
				}
			}
		}

		if delta.ReasoningContent != "" {
			ch <- StreamEvent{Type: EventReasoning, Text: delta.ReasoningContent}
		}
		if delta.Reasoning != "" {
			ch <- StreamEvent{Type: EventReasoning, Text: delta.Reasoning}
		}

		// Check finish reason on the same chunk as the delta
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			ch <- StreamEvent{Type: EventFinish, FinishReason: choice.FinishReason}
		}
	}

	// The scan can stop for reasons other than end-of-stream: a read error, a
	// cancelled request, an over-long line (providers that send a whole tool call
	// in one chunk hit this on large writes). Report it and stop — returning
	// silently would close the channel with no finish event and no error, leaving
	// the agent loop to guess, and the recovery below would be working from a
	// buffer that was cut off mid-response.
	if err := scanner.Err(); err != nil {
		msg := describeStreamReadError(err, idle.Fired(), idle.Timeout())
		// Count it against the IPv6 path if that is what gave out, so a host
		// whose IPv6 keeps dropping established connections stops using it.
		noteIPv6Failure(err)
		slog.Warn("openai stream read failed", "provider", p.id, "err", err, "idleTimeout", idle.Fired())
		ch <- StreamEvent{Type: EventError, Error: msg, Err: err}
		return
	}

	// Fallback: the model produced no structured tool call. If its text content
	// contains a tool call it emitted as JSON prose (naming a tool that was
	// actually offered), synthesise a real tool call so the agent executes it and
	// the task continues instead of stalling. Guarded by the offered-tool-name set
	// to avoid mistaking an illustrative JSON snippet for a call.
	if !sawToolCall {
		if name, args, ok := parseTextToolCall(contentBuf.String(), toolNames); ok {
			id := fmt.Sprintf("call_txt_%d", textToolCallSeq.Add(1))
			slog.Info("recovered tool call emitted as text", "provider", p.id, "tool", name, "callID", id)
			ch <- StreamEvent{Type: EventToolCallStart, ToolCallID: id, ToolName: name, ToolInput: args}
			ch <- StreamEvent{Type: EventToolCallEnd, ToolCallID: id, ToolName: name}
		}
	}

	// The server has said it is finished but the body is not at EOF yet: read it
	// out so an HTTP/1.1 connection goes back to the idle pool instead of being
	// discarded with the handshake it cost. Last, so the events above reach the
	// loop before the drain can spend its budget on a server that never closes.
	if sawDone {
		drainFinishedStream(idle, cancel, postDoneDrainBudget)
	}
}

// textToolCallSeq generates process-unique IDs for tool calls recovered from
// text, so each synthesised call has a distinct tool_call id like a real one.
var textToolCallSeq atomic.Uint64

// parseTextToolCall scans free-form model output for a tool call the model wrote
// as text — a JSON object with a "name" (or "tool") field plus "arguments"/
// "parameters" — instead of using the structured tool_calls API. It returns the
// tool name and its arguments as a JSON object. To avoid false positives it only
// accepts a name present in offered (the set of tools actually advertised this
// request); ok is false when nothing qualifies.
func parseTextToolCall(text string, offered map[string]bool) (name string, args json.RawMessage, ok bool) {
	for _, obj := range candidateJSONObjects(text) {
		var probe struct {
			Name       string          `json:"name"`
			Tool       string          `json:"tool"`
			Arguments  json.RawMessage `json:"arguments"`
			Parameters json.RawMessage `json:"parameters"`
		}
		if json.Unmarshal(obj, &probe) != nil {
			continue
		}
		n := probe.Name
		if n == "" {
			n = probe.Tool
		}
		if n == "" || !offered[n] {
			continue
		}
		raw := probe.Arguments
		if len(raw) == 0 {
			raw = probe.Parameters
		}
		return n, normalizeToolArgs(raw), true
	}
	return "", nil, false
}

// candidateJSONObjects returns every top-level balanced {...} region in text, in
// order. It tracks string literals so braces inside JSON strings are ignored.
func candidateJSONObjects(text string) []json.RawMessage {
	var out []json.RawMessage
	depth, start := 0, -1
	inStr, esc := false, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			if depth == 0 {
				start = i
			}
			depth++
		case '}':
			if depth > 0 {
				depth--
				if depth == 0 && start >= 0 {
					out = append(out, json.RawMessage(text[start:i+1]))
					start = -1
				}
			}
		}
	}
	return out
}

// normalizeToolArgs coerces a tool call's arguments into a JSON object. The value
// may be an object, a JSON string that itself contains an object (double-encoded,
// as some models emit), or absent — anything that isn't a usable object becomes {}.
func normalizeToolArgs(raw json.RawMessage) json.RawMessage {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 {
		return json.RawMessage("{}")
	}
	if raw[0] == '{' {
		return raw
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			s = strings.TrimSpace(s)
			if len(s) > 0 && s[0] == '{' && json.Valid([]byte(s)) {
				return json.RawMessage(s)
			}
		}
	}
	return json.RawMessage("{}")
}

// OpenAI API types

type oaiRequest struct {
	Model         string            `json:"model"`
	Messages      []oaiMessage      `json:"messages"`
	Tools         []oaiTool         `json:"tools,omitempty"`
	Stream        bool              `json:"stream"`
	StreamOptions *oaiStreamOptions `json:"stream_options,omitempty"`
	Temperature   float64           `json:"temperature,omitempty"`
	MaxTokens     int               `json:"max_tokens,omitempty"`
	// MaxCompletionTokens is sent only to catalogued OpenAI models — see
	// shapeForOpenAIModel. ReasoningEffort goes to them too, and carries the
	// session's chosen effort to the other hosts that take one there.
	MaxCompletionTokens int    `json:"max_completion_tokens,omitempty"`
	ReasoningEffort     string `json:"reasoning_effort,omitempty"`
	// Reasoning, Thinking and EnableThinking carry the effort to hosts that
	// take it in a field of their own instead — OpenRouter, the thinking switch
	// of DeepSeek, Kimi, GLM and MiniMax, Qwen Cloud. openai_effort.go sends each
	// only where it is understood.
	Reasoning      *oaiReasoning      `json:"reasoning,omitempty"`
	Thinking       *oaiThinkingSwitch `json:"thinking,omitempty"`
	EnableThinking *bool              `json:"enable_thinking,omitempty"`
	// PromptCacheKey routes a conversation's requests to the cache node that
	// already holds its prefix. Sent only where it is known to be understood —
	// see sendsPromptCacheKey.
	PromptCacheKey string `json:"prompt_cache_key,omitempty"`
	// ParallelToolCalls is sent to the endpoints that document it, on every
	// request that carries tools — see sendsParallelToolCalls.
	ParallelToolCalls *bool `json:"parallel_tool_calls,omitempty"`
	// ResponseFormat constrains the reply to JSON when a caller asks for it
	// (StreamRequest.JSONResponse) and the host accepts it — see
	// sendsJSONResponseFormat. Omitted otherwise.
	ResponseFormat *oaiResponseFormat `json:"response_format,omitempty"`
}

// oaiResponseFormat carries the OpenAI-style structured-output mode. Only
// {"type":"json_object"} is used — a free-form single JSON object, which is all
// the turn-summary synthesis needs.
type oaiResponseFormat struct {
	Type string `json:"type"`
}

type oaiStreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

type oaiMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content,omitempty"`
	// ReasoningContent and Reasoning hand an assistant message's own reasoning
	// back to the hosts that read it, each under its own name — see
	// openai_reasoning.go. ReasoningContent is a pointer so a host that
	// requires the field can be sent it empty.
	ReasoningContent *string         `json:"reasoning_content,omitempty"`
	Reasoning        string          `json:"reasoning,omitempty"`
	ToolCalls        json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID       string          `json:"tool_call_id,omitempty"`
	Name             string          `json:"name,omitempty"`
}

type oaiTool struct {
	Type     string      `json:"type"`
	Function oaiFunction `json:"function"`
}

type oaiFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type oaiStreamResponse struct {
	ID      string      `json:"id,omitempty"`
	Choices []oaiChoice `json:"choices"`
	Usage   *oaiUsage   `json:"usage,omitempty"`
}

type oaiUsage struct {
	PromptTokens            int                        `json:"prompt_tokens"`
	CompletionTokens        int                        `json:"completion_tokens"`
	TotalTokens             int                        `json:"total_tokens"`
	PromptCacheHitTokens    int                        `json:"prompt_cache_hit_tokens,omitempty"`
	PromptCacheMissTokens   int                        `json:"prompt_cache_miss_tokens,omitempty"`
	PromptTokensDetails     *oaiPromptTokensDetails    `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *oaiCompletionTokenDetails `json:"completion_tokens_details,omitempty"`
}

type oaiPromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

type oaiCompletionTokenDetails struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

// usageFromOAI converts OpenAI-shaped usage into the provider-neutral TokenUsage.
//
// The one thing it exists to get right: OpenAI nests cached_tokens INSIDE
// prompt_tokens, whereas Anthropic reports input_tokens exclusive of its cache
// fields. Callers sum InputTokens + CacheReadTokens + CacheWriteTokens, so the
// cached portion is subtracted out here and InputTokens means the same thing on
// every provider — input the model actually re-read.
//
// Reporting the raw prompt_tokens instead makes a well-cached step look up to
// twice its true size, which floors the output budget (truncating long tool
// arguments mid-write) and trips proactive compaction at half its threshold.
func usageFromOAI(u *oaiUsage) *TokenUsage {
	if u == nil {
		return nil
	}
	usage := &TokenUsage{
		InputTokens:  u.PromptTokens,
		OutputTokens: u.CompletionTokens,
	}
	if u.CompletionTokensDetails != nil {
		usage.ReasoningTokens = u.CompletionTokensDetails.ReasoningTokens
	}
	// The cache hit count is reported two ways in the wild: OpenAI nests
	// cached_tokens inside prompt_tokens_details, while DeepSeek's native API
	// puts a top-level prompt_cache_hit_tokens beside it. Prefer the nested
	// field when it carries a count and fall back to the top-level one.
	cached := u.PromptCacheHitTokens
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		cached = u.PromptTokensDetails.CachedTokens
	}
	// total_tokens is the provider's own sum, and it can hold tokens the two
	// counts above leave out. A gap beyond prompt + completion is one of two
	// things:
	//   - the cached count, when a server reports it exclusive of prompt_tokens
	//     (the gap equals it exactly). prompt_tokens is then already the uncached
	//     input, and subtracting the cache again would erase it.
	//   - output the completion count omits. Gemini's OpenAI-compatible endpoint
	//     bills thinking as output but reports it only in total_tokens, with no
	//     reasoning breakdown, so without this a thinking step's output reads as
	//     a fraction of what was spent.
	// A missing total_tokens (0) leaves a negative gap and changes nothing.
	gap := u.TotalTokens - u.PromptTokens - u.CompletionTokens
	cachedExclusive := cached > 0 && gap == cached
	if cached > 0 {
		usage.CacheReadTokens = cached
		if !cachedExclusive {
			usage.InputTokens -= cached
			// A server that reports the two inconsistently must not drive
			// input negative.
			if usage.InputTokens < 0 {
				usage.InputTokens = 0
			}
		}
	}
	if gap > 0 && !cachedExclusive {
		usage.OutputTokens += gap
		// Reasoning is a subset of output. A provider that already itemised
		// it (and left it out of completion_tokens) keeps its own figure.
		if usage.ReasoningTokens < gap {
			usage.ReasoningTokens = gap
		}
	}
	return usage
}

type oaiChoice struct {
	Index        int       `json:"index"`
	Delta        *oaiDelta `json:"delta,omitempty"`
	FinishReason *string   `json:"finish_reason,omitempty"`
}

type oaiDelta struct {
	Role             string             `json:"role,omitempty"`
	Content          string             `json:"content,omitempty"`
	ToolCalls        []oaiToolCallDelta `json:"tool_calls,omitempty"`
	ReasoningContent string             `json:"reasoning_content,omitempty"`
	Reasoning        string             `json:"reasoning,omitempty"`
}

type oaiToolCallDelta struct {
	Index int    `json:"index"`
	ID    string `json:"id,omitempty"`
	Type  string `json:"type,omitempty"`
	// ExtraContent is the opaque per-tool-call payload a host attaches and
	// requires back (Gemini's extra_content/thought_signature). Kept only for
	// hosts that replay it — see openai_tool_extra.go.
	ExtraContent json.RawMessage  `json:"extra_content,omitempty"`
	Function     oaiFunctionDelta `json:"function"`
}

type oaiFunctionDelta struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}
