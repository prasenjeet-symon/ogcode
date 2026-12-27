---
title: Desktop app & browser
description: "The ogcode app window, its built-in Browser panel, and the browser the agent drives."
---

Ogcode runs in any browser tab, and it can also open in its own desktop window. `ogcode app` adds a real built-in browser: one native Chromium view per tab in the right-hand Browser panel, which you and the agent drive together, and it keeps each session's browser separate.

## Open the desktop app

From the project directory you would start the server in:

```bash
ogcode app
```

The window shows that project's UI. If no ogcode server is already answering for the project, `ogcode app` starts one for the life of the window and stops it when the window closes; `--port` pins the port (9595 by default). The desktop shell runs on a pinned Electron runtime (45.8.2), downloaded once into `~/.ogcode/electron/<version>/` and never into the project directory. The published desktop builds are macOS on Apple silicon, Linux x64 and Windows x64.

## The built-in Browser panel

The right-hand Browser panel is a real browser, not an iframe: each tab is a native Chromium `WebContentsView` owned by the desktop shell, rendered into the side panel.

- **One browser per session.** Each session gets its own Chrome profile, so cookies, logins and storage belong to that conversation and survive a session switch. The panel's open state and last page are stored per session and restored when you come back.
- **You and the agent share the views.** The agent's `browser_*` tools and `cta_enumerate` drive the same tabs you see, and its per-turn steer names the panel as this session's browser. The `browser_panel` tool opens and closes the panel; the first pane operation opens it. Pane tabs carry negative ids (`-1` is the session's active pane tab); passing an explicit non-negative tab id targets a granted Ogweb extension tab instead.
- **A side panel, sized and folded per session.** It resizes from its left edge, never squeezing the chat column below its minimum, and it is mutually exclusive with the Changes panel. In a plain browser tab the panel is not shown (the desktop bridge is absent); `browser_panel` says the panel lives in the desktop app rather than claiming one appeared.
- **Fenced to your machine.** The shell's control bridge is loopback-only, and the browser-control routes require a loopback Host and a same-host Origin, so a tunnel Host or a page on another localhost port is refused (403).
- **The Ogweb extension is separate.** The extension still lets the agent drive your real, already-open Chrome tabs you grant. In the desktop app the built-in panel is the default browser surface; a granted extension tab is chosen by passing its id.

## When you are not in the desktop app

In a plain web browser tab there is no native Browser panel, so the agent's browser tools use the browser that is available:

- When the Ogweb extension is paired and a tab is granted, that granted Chrome tab is the browser.
- Otherwise a hidden built-in pane browser runs: ogcode launches the system Chrome (or Chromium, Brave or Edge) headlessly with its own profile per session, and the agent drives it over the DevTools protocol. Nothing appears on screen, and `browser_panel` reports that the panel belongs to the desktop app.

Either way the agent uses the same `browser_*` tools and `cta_enumerate`.

## Per-project window identity

Each app window belongs to its project, so several windows are told apart in the Dock, menu bar, Cmd-Tab, taskbar and title bar:

- The project's name sits beside `ogcode` in the window title, and the window icon is tinted with the project colour: the accent from Settings, or a colour derived from the project path while the accent is the default.
- On macOS each project gets its own app bundle with a distinct bundle id.
- Two windows for different projects use separate Electron profiles, so they no longer share one Chromium profile.
- Changing the accent in Settings re-tints the icons within about two seconds, with no relaunch.

## Generated files open in the panel

When a turn produces a browser-renderable file (an HTML report, a PDF, an image), Ogcode stages it into the project's `public/` shelf and opens it in a new tab of that session's Browser panel when the turn ends, however the turn ends. This happens on the interactive build agent only, and a pane tab is addressed explicitly so a generated asset never lands in your own granted Chrome tab. The agent does not open it a second time; a headless `ogcode run` is not pointed at the folder at all. See [Rich results & preview](/docs/rich-results/).

## Where it lives

| Path | What it holds |
| --- | --- |
| `~/.ogcode/electron/<version>/` | the pinned Electron runtime, the embedded shell files and per-project profiles |
| `~/.ogcode/electron/<version>/projects/<id>/` | per-project tinted icons and, on macOS, the per-project app bundle |

`OGCODE_ELECTRON_DIR` replaces the whole electron directory (for tests and isolated installs); `OGCODE_HOME` replaces `~/.ogcode`.

## Next

- [Rich results & preview](/docs/rich-results/): what the panel renders, and previews of your local services.
- [Privacy](/docs/privacy/): what the desktop shell and the built-in browser download and keep on your machine.
