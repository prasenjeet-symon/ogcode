# ogcode-benchmark

`ogcode-benchmark` is a standalone, dependency-free harness for comparing the
`ogcode` and `opencode` coding agents on one real-repository software-engineering
task, `ollama-quant-policy`. Each attempt starts from a fresh copy of the
fixture, is checked to be failing before the agent starts, runs the agent
non-interactively under a wall-clock timeout, and is verified again after the
agent stops. The harness reports solve rate, wall-clock time, turns, tool calls,
token counts and a dollar cost computed from one shared price table.

Version 1.3.0 ships the single `ollama-quant-policy` task, its recipe and a
bundled sample. It is not a general model-capability leaderboard, and its
results should not be read as one.

## Quick start

Requirements:

- Python 3.10 or newer. The harness uses only the Python standard library.
- `git`.
- The `ogcode` and `opencode` CLIs on `PATH`, or explicit paths passed with
  `--ogcode` and `--opencode`.
- A Go 1.26+ toolchain for the task's verifier (`go test ./create`). The first
  verification downloads the pinned Go modules if the module cache is cold.
- One provider API key. The bundled default config uses `META_API_KEY` (Meta
  Model API, `https://api.meta.ai/v1`, `muse-ember-1.1` at medium effort).

Run from the package root (the `benchmark/` directory in the source tree, or
`ogcode-benchmark/` after unzipping the release archive):

```sh
export META_API_KEY="..."

python3 run_benchmark.py --dry-run
python3 run_benchmark.py
python3 report.py --raw results/ollama-quant-policy/raw.jsonl
```

`--dry-run` validates the plan and prints the effective settings without
network access or model calls. The default run uses the `ollama-quant-policy`
preset: three repetitions of the one task with both agents, six attempts. A
real run spends money. The first run builds the ogcode index for the fixture
once (about 770 pages, ~5–8 minutes); later runs reuse the cache.

The fixture is bundled in the release archive. After a source checkout, if
`tasks/ollama-quant-policy/repo/` is absent, regenerate it once with
`sh tasks/ollama-quant-policy/setup.sh` (needs network access and Go 1.26+).

To see the bundled results without a key or any model calls:

```sh
python3 report.py --raw examples/ollama-quant-policy/raw.jsonl --out /tmp/ollama-quant-policy
```

The report files are written next to `raw.jsonl`. The run writes `raw.jsonl`,
`metadata.json`, `logs/`, `toolcalls/` and internal `.pristine/` fixture
snapshots; `report.py` creates `report.md`, `report.csv` and `summary.json`.

## Provider presets

| Preset | `provider.kind` | Default model | Credential variable |
|---|---|---|---|
| `ollama-quant-policy` (default) | `custom` | `muse-ember-1.1` | `META_API_KEY` |
| `ollama-cloud` | `ollama-cloud` | `glm-5.3-flash` | `OLLAMA_API_KEY` |
| `ollama-cloud-deepseek` | `ollama-cloud` | `deepseek-v4.1-flash` | `OLLAMA_API_KEY` |
| `ollama-cloud-deepseek-priced` | `ollama-cloud` | `deepseek-v4.1-flash` | `OLLAMA_API_KEY` |
| `openrouter` | `openrouter` | `z-ai/glm-4.6` | `OPENROUTER_API_KEY` |
| `openrouter-deepseek` | `openrouter` | `deepseek/deepseek-v4.1-flash` | `OPENROUTER_API_KEY` |
| `anthropic` | `anthropic` | `claude-sonnet-4-5` | `ANTHROPIC_API_KEY` |
| `openai` | `openai` | `gpt-5.1` | `OPENAI_API_KEY` |
| `meta-muse-ember-1.1` | `custom` | `muse-ember-1.1` | `META_API_KEY` |
| `meta-muse-ember-1.1-medium` | `custom` | `muse-ember-1.1` | `META_API_KEY` |
| `custom-openai-compatible` | `custom` | `your-model-id` (template) | `BENCHMARK_API_KEY` (template) |

Presets can be selected by name or by path:

```sh
python3 run_benchmark.py --config openrouter
python3 run_benchmark.py --config configs/custom-openai-compatible.json
python3 run_benchmark.py --list-configs
```

For `ollama-cloud`, `openrouter`, `openai` and `custom`, ogcode is routed
through its OpenAI-compatible slot; opencode uses its built-in provider for the
first-party presets, or a generated OpenAI-compatible config for a custom
endpoint. For `anthropic`, both use the Anthropic API. The harness removes other
provider credentials from the child environment, so an exported key for a
different provider cannot silently change the route. See
[docs/providers.md](docs/providers.md) for the full routing and environment
matrix.

## Commands

All commands are run from the package root.

| Flag | Meaning |
|---|---|
| `--config NAME\|PATH` | Preset name under `configs/` or a JSON config path. Default: `ollama-quant-policy`. |
| `--list-configs` | List bundled presets with their provider kind and model, then exit. |
| `--version` | Print the package version, then exit. |
| `--tasks LIST` | Comma-separated task names or suite labels, or `all`. Default: the config's `run.tasks`. |
| `--agents LIST` | Comma-separated agents from `ogcode,opencode`. Default: the config's `run.agents`. |
| `--reps N` | Repetitions per task and agent. Default: 3 in the `ollama-quant-policy` preset, 5 in the provider presets. |
| `--jobs N` | Agent runs to execute concurrently. Default: 1. |
| `--model ID` | Override the canonical model id and clear per-agent model overrides. |
| `--ogcode-model ID` | Override only the model string passed to ogcode. |
| `--opencode-model ID` | Override only the model string passed to opencode. |
| `--timeout SECONDS` | Wall-clock limit per agent run. Default: 1500 in the task preset, 600 in the provider presets. |
| `--verify-timeout SECONDS` | Limit per verification. Default: 600 in the task preset, 300 in the provider presets. |
| `--index-timeout SECONDS` | Limit for the ogcode index build. Default: 900. |
| `--build-index` | Build the index for every selected task once, store it in the cache, and exit. |
| `--rebuild-index` | Rebuild cached index entries instead of restoring them. |
| `--index-cache DIR` | Index cache directory. Default: `~/.cache/ogcode-benchmark/indexes`. |
| `--out DIR` | Results directory. Default: `run.output_dir` from the config. |
| `--pricing PATH` | Price table JSON. Default: `pricing.json`. |
| `--no-wire-proxy` | Measure tokens from each agent's own report instead of the recording proxy. Only for reproducing rows recorded before the proxy existed. |
| `--ogcode PATH` | ogcode binary or absolute path. Default: `ogcode`. |
| `--opencode PATH` | opencode binary or absolute path. Default: `opencode`. |
| `--keep` | Keep each temporary worktree and record its path in the row. |
| `--dry-run` | Validate and print the plan without spending money. |

Examples:

```sh
# One smoke attempt on both agents.
python3 run_benchmark.py --reps 1 --out results/ollama-quant-policy-smoke

# Build the index once, then run the default three-repetition campaign.
python3 run_benchmark.py --build-index
python3 run_benchmark.py

# Another provider preset on the same task.
python3 run_benchmark.py --config openrouter --reps 1

# Parallel jobs and a separate results directory.
python3 run_benchmark.py --config anthropic --jobs 2 --out results/anthropic-parallel

# Check a custom endpoint's plan without contacting it.
python3 run_benchmark.py --config configs/custom-openai-compatible.json --dry-run
```

`--dry-run` prints the version, resolved config, provider kind and display
name, base URL, whether the key variable is set, routing slots, model, resolved
price and its source, tasks, agents, repetitions, jobs, timeouts, output
directory, agent binaries and the exact commands that would run. It ends with
warnings for a missing key, a missing price or a missing binary, and states
that no model calls were made. It does not check whether a key is valid or an
endpoint is reachable.

`report.py` reads a result directory and regenerates reports:

```sh
python3 report.py --raw results/ollama-quant-policy/raw.jsonl
python3 report.py --raw results/ollama-quant-policy/raw.jsonl --out /tmp/report
python3 report.py --raw results/ollama-quant-policy/raw.jsonl --model my-label
```

`--out` defaults to the directory containing the raw file. The script prints
the Markdown report to stdout and writes `report.md`, `report.csv` and
`summary.json`.

## Serve-mode resource probe

`serve_probe.py` measures the cost of running each server at rest, with no
model calls. It starts `ogcode serve` and `opencode serve` on free loopback
ports, samples the process tree every 100 ms from spawn until the server has
been idle for `--idle-s`, and stops it again.

```sh
python3 serve_probe.py --reps 3 --json results/serve-probe.json \
  --markdown results/serve-probe.md
```

| Flag | Meaning |
|---|---|
| `--reps N` | Cold starts per agent. Default: 3. |
| `--idle-s SECONDS` | Idle window sampled after the server reports ready. Default: 5. |
| `--settle-s SECONDS` | Grace period between readiness and the first steady sample. Default: 2. |
| `--timeout-s SECONDS` | Limit for one server to become ready. Default: 120. |
| `--agents LIST` | Comma-separated agents from `ogcode,opencode`. Default: both. |
| `--ogcode PATH` / `--opencode PATH` | Binary to probe. Default: `ogcode` / `opencode`. |
| `--json PATH` | Write machine-readable results. |
| `--markdown PATH` | Write a Markdown table. |

Readiness is a successful TCP connect to the port the server printed or was
given, so it measures process start plus listener setup, not first request
latency. Each agent runs in a throwaway scratch directory with an isolated
`XDG_CONFIG_HOME` (opencode) or `OGCODE_LOG_DIR` (ogcode), so neither picks up
the user's own configuration. The probe reports median and maximum time to
ready, peak and steady resident set size for the whole process tree, total CPU
consumed, binary size and the peak process count. It makes no model calls and
needs no API key.

## Configuration

A config is a JSON object validated by `benchlib/config.py`. The bundled files
use `"$schema": "../config.schema.json"`; `config.schema.json` is provided for
editor completion and early validation. The loader is authoritative.

```json
{
  "$schema": "../config.schema.json",
  "name": "my-run",
  "description": "Example endpoint and model.",
  "provider": {
    "kind": "custom",
    "base_url": "https://llm.example.com/v1",
    "api_key_env": "MY_LLM_KEY",
    "name": "My endpoint",
    "opencode_provider": "benchmark"
  },
  "model": {
    "id": "my-model",
    "pricing": {
      "input": 0.2,
      "output": 0.8,
      "cache_read": 0.05,
      "cache_write": 0.2
    }
  },
  "agents": {
    "ogcode": {
      "model": "my-model",
      "extra_args": []
    },
    "opencode": {
      "model": "benchmark/my-model",
      "extra_args": []
    }
  },
  "run": {
    "reps": 3,
    "tasks": "all",
    "agents": ["ogcode", "opencode"],
    "jobs": 1,
    "timeout_s": 1500,
    "verify_timeout_s": 600,
    "index_timeout_s": 900,
    "output_dir": "results/my-run"
  }
}
```

Fields:

- `name` is required by the schema and is recorded in metadata and reports.
  If omitted, the loader falls back to the config file stem.
- `description` is informational.
- `provider.kind` is one of `ollama-cloud`, `openrouter`, `anthropic`,
  `openai` or `custom`.
- `provider.base_url` and `provider.api_key_env` are required for `custom`.
  A custom endpoint must use an `http://` or `https://` URL.
- `provider.name` is a display name. `provider.opencode_provider` overrides the
  provider id opencode uses and causes a generated temporary opencode config,
  except for Anthropic, which must keep the `anthropic` provider id.
- `model.id` is the canonical model id used for pricing and metadata.
- `model.pricing` is optional. When present it overrides `pricing.json`;
  `cache_read` and `cache_write` are optional and fall back to the input price.
- `agents.ogcode.model` and `agents.opencode.model` are optional. By default
  ogcode receives the raw `model.id` and opencode receives
  `<opencode_provider>/<model.id>`. `extra_args` are inserted before the task
  prompt.
- `run.reps`, `run.tasks`, `run.agents`, `run.jobs`, `run.timeout_s`,
  `run.verify_timeout_s`, `run.index_timeout_s` and `run.output_dir` appear in
  the example above. `tasks` is `"all"` or a non-empty list of task names.
  Unknown keys are rejected.
- `run.output_dir` is resolved relative to the package root, even when the
  config file lives elsewhere. An absolute path is used as-is. `--out`
  overrides it.
- Five further `run` keys are opt-in and default to the behaviour of every
  recorded sample. `{home}` in their values is the developer's home directory
  (the measured child runs under a throwaway `HOME`).
  - `sandbox`: `"host"` (default) or `"offline"`. Offline runs each agent
    under macOS `sandbox-exec`: no outbound network except loopback, and no
    access to `tasks/`, the results directory or `hidden_paths`. The provider
    stays reachable through the wire proxy, so `wire_proxy` must be on. The
    profile is proved on the machine before the first paid request. Use it
    for a fixture cut from a public repository: with the network up an agent
    can fetch the upstream file and copy the fix.
  - `hidden_paths`: extra directories an offline agent may not touch.
  - `workdir`: run every attempt at this one path (wiped first) instead of a
    random temporary directory. Both agents print the working directory into
    their system prompt, so a random path makes the first request of every
    attempt a provider-cache miss. Needs `jobs` = 1.
  - `agent_env`: extra environment for both agents, for example a prepared
    offline toolchain cache.
  - `ogcode_directive`: the wording of the codebase-map instruction ogcode
    gets. `"tests"` (default) is for a task that names a failing command,
    `"symptom"` for one that only describes a problem, and `"workflow"` spells
    the whole map-first workflow out step by step (descend the codebase map
    until it lists the candidate files, then `file_map` before any read).

The bundled `ollama-quant-policy` preset is the recorded Muse Ember 1.1
medium-effort run: three repetitions, all tasks (the one task), both agents,
one job, a 1500-second run timeout, a 600-second verification timeout and a
900-second index timeout. The provider presets keep five repetitions, all
tasks, both agents, one job, a 600-second run timeout, a 300-second verification
timeout and a 900-second index timeout.

## How the measurement works

- A fresh temporary copy of the task fixture is created for every attempt and
  committed as a throwaway git repository. Runs do not share state.
- The task prompt is the text of `tasks/ollama-quant-policy/task.md`, stripped
  and passed as one argument rather than interpolated into a shell command. It
  states only the failure and the command that must pass: never where to look
  or how to solve it. ogcode's user prompt additionally appends a mandatory
  instruction to explore with its `codebase_map` tool: root call, then
  repeated `subdir` descents subfolder by subfolder until the relevant
  files are pinpointed (the index the harness stages for it); opencode
  has no such tool and receives the task text unchanged.
- The shipped fixture must fail verification before the agent starts. If it
  already passes, the run stops instead of measuring anything.
- The agent runs autonomously with a wall-clock timeout. There is no turn cap.
- The verifier restores every `create/*_test.go` from the fixture commit before
  running `go test -count=1 ./create`, so edits to those tests are discarded. A
  run is solved only when the verifier exits 0 after the agent stops. It prefers
  an offline run (`GOPROXY=off`, `GOTOOLCHAIN=local`) after `setup.sh` has warmed
  the module cache, and downloads the pinned modules once when the cache is
  cold.
- For ogcode, project config denies all skills and disables globally configured
  MCP servers, and the child also runs with `OGCODE_SKILLS_ENABLED=off`, so the
  skill tool itself is not registered (no skill on the wire, no skill listing,
  no skill candidates in the intent matcher), and with
  `OGCODE_INTENT_MATCHER=off`, so the routing completion a stated, described plan
  step would otherwise spend behind `update_intent` is not made at all (the plan
  tool itself stays on the wire, and `skill_mcp_tool_matcher` stays registered as
  the agent's way to ask). A benchmark scores the agent, not
  the four built-in skills that ship inside the binary or the skills installed on
  the machine. opencode runs with a temporary `XDG_CONFIG_HOME` containing an
  empty MCP config. Other provider credentials are scrubbed from both child
  environments.
- For ogcode, the repository index is built once per fixture and kept in the
  index cache. Before each attempt it is restored into the new worktree, so the
  attempt pays a copy instead of a full build; index time is timed separately
  and excluded from the agent's wall-clock time. The measured run also sets
  `OGCODE_AUTO_INDEX=off`, so the post-turn refresh cannot spend time (or
  provider retries) after the answer is finished.
- The timed figure is agent **work** time: it stops when the agent's own output
  shows its task work finished, and provider retry/backoff waits are excluded
  for both agents. A slow or failing provider is not scored as a slow agent.
  Each row keeps the whole wall clock (`process_time_s`) plus
  `provider_retry_s`, `post_work_s` and `timing_notes`, and the report totals
  the exclusions in its Timing exclusions section.
- The cache key covers the fixture content, the model, the provider and its base
  URL, and the ogcode version. `--build-index` fills it before a campaign and
  exits; a plain run reuses it and builds only what is missing. The index labels
  come from a model, so a run on a different model rebuilds rather than borrows
  another model's map. `--rebuild-index` forces a rebuild.
- **Tokens are measured, not self-reported.** Each run gets its own loopback
  recording proxy; the agent is pointed at it by base URL and the proxy
  forwards to the real endpoint. It reads the provider's own `usage` object
  from every response (OpenAI-compatible and Anthropic shapes, streamed or
  not), writes one `wire.jsonl` row per request under the run's log directory,
  and that sum is the row's `tokens_wire`. The agent's own figure is kept as
  `tokens` and never becomes the quoted number. A streamed OpenAI-compatible
  request that omits `stream_options.include_usage` has it added, so usage is
  not lost. If a provider reports no usage at all the row is flagged
  `wire_status: no_usage` instead of silently borrowing the agent's count.
- **Dollars are central pricing of the measured tokens**: every row's cost is
  `pricing.json` (or the config's embedded price) applied to `tokens_wire`, and
  the recorder also records how many model requests a run made. Turns and tool
  calls remain each agent's own count.
- Every agent run is sampled for resource use: resident set size and physical
  footprint of the whole process tree every 100 ms, and CPU time from the
  process's own accounting after it exits. Peak values cover startup and the
  whole agent run; `cpu_per_wall` divides by the whole process wall clock
  (`process_time_s`), not by the shorter work-time `duration_s`.

See [docs/methodology.md](docs/methodology.md) for the invariants, timing
boundaries, aggregation and limitations.

## Task

The package ships one task:

| Task | Repository | Bug | Failing tests |
|---|---|---|---|
| `ollama-quant-policy` | Trimmed Ollama tree at pinned upstream commit `eab97e9f` (883 files, ~16 MB) | One MLX import-policy regression across eight `create/*.go` files: the precision-promotion layer window is narrowed, several architectures lose their 8-bit token-embedding promotion, and two Qwen models stop preserving low-rank projections at source precision. | 11 test functions in `./create` |

The prompt asks the agent to make `go test ./create` pass without modifying
tests; the verifier restores every `create/*_test.go` from the fixture commit
before grading. The fix is not a single edit: `useMoreBits` can be repaired in
`quantpolicy.go` and every architecture still fails, because each transform
also carries its own inline window. Tests constrain both directions (layers
between promotions must stay at the requested type), so "promote everything"
does not pass.

The task directory holds the recipe (`task.md`, `verify.sh`, `bug.patch`, the
added cohere2moe contract test, `setup.sh` and a README) and the generated
fixture (`repo/`, `reference/`). After a source checkout, regenerate the fixture
when it is absent:

```sh
sh tasks/ollama-quant-policy/setup.sh
```

Setup clones upstream at the pinned commit (or uses `OLLAMA_SRC`), trims the
tree, applies `bug.patch`, writes `reference/create/*.go` and warms the Go
module cache. It never edits the source clone. The release archive already
contains the generated fixture.

```sh
sh check_fixtures.sh                 # red as shipped, green after reference/
python3 run_benchmark.py --dry-run
```

`check_fixtures.sh` runs the same preparation as a measured run, proves the
shipped fixture fails, overlays `reference/`, and proves the result passes. It
makes no model calls. See [tasks/ollama-quant-policy/README.md](tasks/ollama-quant-policy/README.md)
for the bug story, layout and troubleshooting.

### The Telegraf suite

A second set of tasks asks what the single task cannot: what happens in a
large repository when nothing names the files and the fix is spread across
many of them. Every task starts from the same Telegraf v1.39.3 tree (~2,300 Go
files) carrying all of the suite's regressions at once, gets a symptom-only
prompt, and is graded by tests the agent never sees. Nine of the fifteen
regressions span 10 to 20 files; three are one- or two-file controls.

```sh
sh suites/telegraf/setup.sh                                   # build the fixtures
BENCHMARK_VERIFY_TIMEOUT=1200 sh check_fixtures.sh telegraf   # red, then green
python3 run_benchmark.py --config telegraf-suite --dry-run
```

The suite's tasks are marked `on_request.txt`: `"tasks": "all"` leaves them
out, so the presets above still measure what they measured. See
[suites/telegraf/README.md](suites/telegraf/README.md).

## Sample

A recorded sample is bundled in `examples/ollama-quant-policy/`: three
repetitions of `ollama-quant-policy` with both agents on Muse Ember 1.1 at
explicit medium effort through the Meta Model API, using ogcode's default
headless posture (`Shazam` off, `compact_context` offered).

| Metric | ogcode | opencode |
|---|---|---|
| Solved | 3/3 | 3/3 |
| Total cost | $0.0700 | $0.1251 |
| Median cost per task | $0.0247 | $0.0405 |
| Median work time | 173.3 s | 298.4 s |
| Turns | 23 | 40 |
| Tool calls | 44 | 62 |
| Median peak RSS | 1111.0 MiB | 2793.0 MiB |

Both agents solved all six attempts, and every diff touched exactly the eight
`create/*.go` files. The sample is one task and three repetitions in one
provider window; read
[`examples/ollama-quant-policy/README.md`](examples/ollama-quant-policy/README.md)
for provenance and caveats.

## Output

A run directory has this shape:

```text
results/<config>/
  raw.jsonl
  metadata.json
  report.md          # created by report.py
  report.csv         # created by report.py
  summary.json       # created by report.py
  .pristine/         # internal fixture snapshots
  logs/
    <task>-<agent>-rep<rep>-<stamp>/
      index.stdout.log
      index.stderr.log
      <project>-<hash>/
        run.log
  toolcalls/
    <task>-<agent>-rep<rep>-<stamp>.csv
```

- `raw.jsonl` has one JSON object per attempt: task, agent, repetition,
  pass/fail, duration, exit code, timeout flag, tokens, turns, shared and
  reported cost, diff summary, final message, verification output, error,
  index result, tool audit and provider-route audit where available. Rows
  written by this version also carry `resources`: the sampler backend, sample
  count and interval, peak tree RSS and footprint, peak single-process RSS,
  maximum process count, median tree RSS, and `cpu_user_s`, `cpu_sys_s`,
  `cpu_total_s`, `wall_s` and `cpu_per_wall`. Rows from older runs have no
  resource block and report `n/a` there. It is appended to; use a fresh `--out`
  directory for a clean sample.
- `metadata.json` is written at the start and updated at the end. It records
  the benchmark version, config and path, provider, resolved price, agent
  binaries and versions, models, extra arguments, task fixture hashes,
  sampling parameters, host platform and Python version, and the full config.
  For ogcode runs it also records the index cache directory, the rebuild flag
  and one entry per task: cache key, pages, and whether it was `built` or
  restored from the cache.
- `logs/` and `toolcalls/` are written for ogcode runs. opencode tool calls
  are counted from its streamed `tool_use` events and have no CSV audit.
- `--keep` leaves each temporary worktree in place and adds its path to the
  corresponding raw row.

`report.md` contains per-task medians, an overall per-agent table, a
`## Resources` section, ratios and cross-checks. The resource section reports
median and maximum peak RSS and median and total CPU per agent, and is omitted
when no row in the sample was sampled. Sizes are printed in MiB (1024²);
`serve_probe.py` uses the same unit. `report.csv` has one row per attempt,
including `peak_rss_bytes`, `peak_footprint_bytes`, `cpu_user_s`, `cpu_sys_s`,
`cpu_total_s` and `cpu_per_wall`. `summary.json` holds the same aggregates in
machine-readable form; `comparison.ogcode_vs_opencode.resources` appears when
both agents have sampled runs.

## Run the task again

From the package root:

```sh
export META_API_KEY="..."
python3 run_benchmark.py --out results/ollama-quant-policy-rerun
python3 report.py --raw results/ollama-quant-policy-rerun/raw.jsonl
```

This runs six attempts: one task, three repetitions, both agents. It is a fresh
sample. Do not expect the bundled numbers: model behaviour, provider prices,
latency, the machine and the provider's cache regime can all differ, so a new
run can land on either side of any headline without any change to the agents.

If your shell exports `OGCODE_COMPACT_CONTEXT=off`, unset it before running:
the harness passes the variable into every `ogcode run` child, and the recorded
normal-mode sample was taken with `compact_context` offered by default.

The bundled report can be regenerated offline without spending anything:

```sh
python3 report.py --raw examples/ollama-quant-policy/raw.jsonl --out /tmp/ollama-quant-policy
```

It reproduces the aggregates in `examples/ollama-quant-policy/report.md`. See
[docs/reproducing-results.md](docs/reproducing-results.md).

## Caveats

- The benchmark covers one specific task. Passing it does not establish general
  coding ability, and a difference of a few runs is not evidence of one.
- The default sample is three repetitions per agent on one task. The reports
  show medians but no confidence intervals and run no significance tests.
- Cost is a model of provider billing, not a bill: it multiplies the
  provider-reported token usage seen by the recorder by a price table. Prices
  change, discounts and credits are not modelled, and a provider's notion of a
  billable token can still differ from its usage object. Check `pricing.json`
  and the price source recorded in `metadata.json`.
- Failed runs and timeouts remain in the sample and count as unsolved. Check
  the cross-checks before interpreting a small cost or time difference.
- `--jobs` greater than 1 introduces machine contention and makes wall-clock
  times less comparable. The bundled configs use one job. Sampled CPU and
  memory are affected even more: concurrent jobs share the machine, so their
  peak RSS overlaps and their CPU per wall ratio falls. Sample one job at a
  time for resource comparisons.
- Resource samples are taken every 100 ms, so a shorter spike between samples
  is missed. Peak RSS is the peak of what was observed, not a high-water mark
  the operating system recorded. The sampling itself adds a small cost to the
  measured run, and macOS reports resident size differently from Linux (the
  libproc backend also records physical footprint, which the ps fallback does
  not). Compare agents sampled in the same session on the same host, not
  numbers across machines or operating systems.
- `serve_probe.py` measures an idle server, not a working agent loop. Its
  numbers answer what the process costs while waiting; the benchmark's resource
  columns answer what it costs while solving a task.
- The ogcode index build is an asymmetric setup step: it is required for
  ogcode, timed separately and excluded from agent time. The harness caches one
  index per fixture, so a campaign builds it once and later attempts restore it;
  the first build, and every `--rebuild-index`, still pays that cost.
- The verifier is the only pass criterion. A pass means the task's tests
  passed after the tests were restored; there is no human review of the diff.
- The bundled sample covers one task and three repetitions in one provider
  window. Its headline is an illustration of the report format, not an
  expectation for a new run.
- A dry run checks configuration and presence, not key validity, endpoint
  reachability or model availability.

## Packaging

The benchmark is a self-contained directory: no installation step and no
third-party Python packages are required. `sh package.sh` builds
`<parent>/public/ogcode-benchmark-1.3.0.zip` with a top-level
`ogcode-benchmark/` directory. In this repository the parent is the repository
root, so the archive lands in `public/`; from the repository root the equivalent
command is `sh benchmark/package.sh`. The archive includes the harness, the task
recipe, the generated fixture and the bundled sample. Unzip the archive and run
the commands from that directory. The archive is also usable directly from a
source checkout, where the package directory is named `benchmark/`.

## Documentation

- [Provider setup and routing](docs/providers.md)
- [Methodology and limitations](docs/methodology.md)
- [Adding a task](docs/adding-tasks.md)
- [Reproducing and comparing results](docs/reproducing-results.md)
- [The ollama-quant-policy task](tasks/ollama-quant-policy/README.md)
- [The Telegraf suite](suites/telegraf/README.md)
