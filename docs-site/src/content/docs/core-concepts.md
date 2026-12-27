---
title: Core concepts
description: "The mental model behind ogcode: workspace, sessions, modes, memory and permissions."
---

A handful of ideas explain almost everything Ogcode does. None of them need configuration to get started.

## The workspace

Ogcode works inside one directory at a time: the **workspace**. It is the directory the agent reads, edits and runs commands in, and the root relative file paths resolve against. Start `ogcode` from a project and that becomes the workspace; start it in another directory to work elsewhere.

A **project** is a workspace Ogcode has seen before. Project-scoped state (the session database, turn memory, the index) lives under `.ogcode/` inside it and travels with the checkout; machine-wide state (keys saved in the UI, permission grants, the port map) lives in `~/.ogcode/`, so those follow you between projects.

## Sessions and turns

A **session** is one conversation: a title, a chosen model, and a transcript of turns. A **turn** is one instruction from you and everything the agent does in response until it stops to report back. Sessions are saved and resumable, and you can steer a running turn rather than waiting for it to finish. See [Sessions & modes](/docs/sessions-and-modes/).

## Agents

**Build** is the everyday agent: conversation, edits, commands, verification. Around it sit smaller agents for specific jobs: a read-only **Subagent** for investigation, a **Note** agent that researches a topic into a wiki page, an **Index** agent behind `ogcode index`, and **Memory recall** for "what did we decide about X". You mostly meet Build; the others run when the work calls for them. See [Sessions & modes](/docs/sessions-and-modes/) and [Agents & teammates](/docs/agents-and-teammates/).

## Tools

The model decides *what* to do; the tools are *how*. Each turn offers the agent a set drawn from its definition: file reads and edits, shell commands, search, the code map, document indexing, web fetch, and any external tools you connect. Every call is recorded in the transcript with its arguments and result, so you can see exactly what happened.

Three of them work together to keep the agent fast on a large project:

- **`codebase_map`**: gives the agent a feel for an unfamiliar codebase, so it starts from your project's structure instead of opening files at random.
- **`file_map`**: points the agent at the part of a file that matters, so it goes straight there instead of reading the whole file. It outlines SQL and YAML too: SQL DDL statements are named schema-qualified and unquoted, `-- +goose` markers never become a table's doc comment, and a parse note says the grammar is Postgres-shaped rather than reporting an error a SQLite or MySQL file does not have; YAML comments document the node below them only at that node's own column.
- **`compact_context`**: lets a long turn carry on coherently, setting aside detail it has finished with and keeping the thread of the task.

A few more worth knowing by name:

| Tool | What it does |
| --- | --- |
| `read`, `glob`, `grep` | Targeted reads and searches, budgeted so context stays useful |
| `edit`, `write` | Change files; edits apply as explicit hunks you can review |
| `bash` | Run commands, with a denylist for the dangerous ones |

## Memory

Ogcode remembers the work: project instructions you write, and short summaries of past turns it can search later, so a decision from an earlier session is still discoverable. See [Memory & context](/docs/memory-and-context/).

## Permissions

Before a consequential action (a shell command, a file write or an edit) the agent follows your mode (**Ask**, **Auto** or **Yolo**), and an **Always** answer is remembered against that exact command or path, in every session and project. See [Permissions](/docs/permissions/).

## Rich results and local services

Replies can carry rendered diagrams, math, charts and interactive pages, and the agent can hand you a link to anything running locally so you open it without hunting for a port. See [Rich results & preview](/docs/rich-results/).

## Desktop app and built-in browser

The same UI runs in any browser tab, or in a native window with `ogcode app`, which adds a real built-in Browser panel: one Chromium view per tab, shared by you and the agent and kept per session. See [Desktop app & browser](/docs/desktop-app/).

## Local or remote

Everything above runs on one machine. The same binary can also run on a remote host or in a container and be reached from a browser elsewhere. See [Remote deployment](/docs/deployment/) when you want that.
