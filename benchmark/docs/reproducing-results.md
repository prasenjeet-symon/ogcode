# Reproducing results

There are two separate things you can reproduce:

1. the report for the bundled sample, offline and at no cost;
2. a new run of the same configuration with the current harness, which spends
   money and will not necessarily produce the sample's numbers.

## The bundled sample

`examples/ollama-quant-policy/` is a recorded 3-repetition sample of the
`ollama-quant-policy` task on Muse Ember 1.1 at explicit medium effort. Both
agents solved all six attempts, and every diff touched exactly the eight
`create/*.go` files.

| Metric | ogcode | opencode |
| --- | --- | --- |
| Solved | 3/3 | 3/3 |
| Total cost | $0.0700 | $0.1251 |
| Median cost per task | $0.0247 | $0.0405 |
| Median work time | 173.3 s | 298.4 s |
| Turns | 23 | 40 |
| Tool calls | 44 | 62 |
| Median peak RSS | 1111.0 MiB | 2793.0 MiB |

It is one task and three repetitions in one provider window; read
[`examples/ollama-quant-policy/README.md`](../examples/ollama-quant-policy/README.md)
for provenance and caveats, and
[`tasks/ollama-quant-policy/README.md`](../tasks/ollama-quant-policy/README.md)
for how to regenerate the task and run it again.

## Regenerate a bundled report offline

The raw log has one JSON object per line. The sidecar `metadata.json` beside it
supplies provider, config and pricing labels for the reporter. Reporting needs
no key and no network.

```sh
python3 report.py \
  --raw examples/ollama-quant-policy/raw.jsonl \
  --out /tmp/ollama-quant-policy
```

It should produce the aggregates above, and the headline:

```text
- **Cost:** $0.0700 vs $0.1251 total (-44.1%); $0.0247 vs $0.0405 median per task (-39.0%).
- **Time:** 173.3s vs 298.4s median per task (per-task medians; -41.9%); 573.3s vs 836.4s total agent time (-31.5%).
```

Compare the regenerated files with the sample's `report.md` and
`summary.json`; compare aggregates, not bytes (`summary.json` differs only in
`generated_at`). Confirm the sample size with `wc -l` (6 rows).

## Run the documented configuration again

A dry run validates the plan and prints the key status, price, tasks, commands
and warnings without contacting a provider:

```sh
export META_API_KEY="..."
python3 run_benchmark.py --dry-run
```

Then run the default configuration. The explicit `--out` keeps the new sample
separate from the bundled example:

```sh
python3 run_benchmark.py \
  --out results/ollama-quant-policy-rerun
```

This is 6 attempts (one task times three repetitions times two agents) and
spends money at the configured prices. It uses the `ollama-quant-policy`
preset in `configs/ollama-quant-policy.json`. The run writes `raw.jsonl`,
`metadata.json`, logs and tool-call audits. Generate the report:

```sh
python3 report.py --raw results/ollama-quant-policy-rerun/raw.jsonl
```

The report files land in `results/ollama-quant-policy-rerun/`. If you omit
`--out`, the bundled config writes to `results/ollama-quant-policy/` and the
report belongs there. If your shell exports `OGCODE_COMPACT_CONTEXT=off`, unset
it first: the recorded sample used ogcode's default normal posture with
`compact_context` offered.

Start with one repetition if you only want to check that the provider, binaries
and fixture work:

```sh
python3 run_benchmark.py \
  --reps 1 \
  --out results/ollama-quant-policy-smoke
python3 report.py --raw results/ollama-quant-policy-smoke/raw.jsonl
```

A smoke run is not a benchmark sample. It is one attempt per selected agent on
one task, with fewer repetitions than the bundled config.

## Comparing a new run with the sample

Compare like with like:

- the same `model.id`, provider endpoint and price table;
- the same task (`ollama-quant-policy`) and three repetitions per agent;
- the same verifier timeouts and one job at a time for wall-clock comparisons;
- the agent versions recorded in `metadata.json`;
- the token mix (`input`, `cache_read`, cache share), not only the dollar total.

The bundled sample used `ogcode v0.66.0-dirty` and `opencode 1.19.6` on
`muse-ember-1.1`, one task and three repetitions, in one provider window. A new
run on a different model or provider will not match it. Model behaviour,
provider latency, prices and provider cache behaviour can differ between
campaigns. Use the per-task medians and the cross-checks, and state the sample
size and agent versions alongside any comparison.

Report each raw file separately: the reporter appends to a raw log rather than
replacing it, so a new sample belongs in its own result directory.

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| `no rows in ...` | Wrong `--raw` path or an empty file. | Pass the `raw.jsonl` written by the run; check `wc -l`. |
| `report.md` is missing after a run | A run writes raw data and metadata, not reports. | Run `report.py --raw <run>/raw.jsonl`. |
| The report contains attempts from an earlier run | `raw.jsonl` is appended to, not replaced. | Use a fresh `--out` directory. |
| Dry run says the key is missing | The selected provider's key variable is unset. | Export the variable named in the dry-run output, or use a preset whose key you have. |
| Dry run says no price was found | No `model.pricing` and no matching `pricing.json` entry. | Add pricing to the config, add it to the table, or pass `--pricing`. |
| A binary is missing | The CLI is not on `PATH` and no explicit path was given. | Install it, or pass `--ogcode` and `--opencode`. |
| `unknown task(s)` | `--tasks` names a task with no `tasks/<name>/task.md` and `repo/`. | Use `--tasks all` or `--tasks ollama-quant-policy`; run `setup.sh` after a source checkout. |
| Fixture is missing | `tasks/ollama-quant-policy/repo/` is absent. | Run `sh tasks/ollama-quant-policy/setup.sh` (or use the release archive, which bundles it). |
| Provider and config labels are blank | The raw file has no current metadata and no sidecar. | Use a current run with its `metadata.json`, or supply a reconstructed sidecar. |
| Agent-reported cost differs from the shared cost | The agent prices some tokens differently; the bundled sample shows this for reasoning and wire counts. | The shared price table is the reported figure. Compare the token columns before the dollars. |
| `provider_route_ok` is null | The route audit found no matching log lines. | Not a gate; inspect `logs/` if the route matters. opencode rows never carry a route audit. |
| Times differ from an example | Different hardware, provider latency, agent versions or `--jobs` above 1. | Compare medians; run with one job (the default). |
| Cost differs from an example | Different token mix, especially cache reads, or a different provider price. | Compare `input`, `cache_read` and cache share before comparing dollars. |
| Cost differs from the provider bill | The report prices wire-measured usage with the shared table, and a provider's billable notion can differ from its usage object. | Treat it as a comparison model, not an invoice; check the price source in `metadata.json`. |
| `wire_status` is `no_usage` | The provider sent no usage for that run, so the row falls back to the agent's own count. | Check the run's `wire.jsonl`; a 4xx or a stripped usage chunk is visible there. |
| A run reports a much larger `cost` than before | Rows recorded before the proxy carry `cost_shared_usd`; new rows quote `cost_wire_usd`. | Regenerate both from the same rows; do not mix wire and pre-wire rows in one comparison. |

For provider routing, key variables and custom endpoints, see
[providers.md](providers.md). For the timing boundaries and aggregation rules,
see [methodology.md](methodology.md).
