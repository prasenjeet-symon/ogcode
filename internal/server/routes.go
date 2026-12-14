package server

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

func (s *Server) routes() http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	// Preview hostnames (<port>.<preview-domain>) are dispatched before any
	// route, so a service at its own origin root answers for every path —
	// including /api/... — exactly as it would if it were reachable directly.
	// And before the middleware below, which is ogcode's own: a preview
	// response must not carry ogcode's CORS policy, and the proxy must see the
	// real peer rather than one RealIP took from a client header. See
	// previewHostDispatch.
	r.Use(s.previewHostDispatch)
	// Capture the connection's peer before RealIP rewrites RemoteAddr from
	// X-Forwarded-For: isLoopbackPeer gates the browser pair/bridge/status
	// surfaces on the peer that actually dialed, which no header can forge.
	// RealIP stays for its other consumers (logs, routing).
	r.Use(capturePeerAddr)
	r.Use(middleware.RealIP)
	r.Use(accessLog(slog.LevelDebug))
	r.Use(recoverer)
	r.Use(corsMiddleware)

	r.Route("/api", func(r chi.Router) {
		// Scope the not-found handler to /api so unknown endpoints return JSON
		// 404s. Without this they fall through to the SPA fallback and answer
		// 200 text/html, which the web client then tries to JSON.parse — turning
		// a clear "no such endpoint" into an opaque syntax error.
		r.NotFound(func(w http.ResponseWriter, req *http.Request) {
			writeJSON(w, http.StatusNotFound, map[string]string{
				"error": "no such API endpoint: " + req.URL.Path,
			})
		})
		r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{
				"error": "method " + req.Method + " not allowed for " + req.URL.Path,
			})
		})

		r.Get("/event", s.handleEvent)
		r.Get("/path", s.handlePath)
		r.Get("/agent", s.handleAgents)
		r.Get("/models", s.handleModels)
		r.Post("/models/refresh", s.handleModelsRefresh)
		// Upstream catalogue: the shared model list ogcode fetches itself.
		// Status reads when it last landed; sync forces a fetch now.
		r.Get("/models/catalog/status", s.handleCatalogStatus)
		r.Post("/models/catalog/sync", s.handleCatalogSync)
		r.Get("/config", s.handleConfig)
		r.Get("/git/status", s.handleGitStatus)
		r.Get("/git/diff", s.handleGitDiff)
		r.Get("/git/commits", s.handleGitCommits)
		r.Get("/git/commit/{sha}", s.handleGitCommit)
		r.Post("/git/stage", s.handleGitStage)
		r.Post("/git/unstage", s.handleGitUnstage)
		r.Post("/git/commit", s.handleGitCommitCreate)

		r.Post("/models/preference", s.handleSetModelPreference)
		r.Delete("/models/preference/{id}", s.handleDeleteModelPreference)
		r.Get("/models/background", s.handleGetBackgroundModel)
		r.Post("/models/background", s.handleSetBackgroundModel)
		r.Get("/models/image", s.handleGetImageModel)
		r.Post("/models/image", s.handleSetImageModel)
		r.Get("/audio-prefs", s.handleGetAudioPrefs)
		r.Post("/audio-prefs", s.handleSetAudioPrefs)

		r.Get("/theme", s.handleGetTheme)
		r.Post("/theme", s.handleSetTheme)
		r.Delete("/theme/{directory}", s.handleDeleteTheme)

		r.Get("/appearance", s.handleGetAppearance)
		r.Post("/appearance", s.handleSetAppearance)

		r.Get("/voice", s.handleGetVoice)
		r.Post("/voice", s.handleSetVoice)
		r.Post("/voice/speech", s.handleVoiceSpeech)

		// Which navigation panels this project has folded. Stored in the
		// project DB, like the per-project theme above.
		r.Get("/ui/nav", s.handleGetNavState)
		r.Post("/ui/nav", s.handleSetNavState)

		r.Get("/search/config", s.handleGetSearchConfig)
		r.Post("/search/config", s.handleSetSearchConfig)
		r.Post("/search/config/validate", s.handleValidateSearchKey)

		// The web cache that sits above the search backend: size and counters for
		// the settings screen, and a clear button. Both answer 200 with the cache
		// disabled, so a client never has to special-case "off".
		r.Get("/search/cache", s.handleGetSearchCache)
		r.Post("/search/cache/clear", s.handleClearSearchCache)

		r.Get("/providers/config", s.handleGetProviderConfigs)
		r.Post("/providers/config/{id}", s.handleSetProviderConfig)
		r.Post("/providers/config/{id}/validate", s.handleValidateProviderConfig)
		r.Delete("/providers/config/{id}", s.handleDeleteProviderConfig)
		r.Get("/providers/ollama/status", s.handleOllamaStatus)
		r.Get("/providers/concurrency", s.handleGetProviderConcurrency)
		r.Post("/providers/concurrency", s.handleSetProviderConcurrency)

		// Outbound proxy (internal/proxy): how this process reaches model
		// providers, gateways and search. Stored machine-wide; the
		// HTTP_PROXY/HTTPS_PROXY/ALL_PROXY environment still wins.
		r.Get("/proxy", s.handleGetProxyConfig)
		r.Post("/proxy", s.handleSetProxyConfig)

		// OGX: the OG Lab plan. Connect hands off to the browser; callback is
		// the redirect target that browser comes back to (top-level
		// navigation, not fetch).
		r.Post("/ogx/connect", s.handleOGXConnect)
		r.Get("/ogx/callback", s.handleOGXCallback)
		r.Get("/ogx/status", s.handleOGXStatus)
		r.Post("/ogx/refresh", s.handleOGXRefresh)
		r.Delete("/ogx", s.handleOGXDisconnect)

		r.Get("/pricing", s.handleGetPricing)
		// Spend across every project and model, from the global ledger.
		r.Get("/usage", s.handleUsageSummary)
		// Per-day activity series for the heatmap: sessions and tokens by day.
		r.Get("/activity", s.handleActivity)

		r.Get("/resources", s.handleResources)
		r.Get("/scrcpy/status", s.handleScrcpyStatus)
		r.Get("/scrcpy/devices", s.handleScrcpyDevices)

		// Browser takeover: the pairing surface and the websocket the companion
		// extension connects on.
		r.Get("/browser/status", s.handleBrowserStatus)
		r.Get("/browser/pair", s.handleBrowserPairGet)
		r.Post("/browser/pair", s.handleBrowserPairRotate)
		r.Get("/browser/bridge", s.handleBrowserBridge)
		r.Get("/preview/services", s.handlePreviewServices)
		r.Post("/preview/ports", s.handlePublishPreviewPort)
		r.Delete("/preview/ports/{port}", s.handleUnpublishPreviewPort)
		// The workspace public/ listing behind the Artifacts page's Files
		// category: every asset the agent left for the user to open or save.
		r.Get("/public/files", s.handleListPublicFiles)

		r.Get("/skills", s.handleListSkills)
		r.Post("/skills/{name}", s.handleSetSkillEnabled)

		r.Get("/mcp", s.handleListMCP)
		r.Post("/mcp/{name}", s.handleSetMCPEnabled)

		// Static segment above the {sessionID} subrouter below: chi prefers it,
		// and /session/search must never be read as a session id.
		r.Get("/session/search", s.handleSearchSessions)

		r.Route("/session", func(r chi.Router) {
			r.Get("/", s.handleListSessions)
			r.Post("/", s.handleCreateSession)

			r.Route("/{sessionID}", func(r chi.Router) {
				r.Get("/", s.handleGetSession)
				r.Patch("/", s.handleUpdateSession)
				r.Delete("/", s.handleDeleteSession)
				r.Post("/abort", s.handleAbortSession)
				r.Post("/resume", s.handleResumeSession)
				r.Post("/prompt", s.handlePrompt)
				r.Post("/guidance", s.handleGuidance)
				r.Get("/message", s.handleGetMessages)
				r.Get("/usage", s.handleSessionUsage)
				r.Get("/token", s.handleSessionTokens)
				r.Get("/permission", s.handleListPermissions)
				r.Post("/permission/{permissionID}", s.handlePermissionReply)
				r.Get("/question", s.handleListQuestions)
				r.Post("/question/{questionID}", s.handleReplyQuestion)
			})
		})

		// The notes routes and the Wiki — their read surface: a merged listing of
		// stored notes and bare .ogcode/notes/*.md files, plus a guarded reader
		// for disk-only pages — are always served.
		r.Route("/wiki", func(r chi.Router) {
			r.Get("/", s.handleListWiki)
			r.Get("/file", s.handleGetWikiFile)
		})

		r.Route("/notes", func(r chi.Router) {
			r.Get("/", s.handleListNotes)
			r.Post("/", s.handleCreateNote)
			r.Post("/transform", s.handleTransformText)
			r.Route("/{noteID}", func(r chi.Router) {
				r.Get("/", s.handleGetNote)
				r.Patch("/", s.handleUpdateNote)
				r.Delete("/", s.handleDeleteNote)
				r.Get("/versions", s.handleListNoteVersions)
				r.Get("/export", s.handleExportNote)
			})
		})

		r.Get("/vcs", s.handleVCS)
		r.Get("/version", s.handleVersion)
		r.Post("/version/check", s.handleVersionCheck)

		// Doc index
		r.Route("/docindex", func(r chi.Router) {
			r.Get("/build", s.handleDocIndexBuildStatus)
			r.Post("/build", s.handleBuildDocIndex)
			r.Get("/preview", s.handleDocIndexPreview)
			r.Get("/docs", s.handleListIndexedDocs)
			r.Get("/docs/content", s.handleReadDocContent)
			r.Get("/docs/raw", s.handleReadDocAsset)
			r.Get("/docs/entry", s.handleGetIndexedDoc)
			r.Get("/files", s.handleListIndexFiles)
			r.Get("/gitignore", s.handleGitignoreInfo)
			r.Get("/excludes", s.handleListExcludes)
			r.Post("/excludes", s.handleAddExclude)
			r.Delete("/excludes/{id}", s.handleDeleteExclude)
			r.Get("/consent", s.handleGetIndexConsent)
			r.Post("/consent", s.handleSetIndexConsent)
		})

		// Agent board: the tree of agents working in this directory and their
		// statuses. A teammate's stop is a plain handle-addressed POST so the
		// user can end one without going through the session routes.
		r.Get("/board/roster", s.handleBoardRoster)
		r.Post("/board/teammate/{handle}/stop", s.handleBoardStopTeammate)
		// Board posts: the notes agents and the user leave for each other. The
		// POST authors as "user" and is delivered like an agent's post — as an
		// ephemeral notice at the recipient's next step, never an interruption.
		r.Get("/board/posts", s.handleBoardPosts)
		r.Post("/board/posts", s.handleBoardPost)

		// The mutation history behind the file-change gate: what changed each
		// file, who said they were doing it and the diff — the review surface a
		// UI panel reads instead of opening the database.
		r.Get("/file-changes", s.handleFileChanges)

		// LaTeX compilation and rendering
		s.registerLatexRoutes(r)
	})

	// Serve the workspace's public/ directory. Registered before the SPA
	// fallback so /public paths reach real files rather than index.html.
	s.servePublic(r)

	// Forward /scrcpy/* to the separately-run ws-scrcpy device UI
	// (http://127.0.0.1:8000). Also before the SPA fallback.
	s.serveScrcpy(r)

	// Redirect the legacy /preview/<port>/* form onto the service's own preview
	// hostname, where previewHostDispatch proxies it. Also before the SPA
	// fallback (bare /preview is left to the SPA, where the preview page lives).
	s.servePreview(r)

	// Serve embedded web UI (or placeholder for dev)
	s.serveStatic(r)

	return r
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Reflect the caller's origin instead of answering "*": the UI is
		// same-origin in production and on a dev server in development, so a
		// wildcard buys nothing — and stamped next to a service's own header
		// (as on preview hosts) it is rejected by browsers. Scoped to actual
		// cross-origin callers: same-origin requests carry no Origin and get
		// no ACAO header stamped on them.
		if origin := r.Header.Get("Origin"); origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, x-ogcode-directory")
		// A cross-origin client (the web app on a dev server) can read only the
		// response headers listed here; the transcript pager needs this one.
		w.Header().Set("Access-Control-Expose-Headers", hasOlderHeader)
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
