# ollama-quant-policy — bundled sample

This directory is a recorded 3-repetition sample of the bundled
`ollama-quant-policy` task (`tasks/ollama-quant-policy/`): a trimmed Ollama
source tree with an eight-file `create/` regression fixed by both agents on
Muse Ember 1.1 at explicit medium effort through the Meta Model API.

It demonstrates the result files for the task and lets `report.py` be exercised
offline. It is one task and three repetitions in one provider window; treat it
as a worked example, not as an expectation for a new run.

## Result

| Metric | ogcode | opencode |
| --- | --- | --- |
| Solved | 3/3 | 3/3 |
| Total cost | $0.0700 | $0.1251 |
| Median cost per task | $0.0247 | $0.0405 |
| Median work time | 173.3 s | 298.4 s |
| Median turns | 23 | 40 |
| Median tool calls | 44 | 62 |
| Median peak RSS | 1111.0 MiB | 2793.0 MiB |
| Median CPU | 85.9 s | 128.3 s |

All six attempts passed, and every diff touched exactly the eight
`create/*.go` policy files (none touched the tests). The recorded headline is
`- **Cost:** $0.0700 vs $0.1251 total (-44.1%); $0.0247 vs $0.0405 median per
task (-39.0%).` and `- **Time:** 173.3s vs 298.4s median per task (-41.9%).`

## Files

| File | Description |
| --- | --- |
| `raw.jsonl` | Six rows, one per (agent, repetition). Timestamps, versions, fixture hash and measurement fields are unchanged. |
| `metadata.json` | Run metadata in the current schema. Local binary, config and cache paths were replaced with portable values. |
| `report.md` | Report generated from `raw.jsonl` by `report.py`. |
| `report.csv` | Per-run table generated alongside `report.md`. |
| `summary.json` | Machine-readable rollup generated alongside `report.md`. |

## Reproduce the report

From the benchmark package root, at no cost and with no provider key:

```sh
python3 report.py --raw examples/ollama-quant-policy/raw.jsonl --out /tmp/ollama-quant-policy
```

The aggregates should match `report.md`, `report.csv` and `summary.json`
(`summary.json` differs only in `generated_at` on a fresh regeneration).

## Run it again

The task fixture ships in the package; the config is
`configs/ollama-quant-policy.json` and is the default preset. From the
benchmark package root:

```sh
sh check_fixtures.sh
export META_API_KEY="..."
unset OGCODE_COMPACT_CONTEXT   # if your shell exports it; recorded run was normal mode
python3 run_benchmark.py --build-index
python3 run_benchmark.py --out results/ollama-quant-policy-rerun
python3 report.py --raw results/ollama-quant-policy-rerun/raw.jsonl
```

See [`tasks/ollama-quant-policy/README.md`](../../tasks/ollama-quant-policy/README.md)
for requirements (Go 1.26+, fixture setup) and troubleshooting.

## Provenance and caveats

- Recorded 2026-12-16 07:51–08:16 UTC on macOS arm64 with `ogcode v0.66.0-dirty`
  and `opencode 1.19.6`, `META_API_KEY` against `https://api.meta.ai/v1`,
  model `muse-ember-1.1`, `ogcode --effort medium`, `opencode --variant medium`,
  three repetitions, one job, timeout 1500 s, verify timeout 600 s.
- The recorded config was named `ollama-quant-policy-normal-mode`; it ships
  now as `configs/ollama-quant-policy.json` with the same provider, model,
  effort, repetitions and timeouts: ogcode's default headless posture
  (`Shazam` off, `compact_context` offered). `compact_context` was called 2/2/3
  times per ogcode run in the tool audit.
- Dollars use the config's `model.pricing` ($0.07 input / $0.35 output per 1M
  tokens); cache reads are priced at the harness fallback of 0.10× input
  ($0.007/M), so every row carries `cost_estimated: true` with the note
  `cache_read priced at fallback rate`. Wire token counts are the measurement;
  agent-reported costs are a cross-check.
- The ogcode index (770 pages) was restored from the cache before all three
  ogcode runs and is excluded from the agent work time. A fresh machine must
  build it once (`--build-index`, about 5–8 minutes).
- n=3 on one task in one provider window. The same window also contains prompt
  and tool-schema compression work from 2026-12-15/16, so the measured difference
  is not an isolated `compact_context` A/B. Agent-reported cost and wire counts
  differ (see `## Cross-checks` in `report.md`); the shared price table is the
  reported figure.
- The fixture SHA-256 is recorded in `metadata.json`
  (`2566b74f09f1bf06a8ade98624f2d8f5de0bac60a5b162eb7b007e2fde1bd71d`), matching
  the shipped `setup.sh` + `bug.patch` + contract test at release time.
