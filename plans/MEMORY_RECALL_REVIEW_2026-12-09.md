# Memory recall review — session & project recall (`memory_recall` / `project_memory_recall`)

- **Date:** 2026-12-09
- **Status:** **Report only — deferred.** No code was changed. All proposals below were proposed, not verified or implemented. We will come back later to resolve this.
- **Scope:** End-to-end review of both recalls: the `memory_recall` and `project_memory_recall` tools, their runner (`RunMemoryRecallSession` / `runRecall`), the `memory_map` tool they drive, and the memfile/session stores behind them. Bugs **and** speed (without changing architecture) were both in scope.
- **How to resume:** Re-verify every claim against HEAD before acting (line numbers below are from the review date and will drift). Start with S1 → S2 → S4 → S3, then bug #1 (see [Sequencing](#8-sequencing--what-to-do-first)).

> **Provenance note — read first.** This report was reconstructed on 2026-12-09 from the previous turn's saved summary via session memory recall, after the original turn scrolled out of view. The summary preserved the speed proposals (S1–S8), the evidence, and the sequencing in full, but **only references** to the numbered bugs — not their full original definitions. §2 therefore records exactly what survived about bugs #1–#4 and #7, flags the gaps explicitly, and does not invent definitions. Before fixing any numbered bug, re-derive it from the code at its cited location.

## 1. Central finding — latency is serial LLM round trips

Rendering/`memory_map` itself is fast (~0.03s in tests). Latency is dominated by **serial model calls**, each paying time-to-first-token + generation while resending the full history:

```
memory_map  →  (maybe drilldown)  →  file_map  →  read  →  answer
└──────────── ~4 model calls for a typical project recall ────────────┘
```

Everything in §3 follows from that: the wins are removing model steps (S1, S2, S3), bounding the worst case (S4), and cheapening each remaining step (S5), not micro-optimising the map rendering (S7).

## 2. Bugs

The original review numbered its bugs; the summary preserves only the references below. No entries for other numbers (e.g. #5, #6, #8+) were preserved, and none are reconstructed here.

| # | Topic (as preserved) | What is known | Fixed by |
|---|---|---|---|
| #1 | **Root-session resolution** | Touches session-identity plumbing shared with teammates — the stated reason it is sequenced late. Every bug-#1 case makes recall scan/spawn even when nothing is findable (S1 "saves 100% of latency on every bug-#1 case"). Full definition not preserved. | Re-derive from code; see §6 note on root roll-up |
| #2 | **Unbounded auto-resume / step budget** | Recall child runner is not capped like Task: auto-resumes not cleared and step budget ~1000 vs a lookup's needs. Worst case is "effectively unbounded" latency. | S4 |
| #3 | **Missing pre-flight empty check** | A sub-agent is spawned even when the scope has no summaries at all, on fresh projects and on every bug-#1 case. | S1 |
| #4 | **Effort/model parity with Task** | Recall does not get Task's effort/model treatment. The correctness fix is **parity with Task**; S5 is deliberately *not* that — it is the faster variant (bounded effort). Interaction spelled out in S5. | Parity fix (correctness) / S5 (speed variant) |
| #7 | **Sampled-labels candidate miss** | Candidates that must be discovered by the model from sampled labels can be missed entirely — the model never learns the relevant conversation exists. | S2 |

**Open reconstruction work (do this first when resuming):** re-read `internal/tool/memory_recall.go`, `internal/tool/project_memory_recall.go`, `internal/tool/recall_scope.go` and `internal/tool/memory_map.go` at HEAD, restate bugs #1–#4 and #7 in full, and confirm or correct the table above. In particular, bug #1's root-session resolution interacts with the root roll-up already documented in `MEMORY.md` (§ Agent memory files: `rootOf`/`resolveRoot` in `internal/memfile/search.go`, session memory keyed by root session in `internal/agent/memorymd.go`) — check whether recall resolves scope through the same root path or a different one.

## 3. Speed proposals (no architecture change)

All eight keep the same architecture: same sub-agent, same tools, same synthesis step. Ordered as proposed, not by value — value order is S1, S2, S4 first (see §8).

### S1. Pre-flight empty check before spawning the sub-agent

- **Fixes bug #3.** In `RunMemoryRecallSession`, run a `LIMIT 1` existence check against `MemFiles` for the relevant scope (via `ListBySession` / `ListByProject`) and return `"No relevant past context…"` immediately if empty.
- Saves 100% of latency on fresh projects and on every bug-#1 case.
- Runner/tool-layer change only; no new components.

### S2. Seed the child prompt with candidates instead of making the model discover them

- **Also fixes bug #7.** Deterministically prefetch in the runner:
  - render the top-level `memory_map` output, and/or
  - query the existing `SearchStore.Search` FTS with the question's terms.
- Prepend candidate file paths (and optionally the map) to the child's initial user message, e.g. *"candidates already retrieved; start by reading the relevant ones."*
- Removes 1–2 serial model steps — identified in the review as the **single biggest latency item**.
- Fixes the sampled-labels miss problem (bug #7) because candidates no longer depend on model discovery.
- Keeps the sub-agent, its tools, the synthesis step, and the **static system prompt** unchanged, preserving provider prompt caching.

### S3. Let the agent read whole summaries and batch reads in parallel

- Turn summaries are typically only a few KB. The mandated `file_map` → `read(range)` sequence costs an extra serial model call per file to save only a few hundred output tokens.
- Proposed prompt-only change: *"read the file directly; use `file_map` only if the read is truncated or the file is large; batch read calls for multiple candidates in one block."*
- Can save one step per file. Tool calls within one step already execute in parallel (`internal/agent/loop.go:4716`).

### S4. Cap the recall step budget and clear auto-resume

- **Fixes bug #2.** Set `childRunner.MaxAutoResumes = 0` for parity with `RunTaskSession`, and use a dedicated cap of approximately **20–25 steps instead of 1000**.
- Does not speed the normal path, but bounds worst-case latency from "effectively unbounded" to a couple of minutes, and reduces the post-loop transcript loads addressed by S6.

### S5. Discipline effort/output for a lookup task

- Recall is brief extraction, but it may run at the parent session's possibly-high effort; on a reasoning model that adds long thinking phases to *every* step.
- Stamp a bounded effort on the child session — e.g. inherit the parent effort but cap it at the model's medium rung, or use the background-model ladder when configured.
- A per-step TTFT/latency lever; answer format and feature unchanged.
- **Interaction with bug #4:** bug #4's correctness fix is parity with Task; S5 is the deliberate speed variant. Decide explicitly which one recall gets — do not silently conflate them.

### S6. One transcript load, smaller limit, after the loop

- Today the transcript is loaded twice after the loop: `foldChildUsage` loads up to 1,000,000 messages (`internal/agent/usage_charge.go:55`, clamped to 100k in the store), and the runner then loads up to 1,000 more (`internal/agent/loop.go:7447`) — two full JSON-unmarshal passes over every part, including large tool results.
- Load **once**, at a limit of approximately 200 once S4 lands, and reuse the result for both extraction and folding.
- Expected saving: milliseconds to hundreds of milliseconds. Worth doing alongside S4, not before it.

### S7. Micro-optimisations in `memory_map` / indexing

Only matters on very large corpora — the original review was explicit about being honest about ROI. Do these last, if at all.

- **Drilldown query** (`internal/tool/memory_map.go:166`): drilldown currently loads all project entries and filters in Go. Resolve the tag via `SELECT DISTINCT session_id`, then call `ListBySession` — halves the second call's work.
- **Sampled labels** (`internal/tool/memory_map.go:219-232`): `turnSummary.labels()` copies and re-sorts a conversation's entries on every render rung, even though SQL already returns newest-first. Compute sampled labels once per `Execute` and slice them for lower rungs. This also avoids rendering the full-depth, most-expensive level only to discard it when over the 100KB budget (`internal/tool/memory_map.go:357-376`).
- **File reading / indexing** (`internal/memfile/index.go:249-255`): `extractTopicsFromFile` reads the whole summary to find a `Topics:` line located in approximately the first 10 lines — read a bounded head buffer instead. `ReindexProject` also reads each file twice (once directly, once through `IndexFile`) — reuse the bytes already loaded during reindex.
- **Indexes:** composite indexes `(project_id, created_at DESC, path DESC)` and `(session_id, created_at DESC, path DESC)` would let `ListByProject`/`ListBySession` skip sorting. Current indexes are single-column, from migration 036.

### S8. Narrow the barrier wait for session recall

- `Manager.Wait` is keyed per project, so a slow summary write for an **unrelated** session in the same project can stall this session's recall for up to **30 seconds**, even if this session's last turn landed long ago.
- Key the writer's `Begin`/`Done` by session as well as project. The writer already knows the session; the barrier interface takes a single string key.
- Session-scoped recall would then wait only for its own conversation.
- Optional — S1 and S2 are bigger wins.

## 4. Already fast — do not touch

- Collapsed one-line-per-conversation map, avoiding a full-corpus scan into context; 100KB rung degradation instead of truncation.
- Append-only immutable summaries indexed exactly once; boot backfill is idempotent and detached.
- Static recall system prompt provides a cache-friendly prefix.
- Parallel tool execution within a step (`internal/agent/loop.go:4716`).
- Background-model override when configured — already the main per-token cost lever, although currently opt-in per user preference rather than per recall.

## 5. Evidence examined in the original review

Files read:

- `internal/tool/memory_recall.go`, `internal/tool/project_memory_recall.go`, `internal/tool/recall_scope.go`, `internal/tool/project_memory_recall_test.go`
- `internal/tool/memory_map.go`, `internal/tool/memory_map_test.go`
- `internal/agent/loop.go` (ranges 380–440, 534–640, 3065–3095, 3840–4000, 4716, 5640–5800, 6525–6560, 7225–7360, 7350–7650), `internal/agent/task.go`, `internal/agent/agent.go` (190–280)
- `internal/memfile/index.go`, `internal/memfile/manager.go`, `internal/memfile/memfile.go`, `internal/memfile/writer.go`
- `internal/session/turn_summary_store.go`
- `internal/project/project.go`
- `internal/server/server.go` (ranges 415–445, 750–800, 820–860)
- `AGENT.md`, `MEMORY.md`, `.ogcode/memory/sessions/ses01M9DDRPR7EQR84PM6GSE6NACN.md`

Key line evidence (review-date numbering — re-verify):

| Claim | Location |
|---|---|
| Tool calls within a step execute in parallel | `internal/agent/loop.go:4716` |
| Runner reloads transcript (up to 1000) after loop | `internal/agent/loop.go:7447` |
| `foldChildUsage` loads up to 1,000,000 messages | `internal/agent/usage_charge.go:55` |
| Drilldown loads all project entries, filters in Go | `internal/tool/memory_map.go:166` |
| Sampled labels copied/re-sorted per render rung | `internal/tool/memory_map.go:219-232` |
| Full-depth render discarded over 100KB budget | `internal/tool/memory_map.go:357-376` |
| Whole-file read to find `Topics:` line | `internal/memfile/index.go:249-255` |

Symbols examined: `memory_recall`, `project_memory_recall`, `memory_map`, `RecallFunc`, `NewMemoryRecallTool`, `NewProjectMemoryRecallTool`, `WithRecallScope`, `NewMemoryMapTool`, `RunMemoryRecallSession`, `runRecall`, `RecallAgent`, `RunTaskSession`, `subagentMaxSteps`, `extractLastAssistantText`, `resolveBackgroundModel`, `foldChildUsage`, `MemFiles`, `ListBySession`, `ListByProject`, `SearchStore.Search`, `extractTopicsFromFile`, `ReindexProject`, `IndexFile`, `turnSummary.labels()`, `Manager.Wait`, writer `Begin`/`Done`.

## 6. Related context already in `MEMORY.md`

Worth checking before fixing bug #1 (root-session resolution): the existing root roll-up for search and session memory — `rootOf`/`resolveRoot` in `internal/memfile/search.go` (climbs `board_agent.spawned_by`, cap 32, deliberately uncached) and session memory keyed by root session (`sessionMemoryKey` + `ParentSessionOf`, shared with teammates). See `MEMORY.md` § *Agent memory files*.

## 7. What was NOT done

- No code changes, no tests run for fixes, no timings measured beyond the review's ~0.03s rendering observation. S1–S8 and the bug fixes are proposals, sequenced but unimplemented.
- Bugs #5, #6, #8+ (if they existed in the original numbering) are not preserved in the summary and are not reconstructed here.

## 8. Sequencing — what to do first

**S1 → S2 → S4 (with bug #2's `MaxAutoResumes` fix) → S3 → bug #1 root-session resolution → S5/S6 → S7/S8 only if corpus size demands it.**

Rationale from the original review: S1/S2/S4 are small and contained in the runner/tool layer, so they go first. Bug #1 is later because root-session resolution touches session-identity plumbing shared with teammates. S7/S8 are micro-optimisations whose ROI only appears on very large corpora.
