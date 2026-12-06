# ogweb

A Chrome MV3 companion extension for ogcode: it connects to a locally running
ogcode server over a WebSocket bridge and lets the server-side **agent view and
drive your real Chrome tabs** — the logged-in session, your actual browser.
Access is strictly opt-in per tab.

**Load it:**

1. Open `chrome://extensions`
2. Enable **Developer mode** (top right)
3. Click **Load unpacked** and select this `browser-extension/` directory
4. Open the panel: click the extension's toolbar icon (or Chrome's puzzle-piece
   menu — click the pin first to keep it visible).

**Pair it:**

1. In ogcode, print the pair URL — it looks like
   `ws://localhost:7801/api/browser/bridge?token=<hex>`
2. In the side panel, paste that whole URL into **Server origin** (the token
   fills itself), or paste the origin (`http://localhost:7801`; `ws://` works
   too) into **Server origin** and the hex `<token>` into **Pair token**
3. Press **Connect**. The status line turns green when the bridge is up; it
   reconnects automatically with backoff if the server restarts.
4. In **Open tabs**, tick **allow** on every tab you want ogcode to control.
   (A tab ogcode itself opens — a navigate with `newTab` — is granted
   automatically and shows up ticked here; untick it to lock the agent out.)
   Tabs are grouped per Chrome window (`Window N · K tabs`), a search box
   filters by title or URL, the tab currently being driven is marked
   `driving`, and **Revoke all** clears every grant at once. The toolbar badge
   shows how many tabs are granted.

### Automatic pairing (native messaging host)

If nothing is paired yet, the extension first tries to pair itself with a
locally running ogcode app — no pasting: it asks the ogcode native messaging
host (`com.ogcode`) once for the local pair token, stores the origin and
token it got back exactly like a manual paste, and connects. This needs the
host registered, which happens automatically when the ogcode server boots
(or manually with `ogcode native-host install`). Pasted credentials always
win: with an origin and token already stored, the native host is never
contacted. When the host is missing, silent for 5s, or reports no running
ogcode server, the extension falls back to the manual paste steps above,
says so on its status line, and does not retry — the single attempt is
in-memory only (no extra storage key), so a service worker restart tries
again exactly once.

**Granting a tab** is what makes any op on it possible. Untick it at any time
and the agent is immediately locked out — the allowlist is re-checked on every
operation, not once at connect.

### The yellow "started being debugged" banner

Browser ops attach Chrome's remote debugger to the tab (`chrome.debugger`),
which always shows Chrome's own banner:
*"ogweb started debugging this browser"*. That is expected
and unavoidable — Chrome shows it to any tool with debugger access. The first
op on a tab also arms a persistent debugger session (see the wire protocol's
"Watch capture") that feeds network and console capture for the takeover
tools, so the banner stays up while that tab is being driven. Clicking
**Cancel** dismisses the debugger and the in-flight op fails with a
"debugger detached" error; the next op re-attaches (and re-arms capture). The
banner appears once per debugger attach, not once per extension.

### Click, type and snapshot (v1.3.0; measured snapshots, pointers and forms v1.4.0)

- **Every snapshot item carries a working selector.** The id when it is
  unique, otherwise an ancestor chain (`:nth-of-type` where needed), with
  ` >> ` segments across open shadow roots — the same form every later op
  resolves, so a `ref` from a snapshot always has something to fall back on.
- **Clicks aim before they fire.** One in-page re-check verifies the element
  still matches the snapshot (tag **and** visible text), clamps the click
  point into the element's own box and the viewport, and hit-tests through
  open shadow roots. An element covered by an overlay is refused —
  `click point blocked by overlay: <hitTag> "<hitText>"` — and nothing is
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
  opt-in, so ordinary snapshots keep their compact shape — and `cta_enumerate`
  uses them to measure every visible CTA in one in-page evaluation.
- **Snapshots reach into frames and can be measured elsewhere on the page.**
  Same-origin iframes are traversed (depth ≤ 6); their items' selectors cross
  the frame boundary with ` |> ` (shadow roots keep ` >> `), and every rect
  stays in top-level viewport coordinates. `snapshot` also takes
  `"scroll": {"x","y"}` — applied with `window.scrollTo` before anything is
  measured — and `"viewport": {"w","h","dpr"}`, emulated around the
  measurement and restored afterwards; the reply's `viewport` reports `dpr`
  and whether it was `emulated`.
- **Tabs have a lifecycle.** `browser_tab` closes, reloads or moves a granted
  tab back/forward. A click that opens a new tab reports it in `openedTabs`;
  that tab is never granted automatically — tick it in the panel to drive it,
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
  releases on the other — sliders, sortable lists and drop zones work.
- **Keys support combos.** `key` takes the full named-key set (Enter, Tab,
  Escape, Backspace, Delete, Space, arrows, Home, End, PageUp, PageDown,
  Insert, F1–F12), a single printable character, or an inline combo such as
  `Ctrl+Shift+T`, `Cmd+A` or `Meta+Enter`; a `modifiers` array unions with the
  combo. A shortcut does not insert its letter as text.
- **Forms have first-class ops.** `select` chooses a `<select>` option by
  value, label or index and fires input/change; `upload` sets 1..10 absolute
  local file paths on a file input, bypassing the picker; `wait` polls for a
  selector or visible text and returns `found:false` on timeout rather than
  failing; and `dialog` accepts or dismisses an alert/confirm/prompt — while
  one is open, every other op on the tab is refused with
  `page dialog open (<type>)`.
- **Scripting escape hatch.** `evaluate` runs a JavaScript expression in the
  page (returned by value, promises awaited, optional timeout) for what the
  structured ops cannot reach.
- **Capture is controllable.** The side panel's capture card turns network
  and console capture on or off and sets the ring size (20..300); with
  capture off the tools refuse with `capture is off — enable it in the side
  panel`, and no debugger banner stays up between ops. `browser_network` and
  `browser_console` also take `clear:true` to empty their ring. Rings survive
  service-worker suspension (persisted in session storage) and are dropped
  with the tab.
- **The panel shows what is happening.** Granted tabs are grouped per window
  with a search filter, a `driving` marker on the active tab and a **Revoke
  all** button; an op log lists recent ops with ok/fail and timing, and the
  toolbar badge counts granted tabs.

### Security model

- **Per-tab allowlist.** Every op carries the target tab id; ops on ungranted
  tabs are refused (`tab <id> is not granted for takeover`) before anything
  else happens. New tabs are ungranted by default — except a tab ogcode
  itself opened for the agent (navigate with `newTab`), which is granted at
  creation and listed in the panel so you can untick it like any other.
  The one op that needs no granted tab is that same navigate-newTab: it acts
  on no existing tab. A tab a click opens is likewise never auto-granted — it
  is reported in `openedTabs`, and `browser_tab` may close it (the
  extension's own orphan) without that widening the allowlist.
- **Local pairing.** The WebSocket only ever dials the origin you entered,
  with the pair token in the query — no other endpoint, no telemetry, no
  external requests of any kind (vanilla JS, no npm, no build step).
- **Data flows one way.** Page data (snapshot, content, screenshots, the
  network/console capture the agent can read with `browser_network` and
  `browser_console`) returns over the same paired WebSocket only. Ops cannot
  make the extension send anything anywhere else.
- **Existence re-check.** If a granted tab was closed, the op fails instead of
  acting on a recycled tab id.
- **You can watch it.** The debugger banner, the panel's status line, and the
  allowlist toggles are live: nothing runs on a tab you have not ticked.

### Storage keys (`chrome.storage.local`)

| key | value |
|---|---|
| `serverOrigin` | server origin string, e.g. `http://localhost:7801` |
| `pairToken` | hex pair token |
| `grantedTabs` | array of granted tab ids (cleared on browser start — tab ids renumber) |
| `bgConnected` | `true` after Connect (lets the worker self-reconnect) |
| `pairMode` | `"native"` (credentials from the ogcode app; may be refreshed when they stop working) or `"manual"` (pasted — never overwritten) |
| `captureSettings` | `{enabled, max, network, console}` — capture switches and ring size (`max` clamped 20..300, bools default true), owned by the panel's capture card |

`chrome.storage.session` holds `captureRing:<tabId>` → `{net:[], console:[]}` so
network/console rings survive service-worker suspension; the key is deleted
when the tab closes or is replaced.

### Troubleshooting

- **"cannot attach debugger to tab N: another debugger is already attached"** —
  DevTools is open on that tab (or another debugger client holds it). Close
  DevTools and retry.
- **"snapshot stale — run snapshot again"** — the page changed since the last
  numbered snapshot; the agent re-runs `snapshot` and new refs map cleanly.
- **"click point blocked by overlay: ..."** — something covers the element at
  the aimed point (modal, cookie bar, sticky header); the agent takes a fresh
  snapshot and picks a visible control instead.
- **"element is disabled or read-only: ..."** — the field cannot take typed
  input; pick a different control or enable it via the page's own UI.
- **"capture is off — enable it in the side panel"** — network/console
  capture is disabled in the panel's capture card; turn it on there before
  reading the rings.
- **"page dialog open (<type>): ..."** — an alert/confirm/prompt is blocking
  the tab; answer it with `browser_dialog` (accept or dismiss) before any
  other op.
- **"unsupported button/clicks/key/modifier: ..."** — the pointer, key or
  combo name is outside the documented set; use the names listed above.
- **Connection loops** — check the origin (no trailing path), and that the
  ogcode server is running on that port; the status line shows the retry
  countdown. If the server rotated its token, press **Re-pair**: it keeps the
  tab grants, clears the pair, and asks the ogcode app for a fresh token. A
  native-paired connection also refreshes itself after repeated handshake
  failures (throttled), and rotates to another running ogcode server when the
  app advertised more than one — a pasted token is never rewritten.

### Files

| file | role |
|---|---|
| `manifest.json` | MV3 manifest (debugger, tabs, sidePanel, storage, nativeMessaging, alarms) |
| `background.js` | service worker: WebSocket bridge, allowlist gate, and every op (`navigate`, `snapshot`, `content`, `tab`, `click`, `rect`, `hover`, `drag`, `type`, `key`, `select`, `upload`, `evaluate`, `wait`, `dialog`, `scroll`, `screenshot`, `network`, `console`) |
| `sidepanel.html/.js/.css` | pairing UI (accepts the ws(s) pair URL), Re-pair, status line, per-tab allowlist with search/grouping/Revoke all, capture card, op log |
| `PROTOCOL.md` | the wire contract (the Go mirror implements the same shapes) |
| `native_pair.test.js` | self-contained harness for the auto-pair + hello handshake — `node native_pair.test.js` |
| `pipeline.test.js` | snapshot-pipeline pin harness — `node pipeline.test.js` |
| `sidepanel.test.js` | pairing-input pin harness — `node sidepanel.test.js` |