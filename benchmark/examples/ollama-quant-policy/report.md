# Cost per task: ogcode vs opencode

Model: `muse-ember-1.1` · Provider: `custom` · Config: `ollama-quant-policy` · 6 runs

## Headline

- **Cost:** $0.0562 vs $0.1206 total (-53.4%); $0.0161 vs $0.0402 median per task (-60.1%).
- **Time:** 100.1s vs 291.4s median per task (per-task medians; -65.7%); 347.4s vs 888.8s total agent time (-60.9%).
- **Cost per solved:** $0.0187 vs $0.0402 (-53.4%).
- **Memory:** 1200.7 MiB vs 2729.0 MiB median peak RSS (-56.0%); 56.6s vs 119.1s median CPU (-52.5%).
- **Solved:** 3/3 vs 3/3 runs.
- Both agents solved every run (6/6 green).

## Per task (median of the repetitions)

| Task | Agent | Solved | $ / run | Turns | Tool calls | Seconds | Input tok | Output tok | Cache read tok |
|---|---|---|---|---|---|---|---|---|---|
| ollama-quant-policy | ogcode | 3/3 | $0.0161 | 18 | 53 | 100 | 103486 | 15846 | 571060 |
| ollama-quant-policy | opencode | 3/3 | $0.0402 | 41 | 61 | 291 | 94646 | 49884 | 2276396 |

## Overall

| Agent | Solved | Total $ | Median $ / task | Mean $ / task | Median turns | Median model requests | Median tool calls | Median seconds |
|---|---|---|---|---|---|---|---|---|
| ogcode | 3/3 | $0.0562 | $0.0161 | $0.0161 | 18 | 18 | 53 | 100 |
| opencode | 3/3 | $0.1206 | $0.0402 | $0.0402 | 41 | 42 | 61 | 291 |

## Resources (sampled while each run executed)

| Agent | Runs sampled | Median peak RSS | Max peak RSS | Median CPU s | Total CPU s | Median CPU / wall |
|---|---|---|---|---|---|---|
| ogcode | 3 | 1200.7 MiB | 1330.8 MiB | 56.6 | 172.8 | 0.56 |
| opencode | 3 | 2729.0 MiB | 3501.0 MiB | 119.1 | 359.9 | 0.41 |

- Peak RSS is the resident set of the agent's whole process tree, sampled every 0.1s; CPU time is the run's own user plus system time from `getrusage`.

## Timing exclusions

- Seconds above are agent work time. Provider retry backoff is excluded (both agents): 0.0s across 0 run(s), 0 wait(s) -- the provider's time, not the agent's.
- Post-work exit time (work done, process still draining) is excluded: 0.4s total. Whole process wall clock is kept per row as `process_time_s`.

## Ratios (ogcode divided by opencode, per-task medians)

| Task | $ ratio | Input tok ratio | Output tok ratio | Cache read ratio |
|---|---|---|---|---|
| ollama-quant-policy | 0.40 | 1.09 | 0.32 | 0.25 |

## Measurement

- Tokens are read from the provider's own responses by the harness's loopback proxy: both agents dial a per-run recorder that forwards to the endpoint. 6 run(s) measured; the recorder saw 200 request(s), 197 of them carrying usage. `tokens_wire` in `raw.jsonl` is that measurement; `tokens` is what the agent reported about itself.
- Dollars are the shared price table applied to the wire tokens, so both agents are priced from one table; the agent's own cost figure is a cross-check, never the figure above.

## Cross-checks

- Agent-reported cost vs shared price table: max drift $0.029437 (100.0%) over 3 runs.
- Wire vs agent-reported token counts: max difference on a single counter 598.5% (cost 61.3%) across 6 measured run(s).
- Runs that failed verification: 0.
- Runs that errored or timed out: 0.
- Index restored before 3 of 3 ogcode runs: 770-770 pages, excluded from every figure above.
- Tool calls are each agent's own record: ogcode's `.ogcode/tool_calls.csv` (copied to `toolcalls/`, 3 runs) and opencode's streamed `tool_use` events. Per-run logs, when retained, are under `logs/`.
- Provider route checked in 3 ogcode runs: all resolved through the configured provider slot.
