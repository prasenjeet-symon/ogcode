# ogcode desktop shell (Electron app files)

This folder is embedded into the ogcode binary (see `embed.go`) and is **not**
run from the repository. At launch, `internal/desktop` rewrites these files
into the universal ogcode home:

```
~/.ogcode/electron/<version>/app/main.js
~/.ogcode/electron/<version>/app/preload.js
~/.ogcode/electron/<version>/app/package.json
~/.ogcode/electron/<version>/app/assets/icon.{png,icns,ico}
```

`ogcode app` then starts the pinned Electron runtime (45.8.2) against that
directory. The Electron runtime itself lives under `~/.ogcode/electron/`,
never in the project directory.

- `main.js` — Electron main process: main window (ogcode UI), one native
  `WebContentsView` per browser tab per session, loopback HTTP control bridge
  (`/health`, `/state`, `/ensure`, `/tab`, `/cdp`) and the `ogdesktop:browser`
  IPC bridge.
- `preload.js` — exposes `window.ogcodeDesktop.browser` on the main UI window.
- `package.json` — Electron app manifest for the embedded shell (`productName: ogcode`).
- `assets/` — the ogcode app icon set — `icon.png` (1024, macOS dock + Linux
  window icon), `icon.icns` (macOS bundle icon), `icon.ico` (Windows window and
  taskbar icon). Regenerate them with `.ogcode/scripts/make-app-icon.py`; never
  hand-edit.

Per-project identity (written by `internal/desktop/identity.go`): each project
window shows the project's name beside `ogcode` and its own colour, so several
windows are told apart in the Dock, menu bar, Cmd-Tab, taskbar and title bar.

- Identity files live in `~/.ogcode/electron/<version>/projects/<id>/`:
  `icon.{png,icns,ico}` tinted with the project colour (its accent from
  Settings, or a colour derived from the project path while the accent is the
  default black), and on macOS `ogcode.app` — a per-project clone of the shared
  runtime with `CFBundleName`/`CFBundleDisplayName` `ogcode — <project>`,
  `CFBundleIdentifier` `in.ogcode.desktop.<id>` and the tinted icns.
- `ogcode app` passes `--ogcode-project-name`, `--ogcode-project-id`,
  `--ogcode-project-color` and `--ogcode-icon-png|icns|ico`; `main.js` uses them
  for the window title/icon, About panel and Windows AppUserModelId (falling
  back to the shared `ogcode` assets when absent).
- `main.js` polls `POST /api/desktop/identity` every 2 s while a project id is
  set: a new accent colour in Settings re-renders the icons on the server and
  the shell re-applies its icons without a relaunch.

No npm dependencies; plain CommonJS. Contract: `.ogcode/specs/desktop-shell.md`.
