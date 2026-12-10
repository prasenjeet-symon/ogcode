package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/agent"
	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/config"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/docindex"
	"github.com/prasenjeet-symon/ogcode/internal/filechange"
	"github.com/prasenjeet-symon/ogcode/internal/logging"
	"github.com/prasenjeet-symon/ogcode/internal/mcp"
	"github.com/prasenjeet-symon/ogcode/internal/modelcatalog"
	"github.com/prasenjeet-symon/ogcode/internal/note"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/search"
	"github.com/prasenjeet-symon/ogcode/internal/server"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/skill"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
	"github.com/prasenjeet-symon/ogcode/internal/usage"
	"github.com/spf13/cobra"
)

var (
	runAgentName    string
	runOutputFormat string
	runMaxTurns     int
	runModel        string
	runEffort       string
)

var runCmd = &cobra.Command{
	Use:   "run [prompt]",
	Short: "Run a one-shot agent prompt non-interactively (prints to stdout)",
	Example: `  ogcode run "add unit tests for auth.go"
  echo "explain this codebase" | ogcode run
  git diff | ogcode run --agent note "summarize these changes"`,
	RunE: runPrompt,
}

func init() {
	runCmd.Flags().StringVarP(&runAgentName, "agent", "a", "build", "Agent type: build, note, index, subagent or memory-recall (unknown names default to build)")
	runCmd.Flags().StringVarP(&runOutputFormat, "output-format", "o", "text", "Output format: text or json")
	runCmd.Flags().IntVar(&runMaxTurns, "max-turns", 0, "Maximum agent loop iterations; 0 means no limit")
	runCmd.Flags().StringVar(&runModel, "model", "", "Model ID override (e.g. claude-sonnet-4-5)")
	runCmd.Flags().StringVar(&runEffort, "effort", "", "Reasoning effort: none, on, minimal, low, medium, high, xhigh or max; a level the model does not take runs it at its default")
	rootCmd.AddCommand(runCmd)
}

func runPrompt(cmd *cobra.Command, args []string) error {
	// Collect prompt: positional args + piped stdin
	var parts []string
	if len(args) > 0 {
		parts = append(parts, strings.Join(args, " "))
	}
	if stat, _ := os.Stdin.Stat(); (stat.Mode() & os.ModeCharDevice) == 0 {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return fmt.Errorf("read stdin: %w", err)
		}
		if s := strings.TrimSpace(string(data)); s != "" {
			parts = append(parts, s)
		}
	}
	prompt := strings.TrimSpace(strings.Join(parts, "\n\n"))
	if prompt == "" {
		return fmt.Errorf("prompt required — pass as argument or pipe via stdin")
	}
	if runEffort != "" && !provider.IsEffort(runEffort) {
		return fmt.Errorf("unknown --effort %q: use none, on, minimal, low, medium, high, xhigh or max", runEffort)
	}

	dir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get working directory: %w", err)
	}
	if path := config.EnsureProjectFile(dir); path != "" {
		slog.Info("created project config file", "path", path)
	}

	// Open project DB
	dbPath := filepath.Join(dir, ".ogcode", "ogcode.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	// Hold the project's server lock for the run's life, so a `run` never
	// opens the database under a live server (or another run). Acquired
	// before either DB opens and deferred first here, it closes last.
	lock, err := acquireProjectLock(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	database, err := db.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer database.Close()

	// Open global config DB (provider keys stored here when set via UI)
	home, _ := os.UserHomeDir()
	globalDBPath := filepath.Join(home, ".ogcode", "config.db")
	if err := os.MkdirAll(filepath.Dir(globalDBPath), 0o755); err != nil {
		return fmt.Errorf("create global config dir: %w", err)
	}
	globalDatabase, err := db.Open(globalDBPath)
	if err != nil {
		return fmt.Errorf("open global config database: %w", err)
	}
	defer globalDatabase.Close()

	// The provider request ceiling is machine-wide: apply the stored preference
	// (the environment variable still wins) before any request is made.
	if _, err := session.ApplyProviderConcurrency(globalDatabase); err != nil {
		slog.Warn("apply provider concurrency", "err", err)
	}

	// Build provider registry — env vars take precedence over DB-stored keys
	dbProviderCfgs, _ := session.GetAllProviderConfigs(globalDatabase)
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

	// ogcode.json is read once, ahead of the registry built here — its
	// provider settings fill in below and its skills section is used further down.
	fullCfg := config.Load(dir)
	registry := provider.NewRegistry()
	if key := resolveKey(os.Getenv("ANTHROPIC_API_KEY"), "anthropic"); key != "" {
		baseURL := resolveBaseURL(os.Getenv("ANTHROPIC_BASE_URL"), "anthropic")
		if p, e := provider.NewProviderWithConfig("anthropic", key, baseURL); e == nil {
			registry.Register(p)
		}
	}
	if key := resolveKey(os.Getenv("OPENAI_API_KEY"), "openai"); key != "" {
		baseURL := resolveBaseURL(os.Getenv("OPENAI_BASE_URL"), "openai")
		if p, e := provider.NewProviderWithConfig("openai", key, baseURL); e == nil {
			registry.Register(p)
		}
	}
	if key := resolveKey(os.Getenv("OPENROUTER_API_KEY"), "openrouter"); key != "" {
		if p, e := provider.NewProviderWithConfig("openrouter", key, ""); e == nil {
			registry.Register(p)
		}
	}
	if key := resolveKey(os.Getenv("XAI_API_KEY"), provider.XAIProviderID); key != "" {
		baseURL := resolveBaseURL(os.Getenv("XAI_BASE_URL"), provider.XAIProviderID)
		if p, e := provider.NewProviderWithConfig(provider.XAIProviderID, key, baseURL); e == nil {
			registry.Register(p)
		}
	}
	ollamaKey := resolveKey(os.Getenv("OLLAMA_API_KEY"), "ollama")
	ollamaBaseURL := resolveBaseURL(os.Getenv("OLLAMA_BASE_URL"), "ollama")
	// Same fallback the server applies: a stale persisted endpoint yields to a
	// live one, and a machine with no local Ollama still finds a router.
	if os.Getenv("OLLAMA_BASE_URL") == "" {
		ollamaBaseURL = provider.PreferLiveOllamaEndpoint(ollamaBaseURL, provider.DetectOllama())
	}
	if ollamaKey != "" || ollamaBaseURL != "" {
		if p, e := provider.NewProviderWithConfig("ollama", ollamaKey, ollamaBaseURL); e == nil {
			registry.Register(p)
		}
	}
	// A connected OG Lab account runs inference through its gateway. Registered
	// whenever the link exists, not only with a plan: the gateway serves
	// ogx-free to every signed-in account. An empty model list is the only
	// unusable state, and it is not known here — the catalogue is fetched
	// asynchronously. ogx ranks last in ProviderPriority, so it never displaces
	// a provider the user configured.
	if acct, e := session.GetOGXAccount(globalDatabase); e == nil && acct != nil {
		if p, e := provider.NewOGXProvider(acct.Token); e == nil {
			registry.Register(p)
		}
	}

	// Extra OpenAI-compatible providers named in ogcode.json — an id beyond
	// the four first-party slots, connected by a baseUrl (config.CustomProviders).
	// Sorted for deterministic order; like every other provider here, an entry
	// that refuses to build is skipped with a warning, not fatal.
	customs := fullCfg.CustomProviders()
	customIDs := make([]string, 0, len(customs))
	for id := range customs {
		customIDs = append(customIDs, id)
	}
	sort.Strings(customIDs)
	for _, id := range customIDs {
		pc := customs[id]
		if p, err := provider.NewOpenAICompatibleProvider(id, pc.APIKey, pc.BaseURL, pc.Model, pc.Label); err == nil {
			registry.Register(p)
			slog.Info("registered custom provider", "id", id, "baseUrl", pc.BaseURL)
		} else {
			slog.Warn("skipped custom provider", "id", id, "err", err)
		}
	}

	// Seed each provider's catalogue from the persisted copy so a headless run
	// resolves a model without a live fetch. No background refresh here: the run
	// resolves its model and exits.
	if e := modelcatalog.Seed(registry, globalDatabase); e != nil {
		slog.Warn("seed model catalog failed", "err", e)
	}

	defaultProvider := registry.DefaultUsable()
	if defaultProvider == nil {
		return fmt.Errorf("no provider configured — set ANTHROPIC_API_KEY, OPENAI_API_KEY, OPENROUTER_API_KEY, XAI_API_KEY, or OLLAMA_BASE_URL")
	}

	// Tool registry. The core set is shared with the server (see
	// tool.RegisterCoreTools) — a headless run offers the build agent the same
	// prompt as an interactive one, so it has to offer the same tools. What
	// follows is only what this entry point wires itself.
	docindexStore := docindex.NewStore(database)
	toolRegistry := tool.NewRegistry()
	tool.RegisterCoreTools(toolRegistry, docindexStore)
	// query_sheet probes spreadsheets through the indexer's profiler — the
	// seam lives here because tool cannot import indexer.
	tool.SetSheetProfileLoader(server.SheetProfilesFromIndexer)

	// Skills, from the same ogcode.json whose provider settings the registry
	// above already consumed.
	skillCfg := fullCfg.Skills
	skillLoader := skill.NewLoader(skill.Config{
		Paths:       skillCfg.Paths,
		URLs:        skillCfg.URLs,
		Permissions: skillCfg.Permissions,
	})
	toolRegistry.Register(tool.NewSkillTool(skillLoader))

	// MCP servers: build the Manager now, then connect synchronously. The CLI
	// is a one-shot headless run (no UI/bus to surface an OAuth prompt), so the
	// eager connect preserves the prior behaviour — the agent's first step has
	// the tools in hand. Close is deferred so subprocesses are torn down when
	// runPrompt returns.
	mcpMgr, mcpErr := mcp.New(context.Background(), fullCfg)
	if mcpErr != nil {
		slog.Warn("mcp: manager construction failed", "err", mcpErr)
	}
	mcpTools, connErr := mcpMgr.Connect(context.Background())
	if connErr != nil {
		slog.Warn("mcp: one or more servers failed to connect", "err", connErr)
	}
	for _, t := range mcpTools {
		toolRegistry.Register(t)
	}
	defer mcpMgr.Close()

	b := bus.New(1024)
	store := session.NewStore(database)

	// Create session
	title := prompt
	if len(title) > 60 {
		title = title[:60] + "…"
	}
	sess := &session.Session{
		ID:          session.NewSessionID(),
		Directory:   dir,
		Title:       title,
		Model:       runModel,
		Effort:      runEffort,
		SessionType: runAgentName,
		CreatedAt:   session.Now(),
		UpdatedAt:   session.Now(),
	}
	if err := store.Create(sess); err != nil {
		return fmt.Errorf("create session: %w", err)
	}

	// Create user message + text part
	userMsg := &session.MessageInfo{
		ID:        session.NewMessageID(),
		SessionID: sess.ID,
		Role:      session.RoleUser,
		Agent:     runAgentName,
		CreatedAt: session.Now(),
	}
	if err := store.CreateMessage(userMsg); err != nil {
		return fmt.Errorf("create message: %w", err)
	}
	textData, _ := json.Marshal(session.TextPartData{Text: prompt})
	if err := store.CreatePart(&session.Part{
		ID:        session.NewPartID(),
		MessageID: userMsg.ID,
		SessionID: sess.ID,
		Type:      session.PartText,
		Data:      textData,
		CreatedAt: session.Now(),
		UpdatedAt: session.Now(),
	}); err != nil {
		return fmt.Errorf("create message part: %w", err)
	}

	// Subscribe before starting loop so no events are missed
	events := b.SubscribeAll()
	defer b.Unsubscribe(events)

	// Web search, on the same terms as the server: OGCODE_SEARCH_ENABLED wins
	// when set, otherwise the settings-screen toggle decides, and an unreadable
	// database leaves search on rather than silently stripping the tools.
	//
	// A headless run gets this for the same reason it gets the core toolset: it
	// hands the build agent the identical system prompt, and that prompt tells
	// the agent to reach for deep_search rather than guess at an API or a
	// version. Without a bridge here the instruction was unfollowable — the tool
	// was never registered, so the model was never offered it.
	searchCfg, err := session.GetSearchConfig(globalDatabase)
	if err != nil {
		slog.Warn("failed to read search config from DB; leaving web search enabled on the native engine", "err", err)
		searchCfg = session.DefaultSearchConfig()
	}
	// Same EnvBool terms as the server: a recognised value wins, an unset or
	// unrecognised one leaves the stored toggle in force.
	searchEnabled := session.EnvBool("OGCODE_SEARCH_ENABLED", searchCfg.Enabled)
	// The same persistent cache the server opens, resolved by the same helper, so
	// a headless run reuses what the server (or an earlier run) already fetched
	// rather than paying for the same page twice. globalDatabase is already open
	// here for the search config and the usage ledger, so this needs no new
	// handle; a failure leaves it nil, which reads as "caching off". No sweep
	// ticker: a run outlives nothing, and OpenWebCache sweeps once on the way in.
	webCache := server.OpenWebCache(globalDatabase, searchCfg)
	defer webCache.Close()
	// Only ever assign a non-nil implementation: Backend is an interface, and a
	// typed-nil would compare != nil and get dead tools registered against it.
	var searchBridge search.Backend
	if searchEnabled {
		searchBridge = search.WithCache(search.BuildBackend(searchCfg.Provider, searchCfg.TavilyAPIKey, searchCfg.Browser), webCache)
		// Close the bridge when the run ends so a Chromium backend releases
		// its temporary profile directories instead of leaking them per run.
		// Registered after webCache's defer, so it runs first (LIFO).
		if closer, ok := searchBridge.(io.Closer); ok {
			defer closer.Close()
		}
		toolRegistry.Register(tool.WebSearchTool{Bridge: searchBridge})
		toolRegistry.Register(tool.FetchPageTool{Bridge: searchBridge})
	} else {
		slog.Info("web search disabled by configuration")
	}

	// Headless runs spend like any other, so they go to the global ledger too,
	// after the workspace's older history is copied in (once per workspace).
	ledger := usage.NewLedger(globalDatabase, dir)
	if _, _, err := ledger.Backfill(store); err != nil {
		slog.Warn("usage ledger backfill", "err", err)
	}
	ledger.SetHosts(registry.EndpointHost)
	// A headless run is uncapped unless --max-turns says otherwise, matching
	// OpenCode's unset-by-default Infinity. RunLoop reads 0 as "use the default
	// budget", so the CLI has to ask for the unbounded loop explicitly.
	maxSteps := runMaxTurns
	if maxSteps <= 0 {
		maxSteps = agent.MaxStepsUncapped
	}
	// The file-change gate reads and writes the project DB, so a server running
	// in the same directory sees what this run changed and a restart re-seeds the
	// gate. A one-shot run has no board handle, so a refusal names a session by
	// its id.
	fileStore := filechange.Open(database, dir)
	fileLog := filechange.NewLog(context.Background(), fileStore)
	lr := &agent.LoopRunner{
		Store:           store,
		Usage:           ledger,
		Bus:             b,
		Registry:        registry,
		DefaultProvider: defaultProvider,
		Tools:           toolRegistry,
		Dir:             dir,
		MaxSteps:        maxSteps,
		Skills:          skillLoader,
		FileLog:         fileLog,
		SearchBridge:    searchBridge,
		SearchFetchTopK: searchCfg.FetchTopK,
		SearchPageChars: searchCfg.PageChars,
		// Same reporter the server wires. Without it indexedFiles stays -1, the
		// index-status line is omitted, and a headless run in an unindexed
		// project is left with a prompt that mandates codebase_map and no line
		// telling it the index is empty — it has to spend a call finding out.
		IndexedFileCount: func(dir string) int {
			paths, err := docindexStore.ListDocPaths(dir)
			if err != nil {
				// Unknown beats wrong: -1 omits the line and leaves the agent on
				// the probe-and-recover path rather than asserting "not indexed"
				// about a project that may well be.
				slog.Warn("index status lookup failed, omitting from prompt", "dir", dir, "err", err)
				return -1
			}
			return len(paths)
		},
		// Image analysis (analyze_image) consults the machine-wide image model
		// preference when set, falling back to the active session's model.
		ImageModel: func() (string, string) {
			pref, err := session.GetImageModel(globalDatabase)
			if err != nil {
				return "", ""
			}
			return pref.Model, pref.ProviderID
		},
	}
	// The note store rides the project DB the run already opened, so a
	// create_note delegation lands in the same .ogcode/notes/ the server's
	// Wiki reads — and the loop's note finalizer has somewhere to write.
	lr.NoteStore = note.NewStore(database)

	// Register the tools that close over the runner now that it exists (the
	// build agent advertises both, so they must resolve to avoid an "unknown
	// tool" result). deep_search is skipped when there is no bridge behind it —
	// registering it would offer the model a call that can only fail.
	toolRegistry.Register(tool.TaskTool{Run: lr.RunTaskSession})
	// create_note is asynchronous even headless: it starts the note detached
	// and returns at once. runPrompt drains pending notes before printing
	// its result, so process exit never orphans a half-written page.
	toolRegistry.Register(tool.CreateNoteTool{
		Run: lr.StartNoteSession,
	})
	if searchBridge != nil {
		toolRegistry.Register(tool.DeepSearchTool{Run: lr.RunSearchSession, Cache: webCache})
	}
	// analyze_image is a one-shot vision call, not a search pipeline: it has no
	// bridge to gate on, and the cache is optional (nil webCache skips caching).
	toolRegistry.Register(tool.AnalyzeImageTool{
		Run:          lr.RunVisionSession,
		ResolveModel: lr.ResolveVisionModel,
		Cache:        webCache,
	})
	// analyze_video is the same one-shot shape, one level up: local ffmpeg
	// extraction plus a chunked vision call, no bridge to gate on.
	toolRegistry.Register(tool.AnalyzeVideoTool{
		Run:          lr.RunVideoSession,
		ResolveModel: lr.ResolveVisionModel,
		Cache:        webCache,
	})
	// skill_mcp_tool_matcher is the pull path beside update_intent's push path:
	// the same catalogue, asked about the work in front of the agent.
	toolRegistry.Register(tool.SkillMCPToolMatcher{Find: lr.MatchCapabilities})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	price := runPrice(registry, runModel)

	loopDone := make(chan error, 1)
	go func() {
		loopDone <- lr.RunLoop(ctx, sess.ID, runAgentName, 0, 0)
	}()

	// Collect and stream text output from bus events
	partPrinted := make(map[session.PartID]int) // tracks chars already written per part
	var fullText strings.Builder

	for {
		select {
		case evt, ok := <-events:
			if !ok {
				lr.WaitPendingNotes()
				return printResult(&fullText, store, sess.ID, runModel, price, runOutputFormat)
			}
			switch evt.Type {
			case "message.part.updated":
				var props struct {
					SessionID string `json:"sessionId"`
					PartID    string `json:"partId"`
				}
				if json.Unmarshal(evt.Properties, &props) != nil || props.SessionID != string(sess.ID) {
					continue
				}
				part, err := store.GetPart(session.PartID(props.PartID))
				if err != nil || part == nil || part.Type != session.PartText {
					continue
				}
				var td session.TextPartData
				if json.Unmarshal(part.Data, &td) != nil {
					continue
				}
				prev := partPrinted[part.ID]
				if newChars := td.Text[prev:]; newChars != "" {
					if runOutputFormat == "text" {
						fmt.Print(newChars)
					}
					fullText.WriteString(newChars)
					partPrinted[part.ID] = len(td.Text)
				}
			case "loop.done":
				var props struct {
					SessionID string `json:"sessionId"`
				}
				if json.Unmarshal(evt.Properties, &props) != nil {
					continue
				}
				if props.SessionID == string(sess.ID) {
					lr.WaitPendingNotes()
					return printResult(&fullText, store, sess.ID, runModel, price, runOutputFormat)
				}
			}
		case err := <-loopDone:
			if err != nil {
				return err
			}
			lr.WaitPendingNotes()
			return printResult(&fullText, store, sess.ID, runModel, price, runOutputFormat)
		}
	}
}

// runTokens is the token breakdown a run reports, summed over every assistant
// turn. The JSON names are fixed independently of session.TokenCounts so an
// external harness parsing this output does not break if the internal struct
// is renamed.
type runTokens struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	Reasoning  int `json:"reasoning"`
	CacheRead  int `json:"cache_read"`
	CacheWrite int `json:"cache_write"`
	// Utility is the token subtotal spent outside the main step loop (title
	// generation, command risk assessment, context compaction, sub-agents, deep
	// search, turn-memory summaries). It is also folded into the component fields
	// above, so Total and cost already include it; this reports how much of that
	// was utility work. Total counts cache reads (see TokenCounts.Consumed).
	Utility int `json:"utility"`
	// Effective is Total without cache reads: the tokens the run spent fresh
	// (see TokenCounts.Effective), the figure the web token pill leads with.
	Effective int `json:"effective"`
	Total     int `json:"total"`
}

// runResult is the JSON document `--output-format json` prints.
type runResult struct {
	Result    string    `json:"result"`
	SessionID string    `json:"session_id"`
	Model     string    `json:"model,omitempty"`
	NumTurns  int       `json:"num_turns"`
	Finish    string    `json:"finish,omitempty"`
	Tokens    runTokens `json:"tokens"`
	// CostUSD is null rather than 0 when it cannot be established, so a
	// consumer can tell "not priced" from "free".
	CostUSD *float64 `json:"cost_usd"`
}

// Cache-token prices as a multiple of the model's base input price, used only
// when the catalogue does not publish the model's own cache prices. The one
// definition lives beside ModelPrice.Cost, which applies them.
const (
	cacheWriteMultiplier = provider.CacheWriteMultiplier
	cacheReadMultiplier  = provider.CacheReadMultiplier
)

// allTurnsLimit is a ceiling, not a page size — every message of the session is
// wanted. A capped run cannot approach it, and even an uncapped one would need
// roughly half a million steps (two messages each) to reach it.
const allTurnsLimit = 1_000_000

// collectUsage sums the per-turn counts the loop recorded on assistant
// messages and returns the last finish reason, which distinguishes a run that
// stopped because the model was done from one that hit --max-turns.
func collectUsage(store *session.Store, sessionID session.SessionID) (tokens runTokens, turns int, finish string) {
	msgs, err := store.GetMessages(sessionID, "", allTurnsLimit)
	if err != nil {
		slog.Warn("usage: could not read messages", "err", err)
		return tokens, 0, ""
	}
	for _, m := range msgs {
		if m.Info.Role != session.RoleAssistant {
			continue
		}
		turns++
		if m.Info.Finish != nil {
			finish = *m.Info.Finish
		}
		t := m.Info.Tokens
		if t == nil {
			continue
		}
		tokens.Input += t.Input
		tokens.Output += t.Output
		tokens.Reasoning += t.Reasoning
		tokens.CacheRead += t.CacheRead
		tokens.CacheWrite += t.CacheWrite
		// Every token each step consumed, cache reads included, which is what
		// the provider reports as total_tokens and bills for.
		tokens.Total += t.Consumed()
		tokens.Effective += t.Effective()
	}
	// Utility work (titles, risk checks, compaction, sub-agents, deep search,
	// turn-memory summaries) spends tokens of its own that the loop accumulates
	// on the session row rather than on a message. Fold them into the components
	// so the cost and Total formulas include them, and record the utility
	// subtotal so the caller can see how much that was.
	if sess, err := store.Get(sessionID); err == nil && sess != nil && sess.UtilityTokens != nil {
		u := sess.UtilityTokens
		tokens.Input += u.Input
		tokens.Output += u.Output
		tokens.Reasoning += u.Reasoning
		tokens.CacheRead += u.CacheRead
		tokens.CacheWrite += u.CacheWrite
		tokens.Total += u.Consumed()
		tokens.Effective += u.Effective()
		tokens.Utility = u.Consumed()
	}
	return tokens, turns, finish
}

// runPrice is what the run's model costs where it runs (see
// Registry.PriceOn), or nil when there is nothing to quote: with no --model the
// provider applies its own default and the CLI never learns which model
// answered; local and subscription providers bill nothing per token; and a
// model neither its provider nor the catalogue prices is unknown, not free.
func runPrice(reg *provider.Registry, modelID string) *provider.ModelPrice {
	if modelID == "" {
		return nil
	}
	p := reg.ResolveProvider(modelID)
	if p == nil {
		return nil
	}
	price, ok := reg.PriceOn(p.ID(), modelID)
	if !ok {
		return nil
	}
	return &price
}

// estimateCost prices a run, or returns nil when there is no price. Reasoning
// tokens are not added separately — providers bill them inside the output
// count, which is why TokenCounts.Total excludes them too.
func estimateCost(t runTokens, price *provider.ModelPrice) *float64 {
	if price == nil {
		return nil
	}
	cost := price.Cost(t.Input, t.Output, t.CacheRead, t.CacheWrite)
	return &cost
}

func printResult(text *strings.Builder, store *session.Store, sessionID session.SessionID, modelID string, price *provider.ModelPrice, format string) error {
	tokens, turns, finish := collectUsage(store, sessionID)
	cost := estimateCost(tokens, price)

	switch format {
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(runResult{
			Result:    text.String(),
			SessionID: string(sessionID),
			Model:     modelID,
			NumTurns:  turns,
			Finish:    finish,
			Tokens:    tokens,
			CostUSD:   cost,
		})
	default: // text
		fmt.Println() // trailing newline after streamed output
		// Summary goes to stderr: stdout is the agent's answer, and a caller
		// piping it should not have to strip this off.
		costStr := "n/a"
		if cost != nil {
			costStr = fmt.Sprintf("$%.4f", *cost)
		}
		fmt.Fprintf(os.Stderr, "turns=%d finish=%s in=%d out=%d cache_read=%d cache_write=%d utility=%d effective=%d total=%d cost=%s\n",
			turns, finish, tokens.Input, tokens.Output, tokens.CacheRead, tokens.CacheWrite, tokens.Utility, tokens.Effective, tokens.Total, costStr)
		// The loop records a failed turn on the message rather than returning
		// it, and the retries that led there went to the log file, so name the
		// failure here and point at the file for the rest.
		if finish == "error" {
			if msg := runError(store, sessionID); msg != "" {
				fmt.Fprintf(os.Stderr, "error: %s\n", logging.Scrub(msg))
			}
			if p := logPath(); p != "" {
				fmt.Fprintf(os.Stderr, "Logs: %s\n", p)
			}
		}
		return nil
	}
}

// runError is the error the run's last failed assistant message recorded.
func runError(store *session.Store, sessionID session.SessionID) string {
	msgs, err := store.GetMessages(sessionID, "", allTurnsLimit)
	if err != nil {
		return ""
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if m := msgs[i].Info; m.Role == session.RoleAssistant && m.Error != nil && *m.Error != "" {
			return *m.Error
		}
	}
	return ""
}
