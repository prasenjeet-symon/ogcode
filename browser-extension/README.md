# ogweb

A Chrome MV3 companion extension for ogcode: it connects once to the local
**ogcode hub** and lets the agent of every project server on your machine
**view and drive your real Chrome tabs**: the logged-in session, your actual
browser. Access is strictly opt-in per tab, per project.

**Firefox:** the same sources build as a Firefox MV3 package with a DOM driver in place
of the debugger API: see `FIREFOX.md` for `make extension-firefox`, the install
steps and the parity gaps.

**Load it:**

1. Open `chrome://extensions`
2. Enable **Developer mode** (top right)
3. Click **Load unpacked** and select this `browser-extension/` directory
4. Open the panel: click the extension's toolbar icon (or Chrome's puzzle-piece
   menu; click the pin first to keep it visible).

**Connect it:**

1. Start ogcode in a project (`ogcode serve`). `serve` brings the hub up on
   `127.0.0.1:7800` if it is not already running; a one-shot `ogcode run`
   does not. The hub also comes up on demand: opening the panel asks the
   native host for the hub, and the host spawns it when it is not answering.
2. Open the side panel. The extension asks the ogcode native messaging host
   (`com.ogcode`) for the hub's port and key: no token to paste, no scan.
   The hook reads `~/.ogcode/hub.json` and spawns `ogcode hub` if needed, so
   opening the panel is enough. The hub line reads `hub 7800 · N projects`.
3. Each running project appears as its own card (name, directory,
   `connected`/`stopped`) straight from the hub. Expand a card and tick
   **allow** on every tab that project may control. A tab ogcode itself opens
   (a navigate with `newTab`) is granted to that project automatically and
   shows up ticked there; untick it to lock that agent out. The tab currently
   being driven is marked `driving`, and each card's **Revoke all** clears
   only that project's grants. The toolbar badge counts distinct granted tabs
   across projects.

One socket, one key, every project: the hub multiplexes the unchanged
per-project bridges, so project servers need no change and the panel never
lists dozens of tokens.

### The native host request (`{type:"hub"}`)

The extension asks the ogcode native messaging host once, when no hub is
stored or after the stored hub has refused a series of handshakes (throttled
to one attempt per minute). The host answers `{ok:true, port, key, version}`
and the extension stores `hub = {origin, key, mode:"native"}`, then dials
`ws://<origin host>/api/hub` presenting the key as the `ogcode-key-<key>` WebSocket
subprotocol (never a URL query parameter). This needs the host registered, which
happens automatically when the ogcode app boots (or manually with
`ogcode native-host install`). An attempt is memoised while in flight and
cooled down for 5 s after a failure, so a reconnect storm cannot spawn the
host repeatedly. `Re-pair` in the panel clears the stored hub (grants survive)
and asks the host again: the recovery path after `ogcode hub rotate-key`.

**Granting a tab** is what makes any op on it possible. Untick it at any time
and the agent is immediately locked out; the allowlist is re-checked on every
operation, not once at connect.

### The yellow "started being debugged" banner

Browser ops attach Chrome's remote debugger to the tab (`chrome.debugger`),
which always shows Chrome's own banner:
*"ogweb started debugging this browser"*. That is expected
and unavoidable: Chrome shows it to any tool with debugger access. Without
capture the debugger is attached only for the duration of an op, so the banner
flashes rather than staying up. Turning capture on in the side panel arms a
persistent session (see the wire protocol's "Watch capture") that feeds
network and console capture, and the banner then stays up while that tab is
driven. Clicking **Cancel** dismisses the debugger and the in-flight op fails
with a "debugger detached" error; the next op re-attaches. The banner appears
once per debugger attach, not once per extension.

### Click, type and snapshot (v1.3.0; measured snapshots, pointers and forms v1.4.0)

- **Every snapshot item carries a working selector.** The id when it is
  unique, otherwise an ancestor chain (`:nth-of-type` where needed), with
  ` >> ` segments across open shadow roots: the same form every later op
  resolves, so a `ref` from a snapshot always has something to fall back on.
- **Clicks aim before they fire.** One in-page re-check verifies the element
  still matches the snapshot (tag **and** visible text), clamps the click
  point into the element's own box and the viewport, and hit-tests through
  open shadow roots. An element covered by an overlay is refused
  (`click point blocked by overlay: <hitTag> "<hitText>"`), and nothing is
  clicked; the result carries the post-click `url`, `title` and a `changed`
  flag (URL/title **or** a content signature changed) so the caller can tell
  whether the click did anything, including an in-place DOM update.
- **Content can be read in full.** `browser_content` takes `offset` and
  `maxChars` and always reports `totalChars`, `truncated` and `nextOffset`,
  so a long page is read a slice at a time instead of losing everything past
  the default 20 000 characters.
- **Measuring never clicks.** The `rect` op runs the same resolve, drift
  gate and hit test and returns the element's box plus its dispatch point
  without sending any input, so one element can be measured on a real tab
  without actuating anything.
- **A measured snapshot carries boxes (v1.4.0).** `snapshot` with
  `"rects": true` adds each element's viewport-relative `rect` to the item;
  with `"viewportOnly": true` it keeps only elements that intersect the live
  viewport, while refs stay numbered over the unfiltered DOM. Both are
  opt-in, so ordinary snapshots keep their compact shape, and `cta_enumerate`
  uses them to measure every visible CTA in one in-page evaluation.
- **Snapshots reach into frames and can be measured elsewhere on the page.**
  Same-origin iframes are traversed (depth ≤ 6); their items' selectors cross
  the frame boundary with ` |> ` (shadow roots keep ` >> `), and every rect
  stays in top-level viewport coordinates. `snapshot` also takes
  `"scroll": {"x","y"}` (applied with `window.scrollTo` before anything is
  measured), and `"viewport": {"w","h","dpr"}`, emulated around the
  measurement and restored afterwards; the reply's `viewport` reports `dpr`
  and whether it was `emulated`.
- **Tabs have a lifecycle.** `browser_tab` closes, reloads or moves a granted
  tab back/forward. A click that opens a new tab reports it in `openedTabs`;
  that tab is never granted automatically; tick it in the panel to drive it,
  or close it with `browser_tab`.
- **Above-the-fold elements survive the cap.** An ordinary snapshot lists
  elements that intersect the live viewport first (refs still keep their DOM
  numbering), so a tall offscreen nav or footer can never spend the 300-element
  cap or the size trim on elements the user cannot see. The payload says
  `truncated` whenever anything was dropped.
- **Typing refuses dead fields.** A `disabled` or read-only field fails with
  `element is disabled or read-only: <selector>`; a control that never holds
  text (button, checkbox, radio, select, file/range/color input) fails with
  `element does not accept typed text: <selector>` before any click is sent.
  A successful type returns the field's final `value` (capped 300 chars).
- **Snapshots see inside shadow DOM.** Elements in open shadow roots are
  collected recursively (depth ≤ 6) and their selectors pierce the boundary
  with a ` a >> b ` segment; every item also reports its real tag (`tn`,
  lowercase) and whether it is `disabled`. More interactive elements match
  now: `[onclick]`, keyboard-focusable `[tabindex]` and `[aria-labelledby]`
  controls (labelled from their target elements), plus the menu, option,
  combobox, listbox and searchbox roles, `[aria-haspopup]` and `summary`.
- **Selects show their state.** A `<select>` item carries its current `value`
  (capped 300) and its `options` count, and a selected `<option>` carries
  `selected: true`, so a form's current choice is visible before you change it.
- **Clicks are full pointer gestures.** `click` takes `button`
  (left/right/middle), `clicks: 2` for a double-click, and a `modifiers` list
  (alt/ctrl/meta/shift, with `control`, `cmd`/`command`/`win` and `option`
  accepted as aliases); the reply echoes `button` and `clicks`. An unknown
  button or count is refused before any input is sent.
- **Hover and drag are real input.** `hover` runs the same drift gate and
  overlay hit test as a click, then sends one `mouseMoved` with no click, so
  hover menus and tooltips open. `drag` presses on one element, sends
  `steps` (2..60, default 12) interpolated moves with the button held, and
  releases on the other: sliders, sortable lists and drop zones work.
- **Keys support combos.** `key` takes the full named-key set (Enter, Tab,
  Escape, Backspace, Delete, Space, arrows, Home, End, PageUp, PageDown,
  Insert, F1–F12), a single printable character, or an inline combo such as
  `Ctrl+Shift+T`, `Cmd+A` or `Meta+Enter`; a `modifiers` array unions with the
  combo. A shortcut does not insert its letter as text.
- **Forms have first-class ops.** `select` chooses a `<select>` option by
  value, label or index and fires input/change; `upload` sets 1..10 absolute
  local file paths on a file input, bypassing the picker; `wait` polls for a
  selector or visible text and returns `found:false` on timeout rather than
  failing; and `dialog` accepts or dismisses an alert/confirm/prompt; while
  one is open, every other op on the tab is refused with
  `page dialog open (<type>)`.
- **Downloads need the `downloads` permission (2.1.0).** `browser_download` starts a browser download (`{url, filename?, waitMs?, waitFor?}`) and waits for it to finish, replying with the absolute path it landed at, its state, size and MIME type. What works: extension-initiated downloads with `saveAs:false` never show a picker, the filename is relative to the Downloads directory (absolute paths and `..` are refused), and every download the browser sees is tracked so the caller learns where the file went. What does not: a download the PAGE starts can still show the browser's own save dialog when the user's "Ask where to save" setting is on: no extension API can suppress that picker (`Browser.setDownloadBehavior` needs a browser-level connection extensions do not get). Passing `interceptPageDownloads:true` arms a narrow interceptor that cancels such a page download and re-downloads the same URL into the chosen filename without a picker; by default the extension only hides the downloads UI (`setUiOptions`) so page downloads stay quiet. A dangerous-file interstitial ("keep/discard") needs a visible browser UI to accept and cannot be auto-accepted from a service worker; the op reports the `danger` state honestly and leaves the choice to the user.
- **Scripting escape hatch.** `evaluate` runs a JavaScript expression in the
  page (returned by value, promises awaited, optional timeout) for what the
  structured ops cannot reach.
- **Capture is opt-in.** A debugger that stays attached between ops (with
  Network/Runtime/Log armed) is the clearest automation signal a page can
  observe, so capture starts OFF. The side panel's capture card turns network
  and console capture on or off and sets the ring size (20..300); while it is
  off the tools refuse with `capture is off: enable it in the side panel`,
  and no debugger banner stays up between ops. `browser_network` and
  `browser_console` also take `clear:true` to empty their ring. Rings survive
  service-worker suspension (persisted in session storage) and are dropped
  with the tab.
- **Input looks like a hand and a keyboard.** Pointer ops approach the target
  along a jittered curved path from the cursor's last position, dwell before
  pressing, hold the button, and land a couple of pixels off the exact centre
  when the element is big enough; a double-click is two real clicks. Typing
  dispatches one keydown/keyup pair per character at an uneven cadence with
  Shift held for uppercase and symbols and short pauses between words, never
  one bulk `Input.insertText`; scrolling arrives as several wheel ticks. This
  is the shape behavioural bot scoring looks for; the transport itself never
  touches the page.
- **The panel shows what is happening.** One card per project with its own
  tab allowlist, a `driving` marker on the active tab and a **Revoke all** for
  that project; an op log lists recent ops with the asking project, ok/fail
  and timing, and the toolbar badge counts distinct granted tabs.

### Security model

- **Per-tab, per-project allowlist.** Every op names the project that sent it;
  ops on a tab that project was not granted are refused (`tab <id> is not
  granted for takeover`) before anything else happens. Project A's tick never
  authorizes project B, and A's tab inventory never appears in B's hello. New
  tabs are ungranted by default, except a tab a project opened for itself
  (navigate with `newTab`), which is granted at creation to that project and
  listed in its card so you can untick it like any other. The one op that
  needs no granted tab is that same navigate-newTab: it acts on no existing
  tab. A tab a click opens is likewise never auto-granted; it is reported in
  `openedTabs`, and `browser_tab` may close it (that project's own orphan)
  without that widening the allowlist.
- **One local hub.** The WebSocket only ever dials `127.0.0.1:<hub port>` with
  the machine key from `~/.ogcode/hub.json`; no other endpoint, no telemetry,
  no external requests of any kind (vanilla JS, no npm, no build step). The hub
  itself is loopback-only and accepts the extension origin only.
- **Data flows one way.** Page data (snapshot, content, screenshots, the
  network/console capture the agent can read with `browser_network` and
  `browser_console`) returns over the same hub socket only; the hub hands it
  to the project that asked. Ops cannot make the extension send anything
  anywhere else.
- **Existence re-check.** If a granted tab was closed, the op fails instead of
  acting on a recycled tab id.
- **You can watch it.** The debugger banner, the panel's status line, and the
  allowlist toggles are live: nothing runs on a tab you have not ticked.

### Storage keys (`chrome.storage.local`)

| key | value |
|---|---|
| `hub` | `{origin:"http://127.0.0.1:7800", key:"<hex>", mode:"native"}`: the one local hub this extension dials |
| `grants` | `{"<serverId>":[tabIds…]}`: tabs allow-listed per project (cleared on browser start; tab ids renumber) |
| `captureSettings` | `{enabled, max, network, console}`: capture switches and ring size (`max` clamped 20..300, bools default **false**: capture is opt-in), global to the extension, owned by the panel's capture card |

The v1 keys (`serverOrigin`, `pairToken`, `pairMode`, `grantedTabs`,
`bgConnected`) are removed on the first boot after the 2.0 upgrade. A v1 flat
grant names no project, so it cannot be mapped onto a hub server: those grants
are dropped once and you re-tick the tabs in each project's card.

`chrome.storage.session` holds `captureRing:<tabId>` → `{net:[], console:[]}` so
network/console rings survive service-worker suspension; the key is deleted
when the tab closes or is replaced.

### Troubleshooting

- **"cannot attach debugger to tab N: another debugger is already attached"**:
  DevTools is open on that tab (or another debugger client holds it). Close
  DevTools and retry.
- **"snapshot stale: run snapshot again"**: the page changed since the last
  numbered snapshot; the agent re-runs `snapshot` and new refs map cleanly.
- **"click point blocked by overlay: ..."**: something covers the element at
  the aimed point (modal, cookie bar, sticky header); the agent takes a fresh
  snapshot and picks a visible control instead.
- **"element is disabled or read-only: ..."**: the field cannot take typed
  input; pick a different control or enable it via the page's own UI.
- **"capture is off: enable it in the side panel"**: network/console
  capture is disabled in the panel's capture card; turn it on there before
  reading the rings.
- **"page dialog open (<type>): ..."**: an alert/confirm/prompt is blocking
  the tab; answer it with `browser_dialog` (accept or dismiss) before any
  other op.
- **"unsupported button/clicks/key/modifier: ..."**: the pointer, key or
  combo name is outside the documented set; use the names listed above.
- **"Hub unreachable"**: the status line shows the retry countdown. Start
  ogcode (it brings the hub up), then let the extension reconnect; after
  repeated dead handshakes it also asks the ogcode app for the current port
  and key by itself. After `ogcode hub rotate-key`, press **Re-pair**: it keeps
  the project grants, clears the stored hub, and asks the app again.
- **No project cards**: the hub only lists projects whose servers are
  registered: run `ogcode serve` in the project directories you want listed
  (a one-shot `ogcode run` does not start the hub; the panel's native-host
  request does, via `hub.Ensure`).

### Files

| file | role |
|---|---|
| `manifest.json` | MV3 manifest (debugger, tabs, sidePanel, storage, nativeMessaging, alarms) |
| `background.js` | service worker: the one hub socket, per-project server state, the per-server grant gate, and every op (`navigate`, `snapshot`, `content`, `tab`, `click`, `rect`, `hover`, `drag`, `type`, `key`, `select`, `upload`, `evaluate`, `wait`, `dialog`, `scroll`, `screenshot`, `network`, `console`) |
| `sidepanel.html/.js/.css` | hub status + Re-pair, one expandable card per project with its own tab allowlist and Revoke all, the global capture card and the project-tagged op log |
| `PROTOCOL.md` | the wire contract (the Go mirror implements the same shapes) |
| `native_pair.test.js` | self-contained harness for the `{type:"hub"}` handshake, single socket, migration, per-server hello + result tagging: `node native_pair.test.js` |
| `pipeline.test.js` | snapshot-pipeline pin harness: `node pipeline.test.js` |
| `sidepanel.test.js` | panel pin harness (hub line, project cards, per-server ticks, op log): `node sidepanel.test.js` |