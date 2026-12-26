package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/agent"
	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/config"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/docindex"
	"github.com/prasenjeet-symon/ogcode/internal/filechange"
	"github.com/prasenjeet-symon/ogcode/internal/indexer"
	"github.com/prasenjeet-symon/ogcode/internal/logging"
	"github.com/prasenjeet-symon/ogcode/internal/mcp"
	"github.com/prasenjeet-symon/ogcode/internal/memfile"
	"github.com/prasenjeet-symon/ogcode/internal/modelcatalog"
	"github.com/prasenjeet-symon/ogcode/internal/note"
	"github.com/prasenjeet-symon/ogcode/internal/permission"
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
	runYes          bool
	runTimeout      time.Duration
	runEphemeral    bool
)

// errRunReported marks an error printResult (or a branch that already printed
// its own line) has described on stderr. runPrompt's wrapper stays silent for
// it, so a failed run prints exactly one error line — printResult's, which
// carries the Logs pointer — instead of that plus cobra's (audit #2 #8).
var errRunReported = errors.New("run already reported")

var runCmd = &cobra.Command{
	Use:   "run [prompt]",
	Short: "Run a one-shot agent prompt non-interactively (prints to stdout)",
	// A failed run is not a usage mistake: printResult already wrote the
	// result and the error to stderr, so cobra's usage dump would only
	// bury them. Matches the other long-running commands.
	SilenceUsage: true,
	// runPrompt's wrapper prints the single error line itself (see
	// errRunReported); cobra's would only duplicate printResult's.
	SilenceErrors: true,
	Example: `  ogcode run "add unit tests for auth.go"
  echo "explain this codebase" | ogcode run
  git diff | ogcode run --agent note "summarize these changes"`,
	RunE: runPrompt,
}

func init() {
	runCmd.Flags().StringVarP(&runAgentName, "agent", "a", "build", "Agent type: build, note, index, subagent or memory-recall")
	runCmd.Flags().StringVarP(&runOutputFormat, "output-format", "o", "text", "Output format: text or json")
	runCmd.Flags().IntVar(&runMaxTurns, "max-turns", 0, "Maximum agent loop iterations; 0 means no limit")
	runCmd.Flags().BoolVar(&runYes, "yes", false, "Run without permission prompts: no headless permission gate (legacy ungated behaviour; stored deny rules are not honoured)")
	runCmd.Flags().StringVar(&runModel, "model", "", "Model ID override (e.g. claude-sonnet-4-5)")
	runCmd.Flags().StringVar(&runEffort, "effort", "", "Reasoning effort: none, on, minimal, low, medium, high, xhigh or max; a level the model does not take runs it at its default")
	runCmd.Flags().DurationVar(&runTimeout, "timeout", 0, "Wall-clock bound for the run (e.g. 30s, 2m); 0 means no bound. On expiry the run is drained and reported as aborted")
	runCmd.Flags().BoolVar(&runEphemeral, "ephemeral", false, "Delete the run's session when it ends, leaving no row in the project DB (notes it created still persist)")
	rootCmd.AddCommand(runCmd)
}

// runAgents is the set of agent ids `ogcode run --agent` accepts, in the
// order help and errors list them.
var runAgents = []string{"build", "note", "index", "subagent", "memory-recall"}

// resolveRunAgent validates a --agent name (case-insensitive, surrounding
// space ignored) against runAgents and returns the resolved agent id the run
// stores on its session. An unknown name is an error rather than a silent
// fall-back to build: a harness that asked for a note agent must not quietly
// get a build agent's permissions and tools.
func resolveRunAgent(name string) (string, error) {
	id := strings.ToLower(strings.TrimSpace(name))
	for _, valid := range runAgents {
		if id == valid {
			return valid, nil
		}
	}
	return "", fmt.Errorf("unknown --agent %q: use one of %s", name, strings.Join(runAgents, ", "))
}

func runPrompt(cmd *cobra.Command, args []string) error {
	if err := runPromptInner(cmd, args); err != nil {
		// Single error line (audit #2 #8): branches that already printed their
		// own line — printResult's, with its Logs pointer — stay silent here;
		// SilenceErrors keeps cobra from adding a second.
		if !errors.Is(err, errRunReported) {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
		return err
	}
	return nil
}

func runPromptInner(cmd *cobra.Command, args []string) error {
	runStart := time.Now()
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
	if runOutputFormat != "text" && runOutputFormat != "json" {
		return fmt.Errorf("unknown --output-format %q: use text or json", runOutputFormat)
	}
	if runMaxTurns < 0 {
		return fmt.Errorf("--max-turns must be >= 0 (0 means no limit), got %d", runMaxTurns)
	}
	if runTimeout < 0 {
		return fmt.Errorf("--timeout must be >= 0 (0 means no bound), got %s", runTimeout)
	}
	resolvedAgent, err := resolveRunAgent(runAgentName)
	if err != nil {
		return err
	}
	// --agent index as a top-level run is near-useless (audit #2 #13): the
	// indexer drives its own sessions with supplied corpora, and the result
	// text is usually empty because the answer IS the tool call. Reject it
	// with a pointer to the real door instead of spending a run producing
	// nothing parseable. (The index AGENT still runs inside `ogcode index`.)
	if resolvedAgent == "index" {
		return fmt.Errorf("--agent index is not a runnable one-shot agent — use `ogcode index` to build the project index")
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

	// Load the stored outbound proxy before any provider call, exactly as
	// the server does — a headless `ogcode run` behind a region block
	// needs the same tunnel route, and the environment still wins.
	if _, err := session.ApplyProxyConfig(globalDatabase); err != nil {
		slog.Warn("apply proxy config", "err", err)
	}

	// ogcode.json is read once, ahead of the registry built here — its skills
	// section is used further down; its provider settings are read by the shared
	// loader below, exactly as the server reads them. The loader is the server's
	// own, so a headless run resolves the same providers, custom models and
	// model preferences an interactive session would.
	fullCfg := config.Load(dir)
	registry := provider.NewRegistry()
	for _, p := range server.LoadProviders(globalDatabase, dir) {
		if p != nil {
			registry.Register(p)
		}
	}
	server.RegisterModelPreferences(registry, globalDatabase)
	server.ApplyModelWindows(registry, fullCfg)

	// Seed each provider's catalogue from the persisted copy so a headless run
	// resolves a model without a live fetch.
	seeded := map[string]bool{}
	if e := modelcatalog.Seed(registry, globalDatabase); e != nil {
		slog.Warn("seed model catalog failed", "err", e)
	} else if rows, rerr := session.GetModelCatalog(globalDatabase); rerr == nil {
		for _, m := range rows {
			seeded[m.ProviderID] = true
		}
	}

	// Bounded live refresh, only where seeding could not answer (audit #2 #6):
	// a headless-only user (CI image, fresh HOME) whose resolved provider was
	// never catalogued would otherwise run on the compiled-in placeholder
	// (gpt-6-sol stamped for an openai-slot custom endpoint that really
	// serves probe-1) with wrong window/pricing facts — and a real OpenAI key
	// would 404 after retries. When the seeded list has no rows for the
	// provider this run will resolve (the named --model's serving provider,
	// else the default usable), fetch that ONE provider's live catalogue
	// synchronously, bounded, and persist it like the server does. Providers
	// with seeded rows are untouched: their list is trusted, and a warm run
	// pays no network. A provider with no live catalogue (anthropic) or a
	// failed fetch keeps whatever it had — the run proceeds exactly as before.
	//
	// The openai slot needs one nudge (audit #2 #6): its RefreshCatalog
	// no-ops for a loopback/private base URL (isCloudURL false), treating
	// {:,, OPENAI_BASE_URL} as a local proxy that needs no catalogue — which
	// is exactly the headless custom-endpoint case. When the refresh returns
	// nothing for such a provider, fetch its /models list directly
	// (fetchOpenAICompatModels, the same wire shape) and install+persist it
	// via CatalogSetter, so the run resolves the endpoint's real model
	// instead of the compiled-in placeholder.
	if target := catalogRefreshTarget(registry, runModel, seeded); target != nil {
		refreshCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		var models []provider.ModelInfo
		if refresher, ok := target.(provider.CatalogRefresher); ok {
			models = refresher.RefreshCatalog(refreshCtx)
		}
		if len(models) == 0 {
			// The provider's own refresh declined (loopback openai slot) or
			// found nothing: ask the endpoint directly, bounded. A provider
			// with a direct refresher does that through its own model-list
			// path — auth headers and the full parse, the reported context
			// window included — which the generic fallback below cannot do.
			if direct, ok := target.(provider.CatalogDirectRefresher); ok {
				models = direct.RefreshCatalogDirect(refreshCtx)
			}
		}
		if len(models) == 0 {
			models = fetchOpenAICompatModels(refreshCtx, target)
		}
		if len(models) > 0 {
			if setter, ok := target.(provider.CatalogSetter); ok {
				setter.SetCatalog(models)
			}
			refreshed := map[string][]provider.ModelInfo{target.ID(): models}
			if e := modelcatalog.Persist(globalDatabase, refreshed); e != nil {
				slog.Warn("persist refreshed model catalog failed", "err", e)
			}
			seeded[target.ID()] = true
		}
		cancel()
	}

	defaultProvider := registry.DefaultUsable()
	if defaultProvider == nil {
		return fmt.Errorf("no provider configured — set ANTHROPIC_API_KEY, OPENAI_API_KEY, OPENROUTER_API_KEY, XAI_API_KEY, or OLLAMA_BASE_URL")
	}

	// Resolve the model this run will report and price. Without --model the
	// provider applies its own default; naming it here (and stamping it on the
	// session) is what lets the run price itself and tell the caller which
	// model answered. A named --model resolves its serving provider the same
	// way pricing does.
	resolvedModel := runModel
	resolvedProvider := ""
	if resolvedModel == "" {
		if m := server.DefaultModelFor(defaultProvider); m != "" {
			resolvedModel = m
			resolvedProvider = defaultProvider.ID()
		}
	} else if p := registry.ResolveProvider(resolvedModel); p != nil {
		resolvedProvider = p.ID()
	}

	// Validate a named --model fail-fast (audit #2 #4), the way the server
	// validates preferences with ModelAvailable. Strictness follows what the
	// registry can actually know: once the serving provider's catalogue is
	// seeded or refreshed, an unlisted model is an error naming close ones;
	// a provider the registry cannot yet catalogue a truthful list for (no
	// seeded rows, refresh found nothing) warns and proceeds — a
	// valid-but-uncatalogued custom-endpoint model must not false-reject.
	if runModel != "" {
		if err := validateRunModel(registry, runModel, seeded[resolvedProvider]); err != nil {
			return err
		}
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
	// above already consumed. OGCODE_SKILLS_ENABLED=false removes them outright:
	// no skill tool (so no schema on the wire and no line in the prompt naming
	// it), no loader on the loop (so no listing and no intent-matcher
	// candidates). The harness that measures ogcode sets it — a benchmark must
	// score the agent, not the skills installed on the machine, and ogcode's own
	// four built-ins ship inside the binary. It is read here, in the headless
	// runner: an interactive session keeps the per-skill switches on the
	// Settings -> Skills page, so a value exported for a benchmark run cannot
	// change one.
	skillsEnabled := session.EnvBool("OGCODE_SKILLS_ENABLED", true)
	var skillLoader *skill.Loader
	if skillsEnabled {
		skillCfg := fullCfg.Skills
		skillLoader = skill.NewLoader(skill.Config{
			Paths:       skillCfg.Paths,
			URLs:        skillCfg.URLs,
			Permissions: skillCfg.Permissions,
		})
		toolRegistry.Register(tool.NewSkillTool(skillLoader))
	} else {
		slog.Info("skills disabled by configuration")
	}

	// The plan matcher is update_intent's companion: stating a plan spends one
	// routing completion (provider.TaskIntent) asking a second model which
	// skills, MCP servers and lazy tools fit the described steps. A measured run
	// must not pay for a call the agent did not make, so OGCODE_INTENT_MATCHER=false
	// keeps update_intent on the wire — the plan is part of what a benchmark
	// scores — and skips the routing behind it. Read here, in the headless
	// runner, for the same reason the skill switch is: an interactive session's
	// matcher is its own, and a value exported for a benchmark cannot remove it.
	intentMatcherOff := !session.EnvBool("OGCODE_INTENT_MATCHER", true)
	if intentMatcherOff {
		slog.Info("intent matcher disabled by configuration")
	}

	// MCP servers: build the Manager now, then connect synchronously. The CLI
	// is a one-shot headless run (no UI/bus to surface an OAuth prompt), so the
	// eager connect preserves the prior behaviour — the agent's first step has
	// the tools in hand. Close is deferred so subprocesses are torn down when
	// runPrompt returns.
	mcpConnectCtx, mcpConnectCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer mcpConnectCancel()
	mcpMgr, mcpErr := mcp.New(mcpConnectCtx, fullCfg)
	if mcpErr != nil {
		slog.Warn("mcp: manager construction failed", "err", mcpErr)
	}
	mcpTools, connErr := mcpMgr.Connect(mcpConnectCtx)
	if connErr != nil {
		slog.Warn("mcp: one or more servers failed to connect", "err", connErr)
	}
	for _, t := range mcpTools {
		toolRegistry.Register(t)
	}
	defer mcpMgr.Close()

	b := bus.New(1024)
	store := session.NewStore(database)
	// A previous run killed mid-turn (or a server that died with this lock)
	// leaves its session marked running; clear those rows so the stored
	// history does not claim a turn is still in flight.
	if err := store.ResetRunningStatuses(); err != nil {
		slog.Warn("reset stale running session statuses failed", "err", err)
	}

	// Permissions: --yes keeps the legacy ungated run (Yolo session, no headless
	// gate marker on the loop context, no permission manager on the runner).
	// Without it the session starts in the machine-wide default mode and the
	// loop's headless gate honours stored deny rules — an Ask the rules do not
	// settle is denied with a reason instead of prompting nobody can answer.
	permMgr := permission.NewManager(permission.NewStore(globalDatabase))
	sessionPermission := permMgr.DefaultMode()
	if runYes {
		sessionPermission = permission.ModeYolo
	}

	// Create session. The title is cut by rune, not byte, so a multi-byte
	// prompt is never split mid-character (the old byte cut could).
	title := prompt
	if r := []rune(prompt); len(r) > 60 {
		title = string(r[:60]) + "…"
	}
	sess := &session.Session{
		ID:          session.NewSessionID(),
		Directory:   dir,
		Title:       title,
		Model:       resolvedModel,
		Provider:    resolvedProvider,
		Effort:      runEffort,
		SessionType: resolvedAgent,
		Permission:  sessionPermission,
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
		Agent:     resolvedAgent,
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
		Store:            store,
		Usage:            ledger,
		Bus:              b,
		Registry:         registry,
		DefaultProvider:  defaultProvider,
		Tools:            toolRegistry,
		Dir:              dir,
		MaxSteps:         maxSteps,
		Skills:           skillLoader,
		IntentMatcherOff: intentMatcherOff,
		FileLog:          fileLog,
		SearchBridge:     searchBridge,
		SearchFetchTopK:  searchCfg.FetchTopK,
		SearchPageChars:  searchCfg.PageChars,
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
		// Behind-the-scenes calls (risk gate, compaction, intent matcher,
		// auto-index, turn summary) consult the machine-wide background model
		// preference, exactly as the server wires it (audit #2 #11) — without
		// this every utility call headlessly ran on the session model even
		// when the user configured a cheap background model.
		BackgroundModel: func() (string, string) {
			pref, err := session.GetBackgroundModel(globalDatabase)
			if err != nil {
				return "", ""
			}
			return pref.Model, pref.ProviderID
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
		// Audio analysis (analyze_audio) consults the machine-wide audio
		// settings on every call, like the server wires it.
		AudioPrefs: func() agent.AudioPrefsValue {
			pref, err := session.GetAudioPrefs(globalDatabase)
			if err != nil {
				return agent.AudioPrefsValue{Engine: session.AudioEngineAuto}
			}
			return agent.SessionAudioPrefs(pref)
		},
	}
	// The note store rides the project DB the run already opened, so a
	// create_note delegation lands in the same .ogcode/notes/ the server's
	// Wiki reads — and the loop's note finalizer has somewhere to write.
	lr.NoteStore = note.NewStore(database)
	// Without --yes the loop runs behind the headless permission gate: the
	// manager carries the stored deny rules and grants, and the ctx marker
	// (below) turns an unsettled Ask into a deny-with-reason. With --yes
	// lr.Permissions stays nil — the legacy ungated behaviour.
	if !runYes {
		lr.Permissions = permMgr
	}
	// Auto-index, wired like the server's per-turn refresh but drained
	// synchronously before exit (see autoIndexHeadless / waitAutoIndex).
	// AutoIndexTrack registers the drain synchronous in autoIndexTurn —
	// before loop.done publishes — so waitAutoIndex can never see a zero
	// counter while the index goroutine two hops later is still starting
	// (the "sql: database is closed" race, audit #2 #3). autoIndexHeadless
	// keeps the matching Done around its own goroutine.
	lr.AutoIndexTrack = func() { autoIndexWG.Add(1) }
	lr.AutoIndex = func(dir, model, provider string) {
		autoIndexHeadless(dir, model, provider, lr, docindexStore)
	}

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
	// analyze_audio is the same one-shot shape: local ffmpeg preparation
	// plus one hearing pass, no bridge to gate on.
	toolRegistry.Register(tool.AnalyzeAudioTool{
		Run:          lr.RunAudioSession,
		ResolvePrefs: lr.ResolveAudioPrefs,
		Cache:        webCache,
	})
	// skill_mcp_tool_matcher is the pull path beside update_intent's push path:
	// the same catalogue, asked about the work in front of the agent.
	toolRegistry.Register(tool.SkillMCPToolMatcher{Find: lr.MatchCapabilities, WithoutSkills: !skillsEnabled})
	// The build agent advertises both of these; without them its calls would
	// resolve to "unknown tool". The memory-recall pair stays unregistered:
	// its stores are not wired headless (audit #19).
	toolRegistry.Register(tool.NewSubmitDocIndexTool(docindexStore))
	toolRegistry.Register(tool.NewMemoryMapTool(memfile.NewStore(database)))

	// Ctrl-C / SIGTERM cancels the loop's context instead of killing the
	// process mid-write; the select below drains the loop, the pending notes,
	// the turn writes and the auto-index, then prints the result — a killed
	// run still leaves a JSON document (or text) a harness can read. Signals
	// ride a manual channel (not NotifyContext) so a SECOND press force-quits
	// (audit #2 #5): a wedged loop ignores a repeat cancel — NotifyContext
	// has no second act — so the second signal exits 2 at once, like the
	// server's double-press. --timeout layers a wall-clock deadline on the
	// same cancel; on expiry the run takes the interrupted path and reports
	// finish=aborted (never a fake tool_calls).
	//
	// Both markers are always set (audit #2 #1): WithHeadlessPrompt strips
	// the interactive-only prompt sections on every headless run, --yes
	// included; WithHeadlessPermissions (the gate) only without --yes, where
	// lr.Permissions is non-nil. --yes nils the manager, so its gate branch
	// can never fire even with the prompt marker present.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var timeoutTimer *time.Timer
	if runTimeout > 0 {
		timeoutTimer = time.AfterFunc(runTimeout, cancel)
		defer timeoutTimer.Stop()
	}
	go func() {
		<-sigCh
		cancel()
		<-sigCh
		os.Exit(2)
	}()
	ctx = agent.WithHeadlessPrompt(ctx)
	if !runYes {
		ctx = agent.WithHeadlessPermissions(ctx)
	}

	price := runPrice(registry, resolvedModel)

	loopDone := make(chan error, 1)
	go func() {
		loopDone <- lr.RunLoop(ctx, sess.ID, resolvedAgent, 0, 0)
	}()

	// finishOverride, when set, replaces the stored finish in the result:
	// "aborted" for a signal/timeout cut (the stored last finish still reads
	// tool_calls mid-turn), "step_limit" when --max-turns cut the run.
	var finishOverride string
	// Streamed-text state, declared ahead of finishRun so the closure can
	// reach it (Go scopes a closure over variables declared before it).
	partPrinted := make(map[session.PartID]int) // tracks chars already written per part
	partPrintedAny := false                     // any text part streamed yet (text-mode separators)
	var fullText strings.Builder
	// drainBlocks runs every exit drain before a result is printed, so process
	// exit cannot orphan a half-written note, a streaming turn summary or the
	// auto-index the finished turn kicked off.
	drainBlocks := func() {
		lr.WaitPendingNotes()
		agent.WaitForTurnWrites(5 * time.Second)
		waitAutoIndex()
	}
	// finishRun drains, optionally deletes an ephemeral session, prints the
	// result exactly once, and maps the outcome onto the exit error. The
	// session delete happens AFTER printResult (the result reads the store)
	// and before return, so --ephemeral leaves no row behind.
	finishRun := func() error {
		drainBlocks()
		err := printResult(&fullText, store, sess.ID, resolvedModel, price, runOutputFormat, finishOverride, time.Since(runStart))
		if runEphemeral {
			deleteEphemeralSession(store, sess.ID)
		}
		return err
	}

	// Collect and stream text output from bus events (state declared above).

	for {
		select {
		case evt, ok := <-events:
			if !ok {
				return finishRun()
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
						// Part boundary (audit #2 #10): text mode streams raw
						// deltas with no separator, welding step narration to
						// the answer ("Narration. FINAL") for anything piping
						// stdout. A newline at each new part keeps steps
						// apart; JSON mode is unaffected.
						if prev == 0 && partPrintedAny {
							fmt.Print("\n")
						}
						fmt.Print(newChars)
						partPrintedAny = true
					}
					fullText.WriteString(newChars)
					partPrinted[part.ID] = len(td.Text)
				}
			case "loop.done":
				var props struct {
					SessionID string `json:"sessionId"`
					Reason    string `json:"reason"`
				}
				if json.Unmarshal(evt.Properties, &props) != nil {
					continue
				}
				if props.SessionID == string(sess.ID) {
					if props.Reason == "step_limit" {
						finishOverride = "step_limit"
					}
					return finishRun()
				}
			}
		case <-ctx.Done():
			// Signal or --timeout fired: the cancelled context ends the loop.
			// Report finish=aborted (the stored last finish still reads
			// tool_calls mid-turn — indistinguishable from a --max-turns cut
			// without this, audit #2 #7), drain, print, and fail the exit.
			loopErr := <-loopDone
			_ = loopErr // printResult already named the failure; aborted is the contract
			finishOverride = "aborted"
			if perr := finishRun(); perr != nil {
				return perr
			}
			fmt.Fprintf(os.Stderr, "run interrupted: %v\n", ctx.Err())
			return errRunReported
		case loopErr := <-loopDone:
			// The result is printed before the loop error is returned, so a
			// JSON caller still gets its document on a failed run.
			if perr := finishRun(); perr != nil {
				return perr
			}
			return loopErr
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
	// Error names the failure when finish is "error", scrubbed the same way
	// the text summary scrubs it; omitted on every other finish.
	Error string `json:"error,omitempty"`
	// DurationMs is the run's wall-clock length, set-up included, so a
	// harness can see how long the run actually took without timing the
	// process itself (audit #2 #5).
	DurationMs int64 `json:"duration_ms"`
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

// loadRunMessages reads the session transcript once. printResult used to
// load it four times (usage, finish error, recorded error, final text) —
// every tool output included, on an uncapped-step run (audit #2 #9). One
// load now feeds all four derivations.
func loadRunMessages(store *session.Store, sessionID session.SessionID) []*session.MessageWithParts {
	msgs, err := store.GetMessages(sessionID, "", allTurnsLimit)
	if err != nil {
		slog.Warn("usage: could not read messages", "err", err)
		return nil
	}
	return msgs
}

// collectUsage sums the per-turn counts the loop recorded on assistant
// messages and returns the last finish reason, which distinguishes a run that
// stopped because the model was done from one that hit --max-turns. msgs is
// the transcript loadRunMessages already fetched; the utility fold still
// reads the session row.
func collectUsage(store *session.Store, sessionID session.SessionID, msgs []*session.MessageWithParts) (tokens runTokens, turns int, finish string) {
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

// estimateCost prices a run, or returns nil when there is no price — or when
// the run spent no tokens at all, which reports null ("not priced / nothing
// spent") rather than a misleading $0. Reasoning tokens are not added
// separately — providers bill them inside the output count, which is why
// TokenCounts.Total excludes them too.
func estimateCost(t runTokens, price *provider.ModelPrice) *float64 {
	if price == nil || t.Total == 0 {
		return nil
	}
	cost := price.Cost(t.Input, t.Output, t.CacheRead, t.CacheWrite)
	return &cost
}

// printResult writes the run's result (stdout stays the contract) and
// returns the error that makes a failed run exit non-zero. finishOverride
// replaces the stored finish when the caller knows better — "aborted" for a
// signal/timeout cut, whose stored last finish still reads tool_calls
// mid-turn (audit #2 #7); "" keeps the stored finish. duration is the
// wall-clock length reported as duration_ms. The transcript is loaded once
// and threaded through every derivation (audit #2 #9).
func printResult(text *strings.Builder, store *session.Store, sessionID session.SessionID, modelID string, price *provider.ModelPrice, format string, finishOverride string, duration time.Duration) error {
	msgs := loadRunMessages(store, sessionID)
	tokens, turns, finish := collectUsage(store, sessionID, msgs)
	if finishOverride != "" {
		finish = finishOverride
	}
	cost := estimateCost(tokens, price)

	// A run whose last turn finished in error is a failed run however cleanly
	// the loop returned: print first, then report the failure so the exit
	// code is non-zero. Already described on stderr here, so the returned
	// error carries errRunReported and the wrapper stays silent (audit #2 #8).
	recordedErr := runErrorFrom(msgs)
	finishErr := runFinishError(finish, recordedErr)

	switch format {
	case "json":
		errMsg := ""
		if finish == "error" {
			errMsg = logging.Scrub(recordedErr)
			if errMsg == "" {
				errMsg = "run finished with error"
			}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(runResult{
			Result:     finalResultTextFrom(msgs, text.String()),
			SessionID:  string(sessionID),
			Model:      modelID,
			NumTurns:   turns,
			Finish:     finish,
			Tokens:     tokens,
			CostUSD:    cost,
			Error:      errMsg,
			DurationMs: duration.Milliseconds(),
		}); err != nil {
			return err
		}
		if finish == "error" {
			// Stdout stays pure JSON; the human-facing detail goes to stderr,
			// as in text mode.
			fmt.Fprintf(os.Stderr, "error: %s\n", errMsg)
			if p := logPath(); p != "" {
				fmt.Fprintf(os.Stderr, "Logs: %s\n", p)
			}
		}
		return finishErr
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
			if recordedErr != "" {
				fmt.Fprintf(os.Stderr, "error: %s\n", logging.Scrub(recordedErr))
			}
			if p := logPath(); p != "" {
				fmt.Fprintf(os.Stderr, "Logs: %s\n", p)
			}
		}
		return finishErr
	}
}

// runFinishError is the error a run reports when its last assistant turn
// finished in error: the recorded failure, scrubbed, or a generic line when
// the message recorded none. Nil for every other finish — including a run
// with no assistant message at all. The returned error wraps errRunReported:
// printResult has already written the failure (and the Logs pointer) to
// stderr, so the runPrompt wrapper must not print it a second time.
func runFinishError(finish, recordedErr string) error {
	if finish != "error" {
		return nil
	}
	if recordedErr != "" {
		return fmt.Errorf("run failed: %s: %w", logging.Scrub(recordedErr), errRunReported)
	}
	return fmt.Errorf("run failed: run finished with error: %w", errRunReported)
}

// finalResultText is the final answer the run reports in JSON mode: the last
// assistant text after the session's (single) user message that carries no
// tool parts — the same rule the loop's own extractLastAssistantText applies —
// so mid-loop narration never passes for the answer. The streamed text stands
// in when the store has none (an interrupted run, a read failure): the caller
// still gets everything that was printed.
func finalResultTextFrom(msgs []*session.MessageWithParts, streamed string) string {
	userIdx := -1
	for i, m := range msgs {
		if m.Info.Role == session.RoleUser {
			userIdx = i
			break
		}
	}
	if userIdx < 0 {
		return streamed
	}
	for i := len(msgs) - 1; i > userIdx; i-- {
		msg := msgs[i]
		if msg.Info.Role != session.RoleAssistant {
			continue
		}
		var text, reasoning string
		hasTool := false
		for _, p := range msg.Parts {
			switch p.Type {
			case session.PartTool:
				hasTool = true
			case session.PartText:
				var data session.TextPartData
				if json.Unmarshal(p.Data, &data) == nil && data.Text != "" {
					text = data.Text
				}
			case session.PartReasoning:
				var data session.ReasoningPartData
				if json.Unmarshal(p.Data, &data) == nil && data.Text != "" {
					reasoning = data.Text
				}
			}
		}
		if hasTool {
			continue
		}
		if text != "" {
			return text
		}
		if reasoning != "" {
			return reasoning
		}
	}
	return streamed
}

// catalogRefreshTarget returns the one provider whose live catalogue this run
// should fetch when seeding left it uncatalogued (audit #2 #6): the serving
// provider of a named --model when it resolves, else the default usable
// provider. Nil when that provider already has seeded rows, when the target
// has no live catalogue to fetch (not a CatalogRefresher — anthropic keeps
// its compiled-in list), or when nothing resolves. The refresh is bounded by
// the caller and persisted like the server's.
func catalogRefreshTarget(registry *provider.Registry, namedModel string, seeded map[string]bool) provider.Provider {
	var target provider.Provider
	if namedModel != "" {
		target = registry.ResolveProvider(namedModel)
	}
	if target == nil {
		target = registry.DefaultUsable()
	}
	if target == nil || seeded[target.ID()] {
		return nil
	}
	if _, ok := target.(provider.CatalogRefresher); !ok {
		return nil
	}
	return target
}

// validateRunModel fails a named --model fast when the registry can actually
// know it is wrong (audit #2 #4), the way the server validates preferences
// with ModelAvailable. knownCatalogue is true when the serving provider's
// list is seeded or freshly refreshed: an unlisted model then errors naming
// close matches from that provider's list. Without a known catalogue the
// registry cannot tell a typo from a valid-but-uncatalogued custom-endpoint
// model, so it warns and proceeds rather than false-rejecting.
func validateRunModel(registry *provider.Registry, modelID string, knownCatalogue bool) error {
	if registry.ModelAvailable(modelID, "") {
		return nil
	}
	if !knownCatalogue {
		slog.Warn("--model is not in any known catalogue; proceeding (the endpoint may still serve it)", "model", modelID)
		return nil
	}
	p := registry.ResolveProvider(modelID)
	var close []string
	if p != nil {
		needle := strings.ToLower(modelID)
		for _, m := range p.Models() {
			id := strings.ToLower(m.ID)
			// Substring either way catches a missing/extra segment; edit
			// distance <= 3 catches the one-char typo (claude-sonet-4-5).
			if strings.Contains(id, needle) || strings.Contains(needle, id) || editDistance(needle, id) <= 3 {
				close = append(close, m.ID)
				if len(close) >= 5 {
					break
				}
			}
		}
	}
	if len(close) > 0 {
		return fmt.Errorf("unknown --model %q (provider %s serves e.g. %s)", modelID, p.ID(), strings.Join(close, ", "))
	}
	return fmt.Errorf("unknown --model %q: no registered provider serves it", modelID)
}

// editDistance is the Levenshtein distance between two short model ids —
// only ever used for the close-match hint above, never for validation.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}

func min3(a, b, c int) int {
	m := a
	if b < m {
		m = b
	}
	if c < m {
		m = c
	}
	return m
}

// fetchOpenAICompatModels asks an OpenAI-compatible endpoint for its model
// list directly — the fallback for a provider whose own RefreshCatalog
// declined (the openai slot at a loopback/private base URL, audit #2 #6).
// Bounded by ctx; any failure returns nil and the caller keeps the compiled-
// in list, exactly as a failed server refresh does. Only providers exposing
// a BaseURL are asked; anything else has no endpoint to call.
func fetchOpenAICompatModels(ctx context.Context, p provider.Provider) []provider.ModelInfo {
	bp, ok := p.(interface{ BaseURL() string })
	if !ok || bp.BaseURL() == "" {
		return nil
	}
	url := strings.TrimRight(bp.BaseURL(), "/") + "/models"
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		slog.Warn("headless catalog fetch failed", "provider", p.ID(), "err", err)
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		slog.Warn("headless catalog fetch non-200", "provider", p.ID(), "status", resp.StatusCode)
		return nil
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		slog.Warn("headless catalog fetch decode failed", "provider", p.ID(), "err", err)
		return nil
	}
	var models []provider.ModelInfo
	for _, m := range list.Data {
		if m.ID == "" {
			continue
		}
		models = append(models, provider.ModelInfo{ID: m.ID, ProviderID: p.ID(), ActiveByDefault: true})
	}
	if len(models) == 1 {
		models[0].Default = true
	}
	return models
}

// deleteEphemeralSession removes a finished --ephemeral run's session, so a
// one-shot run leaves no row behind: the delete takes the session-keyed board,
// timer, search and bookmark rows with it (session.Store.Delete). Best-effort:
// the run is already over and its result already printed, so a failure warns
// rather than failing the exit. The session-memory file is keyed to the
// session id and dies with the run for the same reason.
func deleteEphemeralSession(store *session.Store, id session.SessionID) {
	sess, _ := store.Get(id)
	if err := store.Delete(id); err != nil {
		slog.Warn("ephemeral: delete session failed", "session", id, "err", err)
		return
	}
	if sess != nil && sess.Directory != "" {
		if err := memfile.DeleteSessionMemory(sess.Directory, string(id)); err != nil {
			slog.Warn("ephemeral: delete session memory failed", "session", id, "err", err)
		}
	}
}

// autoIndexWG tracks the headless auto-index runs waitAutoIndex drains before
// exit. Package-level because the AutoIndex closure the loop calls and the
// drain at the end of runPrompt are both package seams; a `run` is one-shot,
// so at most one run's worth of work is ever in flight here.
var autoIndexWG sync.WaitGroup

// autoIndexHeadless mirrors the server's autoIndexDir without its consent
// publish: seed the shipped excludes, count indexable files up to the limit,
// and run the refresh synchronously-tracked (goroutine + WaitGroup) when the
// project is under the limit or has consented. model/provider are the
// endpoint the finished turn resolved to, inherited by the index sessions.
// The indexer runs on context.Background() — the bounded waitAutoIndex drain
// is the budget, and process exit cuts whatever outlives it.
// Tracking contract (audit #2 #3): autoIndexTurn calls AutoIndexTrack
// synchronously before its goroutine, so this call already holds one Add(1)
// BEFORE loop.done publishes; autoIndexHeadless must NOT Add again (it would
// deadlock the drain) — it only Dones around its own goroutine. The early
// returns below (disabled, over-limit without consent) never spawn work, so
// they release the registration here.
func autoIndexHeadless(dir, model, provider string, lr *agent.LoopRunner, docindexStore *docindex.Store) {
	if dir == "" || !indexer.AutoIndexEnabled() {
		// No work will spawn; release the synchronous registration so the
		// drain does not wait on a goroutine that never starts.
		autoIndexWG.Done()
		return
	}
	if err := docindexStore.SeedDefaultExcludes(dir); err != nil {
		slog.Warn("autoIndex: seed default excludes failed", "dir", dir, "err", err)
	}
	var patterns []string
	if excludes, err := docindexStore.ListExcludes(dir); err != nil {
		slog.Warn("autoIndex: fetch excludes failed, indexing without them", "dir", dir, "err", err)
	} else {
		for _, e := range excludes {
			patterns = append(patterns, e.Pattern)
		}
	}

	limit := indexer.AutoIndexFileLimit()
	count, err := indexer.New(dir, docindexStore, lr).WithExcludes(patterns).IndexableCount(limit + 1)
	if err != nil {
		slog.Warn("autoIndex: counting indexable files failed, indexing anyway", "dir", dir, "err", err)
		count = 0
	}
	if count > limit {
		allowed, cerr := docindexStore.AutoIndexAllowed(dir)
		if cerr != nil {
			slog.Warn("autoIndex: reading index consent failed, skipping", "dir", dir, "err", cerr)
		}
		if !allowed {
			slog.Info("autoIndex: project is over the file limit and has not consented, skipping", "dir", dir, "files", count, "limit", limit)
			autoIndexWG.Done()
			return
		}
	}

	// The Add already happened synchronously in autoIndexTurn (AutoIndexTrack);
	// this goroutine only balances it with Done.
	go func() {
		defer autoIndexWG.Done()
		idx := indexer.New(dir, docindexStore, lr).WithExcludes(patterns)
		if model != "" {
			idx = idx.WithModel(model)
		}
		if provider != "" {
			idx = idx.WithProvider(provider)
		}
		if err := idx.Run(context.Background()); err != nil {
			slog.Error("autoIndex: headless index run failed", "dir", dir, "err", err)
		}
	}()
}

// waitAutoIndex drains the tracked auto-index runs, bounded so a wedged
// indexer cannot hold a finished run open forever. The bound is generous —
// an index the user asked for by running a turn is worth finishing — and
// process exit cuts whatever outlives it.
func waitAutoIndex() {
	done := make(chan struct{})
	go func() {
		autoIndexWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(120 * time.Second):
		slog.Warn("autoIndex: timed out draining headless index run at exit")
	}
}

// runErrorFrom is the error the run's last failed assistant message recorded,
// read from the transcript printResult already loaded (audit #2 #9).
func runErrorFrom(msgs []*session.MessageWithParts) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if m := msgs[i].Info; m.Role == session.RoleAssistant && m.Error != nil && *m.Error != "" {
			return *m.Error
		}
	}
	return ""
}
