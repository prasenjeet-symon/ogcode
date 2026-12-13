# ogweb — Wire Protocol (v2)

Contract between the local **ogcode hub**, this extension (`background.js`) and
the project servers behind it. **Both sides MUST implement exactly these
shapes.** Every message is a single JSON object sent as a UTF-8 **text frame**
on a WebSocket. Binary frames are ignored.

Two legs, one changed:

| leg | protocol | who talks | in v2 |
|---|---|---|---|
| extension ↔ hub | **2** | one socket per browser (Chrome and Firefox at once) | new |
| hub ↔ project | **1** | one socket per `ogcode serve` | **unchanged** |

The hub multiplexes: it speaks v1 to every project and v2 to every connected
browser. A project server never sees the hub protocol, another project's
frames, or another project's tab grants.

## Extension ↔ hub (v2)

Transport: `ws://127.0.0.1:<port>/api/hub` (`wss://` when the hub origin is
https), authenticated with the subprotocol `ogcode-key-<hex key>` (see § Hub
HTTP API for the order). The port and key arrive from the native host once
(`{type:"hub"}`, below) and are stored in `chrome.storage.local` under `hub` =
`{origin:"http://127.0.0.1:7800", key:"<hex>", mode:"native"}`. One socket per
browser, one credential, for every project on the machine. The hub accepts only
loopback peers, the right key, and a `chrome-extension://*` or
`moz-extension://*` origin.

**Frame cap: 8 MiB on both legs.** The hub caps every frame it reads at
`8 << 20` bytes on the extension leg and the project leg alike, and the
project bridge caps a result frame at the same 8 MiB — a screenshot result
(base64 image) is the payload that needs it, and the two legs never disagree
about the largest frame either side will carry. An oversized frame is a dead
link: the read fails and the socket closes.

### Hub HTTP API

The hub listens on loopback only (default `127.0.0.1:7800`, walking up a few
ports when taken). Every endpoint is loopback-gated first (403 for a foreign
peer); keyed endpoints then require the hub key (401 on mismatch). Key
transports, in order: `Authorization: Bearer <key>`, then
`Sec-WebSocket-Protocol: ogcode-key-<key>`, then the legacy `?key=` query
(deprecated fallback, kept so an older extension keeps working against a
newer hub).

| route | method | gate | replies |
|---|---|---|---|
| `GET /api/hub/health` | GET | loopback only (no key) | `{ok:true, protocol:2, servers:<n>, version}` |
| `GET /api/hub/status` | GET | loopback + key | `{ok:true, servers:[…]}` — one row per known project (same shape as `hub_state.servers`) |
| `POST /api/hub/key?action=rotate` | POST | loopback + key | rotates the permanent key (persisted first); live extension sockets are closed so they re-pair via the native host; `{ok:true}` |
| `POST /api/hub/stop` | POST | loopback + key | `{ok:true}`, then the hub shuts down |
| `WS /api/hub` | GET (upgrade) | loopback + key + extension origin | the v2 socket described below |

`Health()` (the autostart probe) requires `ok && protocol == 2`; `Ensure()`
additionally bounces a live hub whose reported `version` differs from the
running binary's (POST `/api/hub/stop` with the stored key, then respawn), so
a stale hub never keeps serving an old binary's protocol.

**Browsers do not evict each other.** The socket's `Origin` is the browser's
identity: the hub keeps one socket per origin, so Chrome and Firefox can both
hold it at the same time. A second socket from the SAME origin replaces the
first (that is a reconnect). Each browser keeps its own tabs, grants and
in-flight ops; the hub merges them for the project and routes every op to the
browser that owns its tab. A tab-less op (`navigate` with `newTab`) goes to the
browser that last answered for that project (affinity), else to one that
greeted it with a granted tab.

### Hub → extension — `hub_state`

Sent immediately on connect and on every change (project link up/down, hello,
server set):

```json
{"type":"hub_state","protocol":2,"version":"1.5.0","port":7800,
 "servers":[{"server":"a1b2c3d4e5f6","project":"alpha","dir":"/work/alpha",
             "port":9595,"status":"connected","version":"2.0.0",
             "tabs":[{"id":7,"granted":true,"url":"…","title":"…"}]}]}
```

`status` is `connected` or `stopped`; a stopped project keeps its card and its
grants survive. `tabs` is the last hello THIS BROWSER sent for that project —
never another browser's inventory, so each panel manages only the tabs it can
drive. The extension holds this as `servers = Map<serverId, …>` and renders one
panel card per entry.

A project op is forwarded **verbatim plus** `"server":"<id>"` to the browser
that owns the op's tab. `{"type":"pong"}` answers the extension's ping; the hub
also pings every 15 s. A project op received while no browser socket is open is
answered by the hub itself: `{"type":"result","id":"<original id>","ok":false,
"error":"browser extension is not connected to the ogcode hub — open Chrome or
Firefox with ogweb"}`. An op whose `tab` belongs to no connected browser is
answered at once with `tab <id> is not announced by any connected browser —
run browser_status`.

### Extension → hub — `hello`, one per connected server, per browser

```json
{"type":"hello","server":"a1b2c3d4e5f6","version":"2.0.0","protocol":1,
 "ops":["navigate","snapshot","click"],
 "tabs":[{"id":7,"granted":true,"url":"…","title":"…"},{"id":9,"granted":false}]}
```

Sent only for a server `hub_state` reports as `connected`, as soon as that
server is named on the socket. `protocol` stays **1**. The extension re-sends a
server's hello whenever the tab inventory changes or that server's grants
change (debounced ~300 ms).

**The hub merges every browser's hello for a project into one v1 hello** before
forwarding it: the union of the ops, and every browser's tabs with the tab ids
mapped into a hub-wide namespace. A raw id stays untouched when it is free; a
collision gets an id from 1,000,000 upward (the first browser to announce tab 7
keeps `7`, a second browser's tab 7 becomes e.g. `1000000`). The mapping is
keyed by extension origin, so a browser that reconnects finds its tabs under
the same ids. Ops sent back to a browser carry that browser's raw id again, and
`tabId`/`openedTabs` in its results are mapped back to the hub-wide id before
they reach the project.

Every merged tab names its owner: `browser` is `chrome` or `firefox` (derived
from the WebSocket Origin, never from the extension's JSON) and `browserId` is
a stable short id of that browser — the first 8 characters (`lgecpjpm`,
`c7056cbe`). The hello also carries
`browsers`, one entry per browser that announced this project:

```json
"browsers":[{"browser":"chrome","browserId":"lgecpjpm","version":"2.1.0",
             "protocol":2,"tabs":2,"granted":2,"connected":true}]
```

A browser that drops keeps its tabs in the project's inventory for a grace
window (2 minutes) with `"available":false`, and its `browsers` entry reads
`"connected":false` — a Firefox MV3 worker restart (~30 s) no longer removes
the agent's tabs or changes their ids. An op for one of those tabs is answered
at once with `tab <id> belongs to firefox (<browserId>), which is disconnected
right now — it reconnects on its own; retry in a moment or run browser_status`.
After the grace window the tabs and their ids are dropped and the project gets
a fresh merged hello. An op for an id no browser ever announced still answers
`tab <id> is not announced by any connected browser — run browser_status`.

The inventory is that server's alone: a tab granted to another project is
announced with `id` + `granted:false` only, never its url/title, and another
project's tab id never appears on this tag.

### Extension → hub — `result`

Exactly once per op id, tagged with the server that sent the op:

```json
{"type":"result","server":"a1b2c3d4e5f6","id":"a1b2c3d4/op_123","ok":true,"data":{…}}
{"type":"result","server":"a1b2c3d4e5f6","id":"a1b2c3d4/op_124","ok":false,"error":"…"}
```

`id` is the hub-rewritten `<serverShort>/<project op id>` string. The extension
treats it as opaque and echoes it unchanged; the hub verifies `server` against
the link that owns the prefix AND that the socket belongs to the browser the op
was routed to, strips the tag and restores the original project id. A mismatch
is dropped by the hub (the op stays pending), so one browser can never answer
another's op. A `tabId` (and every `openedTabs` entry) is mapped from that
browser's raw id back into the hub-wide namespace before the project sees it.

### ping / pong (outer socket only)

`{"type":"ping"}` every 15 s while connected; `{"type":"pong"}` answers the
hub's ping. Two missed pongs close the socket, so a dead link (sleep, wedged
hub) reaches the normal backoff/`chrome.alarms` reconnect path instead of
looking connected forever. Neither ever reaches a project.

## Storage v2 — hub + per-server grants

| key | shape | meaning |
|---|---|---|
| `hub` | `{origin, key, mode:"native"}` | the one hub this extension dials |
| `grants` | `{"<serverId>":[tabIds…]}` | tabs the user allow-listed, per project |
| `captureSettings` | `{enabled,max,network,console}` | global passive-capture settings |

The grant gate checks the set of the op's `server` only: a tab ticked for
project A is refused for project B (`tab <id> is not granted for takeover`).
Chrome's debugger session, capture ring, dialog tracking and tab lock stay
tab-global (one per tab), the badge counts distinct granted tabs across
projects, and a tab stays watched while any project holds it. Snapshots are
namespaced `<server>:<tabId>`, so a ref from A cannot resolve in B. `navigate`
with `newTab:true` grants the tab it creates for the asking server only. `tab`
with `action:"close"` may still close an ungranted orphan, but only when the
click that opened it came from that same server.

**Migration from v1.** v1 stored one paired project (`serverOrigin`,
`pairToken`, `pairMode`) and a flat `grantedTabs` list. A flat grant names no
project, so it cannot be mapped onto a hub server: on the first boot after the
upgrade the v1 keys are removed, `grants` starts empty, and the user re-ticks
the tabs per project. Manual/direct pairing (origin + token in the panel) is
gone — this extension is hub-only. Old extensions keep working against
unchanged project servers, and the native host still answers `{type:"pair"}`
for them.

## hub ↔ project: v1 (unchanged)

The hub is a client to each project's existing bridge: it reads
`GET /api/browser/pair`, dials
`ws://127.0.0.1:<port>/api/browser/bridge?token=…`, forwards the per-server
hello verbatim (minus `server`), routes results back by op id, and
reconnects on a ~2 s sweep (a project that fails to pair/dial backs off
2 s → 5 min before the sweep retries it). The hub never originates a
project-leg ping of its own: it answers the project's protocol `ping` with a
`pong` itself (the ping never reaches the extension), and a ws-level ping
watchdog closes a project link that goes silent for >45 s. Frame types
outside the allowlist are dropped in both directions — a project frame
that is not `ping`/`pong`/`op`/`hello`/`result` is dropped, and an
extension frame that is not `ping`/`pong`/`hello`/`result` is dropped;
neither is broadcast verbatim any more. Nothing below changed.

### hello — on connect, and whenever tabs change

```json
{"type":"hello","version":"1.4.0","protocol":1,"ops":["navigate","snapshot","click","type"],"tabs":[{"id":1,"url":"...","title":"...","granted":true},{"id":2,"granted":false}]}
```

`version` is the extension's own version (what `browser_status` reports),
`protocol` is the wire revision this document describes, and `ops` is the
exact set of op names dispatch will accept. `granted` reflects the user's
per-tab allowlist managed in the side panel. **Only a granted tab carries
`url`/`title`**; an ungranted tab is announced by `id` + `granted` alone, so
the server never receives the user's whole tab inventory.

The Go mirror gates dispatch on this hello before writing any op frame: a
`protocol` it knows but does not speak is refused with "browser extension
speaks bridge protocol N; this server requires 1 — update the extension", and
an op missing from `ops` is refused with "browser extension <version> does not
support op "<op>" — update the extension". A legacy hello that names neither
field stays accepted.

### ping — every 15s while connected

```json
{"type":"ping"}
```

The server replies `{"type":"pong"}`. The extension tracks the last pong and
closes a socket that misses two consecutive replies, so a dead link (sleep,
network loss, wedged server) reaches the normal reconnect path instead of
looking connected forever.

### Server → extension — one operation

```json
{"id":"op_<random>","op":"<name>","tab":<tabId>,"args":{...}}
```

The `tab` id may be omitted for exactly one op — `navigate` with
`newTab: true` — which acts on no existing tab: the extension creates the
tab and grants it at creation.

The extension replies **exactly once per op id**:

```json
{"type":"result","id":"<same id>","ok":true,"data":{...}}
{"type":"result","id":"<same id>","ok":false,"error":"<human readable>"}
```

### Ops (project leg)

| op | args | result `data` | notes |
|---|---|---|---|
| `tab` | `{"action":"close\|"reload"\|"back"\|"forward"}` | close: `{"tabId":<id>,"action":"close","closed":true}`; reload: `{"tabId":<id>,"action":"reload","reloaded":true}`; back/forward: `{"tabId":<id>,"action":"back"\|"forward","moved":true}` | tab id from the op frame as usual. Unknown action → `unsupported tab action: <a> (supported: close, reload, back, forward)`. `back`/`forward` with no history surface Chrome's own error text. The normal grant gate applies, with ONE exception: `close` may close an UNGRANTED tab that a driven tab opened (it is the extension's own orphan); no other action runs on an ungranted tab and no debugger watch is armed for one |
| `navigate` | `{"url":"https://...","newTab":false}` | `{"tabId":<id>,"url":...,"title":...}` | if `newTab` with no `tab` id, `chrome.tabs.create` — the created tab is granted at creation — then wait for load. An existing tab's wait requires an observable navigation of THAT tab (a `loading` update or a URL that differs from the old one), so a stale `complete` from the page being left cannot satisfy it |
| `snapshot` | `{}` (all args optional: `"query":"..."`, `"limit":<n>`, `"scroll":{"x":<css px>,"y":<css px>}`, `"viewport":{"w":<int>,"h":<int>,"dpr":<number>}`, `"rects":true`, `"viewportOnly":true`) | `{"url","title","viewport":{"w":..,"h":..,"dpr":<window.devicePixelRatio>,"scrollX":<live window.scrollX>,"scrollY":<live window.scrollY>,"wantScrollX":<echoed scroll.x>,"wantScrollY":<echoed scroll.y>,"emulated":<bool>},"elements":[{"ref":1,"tag":"a\|button\|input\|select\|textarea\|role","tn":"real tag (lowercase)","text":"...","href":...,"value":...,"placeholder":...,"checked":bool,"disabled":bool,"selector":"css path","rect":{"x":..,"y":..,"w":..,"h":..}}],"truncated":bool,"totalMatching":<int, only when a query was applied>}` | COMPACT numbered list of interactive elements (a with href, button, input, select, textarea, `[role=button\|link\|tab\|checkbox\|radio\|switch\|menuitem\|menuitemcheckbox\|menuitemradio\|option\|combobox\|listbox\|searchbox]`, `[aria-haspopup]`, `summary`, `[contenteditable]`, plus `[onclick]`, `[tabindex]:not([tabindex="-1"])` and `[aria-labelledby]` — the label comes from the `aria-labelledby` targets when the control has no own text), refs starting at 1, in DOM order; above-the-fold elements are listed FIRST, so the element cap and the JSON size trim only ever drop below-the-fold items (refs keep their DOM numbering). Additive per item: `tn` is the real tagName (lowercase — `tag` stays the semantic label) and `disabled` is true only when the element is `disabled` or `aria-disabled`. A `<select>` item adds `value` (its current value, capped 300) and `options` (the option count), and a selected `<option>` adds `selected:true`; every other item shape is unchanged. `selector` is always filled: `#id` when the id resolves uniquely, otherwise a chain from the nearest id (or the tag name alone when nothing above it is identifiable), with `:nth-of-type` disambiguation and ` >> ` segments where it crosses an open shadow boundary — the resolver used by every later op understands exactly this form. Elements inside OPEN shadow roots are collected recursively (depth ≤ 6); their selectors pierce a shadow boundary with a ` a >> b ` segment. Produced via `chrome.debugger` attach + `Runtime.evaluate` in the page — the optional args are applied INSIDE that evaluation, so a filtered payload is genuinely smaller on the wire. `query` = case-insensitive substring against the element's searchable text: tag, text, placeholder, href, value, plus the exact tokens `"checked"`/`"unchecked"` for checked state; absent/empty = no filtering. `limit` = positive int, at most that many returned — the FIRST N matches in DOM order; absent keeps the normal cap. Filtered elements keep their ORIGINAL refs (unfiltered DOM-order numbering, never renumbered, so later `click`/`type` by ref still resolve). When a query or the limit dropped a matching element, top-level `truncated` is true; `totalMatching` counts matches BEFORE the limit and is present ONLY when a query was applied. `scroll` is applied with `window.scrollTo(x, y)` inside the evaluation BEFORE anything is measured, so every rect belongs to that offset; the reply's `viewport.scrollX/scrollY` are the resulting live offsets and `wantScrollX/wantScrollY` still echo the request. `viewport` emulates the size around the measurement via `chrome.debugger` `Emulation.setDeviceMetricsOverride` (`deviceScaleFactor` = `dpr` or 1, `mobile:false`), cleared in a `finally` so a failed eval never leaves the tab resized; w is clamped 320..3840, h 240..2160, dpr 1..3, `emulated` is true only when this op applied a requested viewport, and a malformed viewport (not an object, or missing numeric w/h) is refused with `viewport requires numeric w and h`. Same-origin `iframe`/`frame` elements are traversed recursively (depth ≤ 6, like shadow roots) and their items keep normal DOM-order refs; their `selector` crosses the frame boundary with ` \|> ` (shadow boundaries keep ` >> `), e.g. `#pay-frame \|> body > button:nth-of-type(2)`, chaining further ` \|> ` for nested frames, and every in-page resolver understands it. An item's `rect` is always in TOP-LEVEL viewport coordinates (frame rect plus each ancestor `frameElement`'s offset), which is also the space `click`/`type` dispatch in; `content` gathers readable frame body text after the top document's. A cross-origin, detached or sandboxed frame is skipped silently. Output kept under ~50 KB for a normal page (element text capped ~120 chars). **`rects: true`** adds `rect` to every item: the element's viewport-relative box in rounded CSS px at the page's CURRENT scroll (the same space `click`/`type` dispatch in). **`viewportOnly: true`** keeps only items whose box intersects the live viewport; refs are still numbered over the unfiltered DOM, so a later `click`/`type` by ref resolves exactly as without the filter. `cta_enumerate` sends both and fails with an update remedy when a paired build answers without rects. |
| `content` | `{}` or `{"offset":<chars>,"maxChars":<n>}` | `{"url","title","text":"<slice of document.body.innerText>","offset":<start>,"totalChars":<n>,"truncated":bool,"nextOffset":<n|null>}` | `maxChars` defaults to 20000 and is capped at 200000. `truncated` is true when text remains after this slice, and `nextOffset` is the offset to request for the next one — a long page can be read in full instead of silently losing the tail. |
| `read_text` | same as `content` | same as `content` | alias — the server may send either name |
| `click` | `{"ref":1}` or `{"selector":"css"}`, plus optional `"button":"left\|right\|middle"`, `"clicks":1\|2`, `"modifiers":["alt","ctrl","meta","shift"]` | `{"tabId":<id>,"x":..,"y":..,"url":...,"title":...,"changed":bool,"openedTabs":[<id>,...],"button":"left","clicks":1}` | one in-page **aim** evaluation before anything is sent: resolves the element (extension remembers the last snapshot's ref->selector map per tab; if it cannot resolve, `ok:false` error `"snapshot stale — run snapshot again"`) and — for a ref — verifies the snapshot's stored tag/text, refusing with the same snapshot-stale error on drift (a `textarea` or contenteditable's text is its value, so text is not compared there — only the tag); clamps the click point into the element's own box, then the viewport, and hit-tests by descending each open shadow root from `document.elementFromPoint` (the top document only ever returns the shadow host for a point inside its tree) — if the real hit is neither the element, a descendant, nor a wrapper ancestor the op FAILS with `click point blocked by overlay: <hitTag> "<hitText>"` and no mouse event is dispatched. Otherwise the pointer is moved to the aimed point along a short jittered approach path (modifiers, if any, are held down first; the dispatched point may sit up to 2 px off the centre inside a measured element, and `x`/`y` in the reply are the dispatched point), the button is pressed, held briefly and released, then the page location is read back after a short settle: `url`/`title` are post-click values (fall back to pre-click when the read-back failed) and `changed` is true when either changed, when a content signature changed (an in-place DOM update with no navigation), or when the read-back failed. Tab membership is recorded before the click and again after the settle, so `openedTabs` lists every tab the click opened (an empty array when none) and `changed` is true when any tab opened. An opened tab is NEVER auto-granted — a page must never be able to widen the allowlist; the extension remembers `opener -> opened` so `tab close` is allowed on it, and closing it drops that memory. Pointer options are optional and default to `left` / `1` / no modifiers: `button` is left, right or middle; `clicks: 2` is a double-click (press/release at clickCount 1, then press/release at clickCount 2); `modifiers` aliases control→ctrl, cmd/command/win→meta, option→alt and apply the CDP bitmask (Alt 1, Ctrl 2, Meta 4, Shift 8) to press and release, with `buttons` set only while held (left 1, right 2, middle 4; 0 on release). Unknown options are refused before any input: `unsupported button: X (left, right, middle)` and `unsupported clicks: N (1 or 2)` |
| `rect` | `{"ref":1}` or `{"selector":"css"}` | `{"tabId":<id>,"x":..,"y":..,"rect":{"x":..,"y":..,"w":..,"h":..},"url":...,"title":...,"tag":"...","text":"..."}` | measure-only aim: resolves the element and runs the same drift gate and hit test as `click`, but dispatches **no** input. `x`/`y` are the clamped dispatch point; `rect` is the element's viewport-relative box at the page's CURRENT scroll. Refusals are the click refusals (`snapshot stale — run snapshot again`, `element is completely outside the viewport: <selector>`, `click point blocked by overlay: <hitTag> "<hitText>"`) |
| `type` | `{"ref":1,"text":"...","submit":false}` | `{"tabId":<id>,"typed":<n>,"submit":bool,"cleared":bool,"value":"..."}` | refuses a control that never holds text (button, checkbox, radio, select, file/range/color input) with `element does not accept typed text: <selector>` BEFORE any click is dispatched; refuses a `disabled` or read-only field with `element is disabled or read-only: <selector>`; focus element (click), clear existing value for inputs (unless contenteditable set), then one `Input.dispatchKeyEvent` keydown/keyup pair per character at an uneven cadence with Shift held around uppercase and shifted symbols (`Input.insertText` only for a character with no key mapping), and if `submit` true send Enter keydown+keyup; `value` is the field's actual value (contenteditable: innerText, capped 300 chars), captured after typing and before any submit-Enter |
| `key` | `{"key":"Enter"}`, optional `"modifiers":["ctrl"]`; `key` may be an inline combo such as `"Ctrl+Shift+T"`, `"Cmd+A"` or `"Meta+Enter"` | `{"tabId":<id>,"key":"...","modifiers":["ctrl"]}` | dispatched via debugger `Input.dispatchKeyEvent` with proper keyCode/code mapping. Named keys: Enter, Tab, Escape, Backspace, Delete, Space, ArrowUp/Down/Left/Right, Home, End, PageUp, PageDown, Insert, F1–F12. A single printable character is accepted (key=char, `code` = `Key<U>` for letters and `Digit<n>` for digits, else `""`; vk = the uppercase char code). A combo is split on `+`: every token but the last must be a modifier and unions with `args.modifiers`; the last is the key. `text` is sent only when no Ctrl/Meta modifier is held, so a shortcut does not insert the letter. Modifiers are also dispatched as their own rawKeyDown/keyUp pairs around the key, and the bitmask is applied to both keyDown and keyUp. Unknown name → `unsupported key: X (named keys, a single character, or a Ctrl/Cmd/Alt/Shift combo)`; unknown modifier → `unsupported modifier: X (Alt, Ctrl, Meta, Shift)`. |
| `hover` | `{"ref":1}` or `{"selector":"css"}` | `{"tabId":<id>,"x":..,"y":..,"tag":"...","text":"..."}` | same resolve → drift gate → aim/hit-test path as `rect`, then an approach path of `Input.dispatchMouseEvent {type:"mouseMoved"}` events ending on the aimed point; no click and no content signature. Refusals are the click refusals (`snapshot stale — run snapshot again`, `element is completely outside the viewport: <selector>`, `click point blocked by overlay: <hitTag> "<hitText>"`). |
| `drag` | `{"fromRef":1}` or `{"fromSelector":"css"}` (one required), `{"toRef":2}` or `{"toSelector":"css"}` (one required), optional `"steps":12` | `{"tabId":<id>,"from":{"x":..,"y":..},"to":{"x":..,"y":..},"steps":12}` | each side resolves through `resolveSelector` and the snapshot freshness gate, then aim; an approach path to the from point, `mousePressed` left there (`buttons:1`), `steps` interpolated `mouseMoved` events with `buttons:1` (clamped 2..60, default 12), `mouseReleased` at the to point. A missing side is the normal resolve-miss sentence. |
| `select` | `{"ref":1}` or `{"selector":"css"}`, plus exactly one of `"value":".."` (exact), `"label":".."` (exact on trimmed text), `"index":0` (0-based, default 0) | `{"tabId":<id>,"value":"..","label":"..","index":0,"changed":bool}` | a non-`<select>` target → `element is not a <select>: <selector>`; a disabled one → the existing disabled sentence. Sets `el.selectedIndex`, then dispatches bubbling `input` and `change`. No match → `no option matches value "X" (<select> has N options)`. |
| `upload` | `{"ref":1}` or `{"selector":"css"}`, `"files":["/abs/a.png", ...]` | `{"tabId":<id>,"count":2,"names":["a.png","b.png"]}` | the target must be `input[type=file]` → else `element is not a file input: <selector>`; 1..10 non-empty absolute paths (`/…` or `C:\…`) → else `files must be 1..10 absolute paths`. Resolved to a RemoteObject (`Runtime.evaluate`, `returnByValue:false`), then `DOM.enable` + `DOM.setFileInputFiles {files, objectId}`. `names` are basenames. Firefox: no `DOM.setFileInputFiles` exists, so the driver fetches the bytes from the native host (`chrome.runtime.sendNativeMessage(..., {type:"filedata", paths})` → `[{name, type, dataB64}]`) and attaches them in-page — `File` objects through a `DataTransfer`, `el.files` assigned, bubbling `input` then `change` dispatched. Without host bytes the op is refused with `upload needs file bytes from the native host ({type:filedata}) — ...`. |
| `evaluate` | `{"expression":"...","awaitPromise":false,"timeoutMs":5000}` | `{"tabId":<id>,"type":"string","value":...,"truncated":bool}` | expression 1..20000 chars → else `expression is required (max 20000 chars)`. `Runtime.evaluate {expression, returnByValue:true, awaitPromise, userGesture:true}`, with `timeout` forwarded when `timeoutMs` is set (100..30000). `exceptionDetails` → `evaluate failed: <exception text>`. `value` is the JSON value when present, else the RemoteObject `description`; serialization is capped at 100000 chars with `truncated:true`. |
| `wait` | `{"selector":"css","text":"...","timeoutMs":5000,"intervalMs":100}` | `{"tabId":<id>,"found":bool,"elapsedMs":<n>,"url":...,"title":...}` | selector or text is required → `wait requires selector or text`. Polls an in-page async IIFE with the shared `q()` resolver for `selector`, `document.body.innerText.indexOf(text) !== -1` for `text`; `timeoutMs` clamped 100..30000, `intervalMs` clamped 50..1000. A timeout is `found:false`, NOT an op error. |
| `dialog` | `{"accept":true,"promptText":"..."}` | `{"tabId":<id>,"handled":true,"accepted":bool}` | `Page.enable` is armed by the watch and the per-op debugger path, so `Page.javascriptDialogOpening`/`Closed` track open dialogs per tab. While one is open, ANY other op on that tab is refused with `page dialog open (<type>): <message> — call the dialog op to accept or dismiss it`; this op sends `Page.handleJavaScriptDialog {accept, promptText}`. |
| `scroll` | `{"direction":"up\|down","amount":<px>}` | `{"tabId":<id>,"direction":"...","amount":<px>}` | mouse wheel, split into 2..6 ticks whose deltas sum to `amount`, each a few ms apart |
| `screenshot` | `{"format":"png"}` | `{"base64":"<jpeg bytes b64>","format":"image/jpeg","width":<w>,"height":<h>}` | `chrome.debugger` `Page.captureScreenshot` (png intermediate), then re-encoded to JPEG quality 0.8 with the long edge capped at 1024 px — larger captures are downscaled, and a capture already ≤1024 px is STILL re-encoded for consistency, so the delivered bytes are always JPEG ≤1024 px on the long edge. `width`/`height` are the DELIVERED dimensions. Args and errors unchanged: `format` other than `png` → `unsupported screenshot format: ...`; no image data → `screenshot returned no image data`. |
| `network` | `{"url":"substring filter","requestId":"...","max":100,"clear":false}` | without `requestId`: `{"watching":bool,"entries":[{"id","url","method","type","startedAt","status","statusText","mimeType","resourceSize","encodedSize","durationMs","fromCache","failed"}]}`; with `requestId`: `{"watching","entry","body","base64Encoded","bodyTruncated"}`; with `clear:true`: `{"tabId":<id>,"cleared":true}` | read-only over the capture ring (see Watch capture); body via `Network.getResponseBody`, raw body capped 65536 chars; `max` clamped 1..300, entries insertion order, newest last. `clear:true` empties the ring instead of listing. With capture disabled it is refused with `capture is off — enable it in the side panel`. |
| `download` | `{"url":"https://...","filename":"sub/f.png","waitMs":30000,"waitFor":"complete","interceptPageDownloads":false,"clear":false}` | `{"id":<n>,"filename":"<absolute landed path>","url":"...","finalUrl":"...","state":"complete","danger":"safe","error":"...","bytesReceived":<n>,"fileSize":<n>,"mime":"...","waitedMs":<n>,"notes":[...]}`; with `clear:true`: `{"cleared":true}` | browser-global (no page driving, no debugger) but still arrives on a granted tab and runs under the tab lock like every op except `dialog`. `url` required, `http(s)` or `data:` only → else `download requires url (http(s) or data:)`. `filename` is relative to the browser's Downloads directory — a leading `/`, a drive letter, or any `..` segment is REFUSED (`download filename must be relative to the Downloads directory ...`), never silently sanitized. `waitMs` clamped 0..120000 (default 30000): the extension polls `chrome.downloads.search({id})` every ~250 ms until the item is `complete`/`interrupted` or the wait elapses; `waitFor:"started"` returns at the first `in_progress` sighting. Starts with `chrome.downloads.download({url, filename?, saveAs:false, conflictAction:"uniquify"})` — `saveAs:false` never shows a picker regardless of the user's browser setting; the filename argument is omitted when absent. Every download is tracked in a capped in-memory map (last 50, fed by `onCreated`/`onChanged`); `clear:true` empties it and replies `{cleared:true}`. Honest caveats ride in `notes`: an armed interceptor (`interceptPageDownloads:true` — see below), `dangerous download pending user acceptance in Chrome UI — cannot be auto-accepted from a service worker` whenever `danger` is neither `safe` nor `accepted` (the extension reports it; it NEVER silently accepts), and the Firefox limits note. Without the `downloads` permission the op fails with `downloads API unavailable — ...` (background.js loads regardless). PAGE-initiated downloads keep the browser's own behaviour by default: the "Ask where to save"/save-as picker for a page download cannot be suppressed by any extension API. When the op passes `interceptPageDownloads:true`, a persistent Chrome-only `onDeterminingFilename` listener (registered only if the API exists) matches the armed URL, suggests the armed filename with `conflictAction:"uniquify"`, cancels the page download, and re-downloads the URL with `saveAs:false` — the re-download's id is adopted as the op's download. Unarmed, the listener calls a bare `suggest()` so other downloads are untouched. At startup (guarded, Chrome-only) the extension calls `chrome.downloads.setUiOptions({enabled:false})` so page downloads that do run stay quiet. Firefox: same op minus the interceptor and UI control (notes say so); there is no `acceptDanger` either. |
| `console` | `{"level":"...","source":"...","max":100,"clear":false}` | `{"watching":bool,"entries":[{"at","level","source","text","url","line"}]}`; with `clear:true`: `{"tabId":<id>,"cleared":true}` | read-only over the capture ring (see Watch capture); `source` is one of `console` (Console API calls), `exception` (uncaught page errors) or `browser-log` (CDP `Log` entries); `max` clamped 1..300, newest last. `clear:true` empties the ring instead of listing. With capture disabled it is refused with `capture is off — enable it in the side panel`. |

`"Another debugger is already attached"` errors are turned into a clear error
string naming the tab and the remedy (close DevTools / detach the other
client).

### Watch capture — network + console

Capture is controlled by `chrome.storage.local` key `captureSettings`:
`{"enabled":false,"max":300,"network":false,"console":false}`. Every read
and write sanitizes it — bools default **false** (capture is opt-in, so no
debugger stays attached unless the user asks for it), `max` is clamped
20..300. With
`enabled` off, or both type toggles off, no persistent debugger is armed and
no banner stays up between ops; ops then attach and detach through the
per-op `withDebugger` path instead.

When enabled, the first op that targets a granted tab attaches
`chrome.debugger` and **stays attached** while the tab is driven: passive
capture of requests, console calls, uncaught exceptions and browser log
entries into per-tab ring buffers (`max` entries each, oldest evicted).
Only the enabled domains are armed (`Network.enable` when network capture is
on, `Runtime.enable` + `Log.enable` when console capture is on);
`Page.enable` is always armed so JavaScript dialogs can be tracked.
`navigate` with `newTab: true` arms the watch before it waits for load, so
that first page load is captured too.

- Events collect only while the tab is **granted**; unticking it in the side
  panel detaches the debugger and drops its capture. Re-granting re-arms on
  the next op.
- A navigation keeps the watch and the ring: network request ids are unique
  for the whole debugger session, not per page, so entries accumulate across
  navigations on the tab.
- Rings are persisted across MV3 service-worker suspension in
  `chrome.storage.session` under `captureRing:<tabId>` → `{net:[], console:[]}`,
  written debounced (~300 ms) after each mutation and hydrated before a
  `network`/`console` read. The key is deleted on tab removal or replacement,
  and a cold worker with no persisted ring starts empty and re-arms on the
  next op — every result carries a `watching` flag so the caller can tell
  when capture is live for the tab.
- `clear:true` empties the selected ring and replies `{tabId, cleared:true}`.
  With capture disabled both readers refuse with
  `capture is off — enable it in the side panel`.
- Entries are advisory, not transactions: a request still in flight has no
  `status`/`durationMs` yet, and response bodies are best-effort
  (`Network.getResponseBody` fails once the renderer has dropped the body,
  e.g. for streamed or discarded responses).

Chrome's "started being debugged" banner therefore stays up while a tab is
being driven — that persistent session is what feeds `network` and
`console`. DevTools open on the tab still prevents (re)attach and keeps the
existing remedy error.

## Side panel ↔ background (v2)

`background.js` owns the messages and state; `sidepanel.*` renders. Panel →
background (`chrome.runtime.sendMessage`):

- `{type:"panel-state"}` → `{type:"panel-state", state, detail, version,
  protocol:2, hub:{origin,port,mode}|null, hubPort, hubVersion,
  servers:[{server,project,dir,port,status,version,tabs}],
  grants:{"<serverId>":[ids]}, capture:{enabled,max,network,console},
  activeTabId, ops:[entries]}` where `ops` is the last 50 settled
  `{at, op, tabId, server, project?, ok, ms, error?}` entries, newest first.
- `{type:"grant", server, tab, allow}` → the checkbox: the write lands in that
  server's grant set only (persisted, badge + watches recomputed, that server's
  hello rescheduled), then the panel-state reply.
- `{type:"revoke-server", server}` → clears that project's grants (and the
  watches no server still holds), then the panel-state reply.
- `{type:"revoke-all"}` → the same across every server.
- `{type:"capture", settings:{enabled,max,network,console}}` → sanitizes,
  persists and applies the global settings (disabling drops the watches), then
  the panel-state reply.
- `{type:"repair"}` → clears the stored `hub` and asks the native host again
  (grants survive); replies a status.
- `{type:"get-status"}` → `{type:"status", state, detail, version}`.

Background → panel broadcasts, each best-effort (`sendMessage` in try/catch,
ignored when no panel is open): `{type:"state", state, detail}`,
`{type:"servers", servers}`, `{type:"grants", grants}`, `{type:"active",
tabId}` when an op starts and `{type:"active", tabId:0}` about 1.5 s after it
settles, `{type:"oplog", entry}` per settled op, and `{type:"capture",
settings}` after a settings change.

The toolbar badge shows the number of DISTINCT granted tabs across projects
(`chrome.action.setBadgeText({text: n ? String(n) : ""})`, background
`#ff5e1f`), on boot and on every grant change.

Panel UI: the hub card shows `hub <port> · N projects` (or "hub unavailable")
with a `Re-pair` button; one expandable `<details>` card per project from
`hub_state` shows the project name, directory, `connected`/`stopped` state and
the extension version last announced, and expands to that project's tab list
with its own checkboxes and its own `Revoke all`. The capture card is global.
The op log card (`<details>`) lists newest first: time · op · project · tab ·
ok/fail · ms, with the error text. There is no scan button and no
origin/token form.

## Security rule

**The extension refuses ANY op on a tab whose id is not in the grant set of the
server that sent the op**, with error text `tab <id> is not granted for
takeover`. Project A's tick can never authorize project B's op, and A's tab
inventory is never put in B's hello.

Two exceptions exist. `navigate` with `newTab: true` carrying no tab id acts on
no existing tab, and the tab it creates is granted at creation to the asking
server only. And `tab` with `action: "close"` may close an ungranted tab that a
click from that same server opened: that tab is the extension's own orphan,
never auto-granted, and closing it drops the opener -> opened memory.

The extension also re-verifies the tab still exists before acting. It never
follows op instructions that would exfiltrate page data anywhere except back
over the hub socket.

`chrome.tabs.onRemoved` evicts the dead id from every server's grant set (Chrome
reuses ids), deletes its snapshot keys and drops its watch. `chrome.tabs.onReplaced`
migrates a grant from the removed id to the added one in every set that had it,
drops the removed id's state, and reschedules hello.

## Native messaging hub leg (extension ↔ com.ogcode)

A separate leg from the WebSocket protocol above: it hands the extension the
local hub's coordinates and carries no page data. Chrome launches the native
messaging host when the extension calls
`chrome.runtime.connectNative("com.ogcode")`; each direction is a UTF-8 JSON
message framed per Chrome native messaging — a 4-byte little-endian unsigned
length prefix, then that many bytes.

The extension asks when no `hub` is stored, or when the stored hub has refused
a series of handshakes (throttled), and on `Re-pair`. One attempt is memoised
while it is in flight; a failed attempt is cooled down for 5 s. Request:

```json
{"type":"hub"}
```

Reply — success (the host has ensured the hub is running; `port` + `key` are
the live values from `~/.ogcode/hub.json`):

```json
{"ok":true,"port":7800,"key":"<64 hex chars>","version":"1.5.0"}
```

Reply — failure:

```json
{"ok":false,"error":"<human readable>"}
```

On success the extension stores `hub = {origin:"http://127.0.0.1:<port>",
key:"<key>", mode:"native"}`, disconnects from the port, and dials
`/api/hub` with the `ogcode-key-<key>` subprotocol (no key in the URL) with
the retry/backoff described above. An `ok:false`
reply, a reply without a usable port + key, 8 s of silence, or a host that is
not installed leaves the extension on "no ogcode app" until the next attempt.
