---
name: ogcode-knowledge
description: Ogcode's own knowledge base — how ogcode works and where everything lives. Load it to configure ogcode (ogcode.json providers, MCP servers, skills, AGENTS.md/AGENT.md, MEMORY.md), to author a skill, to find ogcode's runtime state (.ogcode/ session database, ~/.ogcode/ config.db, ports.json), to inspect the tool-call audit log at .ogcode/tool_calls.csv — its columns, statuses, and how to query it with query_sheet — or to give a tour of the web UI: the sidebar and ⌘K session search, the chat composer's model / effort / approval-mode controls and expandable tool cards, the Agents, Preview and Source pages, what every Settings tab edits, and the public tunnel (ogcode tunnel install, login, init, start, url) that gives each project a stable https://<project>.<domain>/ URL.
---

# Ogcode knowledge

This is ogcode's own knowledge base: the files used to configure ogcode
(ogcode.json, MCP servers, skills, AGENTS.md, MEMORY.md), the runtime state it
writes in .ogcode/ and ~/.ogcode/, the tool-call audit CSV it appends to, the
web UI it serves — pages, Settings tabs, and the controls for permissions,
models and agents, the server underneath that UI, and the tunnel that gives each project a stable public URL.

## ogcode.json — connection and skill settings

Project config is `ogcode.json`, found by walking up from the working
directory and stopping at the repo root — the nearest file wins, so a nested
one shadows the root. Global config is `~/.config/ogcode/config.json`.
The blocks merge differently: providers, `previewDomain`, `tunnelDomain`, and `tunnelId` win field by
field; `skills.paths` and `skills.urls` are unioned;
`skills.permissions` and `skills.env` merge key by key, project
last; each `mcp` server is replaced wholesale by name.

```json
{
  "providers": {
    "anthropic": { "baseUrl": "", "apiKey": "" },
    "openai": { "baseUrl": "", "apiKey": "" },
    "openrouter": { "apiKey": "" },
    "ollama": { "baseUrl": "", "apiKey": "" }
  },
  "skills": {
    "paths": ["./team-skills"],
    "urls": ["https://example.com/skills/index.json"],
    "permissions": { "internal-*": "deny", "deploy-*": "ask" },
    "env": { "DEPLOY_TOKEN": "…" }
  },
  "mcp": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    },
    "github": {
      "url": "https://mcp.example.com/github",
      "headers": { "Authorization": "Bearer ghp_token" }
    }
  },
  "previewDomain": ""
}
```

`previewDomain` sets the host suffix preview links use (see the server
section); `tunnelDomain` and `tunnelId` are the tunnel's domain
and id when it is not set by flag or environment (see the tunnel section).
Extra keys under `providers` define custom OpenAI-compatible endpoints:
only `type` "" or `openai` survives and `baseUrl` is required, and
`disabled` excludes a custom endpoint. On the built-in lanes the file's
`type`/`model`/`label`/`disabled` fields are inert — built-ins are built
from the environment and `~/.ogcode/config.db` (see Settings → Models). The
built-in lanes also include `opencode-go` and `opencode-zen` beside the four
in the example.

A real environment variable beats the config file at the export layer, so
a key in the environment is not overridden by one in ogcode.json — an
exported empty string counts as set there and blocks the file value. Two
readers downstream treat empty differently: provider resolution treats an
empty env key as unset and falls back to the database, and a skill's
`requires` counts an empty value as missing (see Skills below).

## MCP — external tools over the Model Context Protocol

The `mcp` block declares external MCP servers whose tools are exposed to
the agent alongside ogcode's built-in tools. It goes in the same `ogcode.json`
(project) or `~/.config/ogcode/config.json` (global) as `providers` and
`skills`. Each key is a server name you choose; its value is one of two shapes:

- **Local subprocess (stdio)**: set `command` (the executable) and `args`
  (its arguments). `env` augments — never replaces — the parent process
  environment.
- **Remote HTTP**: set `url` and, optionally, `headers`. The endpoint is
  a streamable-http server (`transport` may be "streamable-http",
`"http" or `"https"). Set `transport` to `"sse"` explicitly for an
  older SSE endpoint (`http` and `https` also mean streamable-http).
  A URL server with no headers gets OAuth attached automatically on the
  streamable-http transport (never on SSE); the optional
  `auth` block sets `clientId`, `clientSecret`, and
  `skipOAuth` (`scopes` is accepted but ignored), and tokens persist in
  `~/.ogcode/mcp-tokens/`.
- Both shapes accept `disabled: true` to declare a server without
  connecting it.

`transport` is optional and auto-detected: stdio when `command` is set,
otherwise streamable-http. Once the HTTP listener is up ogcode connects to
every enabled server in parallel. Each tool is registered under the id
`mcp_<server>_<tool>`; the `mcp_` prefix is what lets the id match
the build agent's `mcp_*` allowlist. That glob authorizes a call, but it
does not put the tool on the wire: a concrete MCP tool appears to a
non-build agent (subagent, note) as soon as its server connects, while
the build agent sees it only after the plan matcher or
`skill_mcp_tool_matcher` offers it for the turn. Server and tool names
are sanitised into the character set providers accept for a function
name (a-z, A-Z, 0-9, `_`,
`-`), truncated to 64 with a hash suffix (a collision past truncation
gets `_2`, `_3`…), so a name containing anything else still yields a
usable id.

A server that fails to connect is skipped with a warning; the rest still load.

Merging is **per-name override**, not a union: if a project re-states a server
the global config already named, the project definition replaces the global one
wholesale (re-stating a server implies intent to own its full definition). A
project name the global config did not have is simply added. Disabling a
global-only server from Settings pins its definition into the project file with
`disabled: true`, so re-enabling can restore it.

### Pitfalls

- **A server's definition is read at startup.** Adding or editing one in
  `ogcode.json` or `~/.config/ogcode/config.json` has no effect on the
  running session — restart ogcode (definitions are loaded once at
  startup; servers connect lazily on first use). The Settings → MCP
  Servers page toggle is no exception: it only writes the `disabled`
  flag to the project `ogcode.json` — the loaded set is unchanged until
  restart.
- **Don't bridge a remote server through `npx mcp-remote`.** A Claude
  Desktop config often wraps a remote HTTP server as
  `"command": "npx", "args": ["-y", "mcp-remote", "<url>"]`. Copied
  verbatim into ogcode this can spawn the `mcp-remote` process yet never
  complete the MCP handshake, so no `mcp_*` tools register — silently. Use
  ogcode's native `url` + `transport` shape instead, which cuts out the
  middleman and talks to the endpoint directly.
- **A live subprocess is not proof of a working connection.** `mcp-remote`
  running only shows ogcode launched the bridge, not that tools loaded. The real
  test is whether `mcp_<server>_*` tools appear in the session. If a remote
  server still won't load through the native shape, try omitting `transport`
  (let ogcode auto-detect) or pointing `url` at the `/mcp` base path
  rather than `/mcp/stream`.

## AGENTS.md / AGENT.md — how the agent should work

These files hold behavioural rules: build and test commands, formatting policy,
conventions to follow, things not to touch. ogcode reads every AGENTS.md and
AGENT.md from the filesystem root down to the working directory; in a directory
AGENTS.md comes first and AGENT.md second, and a closer file layers on top.
Only their paths go into the prompt — open one with `file_map` and
`read` instead of expecting its text in context.

Write rules the agent cannot infer from the code. Cut the paragraph arguing for
a rule — the prompt is re-sent on every step of every turn.

## MEMORY.md — what is known about the project

MEMORY.md holds facts, not instructions: the hard-won kind — gotchas with their
fix, invariants and the file or test that pins them, canonical values, decisions
and why. Like the instruction files it is pointed at, not inlined — only its
path is in the prompt, so open it before acting and keep it small: no dates, no
session narratives, no measurements. If it tells the agent how to act, it
belongs in AGENTS.md/AGENT.md; if it is a procedure, HOWTO.md; if it records
what happened, HISTORY.md.

## Skills — instructions loaded on demand

A skill is a directory holding a SKILL.md. ogcode looks in, from lowest
precedence to highest:

- the built-in skills shipped in the binary, and skills fetched from
  `skills.urls`
- `~/.config/ogcode/skills/`, `~/.ogcode/skills/`, `~/.agents/skills/`, `~/.claude/skills/`
- any directory listed in `skills.paths`
- `.agents/skills/` and `.claude/skills/`, in the project and each parent up to the repo root

Later registrations win a name clash, so within one directory
`.agents/skills` beats `.claude/skills` (and an inner `.claude/skills`
still beats an outer `.agents/skills`). A `skills.paths` entry may name a
library directory or one skill directory holding SKILL.md directly, and a
skill written mid-session appears on the next turn (only remote URLs are
fetched once per process).
A project skill replaces a built-in of the same name.

```markdown
---
name: git-release
description: Draft release notes, bump the version, and tag the release.
---

## Steps
1. ...
```

The frontmatter name must be lowercase alphanumeric with single hyphens (at
most 64 characters) and must match the directory name. SKILL.md over 256 KiB
is rejected, and the description is clamped to 1024 runes rather than
rejected — fix the file, not the loader. The description is what
the capability matcher sees when deciding whether the skill fits the work, so
describe when to use it, not just what it is. The agent loads a skill by name;
a bare `skill` call is refused.

A skill whose instructions need a credential declares it with a `requires` list
of environment variable names — a comma list, a flow sequence `[A, B]`,
or a block list:

```markdown
---
name: deploy
description: Ship to staging.
requires: DEPLOY_TOKEN
---
```

Loading a skill with a missing requirement is refused, and the refusal names the
variable — the body is withheld because its steps would fail on the same missing
value. Supply the value under `skills.env` in `ogcode.json`, or export it
in the environment ogcode was started from (a real environment variable always
wins; an empty value counts as missing). Tell the user which of the two to
use; do not retry the load until the
variable is set.

`skills.permissions` maps a name glob to `allow`, `deny`, or
`ask`. An unmatched name is allowed, the most specific glob wins, and
`deny` hides the skill from the list while `ask` requires approval
at load. Toggling a skill in Settings rewrites the project `ogcode.json`,
reloads permissions live, and takes effect on the next skill load or turn.

`skills.urls` names JSON indexes shaped
`{"version": ..., "skills": [{"name", "description", "files": ["SKILL.md", ...]}]}`.
Remote skills are fetched once per process and cached by version under
`~/.ogcode/cache/skills/`; an unreachable index falls back to the cached
copy, and a remote body carries a publisher caveat when it loads.

Files shipped beside SKILL.md (scripts, references) are listed to the agent when
the skill loads (up to ten), and relative paths in the body resolve against the
skill's own directory.

## The tool-call audit — .ogcode/tool_calls.csv

Every finished tool call appends one CSV row to `.ogcode/tool_calls.csv` in
the project directory — built-in and MCP tools alike, across every session,
every agent (teammates included), and CLI runs. The file starts with this
header, written once (a file written before `target` existed is migrated
to it in place, older rows left with an empty `target`):

```
at,session,agent,tool,target,status,duration_ms,model,provider,error
```

- `at` is when the call started (RFC3339Nano). `duration_ms` covers the
  whole lifecycle, including any wait for permission.
- `status` is one of `completed`, `error`, `denied` (the
  permission gate blocked the call), `cancelled`, `disallowed` (the
  tool is not available to this agent at all), `unknown` (offered at
  plan-match time but gone by execution), or `panic`. The first
  three match the transcript's per-tool states, so rows join with the session
  database.
- `model` and `provider` are what the call's turn ran on. `error` carries
  the failure text whenever the call returned one — an `error`, and also
  `cancelled`/`unknown`/`panic` rows; it is empty for `completed`,
  `denied`, and `disallowed`.
- `target` is the full path of the file the call aimed at, resolved
  against the working directory. Extraction is generic and order-sensitive
  for any tool: the `path` key first (an empty or non-string `path`
  ends the search — no fallthrough), then `file` (`query_sheet`), then
  the first `files` entry's `path` (the entry must be an object, not a
  bare string). Calls that name no file — `bash`, `glob`, a
  skill, most MCP tools — leave it empty.

Query the file with the `query_sheet` tool — the CSV loads as `Sheet1`:

```sql
SELECT tool, status, COUNT(*) AS n, AVG(duration_ms) AS avg_ms
FROM Sheet1 GROUP BY tool, status ORDER BY n DESC
```

Any spreadsheet application opens the same file (it is valid, quoted CSV).
Tally it when the user asks how often a tool ran, how long calls took, what
failed, or who ran what. The file is written 0600, never rotated, and there is
no separate history, so its rows go back only as far as the file does; every
append re-reads and re-parses the whole file to check the header, so a
very large file costs time per call.

`OGCODE_TOOL_AUDIT=off` (also `0`/`false`/`no`) turns the log off. It is
best-effort: if the file cannot be written (unwritable directory, full disk),
the problem is warned about once per path and that path is then dead for the
life of the process — no retry — while tool execution is never affected.

## .ogcode/ and ~/.ogcode/ — runtime state, not configuration

`.ogcode/` (per project) and `~/.ogcode/` (per machine) hold what ogcode
writes at runtime. Never hand-edit the databases. Configuration is not here: it
lives in `ogcode.json` and `~/.config/ogcode/` (though
`~/.ogcode/skills/` is read as a machine-wide skill root).

In `.ogcode/`: the session database `ogcode.db` (the transcript —
`message` rows with metadata, content in `part.data` — plus the
document index, timers, notes, board, file-change and memory/search tables;
both databases receive the full migration set, so which file holds a table
follows the handle the code opens, not the table's existence), per-turn
memory under `.ogcode/memory/` and per-session memory under
`.ogcode/memory/sessions/`, the tool-call audit CSV above, the server lock
(`server.lock`), notes mirrored to `notes/`, git worktrees
(`worktrees/`), plan specs (`specs/`), and the browser pair token
(`browser-pair-token`, 0600). Old plan archives under `archives/` are
no longer written.

In `~/.ogcode/`: `config.db` (machine-wide — permission grants
and the default mode, model preference rows, provider credentials the Models
page writes, search settings, the usage ledger, and the `ui_prefs`
singleton), `ports.json` (the port a project's server keeps across
restarts; also read as the hub's and tunnel's project registry),
`mcp-tokens/` (OAuth tokens for remote MCP servers),
`catalog-upstream.json` (the last synced model catalogue), the hub files
(`hub.json`, `hub-key`, `hub.lock`), `logs/` (per-project
log folders plus root-level `hub.log`/`worker.log`/`tunnel.log`/
`nativehost.log`), `repos/`, `worker-id` / `worker-cred`,
`skills/` (a machine-wide skill root), `browser.md` (site learnings
shared across projects), install markers (`install-id`,
`install-reported`), the tunnel state in `tunnel/` (see the tunnel
section), and `cache/skills`.

## The web UI — where everything lives

The UI is served by the same ogcode process that runs the agent — a bare `ogcode`
or `ogcode serve` starts it and the browser points at that port, so there is no
separate dashboard to launch.

### Getting around

- The left sidebar puts a Workspace heading first — links `Notes` (flag),
  `Source`, `Device` (flag), `Agents`, and `Artifacts` (the preview
  page) — then `New session` and a `Search sessions` field, then the
  zoned session list (Working / Pinned / Today / …). Each session row carries
  a status dot while its task is running or failed, and pin, rename, and
  delete actions. The footer holds `Settings`, the workspace path, and a
  connection dot.
- `⌘K` opens the session palette from anywhere: local title fuzzy
  matches render first under Sessions, then server hits ranked by relevance
  under Found in memory — per-turn summary files, per-session memory, and
  session titles, full-text searched (FTS5/bm25) within this project. It
  searches ogcode's own memory, not the project's source.
- While the agent runs, its stop control is the composer's send button, which
  becomes a pause glyph; with text typed in the composer it becomes a send
  arrow that queues guidance (and cancels the in-flight tool).

### The chat page

- The composer toolbar packs the model selector, the effort selector, the `+`
  menu that attaches images (disabled while the agent runs), and the command
  approval mode: **Ask** (approve every command, write, and edit — the
  default), **Auto** (safe commands run; risky or unclear ones ask, judged
  by an LLM risk check), **Yolo** (everything runs, except an explicit Deny
  rule still denies). Choosing **Always** on a permission prompt is
  remembered machine-wide for that exact tool + pattern and never expires;
  Allow-once does not persist. A mode change in the composer also sets the
  machine-wide default that new sessions start in (the last toggle wins).
- A permission prompt sits at the top of the composer and blocks the turn until
  answered; `ask_user` questions render in the stream. A teammate's
  permission prompt is mirrored into your composer and its question as a
  dialog, so answer it where you see it.
- Every real tool call renders as an expandable card: click the header to open
  its input and output. Cards start collapsed, running ones included. A few
  agent-housekeeping rows (`codebase_map`, `file_map`,
  `compact_context`, `update_intent`, `deep_search`) render as
  plain, non-expanding rows on purpose; consecutive `teammate` calls
  collapse into one flat pane, and with Compact turns on (Settings →
  General) tool calls fold into a single activity line.
- In the session header, the token pill's leading figure is effective tokens
  (input + cache write + output, cache reads excluded — the hover breakdown
  shows the all-in total), teammates and utility included; the intent pill
  shows the plan the agent stated for this turn.

### Other pages

- `/` — home: a prompt box with suggestion chips and an activity
  heatmap; recent sessions live in the sidebar alongside.
- `/agents` — the agent board: every agent in the project, drawn as a
  family tree, with running, idle, done, stopped, and stale states, plus a
  board Posts panel below the graph.
- `/preview` — tiles for published loopback services (agent-announced,
  or added by hand on the page), one per port; a tile opens an inline iframe
  through this server at `<port>.preview.localhost:<server-port>` (the
  suffix is `OGCODE_PREVIEW_DOMAIN` / `previewDomain` when set), and an
  unpublished port answers 403 until published.
- `/docindex` — the Source page: a workspace file tree and viewer for any
  file, with a git changes/diff panel; indexed documents (PDF, DOCX,
  spreadsheets) carry per-page topic labels, plus manual index runs and
  scoping.
- `/session/:id`, `/onboarding` (first-run), and `/notes/:id` are
  the other routes; bare `/about` 404s — the About page is `/settings/about`.
- `/notes` and `/device` exist only behind the PostHog flags
  `notes-feature` and `device-panel`; when off the client route
  falls through to the 404 page and the API endpoints return 404.

### Settings (/settings)

- **General**: workspace info; appearance (theme mode light / dark / system
  saved for the whole machine, accent color saved per project, plus a
  Compact turns toggle); background-task and image-analysis model picks;
  concurrent provider requests; project-index settings; the Model catalogue
  card for the shared upstream model list with a `Sync now` button;
  model hotkeys; and keyboard shortcuts.
- **Models**: one tab per provider — `anthropic`, `openai`, `openrouter`,
  `ollama`, `opencode-go`, `opencode-zen`, an `OGX` tab (no
  credential form, but Connect / Dashboard / Disconnect and per-model
  toggles are live), and one tab per custom vendor endpoint. Each provider
  card holds its API key and base URL, written to `~/.ogcode/config.db`,
  not `ogcode.json`. Every model row's metadata is editable: context window,
  max output tokens, input / output price, cache read / write price,
  a Takes images flag, and reasoning-effort levels. A user-entered context
  window is authoritative over anything fetched, and a saved price overrides
  the provider's figure; blank fields are omitted, never stored as zero.
- **Voice**: spoken turn completion, with text-to-speech settings.
- **Search**: picks the search backend and its key for the web tools, plus
  the web-cache group; saving replaces the whole config — a provider or key
  change applies live, but the enable toggle, native knobs, and cache TTLs
  need a server restart (the page says so).
- **Usage**: token spend and billing.
- **Skills**: every discovered skill with its description — built-in and
  project skills alike. Skills are files, so adding one means writing a
  SKILL.md, not using this page.
- **MCP Servers**: which declared servers connected and how many tools each
  exposes, with an enable/disable toggle that writes the `disabled` flag
  to the project `ogcode.json` (the toggle takes effect on restart like
  any definition edit). Adding or editing a definition is still done in
  that file.
- **About**: version, build, and links.

## The server behind the UI

One ogcode server serves one project directory; a bare `ogcode` runs
`serve`. It re-uses the port recorded in `~/.ogcode/ports.json`, so
a project keeps its address across restarts; an explicit `--port`/`-p`
(default 9595) overwrites that record before bind, and a remembered port
that is busy makes the bind walk up to 50 ports for that run without
rewriting the record. An advisory `flock` on `.ogcode/server.lock`
keeps two from running on the same directory (the file is left behind on
exit and holds informational pid/port lines; a free port does not mean the
old process is dead until it has actually exited). `GET /api/config`
answering 200 confirms the HTTP server is up (the hub probes
`/api/hub/health`, the worker a raw TCP connect-and-close dial).

A machine-wide hub daemon (state in `~/.ogcode/hub.json`) sits beside
the per-project servers: it multiplexes the browser bridge for every project
behind one loopback port (default 7800) and one key, auto-starts
best-effort on `ogcode serve`, and does not replace them. Manage it with
`ogcode hub status|stop|rotate-key|logs|key|install|uninstall`.

Anything placed in the workspace's `public/` directory is served by the same
server at `/public/<file>` — a built site, a report, a chart, a download,
with `nosniff` and a sandboxing `Content-Security-Policy`. Files meant for
the user's browser go there.

## The tunnel — a stable public URL per project

`ogcode tunnel` gives every project a stable public URL,
`https://<slug>.<domain>/`, routing to that project's recorded
`localhost:<port>` — distinct from the loopback preview URLs above, and
only answering once the project's server port is recorded in
`~/.ogcode/ports.json`. One named tunnel serves a whole machine/domain;
slugs are the directory basename (lowercased, non-alphanumerics → `-`,
max 40 chars), first claim wins, collisions get `-2`, `-3`…, never
renumbered. One-time setup, in order:

1. `ogcode tunnel install [--version <tag>] [--force]` — downloads the
   official `cloudflared` for this OS/arch (SHA-256 verified) into
   `~/.ogcode/tunnel/bin/`. A system `cloudflared` on PATH always wins
   over the managed copy (resolution: `$OGCODE_CLOUDFLARED` → PATH →
   managed); `ogcode tunnel status` shows which one resolved.
2. `ogcode tunnel login` — browser sign-in; installs
   `~/.cloudflared/cert.pem` for the domain picked in the browser.
3. `ogcode tunnel init --domain <domain>` — creates/adopts the tunnel,
   allocates this project's hostname, writes the config, and best-effort
   routes DNS. Domain/id sources, highest first: flag (`--domain`/
   `--tunnel-id`) → `$OGCODE_TUNNEL_DOMAIN`/`$OGCODE_TUNNEL_ID` →
   `tunnelDomain`/`tunnelId` in `ogcode.json` → saved settings.
4. `ogcode tunnel start`.

Then: `ogcode tunnel url [dir]` prints the project's URL (allocating if
needed); `ogcode tunnel sync [--route-dns]` re-renders the generated
config from allocations and restarts a running tunnel;
`ogcode tunnel list` shows allocations; `ogcode tunnel logs [--lines N]` tails
`~/.ogcode/logs/tunnel.log`; bare `ogcode tunnel` is status;
`ogcode tunnel access` prints the wildcard Cloudflare Access recipe. A
public hostname is a public shell: put one wildcard Access app
(`*<.domain>`) in front. Machine-local state in `~/.ogcode/tunnel/`:
`state.json` (settings), `hosts.json` (allocations),
`tunnel.state.json` (running record), `config.yml` (generated config),
`bin/` (managed binary). There is no boot-persistence command; point
launchd/systemd at `cloudflared tunnel --config ~/.ogcode/tunnel/config.yml run <tunnel-id>`.

## Where else ogcode ships its knowledge

Built-in skills cover topics this one does not: `update-ogcode` for
updating ogcode and its install channels, `browser-takeover` for driving
the user's real browser, `mobile-emulator-control` for driving the Android
Emulator (adb) and the iOS Simulator (simctl + idb) from the command line.
A project that writes its own skill with the same name replaces any
built-in, so these names can also be pointed at custom text.
