# Release Notes: v0.69.0

## Minor: `analyze_audio` cuts at pauses, transcribes in parallel, can return word timing

A long recording is no longer cut on a blind 10-minute grid. ffmpeg's
`silencedetect` finds the pauses, and each nominal boundary moves to the
middle of the longest pause within ±75 seconds of it, so a chunk ends
between sentences instead of mid-word and the next starts on the far side
of the pause with no overlap to dedupe at the seam; with no pause nearby
the fixed grid and its overlap stand as before. Chunks then transcribe
four at a time — each is independent — with results placed back by index,
so a multi-hour file's wall clock drops roughly four-fold and the merged
transcript's order never depends on which reply lands first. A failed
chunk fails the attempt and the failover ladder reruns it with the next
candidate.

`timestamps=word` is new. The speech-to-text request asks for word
granularity, the words are re-based onto the recording's timeline, and
the result renders one word per line with centisecond stamps
(`[00:02:03.45] word`). Word timing needs the transcribe engine: the
native audio model hears the recording but returns no word timing, so a
word request routes to transcription even when Settings prefers native,
and forcing `engine=native` with `timestamps=word` refuses rather than
silently swapping. An endpoint that rejects `timestamp_granularities[]`
with a 400 is retried once without it, and a model that returns no words
falls back to segment lines — either way the result footer names the
granularity actually delivered, so nothing has to be inferred from the
stamp format.

## Minor: Settings reorganised into Personal, Agent and System pages

The single General page becomes seven screens. Personal: Appearance
(theme, accent, transcript density), Keyboard (every shortcut and the
model hotkeys in one place) and Audio & Voice (the audio engine choice
and the voice settings that were split across two pages). Agent: Models,
Defaults (the background models and provider concurrency), Capabilities
(Skills and MCP servers together) and Search & Web. System: Usage,
Advanced (workspace facts, indexing consent, the outbound proxy and the
shared model catalogue) and About. The nav column reads top-down as
three questions — how the app looks and feels to you, what the agent can
reach and run on, and what it cost and how this install is wired — with
group captions, a one-line subtitle under each page title, and looser
row and card spacing.

Old addresses keep resolving: `/settings/voice`, `/settings/skills` and
`/settings/mcp` redirect to the screen that now holds their controls, and
`/skills` lands on Capabilities, so bookmarks do not dead-end on the 404
page.

## Minor: the board posts panel is a composer card, folded by default

Composing a board post is now one card: the textarea sits over the To and
Topic controls, with Send and the byte counter inside it and an accent
ring when it has focus. Post rows gain hover surfaces, a topic chip and a
chevron on Show more, and the list height tracks the viewport instead of
a fixed 180px. The panel starts folded — the stored preference reads as
collapsed unless explicitly expanded — and the folded header carries a
one-line teaser of the newest post, so activity is visible without
opening the panel.

The To list now offers only agents currently running. Idle and finished
agents will never read a post addressed to them, so they are no longer
listed as recipients.

## Patch: a chat link never navigates the app's own tab away

Every link in a reply is rewritten before it reaches the DOM. External URLs
and app routes (`/public/…`, `/session/…`) open in a new tab with
`rel=noopener noreferrer`; workspace and filesystem paths — the bare
`internal/foo.go` and `/abs/path/file.md:12` forms a model writes after a
grep hit — become `/docindex?path=…` links that open the file in the
viewer (a trailing `:line` suffix is dropped, a `#fragment` rides along as
the heading to reveal) instead of resolving against the session URL onto
the app's 404 page. `#fragment` links stay in-page.

## Patch: `/public` assets always revalidate

Served files now carry `Cache-Control: no-cache`. Without it Chrome applies
heuristic freshness from `Last-Modified` and can show a stale copy of an
asset the agent just rewrote; the header still lets the server answer 304,
so unchanged files stay cheap.

# Release Notes: v0.68.0

## Major: `ogcode app`: a desktop shell with a real built-in browser

`ogcode app` opens the project's ogcode UI in a native desktop window whose
right-hand Browser panel is a real browser: one native Chromium
`WebContentsView` per tab, with the user and the agent driving the same view
at once. The Electron 45.8.2 runtime is pinned and provisioned under
`~/.ogcode/electron/<version>/…` (never the project directory), and the
embedded shell files are rewritten there on every launch. The panel belongs to
the session: each session gets its own Chrome profile, and its open state,
mode and last page are stored per session (migration 105, `session_ui_prefs`)
and restored when switching back. The agent's `browser_*` tools and
`cta_enumerate` run against the same views through a loopback control bridge,
and the per-turn steer names the surface an op without a tab will land on.
Each project window carries its own identity: the project name beside
ogcode, a project colour (the theme accent, or one derived from the path
while the accent is the default), a tinted icon, and on macOS a per-project
app bundle with a distinct bundle id. A new accent in Settings re-tints the
icons within about two seconds, and windows for different projects get
separate Electron profiles, so two `ogcode app` windows no longer share one
Chromium profile.

## Major: Session Changes: the cumulative diff of everything a session mutated

A new Changes panel tracks the files a session changed, cumulatively from the
session's first touch to what is on disk now, deleted files included. At the
first mutation of a file the before-bytes are captured (migration 106,
`file_change_baseline`) by `write`, `edit` and a pre-command snapshot for
shell commands, and `GET /api/session/{id}/changes` diffs them against the
current file on demand, with `?file=` returning the full unified diff. A file
that came back to its baseline is omitted; files over the 512 KB cap or
binary are listed with `diffOmitted`. The panel is two screens, a FILES list
and a full-height DIFF, with a back button and the usual right-panel resize
and fold state (migration 107); clicking a changed file at the end of a turn
opens its DIFF straight, and the panel's polls settle to the identical object
so the list no longer blanks every few seconds.

## Major: Dreaming: a periodic offer to defragment project memory

At most about once every two days (checked only at turn-end, never from a
timer), the active session shows a card offering a dreaming pass. Accepting
it posts a server-owned prompt as the next turn in the same session, so the
pass is visible and steerable like any other; "Not now" snoozes the full
interval. The contract makes each memory file `file_map`-suitable in place
(one claim-carrying `##` per topic), keeps `AGENTS.md`/`AGENT.md` in place
with no content moves, splits `MEMORY.md` by its own admission test and moves
dated history to `HISTORY.md` and procedures to `HOWTO.md` only where each
file's contract already puts them, snapshotting first and proving nothing
dropped with a span and token diff. The throttle lives per project (migration
103, `dreaming_state`).

## Major: `file_map` reads SQL and YAML

Two new codebase-map grammars. SQL is vendored in-tree with its scanner
(cgo); DDL statements are named schema-qualified and unquoted (a `DROP INDEX`
takes its name from the statement node), `-- +goose` markers never become a
table's doc comment, and since the grammar is Postgres-shaped its parse note
says so instead of sending a reader after a syntax error an SQLite or MySQL
file does not have. YAML comes from tree-sitter-yaml, with its quirk handled:
a comment the grammar parks inside a following collection no longer extends
the declaration above it, and a comment documents the node below it only at
that node's own column.

## Major: Declared context windows, a refreshed catalogue and long-context pricing

`ogcode.json` gains a `models` block:
`{"models": {"<model-id>": {"contextWindow": N}}}` declares a window the
serving host omits or understates, merged global then
project and authoritative like a window set in Settings (a learned window can
only shrink it). The CLI also now authenticates its own `/v1/models` listing
on a loopback base URL, which the cloud-URL gate had refused, so a served
`context_length` or `limit.context` is learned instead of discarded. The
catalogue is refreshed against live vendor pages to 198 models, 28 of them
carrying a long-context tier: OpenAI's 272K tier, Gemini 3.1 Pro and 2.5 Pro
over 200K, Claude Haiku 5.5 over 100K, MiniMax M3 over 512K and the existing
xAI 200K rows; long-context cache-write rates are carried end to end
(migration 102, `cache_write_price_per_m_long`).

## Minor: Generated reports open in the built-in browser when the turn ends

A browser-renderable file the turn produced (an HTML report, a PDF, an image)
is staged into the project's `public/` shelf and opened in a new tab of that
session's Browser panel when the turn ends, whichever way it ends, on the
interactive build agent only. A pane tab is addressed explicitly, so a
generated asset never lands in the user's own Chrome tab; the panel opens
with it.

## Minor: A compaction keeps the map the agent walked

A summarizer-driven compaction now appends an exact record of the session's
exploration (folders listed with `codebase_map`, files outlined with
`file_map`, files read and files changed), rebuilt from the trimmed tool
calls and their arguments rather than paraphrased by a model. It keeps the
newest 150 entries per list, travels with the summary wherever the summary
goes, and merges rather than re-summarizes when a later compaction folds the
earlier summary in. Measured on 13- and 20-file tasks in a 6,000-file
repository, the agent had been re-walking the same map after every
compaction.

## Minor: Browser control is fenced to the machine and the app's own origins

The browser-control routes now require a loopback Host and a same-host
Origin, so a tunnel Host or a page on another localhost port is refused
(403), the pair URL can no longer advertise `wss://` behind a TLS-terminating
tunnel, and the hub health endpoint refuses a foreign Host (DNS rebinding).
The hub's `?key=` query transport is removed from the server (ogweb 2.x
already sends the key as a subprotocol), a reconnecting extension keeps its
held tab inventory through a hello-less reconnect instead of dropping it, and
the native host's `filedata` op caps the file before reading it and denies
the user's private state: any dot-first segment under the home directory, and
credential or private-key files by name or extension anywhere.

## Minor: The composer measures itself, not the window

The composer is now a CSS container: below a 640px composer the three
permission pills collapse to one chooser trigger opening a menu (a bottom
sheet on phones), the Shazam pill drops its label below 460px, the effort
control becomes a gauge below 400px, and the toolbar is two clusters so any
wrap is one clean right-aligned row. This fixes the ragged three-row toolbar
when the browser panel squeezed the chat column inside a wide window. Theme
tokens are aliased to shadcn-style names across the stylesheet (rendering
identical; the radius ladder gains a step and prose gets a typeset rhythm).

## Minor: Benchmark: the Telegraf suite, offline agents and Harbor adapters

The bundled benchmark adds the Telegraf suite: fifteen symptom-only tasks on
one Telegraf v1.39.3 tree (about 6,200 files, 2,300 Go sources) carrying every
regression at once, nine of them spread over 10–20 source files. A new
`sandbox: "offline"` run setting puts the measured agent under macOS
`sandbox-exec` (loopback-only network, no access to task sources, results or
`hidden_paths`), proved on the machine before the first paid request;
`workdir`, `agent_env` and `ogcode_directive` join it, `model.context_window`
declares a window to the ogcode arm, and the wire proxy records each
request's reasoning effort. The `bench/` Harbor adapters return (ogcode,
opencode and the shared wire meter).

## Minor: Headless search Chrome on macOS uses a mock keychain

macOS Chrome launched for headless search gets `--use-mock-keychain`, so a
throwaway profile no longer pops a "Keychain Not Found" dialog.

## Minor: Effort on unrecognised hosts; site and docs refresh

An explicit effort level is now sent to an unrecognised OpenAI-compatible
host (a proxy or custom gateway) instead of being dropped. The homepage, blog
and docs site move to the light, editorial "Daylight journal" design, the
README and homepage quote the matched-medium benchmark rerun (60.1% median
cost saving), and every em dash is gone from the public surfaces: README,
site, blog, docs, notices and these release notes.

## Patch: Plumbing

Migration 104 (`project_ui_prefs.browser_panel_collapsed`) drops its column in
the Down step, so the down/up replay in the migration test passes again. The
browser extension's own harnesses stay green, and `browser.md`, the extension
protocol docs and the site pages describe the shipped behaviour.

# Release Notes: v0.67.0

## Major: Shazam mode: `compact_context` is offered by default and withheld per session

The agent-callable `compact_context` tool is now on unless the session asks it
off: `OGCODE_COMPACT_CONTEXT` keeps its veto (only an explicit falsey value,
`0`/`false`/`off`, disables the tool process-wide; unset, truthy or
unrecognised leaves the session in charge). The per-session switch is Shazam
mode, a lightning pill beside the approval mode in the composer. On, it
withholds `compact_context` for that session: the tool, its roughly 2.5 KB
system entry and the read-pressure reminders travel together, so the cached
prompt prefix stays byte-stable across steps; off (the default), normal mode
offers it automatically. The flag persists on the session row (migration 101
adds `session.shazam`, with a machine-wide `ui_prefs.session_shazam` default
where the last toggle wins), new and hosted sessions start in the stored
default, teammates and background tasks inherit their spawner's flag, `PATCH
/session/{id}` accepts `{"shazam": bool}`, and the composer wears an
accent-tinted border with a breathing halo while engaged (stilled under
reduced motion). Overflow compaction, proactive and reactive, is unaffected
in both modes.

## Minor: `compact_context` keeps the newest steps verbatim after the summary

An agent-driven compaction no longer cuts at the calling message exactly: it
keeps the newest few steps verbatim after the summary, because the exact paths,
error text and tool-result shape of the work in flight are what a paraphrase
loses worst. The tail is the newest assistant steps (up to 3 by default, each
step charged with its tool results and reasoning), bounded by a token budget of
a quarter of the model's window, capped at 12,000 tokens (8,000 on an unknown
window). If even the newest step alone busts the budget the tail is abandoned
whole and the watermark stays at the calling message, and a cut never lands
inside a step, so parallel tool calls and their results are never split.
`OGCODE_COMPACT_TAIL_STEPS` and `OGCODE_COMPACT_TAIL_TOKENS` override the
step count and ceiling (clamped), and the tool's description and summary
guidance say the tail is kept so the agent writes its summary for everything
before it.

## Minor: Smaller system prompts and tool wire, with every rule kept

The prompts and tool definitions were audited and tightened without dropping
behaviour. The five-agent system-prompt dump went 123,228 → 114,842 bytes
(−6.8%) and 76 measured blocks 218,544 → 201,517 bytes (−7.8%), with headings,
role variants, format examples and pinned phrases unchanged. The audit behind
it also made shared sections role-aware: Note, Subagent, Index and Memory
Recall stop telling the agent to ask a developer it has no channel to, viewport
and writer-only wording stays out of their prompts, and the helper prompts
(vision, audio, video, search routing, turn summary, compaction, memory scribe)
mark their inputs as data rather than instructions. In parallel, the lazy-tool
set grew from 10 to 16: `task`, `board`+`teammate`, `analyze_image`+
`view_image` and `cta_enumerate` now arrive on demand (the picture tools pair
with each other and ride the browser family with `cta_enumerate`), and the
matcher-on prompt carries a hand-written one-line inventory of every lazy tool
so the agent knows what exists before calling `skill_mcp_tool_matcher`. All 57
native tool definitions were then compressed and deduplicated: 99,955 →
84,896 bytes (−15.1%), browser shared conventions stated once in
`browser_status`, bringing the eager build wire's tool block from 48,206 to
29,176 bytes across the two steps (about 12.0K → 7.1K tokens).

## Minor: A connected browser is the research surface

When the Ogweb extension is paired and a tab granted, the per-turn steer now
tells the agent to do web research in the granted tab, opening source pages
and reading them as they render, with `deep_search` named as the fallback for
breadth one tab cannot carry, a site that refuses to be driven, or a bridge
that drops mid-turn. The steer is gated on the bridge alone (a search-less run
drops the `deep_search` sentence), and the `browser-takeover` skill and docs
say the same.

## Minor: Memory files are found by walking up the tree

`HISTORY.md` and `HOWTO.md` are now discovered like `MEMORY.md` and
`AGENTS.md`: searched upward from the working directory, outermost first,
closest file most specific, and listed in the prompt by the paths that were
found rather than assumed at the project root. Neither is loaded into the
prompt; the agent is pointed at them and opens what it needs.

## Minor: The benchmark package ships one task, ready to run

The bundled `ogcode-benchmark` harness is now 1.3.0: `ollama-quant-policy` is
the only task, its pinned fixture is bundled in the package so the archive runs
without setup, and it is the CLI default configuration (Muse Ember 1.1 at
medium, three reps). The seven removed deep tasks, their sample and the
external `bench/` adapters are gone, and the verifier warms a cold Go module
cache once before falling back to offline mode.

## Patch: Plumbing

macOS malloc-debugging variables (`MallocStackLogging`, `MallocStackLoggingLite`,
`MallocStackLoggingNoExit`) are stripped at startup after `.env` loads and
before anything spawns a child, so a leaked variable no longer injects banner
lines into every tool output, log and MCP child; `OGCODE_KEEP_MALLOC_LOGGING=1`
opts back in. The intent and search router prompts share the same compression
pass as the agent prompts, `browser.md` gains live google.com AI Mode notes,
and the docs site's memory and search pages describe the shipped behaviour.

# Release Notes: v0.66.0

## Major: One stored proxy routes every outbound call

ogcode now carries its own outbound proxy setting instead of relying on
whatever `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY` the launcher happened to
export. The setting lives machine-wide in `ui_prefs` (migration 098),
with a per-scheme field each, HTTP, HTTPS, an `ALL_PROXY` catch-all and
`NO_PROXY`, plus an include-list (migration 099): when
`proxy_only_proxy` is set, only the hosts it names go through the proxy
and everything else dials direct, so a tunnel can be scoped to one
region-blocked provider lane (opencode-go answering 403 `RegionError`
through an `ssh -D` SOCKS5 or privoxy tunnel) without rerouting every
other call. The same block can be written as `{"proxy":{...}}` in
`ogcode.json`, and Settings → General gains a Proxy group that shows a
field read-only when the environment already names it: the environment
still wins per variable, and loopback always bypasses, so a local model
is never tunnelled. What changes underneath is that there is now exactly
one resolver (`internal/proxy`), and every transport asks it: provider
calls, model listing, audio transcription, the OGX gateway check, the
browser-forged search transport, and the control-plane worker's master
dial, which previously dialled direct because its HTTP/2 transport
cannot speak CONNECT itself and now tunnels at the dialer. A headless
`ogcode run` loads the stored setting before its first provider call,
exactly as the server does.

## Minor: Startup stops re-doing settled work

Three pieces of database hardening land together. Migrations now take an
exclusive lock per database: two processes opening the shared
`~/.ogcode/config.db` while a migration is pending used to both read the
applied-version list and race their transactions, and now the second
waits (up to two minutes, polling with backoff) for the first to
finish. Crash recovery is marked instead of repeated: a completed
recovery records its finish in `maintenance_mark` (migration 100's
companion), and later starts only re-read sessions still marked running
or written since that mark (with a ten-minute skew for wall clocks that
step backwards), instead of re-reading the last twenty messages of every
interactive session the project has ever had; a repair that fails keeps
its mark and is retried next boot. And migration 100 adds the
`(directory, id)` index the review feed actually reads, rebuilds
`idx_turn_summary_session` as the unique index migration 082 declared
(renumbering any colliding turn summaries rather than deleting them),
while session deletion now removes its dependent board, timer, search
and bookmark rows in the same transaction; `file_change` rows stay, as
permanent mutation history that outlives its author.

## Minor: Tool descriptions tell the truth about the tools

The built-in tool descriptions were audited against behaviour and
rewritten where they had drifted. `bash` now says what it does: a
catastrophic-command denylist (recursive root/home deletion, `mkfs`,
raw-disk writes), tail truncation at 50 KB / 2,000 lines, and
unattributed-mutation tracking: files a shell command changes refuse a
later edit until re-read. `grep` names its RE2 dialect, that result
paths are relative to the search root, that binary files are skipped and
a line over 64 KB refuses the search, and that a malformed `include`
pattern silently matches nothing. `read` warns that `offset: 0` alone
does not bypass the long-file map interception, `file_map` describes
markdown heading maps (ATX and setext, exact by construction) and its
2 MiB refusal, and `edit`'s `description` is now genuinely optional:
skipped, it applies under a generated note instead of costing the whole
payload. The prompt's documents/pictures/recordings guidance is
restructured to match, and the map-before-read flow is stated as ordered
steps. Underneath, `query_sheet` cancellation now interrupts the running
SQLite statement itself (retried until it stops, since an interrupt
landing before a statement starts would otherwise be lost), so a hung
query ends when its context does.

## Minor: A headless run can drop skills entirely; MCP gets guardrails

`OGCODE_SKILLS_ENABLED=off` in `ogcode run` removes skill machinery from
the run outright: no skill tool on the wire, no loader on the loop, no
listing and no matcher candidates in the prompt: what `benchmark/`
uses, so a benchmark scores the agent rather than the skills installed
on the machine. Interactive sessions keep their per-skill switches in
Settings → Skills. Around the matcher, MCP catalogue entries now carry
a capped snippet of each server's own tool descriptions (names kept
paired with their own descriptions) so the router can see what the
tools do when a handshake summary says something narrower. On the MCP
daemon side, external tool descriptions are capped at 4,000 runes
(rune-safe, ellipsis-marked) instead of shipping multi-kilobyte text on
every request, and tool schemas are sanitized before they reach a
model: conditional-requirement keywords (`dependentRequired`,
`dependentSchemas`) are stripped as a pair, and a schema that cannot be
parsed falls back to `{}` with disclosure instead of shipping raw or
failing the whole request.

## Patch: Plumbing

Provider and gateway transports route through the shared proxy helper;
the board roster query is written so SQLite can use its partial
`session_id` index instead of scanning the roster; a failed server
start now releases its project database handle instead of leaving a
worker process holding a write connection and checkpoint loop forever;
and `modernc.org/libc` is a direct dependency for the sheet-query
The extensive test churn behind this release (proxy
resolution and routing, migration locking, recovery marks, tool
contracts, headless skill isolation) runs in CI.

# Release Notes: v0.65.0

## Major: The agent can hear a recording: `analyze_audio`

A new `analyze_audio` tool, the hearing counterpart of `analyze_video`:
give it an `.mp3`, `.wav`, `.m4a`, `.ogg`, `.flac` or `.aac` file (a
meeting, a voice note, an interview, a lecture, music) or a video file
whose audio track should be heard, and it returns a timestamped
transcript, a summary, or an answer to a question about what was said,
sung and heard. Long recordings are prepared locally with ffmpeg/ffprobe:
chunked, normalized and loudness-matched before anything is sent, and a
`segment` window hears one stretch (for example `00:04:10–00:04:40`) of
a long file. Two engines can hear it. The native engine sends one
compact clip to an audio-input model; past a 20-minute line it is never
attempted, because per-request duration limits and audio-token billing
make it a refusal waiting to happen. The transcription engine sends one
clip per chunk to a speech-to-text endpoint (`gpt-transcribe` first,
OpenAI's 25 MB ceiling respected by construction) and merges the
segments locally; auto mode picks native first and falls back to
transcription from the probed duration, never after a failed request.
Results cache for seven days keyed by content hash plus mode, question,
engine and resolved models, so a native hearing never serves a
transcription-configured call. Settings gains an Audio section: engine
mode (`auto`/`native`/`transcribe`) and both model pickers, saved together
through `/audio-prefs` (migration 094), and a force-ON `supports_audio`
flag on custom and catalogue models (migration 095) that resolves beside
`supports_images`.

## Major: Capability probing is gone: no canary requests are ever sent

The background probe that sent tiny test audio and images at the selected
model to learn what it accepts has been removed entirely
(`capability_probe.go`, `probe.go`, and the `OGCODE_CAPABILITY_PROBE`
switch go with it). Model support now resolves from the user force-ON
flag, then the built-in catalogue, then the provider's own listing.
xAI's listing stays authoritative for images, and its Grok rows are
authoritative for audio likewise. The `model_capability` table survives
only for the learned context window; the probe verdict and attempt
columns migrations 095–097 added remain in the schema but are no longer
written or consulted. One probe stays, deliberately: choosing a
speech-to-text model is still validated at audio-tool time, with a
404 failover to the next candidate, because that endpoint is the one
being asked to do the work.

## Minor: `ogcode run` is a real headless contract

A one-shot run now honours the project's permission rules instead of
running ungated: without `--yes`, stored deny rules apply and an ask the
rules do not answer aborts the run closed, while `--yes` keeps the legacy
ungated behaviour explicitly. `--timeout` bounds the wall clock (the run
drains and reports itself aborted), `--ephemeral` deletes the run's
session row when it ends (notes it created still persist), and
`--agent` selects build, note, index, subagent or memory-recall. The
run's provider resolution is the server's shared loader (custom
providers from `ogcode.json`, OGX accounts and persisted catalogues
included), and `ogcode index` resolves through the same loader instead
of its own hand-rolled copy, so headless and interactive runs see the
same models. A trimmed session-memory prompt keeps durable facts pointed
at `MEMORY.md` without the upkeep teach a process that dies with the run
would never use.

## Minor: The browser hub is harder to wedge, and tabs survive a worker restart

The hub now derives each browser's identity from its WebSocket Origin
(never from extension-supplied JSON), and holds a disconnected browser's
tab inventory for a two-minute reconnect grace, so Firefox's ~30-second
MV3 worker restarts no longer empty and refill the tab list under new
ids. A merged hello reports every browser and tab in a stable order, an
op id reused by a project cannot steal an in-flight call, and pending ops
whose answer can no longer arrive expire instead of leaking. Stale hubs
are detected by a loopback health probe (`GET /api/hub/health`) and
bounced, hub logs rotate, and both hub legs cap frames at 8 MiB (the
size a screenshot result needs), with the extension key moving to
subprotocol transport (`ogcode-key-<hex>`, header and legacy query still
accepted). The ogweb extension is 2.2.0, and its JS harnesses now run in
CI (`make test-js`) against a real hub.

## Minor: The transcript scrolls like it means it

The virtualised transcript mounts rows by time-to-viewport rather than
raw pixels (a 2,800 px reach with hysteresis, a small opening reach that
grows per idle period, and scroll-idle deferral so no long task starts
mid-fling), so a fast flick no longer lands on bare background. Every
running tool row shares one ref-counted 1-second ticker instead of a
timer each, mermaid diagrams render in the active theme, and the
markdown, file-diff and older-loading surfaces pick up the matching
polish. The theme mode (system/light/dark) is now a stored machine-wide
preference validated on write, so an unknown value can never leave the
UI without a theme.

## Patch: Indexing and provider plumbing

`ogcode index` and headless runs share the server's provider loader;
provider error shapes and effort handling are tidied; the
ogcode-knowledge skill is refreshed to the current tree; and the
extensive test churn behind this release (audio pipeline, hub identity
and frames, headless permissions, wire protocols) runs in CI alongside
a new extension JS test step.

# Release Notes: v0.64.0

## Major: A Wiki over every note, and a NoteAgent that never blocks the turn

The notes feature flag is gone: the notes routes and a new Wiki are always
served. The Wiki (`/wiki`) lists every stored note beside every bare
`.ogcode/notes/*.md` file (a page written by hand or left by a headless run is
as reachable as a server-created one), newest first, through one merged
listing and a reader that refuses any path outside the notes directory. Saved
pages render the way chat does: their `plotly`, `rough` and `html` fences draw
as a chart, a diagram and a sandboxed iframe, while the rest of the document
keeps its links, anchors, front matter and alerts. And the main agent now
reaches the NoteAgent only through `create_note`, which starts the note
detached and returns at once with its id and path; the loop's finalizer flips
the row to done or error, the Wiki's live event catches it, and a one-shot
`ogcode run` drains pending notes before it exits, so no half-written page is
orphaned.

## Minor: xAI is a first-class slot, priced with its long-context tier

`XAI_API_KEY`/`XAI_BASE_URL` configure a first-party xAI slot in the CLI,
config file and server, with its own settings tab and a Grok catalogue that
works before the first fetch. The listing's long-context tier is followed end
to end: once a request's prompt reaches the threshold, the long input, output
and cached rates apply to the whole request, the tier is stored in the
catalogue (migration 093), and the usage ledger prices each request at its own
prompt size instead of a summed bucket, so a 250K-prompt call and a 2K one
are billed separately. xAI's own listing is authoritative for image support,
so a text-only Grok never reports vision.

## Minor: Downloads through the browser, Firefox uploads through the host

A new `browser_download` op (extension 2.1.0, `downloads` and `downloads.ui`)
starts a download into the browser's Downloads folder and reports where it
landed, its state, size and MIME type. The filename is relative to Downloads
(an absolute path or a `..` segment is refused), and `saveAs:false` means no
picker appears for a download the extension starts. A page-initiated download
keeps the browser's own save behaviour unless `interceptPageDownloads` arms a
narrow interceptor, and a danger interstitial is reported rather than silently
accepted. On Firefox, `upload` now works: the driver fetches the files' bytes
from the native host (`{type:"filedata"}`, up to 10 files, 8 MiB each) and
attaches them in-page through a `DataTransfer`.

## Minor: Search settings apply live, and the engine is harder to wedge

Changing the web-search provider, cache toggle or cache TTLs no longer needs a
restart: the cache is reconfigured in place and the save replies naming the
few fields that still need one. The native engine gains a bounded cookie jar
and host limiter, a same-host OS persona so a Mac does not present a Windows
handshake, a process group so a cancelled Chromium load leaves no orphaned
renderers, and hardening against non-HTTP redirects; Tavily tripped on a
rejected key or rate limit now cools down instead of retrying every call. Deep
search cuts page text by rune count rather than bytes and parses the ranker's
picks strictly, so prose that merely mentions a number cannot choose a source.

## Minor: A solid-black default accent that stays legible

The default accent is now pure black, derived into a legible foreground
(`--accent-fg`), a control edge and a switch-knob ring, so the black fill, its
white label, spinners, carets and focus borders all clear the contrast floor
in both themes. Light mode gets its own file-chip palette and badge/status
inks, and the shell is a little calmer: flat sidebar corners, a session-search
button beside collapse, a settings nav that matches the sidebar, and a step
count on a compact turn.

# Release Notes: v0.63.0

## Major: A stable public URL for every project, through your own Cloudflare tunnel

`ogcode tunnel` gives each local project one permanent
`https://<project>.<domain>/` address that survives a restart or a port
change. Rather than a fresh quick tunnel per boot, it runs one named Cloudflare
tunnel per machine and domain: `install` fetches a SHA-256-verified
`cloudflared` into `~/.ogcode/tunnel` (a system copy on `PATH` always wins),
`login` signs in through the browser, `init --domain` creates the tunnel and
routes DNS once, and `start`/`stop`/`status`/`url`/`list`/`sync`/`logs` manage
the daemon. One generated config holds an ingress rule per allocated hostname,
pointing at the port each project's server recorded. `access` prints the
Cloudflare Access steps that put a login in front of those hostnames: do that
before sharing one, since ogcode has shell and file tools. The domain and
tunnel id are also read from `ogcode.json` (`tunnelDomain`/`tunnelId`) and the
environment, and `serve --preview-domain` sets the preview suffix explicitly
ahead of both.

## Minor: One hub holds Chrome and Firefox at once

The hub now keeps one extension socket per browser and maps each browser's raw
tab ids onto one hub-wide namespace, so Chrome and Firefox can be paired at
the same time and an op names both the browser and the tab; an id that belongs
to no connected browser says so instead of acting on the wrong page. Firefox
128+ runs the same extension as MV3 with `firefox-driver.js` replacing the CDP
seams (`scripting.executeScript`, DOM input events, `webRequest`), `make
extension-firefox` generates the manifest from the single source, and the
native host allowlists the AMO id `ogweb@ogcode.in`. The reconnect alarm stays
armed because Firefox suspends its event page even with the socket open.
`FIREFOX.md` and `amo-listing/` carry the AMO submission kit.

## Minor: The database write path stops racing itself

Open keeps two handles over one file: a single writer connection that every
write and transaction routes through, and a reader pool for everything else,
with per-connection pragmas (WAL, `busy_timeout`, `foreign_keys`) and a
jittered `SQLITE_BUSY` retry. Goose 091 adds the covering indexes the audit
measured (ActiveDays 498 ms → 39 ms; the all-time usage summary 688 ms →
360 ms and its project-scoped filter 33 ms → 2.2 ms), drops dead tables and
runs the first `ANALYZE` either database has ever had; 092, a Go
non-transactional migration, rebuilds `session` without its dead `project_id`
column and drops `doc_page_index.keywords` and the config-only youcom key.
Session, note and preference writes became atomic and column-scoped, so a
stale whole-row update can no longer clobber a concurrent compaction or model
change, a note finalize allocates its version and snapshot in one transaction,
and timer delivery, board stale-marking and the memory-index board walk each
stopped racing or scanning. `Session.ProjectID` is gone.

## Minor: Built-in skills are files now

The four built-ins (`ogcode-knowledge`, `update-ogcode`, `browser-takeover`
and the new `mobile-emulator-control`) ship as `embedded/<name>/SKILL.md`
instead of Go string literals, so they are mapped and read like any disk skill
and a backtick in their prose needs no splicing.

## Minor: An accent that themes the whole interface

A single user-chosen accent now drives status colours, links, glows, tints and
the dialog halo through `color-mix` on `--accent`, in both themes, instead of a
hard-coded orange. The applied palette is mirrored to `localStorage` so the
pre-paint script paints it before the bundle loads, and the server
canonicalises and validates the hex, so a stored accent always round-trips
through the colour input.

## Minor: The Artifacts page: files and live previews, side by side

The former Live previews page is now Artifacts with two tabs. **Files** lists
everything the agent left in the workspace `public/` folder
(`GET /api/public/files`), opening renderable assets in a tab and saving the
rest, or anything, with `?download=1`. **Live previews** keeps the service
grid. Each tab has its own search, `?tab=` and `?port=` deep links work, and a
poll reconciles rows in place instead of remounting them under the cursor.

## Minor: Shell-style history in the composer

↑ walks back through the prompts this session already sent and ↓ walks forward,
like a terminal, derived from the transcript, so it is per-session, survives
reloads and forgets a deleted message. Browsing is gated to the caret's edge,
and ↓ past the newest restores the draft. The model picker gets fixed
placement that flips at the viewport edge and a bottom sheet on phones,
compact turns refine their plan spine and changed-file chips, and touch
layouts get 44px targets, safe-area insets, a keyboard-closeable drawer scrim
and no iOS input zoom.

## Minor: What landed after the turn, and what the browser learned

The last assistant message of a turn now records which background continuity
writes landed (the turn summary and the dated memory file), so the footer
shows a slot only for a write still running or never armed. When the browser
bridge is live the turn prompt points at `browser.md`: every project and
global `~/.ogcode/browser.md` is discovered up-tree, closest last, and only a
one-line pointer is injected. Transcript text and reasoning are flushed at most
every 600 ms and skipped when unchanged.

## Patch: Docs, blog and the rest

The docs, blog and listing pages pick up the same touch and overflow pass:
44px targets, safe-area padding, a scrollable download-tab strip and long-word
wrapping. The indexer, its tool and its tests follow the dropped document
keyword column, and `ogcode run`/`index` take the server's project lock so a
one-shot command never writes under a live server.

# Release Notes: v0.62.0

## Major: One hub pairs the browser once, for every project

Until now every `ogcode serve` carried its own browser bridge and its own
pair token, so the companion extension could hold one project at a time and a
second project meant re-pairing. The new `ogcode hub` is one machine-local
daemon on one loopback port (7800 by default, walking a few ports up when it
is taken) with one permanent machine key, and it multiplexes every registered
project's bridge behind it. Project servers are untouched: the hub speaks
their existing v1 bridge protocol as a client, tags every frame crossing the
extension socket with the project it belongs to, and sweeps the project
registry to pair and dial each server as it appears. `ogcode serve` ensures a
hub is running (best effort; the project still works without it), and
`ogcode hub` exposes `run`, `status`, `stop`, `key`, `rotate-key`, `logs`,
`install` and `uninstall`.

Companion extension **2.0.0** is hub-only: it pairs once, auto-paired through
the native host, and holds a single socket to a single origin with a single
credential. Its side panel is regrouped per project: each card has its own
tab allowlist, a `driving` marker on the active tab, a **Revoke all**, and a
shared op log naming the asking project with ok/fail. An opened tab is still
never auto-granted.

## Minor: Compact turns

A new transcript mode folds each user turn into one row: a plan spine
reconstructed from the turn's `update_intent` parts (a step dropped by a later
revision stays in place, struck through, instead of vanishing from the
record), the changed files as chips above the footer, the final answer, and
the turn's tool calls collapsed into a single activity line. It is a
machine-wide setting (`ui_prefs.compact_turns`, migration 088, switched on for
existing installs by 089) with a toggle in Settings → General and a switch in
the session header. `POST /api/appearance` became a partial patch, so saving
the theme no longer resets the compact-turn switch and the reverse.

## Minor: The turn footer says what the turn used

Each assistant message now carries the skills the skill tool actually loaded
during that turn and the MCP servers whose tools it called, cumulative for
the turn and stamped on every message it writes, so the final answer reports
work done several steps earlier without the transcript re-deriving it from the
parts. A skill refusal (denied, or missing env) no longer counts as a load:
the tool returns `loaded:true` only when a body reached the agent.

## Minor: Input that looks like a hand, capture that is opt-in

The extension's pointer ops approach the target along a jittered path, dwell
before pressing, hold the button and land a couple of pixels off the centre
inside a measured element; typing dispatches one keydown/keyup pair per
character at an uneven cadence with Shift held around shifted characters, and
scrolling arrives as several wheel ticks: the shape behavioural bot scoring
looks for, at the transport level the page never sees.

Watch capture flipped to opt-in. A debugger that stays attached between
automation ops is the clearest automation signal a page can observe, so
`captureSettings` now defaults to all-false, the debugger attaches only for
the duration of an op (the Chrome banner flashes instead of staying up), and
the side panel's capture card explains the trade. Turning it on arms the
persistent session exactly as before.

## Minor: A year of activity at a glance

The home activity heatmap reads one figure per day. `/api/activity` now
assembles that series from `usage.DailyEffective`, which sums effective
tokens per local calendar day without pricing every model or counting the
sessions behind each one, and memoizes the assembled series for 30 seconds so
the home page and every new session mount share one query instead of
queueing behind several.

## Patch: The built-in knowledge base catches up

The `ogcode-knowledge` skill now documents AGENTS.md beside AGENT.md,
`ogcode.json` discovery walking up to the repo root with its per-block merge
rules, OAuth on headerless URL MCP servers with tokens in
`~/.ogcode/mcp-tokens/`, the `disabled` flag and the live Settings toggle, and
the matcher that decides which MCP tools reach the build agent.

# Release Notes: v0.61.0

## Minor: The last turn's summary briefs the next one

A finished turn now leaves a short continuity summary that is briefed into
the next turn, replacing the transcript carry-over that replayed raw messages
and grew with every exchange. The summary has its own switch
(`OGCODE_TURN_SUMMARY`, on by default, `0`/`false`/`off` to turn it away), so a
project can drop the markdown memory corpus and still keep turn-to-turn
continuity. Loop-control notices carry stable keys, so the same reminder is
not served twice in one turn, and a guidance notice is checked against what
the turn actually did before it is accepted. Recall's barrier now takes the
turn's context: a cancelled turn stops waiting on it instead of blocking the
exit.

## Minor: ogcode speaks a finished turn

Turn completion can be spoken aloud. The voice settings page chooses between
the browser's own `speechSynthesis` (no network, nothing leaves the machine)
and any OpenAI-compatible `/audio/speech` endpoint (a local Ollama, OpenAI,
ElevenLabs) named by base URL, model and voice, with the key stored beside
the other UI preferences (migration 084). The server proxies the latter as
`POST /api/voice/speech`, so the key never reaches the page. A turn that ends
can chime and raise a desktop notification as well, and each of the three is
switched independently.

## Minor: A board post persists and reaches each agent once

Board posts used to live only in memory, so a restart lost them and a running
agent could miss one between steps. The post log is now a table (migration
085), grouped by a free-form topic, and each handle carries a delivery cursor
(`board_agent.last_seq`) that advances only when the request carrying a post
is actually dispatched; a post is delivered at least once and never lost,
and the cursor survives restarts. The Agents page shows the log and the user
can post into it; a model still sees a post only as an ephemeral tail notice,
never as replayed history. The resume path also refuses to restart a
teammate or task session directly, pointing at the tool that owns it instead.

## Minor: Every call to action on the live tab, measured once

The `cta_enumerate` tool returns every CTA visible in the tab the user is on
(button, link, input, select, textarea, tab, checkbox, radio and
contenteditable) from one measure-only snapshot at the page's current scroll:
each with the `ref` the ordinary browser tools act on, its role, text,
viewport-relative box and centre, and its enabled/checked state. It never
clicks or types; the agent decides what to do with what it sees. There is no
cached coordinate and no fixture, so the answer is the live page or an honest
refusal.

## Minor: OpenCode's Go and Zen lanes are providers

Both lanes of the OpenCode gateway speak the OpenAI Chat Completions API, so
each is an ordinary OpenAI-compatible provider pointed at its own endpoint with
the key the connect flow stored; no protocol of its own. Two things differ:
the gateway's `/v1/models` *is* the catalogue, so an empty list means the lane
serves nothing and there is no static fallback; and the gateway meters at its
own rates published on that listing, so its price is the bill and the vendor
catalogue is only a yardstick. Every request carries `prompt_cache_key` as the
session identity for routing and prompt caching. Concurrency is now bounded
per provider (migration 086, `max_concurrent`, `0` inherits the machine-wide
setting), and OpenAI reasoning effort and refusal handling surface in the
model picker and settings page.

## Minor: The matcher cannot suggest a tool the turn would refuse

`skill_mcp_tool_matcher` compares a plain description of the work against the
catalogue of skills, MCP servers and lazily loaded tools, and now keys its
answer on the turn's effective allowlist: the tool context carries
`AgentTools`, so a suggestion the turn would refuse is never made. It is
registered in the coding agent and the read-only agent both, and
`skills-lock.json` moves to v2.

## Minor: Browser tabs are an inventory, and Chromium dies with the bridge

The browser snapshot groups tabs by window and can manage them, so an agent
sees which window a tab sits in before it acts. The bridge now runs in its own
process group, so a crash takes the Chromium it launched with it instead of
leaving a headless browser behind. The browser skill doc is rewritten around
the current tool set.

## Patch: A stream fails fast, a range takes a bare pair, a heartbeat names the tail

A worker's half-open stream (read-idle HTTP/2 PINGs, a heartbeat the master
has already written off) now ends the session instead of waiting on it, and
the reconnect backoff resets after a healthy session with equal jitter so
workers do not all return at once. `read` accepts a bare number pair as one
range (`[455, 530]` used to fail with an error naming neither the entry nor
the fix), and the array is decoded whole so a per-entry error points at the
entry it came from. The SSE heartbeat carries the bus's latest sequence when a
stream is drained, so a client that missed the last published event can see
it is behind and resync (a loss at the very tail leaves no later gap to spot
otherwise), and reconnect refetches are jittered so tabs do not stampede.

# Release Notes: v0.60.0

## Minor: A finished turn is summarized for the next one

A turn used to end and leave nothing behind but its messages, so the next
turn re-read the thread cold, or missed what the last one actually decided.
Each completed turn now gets a digest, synthesized in the background after
the turn ends and stored in a new `turn_summary` table (migration 082), and
the next turn waits briefly for the in-flight summary before injecting the
recent window as context, so the agent remembers what it just did. The
window defaults to two summaries and is tuned with
`OGCODE_TURN_SUMMARY_WINDOW`. Utility sessions (recalls, subagents, notes,
indexing, search) neither store nor inject summaries; they are not units of
work worth a synthesis call. A summary that fails to generate degrades to a
head-and-tail truncation of the digest, and never fails the turn.

## Patch: Images and video respect orientation, size caps and manifests

A phone photo shot in portrait arrived sideways: `image.Decode` ignores the
EXIF orientation tag, while the web frontend applies it, so the backend now
rotates the pixels upright before handing them to the model, except when
the image is already upright and within the pixel cap, in which case the
bytes pass through untouched. Animated images carry a note that only the
first frame is analyzed. Video extraction reloads a previous run from its
manifest when the file and the sampling knobs are unchanged, and a stale or
hand-planted manifest whose sampling differs forces a fresh decode instead
of silently reusing the wrong frames. Failures that used to vanish now
surface as real errors: a PDF page whose render fails says the text may be
incomplete instead of pretending the page was empty.

## Patch: Rendering paths cache, harden and clean up their output

The LaTeX routes gained an LRU cache with ETag, request size limits and
`no-shell-escape`, and PDF page renders are cached the same way, so a
re-opened page no longer recompiles from scratch. Public assets serve with
`nosniff` and a sandboxed content policy. The `edit` tool's positioned
insert at end-of-file no longer glues onto an unterminated last line. On
the web side, Plotly loads lazily so the chat bundle stays lean until a
chart actually appears, mermaid follows the page theme and names invalid
diagrams instead of leaving them blank, the rough renderer clamps sizes and
skips degenerate shapes, and dialogs take explicit widths with proper
aria-selected strings.

# Release Notes: v0.59.5

## Minor: A custom model can name its own reasoning ladder

Custom (OpenAI-compatible) models described their reasoning with the facts their
host or the catalogue knew; when the host knew nothing, the effort switch was
simply absent, and a model whose ladder was nobody's record could not be made
honest. `model_preference` now carries `efforts`, `default_effort` and
`effort_field` (migration 081), and the settings page exposes them on every
model row: a comma-separated ladder, the default level, and the request field
that carries it (`reasoning_effort` by default). When those columns hold a ladder,
it overrides the host's and the catalogue's (the user's word about their own
model wins over anyone else's guess at it), and when they are empty, nothing
changes: the old fallbacks apply exactly as before. The OpenAI effort resolver
was also taught to tell its hosts apart (OpenAI, Azure OpenAI, DeepSeek, Groq and
friends), so a custom endpoint that speaks one of those protocols inherits the
ladder that protocol actually uses.

## Minor: An edit can point at a line

The `edit` tool takes a positioned hunk form (`at`, `find`, `replace`) that
names the line an edit lands on, and anchors to that line when it looks for the
match. A hunk that carries `at` is resolved against that line first, so an
unambiguous neighbourhood resolves even when the same text appears elsewhere;
a huge single quoted block is no longer what's needed to make a change, and a
wrong guess costs one hunk, not the whole call. The anchored form
(`old_string`/`new_string`) still works everywhere it did, and a call that
mixes the two is refused rather than guessed at. Edits apply bottom-up, so the
later hunks in a batch cannot be shifted by the earlier ones, and an `at`
without a `find` is an insert before that line. The web transcript renders the
same two shapes (a positioned hunk's `find` is its before text), so an edit
diff no longer shows an empty body under a change that plainly landed.

## Patch: `grep` refuses an over-wide search instead of truncating it

`grep` used to cap its output at 100 matches and hand back a truncated
success, which presented a partial search as a complete one. It now rejects
the call with an error past 100 matches that names the limit and how to
narrow the search (a tighter pattern, a `path`/`include` scope, or
`codebase_map` to find the relevant files first). Binary files are skipped
silently, and a file whose scan stops partway through (any line longer than
the 64KB buffer) refuses the whole search instead of returning the matches
found before the break, so an answer never hides the fact that the rest was
never looked at.

## Patch: A stringified array is not a type error

Some providers send an array argument as a JSON string (`"files":
"[{...}]"`), and the tool call used to fail on the type mismatch before
anything else ran. Array arguments now get one second chance: when the plain
decode rejects the value, the string is unwrapped and the array decoded from
inside it. The prompt says outright that arrays ride as native arrays, and the
edit batch is recovered the same way, so a provider that stringifies its payload
still gets its work done instead of an apology.

## Patch: A missing description no longer costs the whole payload

Every mutation asks for a description: it is the only record of why a change
happened, and the reason a stale refusal shows its author. The write body or
the edit hunks were one refusal away from having to be resent just to add one
sentence, so a call that sends none now goes through with a generated note
that says what landed and plainly says the intent is missing. A description
that overshoots is clamped to four lines and 400 bytes instead of rejected;
cutting the note costs the caller nothing, unlike a refusal. The prompt still
asks for it.

# Release Notes: v0.59.4

## Major: A screen recording is read as a timestamped timeline

Last release gave a still picture an eye. A recording was still a dead end: an
`.mp4` of the failing flow, a demo, a tutorial or a slide deck is a binary file,
so `read` refused it and no other tool in the set could look inside. The new
`analyze_video` tool closes that gap with the same shape (one fixed vision call
of its own, text back) stretched over time. It samples the recording with
ffmpeg at `fps` (one frame per second by default, `max_frames` 40), then keeps
only the frames whose screen actually changed: a frame whose changed area falls
under one percent of the previous kept frame is dropped, a difference-hash guard
catches the fades and cursor ghosts that a ratio alone would let through, and a
blur floor discards the transitions. What survives goes to the image-analysis
model in chunks of ten frames, each described as a timeline of its own, and one
merge call reduces the chunk answers into a single account that carries
`mm:ss` timestamps: "at 00:12 the dialog appears, at 00:19 it is dismissed"
rather than a paragraph of impressions.

The three modes frame the call the way the image tool's do: `describe` gives a
thorough factual account of what the screen did, `transcribe` returns the text a
human could read off it in order, and `answer` (the default) answers a pointed
`question` out of what the frames contain: a debugging inquiry answered as
evidence, reading and next step. `segment` (`"04:10-04:40"`) restricts the whole
job to one window and takes a denser pass inside it, so a five-second glitch at
the end of a long recording is not one frame among hundreds. `effort` and
`fresh` behave as they do for `analyze_image`.

The bounds are the ones video work needs: a ten-minute ceiling on one call, a
2 GiB file cap, `ffmpeg` and `ffprobe` required with a failure that names them,
and frames scaled down to 480 pixels wide before any vision is spent on them.
Results are cached by path, size and mtime for seven days under a video kind of
their own, so re-asking about an unchanged file costs nothing, and the footer
says how many frames were sampled and whether the answer was cached. The tool is
offered exactly where `analyze_image` is (registered for the CLI and the
server, lazy under the build role, absent from note and sub-agent prompts), and
the binary refusal in `read` now points at both.

## Minor: The agent asks inside the transcript

A question batch now belongs to the tool call that asked it. The call carries a
`callId`, `ask_user` returns its questions, the answers and which of them were
visible as metadata, and the web renders the batch inline, as the body of that
agent tool row, so the question sits where it was asked instead of in a panel
above the chat, and the transcript keeps its order when a session asks three
times. Conditional screens work the same way: a later screen appears only for
the answer that selects it, evaluated live as each answer lands, and the batch
is answered where it stands. The dialog survives for one case (a teammate's
batch mirrored into a session that has no row of its own) and renders the same
component in its dialog variant. While a batch is pending, the composer's
jump-to-latest affordance becomes jump-to-question, so scrolling up to reread
something does not lose the thing you have to answer.

## Minor: The board blinks whoever is blocked on you

A roster row now carries the delegation hints it was always handed (complexity
and workload) and a `waiting` flag set when a permission request or a question
is pending for that session. A waiting node pulses at 280 ms, so an agent stuck
on you is visible from across the board without opening a session; a node that
is merely running keeps the steady treatment it had. The agents page also
refreshes on `permission.*` and `question.*` events, not only on session
traffic, so the blink appears when the request does rather than at the next poll.
The board's tooltip now follows the pointer on the next animation frame and
stays inside the canvas instead of on every repaint.

## Minor: Each project remembers which panels you folded

Folding the sidebar and the settings nav was remembered per browser tab and
forgotten across reloads. Both are now a project setting: a singleton
`project_ui_prefs` row (migration 080) holds `sidebar_collapsed` and
`settings_nav_collapsed`, served by `GET` and `POST /api/ui/nav`. A field left
out of the payload keeps its stored value, so each panel writes only itself and
two tabs cannot clobber one another's unrelated state. The web keeps one shared
signal, loads it once per project, and sets it optimistically behind a version
counter, so a slow reply cannot undo a faster click.

## Minor: A long turn is asked to check itself

A turn that runs past a hundred steps now gets a short advisory line (headed
`Step check:`) riding its first successful tool result, and again every
`OGCODE_STEP_REMINDER_INTERVAL` steps after that (100 by default, clamped
between 10 and 10000). It asks the agent to judge whether it is still making
progress or has drifted into repeating work, and the prompt says plainly that
it is a prompt to reconsider, not a directive to stop. A reminder raised late in
one step rides the next one instead of being lost.

## Patch: A vision call keeps room for its answer, and sub-agent rows say what they are

A `describe` or `transcribe` request that named no effort level left the
reasoning switch to the provider default, and every vision mode's budget was
sized as if no thinking would be spent at all, so a thinking model could
reason through the whole allowance and return nothing. Every vision budget now
carries 4096 tokens of headroom, an unnamed level is sent as an explicit
`none`, and the provider lets that none ride without a Thinking block when the
model's ladder allows it. The catalogue follows: `ogx-free` gains the full
low-to-max ladder with `max` as its default, and MiniMax-M3.1-Flash drops its
named levels back to a bare thinking switch. Sub-agent rows no longer read
"task": the label comes from the first line of the prompt, capped at eighty
characters.

# Release Notes: v0.59.3

## Major: An image is read by a model that can see, even when the chat model cannot

Most coding models still cannot take a picture, so a screenshot, a scanned page
or a chart on disk used to be a dead end for them: `read` refused a binary file
and `view_image` was offered only to models the registry says support images.
The new `analyze_image` tool closes that gap. It runs one fixed vision call of
its own and returns text, so the asking model never has to see the pixels: the
same shape as the deep-search pipeline, applied to an image. Three modes frame
the call: `transcribe` returns every visible character in reading order without
interpretation, `describe` gives a thorough factual account of the frame
(diagram components and connections, chart axes and trends, interface elements
and dialog state) and quotes on-image text verbatim, and `answer` (the default)
answers a pointed `question` out of what the pixels contain. A `question` that
is really a debugging inquiry (a crash dialog, a stack trace, a red build, a
not-found page) is answered as evidence, reading and next step, with
observation and inference kept visibly apart. The tool is offered to every agent
that already carries the document tools, rides the first request, and the
binary refusal in `read` and the blind-model refusal in `view_image` now both
point at it.

The file side is bounded the way image work has to be: a 20 MB read cap, a
120-second bound on one call, and a passthrough rule that sends a JPEG or PNG
under 4 MB to the provider byte for byte, because re-encoding softens exactly
the text edges OCR depends on. Other formats (GIF, BMP, WebP, and oversize
PNG/JPEG) are decoded and re-encoded. Every result is cached under a SHA-256
of the image bytes plus the mode, question, resolved model and provider, and
the effort, with a seven-day TTL, so a long session never re-sends the same
picture twice; a cached answer says so in its footer. A live answer ends with
`_Analyzed via <model> (<provider>) in Xs._` so the caller knows which eyes read
it. `effort` (`low`, `medium` or `high`) is resolved against the vision model
rather than the router's complexity class, and a level that model does not take
is dropped instead of failing the call. The vision model is mandatory: when no
vision-capable model is available the tool fails loudly and names the setting
to fix, rather than silently answering from the filename.

## Minor: The image analysis model is a machine setting, not a per-chat one

Settings → General → Background tasks gains an **Image analysis model** row,
beside the background model it now shares a picker with. Left unset, image
analysis inherits the session's own model when that model can see images; set,
it applies to every session on the machine. Only vision-capable models are
listed, and the write path refuses a model the registry marks as sightless or
one this machine cannot reach, so the setting cannot be pointed at something
that will fail on first use. Storage is `ui_prefs.image_model` and
`image_provider` (migration 078) behind `GET` and `POST /models/image`; an empty
model clears the override and restores inheritance.

## Minor: Provider concurrency has a ceiling you can set

The process-wide in-flight limit for provider requests was a constant of eight,
chosen to sit just above the indexer's own five. It is now a setting (Settings
→ **Provider requests**), and it takes effect immediately: the budget reshapes
its index lanes and wakes the waiters already queued instead of leaving them for
the next run, and it never preempts a streaming request that is already open.
Two is the floor, because one would leave the index unable to start beside even
a single interactive request, and zero means "use the default": eight. The
`OGCODE_PROVIDER_MAX_CONCURRENT` environment variable still outranks the stored
value; when it is set the screen shows the value read-only and says why. The
ceiling is applied at server boot, at the start of a prompt run and at the start
of an index run, so a CLI invocation and a served session agree. Storage is
`ui_prefs.provider_max_concurrent` (migration 079) behind `GET` and
`POST /providers/concurrency`.

## Minor: The model catalog catches up

Claude **Fable 5.2** becomes the default: $8/$40 per million tokens with cache
write at $10 and cache read at $0.20, on a full 1M window. **Haiku 5.5**
replaces Haiku 4.5 at $0.10/$0.50 with the same 1M window, adaptive thinking
and a selectable effort, and **Mythos 5.2** follows at $8/$40. Fable 5.1,
Mythos 5.1 and Haiku 4.5 move to legacy rather than disappearing, so existing
sessions keep resolving. OpenAI gains **GPT-6.1 Sol** at $2/$10 and **GPT-6.1
Terra** at $1/$5, both on the Responses API only with the 922K input cap.
Google gains **Gemini 4 Hydrogen** at $1.50/$7.50 and **Gemini 4 Carbon** at
$2/$10 on a 1M window, Carbon carrying an introductory price through
2026-11-30 and rising to $4/$20 on 2026-12-01. Kimi gains **K3.1 Pro** at
$2/$10 and **K3.1 Pro Highspeed** at $4/$20.

## Minor: The search ranker gets room to think

The deep-search ranker was capped at 1,024 output tokens, which a reasoning
model can spend before it emits a single ranking; the call then came back
empty and the pipeline fell back to unranked results. The budget is now 4,096,
which is a bound rather than an allocation: nothing is charged for room left
unused.

## Minor: A subagent's work shows in a dock above the composer

The subagent indicator leaves the header for a floating dock at the bottom
right, just above the prompt box, where the work it reports happens. Each pill
carries the subagent's title and a spinner while it runs, reveals its workload
and elapsed time on hover, and the region is announced through `aria-live` so a
screen reader hears a child start and finish. Five pills show at once and the
rest fold into `+N more`, so a wide fan-out no longer pushes the header around.

## Patch: "Project Index" is now "Source"

The screen, the settings group, the tool's own titles (`Source`, `Source /
<subdir>`) and the empty-index message all speak of the **source**, matching what
the index actually is. The empty message also says what to do about it: run
**Index workspace** first to build the source map.

## Patch: Prices in a message are no longer typeset as math

The inline-math rule treated a pair of dollar signs anywhere in a paragraph as a
KaTeX span, so a model quoting `$3/1M … $0.05/1M` got its prices italicised and
its spacing mangled. The pattern now requires a real delimiter (the opening `$`
hugging its first character, the closing `$` hugging its last, a backslash
escaping a literal `\$`, and no digit directly after the closing `$`), so
currency reads as currency and formulas still render.

# Release Notes: v0.59.2

## Minor: Logs and shipped events stop carrying what you typed

The log file and the PostHog stream are diagnostic surfaces, and they were
recording content. The ⌘K session search wrote its whole query into a log line.
The access log wrote the full request URI, so every `?q=…`, `?prompt=…` and
`?directory=…` value landed on disk. Shipped records carried absolute source
paths in `code.filepath`. A redaction layer now runs on every record on its way
to the file and to the wire: attributes named like secrets (`token`, `secret`,
`password`, `api_key`, `authorization`, `cookie`, `credential`, and their
prefixed or camel-case spellings) are blanked outright; free text is scrubbed of
credential shapes: `scheme://user:pass@host`, `Bearer`/`Basic` values,
`key=value` pairs, JSON fields, `Cookie`/`Set-Cookie` lines, and provider key
formats such as `sk-…`, `ghp_…`, `AKIA…` and JWTs; and grouped attributes are
walked member by member instead of being stringified past the filter.
Content-bearing query parameters (`q`, `prompt`, `text`, `path`, `directory`,
`url` and their spelling variants) are redacted too, because they are user
content even when they are not credentials. The access log keeps the path and
the *names* of the query parameters, the session-search route logs the query's
length instead of its text, and shipped records name only the source file, not
the directory it lives in. The doc site's privacy and deployment pages state the
rule.

## Minor: Every process writes a log, and every dropped record is counted

Four things were true of logging before this release: some processes kept no log
file at all, the terminal was quieter than the work asked for, several failures
were recorded at a level nobody ever saw, and anything that went wrong inside
the logging path itself went nowhere. Each command now has its own rotated file
under `~/.ogcode/logs/<project>/` (`ogcode.log` for `ogcode` and `serve`,
`run.log`, `index.log`, and a root-level `worker.log` for a worker that hosts
many workspaces) while the browser-launched native host writes
`nativehost.log` and the control plane writes
`~/.ogcode/logs/controlplane.log` beside its stderr. The terminal default moves
from errors-only to **warnings** (`OGCODE_LOG_CONSOLE` overrides it, `off`
silences it), so a warning the user must act on is actually visible, and the
native host pins its console side to warnings because its stdout is Chrome's
message pipe. A logger is now closed on every exit path, so records queued
behind a rotation are flushed instead of lost. Rotation itself syncs to disk
every five seconds and at close, retries a failed rename for a minute before
falling back to truncating the live file behind a "tail dropped" warning, and
reports its own maintenance failures to the terminal and to shipping rather than
writing them back into the file that is failing. Coverage reaches what used to
be silent: goose's per-migration lines (which need `WithVerbose`, not just a
logger), MCP connect/disconnect and OAuth-token persistence, keepawake
refusals, worker and native-host failures, yamux keepalive and reset
diagnostics, a server-sent-event drop warning on the bus (at most one a second),
and the cause behind every 5xx response that used to return a bare
`http.Error`. PostHog shipping now counts what it loses (queued, encode,
request, transport, status and unflushed) and logs one summary at shutdown,
at Warn when anything was dropped and Info when nothing was, so "are my logs
arriving" is answerable from the log itself. `OGCODE_LOG_LEVEL=off` now stops
shipping as well as the file, and `DO_NOT_TRACK` still stops shipping on its
own. Finally, a project's log folder is deleted once nothing in it has been
written for 90 days (`OGCODE_LOG_PROJECT_MAX_AGE_DAYS`; `0` keeps them
forever); a folder still being written to never is.

## Patch: The transcript opens with every tool row collapsed

A tool row used to unfold itself while running and fold again when it finished,
so the transcript reflowed under the reader on every tool call. Every row now
starts closed and opens only when clicked. Nothing else about the row changes:
the title, summary, status glyph and elapsed clock still say what the tool is
doing, so a running command reads as working while the agent's own text stays
in view.

# Release Notes: v0.59.1

## Minor: An update check that fails says so instead of claiming you are current

`GET /api/version` used to answer 500 when GitHub could not be reached, so the
installed version (which is local and always knowable) disappeared with the
release it could not fetch, and the About screen fell back to a card that still
read **Up to date**. The endpoint now always answers 200 with the local version
and carries an `updateError` naming the failure; the release fields still hold
the last release fetched successfully, so the card keeps its last known version
while saying the check failed. The forced check behind the About screen's button
(`POST /api/version/check`) answers **503** with the same body, because a caller
that asked to reach GitHub did not get there. A failed fetch is remembered for a
minute, so an offline or rate-limited client walks into the 10-second timeout
once a minute rather than once per page load, and a forced check still falls
back to the last known release rather than blanking the card. `publishedAt` is
now optional, so a release whose date is unknown omits the field instead of
dating itself `0001-01-01T00:00:00Z`, and the release-notes excerpt is cut at
500 runes on a character boundary rather than mid-way through an em dash or
emoji. The About screen renders its "Update check failed. Are you online?"
banner from `updateError` and never shows the up-to-date chip on a failed check;
`ogcode check-updates` prints a published date only when there is one. Tests
point the version manager at a fake GitHub (`version.WithAPIBase`,
`version.WithHTTPClient`), so the whole contract is pinned without a network.

## Minor: Text, controls and meters reach WCAG AA contrast in both themes

A colour-only pass fixed the places where the interface's own colours were the
reason something could not be read. The dark focus ring was a 35% accent tint
measuring 1.69:1 against the surfaces drawn under it, so it is now the opaque
accent ink per mode and clears the 3:1 non-text floor by construction; the light
ring takes its own ink for the same reason. Two new tokens carry the boundary
floors: `--border-control` (dark `#70707a`, light `#82828c`) outlines the
controls whose only affordance is their 1px line (code-block copy, LaTeX
toggles, diagram zoom) at 3.5:1 or better on every surface they sit on, while
the hairline `--border-default`/`-subtle` stay for dividers and chrome;
`--meter-track` gives the unfilled rail behind the context meter and its usage
bar the same 3:1 treatment. The dark danger red moves from 4.06:1 on a hovered
row to 5.30:1, and light mode darkens success, warning, danger, the pending and
progress status colours and links until each holds 4.5:1 on the lightest surface
a hovered row can be. The context meter and the default rough-diagram palette
read those tokens instead of hardcoded literals, `theme.tsx` no longer writes
`--accent-ring` inline, and the stop button takes `var(--danger)`. The
marketing, blog, docs and browser-extension stylesheets follow the same palette,
and the OGX page's three highlighted elements get distinct colours. Nothing
moves: no layout, structure or behaviour changes.

## Patch: A new post on why long sessions beat fresh ones

`blog/src/content/posts/long-session-beats-fresh.md` is published with its
search-accuracy chart, covering what a long session actually buys and where a
fresh one wins.

# Release Notes: v0.59.0

## Major: One background model for everything that is not the conversation

Titles, turn-memory summaries, compaction, command risk assessment, intent tool
matching, auto-indexing, deep search, memory recall and the `task` sub-agents all
run on a model you never picked. They now share one machine-wide choice under
**Settings → General → Background tasks**, stored on the server and reachable at
`GET`/`POST /api/models/background`. The default, **Inherit from active session**,
changes nothing: each call keeps using the model of the session doing the work.
Pin a model and it serves every background call; a model named explicitly by a
caller still wins, a pinned model that is later removed falls back to inheriting
rather than failing, and a model that is not being served is refused when you
save it instead of at the first summary. Because a verdict belongs to the model
that gave it, the command-risk cache is keyed by model and command, and compaction
now sizes its request to the smaller of the session window and the background
model's window instead of overrunning a smaller summarizer. A new guide,
**Background model**, covers what counts as background work and where the line
sits.

## Major: Word documents and PDFs are read page by page

A `.docx` is now parsed from its own XML parts rather than flattened: paragraph
styles resolve through the `basedOn` chain, text boxes and footnotes stay in
document order, and a page boundary comes from an explicit break, a style's
`pageBreakBefore` or a `sectPr` page start, so pagination matches what Word shows.
Tracked changes no longer leak a reverted style or break into the live document,
and a break inside a table cell no longer swallows the row. Encoding is handled
by charset labels and UTF-16 BOMs, every part is bounded against zip bombs, and
unspaced scripts such as Chinese or Japanese paginate by volume instead of piling
into one enormous page. A corrupt or empty `document.xml` is an error, not an
empty document.

Reading follows the same page model. `doc_index` replaces the listing-only
`docx_index` and `pdf_index` and returns the page catalogue a step can choose
from; `read_docx_page` and `read_pdf_page` accept an `end_page` range and mark each
page with `--- page N ---`, so a long contract costs only the pages actually read.
A listing whose file changed, vanished or now carries an older timestamp than the
index is labelled stale and points at the index tool, and the indexer itself
reports per-document progress, publishes a terminal phase even when a run fails,
sweeps only the documents whose chunks failed, and makes `ogcode index` exit
non-zero instead of printing a success it did not have.

## Major: Every model call says what it is for

Each provider request now carries `X-Client-Task`, naming one of fourteen call
kinds: the turn, a sub-agent, indexing, a note, search, recall, intent matching,
turn memory, compaction, a title, the risk gate, a rewrite, a probe or credential
A delegated child adds what its spawner predicted about the work
(`X-Client-Complexity` as easy, medium or hard, and `X-Client-Workload` as
read-heavy or write-heavy), so a router can serve a child that only reads from a
cheaper model than one that edits. Both predictions persist on the session and are
read once per turn, so a resumed or restarted child still sends what it was
briefed with. `task` and `teammate` accept both as arguments and bounce a
misspelling rather than silently sending nothing. The fields never enter the
request body, so prompts and their cached prefixes are unchanged.

## Minor: A child's memory stays under its parent

Session recall used to index a sub-agent's turn summaries against the child, so
what a teammate learned disappeared from the conversation that asked for it. A
child's memory now rolls up to the root session that started the work, resolved
through the board's spawn edges, and the command palette hides the child's own
row instead of listing it beside the parent's. The board also publishes a new
session only after its spawn edge exists, and the sidebar merges a refreshed
roster into a new array, so a hard reload nests running teammates instead of
painting them flat.

## Minor: The client survives the state it was opened under

An audit pass over the web client fixed eleven high-severity issues and a long
tail of smaller ones. Escape now closes only the topmost overlay and returns
focus where it came from; a failed configuration fetch no longer wipes a stored
API key; a note poll stops after three misses instead of running forever; a
device iframe survives a status blip; and switching sessions can no longer land an
older page of messages on the newer session. Diffs keep `---` and `+++` lines that
are content rather than headers, the HTML preview loses `allow-same-origin`, the
sidebar mounts once per page, and the model picker on first run reloads instead of
reading a stale list. Smaller hardening covers pointer capture on the resize grip,
a debounced colour picker, a windowed project tree for very large repositories, and
client-side pageview tracking.

## Patch: Deep search falls back instead of ranking a chain of thought

The ranker's output budget rises from 256 to 1024 tokens. Probing showed a
reasoning model spending the whole 256 on its thinking and returning no numbers
with `finish_reason: length`, so the cap now fits an answer; it remains a bound,
not an allocation. When an empty answer does end because the budget ran out, the
search falls back to the pages it found instead of parsing the unfinished
reasoning for digits, which had been ranking sources by line numbers quoted in
the model's own thoughts. A model that answers as reasoning and stops normally is
still accepted.

# Release Notes: v0.58.4

## Major: Memory files are opened when they matter, not pasted into every request

The system prompt no longer inlines `MEMORY.md`, `AGENTS.md`/`AGENT.md` or the
session memory file. It lists their paths and says when to open each, and a
pre-task check now runs `file_map` over every discovered memory file before the
first edit, command or teammate spawn of a task, following it with a ranged
`read` or `grep` where a heading bears on the work. On a project whose
`MEMORY.md` runs to 60 KB, the assembled Build prompt falls by about 60 KB, and
editing a memory file no longer invalidates the cached prefix of every session.
The writing recipe moves with the files: rules go in `AGENTS.md`, facts to know
before acting in `MEMORY.md`, procedures in `HOWTO.md`, dated history in
`HISTORY.md`, and the claim belongs in the markdown heading so the `file_map`
outline is itself the summary. The docs page on memory and context describes
the new flow.

## Major: Document tools ride the wire only when a step asks for them

`pdf_index`, `read_pdf_page`, `docx_index`, `read_docx_page`, `query_sheet`,
`latex_to_pdf` and `schedule` are no longer present in every request. The
`update_intent` matcher names them per tool (a single tool, a companion pair
such as `pdf_index` with `read_pdf_page`, or the whole family), and they join
the turn's toolset only when a step calls for them. A build turn that needs none
of them carries about 5.7 KB less tool schema, roughly 1,400 tokens, alongside
the browser operations and whole MCP servers that already load on demand.

## Minor: Compaction keeps the request it just built

Reactive and proactive compaction now settle the context watermark and pressure
state before the wire body is rebuilt, so the body a compaction produces is the
body the next step sends. The summary stays out of `System` and is folded into
`messages[0]`, which preserves the longest common prefix across the boundary and
stops the reactive path from summarizing and re-billing the same history on
every step until the compaction budget is spent.

## Minor: Screenshot shedding keeps a newest-frames window

The gateway body cap is enforced with a 4 MiB window over the newest screenshot
payload: older tool frames are replaced by a short note, and the retained set is
identical from one step to the next instead of the shed boundary walking forward
through the turn. What stays uncached is the window rather than the whole
conversation, and user attachments are still dropped only as a last resort when
text alone fills the cap.

## Minor: The Build prompt says one thing once

A line-by-line pass over the assembled prompt removed duplicate restatements of
the memory rule, settled the plan, memory-check and fan-out ordering, and
corrected contradictions about when lazy document tools arrive and when tool
calls may be batched. No section was reordered.

## Minor: A standalone benchmark harness ships in the repository

`benchmark/` carries `ogcode-benchmark` 1.0.2: six fixed software-engineering
fixtures, five provider presets, and reports for solve rate, cost, wall-clock
time, turns and tool calls against one shared price table. Version 1.0.2 adds a
per-fixture index cache (built once with `--build-index` and restored into each
attempt) and per-run peak RSS and CPU accounting, plus a serve-mode probe that
measures cold start, memory and binary size without a model call.

# Release Notes: v0.58.3

## Patch: The subreddit link is gone from every public surface

r/ogcode is gone, so every link to it is removed rather than left pointing at a room
nobody is in. The home page loses it in the top navigation, the mobile menu, the
footer social row, the Community column and the legal row; the README's community
line drops it too, as do the blog and docs footers. The home page's click analytics
no longer carries a branch for a link nobody can click, and the mobile menu's one
remaining GitHub button now spans its row instead of half of it. In the app, the
About page in Settings lists Telegram and WhatsApp in a two-up row, with the
subreddit card and its glyph gone.

## Patch: The small screens get their targets back

On a phone the sites' inline text links were only as tall as their font, so the footer
rows, the legal line, the docs search field and the blog's comment fallback all asked
for a steadier finger than they gave. Each now carries its own padding, taken out of
the surrounding gap so the column rhythm is unchanged. The docs sidebar stops repeating
its heading and full navigation on a narrow screen, leaving the search box above the
disclosure that already lists every page, and the search field's clear button now sits
inside the field instead of trailing it as a stray label. The three measured charts in
the context window post keep the size they were drawn at and pan sideways rather than
scaling their labels down to four pixels, and the home page's narrow-screen sheet
labels wrap instead of being cut off.

# Release Notes: v0.58.2

## Patch: Activity heatmap and tooling refinements

Adds an activity heatmap to the web UI for visualising session activity over
time, plus supporting server and session endpoints. Includes minor tooling
adjustments across the agent loop, prompt helpers, and read/glob/grep tools,
and the corresponding unit tests.

