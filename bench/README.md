# Terminal-Bench pilots (Harbor)

Harbor runs Terminal-Bench tasks in Docker. This directory holds the adapter for
an agent Harbor does not ship (ogcode); opencode is a built-in Harbor agent.

## One-time setup (verified 2026-12-18)

- Harbor 0.29.0: `brew install uv && uv tool install harbor`; put `~/.local/bin`
  on `PATH`.
- Dataset: from a directory under `$HOME`, `harbor download
  terminal-bench/terminal-bench-2-1` writes 89 tasks to
  `~/.cache/harbor-datasets/terminal-bench-2-1`.
- Docker runtime: this host runs Colima with `vmType: vz` and Rosetta **not
  available** (Rosetta 2 is not installed on the macOS host: no `oahd`, no
  `softwareupdate`; `rosetta: true` is silently skipped and amd64 runs under
  QEMU). QEMU is unusable here: opencode's node/npm install did not finish in
  20 minutes and Go binaries risk GC corruption. Use **`--force-build`** instead:
  every task Dockerfile builds from multi-arch bases, so Harbor builds a native
  arm64 image in ~1–3 min per task. Verified 2026-12-18 with `--install-only`:
  ogcode 0.67.0 and Harbor's opencode agent both install and report a version
  on the native images (opencode setup takes ~4–5 min: nvm 22 + npm).
- Task build caveat: `fix-git`'s `setup.sh` clones
  `github.com/TheMikeMerrill/personal-site`, which no longer exists, so
  `--force-build` fails for it (its prebuilt amd64 image still works for
  ogcode). For the pilot, replace `fix-git` with `cancel-async-tasks`
  (self-contained, hard, software-engineering).
- Meta Model API key lives in `~/.ogcode/config.db` (`provider_config.api_key`
  where `provider_id='custom-api-meta-ai'`). Never print it:

  ```sh
  META_API_KEY=$(python3 -c "import sqlite3; print(sqlite3.connect('file:$HOME/.ogcode/config.db?mode=ro',uri=True).execute(\"SELECT api_key FROM provider_config WHERE provider_id='custom-api-meta-ai'\").fetchone()[0])")
  ```

## 10-task pilot (Terminal-Bench 2.1)

Tasks: `cancel-async-tasks` (proposed replacement for `fix-git`),
`git-multibranch`, `overfull-hbox`, `regex-log`, `log-summary-date-ranges`,
`sqlite-db-truncate`, `db-wal-recovery`, `configure-git-webserver`,
`openssl-selfsigned-cert`, `break-filter-js-from-html`.

```sh
DS="$HOME/.cache/harbor-datasets/terminal-bench-2-1"
PICK="-i cancel-async-tasks -i git-multibranch -i overfull-hbox -i regex-log -i log-summary-date-ranges -i sqlite-db-truncate -i db-wal-recovery -i configure-git-webserver -i openssl-selfsigned-cert -i break-filter-js-from-html"
```

Both arms need `--force-build` on this host (native arm64 images). Build the
images once with an `--install-only` run before paying for model calls.

Both arms meter their timed agent run through `benchmark/benchlib/wireproxy.py`
(see "Wire-proxy measurement" below); `OGCODE_HARBOR_WIRE=off` in the
environment turns the recorder off and runs direct.

### ogcode arm (custom adapter)

```sh
export OPENAI_API_KEY="$META_API_KEY" OPENAI_BASE_URL=https://api.meta.ai/v1
PYTHONPATH=bench harbor run -p "$DS" $PICK \
  --agent harbor_ogcode:OgCode --model openai/muse-ember-1.1 --force-build \
  --n-concurrent 2 -o "$HOME/.cache/harbor-jobs" --job-name tb-wire-ogcode
```

The adapter's `--effort medium` only reaches the wire on a binary that includes the
2026-12-17 fix `248cef1` (released v0.67.0 predates it → wire rows show `effort: null`).
To run a binary built from HEAD without releasing: build `prebuilt/ogcode_linux_arm64/ogcode`
with the release.yml zig command, tar `ogcode` as `ogcode_0.67.0_linux_arm64.tar.gz`, serve it on
the host, and add `--ak binary_url=http://127.0.0.1:<port>/ogcode_0.67.0_linux_arm64.tar.gz`
(loopback is rewritten to `host.docker.internal`). Matched-effort result (`tb-wire-ogcode-medium`,
2026-12-18): 10/10 solved, wire $0.0733 vs opencode $0.0626.

### opencode arm (custom adapter: built-in agent + wire proxy)

```sh
export META_API_KEY=...
PYTHONPATH=bench harbor run -p "$DS" $PICK \
  --agent harbor_opencode:OpenCode --model benchmark/muse-ember-1.1 \
  --base-url https://api.meta.ai/v1 --api-key-name META_API_KEY \
  --api-format openai_chat_completions --effort medium \
  --ak 'opencode_config={"provider":{"benchmark":{"models":{"muse-ember-1.1":{"name":"muse-ember-1.1","variants":{"medium":{"reasoningEffort":"medium"}}}}}}}' \
  --force-build --agent-setup-timeout-multiplier 2 \
  --n-concurrent 2 -o "$HOME/.cache/harbor-jobs" --job-name tb-wire-opencode
```

`harbor_opencode:OpenCode` subclasses Harbor's built-in `opencode` adapter and
changes only the base URL during the timed run (swapped for the trial's wire
proxy); install, config overlay, CLI flags and trajectory parsing are the
stock adapter's. The `--base-url` given here is the proxy's upstream.

Do not use `--model openai/muse-ember-1.1` for the opencode arm: Harbor writes
the provider block under the built-in `openai` id, which opencode 1.19.6 routes
through the Responses API client (`t.responses is not a function`) and the run
dies before any model call. A custom provider id (`benchmark`) plus
`@ai-sdk/openai-compatible` works (same shape as `benchlib`). `--variant medium`
sends `reasoning_effort: null` unless the variant is declared flat under
`models.<id>.variants` with `reasoningEffort`, which is what the `--ak
opencode_config=...` overlay does (verified against opencode 1.19.6 on a
capturing proxy). The first attempt with the `openai` id is kept at
`~/.cache/harbor-jobs/tb-pilot-opencode-failed-provider/`.

Pilot result (2026-12-18, `tb-pilot-ogcode` / `tb-pilot-opencode`): both arms 10/10
solved; ogcode $0.0726, opencode $0.0400 (indexing excluded); 0 exceptions for ogcode,
7 opencode trials end with `NonZeroAgentExitCodeError` — a node `EPIPE` teardown on
stdout after the final answer (reward 1.0, `reward_valid: true`, no error events in
`opencode.txt`), not a failed trial. See `HISTORY.md`.

## Wire-proxy measurement

Every trial starts its own `benchlib.wireproxy.WireProxy` on the host when the
timed agent run begins (`bench/harbor_wire.py`), after `configure()`'s index
build, so setup spend stays out of the wire log. The listener stays on host
loopback; the container dials it through `host.docker.internal:<port>`
(verified 2026-12-18 from a Docker container under Colima to a 127.0.0.1
listener). Rows land in `<trial>/agent/wire.jsonl` and the stop summary in
`<trial>/agent/wire.summary.json`.

- ogcode: the proxy URL replaces `OPENAI_BASE_URL` (or `ANTHROPIC_BASE_URL` /
  `OLLAMA_BASE_URL`) in the container env for the run; the openrouter slot has
  no base-URL env var, so it runs direct with a warning.
- opencode: `harbor_opencode:OpenCode` swaps the config's provider `baseURL` to
  the proxy for the run and restores the real one after.
- `OGCODE_HARBOR_WIRE=off` disables the recorder for both adapters.
- `.ogcode/scripts/harbor_cost.py` reports the provider-reported wire counts in
  `w-in` / `w-cache` / `w-out` / `wire $` beside the agent-reported columns.
- Zero-spend check of the wiring (includes the container→host proxy hop):
  `~/.local/share/uv/tools/harbor/bin/python .ogcode/scripts/check-harbor-wire.py`.

## Prep checks that spend no model tokens

- `--print-config` — resolved job config (tasks, agent, model).
- `--dry-run` — preflight and task metadata; nothing is run.
- `--install-only` — pull the task image and install the agent, then exit. Export
  `OGCODE_HARBOR_PREINDEX=off` first so the ogcode arm's `configure()` index build
  does not spend model tokens during prep.

## Adapter notes (`harbor_ogcode.py`)

- Runs `ogcode run --yes --output-format json --model <bare>
  --max-turns 250 --agent build --effort medium -- <prompt>` inside `/app`.
- Container env pins (same headless posture as `benchmark/benchlib`):
  `OGCODE_SKILLS_ENABLED=off`, `OGCODE_INTENT_MATCHER=off`,
  `OGCODE_AUTO_INDEX=off`, `OGCODE_TURN_MEMORY=off`, `OGCODE_TURN_SUMMARY=off`.
  Compact context runs in the same default posture as the recorded
  `ollama-quant-policy` benchmark sample: Shazam off, `compact_context` offered
  (`OGCODE_COMPACT_CONTEXT=on`, pinned). Unlike the local rig, Harbor execs pass
  only the adapter's env, so `~/.zshrc`'s `OGCODE_COMPACT_CONTEXT=off` export
  cannot leak into the container. For a Shazam-mode arm (compact_context
  withheld), set `OGCODE_COMPACT_CONTEXT=off` in `_PINNED_ENV`.
- Writes `/app/ogcode.json` denying every skill (`skills.permissions {"*":
  "deny"}`) and disabling MCP.
- Token/cost figures Harbor records are the agent's own report (ogcode's
  `cost_usd` is null for an uncatalogued model). The independent meter is the
  per-trial wire proxy (`wire.jsonl`); the result.json columns in
  `harbor_cost.py` stay as the agent-reported cross-check.
- Reasoning tokens are tracked by `.ogcode/scripts/harbor_cost.py` (`reason`
  column, plus `TOTAL`/`ALL`): ogcode puts `tokens.reasoning` from its JSON
  summary into `agent_result.metadata.reasoning_tokens`; Harbor's built-in
  opencode agent leaves result.json metadata empty and records them per step in
  `agent/trajectory.json` as `steps[].metrics.extra.reasoning_tokens`. Reasoning
  is billed inside output, so it is not priced twice.
- Pre-index (`configure()`, setup phase, before the timed `ogcode run`):
  `ogcode index --model <bare>` in `/app`, log at `/logs/agent/index.log`.
  Same role as `benchmark/benchlib/indexcache`: the timed run reads an
  existing index while `OGCODE_AUTO_INDEX=off` only blocks the post-turn
  refresh (auto-index is post-turn, so without this a one-shot `ogcode run`
  has no index at all and `codebase_map` serves nothing). Setup-phase, so
  outside Harbor's `agent_execution` timing; its model spend is not in
  ogcode's JSON summary and Harbor does not report it. A failed index build
  fails setup. Skip it with `OGCODE_HARBOR_PREINDEX=off` (use this on
  `--install-only` / `--dry-run` prep checks so they stay zero-token).
- Index reuse: indexing is a setup step, so its spend is excluded from every
  figure in `.ogcode/scripts/harbor_cost.py` (the report prices the agent run
  only). The adapter caches the built index on the host under
  `$OGCODE_HARBOR_INDEX_CACHE` (default `~/.cache/ogcode-harbor/indexes`),
  keyed by a content digest of the `/app` tree + model + ogcode version, as a
  scrubbed copy (index tables only, goose rewound). A later trial on the same
  repository (rerun, retry, another attempt) restores that index instead of
  paying to build it again; `/logs/agent/index.log` then says
  `index: restored N pages from host cache`.
