# Cost per task: ogcode vs opencode

Model: `muse-ember-1.1` · Provider: `custom` · Config: `ollama-quant-policy-normal-mode` · 6 runs

## Headline

- **Cost:** $0.0700 vs $0.1251 total (-44.1%); $0.0247 vs $0.0405 median per task (-39.0%).
- **Time:** 173.3s vs 298.4s median per task (per-task medians; -41.9%); 573.3s vs 836.4s total agent time (-31.5%).
- **Cost per solved:** $0.0233 vs $0.0417 (-44.1%).
- **Memory:** 1111.0 MiB vs 2793.0 MiB median peak RSS (-60.2%); 85.9s vs 128.3s median CPU (-33.0%).
- **Solved:** 3/3 vs 3/3 runs.
- Both agents solved every run (6/6 green).

## Per task (median of the repetitions)

| Task | Agent | Solved | $ / run | Turns | Tool calls | Seconds | Input tok | Output tok | Cache read tok |
|---|---|---|---|---|---|---|---|---|---|
| ollama-quant-policy | ogcode | 3/3 | $0.0247 | 23 | 44 | 173 | 125360 | 23068 | 848608 |
| ollama-quant-policy | opencode | 3/3 | $0.0405 | 40 | 62 | 298 | 106120 | 43669 | 2640428 |

## Overall

| Agent | Solved | Total $ | Median $ / task | Mean $ / task | Median turns | Median model requests | Median tool calls | Median seconds |
|---|---|---|---|---|---|---|---|---|
| ogcode | 3/3 | $0.0700 | $0.0247 | $0.0247 | 23 | 23 | 44 | 173 |
| opencode | 3/3 | $0.1251 | $0.0405 | $0.0405 | 40 | 41 | 62 | 298 |

## Resources (sampled while each run executed)

| Agent | Runs sampled | Median peak RSS | Max peak RSS | Median CPU s | Total CPU s | Median CPU / wall |
|---|---|---|---|---|---|---|
| ogcode | 3 | 1111.0 MiB | 1250.4 MiB | 85.9 | 244.1 | 0.50 |
| opencode | 3 | 2793.0 MiB | 2971.2 MiB | 128.3 | 403.7 | 0.53 |

- Peak RSS is the resident set of the agent's whole process tree, sampled every 0.1s; CPU time is the run's own user plus system time from `getrusage`.

## Timing exclusions

- Seconds above are agent work time. Provider retry backoff is excluded (both agents): 0.0s across 0 run(s), 0 wait(s) -- the provider's time, not the agent's.
- Post-work exit time (work done, process still draining) is excluded: 0.5s total. Whole process wall clock is kept per row as `process_time_s`.

## Ratios (ogcode divided by opencode, per-task medians)

| Task | $ ratio | Input tok ratio | Output tok ratio | Cache read ratio |
|---|---|---|---|---|
| ollama-quant-policy | 0.61 | 1.18 | 0.53 | 0.32 |

## Measurement

- Tokens are read from the provider's own responses by the harness's loopback proxy: both agents dial a per-run recorder that forwards to the endpoint. 6 run(s) measured; the recorder saw 196 request(s), 193 of them carrying usage. `tokens_wire` in `raw.jsonl` is that measurement; `tokens` is what the agent reported about itself.
- Dollars are the shared price table applied to the wire tokens, so both agents are priced from one table; the agent's own cost figure is a cross-check, never the figure above.

## Cross-checks

- Agent-reported cost vs shared price table: max drift $0.033715 (100.0%) over 3 runs.
- Wire vs agent-reported token counts: max difference on a single counter 412.9% (cost 52.0%) across 6 measured run(s).
- Runs that failed verification: 0.
- Runs that errored or timed out: 0.
- Index restored before 3 of 3 ogcode runs: 770-770 pages, excluded from every figure above.
- Tool calls are each agent's own record: ogcode's `.ogcode/tool_calls.csv` (copied to `toolcalls/`, 3 runs) and opencode's streamed `tool_use` events. Per-run logs, when retained, are under `logs/`.
- Provider route checked in 3 ogcode runs: all resolved through the configured provider slot.
