---
title: Memory & context
description: Project instructions, turn-by-turn recall, and a working context that stays a useful size.
---

A model can only reason over what is in front of it. Ogcode's job is to keep the right things in front of it: what you have told it about the project, what it learned in earlier sessions, and a working context that stays a useful size instead of growing without bound.

## Instructions you write

Two files count as durable instructions. They are searched upward from your working directory to the filesystem root (closest match wins, and every match is listed), so a monorepo parent (or your home directory) can carry a shared default:

- **`AGENTS.md`** (or `AGENT.md`): how you want the agent to behave in this project: conventions, commands to run, things to avoid. Think of it as a brief for a new teammate.
- **`MEMORY.md`** carries the hard-won knowledge the agent needs *before it acts*: gotchas with their fix, invariants and the file or test that pins them, canonical values, decisions and why. It is not a log; keep it small.

Neither file is pasted into the prompt. The agent is told which files exist and what each is for, and it is told to check them before it starts a task: it opens one with `file_map` to see its heading outline and reads only the sections it needs, the same way it handles `HOWTO.md` below. Both can grow, and you can edit them mid-session, without every request paying for the whole file.

That is also why the headings matter: `## Migrations: goose keys by version number only` tells the agent, from the outline alone, whether the section is worth opening.

A third file, **`HOWTO.md`**, records procedures the project has verified: ordered steps plus the check that says they worked. It is searched upward from your working directory like `MEMORY.md` (closest match wins) and is **not** loaded into the prompt: the agent is told which files exist and opens the closest when a task looks like one it already covers, so it can grow without costing every request. Record an entry at the end of a turn that ran the procedure end to end.

A fourth, **`HISTORY.md`**, is the project's log, likewise searched upward from your working directory: dated changes, measurements and their numbers, experiments and what they ruled out. It is not loaded either; the agent opens it when a task touches past work or before re-running an experiment. Anything that only matters once someone is investigating the same area belongs there rather than in `MEMORY.md`.

Each conversation also has its own **session-memory** file at `.ogcode/memory/sessions/<key>.md`: what this conversation settled, shared with its teammates, and discarded with the conversation. The split is deliberate: facts only this conversation needs stay there; anything every future session must know is promoted into `MEMORY.md`. The prompt points at the file rather than pasting it, so it can be edited mid-session like the files above.

## Recall across turns and sessions

After a turn, Ogcode writes a short structured summary of what happened (a dated file under `.ogcode/memory/`, plus a brief continuity record injected into the next turn) and indexes it. The agent retrieves past work through two read-only recall tools: `memory_recall` searches **this session's** earlier turns, and `project_memory_recall` reaches across the project's whole history, so a decision made last week is discoverable without you repeating it. Neither replays transcripts; they answer from the summaries. You can search the same corpus yourself with the ⌘K session palette. (Headless `ogcode run` deliberately registers neither tool and writes no turn memory.)

Because the summaries are kept as plain, readable files, the memory is something you can inspect and edit rather than an opaque black box. Two switches govern it, both on by default: `OGCODE_TURN_MEMORY` (the recall corpus) and `OGCODE_TURN_SUMMARY` (continuity injection).

## Keeping the context a useful size

Long turns would otherwise fill the model's context and start to crowd out what matters, so three mechanisms share the work:

- **Read-pressure reminders.** As a turn grows, the agent is nudged on from material it has already gathered: an advisory step-check, not a summary.
- **Automatic compaction.** When the working context gets large, older history is folded into a summary and the agent continues from where things stand (at most two compactions per run). The stored transcript is never altered; compaction changes only what is re-sent. A summarizer-driven compaction keeps the newest few steps verbatim after the summary (three steps by default, with a token budget capped at 12,000 tokens, 8,000 on an unknown window; `OGCODE_COMPACT_TAIL_STEPS` and `OGCODE_COMPACT_TAIL_TOKENS` override them), and appends an exact record of the folders and files the session explored (the newest 150 entries per list), so the agent does not re-walk the map it already built.
- **`compact_context`.** A tool the agent can call itself to set detail aside. It is offered by default; the per-session [Shazam mode](/docs/sessions-and-modes/#shazam-mode) pill withholds it (along with its system-prompt entry and the read-pressure reminders), and `OGCODE_COMPACT_CONTEXT` set to an explicit falsey value (`0`, `false`, `off`) disables it process-wide.

You do not lose the thread of a task (only the detail that has stopped being useful), and you generally notice it only as a large job staying coherent instead of slowing down or losing track.

## Declaring a context window

A model's context window comes from the built-in catalogue and the provider's own `/v1/models` listing, and normally that is all you need. When a serving host omits or understates the window, declare it in `ogcode.json`:

```json
{
  "models": {
    "muse-ember-1.1": { "contextWindow": 524288 }
  }
}
```

The entry is keyed by the model id the provider lists, and a project value overrides a global one. A declared window is authoritative the same way one set in Settings is: the agent loop's compaction threshold and the context meter size against it instead of the 128K unknown-window fallback, and a window learned from a provider error can only shrink it. A provider's listing on a loopback base URL is authenticated by the CLI too, so a served `context_length` or `limit.context` is learned rather than discarded.

## Dreaming: a periodic memory tidy-up

At most about once every two days, at the end of a turn, the active session shows a card offering a **dreaming pass** (the check runs only at turn-end, never on a timer). Accepting it posts a server-owned prompt as the next turn in the same session, so the pass is visible and steerable like any other turn; **Not now** snoozes the full interval. The throttle lives per project (`dreaming_state`).

The pass defragments the project's memory and instruction markdown in place: each file becomes `file_map`-suitable (one claim-carrying `##` heading per topic, so the outline alone answers "should I read this section?"), `AGENTS.md`/`AGENT.md` keep their content with no moves, `MEMORY.md` keeps declarative facts only, and dated history or procedures move to `HISTORY.md`/`HOWTO.md` only where each file's own contract already puts them. It snapshots every file before rewriting (these files are usually gitignored, so there is no undo) and proves with a span and token diff that nothing was dropped. Set `OGCODE_DREAMING=false` to disable the card process-wide; any other value leaves it on.

## Indexing a project

The agent reads files on demand, but you can pre-build a searchable index of the code and documents for faster, better answers:

```bash
ogcode index
```

This walks the tree (honouring `.gitignore` and your exclude rules) and indexes source files plus PDF, Word (`.docx`/`.docm`/`.dotx`) and spreadsheet documents (`.xlsx`/`.xlsm`/`.csv`/`.tsv`, one page per sheet) into the project's own database. After a build turn in the project directory it refreshes itself in the background, so it stays current as the code changes. Automatic refresh is on by default; before indexing a very large project (more than about 500 indexable files, adjustable with `OGCODE_AUTO_INDEX_MAX_FILES`) it asks your consent first, and `OGCODE_AUTO_INDEX=false` turns it off entirely. In the UI the index lives on the **Source** page.

## Where it lives

Instruction and memory files travel with the checkout: `AGENTS.md`/`AGENT.md`, `MEMORY.md`, `HOWTO.md` and `HISTORY.md` are all found by walking up from your working directory, outermost first, closest file most specific. Per-project runtime state (the session database, turn summaries, session memory, notes, and the project index) lives under `.ogcode/` inside the project. Machine-wide file configuration is `~/.config/ogcode/config.json` (a project `ogcode.json` is searched up to the repo root), and machine-wide runtime state (the global database with UI-saved keys and grants, logs, skills) lives in `~/.ogcode/`. None of this needs any setup; it is created on first run.

## Next

- [Search, skills & MCP](/docs/search-and-skills/): bringing in knowledge from outside the repo.
