# Browser companion: one hub, one key, one fixed port

**Status:** implemented 2026-12-07, working tree only (nothing committed): Phase 1 (`internal/hub`, `ogcode hub` CLI, native-host `hub` request, `hub.Ensure()` from `serve`) and Phase 2 (extension 2.0.0 hub mode + side panel) are in. Phase 3 partly: `install`/`uninstall`, `rotate-key`, `logs`, README/PROTOCOL/privacy updated; still outstanding: a live-Chrome run of the new extension, a docs-site hub page, and direct/remote pairing (deliberately deferred — a new extension is hub-only).

**Decision:** a small local **hub** (`ogcode hub`) owns one fixed loopback port and one permanent
machine-level key. The extension pairs to the hub **once** (auto-paired through the native host, so
in practice zero clicks) and never learns a project token or port again. Project servers stay
exactly as they are today; the hub acts as the extension for each of them.

---

## 1. What exists today, and why it fails the requirement

| Piece | Today | Evidence |
|---|---|---|
| Server bridge | One `Bridge` per `ogcode serve`, one extension socket, per-project token | `internal/browser/bridge.go:191-206`, `internal/server/browser_routes.go:22-30` |
| Pair endpoint | `GET /api/browser/pair` → `{token, url}`; rotate mints a new one | `browser_routes.go:115-125`, `:63-78` |
| Discovery | Native host probes every port in `~/.ogcode/ports.json` and returns `servers[]` | `internal/nativehost/nativehost.go:228-305` |
| Extension | One `ws`, one `serverOrigin`/`pairToken`, one global `grantedIds`; keeps `candidates[0]`, rest = failover | `browser-extension/background.js:47-53`, `:66`, `:81`, `:492` |
| Ports | Each project picks its own port (`portmap.SuggestStart(dir, 9595)`), remembered in `~/.ogcode/ports.json` | `internal/cli/root.go:370`, `internal/portmap/portmap.go` |

That model needs a **pairing action per project**: a new project = a new origin + token, and the
extension can only hold one at a time. Rotating a project's token, moving its port, or running two
projects makes the extension re-pair or silently drop one (`Bridge.swapConn` closes the loser,
`bridge.go:368-382`).

The requirement rules that out. One permanent key and one always-open port can only be served by
**one process listening on that port** — a hub. The extension then has exactly the shape it was
built for: a single long-lived socket to a single origin with a single credential.

---

## 2. Architecture

```mermaid
flowchart LR
  subgraph Chrome
    E[ogweb extension<br/>one socket · one key]
    P[side panel<br/>project cards]
  end
  subgraph "127.0.0.1:7800"
    H[ogcode hub<br/>fixed port · permanent key<br/>multiplexes N projects]
  end
  subgraph "per-project loopback ports"
    A["ogcode serve — project A<br/>:9595 · Bridge A"]
    B["ogcode serve — project B<br/>:9596 · Bridge B"]
    C["ogcode serve — project C<br/>:9600 · Bridge C"]
  end
  E -- "ws /api/hub?key=…" --> H
  H -- "ws client /api/browser/bridge?token=…" --> A
  H -- "ws client /api/browser/bridge?token=…" --> B
  H -- "ws client /api/browser/bridge?token=…" --> C
  NH[native host com.ogcode] -. "{port,key} once at first run" .-> E
  H -. "hub.json {port,key}" .-> NH
```

**The hub is a WebSocket multiplexer.** It is a *server* to the one extension and a *client* to
every project bridge. Operations travel project → hub → extension, results extension → hub →
project. Because the hub speaks the existing v1 bridge protocol to each project, **no server or
bridge change is required for the MVP** — `internal/browser`, `internal/server/browser_routes.go`
and every browser tool keep working untouched.

### 2.1 Fixed port

- Hub binds **`127.0.0.1:7800`** only. `--port` overrides; the chosen port is written to
  `~/.ogcode/hub.json` (0600) together with the key, and the extension learns it from the native
  host rather than hardcoding it — so an occupied 7800 degrades to “hub on another port”, not
  “extension broken”.
- Port 7800 is below the project range (9595+) and is not used anywhere in the repo today.
- A second hub instance is refused by an exclusive lock on `~/.ogcode/hub.lock` plus a health probe
  before spawn, so two hubs can never ping-pong the extension socket.

### 2.2 One permanent key

- `~/.ogcode/hub-key`: 32 random bytes, hex, mode 0600, minted once by the hub and **never
  rotated on its own**. `ogcode hub rotate-key` is the only way to change it (and it is the only
  action that requires re-pairing).
- The key authenticates the **extension → hub** leg only. Project bridges keep their per-project
  tokens, but those become an internal detail: the hub fetches them from each project's loopback
  `GET /api/browser/pair` (already exists) and the user never sees, stores, or enters one.
- Trust model: the key is a machine-level secret in the user's home, same trust domain as today's
  per-project token files. The hub still refuses any non-loopback peer, and the handshake still
  requires a `chrome-extension://` origin, so a local non-browser process cannot drive it even
  holding the key.
- A permanent key is a deliberate trade-off: losing it means full browser-takeover power until
  `rotate-key` runs. Mitigate with 0600, loopback-only bind, origin check, and a visible
  “key created <date> · rotate” row in the side panel.

### 2.3 Always open and available

Three cooperating mechanisms, in order:

1. **Lazy autostart.** Every `ogcode serve` calls `hub.Ensure()` at boot: probe
   `GET http://127.0.0.1:<port>/api/hub/health`; if it fails, spawn a detached
   `ogcode hub --quiet` (stdout/stderr → `~/.ogcode/hub.log`), wait up to 2 s for health, continue
   booting either way. The first project on the machine creates the hub; every later one finds it.
2. **Native-host autostart.** The extension's `{type:"hub"}` request returns `{port,key}`; if the
   hub is not up, the native host performs the same spawn before answering. Opening the side
   panel therefore brings the hub up even when no `ogcode serve` has run yet.
3. **Login service (opt-in).** `ogcode hub install` writes a launchd `LaunchAgent`
   (`~/Library/LaunchAgents/com.ogcode.hub.plist`, `RunAtLoad` + `KeepAlive`), a `systemd --user`
   unit on Linux, or a Startup shortcut on Windows; `ogcode hub uninstall` removes it. This is what
   makes the port “always open” across reboots; it is optional because 1 and 2 already cover the
   normal case.

`ogcode hub status|stop|rotate-key|logs` round out the surface. The hub is a child of no terminal:
it ignores SIGHUP and survives the server that spawned it.

---

## 3. Identity and discovery

The hub sweeps `portmap.All()` every 2 s:

1. For each recorded project dir → port, if not already linked, `GET /api/browser/pair`
   (loopback, 750 ms timeout, as the native host does).
2. Dial `ws://127.0.0.1:<port>/api/browser/bridge?token=<token>` as a WebSocket client
   (`Origin` header omitted — `coder/websocket` v1.8.15 allows an absent Origin; sending
   `chrome-extension://<WebStoreExtensionID>` also passes `AcceptOptions`).
3. On 401, re-fetch the pair payload and retry once (token rotation).
4. On project stop/port change, drop the link and retry from step 1; grants and side-panel state
   survive because they are keyed by project identity.

**Project id:** `sha1(canonical project dir)[:12]`, with the directory basename for display.
Derived by the hub from the `ports.json` key, so it is stable across restarts, port changes, and
token rotations, and requires no server change. (An explicit `id` in the pair payload remains a
possible later addition — additive, ignored by old servers — but is not on the MVP path.)

**Ops routing:** the hub rewrites each project-sent op id `id` to `"<serverShort>/<id>"` before
forwarding to the extension, and maps the result back. Op ids are already random
(`bridge.go:588-594`), so this is belt-and-braces, but it guarantees no cross-project result
mis-delivery.

---

## 4. Wire protocol

### 4.1 Hub → extension (new, `PROTOCOL.md` v2)

Every frame the hub received from a project is forwarded verbatim **plus** `"server":"<id>"`.
Every frame the extension sends carries `"server":"<id>"` and the hub strips it before handing it
to that project. Nothing else about hello / op / result / ping / pong changes.

```json
{"type":"hello","server":"a1b2c3d4e5f6","version":"2.0.0","protocol":2,
 "ops":["navigate","snapshot","click"],
 "tabs":[{"id":7,"granted":true,"url":"…","title":"…"}],
 "grants":{"a1b2c3d4e5f6":[7],"0f9e8d7c6b5a":[12]}}
```

- **As built:** the extension sends one standard v1 hello **per connected server**, each tagged
  `server`, carrying only that project's granted tabs. The hub strips the tag and forwards it
  verbatim, so a project never sees another project's tab inventory and the hub needs no split
  logic. (The design above proposed a single hello with a `grants` map; per-server hellos are
  simpler on both sides and keep the project leg byte-compatible.)
- `{"type":"hub_state","servers":[{"server","project","dir","status","version","tabs"}]}` — sent on
  change and on connect; drives the side panel and the reconnect badge.
- `ping`/`pong` stay on the outer socket and are not forwarded; the hub keeps its own heartbeat to
  each project.

### 4.2 Hub → project (unchanged v1)

Exactly today's protocol (`PROTOCOL.md` v1): `hello`, `ping`, op frames, `result`, `pong`. This is
the whole reason the server half needs no change.

### 4.3 Handshake

`wss://…/api/hub?key=<hex>` on loopback: non-loopback peer → 403; wrong key → 401; origin must be
`chrome-extension://*`. `GET /api/hub/health` is unauthenticated and returns
`{"ok":true,"protocol":2,"servers":N}` so autostart can probe it. `GET /api/hub/status?key=…`
returns the same server list for tooling.

---

## 5. Extension changes

Smaller than the earlier multi-socket plan, because all connection lifecycle collapses to one
socket:

- **Storage (as built):** `hub = {origin, key, mode}` and `grants = {serverId: [tabIds]}`;
  `serverOrigin`/`pairToken`/`pairMode`/`bgConnected` are removed and `grantedTabs` is dropped once
  (an old global grant cannot be attributed to a project — the user re-ticks once). Storage v2.
- **Connection:** one `openSocket()` to the hub, using `hub.origin` if present else the native
  `{type:"hub"}` reply. Delete `pairFallbacks` and `maybeRecoverPairing` entirely — the hub, not the
  extension, owns reconnection to projects.
- **State:** `servers = Map<id, {project, dir, status, version, tabs}>`, updated from `hub_state`,
  and per-server grant sets. All seven `grantedIds` check sites become `grants.get(server)`; an op
  carries its `server` from the forwarded frame (op context), so the checks stay local.
- **Snapshots:** key `${server}:${tabId}` so refs cannot cross projects.
- **Debugger/watch:** still tab-global (Chrome allows one session per tab); capture rings stay per
  tab and are readable only by a project holding a grant for it.
- **Native host call:** `{type:"hub"}` in place of `{type:"pair"}`. No server list, no per-project
  token.
- **Direct pairing deferred (deviation):** the new extension is hub-only and has no origin+token
  form. The old native `{type:"pair"}` request and all unchanged servers keep working for older
  extensions, and the pair endpoint is still there for a later “add remote server” path.

Net: the extension gets simpler where it was fragile (one socket, one credential, no rotation
logic), and only the grants/state layer stays multi-tenant.

---

## 6. Native host and server changes

**Native host** (`internal/nativehost`):
- New request type `"hub"`: read `~/.ogcode/hub.json`; if absent or health probe fails, ensure the
  hub is running (spawn detached), then reply `{"ok":true,"port":7800,"key":"…"}`.
- Keep `"pair"` unchanged for the direct/remote path and mixed versions.

**Server** (`internal/server`, `internal/browser`):
- **None required for the MVP.** The hub reads the existing pair endpoint and dials the unchanged
  bridge.
- Autostart hook: `serve` calls `hub.Ensure()` before listening.
- Optional, later: include `id` and `project` in the pair payload so the hub can use a
  server-minted identity instead of a dir hash; and accept the hub key as an alternative bridge
  credential so per-project token files can be retired entirely. Both additive.

**CLI** (`internal/cli`): `hub` command tree — `run` (default, foreground), `status`, `stop`,
`rotate-key`, `install`, `uninstall`, `logs`, `key` (prints the path only, never the key, unless
`--show` on a TTY).

---

## 7. Side panel

```
ogweb                                   ● 3 projects · hub 7800
┌ Project A · /work/alpha ─────────────────────── connected ┐
│ [Disconnect project]   protocol 1 · v1.4.0                │
│ Open tabs (this project): …  [grant/revoke per tab]        │
└────────────────────────────────────────────────────────────┘
┌ Project B · /work/beta ──────────────────────── stopped ──┐
└────────────────────────────────────────────────────────────┘
Hub key · created 2026-12-07 · [Rotate key]
[Add remote server (origin + token)]        extension v2.0.0
```

- Cards come straight from `hub_state`; no scan button, no paste form for local projects.
- Tabs, capture and op log stay inside the expanded card (they are per-project views). Badge is
  distinct granted tabs across projects.
- “Hub unreachable” is a single banner with the hub's log tail, not N project errors.

---

## 8. Phases and acceptance criteria

**Phase 1 — Hub + native host (Go, no server change).** ✅ landed 2026-12-07 (`internal/hub`,
`internal/cli/hub.go`, native-host `{type:"hub"}`, `hub.Ensure()` at `serve` boot).
`internal/hub` package (fixed port, permanent key, `hub.json`, lock, sweep, multiplexer, health and
status endpoints), `ogcode hub …` CLI, `hub.Ensure()` from `serve`, `"hub"` request in the native
host.
*Done when:* two `serve` instances on different ports both appear in
`GET /api/hub/status`, a scripted websocket client with the key receives both hellos and can drive
a tab through each project, and killing/restarting either project reconnects within 5 s without
restarting the hub or the client.

**Phase 2 — Extension hub mode.** ✅ landed 2026-12-07 (`background.js`, `sidepanel.*`,
`PROTOCOL.md` v2, harnesses; manifest 2.0.0). Only the live-Chrome run remains.
Storage v2 + migration, hub connect, `server`-tagged frames, `servers` state, per-server grants,
`grants` in hello, native `{type:"hub"}`, delete fallback/rotation logic, side-panel cards.
*Done when:* fresh Chrome profile → install → open panel → all running projects listed and
connected with no user input; a tab granted to A is invisible to B; killing the hub reconnects
automatically when it returns.

**Phase 3 — Always-on + docs.** ◐ partly landed: `hub install|uninstall|rotate-key|logs`, README,
STORE_LISTING, PROTOCOL and the privacy page updated. Outstanding: a docs-site hub page and the
reboot/live-Chrome checks.
`hub install`, `rotate-key`, log tail in the panel, README/PROTOCOL/STORE_LISTING/privacy updates,
`ogcode hub` docs page.
*Done when:* reboot → hub listening on 7800 before any project is started; extension reconnects on
its own; rotating the key invalidates the old one and requires exactly one re-pair.

---

## 9. Test plan

- **Hub unit:** key mint/0600/stable across restarts; `hub.json` port discovery; single-instance
  lock; sweep against a fake portmap + fake bridges (two httptest servers with real `Bridge`s);
  token rotation retry; op id rewrite/restore; hello splitting (grants → per-project hello).
- **Hub integration:** real `Bridge` ×2 behind `httptest`, a fake extension client with the key:
  hello routing, op isolation, result routing, project death/reconnect, hub restart.
- **Native host:** `"hub"` reply with and without a running hub; spawn path with an injected
  spawner; `"pair"` unchanged (existing tests).
- **Extension:** `multi_server.test.js` — migration from v1, hub connect, `server` tagging,
  per-server grant matrix (a tab granted to A refused for B), snapshot ownership, hub_state
  rendering, removal of failover code.
- **Security:** non-loopback peer 403 on both legs; wrong key 401; non-extension origin refused;
  `grants` never sent to a project; another project's tabs never in a project's hello.
- **Manual E2E:** two projects, one Chrome, one panel, drive A then B; restart hub; restart a
  project; rotate key.

---

## 10. Risks and mitigations

| Risk | Mitigation |
|---|---|
| Hub becomes a single point of failure for browser tools | Project tools already degrade to “extension not connected”; autostart + login service + health probe; project servers unaffected otherwise. |
| Fixed port occupied by another program | `hub.json` carries the actual port; native host tells the extension; clear `ogcode hub status` error. |
| Permanent key leaked | 0600, loopback-only, extension-origin gate, `rotate-key`, visible creation date in the panel. |
| Hub holds N sockets and MV3 still suspends the extension | One extension socket + one alarm; hub keeps project links alive across extension suspension; reconnect is a single socket. |
| Two hubs race | Exclusive `hub.lock` + health probe before spawn. |
| Cross-project data leak | Per-project grants in the extension, per-project hello filtering in the hub, per-project snapshot namespace. |
| Mixed versions (old extension, new hub) | The hub speaks v1 to projects and only the extension leg is v2; an old extension simply never finds `/api/hub` and keeps its old direct path. |
| Hosted/tunneled server cannot reach a local hub | Out of scope by design: direct pairing remains for remote servers. |

---

## 11. Open decisions

1. **Per-project grants vs one global allowlist.** Recommend per-project (as above). A global list
   is less UI work but lets project A's agent read a tab logged into project B.
2. **Hub as a separate process vs “first serve wins” hosting.** Recommend the separate `ogcode hub`
   process — it is the only shape that stays available when no project is running, and it keeps
   project servers disposable.
3. **Retire per-project tokens later?** Optional follow-up: projects accept the hub key as a second
   bridge credential, deleting `browser-pair-token` from the user's world entirely. Not needed for
   the MVP; keep for a later release if the “one key” story should extend below the hub.

---

## 12. Bottom line

The extension's defect was never that it lacks multi-link plumbing — it is that pairing is
**per project**. The fix that matches the requirement is a **hub**: one process, one fixed loopback
port, one permanent key, N project links behind it. The hub reuses the existing bridge protocol as
a client, so the server half and every browser tool stay as they are; the native host gains a
single `hub` request that makes pairing invisible; and the extension keeps one socket and one
credential for every project, forever.
