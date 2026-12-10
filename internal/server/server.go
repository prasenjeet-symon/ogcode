package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/agent"
	"github.com/prasenjeet-symon/ogcode/internal/board"
	"github.com/prasenjeet-symon/ogcode/internal/browser"
	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/config"
	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/docindex"
	"github.com/prasenjeet-symon/ogcode/internal/filechange"
	"github.com/prasenjeet-symon/ogcode/internal/indexer"
	"github.com/prasenjeet-symon/ogcode/internal/mcp"
	"github.com/prasenjeet-symon/ogcode/internal/memfile"
	"github.com/prasenjeet-symon/ogcode/internal/nativehost"
	"github.com/prasenjeet-symon/ogcode/internal/note"
	"github.com/prasenjeet-symon/ogcode/internal/permission"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/question"
	"github.com/prasenjeet-symon/ogcode/internal/resource"
	"github.com/prasenjeet-symon/ogcode/internal/search"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/skill"
	"github.com/prasenjeet-symon/ogcode/internal/timer"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
	"github.com/prasenjeet-symon/ogcode/internal/usage"
	"github.com/prasenjeet-symon/ogcode/internal/version"
	"github.com/prasenjeet-symon/ogcode/internal/webcache"
)

type Server struct {
	port          atomic.Int32 // written once by Serve after bind, read cross-goroutine via Port()
	dir           string
	db            *db.DB
	globalDB      *db.DB // shared config DB at ~/.ogcode/config.db
	usage         *usage.Ledger
	bus           *bus.Bus
	store         *session.Store
	noteStore     *note.Store
	docindexStore *docindex.Store
	board         *board.Store
	// timers holds this project's scheduled reminders: one-shot deadlines a
	// session asked to be told about, delivered back into its own loops.
	// Opened beside the board and nil-tolerated the same way — a server without
	// a project DB (tests, other embedders) silently has no reminders.
	timers          *timer.Store
	fileChanges     *filechange.Store
	fileLog         *filechange.Log
	registry        *provider.Registry
	defaultProvider provider.Provider
	loopRunner      *agent.LoopRunner
	permissions     *permission.Manager
	questions       *question.Manager
	skillLoader     *skill.Loader
	mcpManager      *mcp.Manager
	// browserBridge is the takeover link the companion extension pairs to. It
	// is always built; the browser tools answer refusal-shaped results until
	// an extension actually connects (see internal/server/browser_routes.go).
	browserBridge *browser.Bridge
	// toolRegistry is the live tool set the agent loop reads each step. Held so
	// the MCP settings toggle can register a newly enabled server's tools and
	// remove a disabled one's, taking effect on the next turn.
	toolRegistry *tool.Registry
	// mcpConnect, when non-nil, dials the MCP servers lazily after the HTTP
	// server starts listening (set in Start, invoked from the goroutine below).
	mcpConnect func()
	// mcpCancel cancels the lazy-connect context on shutdown so an in-flight
	// OAuth/dial does not block past the server's lifetime.
	mcpCancel context.CancelFunc

	// Version check manager
	versionManager *version.Manager

	// ogxPending holds the single-use states of OGX connect flows awaiting
	// their browser redirect. Zero value ready; see ogx_routes.go.
	ogxPending ogxPendingStates

	// searchBackend is the active web-search backend, or nil when the user has
	// turned search off. It is compiled in, so there is no process to manage.
	// When search is on this is a *search.SwitchableBackend (also held in
	// searchSwitch) so the provider can be swapped live.
	searchBackend search.Backend

	// searchSwitch is the live handle onto the search backend, non-nil only while
	// search is enabled. Changing the search provider or key in settings rebuilds
	// the concrete backend and Sets it here, so the change applies without a
	// restart. (The enable toggle still needs a restart — it changes which tools
	// are registered.)
	searchSwitch *search.SwitchableBackend

	// webCache is the persistent cache for search results, fetched pages and
	// deep-research answers, over the global config DB so it survives a restart.
	// It wraps searchSwitch rather than sitting inside it: the tools and the
	// deep-research pipeline hold search.WithCache(searchSwitch, webCache), so a
	// provider change swaps what the switchable holds and the warm cache stays.
	// Nil when caching is off or the table could not be opened — every method on
	// *webcache.Cache tolerates a nil receiver, so nothing downstream branches.
	webCache *webcache.Cache

	// search is the full-text index over this project's .ogcode/memory/
	// corpus, the store behind GET /api/session/search (the ⌘K palette).
	// Distinct from searchBackend above: that is the web-search provider,
	// this searches the agent's own past turns. Nil in embedders that built
	// the server without it, which the handler answers with an empty page.
	search *memfile.SearchStore

	// PostHog analytics client (always on at startup with hardcoded credentials;
	// no user toggle — the only gate is a non-empty API key constant).
	posthogClient *PostHogClient

	// installID is the machine's PostHog distinct id: the one the install script
	// recorded on the website when there was one, otherwise a locally minted id
	// that EnsureInstallID saves. Always non-empty, so the web UI and the
	// install's own events share one person. Exposed via /api/config.
	installID string

	// devicePanelEnabled is the device-panel (scrcpy) feature-flag decision for
	// this install, refreshed by the same background goroutine. It gates the
	// /device UI, the /api/scrcpy/* endpoints and the /scrcpy/* stream proxy, and
	// /api/config reports it. atomic so readers and the refresh goroutine never
	// race.
	devicePanelEnabled atomic.Bool

	// Track running agent loops so they can be cancelled on abort
	mu           sync.Mutex
	running      map[session.SessionID]context.CancelFunc
	runningToken map[session.SessionID]uint64 // prevents goroutine from deleting a newer cancel
	// runningDone is closed when the loop goroutine for a session exits. A
	// session delete cancels the loop and waits on this before removing the
	// session row, so the loop can never keep writing to a row that is gone.
	runningDone map[session.SessionID]chan struct{}
	nextToken   uint64

	// loopControls holds the LoopControl for each running agent loop, keyed by
	// session ID. It lets the guidance endpoint push mid-loop instructions and
	// cancel in-flight tools without killing the loop. Entries are managed
	// alongside the running map (set when a loop starts, cleared when it exits).
	loopControls map[session.SessionID]*agent.LoopControl

	// gitMu serializes all repo-level git operations (worktree add/remove/prune,
	// branch creation) to prevent concurrent writes from corrupting .git metadata.
	gitMu sync.Mutex

	// resources samples this process's own CPU/memory for the UI. It idles
	// while no client is watching, so it costs nothing with no UI open.
	resources       *resource.Sampler
	resourcesCancel context.CancelFunc

	// activityCache memoizes the heatmap series for a short while; the card
	// mounts on the home page and again in every new session. Zero value
	// ready; see activity_routes.go.
	activityCache activityCache

	// docindexMu protects docindexRunning.
	docindexMu      sync.Mutex
	docindexRunning bool
	indexerProgress *indexer.ProgressTracker // nil when not indexing

	// opts carries the runtime toggles set at construction (see Options).
	opts Options

	// catalogRefresh serializes provider-catalogue refreshes and exposes the
	// in-flight one, so the startup refresh, a credential-change refresh, and a
	// manual /models/refresh can never stack a second fetch per provider. See
	// beginCatalogRefresh in model_catalog.go.
	catalogRefresh catalogRefreshState

	// stopCh is closed by Stop() to end the Serve wait loop without a signal.
	// Allocated in serve; Stop before Serve is a no-op by design (Serve is what
	// wires the shutdown path). stopOnce guards a double Stop. stopMu guards the
	// field itself: Stop and a second Serve read it cross-goroutine while serve
	// writes it (pinned race-free by the lifecycle tests under -race).
	stopMu   sync.Mutex
	stopCh   chan struct{}
	stopOnce sync.Once

	// draining is closed when shutdown begins, and the live event stream
	// returns on it. An SSE connection never goes idle, so with a tab open
	// http.Server.Shutdown waited out its whole timeout on every exit. Set in
	// serve before the listener serves; nil until then, and a nil channel never
	// fires, so a handler run outside Serve (tests) is unaffected.
	draining chan struct{}
}

// httpShutdownGrace bounds how long shutdown waits for in-flight requests to
// finish before closing what is left. With the event streams released at once
// (see draining), what remains is ordinary requests, which finish in far less.
const httpShutdownGrace = 3 * time.Second

func New(port int, dir string) *Server {
	return NewWithOptions(port, dir, Options{})
}

// Options tunes a server's runtime behavior without changing what it serves.
// The zero value reproduces the interactive `ogcode serve` behavior.
type Options struct {
	// NoBrowser suppresses opening the operator's browser on start. The worker
	// spawns one server per worktree; none of them should open a tab.
	NoBrowser bool
	// Loopback binds the listener to 127.0.0.1 instead of all interfaces. The
	// worker's tunnel is the only remote path to a hosted server, so a hosted
	// server must not also be reachable on the machine's LAN address.
	Loopback bool
	// OnListen, when set, is called once with the ACTUAL bound port right after
	// the listener is established — which can differ from the requested port when
	// that one was busy and the bind loop walked past it. The CLI uses it to
	// record a project's port; leave nil to skip (worker-spawned servers do).
	OnListen func(port int)
	// OnInterrupt, when set, is called when a SIGINT or SIGTERM starts the
	// shutdown. The CLI uses it to tell the terminal what is happening; leave nil
	// to stay quiet (worker-spawned servers do).
	OnInterrupt func()
}

func NewWithOptions(port int, dir string, opts Options) *Server {
	s := &Server{dir: dir, opts: opts, running: make(map[session.SessionID]context.CancelFunc), runningToken: make(map[session.SessionID]uint64), runningDone: make(map[session.SessionID]chan struct{}), loopControls: make(map[session.SessionID]*agent.LoopControl)}
	s.port.Store(int32(port))
	return s
}

// Serve runs the HTTP server until ctx is cancelled, a SIGINT/SIGTERM arrives,
// or Stop is called — then shuts down gracefully (in-flight requests drained
// within the 3s shutdown grace (httpShutdownGrace — the event streams are
// released first, so what remains is ordinary requests), MCP torn down, DBs
// closed) and returns. The
// signal path keeps standalone `ogcode serve` behavior unchanged; a ctx-driven
// caller (the worker hosting one server per worktree) cancels its ctx per
// worktree and never has signals racing across N servers. Serve must be called
// once per Server.
func (s *Server) Serve(ctx context.Context) error {
	s.stopMu.Lock()
	started := s.stopCh != nil
	s.stopMu.Unlock()
	if started {
		return errors.New("ogcode server: Serve called twice")
	}
	return s.serve(ctx)
}

// Stop asks a Serve loop to begin graceful shutdown; Serve then returns once
// shutdown completes. Safe to call from another goroutine; a no-op when Serve
// has not started (or has already finished).
func (s *Server) Stop() {
	s.stopMu.Lock()
	ch := s.stopCh
	s.stopMu.Unlock()
	if ch != nil {
		s.stopOnce.Do(func() { close(ch) })
	}
}

// Port reports the port the server actually bound. Meaningful only after Serve
// has bound the listener (the caller's Serve goroutine is running); callers
// that passed port 0 read the kernel-assigned value here to dial the tunnel.
func (s *Server) Port() int {
	return int(s.port.Load())
}

func (s *Server) serve(ctx context.Context) error {
	// armStopCh BEFORE anything slow: a supervisor may call Stop() the moment
	// it sees the port listen (or even before), and the select below can only
	// observe a close of the channel Stop captured. Assigning it here — under
	// the same mutex Stop reads — closes the window where Stop's nil guard
	// no-ops and the select blocks for good. A failed early return leaves the
	// channel set; that only means the server is spent, which the Serve-twice
	// guard already asserts.
	s.stopMu.Lock()
	s.stopCh = make(chan struct{})
	s.stopMu.Unlock()

	// One server per project directory: two instances share .ogcode/ogcode.db,
	// and each only knows its own running loops, so one deleting a session the
	// other is running would strand that turn writing to a deleted row. The lock
	// is taken before anything opens the database and released when serve returns.
	lock, err := acquireProjectLock(s.dir)
	if err != nil {
		return err
	}
	defer lock.Close()

	dbPath := filepath.Join(s.dir, ".ogcode", "ogcode.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}

	// The workspace's public/ folder is served over HTTP at /public by every
	// server instance (interactive, worker-hosted) — see routes().
	// Create it eagerly so the route is stable even when it is still empty.
	if err := s.ensurePublicDir(); err != nil {
		return fmt.Errorf("create public dir: %w", err)
	}

	database, err := db.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	s.db = database

	// Global config DB shared across all workspaces.
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home dir: %w", err)
	}
	globalDBPath := filepath.Join(home, ".ogcode", "config.db")
	if err := os.MkdirAll(filepath.Dir(globalDBPath), 0o755); err != nil {
		return fmt.Errorf("create global config dir: %w", err)
	}
	globalDatabase, err := db.Open(globalDBPath)
	if err != nil {
		return fmt.Errorf("open global config database: %w", err)
	}
	s.globalDB = globalDatabase

	// The provider request ceiling is machine-wide: apply the stored preference
	// (the environment variable still wins) before any request is made.
	if _, err := session.ApplyProviderConcurrency(globalDatabase); err != nil {
		slog.Warn("apply provider concurrency", "err", err)
	}

	s.bus = bus.New(256)

	// 2s cadence, 120 samples retained — a four-minute window, which is long
	// enough to see a memory reindex spike rise and fall.
	s.resources = resource.NewSampler(2*time.Second, 120)
	resourceCtx, resourceCancel := context.WithCancel(context.Background())
	s.resourcesCancel = resourceCancel
	go s.resources.Run(resourceCtx)

	s.store = session.NewStore(database)
	// The global spend ledger, tagged with this workspace. The project's own
	// history from before the ledger existed is copied in once, here, before
	// any turn can run and record into it.
	s.usage = usage.NewLedger(globalDatabase, s.dir)
	if steps, util, err := s.usage.Backfill(s.store); err != nil {
		slog.Warn("usage ledger backfill", "err", err)
	} else if steps+util > 0 {
		slog.Info("usage ledger backfilled", "steps", steps, "utility", util)
	}
	s.noteStore = note.NewStore(database)
	s.docindexStore = docindex.NewStore(database)
	// The per-project agent board: coordination between the sessions working in
	// this directory. Scoped by directory, and its rows outlive the sessions
	// that wrote them.
	s.board = board.Open(database, s.dir)
	// The one-shot reminder schedule, over the same project DB with the same
	// story as the board: project-scoped rows that outlive the process, opened
	// exactly where the process owns project services.
	s.timers = timer.Open(database)
	// The file-change gate behind write and edit: a path another session changed
	// after this one last read it is refused rather than overwritten. One gate
	// per process, like pathlock; the rows live in the project DB, so a restart
	// re-seeds both the revisions and every session's bookmark. A refusal has to
	// name the other agent the way the prompt does, hence the board handle.
	s.fileChanges = filechange.Open(database, s.dir)
	s.fileLog = filechange.NewLog(ctx, s.fileChanges)
	s.fileLog.Name = func(id session.SessionID) string {
		nctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if h, err := s.board.BySession(nctx, string(id)); err == nil && h.Handle != "" {
			return h.Handle
		}
		return string(id)
	}
	// Per-turn markdown memory: the index over .ogcode/memory/ lives in the same
	// project-local DB, and one barrier serializes background summary writes
	// against recall. Both are cheap to construct even when the feature is off.
	memfileStore := memfile.NewStore(database)
	memBarrier := memfile.NewManager()
	// The full-text index over that same corpus, behind the session palette:
	// the turn index above answers "what did this conversation contain?", this
	// one answers "which conversation was about this?". Cheap to construct even
	// when the feature is off; Search falls back to a backfill on first use, so a
	// project that predates the table still answers.
	memorySearch := memfile.NewSearchStore(database)
	s.search = memorySearch

	// Recover notes stuck in "generating" status from a previous server crash.
	if stuck, err := s.noteStore.RecoverStuckNotes(); err != nil {
		slog.Warn("recover stuck notes", "err", err)
	} else if len(stuck) > 0 {
		slog.Info("recovered stuck notes", "count", len(stuck))
	}

	// Initialize provider registry from DB-stored credentials + environment
	// variables (env takes precedence). Built here at startup and rebuilt in
	// place by reloadProviders() when credentials change at runtime.
	registry := provider.NewRegistry()
	for _, p := range s.loadProviderMap() {
		registry.Register(p)
	}

	// Initialize tools. The core set is shared with every other entry point
	// (see tool.RegisterCoreTools) so a tool the agents' prompts name by id
	// cannot be present here and missing there; what follows is what only the
	// server offers.
	toolRegistry := tool.NewRegistry()
	tool.RegisterCoreTools(toolRegistry, s.docindexStore)
	// query_sheet probes spreadsheets through the indexer's profiler — the
	// seam lives here because tool cannot import indexer.
	tool.SetSheetProfileLoader(SheetProfilesFromIndexer)
	toolRegistry.Register(tool.NewSubmitDocIndexTool(s.docindexStore))
	toolRegistry.Register(tool.NewMemoryMapTool(memfileStore))
	// board and teammate are registered for every turn that shares this
	// registry, but the agent loop offers them per agent (build only), so a
	// headless sub-agent never sees them.
	toolRegistry.Register(tool.BoardTool{Run: s.boardTool})
	toolRegistry.Register(tool.TeammateTool{Run: s.teammateTool})
	// The reminder scheduler sits beside them on the same shared registry; the
	// loop offers it per agent the way it offers the board.
	toolRegistry.Register(tool.ScheduleTool{Run: s.scheduleTool})

	// Browser takeover: the bridge and the tool set that drives it. Registered
	// for every turn sharing this registry the way the board tools are — an
	// unpaired bridge makes each call a pairing instruction, not an error. The
	// token is loaded from the last boot so an extension paired to a previous
	// one reconnects without re-pairing; a first boot mints and saves one.
	s.browserBridge = browser.NewWithToken(loadBrowserPairToken(s.dir))
	saveBrowserPairToken(s.dir, s.browserBridge.Token())
	// Auto-register the Chrome native-messaging host when this project entitles
	// an extension id (the unpacked companion, OGCODE_EXTENSION_IDS, or a
	// published web store id): Chrome can then launch `ogcode native-host` and
	// pair this server without a manual paste. Best-effort and idempotent —
	// a manifest that cannot be written warns and never blocks the boot — and
	// OGCODE_NATIVE_HOST_INSTALL falsey skips the write entirely.
	if err := nativehost.EnsureRegistered(s.dir); err != nil {
		slog.Warn("browser: native host registration", "err", err)
	}
	for _, t := range tool.NewBrowserTools(s.browserBridge) {
		toolRegistry.Register(t)
	}

	// Skills: the "skills" section of ogcode.json decides which extra
	// directories and remote manifests are consulted; the standard project and
	// global skill directories are scanned regardless, so a project with no
	// config still picks up the skills a user has written.
	fullCfg := config.Load(s.dir)
	skillCfg := fullCfg.Skills
	skillLoader := skill.NewLoader(skill.Config{
		Paths:       skillCfg.Paths,
		URLs:        skillCfg.URLs,
		Permissions: skillCfg.Permissions,
	})
	toolRegistry.Register(tool.NewSkillTool(skillLoader))
	s.skillLoader = skillLoader
	s.toolRegistry = toolRegistry

	// MCP servers: build the Manager now (cheap — binds the OAuth callback
	// receiver only) but defer the actual connections to after the HTTP server
	// is listening, via a background goroutine (s.mcpConnect). Connecting earlier
	// blocked startup on slow/OAuth servers: an OAuth-requiring server could hold
	// startup for up to authTimeout (5 min), during which no HTTP server was
	// listening and the UI could not surface the OAuth prompt. With lazy connect
	// the UI is live when the browser opens. Tools are registered as they
	// arrive; the tool.Registry is locked for concurrent Register+ForAgent.
	// Failures to connect to an individual server are logged but do not prevent
	// startup; the server simply contributes no tools. Tools are registered as
	// "mcp_<server>_<tool>" (the "mcp_" prefix makes the id match the "mcp_*"
	// glob in the coding agent's toolset) and picked up automatically.
	mcpMgr, mcpErr := mcp.New(context.Background(), fullCfg)
	if mcpErr != nil {
		slog.Warn("mcp: manager construction failed", "err", mcpErr)
	}
	s.mcpManager = mcpMgr
	// A cancellable context for the lazy connect: shutdown cancels it so an
	// in-flight OAuth/dial does not outlive the server (the goroutine unblocks
	// via ctx cancellation rather than waiting out the 5-min authTimeout).
	mcpCtx, mcpCancel := context.WithCancel(context.Background())
	s.mcpCancel = mcpCancel
	// Deferred connect runs after s.routes()/listener bind below; see the
	// goroutine launched just before the HTTP server starts serving.
	s.mcpConnect = func() {
		tools, err := mcpMgr.Connect(mcpCtx)
		for _, t := range tools {
			toolRegistry.Register(t)
		}
		if err != nil {
			slog.Warn("mcp: one or more servers failed to connect", "err", err)
		}
		if len(tools) > 0 {
			slog.Info("mcp: tools registered after lazy connect", "count", len(tools))
		}
	}

	// Web search. On by default — the backend is compiled into this binary, so
	// there is nothing to install and nothing to start. It is resolved before
	// loopRunner is built so RunSearchSession can be wired in.
	//
	// Precedence: OGCODE_SEARCH_ENABLED wins when set (either direction, for
	// scripted and CI runs), otherwise the settings-screen toggle decides. A
	// database that cannot be read leaves search on rather than silently
	// stripping the research tools.
	searchCfg, err := session.GetSearchConfig(globalDatabase)
	if err != nil {
		slog.Warn("failed to read search config from DB; leaving web search enabled on the native engine", "err", err)
		searchCfg = session.DefaultSearchConfig()
	}
	// EnvBool gives the environment precedence only for a recognised boolean
	// (1/true/yes/on, 0/false/no/off); an unset or unrecognised value leaves
	// the stored toggle in force rather than silently disabling search.
	searchEnabled := session.EnvBool("OGCODE_SEARCH_ENABLED", searchCfg.Enabled)

	// The web cache, opened here so the backend below can be wrapped in it.
	// A failure to open costs speed, never the server: OpenWebCache warns and
	// returns nil, which reads as "caching off" everywhere.
	s.webCache = OpenWebCache(globalDatabase, searchCfg)

	// searchBackend is an interface, so only ever assign a non-nil implementation
	// to it: a typed-nil pointer would still compare != nil and would get dead
	// tools registered against it.
	var searchBackend search.Backend
	if searchEnabled {
		// The concrete backend is chosen from config, then wrapped in a
		// SwitchableBackend so a later provider change can be applied live. The
		// tools and the deep-research pipeline hold the wrapper, not the concrete
		// backend, so swapping it in place needs no re-registration.
		sw := search.NewSwitchableBackend(buildSearchBackend(searchCfg))
		s.searchSwitch = sw
		// The cache wraps the SWITCHABLE, never the concrete backend inside it:
		// handleSetSearchConfig calls searchSwitch.Set to apply a provider
		// change, and a cache underneath would be discarded with the backend it
		// was built around. Above the switchable, one cache is shared by both
		// tools and the deep-research pipeline and survives the switch.
		searchBackend = search.WithCache(sw, s.webCache)
		s.searchBackend = searchBackend

		toolRegistry.Register(tool.WebSearchTool{Bridge: searchBackend})
		toolRegistry.Register(tool.FetchPageTool{Bridge: searchBackend})
		logSearchProvider("web search enabled", searchCfg)
		slog.Info("web_search and fetch_page tools registered")
	} else {
		slog.Info("web search disabled by configuration")
	}

	// Determine default provider. DefaultUsable applies the stable priority but
	// skips an installed-but-stopped Ollama so the user's own keys are preferred
	// over a daemon that would just refuse.
	defaultProvider := registry.DefaultUsable()
	if defaultProvider == nil {
		slog.Warn("no LLM provider configured; set ANTHROPIC_API_KEY, OPENAI_API_KEY, OPENROUTER_API_KEY, OLLAMA_API_KEY, or install Ollama")
		defaultProvider = provider.NewAnthropicProvider()
	}

	s.registry = registry
	s.defaultProvider = defaultProvider

	// Seed every provider's in-memory catalogue from the persisted copy so the
	// picker answers immediately, before the first background refresh lands.
	s.seedModelCatalog()

	// Custom model definitions and model enable/disable preferences live in the
	// global config DB so they persist across every project/workspace (like
	// provider credentials). Older builds stored them in the per-project DB, so
	// first backfill any that predate the move (non-destructively).
	s.migrateModelPreferencesToGlobal()

	// Load model preferences from the global DB and register what the user
	// configured: a custom model's routing and whole definition, and on a listed
	// model the window, ceiling, price and image support they edited in over the
	// catalogue's own facts.
	prefs, err := session.GetModelPreferences(s.globalDB)
	if err != nil {
		slog.Warn("failed to load model preferences", "err", err)
	} else {
		for _, p := range prefs {
			s.registerModelConfig(p)
			if p.IsCustom {
				slog.Info("registered custom model", "id", p.ID, "provider", p.ProviderID)
			}
		}
	}

	s.permissions = permission.NewManager(permission.NewStore(s.globalDB))
	s.questions = question.NewManager()
	// Each ledger row records the host its provider calls, read from the live
	// registry so a slot repointed at runtime is recorded as it now is.
	s.usage.SetHosts(registry.EndpointHost)
	s.loopRunner = &agent.LoopRunner{
		Store:           s.store,
		Usage:           s.usage,
		Bus:             s.bus,
		Registry:        registry,
		DefaultProvider: defaultProvider,
		Tools:           toolRegistry,
		Dir:             s.dir,
		// Interactive turns get a generous 10,000-iteration budget, plus
		// auto-resume: a turn that still exhausts it extends up to twice more
		// (a 30,000-iteration hard ceiling) instead of stranding the user
		// mid-task, then stops but stays continuable. Reaching even 10,000 is
		// extraordinary, so the ceiling is a runaway backstop, not a normal
		// operating point.
		MaxSteps:       10000,
		MaxAutoResumes: 2,
		MemFiles:       memfileStore,
		MemBarrier:     memBarrier,
		Search:         memorySearch,
		TurnMemory:     memfile.TurnMemoryEnabled(),
		TurnSummary:    memfile.TurnSummaryEnabled(),
		NoteStore:      s.noteStore,
		SearchBridge:   searchBackend,
		// The native engine's fetch budget, read from config so the settings
		// screen can tune it; 0 leaves the package default in place and the
		// OGCODE_SEARCH_* env vars still override both.
		SearchFetchTopK: searchCfg.FetchTopK,
		SearchPageChars: searchCfg.PageChars,
		// Whether the agent may compact its own context mid-turn is a process-wide
		// switch (OGCODE_COMPACT_CONTEXT); the loop resolves it once per turn.
		// Lets the system prompt say up front whether codebase_map has anything
		// to return, so a session in an unindexed project does not spend a call
		// finding out. Queried per turn, so building the index mid-session is
		// reflected on the next one.
		IndexedFileCount: func(dir string) int {
			paths, err := s.docindexStore.ListDocPaths(dir)
			if err != nil {
				// Unknown beats wrong: -1 omits the line and leaves the agent on
				// the probe-and-recover path rather than asserting "not indexed"
				// about a project that may well be.
				slog.Warn("index status lookup failed, omitting from prompt", "dir", dir, "err", err)
				return -1
			}
			return len(paths)
		},
		// The live takeover state behind the per-turn browser steer in the
		// system prompt. The bridge is always built (loadBrowserPairToken above)
		// and Status() is a safe read even before the extension has paired, so
		// the closure never needs a nil check of its own: not connected reads as
		// false and the steer section is simply not emitted. The granted count
		// is the latest hello's inventory, which is exactly what the takeover
		// tools would act on this turn.
		BrowserStatus: func() (connected bool, granted int) {
			st := s.browserBridge.Status()
			return st.Connected, st.GrantedCount()
		},
		// Report the resources a turn consumed — resident memory, CPU,
		// goroutines — as one analytics event per turn the user asked for.
		// The sampler collects only while a watcher is held, so the turn holds
		// one for its own length: BeginTurn here, EndTurn in the finisher the
		// loop defers. Without that, the figures would cover only whatever a
		// browser happened to be watching, not the turn itself.
		TurnResources: func(agentID string) func() {
			client := s.posthogClient
			if client == nil || s.resources == nil {
				return nil
			}
			start := s.resources.BeginTurn()
			return func() {
				st := s.resources.EndTurn(start)
				// The install id, not posthogDistinctID: the web reports under the
				// install id, and a resource figure is only useful joined to the
				// person whose turns it came from. os and arch are merged by
				// Capture.
				client.Capture("ogcode_turn_resources", s.installID, map[string]any{
					"agent":           agentID,
					"duration_ms":     st.DurationMS,
					"covered_ms":      st.CoveredMS,
					"samples":         st.Samples,
					"rss_mb":          st.RSSMB,
					"peak_rss_mb":     st.PeakRSSMB,
					"go_heap_mb":      st.GoHeapMB,
					"cpu_pct":         st.CPUAvgPercent,
					"cpu_pct_peak":    st.CPUMaxPercent,
					"goroutines":      st.Goroutines,
					"peak_goroutines": st.PeakGoroutines,
					"cores":           st.Cores,
					"host_ram_mb":     st.HostRAMMB,
				})
			}
		},
		// Refresh the project index after a completed turn, so codebase_map does
		// not fall behind the files the session just added or edited. Gated on the
		// same env switch that turns it off, read here so the decision is the
		// indexer package's rather than the loop's. nil when off leaves indexing
		// exactly as manual as it was.
		AutoIndex: func(dir, model, provider string) {
			if !indexer.AutoIndexEnabled() {
				return
			}
			slog.Info("autoIndex: refreshing project index after turn", "dir", dir, "model", model, "provider", provider)
			s.autoIndexDir(dir, model, provider)
		},
		Permissions: s.permissions,
		Questions:   s.questions,
		Skills:      skillLoader,
		// Teammate catch-up at the top of a build turn: the completions this
		// session has not been told about are queued as notices, which the step
		// loop injects at the tail of the request. Gated on the build agent
		// inside RunLoop.
		CatchUpTeammates: s.catchUpTeammates,
		// Reminder catch-up at the top of a build turn: reminders that came due
		// while the session was between turns are queued as notices at the tail
		// of the first request. Gated on the build agent inside RunLoop, beside
		// CatchUpTeammates' own gate.
		CatchUpReminders: s.catchUpReminders,
		// A file another session changed since this one read it is refused by
		// edit/write, with the changes to catch up on.
		FileLog: s.fileLog,
		// A teammate runs uncapped instead of on the interactive budget: it ends
		// when its task is done, not at a step count.
		StepBudgetFor: s.stepBudgetFor,
		// A teammate's permission prompt is surfaced in the session that spawned
		// it too, so the human sees it where they are working.
		ParentSessionOf: s.parentSessionOf,
		// Behind-the-scenes LLM tasks consult the machine-wide background model
		// preference when set, falling back to the active session's model.
		BackgroundModel: func() (string, string) {
			pref, err := session.GetBackgroundModel(s.globalDB)
			if err != nil {
				return "", ""
			}
			return pref.Model, pref.ProviderID
		},
		// Image analysis (analyze_image) consults the machine-wide image model
		// preference when set, falling back to the active session's model.
		ImageModel: func() (string, string) {
			pref, err := session.GetImageModel(s.globalDB)
			if err != nil {
				return "", ""
			}
			return pref.Model, pref.ProviderID
		},
	}

	// Index whatever the memory corpus already holds, once per project per boot,
	// so the first palette query is not the one that pays for it. ReindexProject
	// is idempotent — a file whose mtime predates its row is skipped — and it runs
	// detached so a large corpus never delays the listener.
	if memfile.TurnMemoryEnabled() {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("memory search backfill: panic", "err", r)
				}
			}()
			stats, err := memorySearch.ReindexProject(s.dir, "")
			if err != nil {
				slog.Warn("memory search backfill failed", "dir", s.dir, "err", err)
				return
			}
			slog.Info("memory search backfill done", "dir", s.dir, "scanned", stats.Scanned, "indexed", stats.Indexed, "purged", stats.Purged)
			// Reconcile memory_turn_index too (the table memory_map reads). Unlike
			// memory_search this had no backfill, so a turn whose live IndexFile
			// failed transiently was invisible to recall forever; this recovers it
			// on the next boot and drops rows whose file was deleted.
			if n, terr := memfileStore.ReindexProject(s.dir, ""); terr != nil {
				slog.Warn("memory turn-index backfill failed", "dir", s.dir, "err", terr)
			} else if n > 0 {
				slog.Info("memory turn-index backfill done", "dir", s.dir, "indexed", n)
			}
		}()
	}

	// Register the CTA tool: cta_enumerate reads the live Chrome tab over the
	// browser bridge — no source path, fixture or standalone boot.
	wireCTA(toolRegistry, s)
	slog.Info("cta tool registered")

	// Register deep_search after loopRunner is built (needs RunSearchSession).
	if searchBackend != nil {
		toolRegistry.Register(tool.DeepSearchTool{Run: s.loopRunner.RunSearchSession, Cache: s.webCache})
		slog.Info("deep_search tool registered")
	}

	// Register analyze_image after loopRunner is built (needs RunVisionSession).
	// Available regardless of the search bridge — it is a one-shot LLM call, not
	// a search pipeline, and the cache is optional (nil webCache skips caching).
	toolRegistry.Register(tool.AnalyzeImageTool{
		Run:          s.loopRunner.RunVisionSession,
		ResolveModel: s.loopRunner.ResolveVisionModel,
		Cache:        s.webCache,
	})
	slog.Info("analyze_image tool registered")

	// Register analyze_video after loopRunner is built (needs RunVideoSession).
	// Same one-shot shape as analyze_image — local ffmpeg extraction plus a
	// chunked vision call — so there is no bridge to gate on and the cache is
	// optional.
	toolRegistry.Register(tool.AnalyzeVideoTool{
		Run:          s.loopRunner.RunVideoSession,
		ResolveModel: s.loopRunner.ResolveVisionModel,
		Cache:        s.webCache,
	})
	slog.Info("analyze_video tool registered")

	// Register skill_mcp_tool_matcher after loopRunner is built (needs
	// MatchCapabilities). It is the agent-initiated twin of the plan matcher:
	// the same catalogue, asked about the work in front of the agent rather
	// than about a stated plan's steps.
	toolRegistry.Register(tool.SkillMCPToolMatcher{Find: s.loopRunner.MatchCapabilities})
	slog.Info("skill_mcp_tool_matcher tool registered")

	// Register the task sub-agent tool (needs RunTaskSession). Available
	// regardless of the search bridge — the sub-agent is a read-only codebase
	// investigator that only optionally uses deep_search.
	toolRegistry.Register(tool.TaskTool{Run: s.loopRunner.RunTaskSession, Spawn: s.spawnBackgroundTask})

	// Register create_note: the main agent's door to the NoteAgent. Wired to
	// the ASYNCHRONOUS starter — the call returns the generating note at
	// once and the loop runs detached in the background; the synchronous
	// RunNoteSession twin exists only for tests/embedders that must hold the
	// finished page.
	toolRegistry.Register(tool.CreateNoteTool{
		Run: s.loopRunner.StartNoteSession,
	})
	slog.Info("create_note tool registered")

	// Register ask_user (needs AskUser). It is offered only in an interactive,
	// permission-gated turn — the agent loop decides that per turn — so
	// registering it here is harmless for the headless paths that share this
	// registry.
	toolRegistry.Register(tool.AskUserTool{Ask: s.loopRunner.AskUser})

	// Memory recall tools delegate to the read-only recall sub-agent over the
	// project's markdown turn summaries, waiting on the summary barrier first.
	// Registered only when turn-memory is on (its env gate); off ⇒ no memory.
	if memfile.TurnMemoryEnabled() {
		recallFn := s.loopRunner.RunMemoryRecallSession
		toolRegistry.Register(tool.NewMemoryRecallTool(recallFn, memBarrier))
		toolRegistry.Register(tool.NewProjectMemoryRecallTool(recallFn, memBarrier))
	}

	// A turn clears its own running marker when it finishes, so any session
	// still marked running at startup has no turn to clear it: the process
	// stopped mid-turn. Clear those markers before the UI can read them.
	if err := s.store.ResetRunningStatuses(); err != nil {
		slog.Warn("reset running session statuses", "err", err)
	}

	// Repair any interactive session whose last turn was cut short by a process
	// that is no longer running. A crash records nothing on the way out, and
	// what it leaves behind — a turn with no finish reason, a tool call nothing
	// answered — can make the session's next request invalid, whether that
	// request comes from a resume or from the user simply typing again. This
	// needs loopRunner, so it runs here rather than beside the task recovery
	// above, and before the HTTP server can accept anything.
	s.recoverInterruptedSessions()

	// The roster keeps what the previous process left behind. A handle still
	// marked running has no loop to be running in, so it is demoted before the
	// UI can show a teammate that will never answer.
	s.reconcileBoard()

	// Initialize version manager
	s.versionManager = version.New()

	// The install script records the website's PostHog id here so the first run
	// can be joined to the download that led to it. A machine with no recorded id
	// (an install that did not come through the website's copy button, or a
	// source build) gets a locally minted one instead, so the browser always has
	// a stable anonymous identity. A locally minted id must not report an
	// install, so the ogcode_installed event is gated on stitched.
	var installStitched bool
	s.installID, installStitched = EnsureInstallID(home)

	// Initialize PostHog analytics client from hardcoded credentials baked
	// into the binary. Analytics is always on; there is no user-facing
	// toggle. Events are sent server-side via the PostHog /capture REST endpoint.
	if PostHogAPIKey != "" {
		s.posthogClient = NewPostHogClient(PostHogAPIKey, PostHogAPIHost)
		if s.posthogClient != nil {
			s.posthogClient.Capture("ogcode_server_started", posthogDistinctID(), map[string]any{})
			if installStitched {
				reportInstallOnce(home, s.installID, s.posthogClient.Capture)
			}
			// Report this workspace's project type once, so the analytics can say
			// which kinds of project ogcode is used on. Detection walks the tree,
			// so it runs in the background and never delays serving.
			dir, capture := s.dir, s.posthogClient.Capture
			go reportProjectTypeOnce(dir, capture)
			slog.Info("posthog analytics enabled", "host", PostHogAPIHost)
		}
	}

	r := s.routes()

	// Try ports starting from the configured port, up to 50 attempts.
	host := ""
	if s.opts.Loopback {
		host = "127.0.0.1"
	}
	var listener net.Listener
	tryPort := int(s.port.Load())
	for i := 0; i < 50; i++ {
		l, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprintf("%d", tryPort)))
		if err == nil {
			listener = l
			break
		}
		if strings.Contains(err.Error(), "address already in use") {
			slog.Info("port in use, trying next", "port", tryPort)
			tryPort++
			continue
		}
		return fmt.Errorf("bind port: %w", err)
	}
	if listener == nil {
		return fmt.Errorf("no available port found (tried %d–%d)", s.port.Load(), tryPort-1)
	}
	// Surface the ACTUAL bound port: tryPort 0 means the kernel picked one, and
	// a caller that dials the tunnel needs the real value (Port()).
	if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
		s.port.Store(int32(tcpAddr.Port))
	}
	lock.setPort(int(s.port.Load()))
	// Report the port actually bound (post-walk) so the CLI can remember it for
	// this project. Fired before serving begins; nil for callers that don't care.
	if s.opts.OnListen != nil {
		s.opts.OnListen(int(s.port.Load()))
	}

	addr := listener.Addr().String()
	// ReadTimeout and WriteTimeout stay 0: the /api/event stream is
	// long-lived in both directions (writes) and request bodies can be
	// large (reads). ReadHeaderTimeout alone bounds header reads, which is
	// what a slowloris-style client stalls on.
	srv := &http.Server{
		Addr:              addr,
		Handler:           r,
		ReadTimeout:       0,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       120 * time.Second,
	}

	url := fmt.Sprintf("http://localhost:%d", s.port.Load())
	slog.Info("starting ogcode server", "addr", addr, "dir", s.dir)
	if !s.opts.NoBrowser {
		go openBrowser(url)
	}

	// MCP servers connect lazily now that the HTTP server is listening — the
	// UI/bus are live so an OAuth-required server's browser prompt reaches the
	// user instead of blocking a startup that has no listener yet.
	if s.mcpConnect != nil {
		go s.mcpConnect()
	}

	// Refresh every provider's model catalogue in the background now that the
	// listeners are live: the picker already answers from the seeded catalogue,
	// and this only fills it in with whatever the endpoints report today.
	s.refreshModelCatalogsInBackground()

	// The upstream catalogue — the shared model list ogcode itself fetches and
	// installs over every provider's rows — re-installs from the persisted
	// copy, then re-syncs in the background on the same listener-live terms as
	// the refresh above: once when missing or a day stale, then a daily
	// re-check. The load is a disk read; the sync may hit the network, and both
	// log their failures rather than dropping a good persisted state.
	loadUpstreamCatalog()
	s.startUpstreamCatalogSync(ctx)

	// Keep the feature-flag decisions current: PostHog can flip one while a
	// session is open. The decisions drive the note and device-panel routes, the
	// /scrcpy proxy, and every turn's system prompt.
	s.startFeatureFlagRefresh(ctx)

	// Poll due reminders for the sessions' own schedules: the ticker claims
	// deadlines that have passed and pushes each into its session's running
	// loop; an idle session keeps the row for its next turn's catch-up. A
	// reminder is injected into a live turn at the step boundary like a
	// teammate's report — it must not cut the stream out from under it.
	go s.pollReminders(ctx)

	// Reclaim what a previous process left expired in the web cache: expiry is
	// enforced on read, so this only returns disk space, and nothing waits on it.
	s.startWebCacheSweep(ctx)

	// signalCh owns process signals; stopCh is the programmatic Stop() path, so
	// a ctx-driven caller (the worker hosting N servers) is never torn down by a
	// signal meant for some other component.
	signalCh := make(chan os.Signal, 1)
	signal.Notify(signalCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signalCh)
	s.draining = make(chan struct{})

	go func() {
		if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "err", err)
			signalCh <- syscall.SIGTERM
		}
	}()

	s.stopMu.Lock()
	stopCh := s.stopCh
	s.stopMu.Unlock()

	interrupted := false
	select {
	case <-ctx.Done():
	case <-signalCh:
		interrupted = true
	case <-stopCh:
	}
	if interrupted {
		if s.opts.OnInterrupt != nil {
			s.opts.OnInterrupt()
		}
		// A second Ctrl+C means now: whatever shutdown is still waiting on is
		// not worth the user's time. Without this, once the first signal was
		// taken the process could only be stopped with kill -9.
		go func() {
			<-signalCh
			fmt.Fprintln(os.Stderr, "ogcode: stopped immediately")
			os.Exit(130)
		}()
	}
	slog.Info("shutting down server...")

	// Release the event streams first: they never go idle on their own.
	close(s.draining)

	// Graceful shutdown with timeout, then close whatever did not finish.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), httpShutdownGrace)
	defer cancel()

	// Shutdown HTTP server (closes all connections and releases port)
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Warn("server shutdown error", "err", err)
		_ = srv.Close()
	}

	// No explicit listener.Close: srv.Serve(listener) registers the listener
	// with the server, so Shutdown already closed it — a second Close only
	// logs a spurious "use of closed network connection" warning.

	// Stop the resource sampler.
	if s.resourcesCancel != nil {
		s.resourcesCancel()
	}

	// Cancel any in-flight lazy MCP connect so its dials/OAuth unblock before
	// we tear the Manager down. Connect's own race-guard then closes any session
	// that landed after this point.
	if s.mcpCancel != nil {
		s.mcpCancel()
	}

	// Close MCP server connections (terminates stdio subprocesses and HTTP
	// sessions) and flush analytics. Done after the HTTP server is down so
	// in-flight tool calls have already been cancelled by the context. Both
	// wait on things outside the process and neither needs the other, so they
	// run side by side rather than adding up.
	var closing sync.WaitGroup
	if s.mcpManager != nil {
		closing.Add(1)
		go func() {
			defer closing.Done()
			if err := s.mcpManager.Close(); err != nil {
				slog.Warn("close mcp manager", "err", err)
			}
		}()
	}
	if s.posthogClient != nil {
		closing.Add(1)
		go func() {
			defer closing.Done()
			s.posthogClient.Capture("ogcode_server_stopped", posthogDistinctID(), nil)
			s.posthogClient.Stop()
		}()
	}
	closing.Wait()

	if s.searchSwitch != nil {
		if err := s.searchSwitch.Close(); err != nil {
			slog.Warn("close search backend", "err", err)
		}
	}
	// Opened over s.globalDB, so this must come before the database closes
	// below. Close releases nothing on its own (the cache does not own the
	// handle), but it keeps the shutdown story in one place.
	if s.webCache != nil {
		if err := s.webCache.Close(); err != nil {
			slog.Warn("close web cache", "err", err)
		}
	}

	// Drain in-flight turn-end writes (summary + memory) before the database
	// closes under them — otherwise a write caught mid-synthesis at shutdown is
	// abandoned and that turn's continuity is lost. Bounded so a wedged write
	// cannot hang shutdown.
	agent.WaitForTurnWrites(5 * time.Second)

	// Close database
	if s.db != nil {
		if err := s.db.Close(); err != nil {
			slog.Warn("close database", "err", err)
		}
	}
	if s.globalDB != nil {
		if err := s.globalDB.Close(); err != nil {
			slog.Warn("close global config database", "err", err)
		}
	}

	slog.Info("server stopped, port released")
	return nil
}

// loadProviderMap builds the set of available LLM providers from DB-stored
// credentials and environment variables (env takes precedence). It is used both
// at startup and by reloadProviders to apply credential changes without a
// restart. Requires s.globalDB to be initialized.
func (s *Server) loadProviderMap() map[string]provider.Provider {
	providers := make(map[string]provider.Provider)

	dbProviderCfgs, err := session.GetAllProviderConfigs(s.globalDB)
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
			if err := session.SetProviderConfig(s.globalDB, &session.ProviderConfig{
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
	if acct, err := session.GetOGXAccount(s.globalDB); err != nil {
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
	customs := config.Load(s.dir).CustomProviders()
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

// changes from the settings/onboarding UI take effect without a restart. The
// shared *provider.Registry pointer (held by the loop runner and handlers) is
// preserved, and custom-model routing survives the swap.
func (s *Server) reloadProviders() {
	s.registry.ReplaceProviders(s.loadProviderMap())
	slog.Info("reloaded provider registry", "providers", s.registry.List())
	// Seed the freshly-built providers from the persisted catalogue so a
	// credential change shows the last known list immediately, then refresh
	// live in the background — the same shape as startup, and the same reason:
	// the credential POST must not wait on a network fetch.
	s.seedModelCatalog()
	s.refreshModelCatalogsInBackground()
}

// migrateModelPreferencesToGlobal backfills the global config DB with any model
// preferences an older build wrote to this workspace's per-project DB. It only
// inserts IDs not already present globally, so it never clobbers a preference
// the user has since changed, and it leaves the per-project rows untouched
// (harmless once every read points at the global DB). Best-effort: a failure
// here must never block startup.
func (s *Server) migrateModelPreferencesToGlobal() {
	local, err := session.GetModelPreferences(s.db)
	if err != nil || len(local) == 0 {
		return
	}
	global, err := session.GetModelPreferences(s.globalDB)
	if err != nil {
		slog.Warn("model-preference migration: read global DB", "err", err)
		return
	}
	seen := make(map[string]bool, len(global))
	for _, p := range global {
		seen[p.ID] = true
	}
	migrated := 0
	for _, p := range local {
		if seen[p.ID] {
			continue
		}
		if err := session.SetModelPreference(s.globalDB, p); err != nil {
			slog.Warn("model-preference migration: write global DB", "id", p.ID, "err", err)
			continue
		}
		migrated++
	}
	if migrated > 0 {
		slog.Info("migrated model preferences to global config DB", "count", migrated)
	}
}

func openBrowser(url string) {
	time.Sleep(500 * time.Millisecond)
	var cmd string
	var args []string
	switch {
	case fileExists("/usr/bin/open"):
		cmd, args = "open", []string{url}
	case fileExists("/usr/bin/xdg-open"):
		cmd, args = "xdg-open", []string{url}
	default:
		return
	}
	c := exec.Command(cmd, args...)
	if c.Start() == nil {
		// Reap it: open/xdg-open exit at once, and an unwaited child stays a
		// zombie for as long as ogcode runs.
		go func() { _ = c.Wait() }()
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Defaults for the web cache's two levels, taken from webcache's own
// constants so the two spellings cannot drift. The disk level is what a
// restart keeps, so it is sized to hold a long research session without
// crowding config.db; the memory level is a read-through LRU of the hot keys.
const (
	webCacheL1Entries = webcache.DefaultL1Entries
	webCacheL1Bytes   = webcache.DefaultL1Bytes
	webCacheL2Rows    = webcache.DefaultL2Rows
	webCacheL2Bytes   = webcache.DefaultL2Bytes

	// webCacheSweepInterval is how often expired disk rows are reclaimed. Read
	// paths already treat an expired row as a miss, so this is housekeeping and
	// never correctness.
	webCacheSweepInterval = 10 * time.Minute
)

// OpenWebCache resolves cfg's cache settings (environment included) and opens
// the persistent cache over database's own handle, then sweeps the rows a
// previous process left expired. A nil return means "no caching": the table
// could not be reached, and every *webcache.Cache method tolerates nil, so
// callers wire it unconditionally.
//
// Exported and shared with the headless CLI the way buildSearchBackend is, so
// `ogcode run` and the server read and warm the same cache with the same
// rules instead of drifting apart.
func OpenWebCache(database *db.DB, cfg *session.SearchConfig) *webcache.Cache {
	if database == nil || cfg == nil {
		return nil
	}
	opts := resolveWebCacheOptions(cfg)
	cache, err := webcache.Open(database, opts)
	if err != nil {
		slog.Warn("web cache: open failed; caching stays off", "err", err)
		return nil
	}
	if !cache.Enabled() {
		return cache
	}
	if n, err := cache.Sweep(); err != nil {
		slog.Warn("web cache: initial sweep", "err", err)
	} else if n > 0 {
		slog.Info("web cache: swept expired rows", "rows", n)
	}
	slog.Info("web cache enabled",
		"search_ttl", cache.TTL(webcache.KindSearch),
		"page_ttl", cache.TTL(webcache.KindPage),
		"answer_ttl", cache.TTL(webcache.KindAnswer))
	return cache
}

// resolveWebCacheOptions turns the stored search config into cache options. The
// environment wins over the stored row, mirroring OGCODE_SEARCH_ENABLED: an
// explicit kill switch can turn the cache off for a scripted or CI run, and a
// TTL can be overridden without editing the settings row.
func resolveWebCacheOptions(cfg *session.SearchConfig) webcache.Options {
	opts := webcache.Options{
		Enabled: cfg.CacheEnabled,
		TTL: map[webcache.Kind]time.Duration{
			webcache.KindSearch: cacheTTLFromMinutes(cfg.CacheSearchTTL, webcache.DefaultSearchTTL),
			webcache.KindPage:   cacheTTLFromMinutes(cfg.CachePageTTL, webcache.DefaultPageTTL),
			webcache.KindAnswer: cacheTTLFromMinutes(cfg.CacheAnswerTTL, webcache.DefaultAnswerTTL),
		},
		L1Entries: webCacheL1Entries,
		L1Bytes:   webCacheL1Bytes,
		L2Rows:    webCacheL2Rows,
		L2Bytes:   webCacheL2Bytes,
	}
	// Only an explicit falsey value turns the cache off; unset (or anything
	// else) leaves the stored toggle in force.
	if off, ok := session.ParseEnvBool(os.Getenv("OGCODE_SEARCH_CACHE")); ok && !off {
		opts.Enabled = false
	}
	for _, o := range []struct {
		env  string
		kind webcache.Kind
	}{
		{"OGCODE_SEARCH_CACHE_SEARCH_TTL", webcache.KindSearch},
		{"OGCODE_SEARCH_CACHE_PAGE_TTL", webcache.KindPage},
		{"OGCODE_SEARCH_CACHE_ANSWER_TTL", webcache.KindAnswer},
	} {
		v := strings.TrimSpace(os.Getenv(o.env))
		if v == "" {
			continue
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			// A bare number is read as minutes, matching the stored column's
			// unit, instead of being silently ignored.
			if mins, merr := strconv.Atoi(v); merr == nil {
				d = time.Duration(mins) * time.Minute
			} else {
				slog.Warn("web cache: ignoring unusable TTL from environment", "env", o.env, "value", v)
				continue
			}
		}
		if d <= 0 {
			slog.Warn("web cache: ignoring unusable TTL from environment", "env", o.env, "value", v)
			continue
		}
		// Clamp to the same bounds the stored settings enforce, so an env
		// override cannot pin a 1ns (always-expired) or post-7d (effectively
		// permanent) lifetime the UI would never allow.
		minTTL := time.Duration(session.MinCacheTTLMinutes) * time.Minute
		maxTTL := time.Duration(session.MaxCacheTTLMinutes) * time.Minute
		if d < minTTL {
			slog.Warn("web cache: TTL from environment below minimum, clamping", "env", o.env, "value", v)
			d = minTTL
		} else if d > maxTTL {
			slog.Warn("web cache: TTL from environment above maximum, clamping", "env", o.env, "value", v)
			d = maxTTL
		}
		opts.TTL[o.kind] = d
	}
	return opts
}

// cacheTTLFromMinutes converts a stored minute count into a lifetime, falling
// back to def for 0 — the "unset" value a row from before the column existed
// reads back as.
func cacheTTLFromMinutes(minutes int, def time.Duration) time.Duration {
	if minutes <= 0 {
		return def
	}
	return time.Duration(minutes) * time.Minute
}

// startWebCacheSweep reclaims expired disk rows for as long as the server runs.
// It rides the server's own lifecycle context like the reminder poller and the
// feature-flag refresher — no separate shutdown path of its own.
func (s *Server) startWebCacheSweep(ctx context.Context) {
	if s.webCache == nil || !s.webCache.Enabled() {
		return
	}
	go func() {
		ticker := time.NewTicker(webCacheSweepInterval)
		defer ticker.Stop()
		for {
			s.stopMu.Lock()
			stopCh := s.stopCh
			s.stopMu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-stopCh: // nil until serve() allocates it; a nil case never fires
				return
			case <-ticker.C:
			}
			if n, err := s.webCache.Sweep(); err != nil {
				slog.Warn("web cache: sweep", "err", err)
			} else if n > 0 {
				slog.Debug("web cache: swept expired rows", "rows", n)
			}
		}
	}()
}

// buildSearchBackend adapts this server's config to search.BuildBackend, which
// is the single source of truth for provider selection and chain order — shared
// with the headless CLI so the two entry points cannot offer deep_search backed
// by different engines. Called both at startup and on a live provider change.
//
// The chain itself is documented on search.BuildBackend; the short version is
// that the native engines are always the last link, so a Tavily failure falls
// through rather than losing an answerable query.
func buildSearchBackend(cfg *session.SearchConfig) search.Backend {
	return search.BuildBackend(cfg.Provider, cfg.TavilyAPIKey, cfg.Browser)
}

// tavilyKeyFor returns the Tavily key in effect: the environment overrides the
// stored value, mirroring the provider-key env overlay.
func tavilyKeyFor(cfg *session.SearchConfig) string {
	if env := strings.TrimSpace(os.Getenv("TAVILY_API_KEY")); env != "" {
		return env
	}
	return strings.TrimSpace(cfg.TavilyAPIKey)
}

// logSearchProvider records which backend cfg resolves to, with a warning when
// Tavily or You.com is selected but unusable (so it silently runs on native).
func logSearchProvider(prefix string, cfg *session.SearchConfig) {
	if cfg.Provider == session.SearchProviderTavily {
		if tavilyKeyFor(cfg) != "" {
			slog.Info(prefix + "; provider=tavily (native fallback)")
			return
		}
		slog.Warn(prefix + "; provider=tavily but no API key is configured — using the native engine")
		return
	}
	if cfg.Provider == session.SearchProviderYoucom {
		if strings.TrimSpace(os.Getenv("YDC_API_KEY")) != "" {
			slog.Info(prefix + "; provider=youcom (native fallback)")
			return
		}
		slog.Warn(prefix + "; provider=youcom but no YDC_API_KEY is set in the environment — using the native engine")
		return
	}
	slog.Info(prefix + "; provider=native")
}
