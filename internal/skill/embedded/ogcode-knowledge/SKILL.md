---
name: ogcode-knowledge
description: Ogcode's own knowledge base — how ogcode works and where everything lives. Load it to configure ogcode (ogcode.json providers incl. xai and OpenCode Go/Zen, MCP servers, skills, AGENTS.md/AGENT.md, MEMORY.md), to author a skill, to find ogcode's runtime state (.ogcode/ session database, ~/.ogcode/ config.db, ports.json), to inspect the tool-call audit log at .ogcode/tool_calls.csv — its columns, statuses, and how to query it with query_sheet — to run ogcode headlessly or as a server (ogcode run, serve, index, version, check-updates, worker), to understand the agent tools (analyze_audio, analyze_video, analyze_image, create_note and the Wiki, plan documents, the browser tools and ogcode hub, schedule, memory recall), to give a tour of the web UI: the sidebar and ⌘K session search, the chat composer's model / effort / approval-mode controls and expandable tool cards, the Agents, Artifacts/Preview, Wiki and Source pages, what every Settings tab edits, and the public tunnel (ogcode tunnel install, login, init, start, url, sync, stop) that gives each project a stable https://<project>.<domain>/ URL.
---

# Ogcode knowledge

This is ogcode's own knowledge base: the files used to configure ogcode
(ogcode.json, MCP servers, skills, AGENTS.md, MEMORY.md), the runtime state it
writes in .ogcode/ and ~/.ogcode/, the tool-call audit CSV it appends to, the
web UI it serves — pages, Settings tabs, and the controls for permissions,
models and agents — the CLI commands, the server underneath that UI, and the
tunnel that gives each project a stable public URL.

## ogcode.json — connection and skill settings

Project config is `ogcode.json`, found by walking up from the working
directory and stopping at the repo root — the nearest file wins, so a nested
one shadows the root. Global config is `~/.config/ogcode/config.json`.
The blocks merge differently: providers, `previewDomain`, `tunnelDomain`, and `tunnelId` win field by
field (a non-empty project value wins; an empty one never clears a global
value, and a provider's `disabled` merges one-way — a project can disable a
globally enabled provider but cannot re-enable a globally disabled one);
`skills.paths` and `skills.urls` are unioned;
`skills.permissions` and `skills.env` merge key by key, project
last; each `mcp` server is replaced wholesale by name.

```json
{
  "providers": {
    "anthropic": { "baseUrl": "", "apiKey": "" },
    "openai": { "baseUrl": "", "apiKey": "" },
    "openrouter": { "apiKey": "" },
    "xai": { "baseUrl": "", "apiKey": "" },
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
`disabled` excludes a custom endpoint. The first-party provider slots are
`anthropic`, `openai`, `openrouter`, `xai`, `ollama`, `opencode-go`, and
`opencode-zen`; `ogx` is first-party too but is built from the connected OGX
account, never from an `apiKey`/`baseUrl` in this file. On the built-in lanes
the file's `type`/`model`/`label`/`disabled` fields are inert — built-ins are
built from the environment and `~/.ogcode/config.db` (see Settings → Models).

Built-in slot env pairs: `anthropic` = `ANTHROPIC_API_KEY`/`ANTHROPIC_BASE_URL`,
`openai` = `OPENAI_API_KEY`/`OPENAI_BASE_URL`, `openrouter` = `OPENROUTER_API_KEY`
(no base-URL variable), `xai` = `XAI_API_KEY`/`XAI_BASE_URL` (Grok models at
`api.x.ai/v1`), `ollama` = `OLLAMA_API_KEY`/`OLLAMA_BASE_URL`, `opencode-go` =
`OPENCODE_GO_API_KEY`/`OPENCODE_GO_GATEWAY_URL`, `opencode-zen` =
`OPENCODE_ZEN_API_KEY`/`OPENCODE_ZEN_GATEWAY_URL` — note `_GATEWAY_URL`, never
`*_BASE_URL`, for the OpenCode lanes; a shared `OPENCODE_API_KEY` serves either
lane that has no lane or database key. `previewDomain`/`tunnelDomain`/`tunnelId`
are the file equivalents of `$OGCODE_PREVIEW_DOMAIN`/`$OGCODE_TUNNEL_DOMAIN`/
`$OGCODE_TUNNEL_ID`.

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
  `~/.ogcode/mcp-tokens/` (override: `OGCODE_MCP_TOKEN_DIR`).
- Both shapes accept `disabled: true` to declare a server without
  connecting it.

`transport` is optional and auto-detected: stdio when `command` is set,
otherwise streamable-http. Once the HTTP listener is up ogcode connects to
every enabled server in parallel. Each tool is registered under the id
`mcp_<server>_<tool>`; the `mcp_` prefix is what lets the id match
the build agent's `mcp_*` allowlist. That glob authorizes a call, but it
does not put the tool on the wire: on a build (matcher) turn the glob is
dropped and a concrete MCP tool appears only after the plan matcher or
`skill_mcp_tool_matcher` offers it for the turn. Subagent and Note list no
`mcp_*` at all, so no MCP tool ever reaches them. Server and tool names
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
  Servers toggle is the exception: it writes `disabled` to the project
  file and applies live — disabling disconnects and unregisters the
  tools, enabling dials and registers them, no restart needed.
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
what happened, HISTORY.md. Every MEMORY.md from the filesystem root down to the
working directory is pointed at the same way (outermost first, closest last).

Per-conversation state goes in the session-memory file (its path is named in
the prompt; typically under `.ogcode/memory/sessions/`): what THIS conversation
settled, files being modified, decisions not to relitigate. Project MEMORY.md
holds what every fresh session of this project needs. A fact lives in exactly
one of the two — start session-level and promote to MEMORY.md (deleting the
session line) once durable; write recall-friendly lines naming the file or
feature so later `memory_recall` questions match. Read-only agents are told
the path but cannot write it. `OGCODE_TURN_MEMORY=0` (or `false`/`no`/`off`)
turns off the per-turn memory corpus, and `OGCODE_TURN_SUMMARY` likewise turns
off the turn-continuity summary (both on by default).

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
a block list, or a block scalar (one name per line under `requires: |`). A name
that is not a valid shell variable name rejects the whole SKILL.md at parse
time:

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
variable is set. `skills.env` values are exported once at startup only, so
editing them needs a restart (unlike a skill permission toggle).

`skills.permissions` maps a name glob to `allow`, `deny`, or
`ask`. An unmatched name is allowed, the most specific glob wins, and
`deny` hides the skill from the list while `ask` requires approval
at load. An unrecognized action (or invalid glob) is treated as `ask`, never
silently widened to allow. Toggling a skill in Settings rewrites the project `ogcode.json`,
reloads permissions live, and takes effect on the next skill load or turn.

`skills.urls` names JSON indexes shaped
`{"version": ..., "skills": [{"name", "description", "files": ["SKILL.md", ...]}]}`.
Remote skills are fetched once per process and cached by version under
`~/.ogcode/cache/skills/`; an unreachable index falls back to the cached
copy, and a remote body carries a publisher caveat when it loads.

Files shipped beside SKILL.md (scripts, references) are listed to the agent when
the skill loads (up to ten), and relative paths in the body resolve against the
skill's own directory.

### How skills and lazy tools are discovered

Two paths, one catalogue (skills, grouped MCP servers, lazy built-in tools,
up to 6 matches): stating a plan with `update_intent` PUSHES suggestions — a
routing call over the described steps appends fits to the `update_intent`
result, and there is nothing for the agent to call. `skill_mcp_tool_matcher
{description}` is the agent PULLING the same catalogue mid-turn for work no
step described or a step whose suggestion came back empty. A matched skill is
binding: load it with `skill` and follow it (skills are never auto-loaded; a
bare `skill` call is refused). A matched MCP server's tools, a matched lazy
tool, or the whole `browser_*` family go on the wire for the rest of the turn.
The build agent only (plus its `task`-spawned subagents) holds `skill`,
`skill_mcp_tool_matcher`, and `update_intent`; Note, Index, Search, and
MemoryRecall agents load nothing.

`OGCODE_COMPACT_CONTEXT` (off by default; only an explicit truthy
`1`/`true`/`yes`/`on` enables it) gates the `compact_context` tool and its
guidance; automatic overflow compaction is separate and unaffected.

## Agent tools — what's on the wire

Eager on every interactive build turn: `bash`, `read`, `file_map`,
`check_syntax`, `write`, `edit`, `glob`, `grep`, `view_image`, `codebase_map`,
`update_intent`, `analyze_image`, `compact_context` (env-gated, above), `skill`,
`skill_mcp_tool_matcher`, `task`, `ask_user` (interactive turns only),
`deep_search`/`web_search`/`fetch_page` (only when search is enabled, below),
and `schedule` on the build agent. Withheld until the plan matcher or
`skill_mcp_tool_matcher` names them (lazy, per turn, offered whole or in
their declared pairs): `pdf_index` + `read_pdf_page`, `docx_index` +
`read_docx_page`, `query_sheet`, `latex_to_pdf`, `schedule`, `analyze_video`,
`analyze_audio`, `create_note`. `analyze_image` is deliberately eager — a
text-only model meets a picture before any plan step exists. Headless,
subagent, and Note turns never run the matcher, so they keep the full set
they hold.

- **`analyze_audio`** hears any audio file — mp3/wav/m4a/ogg/opus/flac/aac, and
  a video file's audio track — and reasons over what was said, sung, and heard:
  modes `transcribe` (timestamped transcript) and `answer` (a question about
  the recording); the per-call `engine` ask is `auto` (native-first), `native`
  (one audio-input LLM call), or `transcribe` (dedicated speech-to-text,
  chunked over ~10-minute windows), overridable against Settings → General →
  Audio. Needs `ffmpeg`/`ffprobe` on PATH. Results are hash-cached; `segment`
  hears one stretch of a long recording; `timestamps` is `segment` (default),
  `word` (per-word lines with centisecond stamps, speech-to-text only; falls
  back to segment lines when the model returns no word timing) or `none`
  (plain prose); `language` pins ISO-639-1. Lazy for
  the build agent, eager for `task` subagents, absent from Note.
- **`analyze_video`** reads a screen recording (.mp4/.mov/.m4v/.webm/.mkv/.avi)
  via local ffmpeg keyframes: a timestamped timeline of what changed on screen,
  or an answer about the footage; `segment` + `segment_frames` add a denser
  second pass inside one window (overview + detail, never a crop). Lazy for
  the build agent, eager for `task` subagents, absent from Note.
- **`create_note {query, context?}`** starts the NoteAgent ASYNCHRONOUSLY: it
  returns the note's id/title/path at once (status `generating`), never blocks
  the turn, and its content is never handed back. The page lands at
  `.ogcode/notes/<id>.md` and appears in the `/wiki` page. The query must be
  complete and standalone — the NoteAgent sees no conversation. Lazy on the
  wire like the PDF tools; only the build agent holds it. Headless `ogcode run`
  drains pending notes before exit (`WaitPendingNotes` on every exit path).
- **Plan documents** live in `.ogcode/plans/<rootSessionKey>-<slug>.md` (same
  root key as session memory, so teammates share them), taught by prompt only
  — there is no `save_plan` tool. When a turn involves planning worth keeping:
  check for an existing plan first and update it in place; YAML front-matter
  (`title`/`session`/`status`/`created`/`updated`), then Goal & context →
  Approach (tick steps off) → Decisions & why (with ruled-out alternatives) →
  Risks/open questions → Next steps; name the path in the reply. Supersede by
  `status: superseded`. Distinct from the `update_intent` chip (in-turn
  progress), session memory (recall pointers), `.ogcode/notes/` (NoteAgent
  pages), and repo-root `plans/` (human-authored).
- **`memory_recall`** answers from THIS conversation's per-turn summaries;
  **`project_memory_recall`** from the whole project's past sessions — both are
  read-only sub-agent delegations over `.ogcode/memory/`, registered
  server-side only and only when turn memory is on. Holders: build and `task`
  subagents hold both; the NoteAgent holds `project_memory_recall` only (its
  own session has no earlier turns); the recall agent itself holds only
  `memory_map`/`file_map`/`read`. The CLI registers neither.
- **`schedule {op: create|list|cancel}`** arms a one-shot reminder from a
  self-contained `note` plus exactly one of `delaySeconds` (≤366 days) or
  `fireAt` (RFC3339, strictly future). It never starts a turn: if idle, the
  note arrives at the next turn start; rows survive restarts (at-least-once).
  Build agent only. Lazy on the wire.
- **`OGCODE_SEARCH_ENABLED=false`** removes `web_search`, `fetch_page` AND
  `deep_search` (the env wins over the Settings toggle either direction);
  suppressing only `deep_search` takes a prompt clause. `deep_search` answers
  are day-cached per query+model+provider — repeat calls in a day are free
  unless `fresh=true`.
- **Delegation:** `teammate {op: spawn|wait|stop|status}` spawns another build
  agent in the same directory (no depth or count limit; a `wait` timeout
  means still running; `stop` cascades). `task {prompt, background?,
  complexity?, workload?}` delegates a read-only investigation to a subagent —
  synchronous by default; `background:true` returns a handle and delivers the
  answer as a completion report. Subagents cannot edit, run bash, or spawn
  further subagents. `board {op: roster|post|read}` draws the agent tree and
  exchanges ≤4 KB posts (topics: general/contract/handoff/blocked…); a post
  reaches a running peer at its next step, never interrupts, and grants no
  permission. A child reports by finishing — its last message is the result.
  All three are build-agent only.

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
writes at runtime. Never hand-edit the databases. File configuration is
`ogcode.json` and `~/.config/ogcode/config.json`; DB-stored configuration
(provider credentials the Models page writes, permission grants, model
preferences, `ui_prefs`) lives in `~/.ogcode/config.db`, and tunnel identity
in `~/.ogcode/tunnel/state.json`. `~/.ogcode/skills/` is also read as a
machine-wide skill root.

In `.ogcode/`: the session database `ogcode.db` (the transcript —
`message` rows with metadata, content in `part.data` — plus the
document index, timers, notes, board, file-change and memory/search tables;
both databases receive the full migration set, so which file holds a table
follows the handle the code opens, not the table's existence), per-turn
memory under `.ogcode/memory/` and per-session memory under
`.ogcode/memory/sessions/`, the tool-call audit CSV above, the server lock
(`server.lock`), notes mirrored to `notes/`, git worktrees
(`worktrees/`), plan specs (`specs/`), plan documents (`plans/`), agent-kept
harnesses (`scripts/`), and the browser pair token
(`browser-pair-token`, 0600). Old plan archives under `archives/` are
no longer written.

In `~/.ogcode/`: `config.db` (machine-wide — permission grants
and the default mode, model preference rows, provider credentials the Models
page writes, search settings, the usage ledger, and the `ui_prefs`
singleton), `ports.json` (the port a project's server keeps across
restarts; also read as the hub's and tunnel's project registry),
`mcp-tokens/` (OAuth tokens for remote MCP servers; override
`OGCODE_MCP_TOKEN_DIR`),
`catalog-upstream.json` (the last synced model catalogue — sync can be pointed
at `OGCODE_CATALOG_URL` or disabled with `OGCODE_CATALOG_SYNC=false`), the hub files
(`hub.json`, `hub-key`, `hub.lock`), `logs/` (per-project
log folders plus root-level `hub.log`/`worker.log`/`tunnel.log`/
`nativehost.log`; `OGCODE_LOG_DIR` overrides the root, and per-project folders
with no write in `OGCODE_LOG_PROJECT_MAX_AGE_DAYS` days — default 90, 0 = never
prune — are deleted), `repos/`, `worker-id` / `worker-cred`,
`skills/` (a machine-wide skill root), `browser.md` (site learnings
shared across projects), install markers (`install-id`,
`install-reported`), the tunnel state in `tunnel/` (see the tunnel
section), `ogx-app-secret` (an operator-supplied 600 file read at build time —
`OGX_APP_SECRET=$(tr -d '\n' < ~/.ogcode/ogx-app-secret) make install` — and
baked in via `-ldflags`; the binary itself never reads the file), and
`cache/skills`.

Other env switches users actually set: a step-check reminder every
`OGCODE_STEP_REMINDER_INTERVAL` steps (default 100, clamped 10–10000);
read-pressure nudges (`OGCODE_READ_PRESSURE_THRESHOLD_TOKENS`,
`OGCODE_RESEND_COST_WINDOW_MULTIPLE`); search cache kill switch and TTLs
(`OGCODE_SEARCH_CACHE=off`, `OGCODE_SEARCH_CACHE_{SEARCH,PAGE,ANSWER}_TTL`,
`OGCODE_SEARCH_FETCH_TOP_K`, `OGCODE_SEARCH_PAGE_CHARS`); machine-wide
provider concurrency (`OGCODE_PROVIDER_MAX_CONCURRENT`, still wins over the
Settings field); and the log/privacy knobs (`OGCODE_LOG_LEVEL`/`FORMAT`/
`CONSOLE`/`MAX_SIZE_MB`/`MAX_FILES`/`COMPRESS`, `OGCODE_POSTHOG_LOGS=off` to
stop log shipping, `DO_NOT_TRACK=1`).

## The web UI — where everything lives

The UI is served by the same ogcode process that runs the agent — a bare `ogcode`
or `ogcode serve` starts it and the browser points at that port, so there is no
separate dashboard to launch.

### Getting around

- The left sidebar is a brand header, then pinned `Search sessions` (a click
  opens ⌘K) + `New session`, then one scroll column: a `Workspace` heading
  with links `Wiki`, `Source`, `Device` (flag-gated, below), `Agents`, and
  `Artifacts` (the preview page) — then the zoned session list (Working /
  Pinned / Today / …). Each session row carries a status dot while its task
  is running or failed, pin, rename, and delete actions; a row with spawned
  teammates carries a live/finished count chip that unfolds the team tree
  beneath it, and a member row opens that member's session. The footer holds
  `Settings`, the workspace path, and a connection dot.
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
  The composer also browses this session's sent prompts with ↑/↓, shell-style
  from the transcript (the draft is restored past the newest; the footer
  hints `↑↓ history` while any exist); paste or drop images anywhere on the
  composer; Esc stops a running turn.
- A permission prompt sits at the top of the composer and blocks the turn until
  answered; `ask_user` questions render in the stream. A teammate's
  permission prompt is mirrored into your composer and its question as a
  dialog, so answer it where you see it.
- Every real tool call renders as an expandable card: click the header to open
  its input and output. Cards start collapsed, running ones included. A few
  agent-housekeeping rows (`codebase_map`, `file_map`,
  `compact_context`, `update_intent`, `deep_search`, `create_note`) render as
  plain, non-expanding rows on purpose; consecutive `teammate` calls
  collapse into one flat pane, and with Compact turns on (Settings → General,
  on by default) each turn folds into one row — plan spine, one activity line,
  final answer, changed-files footer — and the header intent pill hides, so
  the plan reads in the spine instead.
- In the session header: the intent pill (hidden in compact mode), a context
  meter, the token pill (its leading figure is effective tokens —
  input + cache write + output, cache reads excluded; the hover breakdown
  shows the all-in total; teammates and utility included), and the server
  Resource pill (dropped on phones). Running `task` sub-agents show as a pill
  dock in the composer's top-right corner, elapsed ticking, capped at five
  plus a `+N more` chip.

### Other pages

- `/` — home: a prompt box with suggestion chips and an activity
  heatmap; recent sessions live in the sidebar alongside.
- `/agents` — the agent board: every agent in the project, drawn as a
  family tree, with running, idle, done, stopped, and stale states, plus a
  board Posts panel below the graph.
- `/preview` — Artifacts: two tabs (named by `?tab=`, each with its own
  search). `Files` lists everything under this project's `public/` as rows —
  renderable files open `/public/<path>` in a new tab, the rest download.
  `Live previews` is one quiet row per published loopback port
  (agent-announced, or added by hand on the page): a status dot and words
  (`Listening` / `Not reachable` / `Not published`), an always-visible `Open`
  in a new tab, and a `Preview` button to publish an unpublished row.
  Nothing is iframed. A direct hit on an unpublished preview host answers 403
  until published.
- `/wiki` — the read-only Wiki reader: a searchable, resizable library panel
  (it folds to an icon rail) of markdown pages under `.ogcode/notes/`,
  written by the NoteAgent, with an "On this page" outline rail and Copy.
  There is no New page or Open-in-Notes here — manual notes live on `/notes`.
- `/notes` is a card list with search and New Note; `/notes/:id` edits a
  note with version history, export, and delete. Neither has a sidebar link
  — the sidebar entry is `Wiki`.
- `/docindex` — the Source page: a workspace file tree and viewer for any
  file, with a git changes/diff panel; indexed documents (PDF, DOCX,
  spreadsheets) carry per-page topic labels, plus manual index runs and
  scoping.
- `/device` — the scrcpy Android screen + input mirror (device picker,
  player fallback chain); the agent's adb hands work regardless of this panel.
- `/session/:id`, `/notes`, `/notes/:id`, `/wiki`, `/docindex`, `/agents`,
  `/preview`, `/onboarding` (first-run), and `/settings/*` are the routes;
  legacy `/preview/<port>` normalises to `/preview?port=<port>` and `/skills`
  redirects to `/settings/skills`. Bare `/about` 404s — the About page is
  `/settings/about`.
- `/device` is the only flag-gated route, behind PostHog `device-panel` —
  resolved server-side and shipped to the UI as `devicePanelEnabled` in
  `/api/config` (live over SSE); when off, the sidebar link, the route, and
  the scrcpy APIs are all withheld (404). Notes and the Wiki have no gate.

### Settings (/settings)

- **General**: workspace info; appearance (theme mode light / dark / system
  saved for the whole machine, accent color saved per project, plus a
  Compact turns toggle); background-task, image-analysis, and audio model
  picks — **General → Audio** is the `analyze_audio` engine (Auto / Native
  audio model / Speech-to-text) plus dedicated Audio and Transcription model
  rows, saved together in one all-or-nothing save; concurrent provider
  requests; project-index settings; the Model catalogue
  card for the shared upstream model list with a `Sync now` button;
  model hotkeys; and keyboard shortcuts.
- **Models**: one tab per provider — `anthropic`, `openai`, `openrouter`,
  `ollama`, `xai`, `opencode-go`, `opencode-zen`, an `OGX` tab (no
  credential form, but Connect / Dashboard / Disconnect and per-model
  toggles are live), and one tab per custom vendor endpoint (the strip's
  `+` adds one from a preset chip or a custom OpenAI-compatible URL; a vendor
  tab is removable from its own tab). Each provider card holds its API key
  and, where the protocol has one, its base URL, written to
  `~/.ogcode/config.db`, not `ogcode.json`. Each configurable tab also
  carries a per-provider **Max concurrency** row (blank = the machine-wide
  budget). OpenCode Go/Zen share one Console key and banner their billing
  lane. Every model row's metadata is editable: context window,
  max output tokens, input / output price, cache read / write price,
  Takes images and Takes audio input flags, reasoning-effort levels, a
  default level, and the field efforts are sent in. A user-entered context
  window is authoritative over anything fetched, and a saved price overrides
  the provider's figure; blank fields are omitted, never stored as zero.
- **Voice**: spoken turn completion, with text-to-speech settings — the
  toggle speaks a short turn summary on completion (stored in this browser
  only); the engine is Browser voice or an `/audio/speech` Endpoint
  (Ollama/OpenAI/ElevenLabs presets; base URL, model, voice, key), with
  Save & test.
- **Search**: picks the search backend and its key for the web tools, plus
  the web-cache group; saving replaces the whole config — provider, key,
  browser-engine, and web-cache toggle/TTL changes apply live, but the
  enable toggle and the native fetch knobs need a server restart (the
  response's `restartRequired`/`restartFields` names them, and the page
  banners it). Tabs `Native` / `Tavily`; Native's Advanced holds
  pages-to-extract, characters-per-page, and which engine leads (HTTP,
  Safari on macOS, Chrome/Edge on Windows). The Web cache group adds its
  toggle, three TTLs, a `Cached now` stats line (entries · size · hit rate),
  and Clear cache.
- **Usage**: token spend and billing by day (Today / 7d / 30d / All),
  scoped to this project or all projects, split billed vs plan-covered,
  with per-model and per-project rows.
- **Skills**: every discovered skill grouped by source (Project / Config /
  Global / Remote / Built-in) with its description and an enable/disable
  switch — a disabled skill dims and stops reaching the agent; a project
  skill shadows a same-named one. Skills are files, so adding one means
  writing a SKILL.md, not using this page.
- **MCP Servers**: which declared servers connected and how many tools each
  exposes, with an enable/disable toggle that writes the `disabled` flag
  to the project `ogcode.json` and takes effect immediately (disabling
  disconnects and drops its tools, re-enabling reconnects). Adding or
  editing a definition is still done in that file.
- **About**: version, build, and links.

## The CLI

A bare `ogcode` runs `serve`. Persistent flags on the root command
(`--ollama-url`, `--ollama-key`, `--preview-domain`) apply to every
subcommand and are exported as env overrides in `PersistentPreRun` after
`ogcode.json` is applied; only `--port`/`-p` is local (registered on bare
`ogcode` and on `serve`).

- `ogcode [serve] [-p|--port N]` — start the server (see below).
- `ogcode run [prompt]` — one-shot headless agent: `--agent`/`-a`
  (`build` default; `build|note|index|subagent|memory-recall`, unknown →
  `build`), `--output-format`/`-o` (`text` default, or `json`),
  `--max-turns` (default 0 = no limit; a literal 0 in code means the
  1000-step default), `--model`, `--effort`
  (`none|on|minimal|low|medium|high|xhigh|max`; a level the model does not
  take runs at its default). The prompt is the positional args joined with
  spaces plus any piped stdin appended (error if both empty). Text mode
  prints only the answer to stdout and a `turns=… finish=… cost=…` summary
  to stderr; `--output-format json` prints one document
  (`{result, session_id, model?, num_turns, finish?, tokens:{…}, cost_usd}`,
  `cost_usd: null` when unpriced). It holds `.ogcode/server.lock`, so it
  refuses to open the project database under a live server (or another
  one-shot command), naming the holding pid.
- `ogcode index [--model]` — build the document index for this workspace;
  holds the same lock.
- `ogcode version` — prints `ogcode <ver> (<goos>/<goarch>)`, commit, built
  date, and Go version (no `--version` flag).
- `ogcode check-updates` — queries the GitHub latest release, prints
  current/latest/published/install-command/release URL+notes, and exits 1
  when an update is available; on lookup failure it still prints the current
  version info before erroring.
- `ogcode completion <shell>` — the cobra-generated shell completion script.
- `ogcode worker` — run this ogcode as a long-lived remote worker for the
  separate control plane (no subcommands, no inbound port of its own):
  `--master <url>` (required), `--name` (default hostname), `--workspace`
  (repeatable; default cwd), `--repo-root` (default `~/.ogcode/repos`),
  `--pairing-secret-file` (else `$OGCODE_PAIRING_SECRET`; required either
  way, read from env/file so it never appears in argv), `--master-ca <PEM>`,
  `--insecure` (skip master TLS verification, development only).
- `ogcode native-host` — the Chrome/Firefox native-messaging host
  (`com.ogcode`) on stdin/stdout, normally launched by the browser itself;
  browser-launch argv forms are routed straight to the host before cobra, so
  a Firefox launch is not an unknown-command error. Human subcommands:
  `ogcode native-host install [--extension-id <id>]…` (repeatable; also
  satisfiable by shipping `browser-extension/` in the project or
  `$OGCODE_EXTENSION_IDS`) and `ogcode native-host uninstall`. `serve`
  auto-registers the manifest at boot (warn-only, skipped by a falsey
  `OGCODE_NATIVE_HOST_INSTALL`) when the project entitles an extension id.

### The browser hub — `ogcode hub`

The hub multiplexes the browser bridge for every project behind one loopback
port and one permanent key, so the ogweb extension connects once per browser
instead of pairing per project. `ogcode hub` (or `ogcode hub run`) runs it in
the foreground: `--port` (default 7800; when busy the default walks up to 10
ports, 7800–7809, and records the bound port in `~/.ogcode/hub.json`; an
explicit non-default `--port` is taken as given) and `--quiet`.

- `ogcode hub status` — the hub port and one row per project.
- `ogcode hub stop` — ask a running hub to shut down. Recovery for a hub
  started before a rebuild (it keeps answering health probes with the old
  binary/origin allowlist, so auto-start never replaces it): `ogcode hub
  stop`, then one native-host `{"type":"hub"}` request respawns the current
  binary on the same port+key.
- `ogcode hub rotate-key` — needs a running hub: mints a new permanent key
  in `~/.ogcode/hub-key` (0600), persists it, and closes every extension
  socket so extensions re-pair once with the new key.
- `ogcode hub key` — prints only the key path; `--show` prints the secret.
- `ogcode hub logs [--lines N]` — tails `~/.ogcode/logs/hub.log` (default 50).
- `ogcode hub install` / `uninstall` — write/remove the login service only
  (`~/Library/LaunchAgents/com.ogcode.hub.plist` with `RunAtLoad`+`KeepAlive`,
  or `~/.config/systemd/user/ogcode-hub.service` with `Restart=always`) and
  print the load/unload command; they do not load or start it. darwin/linux
  only.

The hub holds **one socket per browser** (keyed by extension `Origin`, so
Chrome and Firefox coexist; a same-origin reconnect replaces its own
predecessor) — not one socket per machine. It auto-starts best-effort on
`ogcode serve` and on a native-host `{"type":"hub"}` request (spawning
`<exe> hub --quiet`, stdout/stderr → `~/.ogcode/logs/hub.log`). State lives in
`~/.ogcode/hub.json` (`{port,key}`), `~/.ogcode/hub-key`, and `~/.ogcode/hub.lock`.
The takeover set it carries is 20 `browser_*` tools (`browser_status` rides
every build turn; the other 19 arrive whole only when the matcher names
`browser-takeover` or the agent loads that skill; build agent only, server
only — the CLI registers none) plus `cta_enumerate`, one measure-only snapshot
of the LIVE tab that never clicks. ogweb 2.0 is hub-only: an older app leaves
the panel at "hub unavailable".

## The server behind the UI

One ogcode server serves one project directory; a bare `ogcode` runs
`serve`. It re-uses the port recorded in `~/.ogcode/ports.json`, so
a project keeps its address across restarts. An explicit `--port`/`-p`
(default 9595) overwrites that record with the *requested* port before bind;
if that port (or a remembered one) is busy the bind walks up to 50 attempts
for that run without rewriting the record to the walked-to port — except that
a brand-new project (no `ports.json` entry) is placed by `SuggestStart`, the
first port ≥ the `--port` base that no other project has claimed, and records
the port it actually bound.

An advisory lock on `.ogcode/server.lock` keeps two from running on the same
directory (non-blocking exclusive `flock` on Unix, `LockFileEx` on Windows;
the server's lockfile additionally records `port N` — one-shot commands write
only `pid N` — and the file is left behind on exit holding informational
pid/port lines; a free port does not mean the old process is dead until it has
actually exited). The same lock is taken by one-shot `ogcode run` and
`ogcode index`, so they refuse to open the project database under a live
server (or each other), naming the holding pid. `GET /api/config`
answering 200 confirms the HTTP server is up (the hub probes
`/api/hub/health`, the worker a raw TCP connect-and-close dial).

A machine-wide hub daemon (state in `~/.ogcode/hub.json`) sits beside
the per-project servers: it multiplexes the browser bridge for every project
behind one loopback port (default 7800) and one key, auto-starts
best-effort on `ogcode serve`, and does not replace them. Manage it with
`ogcode hub status|stop|rotate-key|logs|key|install|uninstall` (see "The
browser hub" above).

Anything placed in the workspace's `public/` directory is served by the same
server at `/public/<file>` — a built site, a report, a chart, a download,
with `nosniff` and a sandboxing `Content-Security-Policy`. Files meant for
the user's browser go there. HEAD is mapped explicitly (chi does not
auto-map it), `public/` is created eagerly at startup, `?download=1` forces
`Content-Disposition: attachment`, and `GET /api/public/files[?directory=]`
lists the tree recursively for the Artifacts page (dotfiles and
escaping symlinks skipped, per-file `renderable`).

## The tunnel — a stable public URL per project

`ogcode tunnel` gives every project a stable public URL,
`https://<slug>.<domain>/`, routing to that project's recorded
`localhost:<port>` — distinct from the loopback preview URLs above, and
only answering once the project's server port is recorded in
`~/.ogcode/ports.json`. One named tunnel serves a whole machine/domain;
slugs fold the directory basename to lowercase `[a-z0-9-]`: each run of
other characters collapses to a single `-`, edge `-`s are trimmed, the
result is truncated to 40 chars (then re-trimmed), and an empty result
becomes `project`. Allocations are keyed by canonical project dir and store
the full hostname minted at first sight, so a later domain change does not
move existing projects — they keep their original hostname forever; only
new projects mint under the new domain. First claim wins, collisions get
`-2`, `-3`…, never renumbered. A hostname with no recorded port is excluded
from `config.yml` and answers the catchall 404; once a port is recorded it
routes to `localhost:<port>` and answers 502 while that server is down or
on a different port. One-time setup, in order:

1. `ogcode tunnel install [--version <tag>] [--force]` — downloads the
   official `cloudflared` for this OS/arch (macOS/Linux/Windows) into
   `~/.ogcode/tunnel/bin/`, verifying it against the SHA-256 the GitHub
   releases API publishes for the asset (refused on mismatch; a download
   with no published digest proceeds unverified, with a note). A system
   `cloudflared` on PATH always wins over the managed copy (resolution:
   `$OGCODE_CLOUDFLARED` → PATH → managed; a set-but-missing
   `$OGCODE_CLOUDFLARED` errors and does not fall through);
   `ogcode tunnel status` shows which binary resolved (kind + version).
   Install still downloads the managed copy even when a system binary
   exists (it stays unused) unless one is already there; `--force`
   re-downloads. Manual alternatives if the download fails:
   `brew install cloudflared` · `winget install Cloudflare.cloudflared` ·
   `apt install cloudflared`.
2. `ogcode tunnel login` — browser sign-in; installs
   `~/.cloudflared/cert.pem` for the domain picked in the browser.
3. `ogcode tunnel init --domain <domain> [--tunnel-id <id>] [--name ogcode]
   [--credentials <path>]` — creates/adopts the tunnel (adoption is by exact
   name: `ogcode` never matches `ogcode-dev`), allocates this project's
   hostname, writes the config, and best-effort routes DNS: on failure it
   warns, prints the manual `cloudflared tunnel route dns <id> <host>`
   command, and still finishes setup. Settings are saved *before* the
   credentials file is checked (default `~/.cloudflared/<tunnel-id>.json`),
   so a missing-credentials failure still leaves `state.json` written and
   `ogcode tunnel status` explains what is missing. The domain must be a
   bare DNS name (no scheme/port/path/IP, validated on save). Domain/id
   sources, highest first: flag (`--domain`/`--tunnel-id`) →
   `$OGCODE_TUNNEL_DOMAIN`/`$OGCODE_TUNNEL_ID` →
   `tunnelDomain`/`tunnelId` in `ogcode.json` → saved settings.
4. `ogcode tunnel access` — prints the Cloudflare Access recipe (step 5
   below); run it before or after `start`.
5. `ogcode tunnel start` — re-renders the config, then spawns cloudflared
   detached in its own process group as
   `cloudflared tunnel --config ~/.ogcode/tunnel/config.yml --metrics 127.0.0.1:20241 run <tunnel-id>`,
   appending stdout/stderr to `~/.ogcode/logs/tunnel.log` and recording
   pid/id/domain/startedAt in `tunnel.state.json` (Ctrl+C in the launching
   terminal does not take it down). It refuses while *anything* answers
   `GET http://127.0.0.1:20241/ready` with 200 — it does not check the
   answering process is yours — and exactly one cloudflared may run per
   tunnel: two fight over connections and the metrics port.

Then: `ogcode tunnel url [dir]` prints the project's URL (allocating and
persisting it to `hosts.json` if needed) but does not write `config.yml` or
route DNS — a never-served project gets a stderr warning to run `ogcode
serve` once, and the host stays out of the config until `init`/`start`/
`sync`. `ogcode tunnel sync [--route-dns]` re-renders `config.yml` from
allocations *first*; with `--route-dns` it then routes DNS for every entry
with a recorded port (the first routing error aborts before any restart,
though the config is already rewritten); only if a cloudflared was
answering `:20241/ready` does it restart it — by stopping the recorded PID
and spawning detached — otherwise it leaves the tunnel stopped.
`ogcode tunnel stop` SIGTERMs the recorded process *group* and removes
`tunnel.state.json`; with no record it is a no-op ("not running"), even if a
foreign cloudflared is answering. `ogcode tunnel list` shows allocations;
`ogcode tunnel logs [--lines N]` tails `~/.ogcode/logs/tunnel.log` (default
50); bare `ogcode tunnel` is status (domain, tunnel id/name, running probe,
resolved binary, recorded PID, missing-credentials note, and a
HOSTNAME/PORT/DIR table where `—` means no recorded port);
`ogcode tunnel access` prints the wildcard Cloudflare Access recipe. A
public hostname is a public shell: put one wildcard Access app
(`*.<domain>`) in front. Machine-local state in `~/.ogcode/tunnel/`:
`state.json` (settings), `hosts.json` (allocations),
`tunnel.state.json` (running record), `config.yml` (generated config),
`bin/` (managed binary). There is no boot-persistence command; point
launchd/systemd at `cloudflared tunnel --config ~/.ogcode/tunnel/config.yml --metrics 127.0.0.1:20241 run <tunnel-id>`
(mirroring what `start` spawns), ensuring only one cloudflared ever runs
per tunnel.

### Tunnel traps (measured on a live machine)

- **`serve` records the port but does NOT re-sync the tunnel.** After a port
  change `config.yml` is stale (502, or routing to the old port) until
  `ogcode tunnel sync` plus a daemon restart. If sync fails
  `stop cloudflared (pid …): no such process`, its recorded PID is a dead
  predecessor (e.g. of a launchd daemon) — but sync has *already rewritten
  `config.yml`* by then; finish with
  `launchctl kickstart -k gui/$(id -u)/org.ogcode.cloudflared-tunnel` and
  verify `https://<host>/api/config` returns 200.
- **A machine may already run cloudflared under launchd**
  (`org.ogcode.cloudflared-tunnel`, `KeepAlive`, respawns in ~1s, binds
  `:20241`): killing its PID does nothing, and `ogcode tunnel stop`/`start`
  do not control it. Repoint that plist's `--config` at
  `~/.ogcode/tunnel/config.yml` and `launchctl bootout`/`bootstrap` it (the
  plist must parse — regenerate it with plistlib or bootstrap fails with
  exit 5); or restart it with `launchctl kickstart -k`.
- **DNS routing** needs a domain whose nameservers are on Cloudflare.
  `route dns` authenticates with `~/.cloudflared/cert.pem` (from
  `ogcode tunnel login`); Cloudflare error code 10000 means that origin
  cert is stale/invalid — re-run `ogcode tunnel login`, or route DNS
  headlessly with an API token holding zone DNS-edit rights: create the
  CNAME `<hostname>` → `<tunnel-id>.cfargotunnel.com` (proxied), or run
  `CLOUDFLARE_API_TOKEN=… ogcode tunnel sync --route-dns`. HTTPS tunnelling
  itself never needs the token.
- **Access must be enabled on the account first** (dashboard → Access →
  Enable Access) — the API cannot enable it; attempting app creation before
  that fails with API 9999 `access.api.error.not_enabled`. `ogcode tunnel
  access` prints the steps for ONE wildcard Access application
  (`*.<domain>`, name `ogcode`, path blank, an Allow policy for your
  email/IdP group); ogcode's own auth still applies behind it.

## Where else ogcode ships its knowledge

Built-in skills cover topics this one does not: `update-ogcode` for
updating ogcode and its install channels, `browser-takeover` for driving
the user's real browser, `mobile-emulator-control` for driving the Android
Emulator (adb) and the iOS Simulator (simctl + idb) from the command line.
A project that writes its own skill with the same name replaces any
built-in, so these names can also be pointed at custom text.

For hosted multi-user setups ogcode splits into a control plane (accounts,
placement, Incus workers — the separate nested module `controlplane/`, see
`controlplane/docs/deploy.md`) and workers: `ogcode worker --master <url>
--workspace <dir>` with the pairing secret from `$OGCODE_PAIRING_SECRET`
(or `--pairing-secret-file`). Local single-project use needs neither.

This is a built-in skill. It ships no files — everything it has to say is above.
