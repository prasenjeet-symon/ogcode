package provider

import (
	"slices"
	"strings"
	"sync"
)

// Reasoning effort over the OpenAI-compatible protocol (see effort.go for the
// vocabulary). One OpenAIProvider serves OpenAI, OpenRouter, Ollama, OGX and
// every vendor a user points the OpenAI slot at, and they agree on almost
// nothing here: OpenAI and Gemini take reasoning_effort but each model its own
// set; OpenRouter wants a reasoning object; DeepSeek, Kimi and GLM take
// reasoning_effort for their graded models and a thinking switch for the rest;
// Qwen Cloud takes enable_thinking. Most of them answer a value they do not
// know with a 400, which fails the turn — so a level is only ever sent to a
// host this file knows, for a model whose levels it knows, in that host's own
// field. Everything else gets no effort picker at all.

// effortHost is the endpoint family a provider talks to, as far as effort goes
// — and the reasoning it takes back (see openai_reasoning.go).
type effortHost int

const (
	hostUnknown effortHost = iota
	// hostMeta is Meta's own Model API (api.meta.ai): it takes graded levels
	// in reasoning_effort for its muse models.
	hostMeta
	hostOpenAI
	hostGemini
	hostOpenRouter
	// hostOllama is Ollama's OpenAI compatibility layer, wherever it runs: a
	// local daemon, ollama.com, a relay — and OGX, whose gateway forwards the
	// body to Ollama's cloud verbatim.
	hostOllama
	// The model vendors' own APIs.
	hostDeepSeek
	hostZAI
	hostMoonshot
	hostMiniMax
	hostQwen
	// Inference hosts serving open models.
	hostGroq
	hostXAI
	hostCerebras
	hostTogether
	hostFireworks
	hostSambaNova
	hostNVIDIA
)

// effortHost names the host from the provider id, then the base URL.
func (p *OpenAIProvider) effortHost() effortHost {
	switch p.id {
	case "openrouter":
		return hostOpenRouter
	case "ollama", OGXProviderID:
		return hostOllama
	}
	u := strings.ToLower(p.baseURL)
	switch {
	case strings.Contains(u, "openrouter.ai"):
		return hostOpenRouter
	case strings.Contains(u, "api.openai.com"):
		return hostOpenAI
	case strings.Contains(u, "generativelanguage.googleapis.com"):
		return hostGemini
	case strings.Contains(u, "ollama.com"), strings.Contains(u, ":11434"):
		return hostOllama
	case strings.Contains(u, "deepseek.com"):
		return hostDeepSeek
	case strings.Contains(u, "api.z.ai"), strings.Contains(u, "bigmodel.cn"):
		return hostZAI
	case strings.Contains(u, "moonshot.ai"), strings.Contains(u, "moonshot.cn"):
		return hostMoonshot
	case strings.Contains(u, "minimax.io"), strings.Contains(u, "minimaxi.com"):
		return hostMiniMax
	case strings.Contains(u, "dashscope"), strings.Contains(u, "qwencloud"):
		return hostQwen
	case strings.Contains(u, "api.meta.ai"):
		return hostMeta
	case strings.Contains(u, "api.x.ai"):
		return hostXAI
	case p.id == XAIProviderID:
		// The first-party xai slot repointed at a proxy still speaks xAI's
		// dialect (reasoning_content, its effort ladders); the id names it.
		return hostXAI
	case strings.Contains(u, "groq.com"):
		return hostGroq
	case strings.Contains(u, "cerebras.ai"):
		return hostCerebras
	case strings.Contains(u, "together.xyz"), strings.Contains(u, "together.ai"):
		return hostTogether
	case strings.Contains(u, "fireworks.ai"):
		return hostFireworks
	case strings.Contains(u, "sambanova"):
		return hostSambaNova
	case strings.Contains(u, "integrate.api.nvidia.com"):
		return hostNVIDIA
	}
	// Mistral is left out on purpose: with reasoning on, its streamed content
	// turns from a string into an array of thinking and text chunks, which this
	// client does not read — a level there would break the reply it asked for.
	return hostUnknown
}

// openAIToolsNote explains the picker's absence on GPT-5.4 and later, which a
// user would otherwise read as a bug: those models reason with tools only
// through the Responses API, and every agent step carries tools.
const openAIToolsNote = "OpenAI lets this model reason while it uses tools only through its Responses API. ogcode talks to OpenAI over Chat Completions, so agent turns run with reasoning off."

// User effort overrides. The registry records what the user asserted about a
// model (CustomModelInfo.Efforts) but providers do not hold the registry — they
// are replaced wholesale by ReplaceProviders, taking any per-instance hook with
// them. A package-level mirror survives that: Registry writes it whenever a
// custom model or override changes, and the providers read it when they build
// their effort plan. It is keyed exactly like overrideKey, with the model-only
// key for custom models.

type userEffortOverride struct {
	levels []string
	def    string
	field  string
}

var userEffortsMu sync.RWMutex
var userEfforts = map[string]userEffortOverride{}

// setUserEffort mirrors one registry record into the package-level map, or
// removes it when the record carries no efforts. Custom models are keyed by
// model id alone; overrides by (model, provider).
func setUserEffort(key string, info CustomModelInfo) {
	userEffortsMu.Lock()
	defer userEffortsMu.Unlock()
	if len(info.Efforts) == 0 {
		delete(userEfforts, key)
		return
	}
	levels := slices.Clone(info.Efforts)
	userEfforts[key] = userEffortOverride{levels: levels, def: info.DefaultEffort, field: info.EffortField}
}

// userEffortFor returns the user-asserted ladder for model on this provider:
// a custom-model entry (model id alone) wins, else the (model, provider)
// override. Ok is false when the user configured nothing, in which case the
// host/catalogue ladder answers.
func userEffortFor(providerID, model string) (userEffortOverride, bool) {
	userEffortsMu.RLock()
	defer userEffortsMu.RUnlock()
	if o, ok := userEfforts[model]; ok {
		return o, true
	}
	o, ok := userEfforts[overrideKey(model, providerID)]
	return o, ok
}

// sanitizeUserLevels keeps only ogcode's effort vocabulary, in the order the
// user gave, with no duplicates. A raw token the user typed that is not a
// level would fail the request on a real host, so it never reaches the wire.
func sanitizeUserLevels(levels []string) []string {
	var out []string
	for _, l := range levels {
		if !IsEffort(l) {
			continue
		}
		if slices.Contains(out, l) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// userEffortSpec turns a user-asserted ladder into the spec both the picker
// and the wire read. The default is honoured only when it is one of the levels.
func userEffortSpec(o userEffortOverride) EffortSpec {
	levels := sanitizeUserLevels(o.levels)
	if len(levels) == 0 {
		return EffortSpec{}
	}
	def := o.def
	if !slices.Contains(levels, def) {
		def = ""
	}
	return EffortSpec{Levels: levels, Default: def}
}

// userEffortWriter picks the request field the user's EffortField names. The
// empty value is the OpenAI spelling, reasoning_effort, which is what most
// OpenAI-compatible hosts copy.
func userEffortWriter(o userEffortOverride, spec EffortSpec) effortWriter {
	switch o.field {
	case "thinking":
		return writeThinkingSwitch("enabled")
	case "enable_thinking":
		return writeEnableThinking
	case "reasoning":
		return writeOpenRouterReasoning(spec)
	default:
		return writeReasoningEffort
	}
}

// Refused efforts. A host that does not take a level answers 400 and names it;
// StreamChat clears the effort fields and re-sends, and records the level here
// so later requests skip it. A user ladder says what they want, not what the
// endpoint takes — Meta's API refuses the "none" a ladder lists — and paying
// for the same refusal on every utility call would make a working turn look
// broken.
var rejectedEfforts sync.Map // overrideKey(model, providerID) → *rejectedEffortLevels

type rejectedEffortLevels struct {
	mu     sync.Mutex
	levels map[string]bool // "" stands for the whole effort field
}

// markEffortRejected remembers that provider refused level for model. An empty
// level means the field itself was refused, whatever level it carried.
func markEffortRejected(providerID, model, level string) {
	v, _ := rejectedEfforts.LoadOrStore(overrideKey(model, providerID), &rejectedEffortLevels{levels: map[string]bool{}})
	r := v.(*rejectedEffortLevels)
	r.mu.Lock()
	r.levels[level] = true
	r.mu.Unlock()
}

// effortRejected reports whether provider already refused level for model.
func effortRejected(providerID, model, level string) bool {
	v, ok := rejectedEfforts.Load(overrideKey(model, providerID))
	if !ok {
		return false
	}
	r := v.(*rejectedEffortLevels)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.levels[level] || r.levels[""]
}

// EffortSpec reports the effort levels a model takes through this endpoint.
func (p *OpenAIProvider) EffortSpec(model string) EffortSpec {
	spec, _ := p.effortPlan(model)
	return spec
}

// acceptsExplicitEffort reports whether an explicitly chosen level may be sent
// even though effortPlan offers no ladder: only on a host ogcode does not
// recognise (a proxy or a custom gateway), where the host rules cannot say
// what the model takes. The level goes out in reasoning_effort — the protocol's
// common spelling — and a host that refuses it answers 400, which StreamChat
// recovers from by dropping the field (see clearEffort). A user-asserted ladder
// or a recognised host is never overruled by this fallback.
func (p *OpenAIProvider) acceptsExplicitEffort(model string) bool {
	if _, ok := userEffortFor(p.id, model); ok {
		return false
	}
	return p.effortHost() == hostUnknown
}

// effortWriter puts a level the spec allows into a request body.
type effortWriter func(body *oaiRequest, level string)

// effortPlan is the single source for both what the picker offers and how a
// chosen level is sent, so the two cannot disagree.
func (p *OpenAIProvider) effortPlan(model string) (EffortSpec, effortWriter) {
	// A user-asserted ladder wins over every host rule, including the unknown-
	// host default: the user is telling ogcode what this endpoint takes, and
	// their EffortField names the field to send it in. This is the only way a
	// custom endpoint ogcode does not recognise ever gets a picker.
	if o, ok := userEffortFor(p.id, model); ok {
		spec := userEffortSpec(o)
		if len(spec.Levels) >= 2 {
			return spec, userEffortWriter(o, spec)
		}
		// A single level is the host saying there is no choice — the model
		// never thinks, or always thinks at one depth. That overrules the
		// host ladder the same way Ollama's one-value listing does.
		return EffortSpec{}, nil
	}
	host := p.effortHost()
	switch host {
	case hostOpenAI:
		m, ok := openAICatalogModel(model)
		if !ok || len(m.Efforts) == 0 {
			return EffortSpec{}, nil
		}
		if m.ToolsNeedNoReasoning {
			return EffortSpec{Note: openAIToolsNote}, nil
		}
		return catalogEffortSpec(m), writeReasoningEffort

	case hostGemini:
		m, ok := googleCatalogModel(model)
		if !ok {
			return EffortSpec{}, nil
		}
		return catalogEffortSpec(m), writeReasoningEffort

	case hostOpenRouter:
		// OpenRouter reports every model's levels in its own listing; the
		// catalogue cannot know which of them a given route takes.
		info, ok := p.listedModel(model)
		if !ok || len(info.Efforts) < 2 {
			return EffortSpec{}, nil
		}
		spec := EffortSpec{Levels: slices.Clone(info.Efforts), Default: info.DefaultEffort}
		// OpenRouter reports a default it does not apply: with no effort it
		// sends none, and the vendor's own default runs (medium on Claude Opus
		// 5.5, where OpenRouter says high). Where the catalogue knows the
		// vendor's default, that is the one to show.
		if cm, ok := LookupCatalogModel(model); ok && slices.Contains(spec.Levels, cm.DefaultEffort) {
			spec.Default = cm.DefaultEffort
		}
		return spec, writeOpenRouterReasoning(spec)

	case hostOllama:
		// Ollama publishes each model's thinking values in /api/show, and its
		// cloud rejects a value a model does not list, so the host's own list
		// wins. The catalogue covers what has no metadata: OGX (its gateway
		// serves no /api/show), an older daemon, a relay.
		if info, ok := p.listedModel(model); ok && len(info.Efforts) > 0 {
			// One value is the host saying there is no choice: the model never
			// thinks, or always thinks at one depth. That overrules the
			// catalogue, which describes the model, not this host.
			if len(info.Efforts) < 2 {
				return EffortSpec{}, nil
			}
			spec := EffortSpec{Levels: slices.Clone(info.Efforts), Default: info.DefaultEffort}
			return spec, writeOllamaEffort
		}
		m, ok := LookupCatalogModel(model)
		if !ok || len(m.Efforts) == 0 {
			return EffortSpec{}, nil
		}
		spec := catalogEffortSpec(m)
		if d, ok := ollamaCloudDefaults[normalizeModelID(m.ID)]; ok {
			spec.Default = d
		}
		return spec, writeOllamaEffort

	case hostDeepSeek, hostZAI, hostMoonshot, hostMiniMax, hostQwen:
		return vendorEffortPlan(host, model)

	case hostXAI:
		return xaiEffortPlan(p, model)

	case hostGroq, hostCerebras, hostTogether, hostFireworks, hostSambaNova, hostNVIDIA, hostMeta:
		return inferenceHostEffortPlan(host, model)
	}
	return EffortSpec{}, nil
}

// vendorEffortPlan covers the model vendors' own APIs. Each takes graded
// levels in reasoning_effort and switches on/off models with its own field, and
// each is trusted only with its own models: a vendor that also hosts someone
// else's (Qwen Cloud serves Kimi K3) maps their levels its own way.
func vendorEffortPlan(host effortHost, model string) (EffortSpec, effortWriter) {
	family := map[effortHost]string{
		hostDeepSeek: "deepseek",
		hostZAI:      "glm",
		hostMoonshot: "kimi",
		hostMiniMax:  "minimax",
		hostQwen:     "qwen",
	}[host]
	norm := normalizeModelID(model)
	if !strings.HasPrefix(norm, family) {
		return EffortSpec{}, nil
	}

	var spec EffortSpec
	if m, ok := LookupCatalogModel(model); ok {
		spec = catalogEffortSpec(m)
	} else if host == hostQwen {
		// Qwen Cloud's own names (qwen3.8-max, qwen3.6-plus) are not in the
		// catalogue, which lists the open weights; the generation decides.
		spec = qwenCloudEffortSpec(norm)
	}
	if len(spec.Levels) == 0 {
		return EffortSpec{}, nil
	}

	onOff := slices.Equal(spec.Levels, onOffEfforts)
	switch {
	case !onOff && host == hostQwen:
		return spec, writeQwenEffort
	case !onOff:
		return spec, writeReasoningEffort
	case host == hostQwen:
		return spec, writeEnableThinking
	case host == hostMiniMax:
		return spec, writeThinkingSwitch("adaptive")
	default: // DeepSeek, Z.ai, Moonshot
		return spec, writeThinkingSwitch("enabled")
	}
}

// hostEffortRule is what one inference host documents for one model family:
// the levels it takes in reasoning_effort, its default, and — where the host's
// names differ from ogcode's — the writer that translates them.
type hostEffortRule struct {
	// models are normalised ids (see normalizeModelID); an id matches a rule
	// when it equals one of them or starts with one followed by "-".
	models []string
	levels []string
	def    string
	write  effortWriter // nil: the level goes into reasoning_effort as is
}

// inferenceHostRules holds each host's documented behaviour, checked against
// its own API docs on 2026-10-07. Only what a host documents is here: Groq and
// Fireworks reject a value outside a model's set with a 400, so a guess costs a
// failed turn, and a model a host does not document gets no picker.
var inferenceHostRules = map[effortHost][]hostEffortRule{
	// Meta's own API documents the same ladder for muse-spark and muse-ember:
	// minimal..max in reasoning_effort, and "none" is refused outright. The
	// models are Meta's own, so an id from another vendor gets no picker here
	// even when Meta hosts it.
	hostMeta: {
		{models: []string{"muse-spark", "muse-ember"}, levels: minimalToMaxEfforts},
	},
	hostGroq: {
		{models: []string{"gpt-oss"}, levels: lowToHighEfforts, def: EffortMedium},
		// Groq calls Qwen3.8's top level "high".
		{models: []string{"qwen3-8"}, levels: qwen38Efforts, write: writeXHighAsHigh},
	},
	hostCerebras: {
		{models: []string{"gpt-oss"}, levels: lowToHighEfforts, def: EffortMedium},
		{models: []string{"qwen-3-8", "qwen3-8"}, levels: qwen38Efforts, def: EffortXHigh, write: writeXHighAsHigh},
		// Every level but "none" turns Gemma 4's thinking on.
		{models: []string{"gemma-4"}, levels: onOffEfforts, def: EffortNone, write: writeOnOffAsEffort},
	},
	hostTogether: {
		{models: []string{"gpt-oss"}, levels: lowToHighEfforts, def: EffortMedium},
		{models: []string{"kimi-k3"}, levels: lowHighMaxEfforts, def: EffortMax},
		{models: []string{"glm-5-3"}, levels: lowHighMaxEfforts},
	},
	hostFireworks: {
		{models: []string{"gpt-oss"}, levels: lowToHighEfforts, def: EffortMedium},
		{models: []string{"qwen3p8", "qwen3-8"}, levels: qwen38Efforts, def: EffortXHigh},
		{models: []string{"deepseek-v4p1", "deepseek-v4-1"}, levels: noneLowHighMaxEfforts, def: EffortHigh},
		{models: []string{"deepseek-v4"}, levels: noneLowHighMaxEfforts, def: EffortLow},
		{models: []string{"glm-5p2", "glm-5-2"}, levels: noneHighMaxEfforts, def: EffortMax},
		{models: []string{"kimi-k3"}, levels: lowHighMaxEfforts, def: EffortMax},
	},
	hostSambaNova: {
		{models: []string{"gpt-oss"}, levels: lowToHighEfforts},
	},
	hostNVIDIA: {
		{models: []string{"gpt-oss"}, levels: lowToHighEfforts, def: EffortMedium},
		{models: []string{"kimi-k3"}, levels: lowHighMaxEfforts, def: EffortMax},
		{models: []string{"glm-5-3"}, levels: lowHighMaxEfforts, def: EffortMax},
	},
}

// xaiEfforts translates xAI's listing capabilities (reasoning_effort
// values + default_reasoning_effort) into ogcode's vocabulary: the levels
// the model accepts, lowest first, and its default snapped into the list.
// Fewer than two levels offers no choice.
func xaiEfforts(c *oaiXAICapabilities) (levels []string, def string) {
	if c == nil {
		return nil, ""
	}
	for _, l := range c.ReasoningEffort {
		if IsEffort(l) && !slices.Contains(levels, l) {
			levels = append(levels, l)
		}
	}
	slices.SortFunc(levels, func(a, b string) int {
		return slices.Index(effortOrder, a) - slices.Index(effortOrder, b)
	})
	if len(levels) < 2 {
		return nil, ""
	}
	if slices.Contains(levels, c.DefaultReasoningEffort) {
		def = c.DefaultReasoningEffort
	}
	return levels, def
}

// xaiEffortPlan is the effort plan for xAI's own API. The listing is
// authoritative per model (capabilities.reasoning_effort): xAI documents
// different ladders per model — "none" only on grok-4.3, "xhigh" from
// grok-4.6 — so a static rule would send refused levels. With no fetched
// listing yet, the ladder is inferred from the model id generation (docs
// verified 2026-12-10): grok-4.3 takes none..high, grok-4.5 and later take
// low..xhigh, the grok-4.20 reasoning/multi-agent ids take low..xhigh with
// a high default, and a -latest alias resolves like its base. Anything
// else gets no picker rather than a guessed ladder.
func xaiEffortPlan(p *OpenAIProvider, model string) (EffortSpec, effortWriter) {
	if info, ok := p.listedModel(model); ok && len(info.Efforts) >= 2 {
		return EffortSpec{Levels: slices.Clone(info.Efforts), Default: info.DefaultEffort}, writeReasoningEffort
	}
	norm := normalizeModelID(model)
	norm = strings.TrimSuffix(norm, "-latest")
	switch {
	case norm == "grok-4-3" || strings.HasPrefix(norm, "grok-4-3-"):
		return EffortSpec{Levels: slices.Clone(noneToHighEfforts), Default: EffortLow}, writeReasoningEffort
	case norm == "grok-4-5" || strings.HasPrefix(norm, "grok-4-5-"):
		return EffortSpec{Levels: slices.Clone(lowToHighEfforts), Default: EffortHigh}, writeReasoningEffort
	case norm == "grok-4-6" || strings.HasPrefix(norm, "grok-4-6-") ||
		norm == "grok-4-7" || strings.HasPrefix(norm, "grok-4-7-"):
		return EffortSpec{Levels: slices.Clone(lowToXHighEfforts), Default: EffortHigh}, writeReasoningEffort
	case (strings.HasPrefix(norm, "grok-4-20") || strings.HasPrefix(norm, "grok-420")) && !strings.Contains(norm, "non-reasoning"):
		// "grok-420-reasoning" normalises to grok-420-reasoning (no dot to
		// fold), which the grok-4-20 prefix misses; xAI lists both spellings.
		return EffortSpec{Levels: slices.Clone(lowToXHighEfforts), Default: EffortHigh}, writeReasoningEffort
	}
	return EffortSpec{}, nil
}

// inferenceHostEffortPlan looks the model up in its host's rules.
func inferenceHostEffortPlan(host effortHost, model string) (EffortSpec, effortWriter) {
	norm := normalizeModelID(model)
	for _, r := range inferenceHostRules[host] {
		if !slices.ContainsFunc(r.models, func(m string) bool { return norm == m || strings.HasPrefix(norm, m+"-") }) {
			continue
		}
		write := r.write
		if write == nil {
			write = writeReasoningEffort
		}
		return EffortSpec{Levels: slices.Clone(r.levels), Default: r.def}, write
	}
	return EffortSpec{}, nil
}

// qwenCloudEffortSpec is Qwen Cloud's documented behaviour by generation, for
// the ids it serves that the catalogue does not list.
func qwenCloudEffortSpec(norm string) EffortSpec {
	switch {
	case strings.HasPrefix(norm, "qwen3-8-2-4t"):
		return EffortSpec{Levels: slices.Clone(qwen38ThinkingEfforts), Default: EffortXHigh}
	case strings.HasPrefix(norm, "qwen3-8"):
		return EffortSpec{Levels: slices.Clone(qwen38Efforts), Default: EffortXHigh}
	case strings.HasPrefix(norm, "qwen3-6"), strings.HasPrefix(norm, "qwen3-5"):
		return EffortSpec{Levels: slices.Clone(onOffEfforts), Default: EffortOn}
	}
	return EffortSpec{}
}

// ollamaCloudDefaults are the defaults Ollama's cloud applies where they differ
// from the vendor's (ollama.com/api/show, 2026-10-07). They matter only where
// no live metadata is at hand — OGX — so the picker shows what actually runs.
var ollamaCloudDefaults = map[string]string{
	normalizeModelID("deepseek-v4-pro"): EffortLow,
	normalizeModelID("glm-5.2"):         EffortHigh,
}

// The writers. Each is handed only levels the plan's spec allows.

func writeReasoningEffort(body *oaiRequest, level string) {
	body.ReasoningEffort = level
}

// clearEffort removes every field an effort writer sets and returns the graded
// level the body carried ("" when it carried none), so a request a host refused
// over its effort can be resent without one and the refusal remembered for the
// level that caused it.
func clearEffort(body *oaiRequest) string {
	level := effortLevelOf(body)
	body.ReasoningEffort = ""
	body.Reasoning = nil
	body.Thinking = nil
	body.EnableThinking = nil
	return level
}

// effortLevelOf names the graded level the body carries, if any. A switch
// (thinking/enable_thinking) carries no level of its own, so it yields "".
func effortLevelOf(body *oaiRequest) string {
	if body.ReasoningEffort != "" {
		return body.ReasoningEffort
	}
	if body.Reasoning != nil {
		return body.Reasoning.Effort
	}
	return ""
}

// writeOllamaEffort sends reasoning_effort, which Ollama maps onto `think`:
// "none" is false, and any level turns an on/off model's thinking on — "high"
// is the value every Ollama version accepts for that.
func writeOllamaEffort(body *oaiRequest, level string) {
	if level == EffortOn {
		level = EffortHigh
	}
	body.ReasoningEffort = level
}

// writeOnOffAsEffort switches an on/off model through reasoning_effort, on a
// host where "none" turns thinking off and any level turns it on.
func writeOnOffAsEffort(body *oaiRequest, level string) {
	if level == EffortOn {
		level = EffortHigh
	}
	body.ReasoningEffort = level
}

// writeXHighAsHigh is for hosts that name Qwen3.8's top level "high".
func writeXHighAsHigh(body *oaiRequest, level string) {
	if level == EffortXHigh {
		level = EffortHigh
	}
	body.ReasoningEffort = level
}

// writeThinkingSwitch is the thinking: {type} switch of DeepSeek, Kimi and GLM
// ("enabled"/"disabled") and MiniMax ("adaptive"/"disabled").
func writeThinkingSwitch(on string) effortWriter {
	return func(body *oaiRequest, level string) {
		state := "disabled"
		if level != EffortNone {
			state = on
		}
		body.Thinking = &oaiThinkingSwitch{Type: state}
	}
}

// writeEnableThinking is Qwen Cloud's switch for the on/off models.
func writeEnableThinking(body *oaiRequest, level string) {
	on := level != EffortNone
	body.EnableThinking = &on
}

// writeQwenEffort covers Qwen3.8, which takes graded levels in
// reasoning_effort once thinking is on, and is turned off with the switch.
func writeQwenEffort(body *oaiRequest, level string) {
	on := level != EffortNone
	body.EnableThinking = &on
	if on {
		body.ReasoningEffort = level
	}
}

// writeOpenRouterReasoning sends OpenRouter's reasoning object: a level for a
// graded model, the enabled switch for one that only turns thinking on or off.
func writeOpenRouterReasoning(spec EffortSpec) effortWriter {
	onOff := slices.Equal(spec.Levels, onOffEfforts)
	return func(body *oaiRequest, level string) {
		switch {
		case onOff:
			on := level == EffortOn
			body.Reasoning = &oaiReasoning{Enabled: &on}
		default:
			body.Reasoning = &oaiReasoning{Effort: level}
		}
		// reasoning_effort is OpenRouter's shorthand for the same setting, and
		// the two together with different values are a 400 — the OpenAI shaping
		// may have set it for a model OpenRouter serves.
		body.ReasoningEffort = ""
	}
}

// applyEffort writes the requested level into body when the endpoint takes it
// for the model. A request that is not the agent loop's (no Thinking) carries
// no level but the explicit "none", and a level the model does not take is
// dropped rather than sent: it would fail the request on most hosts.
//
// When the session has chosen no effort (req.Effort == ""), a flash-class
// model gets a light default instead of the endpoint's: those models reason
// deeply by default and bill the reasoning inside the output budget, and the
// measured waste is what this default claws back (see defaultEffortFor). A
// mechanical continuation step is held harder still to EffortNone, and falls
// back to the light default when its ladder has no "none" — the hold applies
// only to that defaulted level. An explicit session choice is never
// rewritten, not even down to a lower level, and non-flash models are
// untouched.
func (p *OpenAIProvider) applyEffort(body *oaiRequest, req StreamRequest) {
	if !req.Thinking {
		// An explicit "none" is the one level that does not need Thinking. It
		// says the call carries no reasoning at all, which an omitted field
		// does not: the endpoint's own default, or the level a gateway pins for
		// the task class, reasons anyway — inside an output budget sized for the
		// answer, so the answer never comes. Sent only where the model takes it;
		// an unknown ladder is left alone rather than guessed at, since a value
		// a host does not document is a failed request.
		if req.Effort == EffortNone && body.ReasoningEffort == "" {
			spec, write := p.effortPlan(body.Model)
			if write == nil && p.acceptsExplicitEffort(body.Model) {
				spec, write = EffortSpec{Levels: []string{EffortNone}}, writeOnOffAsEffort
			}
			if write != nil && spec.Allows(EffortNone) &&
				!effortRejected(p.id, body.Model, EffortNone) {
				write(body, EffortNone)
			}
		}
		return
	}
	spec, write := p.effortPlan(body.Model)
	level := req.Effort
	defaulted := level == ""
	if defaulted {
		level = defaultEffortFor(body.Model, spec)
		if level == "" {
			// Non-flash model: the endpoint's default applies, as before.
			return
		}
		if req.StepMechanical {
			level = EffortNone
		}
	}
	if write == nil && !defaulted && IsEffort(level) && p.acceptsExplicitEffort(body.Model) {
		// No ladder for this endpoint: the session's explicit choice is the
		// user saying what the endpoint takes. Send it in the protocol's
		// common spelling; a refusal is stripped and remembered below.
		spec, write = EffortSpec{Levels: []string{level}}, writeOnOffAsEffort
	}
	if write == nil || !spec.Allows(level) {
		// A level the model does not take is dropped rather than sent. A
		// mechanical step holding a level taken from the default path may keep
		// the light default when the ladder lacks "none" (glm-5.3-flash grades
		// low and up); an explicit session choice is never rewritten.
		if !defaulted || !req.StepMechanical || write == nil || !spec.Allows(EffortLow) {
			return
		}
		level = EffortLow
	}
	// A level this endpoint already refused is dropped rather than sent
	// again: the ladder said it takes it, the 400 said otherwise (StreamChat
	// records the refusal), and a resend would only repeat it.
	if effortRejected(p.id, body.Model, level) {
		return
	}
	write(body, level)
}

// defaultEffortFor is the effort ogcode asks for on a flash-class model the
// session has not chosen a depth for: "low" — those models reason deeply by
// default and bill the reasoning inside the output budget, roughly twice what
// a turn needs on ogx-deepseek-v4.1-flash.
//
// The catalogue's own default for the model stands where it is lighter than
// high: the "none" of gemini-2.5-flash-lite, the "minimal" of the flash-lite
// siblings and the "medium" of gemini-3.8-flash are what the vendor tuned the
// model to run at, so there is no deep default there to claw back. A recorded
// default of high or deeper IS the deep default — ogx-deepseek-v4.1-flash
// records high — and the low hold applies to it, as it does when nothing is
// recorded. Non-flash models always return "" (keep the endpoint's default),
// whether or not a default is recorded. Matched by id substring, as the
// catalogue's own flash ids all carry the name.
func defaultEffortFor(modelID string, spec EffortSpec) string {
	if !strings.Contains(strings.ToLower(modelID), "flash") {
		return ""
	}
	if d := effortDepth(spec.Default); d >= 0 && d < effortDepth(EffortHigh) {
		return spec.Default
	}
	return EffortLow
}

// listedModel finds a model in the provider's fetched catalogue.
func (p *OpenAIProvider) listedModel(id string) (ModelInfo, bool) {
	p.modelsMu.Lock()
	defer p.modelsMu.Unlock()
	for _, m := range p.cachedModels {
		if m.ID == id {
			return m, true
		}
	}
	return ModelInfo{}, false
}

var googleCatalogMemo = catalogMemo{build: func() catalogIndex {
	return newCatalogIndex(googleCatalogList())
}}

// googleCatalogModel looks up a Gemini model. Only Google's own entries
// answer: Gemma on the Gemini API takes thinking differently, and its mapping
// through the compatible endpoint is undocumented.
func googleCatalogModel(id string) (CatalogModel, bool) {
	return googleCatalogMemo.lookup(id)
}

// oaiReasoning is OpenRouter's reasoning control: a level, or the switch for
// models without levels.
type oaiReasoning struct {
	Effort  string `json:"effort,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
}

// oaiThinkingSwitch is the thinking: {type} object DeepSeek, Kimi, GLM and
// MiniMax take on their own APIs.
type oaiThinkingSwitch struct {
	Type string `json:"type"`
}
