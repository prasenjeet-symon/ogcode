---
title: Introduction
description: What Ogcode is and what you can do with it.
---

Ogcode is an **agent operating environment** for software work. Most AI coding tools answer a question or complete a line; Ogcode is built to take responsibility for multi-step work (understanding a codebase, making a bounded change across files, running the project's own tests) and leaving behind evidence you can review.

If you have used an editor plugin with a chat panel, the difference is the shape of the loop. Ogcode gives an agent a workspace, a set of tools, a budget, and a stopping condition, then lets it run until the work is done or it needs you.

## What it is

- **Open source and self-hostable.** One binary with the web UI built in: nothing else to serve, no database to provision.
- **Agentic, not autocomplete.** The agent plans, edits, executes and verifies, rather than proposing a diff you paste in yourself.
- **Browser-native.** You work in a web UI, not inside a particular editor, or open the same UI in a desktop window (`ogcode app`) with a real built-in browser.
- **Model-agnostic.** Anthropic, OpenAI, OpenRouter, xAI (Grok), a local Ollama endpoint, OpenCode Go/Zen, or the OG Lab subscription (OGX), plus any OpenAI-compatible provider you add yourself.
- **Built for long-running work.** Sessions survive restarts, context is compacted rather than lost, and memory carries from one turn to the next.
- **Git-native.** The agent works in your real checkout, and every change shows as a reviewable git diff.
- **Permission-aware.** Consequential actions are gated: ask first, let a risk check through, or refuse by an explicit rule.
- **Growing into a general computer agent.** Code is the current focus; the same tool-and-permission model reaches documents, recordings it can hear, rich output, a browser it can drive, and local services.

## What you can do with it

- **Understand a codebase.** Ask how a feature works and get an answer grounded in the real files, pointed straight at the parts that matter.
- **Build and fix.** Describe a change and the agent edits the files, runs the build and tests, and reports what it changed and how it verified it.
- **See what changed.** A session's Changes panel shows the cumulative diff of every file it touched, from its first touch to what is on disk now.
- **Research.** Let it search the web and read pages alongside your local code and documents, or drive your real, already-open browser tabs.
- **Hear a recording.** Hand it a meeting, a voice note or a lecture and get a timestamped transcript, a summary, or an answer about what was said.
- **Repeat your process.** Teach it reusable skills, and connect the tools you already use.
- **Work headlessly.** Run most of it from a script or CI with a single command.

## Where to go next

1. [Install](/docs/install/): get the binary onto macOS, Linux or Windows, or run it in Docker.
2. [Quick start](/docs/quick-start/): go from a fresh install to an agent editing files in your repo.
3. [Core concepts](/docs/core-concepts/): sessions, modes, memory and permissions, the mental model behind everything else.

The rest of the site is a set of [guides](/docs/sessions-and-modes/), one per capability, when you want to go deeper.
