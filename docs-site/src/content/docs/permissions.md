---
title: Permissions
description: "Ask, Auto and Yolo: what is gated, and how approvals are remembered."
---

The agent can change files and run commands on your machine, so Ogcode puts a gate in front of anything consequential and lets you choose how much it should stop to ask. You pick a mode in the composer, and the agent follows it.

## The three modes

| Mode | What it does |
| --- | --- |
| **Ask** | The default. Shell commands, file writes and edits, and spawning a teammate wait for your approval. Reads, searches and mapping run freely. |
| **Auto** | An automatic risk check runs first: calls it classifies as safe (reads, builds, tests) go through; the rest are put to you. |
| **Yolo** | Nothing is asked and nothing is assessed. Fast, and unforgiving; keep it for scratch checkouts. Explicit deny rules still refuse, and the catastrophic-command denylist still applies. |

When the agent asks, it shows you exactly what it wants to do. You can approve it once, or choose **Always** to allow that exact command or path from then on. A teammate's prompts reach you the same way — its questions and permission requests mirror into your session, tagged with its handle, and the session's mode decides either way: a teammate never widens what can run.

## What "consequential" means

Read-only work never raises a prompt: listing files, reading source, searching the codebase, or mapping a project all run freely in every mode. The gate is about things that could change your machine or your repository: writing or editing files, running shell commands, teammate operations (spawn, wait, stop and status alike), and any skill load your config marks as gated. Spawning a teammate especially so: it is a second writer in your tree.

In **Auto** mode an automatic risk check decides. Only calls classified **safe** run without asking; anything else — destructive, ambiguous, or simply unassessed — is put to you rather than guessed at. A recognised routine command (a build, a test run, a `git` status) is what safe looks like.

One floor sits under every mode: a short denylist of catastrophic shell commands (`rm -rf /`, `mkfs`, `dd` to a raw device, fork bombs and their kin) is refused outright, in Ask, Auto and Yolo alike. The list is deliberately narrow — it is a guardrail against a typo'd disaster, not a sandbox; your deny rules and approvals are the real gate.

## Approvals are remembered

An **Always** answer is not just for this turn. It is stored against the exact bash command, target path or skill name — never a wildcard you typed — and such grants never expire. They apply from then on, in every session and every project, since grants live machine-wide in `~/.ogcode/config.db`. (One exception with the same effect: a teammate call's stored pattern is `*`, so an Always on a teammate operation allows future teammate operations generally.) Repeating the same safe command does not mean re-approving it every time.

The default mode is remembered too. Whichever mode you last chose applies to new sessions, so you set it once and it stays put. Modes are per session (a headless `ogcode run` has no mode to inherit — see below), but the remembered default seeds each new one.

**Headless runs** (`ogcode run`) have nobody to prompt, so they follow the rules without asking: a deny rule blocks, Auto lets only risk-classified-safe calls through, and an Ask the rules do not answer aborts the run closed with a reason. `--yes` is the deliberate legacy override: it runs ungated and does not honour stored deny rules. Prefer rules over `--yes` in CI.

## Configured refusals hold everywhere

Explicit **deny** rules short-circuit every mode — Ask, Auto and Yolo — and hold in headless gated runs, before the mode is even consulted. Yolo removes *asking*; it does not remove your rules. Two honest scopes: today the deny rules you configure in `ogcode.json` are *skill* denies (per-skill allow/deny/ask), and a stored Always grant is prepended ahead of config-seeded rules, so an exact earlier grant can outrank a later configured ask/deny for its exact target. (The other exception is `ogcode run --yes`, the legacy ungated spelling, which bypasses the permission manager entirely, deny rules included.) A refusal you set up stays a refusal.

## A safe starting point

Reach for the modes in this order:

1. **Ask** (the default) while you are getting a feel for how the agent works on a new project.
2. **Auto** once you trust the routine commands it needs: builds, tests, formatters.
3. **Yolo** only in a throwaway checkout you are happy to lose.

## Where to change it

The mode toggle sits at the left of the composer toolbar, and changes apply immediately to the current session and become the default for new ones.
