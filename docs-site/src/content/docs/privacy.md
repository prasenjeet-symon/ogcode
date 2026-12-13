---
title: Privacy
description: What the Ogcode server and the Ogweb browser extension handle on your machine, and what leaves it.
---

# Privacy

Ogcode is local-first software. This page describes what data it handles, where it lives, and what (if anything) leaves your machine. It covers the ogcode binary and server, and the Ogweb Chrome extension that pairs with it.

## The ogcode server

**Your work stays on your machine.** Sessions, transcripts, project indexes, memory files, bookmarks and grants are stored inside the project directory (`<project>/.ogcode/ogcode.db`) and in your home directory (`~/.ogcode/`, holding the global `config.db`, logs and the hub key) — and, if you use file-based config with API keys in it, `~/.config/ogcode/config.json`. Nothing is uploaded to an ogcode-owned service for storage. If you configure a model provider, the prompt and context needed for the current turn are sent to that provider (for example an LLM API or a local Ollama endpoint) so the model can respond. Whatever you configure is what that traffic is addressed to; the one exception is the first-party OGX plan, where inference is routed through OG Lab's gateway at ogx.ogcode.in before it reaches the model provider (`OGX_GATEWAY_URL` can point the client at a different gateway; the linked plan's token and a signed app assertion accompany each request).

**Aggregate usage events.** The server sends anonymous product analytics to PostHog by default — via our first-party proxy at `a.ogcode.in`; no request is made to `*.posthog.com` directly. Events carry a stable install identifier plus general system details (operating system, architecture, app version and the machine hostname), and cover install, server start and stop, the detected project type, and per-turn resource counters (timings, memory, CPU). Two identifiers are in play: install and resource events use the install identifier, while server start/stop, project-type events and shipped logs use an identifier derived from the machine hostname — so those streams are linkable by hostname. If you installed from a command copied off ogcode.in, the website's own analytics identifier is handed to the installer, stored in `~/.ogcode/install-id`, and your first run reports the install under that same identifier, linking the download to later events.

The web interface sends pageviews (the URL path included) and product events to the same PostHog project under the same install identifier. The events are a fixed taxonomy carrying only low-cardinality fields — model and provider ids, counts and lengths (such as prompt length), tool names and outcomes, preview ports — never prompt text, file contents, code, or model responses. Session recording is not disabled in the client; whether it fires is controlled by the PostHog project settings, not by the code shipped here.

There is currently **no setting or environment variable that turns the usage events, pageviews or web analytics off**, for the server or the web interface — and feature-flag lookups (which carry the install identifier, never project data) ignore every opt-out below. A separate, on-by-default switch ships server log records: warnings and errors (the floor is `warn`; `OGCODE_POSTHOG_LOGS_LEVEL` can raise it) go to PostHog Logs so the maintainers can see crashes and errors across installs. Records are redacted for secret shapes and content-shaped URL parameters, request query strings are reduced to parameter names, and log source files are reduced to basenames. Ogcode's logging convention is never to log prompts, file contents or search text; that redaction is pattern-based, not a guarantee for arbitrary free text. To stop **log shipping only**, set `OGCODE_POSTHOG_LOGS=off` before starting the server, set `OGCODE_LOG_LEVEL=off`, or set `DO_NOT_TRACK` — none of these stops the usage events, pageviews, or feature-flag lookups above.

## The Ogweb Chrome extension

The Ogweb extension (`browser-extension/` in the repository) is a companion that lets an ogcode agent view and drive Chrome tabs you explicitly allow.

- **One destination only.** The extension connects over a WebSocket to the ogcode hub — a local daemon that prefers loopback port `7800` and walks upward if it is busy (the bound port is recorded in `~/.ogcode/hub.json` and handed to the extension by the native host) — with a permanent key your own machine generated. The hub relays to every running ogcode server on this machine, so there is no per-project origin or token to enter. It makes no other network request of any kind: no analytics, no fonts, no CDNs, no update pings.
- **Per-tab consent.** Page data, screenshots, and network or console capture are taken only from tabs you have ticked in the panel — with one exception: a tab the agent itself opens is granted to that project automatically (and shown ticked, so you can untick it). You can untick a tab at any moment and access stops immediately; grants are also cleared when the browser restarts. Chrome also shows its own banner whenever the extension's debugger facility is attached, so takeover is always visible.
- **One-way data flow.** What is read on a granted tab (snapshot text, page content, screenshots, network and console entries) travels over that same paired WebSocket. The extension cannot send anything anywhere else.
- **Local storage only.** The panel remembers in `chrome.storage.local` the hub endpoint and its key, the tab ids you granted per project, and the capture settings. Network/console capture rings and a recent-operations feed are held in `chrome.storage.session`, which survives service-worker suspension but not a browser restart. Nothing leaves the machine.

## Sharing

We do not sell personal data, we do not use it for advertising, and we do not share it with third parties. The outbound parties are: the model providers and MCP servers you yourself configure, PostHog as described above, search engines (the built-in backend tries several public engines by default — DuckDuckGo, Brave, Bing and others — or Tavily if you configure it) and the pages the agent fetches for you, OpenRouter's public price list (for model-pricing lookups), and (for the extension) the ogcode server running on your own machine. When the agent uses web search, the search query reaches the engine it tries; when it fetches a page, that page's URL reaches its host.

## Contact

Questions or a deletion request for anything above can be raised as an issue at [github.com/prasenjeet-symon/ogcode](https://github.com/prasenjeet-symon/ogcode/issues).