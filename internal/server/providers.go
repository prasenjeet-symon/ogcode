package server

import (
	"log/slog"
	"os"
	"sort"

	"github.com/prasenjeet-symon/ogcode/internal/config"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// LoadProviders builds the set of available LLM providers from DB-stored
// credentials and environment variables (env takes precedence). It is used both
// at startup and by reloadProviders to apply credential changes without a
// restart. Requires globalDB to be initialized (already open; never opened or
// closed here).
func LoadProviders(globalDB *db.DB, dir string) map[string]provider.Provider {
	providers := make(map[string]provider.Provider)

	dbProviderCfgs, err := session.GetAllProviderConfigs(globalDB)
	if err != nil {
		slog.Warn("failed to load provider configs from DB", "err", err)
	}
	dbProviderMap := make(map[string]*session.ProviderConfig)
	for _, c := range dbProviderCfgs {
		dbProviderMap[c.ProviderID] = c
	}
	resolveKey := func(envKey, providerID string) string {
		if envKey != "" {
			return envKey
		}
		if c, ok := dbProviderMap[providerID]; ok {
			return c.APIKey
		}
		return ""
	}
	resolveBaseURL := func(envURL, providerID string) string {
		if envURL != "" {
			return envURL
		}
		if c, ok := dbProviderMap[providerID]; ok {
			return c.BaseURL
		}
		return ""
	}

	for _, lane := range []struct{ id, envKey, envGatewayURL string }{
		{provider.OpenCodeProviderID, "OPENCODE_GO_API_KEY", "OPENCODE_GO_GATEWAY_URL"},
		{provider.OpenCodeZenProviderID, "OPENCODE_ZEN_API_KEY", "OPENCODE_ZEN_GATEWAY_URL"},
	} {
		// Env wins over the DB row, like every other first-party slot: a
		// headache-free OPENCODE_*_API_KEY export needs no settings click.
		// Key and endpoint resolve independently: an env key must not
		// discard a saved endpoint, and an env endpoint must not need an
		// env key alongside it.
		key := os.Getenv(lane.envKey)
		if key == "" {
			if c, ok := dbProviderMap[lane.id]; ok {
				key = c.APIKey
			}
		}
		baseURL := os.Getenv(lane.envGatewayURL)
		if baseURL == "" {
			if c, ok := dbProviderMap[lane.id]; ok {
				baseURL = c.BaseURL
			}
		}
		// The vendor documents a single OPENCODE_API_KEY for both lanes — a
		// Console key reaches every model it can serve. Either lane-specific
		// key wins over it; without one the shared key serves both.
		if key == "" {
			key = os.Getenv("OPENCODE_API_KEY")
		}
		if key == "" {
			continue
		}
		if p, err := provider.NewProviderWithConfig(lane.id, key, baseURL); err == nil {
			providers[lane.id] = p
			slog.Info("registered opencode provider", "id", lane.id)
		} else {
			slog.Warn("skipped opencode provider", "id", lane.id, "err", err)
		}
	}
	if key := resolveKey(os.Getenv("ANTHROPIC_API_KEY"), "anthropic"); key != "" {
		baseURL := resolveBaseURL(os.Getenv("ANTHROPIC_BASE_URL"), "anthropic")
		p, _ := provider.NewProviderWithConfig("anthropic", key, baseURL)
		providers["anthropic"] = p
		slog.Info("registered anthropic provider")
	}
	if key := resolveKey(os.Getenv("OPENAI_API_KEY"), "openai"); key != "" {
		baseURL := resolveBaseURL(os.Getenv("OPENAI_BASE_URL"), "openai")
		p, _ := provider.NewProviderWithConfig("openai", key, baseURL)
		providers["openai"] = p
		slog.Info("registered openai provider")
	}
	if key := resolveKey(os.Getenv("OPENROUTER_API_KEY"), "openrouter"); key != "" {
		p, _ := provider.NewProviderWithConfig("openrouter", key, "")
		providers["openrouter"] = p
		slog.Info("registered openrouter provider")
	}
	// xAI's own slot: XAI_API_KEY (env) or the DB row the settings page saved
	// for it. Registered before the vendor-slot pass below, which skips ids
	// already claimed — so a pre-existing xai vendor tab keeps its saved
	// endpoint/key and this slot only takes the id when nothing else holds it.
	// The base URL resolves like the key: XAI_BASE_URL / DB row, else the
	// xAI default the constructor ships.
	if key := resolveKey(os.Getenv("XAI_API_KEY"), provider.XAIProviderID); key != "" {
		baseURL := resolveBaseURL(os.Getenv("XAI_BASE_URL"), provider.XAIProviderID)
		p, _ := provider.NewProviderWithConfig(provider.XAIProviderID, key, baseURL)
		providers[provider.XAIProviderID] = p
		slog.Info("registered xai provider")
	}
	ollamaKey := resolveKey(os.Getenv("OLLAMA_API_KEY"), "ollama")
	ollamaBaseURL := resolveBaseURL(os.Getenv("OLLAMA_BASE_URL"), "ollama")
	// Detect a running/installed local Ollama instance. Registration is
	// driven by the live health probe + $PATH binary lookup (cross-platform),
	// replacing the old hardcoded /usr/local/bin + /opt/homebrew path checks.
	// The provider is registered when any of: an explicit key/base URL is set,
	// the binary is on $PATH, or the Ollama server responds to a health probe.
	ollamaStatus := provider.DetectOllama()
	// A base URL persisted from an earlier launch must not permanently shadow a
	// live endpoint that detection just found. Without this, a row written when
	// local Ollama was installed keeps pointing at a dead localhost:11434 even
	// after the user has moved to a router. An explicit OLLAMA_BASE_URL stays
	// authoritative and is never second-guessed.
	if os.Getenv("OLLAMA_BASE_URL") == "" {
		if live := provider.PreferLiveOllamaEndpoint(ollamaBaseURL, ollamaStatus); live != ollamaBaseURL {
			slog.Info("persisted ollama endpoint is not responding; using detected endpoint",
				"stale", ollamaBaseURL, "detected", live)
			ollamaBaseURL = live
		}
	}
	ollamaDetected := ollamaKey != "" || ollamaBaseURL != "" || ollamaStatus.Installed || ollamaStatus.Running
	if ollamaDetected {
		if ollamaBaseURL == "" {
			ollamaBaseURL = ollamaStatus.BaseURL
		}
		if ollamaKey != "" && ollamaBaseURL == "" {
			slog.Warn("Ollama API key is set but no base URL configured; using http://localhost:11434/v1")
		}
		p, _ := provider.NewProviderWithConfig("ollama", ollamaKey, ollamaBaseURL)
		providers["ollama"] = p
		slog.Info("registered ollama provider",
			"installed", ollamaStatus.Installed, "running", ollamaStatus.Running, "baseUrl", ollamaBaseURL)

		// Auto-persist a lightweight Ollama config (base URL only, no API key) on
		// first detection so that subsequent launches treat Ollama as already
		// "configured" even when the server is not currently running. This prevents
		// the onboarding gate from bouncing the user back to the wizard when Ollama
		// is merely stopped (not uninstalled). We only insert when no row exists yet
		// so we never clobber a user-saved key or custom base URL.
		// A row may exist for its per-provider settings (max concurrency) with
		// an empty base URL; treat that as nothing saved yet so detection still
		// persists the endpoint without clobbering a user-saved key.
		if c, exists := dbProviderMap["ollama"]; (!exists || c.BaseURL == "") && ollamaBaseURL != "" {
			if err := session.SetProviderConfig(globalDB, &session.ProviderConfig{
				ProviderID: "ollama",
				APIKey:     "",
				BaseURL:    ollamaBaseURL,
			}); err != nil {
				slog.Warn("failed to auto-persist ollama config", "err", err)
			} else {
				slog.Info("auto-persisted ollama provider config (base URL only)")
			}
		}
	}
	// OGX: a connected OG Lab account, whose gateway serves the models the plan
	// grants plus ogx-free, the model every signed-in account is served plan or
	// not. Registered whenever the link exists: a planless link is usable now,
	// and an empty model list — the only unusable state — is not known here,
	// because the catalogue is fetched asynchronously. Nothing is lost by
	// registering early: ogx ranks last in ProviderPriority, so it never
	// displaces a provider the user configured.
	if acct, err := session.GetOGXAccount(globalDB); err != nil {
		slog.Warn("failed to load ogx account", "err", err)
	} else if acct != nil {
		if p, err := provider.NewOGXProvider(acct.Token); err == nil {
			providers[provider.OGXProviderID] = p
			slog.Info("registered ogx provider", "plan", acct.Plan)
		}
	}

	// Extra OpenAI-compatible providers named in ogcode.json — an id beyond
	// the four first-party slots, connected by a baseUrl (see
	// config.Config.CustomProviders). Sorted for deterministic log order; like
	// every other provider here, an entry that refuses to build is skipped
	// with a warning, not fatal. Reloaded together with the rest, so an edit
	// to the file takes effect on the next reloadProviders.
	customs := config.Load(dir).CustomProviders()
	customIDs := make([]string, 0, len(customs))
	for id := range customs {
		customIDs = append(customIDs, id)
	}
	sort.Strings(customIDs)
	for _, id := range customIDs {
		pc := customs[id]
		if _, taken := providers[id]; taken {
			continue // the first-party xai slot above already claimed this id
		}
		p, err := provider.NewOpenAICompatibleProvider(id, pc.APIKey, pc.BaseURL, pc.Model, pc.Label)
		if err != nil {
			slog.Warn("skipped custom provider", "id", id, "err", err)
			continue
		}
		providers[id] = p
		slog.Info("registered custom provider", "id", id, "baseUrl", pc.BaseURL)
	}

	// Vendor slots saved in the DB — OpenAI-compatible endpoints the settings
	// page stored under their own id, beyond the first-party slots and ogx.
	// Unlike the ogcode.json customs above they may carry no API key (a local
	// vLLM or LM Studio answers without one), but like everything else here
	// they need a base URL: without one there is nothing to point at. A
	// first-party id is never re-claimed from this table — its builtin
	// registration above owns the id — and an ogcode.json custom of the same
	// id keeps its earlier registration, the file entry outranking a stale DB
	// row. Sorted for a deterministic log order; an entry that refuses to
	// build is skipped with a warning, not fatal, like the customs loop.
	firstParty := make(map[string]bool, len(knownProviders)+1)
	for _, id := range knownProviders {
		firstParty[id] = true
	}
	vendorIDs := make([]string, 0, len(dbProviderMap))
	for id, c := range dbProviderMap {
		if firstParty[id] || id == provider.OGXProviderID || c.BaseURL == "" {
			continue
		}
		if _, already := providers[id]; already {
			continue
		}
		vendorIDs = append(vendorIDs, id)
	}
	sort.Strings(vendorIDs)
	for _, id := range vendorIDs {
		c := dbProviderMap[id]
		// The collection groups this slot's models in the picker: the preset
		// name the endpoint implies (CollectionForBaseURL) when the host is
		// one, else the slot's own id — an arbitrary endpoint still gets a
		// grouping, and all its models under one.
		label := provider.CollectionForBaseURL(c.BaseURL)
		if label == "" {
			label = id
		}
		p, err := provider.NewOpenAICompatibleProvider(id, c.APIKey, c.BaseURL, "", label)
		if err != nil {
			slog.Warn("skipped vendor provider", "id", id, "err", err)
			continue
		}
		providers[id] = p
		slog.Info("registered vendor provider", "id", id, "baseUrl", c.BaseURL)
	}

	return providers
}

// RegisterModelPreferences loads model preferences from the global DB and
// registers what the user configured: a custom model's routing and whole
// definition, and on a listed model the window, ceiling, price and image
// support they edited in over the catalogue's own facts. A failed read warns
// and registers nothing (best-effort, like the server's boot path).
func RegisterModelPreferences(reg *provider.Registry, globalDB *db.DB) {
	prefs, err := session.GetModelPreferences(globalDB)
	if err != nil {
		slog.Warn("failed to load model preferences", "err", err)
		return
	}
	for _, p := range prefs {
		// registerModelConfig's body with reg for s.registry.
		info := provider.CustomModelInfo{
			ProviderID:          p.ProviderID,
			ContextWindow:       p.ContextWindow,
			MaxOutputTokens:     p.MaxOutputTokens,
			InputPricePerM:      p.InputPricePerM,
			OutputPricePerM:     p.OutputPricePerM,
			CacheReadPricePerM:  p.CacheReadPricePerM,
			CacheWritePricePerM: p.CacheWritePricePerM,
			SupportsImages:      p.SupportsImages,
			SupportsAudio:       p.SupportsAudio,
			Efforts:             p.Efforts,
			DefaultEffort:       p.DefaultEffort,
			EffortField:         p.EffortField,
		}
		if p.IsCustom {
			reg.RegisterCustomModelInfo(p.ID, info)
		} else {
			reg.SetModelOverride(p.ID, info)
		}
		if p.IsCustom {
			slog.Info("registered custom model", "id", p.ID, "provider", p.ProviderID)
		}
	}
}

// ApplyModelWindows registers every context window ogcode.json's "models"
// block declares on reg. A declared window is authoritative — like one the user
// set in Settings -> Models — so the agent loop's compaction threshold and the
// context meter use it even when the model is absent from the catalogue and the
// endpoint's listing omits it. nil config or registry is a no-op.
func ApplyModelWindows(reg *provider.Registry, cfg *config.Config) {
	if reg == nil || cfg == nil {
		return
	}
	for id, window := range cfg.ModelWindows() {
		reg.SetConfiguredContextWindow(id, window)
	}
}

// DefaultModelFor returns the model a fresh session would preselect for p:
// the first model flagged Default, else the first ActiveByDefault, else the
// first model. "" when p is nil or serves no models.
func DefaultModelFor(p provider.Provider) string {
	if p == nil {
		return ""
	}
	models := p.Models()
	if len(models) == 0 {
		return ""
	}
	for _, m := range models {
		if m.Default {
			return m.ID
		}
	}
	for _, m := range models {
		if m.ActiveByDefault {
			return m.ID
		}
	}
	return models[0].ID
}
