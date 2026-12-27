---
title: Search, skills & MCP
description: Web search, on-demand skills, and connecting external MCP servers.
---

Sooner or later the agent needs something that is not in your repository: the current state of a library, a workflow you repeat, or a tool you already use. Ogcode has three ways to reach outside the codebase.

## Web search

Web search is built in and on by default, as three tools: `web_search` (ranked results), `fetch_page` (one URL's readable text), and `deep_search` (a full research pipeline: one search, the top pages fetched in parallel, and a synthesised answer with sources; repeating the identical query on the same day is served from cache unless `fresh` is set). Useful for checking an API, a version, or an error message without leaving the session.

To turn it off (all three tools go):

```bash
export OGCODE_SEARCH_ENABLED=false
```

The same toggle lives in **Settings → Search**. With no further configuration the built-in engines do the work: a native chain (DuckDuckGo, Brave, Bing, Yahoo over plain HTTP) and a browser-driven chain led by Google, selected in Settings (`OGCODE_SEARCH_BROWSER`). Point it at your own search if you have one, or select a provider key:

| Variable | Purpose |
| --- | --- |
| `OGCODE_SEARXNG_URL` | Put your own SearxNG instance first in the native chain |
| `TAVILY_API_KEY` | Key for the Tavily provider (select Tavily in Settings; the env var overrides the stored key, and a bad key or quota falls back to the built-in engines) |

Two knobs tune deeper research: `fetchTopK`, how many pages it reads (default 4), and `pageChars`, how much of each (default 6000), both in Settings; the defaults are sensible and most people never touch them.

When a **browser is connected**, research happens in the tab rather than through search: the agent opens the source pages in tabs you have granted in the Ogweb extension (or in this session's built-in Browser panel in the desktop app) and reads them as they actually render (your logged-in session, JavaScript pages, sites that block robots). In the desktop app's built-in panel each session has its own Chromium browser, so no extension pairing or grant is needed; see [Desktop app & browser](/docs/desktop-app/). `deep_search` stays the fallback for a question that needs many sources at once, when no browser is connected, or when the browser drops mid-turn. That makes a live price, an article behind your login, or today's news a browser job, not a search job. See [Privacy](/docs/privacy/) for how that pairing works.

## Skills

A **skill** is a folder with a `SKILL.md` file that teaches the agent a repeatable procedure: a release checklist, a migration, how your team writes docs. When a task matches, the agent loads the skill's instructions and follows them, instead of you explaining the process every time.

Skills are discovered from standard locations automatically: `.agents/skills/` (or `.claude/skills/`) folders from the repo root down to your working directory, innermost winning on a name clash, and `~/.config/ogcode/skills/`, `~/.ogcode/skills/`, `~/.agents/skills/`, or `~/.claude/skills/` on your machine in that order. Four built-in skills ship with ogcode itself (knowledge of ogcode, updating ogcode, browser takeover, and mobile-emulator control when that hardware is present). Drop a `SKILL.md` in one of those locations and it is available; `skills.paths` in `ogcode.json` adds extra folders, and `skills.urls` pulls remote skill manifests (`index.json`) from URLs you list.

A skill can also declare the environment variables it needs (an API token, an endpoint), satisfied from your config's `skills.env` block. And you can decide per skill, by glob pattern, whether it is allowed, denied, or gated behind an approval (the default is allow), so a skill you do not fully trust never runs without you saying so.

A headless run can drop skills entirely with `OGCODE_SKILLS_ENABLED=off`: the skill tool is not registered, so no skill, listing, or matcher candidate reaches the prompt. This is what `benchmark/` does: a benchmark scores the agent, not the built-in skills or the ones installed on the machine. It is read by `ogcode run` only; an interactive session keeps the per-skill switches in **Settings → Skills**.

The agent finds skills, MCP servers and on-demand tools two ways, and the difference is who decides. When it states a plan, a matcher running outside the conversation compares each described step against everything it can reach and adds what fits to the plan's result: the system making the suggestion. When the work in front of it was never in a plan, the agent asks for itself: `skill_mcp_tool_matcher` takes a plain description of the task and returns the skills, MCP servers and built-in tools that match that description, so the work is matched to the capability that fits instead of being improvised. A matched skill is loaded before the work and followed; the agent checks for one before improvising, and a skill returned here or named by the plan matcher is the method for that work; a matched MCP server's tools or built-in tool are put on its toolset for the rest of the turn. The matcher cannot force a choice, so a match that plainly does not fit is explained and skipped in one line.

## MCP servers

The **Model Context Protocol** (MCP) is how you connect external tools: an issue tracker, a design tool, a documentation service. Once connected, an MCP server's tools become available to the agent like any built-in one.

Servers are declared in `ogcode.json` at your project root (searched up to the repo root) or in the global `~/.config/ogcode/config.json`, under an `mcp` key, and can also be listed and toggled live in **Settings → MCP** without editing JSON. A project server replaces a same-named global one wholesale:

```json
{
  "mcp": {
    "ctx7": { "url": "https://context7.example/mcp" }
  }
}
```

- A server with a **`url`** is a remote endpoint (streamable HTTP; `sse` is also supported via `transport`). A **`command`** instead of a `url` runs a local program as the server over stdio.
- A remote server with no static `headers` gets an **OAuth** flow automatically when it needs a login: the first time it asks for authorisation, a browser opens and the token is remembered. Give it `headers` instead and it uses those as a static bearer, with no OAuth; an `auth` block can pre-register a client and scopes, or skip OAuth.
- A server can be turned off without deleting it by setting `"disabled": true`; nothing about it reaches the agent while it is off.

MCP tools are named `mcp_<server>_<tool>`, so you can always tell where a tool came from in the transcript.

## Where to put the config

Project settings go in `ogcode.json` at the repo root; machine-wide settings go in `~/.config/ogcode/config.json`. A project file overrides the global one for what it sets (per-server for MCP, per-key for permissions and `skills.env`, while `skills.paths` and `skills.urls` are unioned), so a shared `ogcode.json` can describe the project's servers while your personal tokens stay on your machine.
