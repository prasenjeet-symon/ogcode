---
title: Quick start
description: From an empty terminal to an agent working in your repository.
---

This page takes you from a fresh install to a running agent. It assumes you have already put the `ogcode` binary on your `PATH` and set at least one model credential. If not, start with [Install](/docs/install/).

## Start the server

Run `ogcode` from the directory you want it to work in:

```bash
cd ~/code/my-project
ogcode
```

The server binds all interfaces on port `9595` and opens the web UI at [http://localhost:9595](http://localhost:9595). The directory you started it from is the workspace the agent can read and write. To work on a different project, just start ogcode from that directory instead.

If the port is already taken, ogcode remembers the next free one **per project** and prints the address it settled on. Pin a port instead with `-p`/`--port` (`ogcode -p 9595`, or `ogcode serve -p 9595`); `--ollama-url` and `--ollama-key` can point at a hosted Ollama-compatible endpoint.

> **Keep it off the public internet.** The server binds all interfaces and has no login of its own: anyone who can reach the port can drive the agent. On a LAN or behind a firewall that is fine; never expose it unprotected. See [Remote deployment](/docs/deployment/) for safe setups.

## Open it as a desktop app

```bash
ogcode app
```

opens the project's UI in a native desktop window with a built-in Browser panel: a real Chromium view per tab, shared with the agent and kept per session. The Electron runtime is downloaded once into `~/.ogcode/electron/`. If no server is answering for the project, `ogcode app` starts one for the life of the window and stops it when the window closes. See [Desktop app & browser](/docs/desktop-app/).

## Give it a task

Type what you want in the composer and press Enter. A first task might be:

> Explain how the request pipeline is put together, then add a timeout to the outbound HTTP client and cover it with a test.

The agent works in steps: it looks around the repository, proposes file edits, runs commands, and reports back. Every tool call is shown in the transcript: you can watch it read a file, see the exact diff of each change once it lands (approvals themselves show the command or target path), and stop it at any point.

The agent follows the [permission mode](/docs/core-concepts/#permissions) you pick in the composer:

- **Ask** (the default): `bash`, file writes and edits, and spawning a teammate wait for your approval; reads and searches don't.
- **Auto**: an automatic risk check lets safe calls through (reads, builds, tests) and puts the rest to you.
- **Yolo**: no prompts. Your explicit deny rules and the catastrophic-command denylist still apply, but only use it where you are happy to lose the working tree. See [Permissions](/docs/permissions/).

## Steer it mid-turn

You do not have to wait for a turn to finish. Type another instruction while the agent is working and it is handed over as guidance on the next step: "actually, put the timeout in the config file, not a constant."

Press <kbd>Esc</kbd> (or the stop button) to abort the current turn.

## Work without the browser

Most agent work is available headlessly: a run can read, edit, build and test, but it writes no turn memory and has no browser pairing or ask-the-human surfaces:

```bash
ogcode run "add a --json flag to the CLI and document it"
```

In the default `text` format the transcript streams to stdout as it goes; in `json` format stdout stays a single JSON document and the human summary goes to stderr, so it can be piped straight into `jq`. A prompt can also be piped in on stdin. Useful flags:

| Flag | Meaning |
| --- | --- |
| `-a, --agent` | Agent to run: `build` (default), `note`, `subagent` or `memory-recall` (`index` is rejected; use `ogcode index`) |
| `-o, --output-format` | `text` (default) or `json` |
| `--max-turns` | Stop after this many steps; `0` (the default) means no limit |
| `--model` | Override the model for this run |
| `--effort` | Reasoning effort for this run (`none`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max`) |
| `--timeout` | Wall-clock bound (e.g. `30s`, `2m`); on expiry the run drains and reports itself aborted |
| `--ephemeral` | Delete the run's session when it ends (notes it created still persist) |
| `--yes` | Run ungated. Without it, a headless run follows your permission rules without prompting: denials block, Auto lets only risk-classified-safe calls through, and Ask denies with a reason. `--yes` is the legacy override and ignores stored deny rules |

Exit status: `0` when the run completes (including when `--max-turns` stops it), `1` on error or abort (timeouts included) and `2` when you interrupt twice. A non-zero status means the run did not complete, so `run` fits into a pipeline like any other command.

## Index the project

The agent reads files on demand, but you can pre-build a searchable index of the code and documents for faster answers and better search:

```bash
ogcode index
```

This walks the tree (honouring `.gitignore` and your exclude rules) and indexes source files, plus PDF, Word and spreadsheet documents, into the project's own data (`--model` picks the describing model; a configured provider is required). After a build turn in the project directory it also refreshes itself in the background; projects with more than about 500 indexable files are asked for consent first (`OGCODE_AUTO_INDEX_MAX_FILES` changes that limit; `OGCODE_AUTO_INDEX=false` turns the refresh off).

## Where things live

| Path | What it holds |
| --- | --- |
| `.ogcode/` | Per-project state: sessions, the index, turn memory and worktrees |
| `~/.ogcode/config.db` | Machine-wide state: provider keys saved in the UI, permission modes and grants, proxy and model choices |
| `~/.ogcode/ports.json` | The per-project port map |
| `~/.ogcode/electron/` | The desktop app's Electron runtime, embedded shell files and per-project profiles |
| `~/.config/ogcode/config.json` | Global file settings |
| `ogcode.json` | Project settings. Auto-created on first run and gitignored: it can hold API keys, so do not commit it |

## Next

Read [Core concepts](/docs/core-concepts/) for the mental model, then browse the guides by capability: [Sessions & modes](/docs/sessions-and-modes/), [Permissions](/docs/permissions/), [Memory & context](/docs/memory-and-context/), [Search, skills & MCP](/docs/search-and-skills/), [Rich results & preview](/docs/rich-results/), and [Remote deployment](/docs/deployment/).
