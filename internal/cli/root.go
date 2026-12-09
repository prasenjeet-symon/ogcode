package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"

	"github.com/joho/godotenv"
	"github.com/prasenjeet-symon/ogcode/internal/agent"
	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/config"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/docindex"
	"github.com/prasenjeet-symon/ogcode/internal/hub"
	"github.com/prasenjeet-symon/ogcode/internal/indexer"
	"github.com/prasenjeet-symon/ogcode/internal/logging"
	"github.com/prasenjeet-symon/ogcode/internal/modelcatalog"
	"github.com/prasenjeet-symon/ogcode/internal/nativehost"
	"github.com/prasenjeet-symon/ogcode/internal/portmap"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/server"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
	"github.com/prasenjeet-symon/ogcode/internal/usage"
	"github.com/prasenjeet-symon/ogcode/internal/version"
	"github.com/spf13/cobra"
)

var port int
var indexModel string
var ollamaURLFlag string
var ollamaKeyFlag string
var previewDomainFlag string

var rootCmd = &cobra.Command{
	Use:   "ogcode",
	Short: "Agentic coding assistant with web UI",
	// Runs before every command (including bare `ogcode`): explicit flags
	// beat everything else, so apply them as env var overrides last, after
	// the config file has already filled any gaps in Execute().
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		applyExplicitFlagEnv()
		startLogging(cmd)
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		return serve(cmd, args)
	},
}

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the ogcode server",
	RunE:  serve,
}

var indexCmd = &cobra.Command{
	Use:   "index",
	Short: "Scan workspace for PDF, Word, spreadsheet and text files and index them with semantic labels",
	RunE:  runIndex,
}

func init() {
	rootCmd.Flags().IntVarP(&port, "port", "p", 9595, "Port to listen on")
	serveCmd.Flags().IntVarP(&port, "port", "p", 9595, "Port to listen on")
	indexCmd.Flags().StringVar(&indexModel, "model", "", "Model to use for the IndexAgent (default: provider default)")
	rootCmd.PersistentFlags().StringVar(&ollamaURLFlag, "ollama-url", "", "Ollama server address, e.g. http://100.x.x.x:11434 (overrides OLLAMA_BASE_URL and the config file)")
	rootCmd.PersistentFlags().StringVar(&ollamaKeyFlag, "ollama-key", "", "API key for a hosted/authenticated Ollama-compatible endpoint (overrides OLLAMA_API_KEY)")
	rootCmd.PersistentFlags().StringVar(&previewDomainFlag, "preview-domain", "", "Domain live-preview services are served under, e.g. preview.example.com (overrides OGCODE_PREVIEW_DOMAIN and ogcode.json; default preview.localhost)")
	rootCmd.AddCommand(serveCmd)
	rootCmd.AddCommand(hubCmd)
	rootCmd.AddCommand(tunnelCmd)
	rootCmd.AddCommand(indexCmd)
}

// applyExplicitFlagEnv exports the explicit --ollama-url, --ollama-key and
// --preview-domain flag values as the environment variables their readers
// consult. It runs from PersistentPreRun — after Execute has applied
// ogcode.json via config.Load().ApplyEnv() — so an explicit flag wins over
// both the config file and the shell environment. The preview domain is
// normalized (and a malformed one warned about and ignored) by
// agent.PreviewDomain, exactly as a value arriving through the environment
// or ogcode.json is.
func applyExplicitFlagEnv() {
	if ollamaURLFlag != "" {
		os.Setenv("OLLAMA_BASE_URL", ollamaURLFlag)
	}
	if ollamaKeyFlag != "" {
		os.Setenv("OLLAMA_API_KEY", ollamaKeyFlag)
	}
	if previewDomainFlag != "" {
		os.Setenv("OGCODE_PREVIEW_DOMAIN", previewDomainFlag)
	}
}

func runIndex(cmd *cobra.Command, args []string) error {
	dir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get working directory: %w", err)
	}
	if path := config.EnsureProjectFile(dir); path != "" {
		slog.Info("created project config file", "path", path)
	}

	dbPath := filepath.Join(dir, ".ogcode", "ogcode.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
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

	// Open the global config DB too. The OGX link (and the provider credentials
	// the settings UI writes) live there, not in the project DB.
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

	// Match the server: notes off means no notes text reaches an agent prompt.
	// The decision is read once at startup — the whole life of a one-shot run —
	// with a short timeout so a slow PostHog cannot stall the run.
	installID, _ := server.EnsureInstallID(home)
	notesEnabled := server.NotesEnabled(installID, server.NotesFlagCLITimeout)

	b := bus.New(256)
	sessionStore := session.NewStore(database)
	docindexStore := docindex.NewStore(database)

	// Register providers using the same priority logic as the server.
	registry := provider.NewRegistry()
	if key := os.Getenv("ANTHROPIC_API_KEY"); key != "" {
		baseURL := os.Getenv("ANTHROPIC_BASE_URL")
		p, _ := provider.NewProviderWithConfig("anthropic", key, baseURL)
		registry.Register(p)
	}
	if key := os.Getenv("OPENAI_API_KEY"); key != "" {
		baseURL := os.Getenv("OPENAI_BASE_URL")
		p, _ := provider.NewProviderWithConfig("openai", key, baseURL)
		registry.Register(p)
	}
	if key := os.Getenv("OPENROUTER_API_KEY"); key != "" {
		p, _ := provider.NewProviderWithConfig("openrouter", key, "")
		registry.Register(p)
	}
	ollamaKey := os.Getenv("OLLAMA_API_KEY")
	ollamaBaseURL := os.Getenv("OLLAMA_BASE_URL")
	ollamaStatus := provider.DetectOllama()
	if ollamaKey != "" || ollamaBaseURL != "" || ollamaStatus.Installed || ollamaStatus.Running {
		if ollamaBaseURL == "" {
			ollamaBaseURL = ollamaStatus.BaseURL
		}
		p, _ := provider.NewProviderWithConfig("ollama", ollamaKey, ollamaBaseURL)
		registry.Register(p)
	}
	// A connected OG Lab account, stored globally and registered whenever the
	// link exists: the gateway serves ogx-free to every signed-in account, plan
	// or not, so a planless link is usable. An empty model list is the only
	// unusable state and it is not known here — the catalogue is fetched
	// asynchronously. ogx ranks last in ProviderPriority, so registering it
	// early never displaces a provider the user configured.
	if acct, err := session.GetOGXAccount(globalDatabase); err == nil && acct != nil {
		if p, err := provider.NewOGXProvider(acct.Token); err == nil {
			registry.Register(p)
		}
	}

	// Extra OpenAI-compatible providers named in ogcode.json — the same block
	// the run path and the server apply, so an index run resolves the same
	// models. Sorted for deterministic order; entries that refuse to build are
	// skipped with a warning.
	customs := config.Load(dir).CustomProviders()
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

	// Seed each provider's catalogue from the persisted copy so Models() has an
	// answer without a live fetch on this one-shot path. There is no background
	// refresh here: `ogcode index` resolves its model and exits.
	if err := modelcatalog.Seed(registry, globalDatabase); err != nil {
		slog.Warn("seed model catalog failed", "err", err)
	}

	defaultProvider := registry.DefaultUsable()
	if defaultProvider == nil {
		return fmt.Errorf("no LLM provider configured; set ANTHROPIC_API_KEY, OPENAI_API_KEY, OPENROUTER_API_KEY, or OLLAMA_API_KEY")
	}

	toolRegistry := tool.NewRegistry()
	toolRegistry.Register(tool.ReadTool{})
	toolRegistry.Register(tool.NewCompactContextTool())
	toolRegistry.Register(tool.GlobTool{})
	toolRegistry.Register(tool.GrepTool{})
	toolRegistry.Register(tool.NewSubmitDocIndexTool(docindexStore))

	// Indexing spends tokens like a turn, so it goes to the global ledger too,
	// after the workspace's older history is copied in (once per workspace).
	ledger := usage.NewLedger(globalDatabase, dir)
	if _, _, err := ledger.Backfill(sessionStore); err != nil {
		slog.Warn("usage ledger backfill", "err", err)
	}
	ledger.SetHosts(registry.EndpointHost)
	lr := &agent.LoopRunner{
		Store:           sessionStore,
		Usage:           ledger,
		Bus:             b,
		Registry:        registry,
		DefaultProvider: defaultProvider,
		Tools:           toolRegistry,
		Dir:             dir,
		MaxSteps:        50,
	}
	lr.NotesEnabled = new(atomic.Bool)
	lr.NotesEnabled.Store(notesEnabled)

	// Seed and apply the shipped default excludes, exactly as the server's
	// index paths do. Without this the same project would index different files
	// from the terminal than from the app, and the defaults would be a claim
	// about the UI rather than about the index.
	if err := docindexStore.SeedDefaultExcludes(dir); err != nil {
		slog.Warn("seed default excludes failed", "dir", dir, "err", err)
	}
	var excludePatterns []string
	if excludes, err := docindexStore.ListExcludes(dir); err != nil {
		slog.Warn("fetch excludes failed, indexing without them", "dir", dir, "err", err)
	} else {
		for _, e := range excludes {
			excludePatterns = append(excludePatterns, e.Pattern)
		}
	}

	idx := indexer.New(dir, docindexStore, lr).WithExcludes(excludePatterns)
	if indexModel != "" {
		idx = idx.WithModel(indexModel)
	}
	ctx := context.Background()
	if err := idx.Run(ctx); err != nil {
		return fmt.Errorf("indexing failed: %w", err)
	}

	fmt.Println("Indexing complete")
	return nil
}

// logger is the process logger startLogging installed; Execute closes it.
var logger *logging.Logger

// logTarget is where a command keeps its log file. Every log lives under the
// global log root (~/.ogcode/logs, see logging.Root), never inside the project.
// Commands that work on the current directory log into that project's own
// folder there, so concurrent projects never share a file; the worker, which
// hosts many workspaces, logs at the root. Anything else (version, help,
// check-updates) keeps no file. An unknown home directory means no file
// either: the terminal takes the logs rather than the project.
func logTarget(cmd *cobra.Command) (dir, name string) {
	var file string
	switch cmd.CommandPath() {
	case "ogcode", "ogcode serve":
		file = "ogcode.log"
	case "ogcode run":
		file = "run.log"
	case "ogcode index":
		file = "index.log"
	case "ogcode worker":
		file = "worker.log"
	case "ogcode hub", "ogcode hub run":
		// The hub serves the whole machine, so it logs at the root beside the
		// worker rather than in whichever project happened to start it.
		file = "hub.log"
	default:
		return "", ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", ""
	}
	root := logging.Root(home)
	if file == "worker.log" || file == "hub.log" {
		return root, file
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", ""
	}
	return logging.ProjectDir(root, cwd), file
}

// startLogging replaces the bootstrap logger with the command's own. Logs go
// to a rotated file; the terminal shows warnings and worse by default
// (OGCODE_LOG_CONSOLE), never stdout — `run --output-format json` writes one
// JSON document there that a caller parses. See package logging for the knobs.
func startLogging(cmd *cobra.Command) {
	dir, name := logTarget(cmd)
	opts := logging.FromEnv(dir, name)
	if name == "" {
		// No file: the terminal is the only sink, so it shows warnings too.
		opts.Console = min(opts.Console, slog.LevelWarn)
	}
	if logger != nil {
		logger.Close()
	}
	logger = logging.Setup(opts)
	if logger.Path() != "" {
		cwd, _ := os.Getwd()
		logger.Started(context.Background(), cmd.CommandPath(), cwd, version.Version, opts)
	}
	// A project's rotation bounds that project's disk; this bounds the
	// collection. Folders nobody has written to in OGCODE_LOG_PROJECT_MAX_AGE_DAYS
	// (90 by default, 0 keeps them forever) are removed — a folder still being
	// written to never is, so another running ogcode is safe. Logging off means
	// no log maintenance at all, and a root that does not exist yet (first run
	// or a custom OGCODE_LOG_DIR) has nothing to prune and is not a failure.
	if opts.Level != logging.LevelOff {
		if home, err := os.UserHomeDir(); err == nil {
			removed, err := logging.PruneProjects(logging.Root(home), logging.ProjectMaxAge())
			switch {
			case errors.Is(err, fs.ErrNotExist):
			case err != nil:
				slog.Warn("could not prune stale project logs", "removed", removed, "err", err)
			case removed > 0:
				slog.Info("pruned stale project logs", "removed", removed)
			}
		}
	}
}

// logPath is the active log file, for the startup banner; "" when none.
func logPath() string {
	if logger == nil {
		return ""
	}
	return logger.Path()
}

func serve(cmd *cobra.Command, args []string) error {
	dir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get working directory: %w", err)
	}
	if path := config.EnsureProjectFile(dir); path != "" {
		slog.Info("created project config file", "path", path)
	}

	// One machine-level hub carries every project to the browser extension, so
	// the extension is paired once and never per project. Best effort: a project
	// server is fully usable when the hub cannot start, and the next serve (or
	// the side panel's native-host request) retries.
	if info, err := hub.Ensure(context.Background()); err != nil {
		slog.Warn("browser hub is not running", "err", err)
	} else {
		slog.Info("browser hub ready", "port", info.Port)
	}

	// Per-project port stability. The server walks past a busy port and reports
	// the one it actually bound, but without memory a project's port depends on
	// start order. So: an explicit --port wins and becomes this project's port;
	// otherwise reuse the port the project used last; and a brand-new project is
	// placed on a port no other project has claimed. Only the first-time case
	// records the bound port (via OnListen) — once a project has a port, a later
	// clash makes the server walk for this run without overwriting the remembered
	// port, so "already running elsewhere" never reassigns the project's home.
	startPort := port
	rememberPort := false
	switch {
	case cmd.Flags().Changed("port"):
		if err := portmap.Save(dir, port); err != nil {
			slog.Warn("could not record project port", "dir", dir, "err", err)
		}
	default:
		if remembered, ok := portmap.Lookup(dir); ok {
			startPort = remembered
		} else {
			startPort = portmap.SuggestStart(dir, port)
			rememberPort = true
		}
	}
	if startPort != port {
		slog.Info("using this project's port", "dir", dir, "port", startPort)
	}

	// The terminal's whole view of a healthy server: where to open it and
	// where its logs are. Everything else goes to the log file.
	onListen := func(bound int) {
		if rememberPort {
			if err := portmap.Save(dir, bound); err != nil {
				slog.Warn("could not record project port", "dir", dir, "err", err)
			}
		}
		fmt.Printf("ogcode is running at http://localhost:%d\n", bound)
		if p := logPath(); p != "" {
			fmt.Printf("Logs: %s\n", p)
		}
	}

	// Say what Ctrl+C started, so a stop that takes a moment does not look
	// like one that did nothing — and say how to skip the wait.
	onInterrupt := func() {
		fmt.Println("\nStopping ogcode… (press Ctrl+C again to quit immediately)")
	}

	srv := server.NewWithOptions(startPort, dir, server.Options{OnListen: onListen, OnInterrupt: onInterrupt})
	return srv.Serve(context.Background())
}

func Execute() error {
	_ = godotenv.Load()
	// Whatever way Execute returns — an error, a normal return, a panic in a
	// command — the records queued behind rotation must make it to disk, so
	// closing the logger is unconditional.
	defer func() {
		if logger != nil {
			logger.Close()
		}
	}()
	// Until the command is known (and with it, where its log file goes),
	// warnings — a malformed ogcode.json, say — go to the terminal.
	slog.SetDefault(logging.New(logging.Options{Console: slog.LevelWarn}).Logger)
	if dir, err := os.Getwd(); err == nil {
		config.Load(dir).ApplyEnv()
	}
	// Chrome launches the native-messaging host by executing the manifest's
	// path with the calling extension's origin as the first argument — it
	// never spells the `native-host` subcommand that cobra exposes. Route
	// that form straight to the host: cobra would otherwise answer "unknown
	// command" and exit before the extension gets a reply.
	if IsBrowserLaunched(os.Args[1:]) {
		// Chrome launches the binary directly, never through a cobra command,
		// so startLogging never runs for it: without this the host keeps the
		// throwaway bootstrap logger and every pairing diagnostic vanishes.
		// Give it its own log at the global root; failure to learn the home
		// directory keeps today's file-less behavior.
		if home, err := os.UserHomeDir(); err == nil {
			opts := logging.FromEnv(logging.Root(home), "nativehost.log")
			// stdout is the native-messaging pipe Chrome reads, so the
			// terminal side of the logger must stay quiet: warnings only.
			opts.Console = min(opts.Console, slog.LevelWarn)
			logger = logging.Setup(opts)
			if logger.Path() != "" {
				cwd, _ := os.Getwd()
				logger.Started(context.Background(), "native-host", cwd, version.Version, opts)
			}
		}
		return nativehost.Run(os.Stdin, os.Stdout)
	}
	return rootCmd.Execute()
}
