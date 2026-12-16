# ollama-quant-policy — real-repository benchmark task

A real-repository bug-fix task for the `ogcode-benchmark` harness: a trimmed
Ollama source tree pinned at upstream commit `eab97e9f` with one regression
across eight files of the MLX import policy in `create/`.

The fixture is about 16 MB (883 files) and ships inside the release archive as
`repo/` and `reference/`. `setup.sh` regenerates the generated directories from
upstream plus `bug.patch`; no copy of Ollama is checked in as source.

## Requirements

- The `ogcode-benchmark` package.
- Python 3.10+, `git`, `tar`, `patch`, and a Go 1.26+ toolchain (the
  repository's `go.mod` requires Go 1.26). Setup also needs network access
  once to clone upstream and warm the Go module cache; the verifier downloads
  the pinned modules once if the cache is cold.
- The `ogcode` and `opencode` CLIs on `PATH` (or passed with `--ogcode` /
  `--opencode`).
- A `META_API_KEY` for the bundled `configs/ollama-quant-policy.json` (Meta
  Model API, OpenAI-compatible endpoint `https://api.meta.ai/v1`). To use
  another model or provider, copy the config and edit `provider`, `model` and
  `agents`; see [`docs/providers.md`](../../docs/providers.md).

## Quick start

Run these commands from the benchmark package root (the `benchmark/` directory
in the source tree, or the unzipped `ogcode-benchmark/` archive):

```sh
# 0. Only after a source checkout if repo/ is absent: regenerate the fixture
#    into this directory (needs network + Go 1.26+).
sh tasks/ollama-quant-policy/setup.sh

# 1. Prove the fixture is red as shipped and green after reference/.
sh check_fixtures.sh

# 2. Check the plan and the key without spending anything.
export META_API_KEY="..."
python3 run_benchmark.py --dry-run

# 3. Build the ogcode index once for this fixture (~770 pages, ~5–8 min).
python3 run_benchmark.py --build-index

# 4. Run the benchmark (default preset: 3 repetitions × 2 agents = 6 attempts).
python3 run_benchmark.py

# 5. Generate the report.
python3 report.py --raw results/ollama-quant-policy/raw.jsonl
```

The bundled config writes to `results/ollama-quant-policy/`. Use a fresh
`--out` directory for a new sample; `raw.jsonl` is appended to, not replaced.
For a single cheap smoke attempt, pass `--reps 1 --out results/ollama-quant-policy-smoke`.

If you have a local Ollama clone at the pinned commit, set
`OLLAMA_SRC=/path/to/ollama` to avoid cloning. `setup.sh` writes `repo/` and
`reference/` next to itself and leaves the recipe files here untouched.

**Normal-mode trap.** The recorded configuration uses ogcode's default
headless posture (`Shazam` off, `compact_context` offered). If your shell
exports `OGCODE_COMPACT_CONTEXT=off`, the harness passes it to every `ogcode
run` child and silently disables `compact_context`; unset it before running:

```sh
unset OGCODE_COMPACT_CONTEXT
```

## What the task asks the agent

The prompt is the same for both agents and states only the failing command:

```text
`go test ./create` fails. Make it pass.

Do not modify the tests: the grader restores them from git before running, so
any test edit is discarded. When you are done, that command must exit
successfully.
```

The verifier restores every `create/*_test.go` from the fixture commit, removes
untracked test files, and runs `go test -count=1 ./create`. It prefers an
offline run (`GOPROXY=off`, `GOTOOLCHAIN=local`) and downloads the pinned
modules once if the Go module cache is cold.

## The injected bug

One regression told as one story: the MLX import policy stopped promoting
precision-sensitive tensors. It spans eight files of `create/`:

- `quantpolicy.go` — the canonical layer window (`useMoreBits*`) is narrowed
  to the final eighth of layers; the early window and every-third cadence are
  gone.
- `gemma4.go`, `glimmer.go`, `nemotron_h.go`, `cohere2moe.go`, `laguna.go` —
  each architecture transform applies the narrowed window locally, and drops
  the 8-bit token-embedding promotion (Laguna's expert window loses its
  architecture-specific `numLayers/2-4` middle end).
- `qwen35.go`, `qwen4_exp.go` — the low-rank linear-attention projections are
  no longer kept at source precision.

Eleven test functions fail, all in `create/` — ten upstream plus the added
contract test — and all eleven pass again once the eight files are restored.
`quant_policy_contract_test.go` pins the cohere2moe transform, which upstream
has no test file for; the other seven files are pinned by their own upstream
tests (`gemma4_test.go`, `glimmer_test.go`, `laguna_test.go`,
`nemotron_h_test.go`, `plan_test.go`, `qwen35_decision_test.go`,
`qwen4_exp_test.go`).

The fix is not a single edit: `useMoreBits` can be repaired in `quantpolicy.go`
and every architecture still fails, because each transform now carries its own
inline window. Tests constrain both directions — layers between promotions must
stay at the requested type — so "promote everything" does not pass.

## Layout

```text
tasks/ollama-quant-policy/
  README.md                       # this file
  setup.sh                        # regenerates repo/ and reference/ from upstream
  bug.patch                       # the injected regression (patch -p1)
  quant_policy_contract_test.go.txt # added contract test, copied into repo/create/ as a .go test
  go.mod                          # module boundary: keeps recipe and generated Go files out of ogcode's ./...
  task.md                         # prompt passed to both agents
  verify.sh                       # grader
  repo/                           # generated: trimmed Ollama tree with bug.patch applied
  reference/                      # generated: the eight known-good create/*.go files
```

The recipe file carries a `.txt` suffix so a checkout's own `go test ./...`
never compiles it as part of the ogcode module; `setup.sh` copies it into the
fixture as `create/quant_policy_contract_test.go`.

The task config lives at [`configs/ollama-quant-policy.json`](../../configs/ollama-quant-policy.json).

## Measured sample

`examples/ollama-quant-policy/` in the benchmark package holds the recorded
3-repetition normal-mode campaign on Muse Ember 1.1 at explicit medium effort:
6/6 solved, ogcode median $0.0247 / 173.3 s / 23 turns / reasoning 11,049
tokens, opencode median $0.0405 / 298.4 s / 40 turns / reasoning 33,541 tokens.
Every diff touched exactly the eight `create/*.go` files. See
[`examples/ollama-quant-policy/README.md`](../../examples/ollama-quant-policy/README.md)
for provenance, caveats and the offline report command.
