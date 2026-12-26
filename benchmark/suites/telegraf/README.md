# The Telegraf suite

One large repository, many planted regressions, symptom-only prompts.

The single-task benchmark (`tasks/ollama-quant-policy`) measures one bug that a
failing test points at. This suite asks the question that test leaves open:
what happens when the repository is large, nothing names the files, and the
fix is spread across many of them?

- **Repository.** [Telegraf](https://github.com/influxdata/telegraf) `v1.39.3`
  (commit `eb37a442`, MIT): about 6,200 files, 2,300 of them Go source.
- **One tree.** Every task's regression is applied to the same tree. A task
  asks about one of them; the rest are just part of the code base, as unknown
  bugs are in any real repository. One tree also means ogcode indexes it once
  for the whole suite.
- **Symptom-only prompts.** `task.md` describes what a user observes and what
  correct behaviour is. It names no file, directory, plugin, function or
  option, and it does not say how many places are affected.
- **Hidden grading.** The tree's own test suite is green with every
  regression in place. A task is graded by tests that live only in the task
  directory, which the agent cannot read.
- **Spread.** Nine of the fifteen regressions span 10 to 20 source files, each
  file broken on its own: a fix that misses one file fails. Three span one or
  two files, so the result can be read against spread.
- **No way out.** Agents run under an OS sandbox: loopback-only network, and
  no access to the task sources, earlier results, or the pristine checkout.

## The tasks

Each is `tasks/telegraf-<task>`. "Field" is how many plugins (or, for the core
tasks, source files) the prompt's product area holds: the agent has to find
the affected ones among them without being told how many there are.

| task | area | changed files | field | the regression |
|---|---|---:|---:|---|
| `core-internal` | shared helpers | 1 | — | A compressed payload that inflates past the size limit is cut off instead of refused. |
| `core-models` | output buffering | 2 | — | The reported buffer size lags one flush behind. |
| `core-config` | configuration loader | 2 | — | An environment variable that is set but empty is treated as unset. |
| `secretstores` | secret stores | 5 | 9 | Stores whose secrets change stop saying so; secrets freeze at their startup value. |
| `inputs-source-tags` | inputs | 6 | 247 | The host tag taken from a configured address keeps the brackets of an IPv6 literal. |
| `aggregators` | aggregators | 9 | 10 | A reset no longer clears the period's state. |
| `serializers` | output data formats | 10 | 15 | Values a format cannot represent are written, or fail the batch, instead of being dropped. |
| `outputs-lifecycle` | outputs | 10 | 69 | Closing an output that never connected panics. |
| `processors` | processors | 12 | 36 | A metric a processor has nothing to do for comes out altered or is lost. |
| `inputs-multi-target` | inputs | 13 | 247 | One failing target stops collection from the targets listed after it. |
| `outputs-delivery` | outputs | 13 | 69 | A rejected or failed delivery is reported as a success, so the batch is dropped. |
| `parsers-default-tags` | input data formats | 15 | 22 | Default tags overwrite tags parsed from the data. |
| `inputs-defaults` | inputs | 15 | 247 | An empty endpoint setting no longer falls back to the documented default. |
| `config-migrations` | configuration migrations | 15 | 61 | Conflicting old and new settings are rewritten silently instead of refused. |
| `inputs-http-status` | inputs | 20 | 247 | An error status with a well-formed body is parsed as data. |

Fifteen tasks, 148 changed source files, no file shared between two tasks.
Three tasks are controls (one or two files); nine change ten files or more.
The four input tasks share one field of 247 plugins and change 6, 13, 15 and
20 files, so they can be read against each other for spread alone.

## Build

```sh
sh suites/telegraf/setup.sh
```

Clones the pinned commit, builds the shared tree, writes each task's `repo/`
and `reference/`, and fills a dedicated Go module cache (several GB, once).
Needs the network that one time; nothing after it does. No model is called.

## Check, without spending anything

```sh
BENCHMARK_VERIFY_TIMEOUT=1200 BENCHMARK_VERIFY_DIR=~/.cache/ogcode-benchmark/gate/verify \
  sh check_fixtures.sh telegraf
```

For every task: the shipped tree must fail its grading tests, and the same
tree with that task's `reference/` overlaid must pass them. Because the tree
carries every other task's regression too, this also proves the tasks do not
interfere with each other. `BENCHMARK_VERIFY_DIR` rebuilds every checked tree
at one path, so Go's build cache carries over from task to task.

The tree's own test suite was also run whole (`go test -short ./...`) with
every regression in place and compared with the untouched tree: the same
packages pass. One package does not link in either tree
(`plugins/inputs/execd/shim/example/cmd`, an upstream placeholder with no
`main`); nothing in the suite depends on it.

## Run

```sh
export META_API_KEY=...
python3 run_benchmark.py --config telegraf-suite --dry-run     # plan, no spend
python3 run_benchmark.py --config telegraf-suite --build-index # ogcode's index, once
python3 run_benchmark.py --config telegraf-suite
```

`--tasks telegraf-<name>` runs a subset. The preset sets what the suite needs
and the ordinary presets do not:

| setting | why |
|---|---|
| `sandbox: offline` | Telegraf is public. With the network up an agent can fetch the upstream file and copy the fix. The sandbox is proved on the machine before the first paid request. |
| `workdir` | Every attempt runs at one path. Both agents print the working directory into their system prompt, so a random path makes each attempt's first request a provider-cache miss. |
| `agent_env` | Both agents get the same prepared Go module and build cache, with `GOPROXY=off`. |
| `ogcode_directive: workflow` | ogcode alone gets its map-first workflow spelled out after the task text: descend `codebase_map` until it lists the candidate files, choose by the labels, `file_map` before any read, shell for building and tests only. The first pilot ran with the shorter `symptom` wording and ogcode called the codebase map once or twice, then searched with the shell, so its index went nearly unused. The text is the same for every task and says nothing about where a problem is or how far it spreads. |

The tasks are marked `on_request.txt`, so `"tasks": "all"` in the other
presets does not pick them up.

## What a task is made of

```
tasks/telegraf-<name>/
  task.md          the prompt
  bug.patch        the regression (non-test Go source)
  tests.patch      existing tests removed because the regression turns them red
  hidden/          grading tests, at their paths in the tree
  packages.txt     Go packages the verifier runs
  notes.md         the author's site-by-site table
  verify.sh        shim onto suites/telegraf/verify.sh
  repo/            generated: the shared tree
  reference/       generated: pristine versions of this task's changed files
```

The verifier restores every test file and test-data file to the fixture
commit, removes any the agent added, drops in `hidden/`, and runs
`go test -short` on `packages.txt` offline.

## Adding or changing a task

`gate.py` proves a task mechanically before it is installed:

```sh
python3 suites/telegraf/gate.py <dir with bug.patch, hidden/, packages.txt, task.md>
```

| phase | must hold |
|---|---|
| A | pristine tree + grading tests pass (solvable) |
| B | broken tree is gofmt/vet clean and its own tests pass (nothing visible gives it away) |
| C | broken tree + grading tests fail, and only grading tests fail |
| D | each changed file, broken alone, is caught (every site counts) |

Then `sh suites/telegraf/install_task.sh <name> <dir>` and rerun `setup.sh`.
`setup.sh` refuses two tasks that change the same file.

## Reading the results honestly

- Where the field is small, the search is small. An agent that reads all ten
  aggregators has covered the `aggregators` task whatever tools it has. The
  input and output tasks, with a field of 69 to 247 plugins, are the ones that
  test finding the affected files; read the per-task results with the table
  above next to them.
- The prompts name the product area in the user's words ("inputs",
  "data formats", "the command that rewrites old configuration files"). They
  have to: a symptom cannot be described without saying what misbehaves.
- ogcode is told how to use its own tools; OpenCode is told nothing about
  method. That is deliberate (the suite asks what ogcode's index is worth when
  it is used) and it is an asymmetry: read a result as "ogcode working the way
  it is designed to, against OpenCode working as it chooses". The exact text is
  `OGCODE_WORKFLOW_DIRECTIVE` in `benchlib/agents.py`, and each run's metadata
  records which wording it used.
- Both pilots of 2026-12-19 (`results/telegraf-pilot`, `results/telegraf-pilot-workflow`)
  ran with ogcode's index out of its reach. The cached index was copied into
  each attempt with its paths still naming the folder it was built in, so
  `codebase_map` answered "no indexed files" and ogcode searched like any other
  agent. Those rows compare the two agents without the index; they say nothing
  about what the index is worth. The restore is fixed (`indexcache.restore`
  counts only pages under the attempt's folder and refuses an index that
  cannot be moved; `seen_by_session` re-checks after the run against the
  folder ogcode recorded). The defect dates from the harness's first commit, so
  every ogcode row recorded on macOS before the fix is in the same position.
- The first run with the index in reach (`results/telegraf-pilot-indexed`, one
  repetition, ogcode only) went the other way on cost for the wide tasks. ogcode
  reached every regression folder through the map (13 of 13 and 18 of 18) and
  fixed 13 of 13 and 18 of 20 files, but spent $0.079 and $0.065 against
  OpenCode's $0.063 and $0.045 from the first pilot. The `plugins/inputs` map
  level is 81 KB, the context crossed ogcode's compaction threshold twice per
  run, and the maps were fetched again after each compaction. On the one-file
  task it cost $0.009 against $0.026.
- The spread is by construction. Each regression was written into many files
  on purpose; real regressions are rarely this uniform. The suite measures how
  an agent copes with a wide, unnamed change, not how often such changes occur.
- The prompts state the expected behaviour as a rule for a product area
  ("every data format", "any output that ..."). That is what makes the full
  scope inferable without naming a file. It is also a hint that the problem is
  not in one place.
- ogcode's index of the tree is built before the measured run and its cost is
  reported separately, not inside a task's cost. The build is measured on the
  wire like an attempt: 3,573 pages, 11.7 minutes and $0.62 on Muse Ember 1.1
  (2026-12-19), once for all fifteen tasks.
- One regression site is in the tree but not graded: the second site in the
  `inputs-http-status` task's Aurora file. Its grading test asserted something
  the prompt does not describe, and the first pilot showed it (both agents
  fixed all twenty files and failed only that test). The test was removed; the
  site stays, so the tree and its index did not change.
- Every attempt's diff is saved beside its logs as `agent.patch`, so a result
  can be re-graded without paying for the attempt again.
- The sandbox is macOS `sandbox-exec`. This machine's own addresses count as
  local to it, like loopback.
