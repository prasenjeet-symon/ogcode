---
title: Sessions & modes
description: How a session runs, and steering it mid-turn.
---

Everything in Ogcode happens inside a **session**: one conversation with a title, a chosen model, and a transcript. This guide covers what a session is, the modes you can run it in, and how to steer it while it works.

## A session and a turn

- A **session** is one conversation. It holds its own transcript, model choice and permissions, and lives in the project it was started from.
- A **turn** is one instruction from you and everything the agent does in response (reads, edits, commands and tool calls) until it stops to report back.
- Sessions are **saved and resumable**. Close the tab, restart the server, come back later; the transcript is still there, and the agent keeps its memory of what happened.

Start a new session from the sidebar. Each one keeps its own draft while you switch between sessions in the same tab, so a half-written prompt in one is not disturbed by work in another; drafts are kept in memory, though, and are not saved across a reload or restart.

## Agents

There is one everyday agent and a few specialists. What you pick with `-a`/`--agent` (headless) or meet in the UI:

| Agent | Where you meet it | What it does |
| --- | --- | --- |
| **Build** | `ogcode`, `ogcode run` (default) | Chat, inspect, edit, run commands, verify: one session, many turns. Everything this guide describes is Build. |
| **Subagent** | `--agent subagent`, or spawned by Build as `task` | Read-only investigation: explores the codebase (and the web, when configured) and returns a written answer. It cannot edit files or run shell commands. |
| **Note** | `--agent note`, or the `create_note` tool | Researches a topic as its own asynchronous agent and lands the result as a wiki page you can read and search. |
| **Memory-recall** | `--agent memory-recall` | Answers a question from past sessions' summaries instead of re-reading transcripts. |
| **Index** | `ogcode index` (the `--agent index` spelling is rejected, on purpose) | Builds the searchable project index from source, PDF, Word and spreadsheet files. |

There are no separate Chat, Inspect, Edit or Verify modes to launch into: the web UI always starts **Build** (Ask/Auto/Yolo are *permission* modes, not session modes; see [Permissions](/docs/permissions/)).

For everyday work you stay in **Build**; the specialists run when the work calls for them. See [Agents & teammates](/docs/agents-and-teammates/) for sub-agents and teammates in practice.

## Watch it work

A Build turn is transparent by design. As the agent works you see each tool call in the transcript: the file it is reading, the command it ran and its output, and the exact diff of each write or edit once it lands. When approval is needed the prompt itself shows the command or target path it wants approved. Nothing happens off-screen.

You can stop a turn at any point with the stop button, or by pressing <kbd>Esc</kbd>.

## Session changes

The **Changes** panel on the right shows the cumulative diff of everything the current session mutated, from its first touch of a file to what is on disk now, deleted files included.

- At the first mutation of a file the before-bytes are captured (by `write`, `edit`, and a pre-command snapshot for shell commands), so a file touched three times shows one net diff, and a file that came back to its baseline is left out.
- Files over 512 KB or binary are listed with the diff omitted (`diffOmitted`).
- It is two screens: a FILES list (created, modified or deleted, with `+n` / `-n` and the change count) and a full-height DIFF for one file with a back button. It folds per session and resizes from its left edge, and it is mutually exclusive with the Browser panel.
- Clicking a changed file at the end of a turn opens its DIFF straight; clicking a write or edit row in the transcript does too.
- This is the session's own history, not the workspace's uncommitted git changes: that list lives on the Source page's Changes screen.
- The same data is at `GET /api/session/{id}/changes`, with `?file=<project-relative path>` for one file's unified diff.

## Shazam mode

`compact_context` (see [Memory & context](/docs/memory-and-context/)) is offered by default. The lightning **Shazam** pill beside the approval mode in the composer switches it off for that session: while Shazam is on, the agent gets no `compact_context` tool, no entry for it in the system prompt, and no read-pressure reminders. Withholding all three together keeps the cached prompt prefix byte-stable for the session.

Shazam is off in a new session unless your last toggle turned it on (the default is remembered machine-wide, like the permission mode). The flag lives on the session, so teammates and background tasks inherit their spawner's setting, and `PATCH /api/session/{id}` accepts `{"shazam": true|false}`. The environment variable `OGCODE_COMPACT_CONTEXT` still vetoes the tool process-wide when it is set to an explicit falsey value (`0`, `false`, `off`); anything else leaves the per-session switch in charge. Automatic compaction is unaffected in either mode.

## Steer it mid-turn

You do not have to wait for a turn to finish before correcting course. Type another instruction while the agent is working and it is handed over as **guidance** on the next step rather than queued as a fresh turn:

> actually, put the timeout in the config file, not a constant.

The agent folds that into what it is already doing. This is usually faster than stopping and starting again.

## Work without the browser

Most Build-agent work runs headlessly, which is what makes Ogcode usable in scripts and CI, but live steering, questions, board/teammate spawning and server turn-memory synthesis have no headless counterpart (see [Quick start](/docs/quick-start/#work-without-the-browser) for the full flag table):

```bash
ogcode run "add a --json flag to the CLI and document it"
```

`run` prints the transcript to stdout as it goes in the default `text` format (the run summary goes to stderr); with `-o json` stdout stays a single JSON document: `result`, `session_id`, `model`, `num_turns`, `finish`, `tokens`, `cost_usd` (null when the model is unpriced or no tokens were spent), optional `error`, and `duration_ms`; a prompt can be piped in on stdin. Permission rules still apply without prompting: denials block, Auto lets only risk-classified-safe calls through, Ask denies with a reason; pass `--yes` only when you deliberately want the legacy ungated behaviour. Useful flags:

| Flag | Meaning |
| --- | --- |
| `-a, --agent` | Agent to run: `build` (default), `note`, `subagent` or `memory-recall` |
| `-o, --output-format` | `text` (default) or `json` |
| `--max-turns` | Stop after this many steps; `0` (the default) means no limit |
| `--model` | Override the model for this run |
| `--effort` | Reasoning effort for this run |
| `--timeout` | Wall-clock bound (e.g. `30s`, `2m`); on expiry the run reports itself aborted |
| `--ephemeral` | Delete the run's session when it ends |
| `--yes` | Run without the headless permission gate (stored deny rules are not honoured) |

Exit status is `0` when the run completes (a `--max-turns` stop included), `1` on error or abort, and `2` when interrupted twice, so `run` fits into a pipeline like any other command.

## Next

- [Permissions](/docs/permissions/): how the agent decides when to ask before acting.
