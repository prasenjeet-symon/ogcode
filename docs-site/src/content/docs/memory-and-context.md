---
title: Memory & context
description: Project instructions, turn-by-turn recall, and a working context that stays a useful size.
---

A model can only reason over what is in front of it. Ogcode's job is to keep the right things in front of it: what you have told it about the project, what it learned in earlier sessions, and a working context that stays a useful size instead of growing without bound.

## Instructions you write

Two files count as durable instructions. They are searched upward from your working directory to the filesystem root (closest match wins, and every match is listed), so a monorepo parent — or your home directory — can carry a shared default:

- **`AGENTS.md`** (or `AGENT.md`): how you want the agent to behave in this project: conventions, commands to run, things to avoid. Think of it as a brief for a new teammate.
- **`MEMORY.md`** carries the hard-won knowledge the agent needs *before it acts*: gotchas with their fix, invariants and the file or test that pins them, canonical values, decisions and why. It is not a log; keep it small.

Neither file is pasted into the prompt. The agent is told which files exist and what each is for, and it is told to check them before it starts a task: it opens one with `file_map` to see its heading outline and reads only the sections it needs, the same way it handles `HOWTO.md` below. Both can grow, and you can edit them mid-session, without every request paying for the whole file.

That is also why the headings matter: `## Migrations — goose keys by version number only` tells the agent, from the outline alone, whether the section is worth opening.

A third file, **`HOWTO.md`**, records procedures the project has verified: ordered steps plus the check that says they worked. It is searched upward from your working directory like `MEMORY.md` (closest match wins) and is **not** loaded into the prompt: the agent is told which files exist and opens the closest when a task looks like one it already covers, so it can grow without costing every request. Record an entry at the end of a turn that ran the procedure end to end.

A fourth, **`HISTORY.md`**, is the project's log, likewise searched upward from your working directory: dated changes, measurements and their numbers, experiments and what they ruled out. It is not loaded either; the agent opens it when a task touches past work or before re-running an experiment. Anything that only matters once someone is investigating the same area belongs there rather than in `MEMORY.md`.

Each conversation also has its own **session-memory** file at `.ogcode/memory/sessions/<key>.md` — what this conversation settled, shared with its teammates, and discarded with the conversation. The split is deliberate: facts only this conversation needs stay there; anything every future session must know is promoted into `MEMORY.md`. The prompt points at the file rather than pasting it, so it can be edited mid-session like the files above.

## Recall across turns and sessions

After a turn, Ogcode writes a short structured summary of what happened — a dated file under `.ogcode/memory/`, plus a brief continuity record injected into the next turn — and indexes it. The agent retrieves past work through two read-only recall tools: `memory_recall` searches **this session's** earlier turns, and `project_memory_recall` reaches across the project's whole history, so a decision made last week is discoverable without you repeating it. Neither replays transcripts; they answer from the summaries. You can search the same corpus yourself with the ⌘K session palette. (Headless `ogcode run` deliberately registers neither tool and writes no turn memory.)

Because the summaries are kept as plain, readable files, the memory is something you can inspect and edit rather than an opaque black box. Two switches govern it, both on by default: `OGCODE_TURN_MEMORY` (the recall corpus) and `OGCODE_TURN_SUMMARY` (continuity injection).

## Keeping the context a useful size

Long turns would otherwise fill the model's context and start to crowd out what matters, so three mechanisms share the work:

- **Read-pressure reminders.** As a turn grows, the agent is nudged on from material it has already gathered — an advisory step-check, not a summary.
- **Automatic compaction.** When the working context gets large, older history is folded into a summary and the agent continues from where things stand (at most two compactions per run). The stored transcript is never altered — compaction changes only what is re-sent.
- **`compact_context`.** A tool the agent can call itself to set detail aside — but it is **off unless `OGCODE_COMPACT_CONTEXT` is truthy**, since automatic compaction usually does the job.

You do not lose the thread of a task (only the detail that has stopped being useful), and you generally notice it only as a large job staying coherent instead of slowing down or losing track.

## Indexing a project

The agent reads files on demand, but you can pre-build a searchable index of the code and documents for faster, better answers:

```bash
ogcode index
```

This walks the tree (honouring `.gitignore` and your exclude rules) and indexes source files plus PDF, Word (`.docx`/`.docm`/`.dotx`) and spreadsheet documents (`.xlsx`/`.xlsm`/`.csv`/`.tsv`, one page per sheet) into the project's own database. After a build turn in the project directory it refreshes itself in the background, so it stays current as the code changes. Automatic refresh is on by default; before indexing a very large project (more than about 500 indexable files, adjustable with `OGCODE_AUTO_INDEX_MAX_FILES`) it asks your consent first, and `OGCODE_AUTO_INDEX=false` turns it off entirely. In the UI the index lives on the **Source** page.

## Where it lives

Instruction and memory files travel with the checkout: `AGENTS.md`/`AGENT.md`, `MEMORY.md`, `HOWTO.md` and `HISTORY.md` are all found by walking up from your working directory, outermost first, closest file most specific. Per-project runtime state (the session database, turn summaries, session memory, notes, and the project index) lives under `.ogcode/` inside the project. Machine-wide file configuration is `~/.config/ogcode/config.json` (a project `ogcode.json` is searched up to the repo root), and machine-wide runtime state — the global database with UI-saved keys and grants, logs, skills — lives in `~/.ogcode/`. None of this needs any setup; it is created on first run.

## Next

- [Search, skills & MCP](/docs/search-and-skills/): bringing in knowledge from outside the repo.
