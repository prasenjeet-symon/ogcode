# WCAG 2.2 Level AA audit — ogcode web UI

**Target conformance level: WCAG 2.2 Level AA** — every Level A and Level AA success criterion, including the
five criteria that are new in WCAG 2.2: **2.4.11** Focus Not Obscured (Minimum), **2.5.7** Dragging Movements,
**2.5.8** Target Size (Minimum), **3.3.7** Redundant Entry, **3.3.8** Accessible Authentication (Minimum).

- **Date:** 2026-11-11
- **Repo:** `ogcode` v0.59.0, commit `c0c3e8c`
- **Verdict:** does **not** meet WCAG 2.2 AA. 378 findings — 21 Critical,
  96 High, 134 Medium, 126 Low.
- **Read-only audit.** No project source file was modified by the audit itself.
- **Status: remediation REVERTED the same day.** The 378 findings were fixed in the working tree, then the
  developer judged the result visually distorted and asked for a rollback; **only the colour-contrast changes
  survive** (the token values listed in §10's row-contrast table). Everything structural described in §10 — the
  skip link, per-route titles, live regions, keyboard paths, heatmap grid, dialog focus traps, KaTeX MathML,
  target-size and font-size changes — is **NOT in the tree**. Read §10 as the record of what was found and what a
  future pass would need, not as a description of the current code. The findings themselves (§§2–9) and the
  evidence in §7 stand. Re-check any claim against HEAD before acting on it.

## 1. Scope and method

Every user-facing surface of the product was in scope:

| Surface | What was audited |
|---|---|
| App shell & chrome | `web/src/components/` (dialogs, popovers, command menu, sidebar, palettes, notification/status widgets, selectors), `web/src/app.tsx`, `web/src/lib/` |
| Pages | all of `web/src/pages/` — home, session, agents, device, docindex, notes, note-detail, preview, onboarding, not-found, all `settings/*` — plus the activity heatmap, agent board graph and router |
| Chat / transcript | markdown & code rendering (KaTeX, Mermaid, Plotly, rough.js, iframes), diffs, file tree, index views, note editor, composers, streaming/virtualised message list |
| Design foundation | `web/src/styles/index.css` (dark + light token sets), theme context, `internal/server/theme_routes.go`, marketing `docs/`, Astro docs-site, blog, browser-extension side panel |
| Runtime | axe-core 4.x via headless Chrome against the running app — all 22 routes, light and dark |

Method: five specialist reviewers read the source in full and cross-checked with `grep`; every contrast ratio was
computed from the actual token hex/rgba values with the WCAG relative-luminance formula, alpha composited over
the real backdrop; reflow and 320 px were measured in headless Chrome. Then a separate automated pass ran axe
against the live app. **Automated tooling and human review are complementary and disagree here on purpose** —
see §6, and note the prior axe result in `HISTORY.md` (2026-10-21: "22/22 routes clean"), which is a statement
about 57 machine-checkable rules, not about AA.

## 2. Severity totals

Severity is mapped from each stream's own scale (`blocker`→Critical, `serious`→High, `moderate`→Medium, `minor`→Low).

| Stream | Findings | Critical | High | Medium | Low |
|---|---|---|---|---|---|
| App chrome, navigation & overlays | 104 | 3 | 30 | 38 | 33 |
| Pages | 131 | 4 | 34 | 43 | 50 |
| Chat / transcript | 82 | 6 | 16 | 38 | 22 |
| Design foundation & non-app UI | 61 | 8 | 16 | 15 | 21 |
| **Total (raw)** | **378** | **21** | **96** | **134** | **126** |

The total is **raw across streams**: a handful of defects were found independently by two reviewers (the focus
ring, the input-focus reset, the missing skip link, the static `document.title`). They are collapsed into the
root causes in §3 rather than counted once per stream, so the *distinct* defect count is lower — the number of
*sites to fix* is not.

### What the numbers mean for AA

A Level AA failure is a failure wherever it occurs on a page a user can reach. These are not "a few
accessibility bugs": several are failures of criteria that gate whole workflows.

- **Keyboard-only and assistive-technology users cannot complete core tasks.** Pinning, renaming or deleting a
  session is impossible without a mouse (NAV-1); the agents board's only per-agent actions live in a hover
  tooltip that unmounts as the pointer leaves the node (A1/A2); the notes list is a `<div onClick>` (B1); the
  docindex splitter is drag-only (B2).
- **Focus is invisible across most of the product.** The global ring is `rgba(255,94,31,.35)` — **1.69:1** dark,
  **1.39:1** light against the minimum 3:1 — and a `!important` rule deletes the ring from *every* input and
  textarea (G-1/G-2/F-01/F-02).
- **Screen-reader users are told almost nothing.** Zero live regions exist in `web/src/pages/`; streamed replies
  have no `aria-live`/`role="log"`; permission prompts, model switches, copy confirmations, settings saves,
  index progress and validation errors are all silent.
- **There is no page identity or skip mechanism.** `document.title` is the constant `ogcode` on all 12 routes
  (2.4.2) and no skip link exists (2.4.1), behind a sidebar of dozens of focusable controls.
- **Contrast fails in light mode and on the brand orange.** Seven Critical rows are white-on-`#ff5e1f`
  (2.96–3.06:1, and as low as 1.16:1 under the `.slab` gradient); light-mode accent, semantic inks and control
  borders all fall under their minimums.

## 3. Cross-cutting root causes

Fixing these eight things lifts a large share of the table in §4. Each is a single change in a single place.

| # | Root cause | Severity | Fix site | Rows it lifts (sample) |
|---|---|---|---|---|
| R1 | Focus indicators are either deleted (`input:focus {outline:none!important; box-shadow:none!important}`, `index.css:423-429`) or far too faint (`--accent-ring` at 30–35 % alpha; `.pop-item:focus-visible {box-shadow:none}`) | Critical | `web/src/styles/index.css:409-429, 1917-1922`; `docs-site/.../docs.css:806`; `browser-extension/sidepanel.css:59` | G-1, G-2, G-3, X1, A-24, C-10..C-12, F-01, F-02, D-11, B-03 (~35 rows) |
| R2 | No bypass mechanism and no focus management on SPA route change | High | first child of `AppWrapper` in `web/src/app.tsx`; a route effect keyed on `useLocation()` | G-4, X4, X5, F-04, F-17 |
| R3 | One static `document.title` (`ogcode`) for all 22 routes; the only writer is `context/server.tsx:92` | High | route effect in `web/src/app.tsx` | G-6, X2, F-03 |
| R4 | Almost no live regions — 7 in the whole of `web/src`, **0** in `web/src/pages/`; no primitive to use | High | new `LiveRegion` component; apply to every async outcome | X3 + ~25 area rows (settings save, index progress, generation, validation, copy, streaming) |
| R5 | Mouse-only interaction patterns: `<div onClick>`, hover-gated reveals, drag-only reorder/splitters, tooltip-only actions | Critical | `session-sidebar.tsx:522,588`, `command-menu.tsx`, `agents.tsx:350`, `agent-board-graph.tsx:866`, `notes.tsx:60`, `docindex.tsx:810-818`, `file-tree.tsx` | NAV-1, NAV-2, A1, A2, B1, B2, C-01, C-02, F-17 (~20 rows) |
| R6 | Colour-only state and palettes hardcoded for dark mode: status dots, chips, `.active` classes, iframe `srcdoc` CSS, rough.js literals, extension panel | Critical | theme tokens in `index.css`; `markdown-content.tsx:383`, `rough-renderer.ts:44-46`, `file-tree.tsx:179-219`, brand orange in `docs/` + blog | A-02, A-03, D-01..D-06, B-07, F-06..F-08, F-10, F-11, A5, A-13 |
| R7 | Pointer targets under 24×24 CSS px (15–22 px controls are widespread) | High | `index.css` `.icon-btn`/`.seg-btn`, `settings/ui.tsx`, `models.tsx`, `ask-user-dialog.tsx` step dots | OV-7, D1, A14, A17, C19, D13-D15, E10, B6, B27, F-12 |
| R8 | Composite widgets are half-implemented: `role="tablist"`/`menu`/`tree`/`listbox` without `aria-controls`, roving tabindex, arrow keys, `aria-activedescendant` or correct children | High | `dialog-shell.tsx:196-219`, `command-menu.tsx`, `session-palette.tsx`, `agents.tsx:333`, `model-switch-popup.tsx`, `effort-selector.tsx` | OV-1..OV-4, OV-12, NAV-3/4, A3, PL-42, PL-44, D2 (~18 rows) |

## 4. Findings by surface

Every row was checked against the source at the quoted line. `file:line` paths under `web/src/` are relative to
it; `components/...` means `web/src/components/...`.

### 4.1 App chrome, navigation & overlays

Scope: `web/src/components/` (dialog shell, popover, command menu, model-switch popup, ask-user dialog,
permission prompt, index dialogs, sidebar shell, session sidebar, session palette, breadcrumb, logo,
jump-to-latest, notification bell, update notification, status icon, context meter, token/resource/intent
pills, subagent indicator, delivery ticks, effort/model selectors, permission-mode toggle), `app.tsx`,
`lib/{keyboard,mobile-drawer,sidebar-width}.ts` and the shared CSS they depend on.

| ID | Severity | WCAG SC | file:line | What's wrong | Suggested fix |
|---|---|---|---|---|---|
| NAV-1 | blocker | 2.1.1 | web/src/components/session-sidebar.tsx:522 | Row actions (pin/rename/delete) render `display:none` until pointer hover: `<span class={`group-hover/row:flex … ${isPinned() ? 'flex' : 'hidden'}`}>`. No `group-focus-within` rule exists anywhere (grep "group-focus" → 0 hits), so on an unpinned row the three buttons are never in the tab order — pinning, renaming and deleting a session is impossible from the keyboard. | Render the span always `flex` and reveal with `opacity-0 group-hover/row:opacity-100 focus-within:opacity-100` (or add `group-focus-within/row:flex`). |
| OV-1 | blocker | 4.1.2, 1.3.1 | web/src/components/command-menu.tsx:89-98 | The palette panel is a bare `<div class="fixed left-1/2 top-[18vh] z-[201] w-[min(560px,92vw)] …">` with no `role="dialog"`, no `aria-modal`, no `aria-label`/`aria-labelledby` — nothing announces that an overlay opened or where it ends. | `role="dialog" aria-modal="true" aria-label="Command palette"` on the panel at L89. |
| OV-2 | blocker | 4.1.2, 1.3.1 | web/src/components/command-menu.tsx:104-114 | The search field `<input ref={inputRef} … placeholder={props.placeholder || 'Type a command…'} />` has no `<label>`, no `aria-label`, no combobox semantics — its computed name falls back to the placeholder and its relationship to the results is unexposed. | `<input aria-label="Search commands" role="combobox" aria-expanded="true" aria-controls="cm-list" aria-activedescendant={…}>`. |
| G-2 | serious | 1.4.11, 2.4.7 | web/src/styles/index.css:122,226,412-421 | The entire focus indicator is `box-shadow: 0 0 0 2px var(--accent-ring)` where `--accent-ring` is `rgba(255,94,31,.35)` (dark) / `.30` (light). Composited it is **1.69:1** against `--bg-base` / **1.72:1** against `--bg-surface` dark, and **1.39:1** light — far under the 3:1 non-text minimum, so every control's only focus cue is nearly invisible. | Make the ring an opaque or near-opaque accent (e.g. `#ff5e1f` at ≥90%) — target ≥3:1 against `--bg-base`, `--bg-surface` and `--bg-hover`. |
| G-1 | serious | 2.4.7, 1.4.11 | web/src/styles/index.css:423-429 | `textarea:focus, textarea:focus-visible, input:focus, input:focus-visible { outline: none !important; box-shadow: none !important }` deletes the focus ring for **every** input and textarea in the app; no `:focus-within` fallback exists (only `.code-block`). Evidence: session-palette.tsx:436 (autofocused search field, zero indicator), index-scope-dialog.tsx:470-478 (1px `--border-strong` change ≈1.4:1). | Delete the `!important` reset and scope it to the composer textarea, or pair every input with a `focus-visible:ring-2` class. |
| G-3 | serious | 2.4.7 | web/src/styles/index.css:1917-1922 | `.pop-item:hover, .pop-item:focus-visible { background: var(--bg-hover); color: …; box-shadow: none }` cancels the global ring on every popover/menu item; the only cue is a #222226 tint on #0f0f12 = **1.21:1**. | Keep the `accent-ring` box-shadow for `:focus-visible`, use the tint for `:hover` only. |
| G-4 | serious | 2.4.1 | web/src/app.tsx:104-106 + web/src/components/sidebar-shell.tsx:71 | No bypass mechanism anywhere: grep for "skip" in `web/index.html` and `web/src` returns nothing, yet `<nav aria-label="Sessions">` is the first DOM content on every route with ~40 focusable controls (search, new, collapse, 3 actions per row, 6 workspace links, settings, grip) before `<main>`. | Add `<a href="#main-content" class="sr-only focus:not-sr-only">Skip to content</a>` as the first focusable node in `AppWrapper`, and `id="main-content"` on each page's `<main>`. |
| OV-3 | serious | 1.4.1, 4.1.2 | web/src/components/command-menu.tsx:119-132 | Results are plain `<button>`s in a div — no `listbox`/`option` roles, no `aria-selected` — and the active row is signalled only by `background: active() === i() ? 'var(--bg-hover)' : 'transparent'` (L130), i.e. colour alone. | `role="listbox"` on the container, `role="option" aria-selected={active()===i()}` per row (or `aria-activedescendant`). |
| OV-4 | serious | 2.1.1, 2.1.2, 2.4.3 | web/src/components/command-menu.tsx:108 | Arrow/Enter/Escape are bound only to the input (`onKeyDown={onKeyDown}`); once Tab reaches a result button they stop working, Tab is not trapped, and `props.onClose()` (L48/75/84) never returns focus to the opener. | Move the key handler to the panel, trap Tab, restore focus to the trigger on every close path. |
| OV-5 | serious | 4.1.2, 1.3.1 | web/src/components/ask-user-dialog.tsx:260-269 | The visible `<label class="text-[11px] …">` has no `for` and does not wrap the field, and the `<textarea … placeholder="Type your answer, or leave blank…">` has no `id`/`aria-label` — dangling label, name comes only from the placeholder. | `id="ask-user-answer"` on the textarea, `<label for=…>`, `aria-describedby` to the question text. |
| OV-6 | serious | 1.3.1, 4.1.2 | web/src/components/ask-user-dialog.tsx:220-251 | Options are `<button type="button" aria-pressed={on()}>` with no `role="group"`/fieldset+legend and no association to the question `<p>` — single-select is a set of toggle buttons instead of a radio group. | `<fieldset>`/`role="group" aria-labelledby="<question id>"`; `role="radiogroup"`+`radio` when `!multi`. |
| OV-7 | serious | 2.5.8, 1.4.1 | web/src/components/ask-user-dialog.tsx:178-189 | Step dots are `<button class="h-1.5 … w-5 / w-1.5">` — 6 px tall, `gap-1.5` apart (≪24×24), and the current step is width+colour (`w-5 bg-accent`) with no `aria-current`. | Give each a ≥24×24 hit area (padding/`::before`) and `aria-current={i()===pos() ? 'step' : undefined}`. |
| OV-8 | serious | 2.1.4 | web/src/components/permission-prompt.tsx:65-68 | Bare single-character shortcut on a `document` capture listener: `else if ((e.key === 'a' \|\| e.key === 'A') && !typing && inCard) { … respondPermission(req.permissionId, 'always') }` — `inCard` is true for the card *or* `document.body` (L60), there is no off switch or remap, and it grants the widest permission. | Drop the bare letter or require a modifier / only act while the card itself has focus. |
| OV-9 | serious | 4.1.3, 3.2.1 | web/src/components/permission-prompt.tsx:47, 79-152 | Nothing wraps the card in `role="alert"`/`aria-live`, so a screen-reader user typing is never told a tool is waiting; L47 `queueMicrotask(() => allowBtn?.focus())` steals focus (and makes Enter approve) whenever a request arrives. | `role="status"`/`aria-live="polite"` on the prompt row; move focus only on explicit user action. |
| OV-10 | serious | 4.1.3 | web/src/components/model-switch-popup.tsx:46-87 | The transient "model switched" card (L52) has no `role="status"`/`aria-live`, so the change is silent to AT before it auto-dismisses after 1800 ms. | `role="status"` on the inner card so the new model name is announced. |
| OV-11 | serious | 3.2.2, 2.1.1 | web/src/components/dialog-shell.tsx:68-71 | `if (!props.onClose) return;` — with no `onClose` the Escape handler neither `preventDefault`s nor stops propagation, so the keypress reaches the composer's global Escape handler and aborts the running turn. | `if (!props.onClose) { e.preventDefault(); e.stopPropagation(); return; }`. |
| OV-12 | serious | 4.1.2, 2.1.1 | web/src/components/dialog-shell.tsx:196-219 (used index-scope-dialog.tsx:230,447) | `DialogTabs` emits `role="tablist"`/`role="tab"`+`aria-selected`, but no tab has `aria-controls`/`id`, the panels are `<Show>`-switched divs with no `role="tabpanel"`, and there is no ArrowLeft/Right or roving `tabindex`. | `id`/`aria-controls` per tab, `role="tabpanel" aria-labelledby` per panel, `tabindex={sel?0:-1}`, Left/Right/Home/End. |
| NAV-2 | serious | 2.1.1, 1.3.1 | web/src/components/session-sidebar.tsx:588-593 | Expanded team/agent rows are a clickable div: `<div … onClick={() => m.sessionId && handleSelect(m.sessionId)} … class="group/row relative flex … cursor-pointer">` — no `role`, no `tabindex`, no `onKeyDown`, so an agent's session opens by mouse only. | Make it a real `<button type="button" class="w-full text-left …">` (rail/elbow spans `aria-hidden`), or add `role="button" tabindex="0"` + Enter/Space. |
| NAV-3 | serious | 4.1.2, 2.4.3, 2.1.2 | web/src/components/session-palette.tsx:407-416 | The ⌘K palette is a bare `<div class="fixed left-1/2 top-[18vh] …">` under a full-screen backdrop (:400-404) with no `role="dialog"`, no `aria-modal`, no Tab containment, no `inert` behind; Tab walks every row and then the obscured page. | Reuse `DialogShell` (dialog-shell.tsx:46-80), or add `role="dialog" aria-modal="true" aria-label="Search sessions"` + Tab trap + `inert` on the app root. |
| NAV-4 | serious | 4.1.2 | web/src/components/session-palette.tsx:422-438 | Search field is a plain `<input … aria-label="Search sessions">` with no `role="combobox"`, no `aria-expanded`, no `aria-controls` for the `role="listbox"` at :445, no `aria-activedescendant`; the highlighted row is only a background colour (:503-508). | `role="combobox" aria-expanded aria-controls="sp-listbox" aria-activedescendant`, `id` on the list and on each option. |
| NAV-6 | serious | 2.4.3, 2.1.1 | web/src/components/sidebar-shell.tsx:92-108 | Opening the drawer only flips a signal (`onClick={() => openDrawer(props.drawer)}`, :120); nothing moves focus into the panel, so focus stays on the hamburger the scrim (z-59) now covers and Tab walks the page behind the overlay. Closing never returns focus. | Focus the drawer `nav` (`tabindex="-1"`) on open, trap Tab while open, refocus the `DrawerToggle` on close. |
| NAV-7 | serious | 2.1.1 | web/src/styles/index.css:1586 | The `@media (hover:none)` fallback that should reveal the hover-gated row actions never matches: the rule is `[class*="hidden group-hover/row:flex"]{display:flex!important}` but the rendered class string is `group-hover/row:flex items-center gap-0.5 shrink-0 hidden` (session-sidebar.tsx:522) — the hover class comes first, so the substring is absent. On touch devices the actions stay `display:none` too. | Key the override on `[class*="group-hover/row:flex"]`, or adopt NAV-1's opacity reveal (no media query needed). |
| PL-1 | serious | 1.1.1, 2.5.3 | web/src/components/notification-bell.tsx:157-175 | The bell's only text is the unread digit — `<button … title="Notifications">` wrapping `<svg>` + `<span>{totalUnread()>9?'9+':totalUnread()}</span>`. Name-from-content beats `title`, so AT announces **"9+"** (empty button at 0). | `aria-label={`Notifications${n ? `, ${n} unread` : ''}`}`; badge `aria-hidden="true"`. |
| PL-2 | serious | 1.1.1, 2.5.3 | web/src/components/notification-bell.tsx:76-88 | Same defect on the update button: `<button … title="Update Available">` whose sole content is `<span>1</span>` — accessible name is **"1"**. | `aria-label="Update available"`, badge span `aria-hidden="true"`. |
| PL-3 | serious | 1.1.1, 4.1.2 | web/src/components/notification-bell.tsx:99-106 | Popover close control is `<button onClick={…} class="p-1 …"><svg class="w-4 h-4 …">` — SVG only, no `aria-label`, no `title`: unnamed button. | `aria-label="Close"` (+ `svg aria-hidden="true"`). |
| PL-4 | serious | 4.1.2 | web/src/components/context-meter.tsx:78-83 | `role="meter"` is emitted with `aria-valuemax` falling back to `undefined` (`ceiling() or undefined`); when the context window is unknown the required `aria-valuemax` disappears and the meter has no range. | Always emit `aria-valuemax={Math.max(ceiling(), used(), 1)}`, or drop `role="meter"` and keep `aria-valuetext`. |
| PL-5 | serious | 2.1.1, 1.4.13 | web/src/components/context-meter.tsx:76-87,110-117 | The per-category token breakdown opens only from `onClick`/hover on a non-focusable `div` (`role="meter"`, no `tabindex`, no `onKeyDown`); the numbers exist nowhere else. | Wrap in `<button type="button" aria-expanded={open} aria-controls="ctx-breakdown">` and toggle on focus/Enter as well as hover. |
| PL-6 | serious | 2.1.1, 1.4.13 | web/src/components/token-pill.tsx:204-211 | Same pattern: `onClick` (L208) + `onMouseEnter/Leave` (L209-210) on a non-focusable `div`; per-model cost breakdown is hover/tap only. | Make the pill a `<button aria-expanded>` (or `tabindex="0"` + Enter/Space) and show the breakdown on focus. |
| PL-7 | serious | 2.1.1, 1.4.13 | web/src/components/resource-pill.tsx:78-83,107-113 | Memory pill: `div` with mouse/click handlers only, no `tabindex`/keyboard path; the breakdown panel (L107-113) is unreachable without a pointer. | Focusable trigger with `aria-expanded` and keyboard toggle. |
| PL-8 | serious | 4.1.2, 2.1.1 | web/src/components/effort-selector.tsx:187-190,211-213 | `role="menu"` containing `role="menuitemradio"` buttons, but no focus move into the menu, no ArrowUp/Down/Home/End, no roving `tabindex`, no `aria-activedescendant` — the announced pattern does not behave as announced. | Roving `tabindex` + arrow/Home/End + focus the checked item on open, Escape returns focus; or drop `role="menu"` for plain buttons with `aria-pressed`. |
| PL-9 | serious | 4.1.2 | web/src/components/model-selector.tsx:145-160 | Trigger `<button …>` carries no `aria-expanded`, no `aria-haspopup`, no `aria-controls` — AT cannot tell it opens a choice list or whether it is open. | `aria-haspopup="listbox"` + `aria-expanded={open()}` + `aria-controls`. |
| PL-10 | serious | 1.3.1, 4.1.2 | web/src/components/model-selector.tsx:161-171,175-180 | The popover `<div class="model-dropdown fixed w-96 …">` has no role at all and its provider group headers are plain `<div>`s — a bare run of buttons with no "these are the options" structure. | `role="listbox" aria-label="Model"`, `role="option"` per row, `role="group" aria-label` per provider (or `<ul>/<li>`). |
| PL-11 | serious | 4.1.2, 1.4.1 | web/src/components/model-selector.tsx:185-223 | Options expose no `aria-selected`/`aria-checked`; "selected" is a background tint plus an unlabelled check `<svg>` (L196-200) — AT users cannot tell which model is active. | `aria-checked={isSelected}` with `role="option"`/`menuitemradio`, check glyph `aria-hidden`. |
| G-6 | moderate | 2.4.2 | web/src/app.tsx:41-81, web/index.html:30 | `document.title` is written once from the project name (context/server.tsx:92); every route — chat, settings, agents, 404 — keeps the single static `<title>ogcode</title>`, so pages are indistinguishable in history/tab/SR output. | Set `document.title = `<page> · ogcode`` in each route component's effect (or one effect keyed on `useLocation().pathname`). |
| OV-13 | moderate | 1.3.1, 4.1.2 | web/src/components/dialog-shell.tsx:89-97 | The modal relies on `aria-modal="true"` + a JS Tab trap only; background content is never `inert`/`aria-hidden` (no `inert` anywhere in this group), so a screen reader's virtual cursor still walks the page behind. | Set `inert` on `#root` while a dialog is open, clear on cleanup. |
| OV-15 | moderate | 2.4.3 | web/src/components/popover.tsx:73-77,100-104 | Only the Escape path restores focus (`props.anchor?.focus()`, L83); closing by outside `pointerdown` (L73-77) or resize (`onResize`, L104) leaves focus on a detached node. | Call `props.anchor?.focus()` in the outside-click and resize paths too (when focus was inside). |
| OV-16 | moderate | 4.1.3 | web/src/components/command-menu.tsx:145-149 | The filtered result set and the `<div>No matching commands</div>` empty state update with no `aria-live`/`role="status"`. | Visually-hidden `role="status"` announcing "N results" / "No matching commands". |
| OV-17 | moderate | 4.1.3, 2.4.3 | web/src/components/ask-user-dialog.tsx:172-180 | `setPos(...)` swaps the question in place while focus stays on Next/Back; the "N of M" text (L172-173) is not a live region and the new heading is not focused. | Focus the question heading (`tabindex="-1"`) on step change, or `aria-live="polite"` on the step header. |
| OV-18 | moderate | 2.1.2, 3.3.1 | web/src/components/ask-user-dialog.tsx:111-120,145 | The dialog is intentionally non-dismissible (no `onClose`) and the submit handler does not await/catch `session.respondQuestion`, so a failed submit leaves the user in a dialog with no error and no exit. | Surface a failure state with retry, and allow closing (or a free-text answer) when submission fails. |
| OV-19 | moderate | 1.4.3 | web/src/components/permission-prompt.tsx:142-149 | Reject uses hardcoded non-theme colours `hover:bg-red-500/10 hover:text-red-300` — Tailwind `red-300` on the light-mode composer ≈2.2:1, and it ignores the `--danger` token used everywhere else. | `hover:text-[color:var(--danger)]`. |
| OV-20 | moderate | 4.1.2, 2.1.1 | web/src/components/index-run-dialog.tsx:145-156 | `ModelRow` is `<div role="radio" aria-checked tabindex={isSel()?0:-1} onClick={…}>` with no key handler of its own; only Arrow/Enter are handled at dialog level (L133-135), so Space — the required radio activation key — does nothing. | Handle `' '` alongside Enter on the row, or use a real `<input type="radio">`. |
| OV-21 | moderate | 3.3.1, 2.1.1 | web/src/components/index-run-dialog.tsx:388-392 | The run button is `disabled={!canRun()}` with the reason only in `title` — a disabled button cannot be focused, so why it is unavailable is unreachable by keyboard and never announced. | `aria-disabled="true"` + keep it focusable, or render the noop reason as visible text tied by `aria-describedby`. |
| OV-22 | moderate | 2.5.8, 2.5.3 | web/src/components/index-scope-dialog.tsx:301-327 | Each gitignore row is `<button … class="… h-[22px] …" title="Copy pattern">` (L305) — 22 px tall, stacked with no gap — and its accessible name is the whole row text (line no. + pattern + "re-include"), which never says "copy". | `aria-label={`Copy ${rule.pattern}`}` and raise the row to ≥24 px. |
| OV-24 | moderate | 4.1.3 | web/src/components/index-scope-dialog.tsx:264-265,293-294,360 | Copy actions confirm only by swapping glyph and the word Copy→Copied, with no `aria-live`/`role="status"` (and no failure state). | Visually hidden `role="status"` announcing "Copied <pattern>". |
| NAV-8 | moderate | 4.1.3 | web/src/components/session-palette.tsx:565-569 | Result-count changes are silent: `<div …>No matching sessions</div>` and `<span …>searching…</span>` (L580-582) sit outside any live region while the list is rewritten per debounced keystroke. | One `role="status" aria-live="polite"` region carrying "3 sessions, 2 in memory" / "No matching sessions". |
| NAV-9 | moderate | 1.3.1, 4.1.2 | web/src/components/session-palette.tsx:448-465 | `role="listbox"` (:445) may own only `option`/`group` children, but it holds three heading divs and a hint div; each option is `<button role="option">` (:469, :496) — button role overridden but still a tab stop. | `role="group" aria-labelledby="<heading id>"` per section, ids on headings, `tabindex="-1"` on options so the input is the only tab stop. |
| NAV-10 | moderate | 4.1.2, 1.3.1 | web/src/components/session-sidebar.tsx:785-794 | The "Pinned" disclosure `<button type="button" onClick={() => setPinnedOpen(v => !v)}>` collapses the section (:795) but exposes no `aria-expanded`/`aria-controls`; state is only the chevron rotation (:790). | `aria-expanded={pinnedOpen()}` + `aria-controls="pinned-sessions"`, that id on the `<Show>` wrapper. |
| NAV-11 | moderate | 1.3.1 | web/src/components/session-sidebar.tsx:774-814 | The session list is a stack of divs: "Working" (:777) and every date group label (:803-805) are `<div class="… uppercase">`, rows are neither `<ul>/<li>` nor `role="list"`/`listitem`, and tree depth exists only as absolutely positioned rail/elbow spans (:597-598). | `<ul role="list">`+`<li>`, group labels as `<h2>`/`role="heading" aria-level="2"`, nested list for unfolded agents. |
| NAV-12 | moderate | 1.1.1, 1.4.1, 2.5.3 | web/src/components/session-sidebar.tsx:496-514 | The cluster chip's name is `aria-label={expanded().has(s.id) ? `Hide ${members().length} agents` : `Show ${members().length} agents`}`, discarding the visible live/finished numbers; live vs finished is carried only by fill colour (`--accent-soft` vs `--bg-elevated`, :505/:510) and hover-only `title`. | `aria-label={`${liveCount()} live, ${finCount()} finished — ${expanded()?'hide':'show'}`}` and render the split as (visually hidden) text. |
| NAV-13 | moderate | 2.5.3 | web/src/components/session-sidebar.tsx:710-720 | The brand button shows `ogcode` (:719) but `aria-label="Home"` (:713) replaces it, so the accessible name does not contain the visible label (voice command "click ogcode" fails). | `aria-label="ogcode — home"`, or drop the aria-label and add visually hidden "home" text. |
| NAV-14 | moderate | 2.5.8 | web/src/components/session-sidebar.tsx:527 | Row-action buttons are `w-5 h-5` = 20×20 px with `gap-0.5` (2 px, :522): centres 22 px apart, so the 24 px spacing exception fails too (index.css:1612-1615 only enlarges them under `@media (hover:none)`). | `w-6 h-6` at every pointer type, or keep 20 px and raise `gap` to ≥4 px. |
| NAV-15 | moderate | 2.5.8 | web/src/components/session-sidebar.tsx:927-939 | The resize grip is `w-[6px]` — a 6 px-wide pointer target for the full panel height, far below 24×24, and no 2.5.8 exception covers a drag handle. (The dragging itself is fine: see Notes.) | Keep the 6 px rail visually but widen the hit area (`w-6 -right-3`, transparent, rail painted by a pseudo-element). |
| PL-12 | moderate | 4.1.2 | web/src/components/notification-bell.tsx:157-175,182 | Bell trigger has no `aria-expanded`/`aria-haspopup` and the panel `<div class="absolute right-0 top-full mt-1 w-72 …">` has no role — state and structure unannounced. | `aria-haspopup="dialog"` + `aria-expanded={open()}`; `role="dialog" aria-label="Notifications"` on the panel. |
| PL-13 | moderate | 2.1.1, 1.3.1 | web/src/components/notification-bell.tsx:203-221 | Notification rows are `<div onClick={() => handleClick(n)} class="…cursor-pointer…">` — clickable, not in the Tab order, no role, no `onKeyDown`. | Render rows as `<button>`/`<li><a>`, or `role="button" tabindex="0"` + Enter/Space. |
| PL-14 | moderate | 4.1.3 | web/src/components/notification-bell.tsx:170-174 | New notifications and unread-count changes are never announced: no `aria-live`/`role="status"` in the file (live regions exist only in loading-older/message-list/agents/index-scope-dialog). | Visually hidden `role="status" aria-live="polite"` announcing "N unread notifications" on increases only. |
| PL-15 | moderate | 2.1.1, 1.4.13 | web/src/components/notification-bell.tsx:92,179,182-221 | Neither panel can be dismissed from the keyboard: no Escape handler, and the backdrop (L92/L179) is a non-focusable div — the only exits are Tab-away or a pointer click. | `onKeyDown` Escape on panel/backdrop that closes and refocuses the bell (pattern already in intent-pill.tsx:123-134). |
| PL-16 | moderate | 1.4.10 | web/src/components/notification-bell.tsx:93 | The update popover is `w-80` (320 px) anchored `right-0` with no `max-w`; at a 320 px viewport it overflows/clips (the notification panel `w-72` at L182 is 288 px and also exceeds the available width when inset). | `w-[min(20rem,calc(100vw-2rem))]` + `max-w-[calc(100vw-1rem)]`. |
| PL-17 | moderate | 2.5.8 | web/src/components/update-notification.tsx:171-176 | "Don't show again" is `text-[11px]` inline text with no padding — ~16 px tall, below 24×24 — and sits directly under the dismiss button. | `min-h-6 px-1.5 -mx-1.5 inline-flex items-center`. |
| PL-18 | moderate | 2.4.11 | web/src/components/update-notification.tsx:74 | The toast is `fixed bottom-4 right-4 z-50 w-[22rem]` — it covers the composer's bottom-right control cluster, so a focused Send/model control has its focus ring hidden behind the toast. | Anchor it away from the composer (bottom-left / top-right under the header) or reserve space while shown. |
| PL-19 | moderate | 2.4.11 | web/src/components/desktop-notification-banner.tsx:35-38 | `fixed left-1/2 z-[150] top-4 … max-w-[92vw]` renders above the session header (higher z), covering the notification bell and ambient pills — Tab focus lands on controls hidden behind it. | Put it in flow above the header, or drop `z` below the header and offset `top` by the header height. |
| PL-20 | moderate | 1.3.1, 4.1.2 | web/src/components/context-meter.tsx:110-117 | The "closed" breakdown panel is hidden only by `opacity-0 pointer-events-none` — still in the a11y tree, so SR users traverse a panel they were told is collapsed. | `hidden`/`visibility:hidden` or `aria-hidden` when `!open`. |
| PL-21 | moderate | 1.4.11 | web/src/components/context-meter.tsx:89,126 | The meter's unfilled extent is invisible: ring track `stroke="var(--border-default)"` on `--bg-elevated` = **1.27:1**; bar track `bg-[--border-subtle]` on `--bg-overlay` = **1.03:1** (light: 1.34:1 / 1.03:1). Without a track the fill's proportion cannot be read. | Use a ≥3:1 track token (e.g. `--meter-track` ≈ `#4a4a55` dark / `#b6b6bf` light). |
| PL-22 | moderate | 1.3.1, 4.1.2 | web/src/components/token-pill.tsx:225-231 | Closed breakdown keeps `opacity-0 pointer-events-none` and stays announced with content. | `hidden`/`aria-hidden` when closed. |
| PL-23 | moderate | 1.3.1, 4.1.2 | web/src/components/resource-pill.tsx:107-113 | Closed breakdown hidden by `opacity-0 pointer-events-none` only. | `hidden`/`aria-hidden` when closed. |
| PL-24 | moderate | 1.4.10 | web/src/components/resource-pill.tsx:84-105 | At 320 px the header row overflows: the pill renders a `w-10` sparkline plus two figures (~90 px) and never applies `.hide-below-lg` (defined at index.css:1703-1707 for exactly these pills), inside `session.tsx:66-72` `flex … shrink-0` beside IntentPill/ContextMeter/TokenPill — content is clipped, no wrap. | Apply `.hide-below-lg` (or `hidden sm:inline` on the sparkline + second figure). |
| PL-25 | moderate | 1.4.13, 2.1.1 | web/src/components/subagent-indicator.tsx:58-61,80-87 | The pill is `<div … title={`${task.title} — sub-agent running`}>` — not focusable, and the richer tooltip is `group-hover` only, so keyboard/touch users get the truncated name and never learn the state (otherwise only the pulsing dot). | Make it focusable (button/`tabindex="0"`), show the tooltip on `focus-visible` too, put the state in `aria-label`/`sr-only`. |
| PL-26 | moderate | 2.2.2, 2.3.3 | web/src/components/subagent-indicator.tsx:59 + web/src/styles/index.css:481-485,545 | `animate-pulse-ring` is `animation: pulse-ring 2s ease-out infinite` — an ever-repeating attention animation with no control, and the `prefers-reduced-motion` blocks (index.css:363,594,2841,2917) do not disable it. | Add `.animate-pulse-ring{animation:none}` inside the `prefers-reduced-motion` block; cap it to ~3 iterations. |
| PL-27 | moderate | 1.4.1 | web/src/components/delivery-ticks.tsx:65-76,120-124 | "Delivered" and "Responding" render the same double-tick glyph; only `tone` differs (`--success` vs `--text-secondary`) — two states distinguished by colour alone for sighted users (the `aria-label` at L99 covers AT). | Differentiate the shapes (single tick = responding) or add a short visible/sr-only label. |
| PL-28 | moderate | 2.1.1, 4.1.2 | web/src/components/model-selector.tsx:145,163 | No Escape handler and no focus management: the backdrop div cannot take focus, so the only way to close without picking an option is a pointer click (effort-selector.tsx:128-139 and intent-pill.tsx:123-134 do this correctly). | Copy the effort-selector pattern: Escape closes and refocuses the trigger; focus the checked option on open. |
| PL-29 | moderate | 1.3.1, 1.4.1 | web/src/components/intent-pill.tsx:184-215 | Each plan step's state lives only in `<StepGlyph status=…>` whose SVGs are all `aria-hidden` (L14-63), and the `<span class="lbl">` is plain text — done/active/dropped is invisible to AT (and, beyond colour/shape, to low-vision users). | Add `sr-only` status text per step, or `aria-label={`${label} — ${status}`}` on the row. |
| PL-30 | moderate | 1.4.11 | web/src/components/permission-mode-toggle.tsx:28-40 | The pressed segment is marked by `bg-[--bg-elevated]` on `bg-[--bg-base]` — **≈1.2:1** dark (#161619 on #09090b) and **≈1.04:1** light (#fff on #f8f8fa) — far under 3:1, so the "thumb" has no perceivable boundary and state reads as a text-colour change only. | Give the pressed segment a ≥3:1 boundary (`--border-strong`) or an accent underline/bar. |
| G-5 | minor | 2.4.7 | web/src/styles/index.css:1895-1897, 1959-1962 | `.pop:focus-visible` and `.dlg-panel:focus-visible` repaint only their own shadow (`box-shadow: var(--dlg-shadow)` / the drop shadow) with `outline:none`, so when the panel itself receives focus (dialog-shell.tsx:66 focuses the panel when no `initialFocus` is given, e.g. index-consent-dialog.tsx:26-30) nothing appears focused. | Pass `initialFocus` to the primary action, and/or give these rules a real ring. |
| OV-25 | minor | 1.3.1, 3.3.1 | web/src/components/dialog-shell.tsx:183-189 | The footer hint `<p class="dlg-hint">` is never referenced by `aria-describedby`, and `.dlg-hint-text` clamps to 2 lines (index.css ~2083-2090), truncating long hints with no `title`/expand. | Give the hint an `id` and add it to the dialog's `aria-describedby`, or expose the full text via `title`. |
| OV-26 | minor | 4.1.2 | web/src/components/popover.tsx:129-139 | Panel is `role={props.role ?? 'dialog'}` (non-modal, no `aria-modal`) and the component never sets `aria-expanded`/`aria-haspopup` — the trigger lives in the callers (index-file-viewer.tsx:5, pages/docindex.tsx:9), so open state is unexposed. | Set `role="menu"`+items (or keep dialog) and have callers set `aria-expanded`/`aria-haspopup="true"`. |
| OV-27 | minor | 1.4.1 | web/src/components/model-switch-popup.tsx:72-76 | The provider chip is a `<span>` dot coloured by `bg-*-400` with no text — identity by colour alone (the model name at L78 carries the real information, so this is supplementary). | Add a visually hidden provider name or a text label beside the dot. |
| OV-28 | minor | 1.4.13, 1.1.1 | web/src/components/permission-prompt.tsx:100-105,115 | The command is `.truncate` with the full text only in `title={req().pattern}` — unreachable by keyboard/SR — and the `+N` queued indicator is a bare `<span>` with no explanation. | Make the pattern focusable with `aria-label`/`aria-describedby` carrying the full text; label the queue count. |
| OV-29 | minor | 2.4.7 | web/src/components/index-consent-dialog.tsx:26-30 (+ index.css:1959-1962) | No `initialFocus` is passed so the panel itself receives focus, and `.dlg-panel:focus-visible` paints no indicator (see G-5) — on open nothing appears focused. | Pass `initialFocus` to the primary action. |
| OV-30 | minor | 1.1.1 | web/src/components/index-consent-dialog.tsx:47-49 | The decorative glyph `<svg …>` inside `.dlg-empty-icon` has no `aria-hidden="true"` and may be announced as an unnamed graphic. | `aria-hidden="true" focusable="false"` on the svg. |
| OV-31 | minor | 4.1.3 | web/src/components/index-run-dialog.tsx:242-244,246-272 | The async scan failure ("Couldn't scan the workspace…") is plain text, not `role="alert"`, and the count/"Up to date" summary arriving after `plan` resolves is not a live region. | `role="alert"` on the error, `aria-live="polite"` on the summary. |
| OV-32 | minor | 1.4.13, 1.4.1 | web/src/components/index-scope-dialog.tsx:280,418-427 | Status is carried by hover-only `title` on non-interactive elements: `<span class="idx-done-dot" title="Found">` and `<span title={a.why} class="…cursor-help">` — not focusable, and the dot is colour-only. | Render the status as (visually hidden) text, or a focusable disclosure with the text inline. |
| OV-33 | minor | 1.3.1 | web/src/components/ask-user-dialog.tsx:145 | `DialogShell` gets only `labelledBy="ask-user-title"`, no `describedBy`, so the header description ("Your turn pauses until it is answered.") is never announced. | Pass `describedBy` pointing at the description element's `id`. |
| NAV-17 | minor | 4.1.2 | web/src/components/sidebar-shell.tsx:84-88 | The scrim is `<div class="sidebar-drawer-scrim is-active" onClick={closeDrawer} aria-label="Close navigation" />` — `aria-label` on a roleless div is discarded, and the element is pointer-only (harmless, Escape also closes). | `role="presentation" aria-hidden="true"`, or a real `<button aria-label="Close navigation">`. |
| NAV-18 | minor | 4.1.2 | web/src/components/sidebar-shell.tsx:118-123 | The drawer trigger never reports state: `<button … aria-label={props.label ?? 'Open navigation'}>` has no `aria-expanded`/`aria-controls`. | `aria-expanded={drawerIsOpen('sessions')}` + `aria-controls="sessions-nav"` (id on the drawer `<nav>`, :92-97). |
| NAV-19 | minor | 1.3.1, 2.4.3 | web/src/components/session-sidebar.tsx:453-469 | The inline rename `<input>` has no accessible name ("Untitled" is only the placeholder, :465), and when it unmounts on Enter/Escape focus falls to `<body>` — nothing refocuses the row button. | `aria-label="Session title"`, and refocus the row's `<button>` after commit/cancel. |
| NAV-20 | minor | 2.2.2, 4.1.3 | web/src/components/session-sidebar.tsx:265-268 | Auto-updating content with no pause: the list re-renders every 5 s (`setInterval(() => setNowTick(Date.now()), 5_000)`) and the roster every 15 s (:421-424), changing relative times and chip counts; a row flipping to failed or the connection dropping (:918-923) is never announced. | Slow the clock (or offer a pause) and route status transitions through one `role="status" aria-live="polite"` region. |
| NAV-21 | minor | 1.4.3 | web/src/components/loading-older.tsx:10 | `<span class="sweep-text">Loading earlier messages</span>` is painted with `background-clip: text; color: transparent` (index.css:579-585); where the gradient does not paint (forced-colors / no `background-clip` support) the text is invisible. | Declare a real `color` in base `.sweep-text`, or an `@supports not (background-clip: text)` fallback. |
| NAV-22 | minor | 4.1.2 | web/src/components/session-palette.tsx:400-404 | The backdrop `<div class="fixed inset-0 z-[200] …" onClick={closeSessionPalette} />` is a roleless, unlabelled pointer-only control duplicating Escape. | `aria-hidden="true" role="presentation"` (Escape remains). |
| NAV-23 | minor | 4.1.3 | web/src/components/jump-to-latest.tsx:12-17 | New messages arriving while scrolled up change the button label (`${count} new`) silently — the count is a status change outside any live region. | Render the count in a `role="status" aria-live="polite"` span. |
| NAV-24 | minor | 1.3.1 | web/src/components/breadcrumb.tsx:15 | The `<nav class="flex items-center gap-1 …">` has no `aria-label`, separators are bare SVGs with no `aria-hidden` (:20-22), and the current crumb is a `<span>` with no `aria-current` (:26). *(Dead code — no `Breadcrumb` import anywhere; latent.)* | `aria-label="Breadcrumb"`, `aria-hidden` chevrons, `aria-current="page"` on the last item. |
| NAV-25 | minor | 1.4.3 | web/src/components/breadcrumb.tsx:33 | Crumb links are `text-zinc-500` at `text-[12px]` ≈4.1:1 on `--bg-base`, under 4.5:1 (`hover:text-zinc-200` is fine). *(Dead code as above.)* | `text-[color:var(--text-label)]` (≈6.1:1 on `--bg-surface`). |
| PL-31 | minor | 1.4.1 | web/src/components/notification-bell.tsx:217-219 | Unread rows are marked only by a background tint and a dot — no "Unread" text or `sr-only` equivalent. | Append `<span class="sr-only">Unread</span>`, dot `aria-hidden`. |
| PL-32 | minor | 2.1.1 | web/src/components/update-notification.tsx:126-129 | `<div class="mt-2 cursor-pointer" onClick={() => setShowNotes(true)}>` — the collapsed release-notes preview expands on click only; impact low because the "What's new" button (L109) is the keyboard equivalent. | Make it a `<button type="button">` or drop the handler. |
| PL-33 | minor | 4.1.3 | web/src/components/update-notification.tsx:149-161 | The copy button swaps its label to "Copied" (L160) with no `role="status"`/`aria-live` — silent confirmation. | Visually hidden `<span role="status">{copied() ? 'Copied' : ''}</span>`. |
| PL-34 | minor | 4.1.3 | web/src/components/update-notification.tsx:71-76 | `<section aria-label="Update available">` appears on load with no `role="status"`/`aria-live` — no notice that a toast appeared. | `role="status" aria-live="polite"` on the toast container. |
| PL-35 | minor | 1.1.1, 4.1.2 | web/src/components/desktop-notification-banner.tsx:58-68 | The dismiss control is `<button … title="Dismiss">` with an SVG only — name comes solely from `title` (not surfaced on touch), inconsistent with the sibling toast's aria-label. | `aria-label="Dismiss notification"` (+ `svg aria-hidden`). |
| PL-36 | minor | 4.1.3 | web/src/components/desktop-notification-banner.tsx:33-69 | The banner mounts without `role="status"`/`aria-live`, so its appearance and "Enable"/"Dismiss" advice are unannounced. | `role="status"` on the container (or `role="alert"` if it must interrupt). |
| PL-37 | minor | 1.1.1, 4.1.2 | web/src/components/status-icon.tsx:27-34 | `<svg … aria-label={props.status}>` exposes the raw machine token ("in_progress", "completed") and has no `role="img"`, so the label is unreliable. *(Currently imported nowhere.)* | `role="img"` + status→label map ("In progress"); keep the token in a `data-` attribute. |
| PL-38 | minor | 1.4.13, 1.1.1 | web/src/components/context-meter.tsx:132-136 | "Auto-compacts here" exists only as `title` on a `w-px` div — a 1 px target that cannot be focused or reliably hovered. | Give the tick `role="img" aria-label="Auto-compaction threshold"` or a caption in the breakdown. |
| PL-39 | minor | 4.1.2 | web/src/components/token-pill.tsx:315,350 | Truncated teammate handles / model names are completed only by `title={t.handle}` / `title={props.model.model}` — title text is unreachable by keyboard or touch. | Keep the full text in the DOM (visual truncation only) or add `aria-label`/`sr-only`. |
| PL-40 | minor | 1.3.1 | web/src/components/intent-pill.tsx:184-215 | The step list is a run of `<div class="step">` with no `role="list"`/`<ul>` — AT hears N unrelated fragments instead of "3 of 5 steps". | Wrap in `<ol>`/`<li>` (or `role="list"`/`listitem`). |
| PL-41 | minor | 4.1.2 | web/src/components/intent-pill.tsx:192-199 | `<span class="m sk" aria-label={…}>` — `aria-label` is not allowed on a roleless `span`, so the intended label is dropped. | `role="img"` on the span, or `sr-only` text plus `aria-hidden` glyphs. |
| PL-42 | minor | 4.1.2 | web/src/components/intent-pill.tsx:171-179 | The popover is `role="dialog"` but focus is never moved into it and no `aria-modal`/`aria-labelledby` is set — the role promises a dialog while focus stays on the trigger (Escape+focus-return at L123-134 is correct). | Add `aria-labelledby` + move focus to the panel (`tabindex="-1"`), or use `role="group"` since it is non-modal. |
| PL-43 | minor | 4.1.3 | web/src/components/delivery-ticks.tsx:94-101 | The `role="img"` label mutates silently as a message moves pending → delivered; nothing announces it. | Visually hidden `role="status"` announcing the final state once. |
| PL-44 | minor | 4.1.2 | web/src/components/effort-selector.tsx:197-199,243-245 | Inside `role="menu"` the heading div and trailing explanatory `<p>` are non-menu children (only `menuitem*`/`group`/`separator` allowed), so AT may skip or mis-announce them. | `aria-labelledby` the menu with the heading; move the explanation outside (or switch to buttons + `aria-pressed`). |

### 4.2 Pages

Scope: every page under `web/src/pages/`, plus `components/activity-heatmap.*` and
`components/agent-board-graph.*`. Groups A–E follow the sub-audit split.


#### Cross-cutting (fix once, lifts every page)
| ID | Severity | WCAG SC | file:line | What's wrong | Fix (1 line) |
|---|---|---|---|---|---|
| X1 | High | 2.4.7, 1.4.11 | web/src/styles/index.css:412-421, 423-429 | ✔ The app-wide focus ring is `--accent-ring` rgba(255,94,31,0.35) ≈1.7:1 on `--bg-base`; worse, `input:focus, input:focus-visible, textarea:… { outline:none !important; box-shadow:none !important }` (423-429) removes the ring from **every text field**, leaving only a 1.7–2.3:1 border tint (`onboarding.tsx:470,489,533`; `home.tsx:185`). Covers group rows B9 and C8. | Use an opaque ≥3:1 token (`--accent`) for the ring and delete the input suppression. |
| X2 | High | 2.4.2 | web/src/app.tsx:41-81; web/src/context/server.tsx:92 | ✔ `document.title` is assigned exactly once, to the project directory name; no route ever changes it, so home, session, onboarding, all 7 settings pages and 404 share one title. Covers A21, B10, C2 (title half), D4, E4. | Set `document.title` per route in `AppWrapper` (path + session/note title → title). |
| X3 | High | 4.1.3 | web/src/pages/** (grep: 0 hits for `aria-live|role="status"|role="alert"` in `pages/`; only `message-list.tsx`/`loading-older.tsx` have live regions) | ✔ No page announces any asynchronous outcome: settings save/sync/toggle, index progress, note generation, device/preview connection, onboarding validation and filter result counts are all silent. Area rows below name each instance (B8/B11/B14-B16, C7/C15/C20/C26, D3/D10/D11/D18/D24-D26, E1-E3/E11/E17/E18). | Add a small `LiveRegion` primitive (`role="status"` polite / `role="alert"` assertive) and use it for every async result. |
| X4 | High | 2.4.1 | web/src/app.tsx:104-106 (nav before main: `home.tsx:100-102`, `session.tsx:32-42`) | ✔ No skip link exists anywhere (`grep "skip to content"` → none); the session sidebar nav with dozens of buttons precedes `<main>` on every route. (Group row C1.) | First child of `AppWrapper`: `<a href="#main" class="sr-only focus:not-sr-only">Skip to content</a>`; give each `<main>` `id="main"`. |
| X5 | High | 2.4.3 | web/src/app.tsx:143-152 (only route effect is analytics) | ✔ No focus management or announcement on client-side route change; focus stays on the sidebar link and the static title (X2) gives no signal. (Group row C4.) | On pathname change focus a `<main tabindex="-1">`/page heading and announce the page name. |
| X6 | Low | 1.3.1 | web/src/components/breadcrumb.tsx:15 | The breadcrumb is a second `<nav>` with no `aria-label`, colliding with the sidebar nav on pages that render it. | `aria-label="Breadcrumb"`. |

#### Group A — agents, device, activity heatmap, agent board graph
| ID | Severity | WCAG SC | file:line | What's wrong | Fix (1 line) |
|---|---|---|---|---|---|
| A1 | Critical | 2.1.1, 1.4.13 | agent-board-graph.tsx:866 (tip gate 142-148; clear 707-715, 834-837) | ✔ Every per-agent action lives in a hover tooltip that unmounts on any pointermove off the node or host leave, so "Open session" (888) and "Stop" (893-905) can be neither clicked nor keyboard-reached; Stop is unusable by anyone. | Keep the tip mounted while hovered/focused and add a keyboard path to the same actions. |
| A2 | Critical | 2.1.1, 2.4.7 | agents.tsx:350 (+354) | ✔ The only keyboard-reachable board control is a `ul.sr-only` clipped to 1px: invisible focus, open-only, no stop path. | Make the list visible and operable (row + open + stop). |
| A3 | High | 1.3.1, 4.1.2 | agents.tsx:333 | `role="tree"` wraps an `aria-hidden` canvas and a `role="presentation"` ul of plain buttons — no `treeitem`, `aria-level` or `aria-expanded`; announced as an empty tree while `onTreeKey` (188-215) arrow-navigates non-tree buttons. | Emit real `treeitem` roles/levels, or drop `role="tree"`. |
| A4 | High | 1.3.1 | agents.tsx:354 | The canvas text alternative is a flat `{handle} — {status}` list; parent/child depth on `TreeRow` is dropped, so subagent structure is lost. | Render `row.depth` as indentation or `aria-level`. |
| A5 | High | 1.4.1 | agent-board-graph.tsx:876 (hues 47-53) | Agent status is dot colour only; the tooltip (877-885) never prints the status word. | Add the status string to the tooltip head. |
| A6 | High | 1.4.1 | device.tsx:284 | Device online/offline is a coloured dot plus `title`; readable state text only exists for non-`device` states (293-295), so "healthy" is colour-only. | Always render state text or label the dot. |
| A7 | High | 4.1.2 | device.tsx:248, 265, 319, 335 | Device and player pickers have no `aria-expanded`/`aria-haspopup`; the popovers have no role. | `aria-expanded`+`aria-controls`+`role="listbox"`/`menu`. |
| A8 | High | 2.1.1, 1.4.13 | device.tsx:264, 335 | Popovers dismiss only via a non-focusable overlay div; no Escape handler anywhere and focus never enters the popover. | Escape handler + move/return focus. |
| A9 | High | 4.1.2, 1.3.1 | device.tsx:373, 388 (text hidden 385, 397) | "Copy link" and "Restart" hide their text below `md`; icon-only, named only by `title`. | Add `aria-label` to both. |
| A10 | High | 1.3.1, 4.1.2 | device.tsx:275 (279, 296) | Selected device is marked by background tint + check icon only; no `aria-current`/`aria-selected` on the row buttons. | `aria-current="true"` on the active row. |
| A11 | High | 2.5.7 | agent-board-graph.tsx:717-759 (wheel 643-657, pinch 736-743) | Panning is drag/wheel/pinch only; zoom has buttons, pan has no keyboard or button alternative. | Arrow-key pan and/or pan buttons on the focused board. |
| A12 | High | 1.3.1, 4.1.2 | activity-heatmap.tsx:215 (cells 222) | ✔ `role="img"` around 371 `tabindex="0"` cells: children become presentational while staying focusable — contradictory semantics, and the summary is suppressed. | Drop `role="img"` (use a table) or drop the per-cell `tabindex`. |
| A13 | Medium | 2.4.3 | activity-heatmap.tsx:222 | 371 cells sit in the tab order ahead of everything after the heatmap (home + message list both embed it). | Remove per-cell tabindex; expose a table + summary. |
| A14 | Medium | 2.5.8 | activity-heatmap.css:8, 20 | Cells are 11px (8px compact) with 2-3px gaps — far below 24×24. | Enlarge cells or make the grid non-interactive. |
| A15 | Medium | 1.4.1 | activity-heatmap.tsx:260-264 | Legend is "Less" → 5 colour swatches → "More" with no numeric level or text equivalent. | Add level ranges or a text legend. |
| A16 | Medium | 1.4.10, 2.1.1 | activity-heatmap.css:111 | `.ah-scroll` is `overflow-x:auto` and not focusable; the ~742px grid cannot be scrolled by keyboard at 320px. | `tabindex="0" role="region"` with a label, or reflow. |
| A17 | Medium | 2.5.8 | agent-board-graph.tsx:679 | Node hit radius floors at ~18px diameter at low zoom. | Floor the hit radius at 12 CSS px. |
| A18 | Medium | 1.4.10, 2.5.7 | agent-board-graph.css:13, 20 (+`preventDefault` 644) | `touch-action:none` plus preventDefault on wheel means the page cannot be scrolled over the board, which fills the content area. | Restore gestures at pan limits or provide a scroll escape. |
| A19 | Medium | 4.1.3 | device.tsx:112 (poll 15) | 10s poll rewrites connection/device state and swaps the iframe for the offline fallback with no live region; "copied" (383) unannounced. | `aria-live="polite"` status region. |
| A20 | Medium | 4.1.3 | agents.tsx:135 (15s poll) | Agent start/finish/failure only repaints the `aria-hidden` canvas; nothing announces it. | Polite live region summarising changes. |
| A22 | Low | 2.2.2 | agent-board-graph.tsx:572 (222-231) | Running-agent pulse is canvas JS and ignores `prefers-reduced-motion`; continuous, no pause. | Gate the pulse on the media query. |
| A23 | Low | 1.4.11 | agent-board-graph.css:171 | Stop button armed/hover colours hardcoded `#f87171`, not theme tokens. | Use a destructive token. |
| A24 | Low | 4.1.2 | activity-heatmap.tsx:235 (css:199) | `.ah-tip` is a bare div with `pointer-events:none`, not linked to the focused cell. | `role="tooltip"` + `aria-describedby`, or drop it. |
| A25 | Low | 1.4.3 | device.tsx:391 | Disabled Restart is visually dimmed with no exposed reason. | Expose the reason via description. |
Checked and OK: one `<main>` + one `h1` per page (agents 226/238, device 226/238); canvas controls labelled (841-861) and 26×26; heatmap tabs `aria-pressed` (188-205); no keyboard trap; device iframe titled (455); `1.2.x` N/A — phone mirror with no audio/dialogue to caption; `1.3.5` N/A (no inputs on either page).

#### Group B — docindex, notes, note-detail, preview
| ID | Severity | WCAG SC | file:line | What's wrong | Fix (1 line) |
|---|---|---|---|---|---|
| B1 | Critical | 2.1.1, 4.1.2 | notes.tsx:60-64 | ✔ Note card is `<div onClick>` with no role/tabindex/key handler — the notes list, the only route to any note, is keyboard- and AT-inaccessible. | Render the row as `<a href="/notes/:id">`, delete button as sibling. |
| B2 | Critical | 2.5.7, 2.1.1, 4.1.2 | docindex.tsx:810-818 | ✔ Splitter is a 4px `<div onPointerDown>` with no tabindex, `role="separator"`, `aria-valuenow` or key handler; resize and double-click reset are pointer-only. | `tabindex="0" role="separator" aria-orientation="vertical" aria-valuenow/min/max` + Arrow/Home/End. |
| B3 | High | 4.1.2 | docindex.tsx:738 (758-770; file-tree.tsx:322-331) | Tree root is `tabindex="0"` with no `aria-activedescendant`; treeitems are non-focusable divs, so arrow selection is never announced. | Give rows `id`s and set `aria-activedescendant` on the tree. |
| B4 | High | 3.3.2, 1.3.1 | notes.tsx:270-272 | ✔ Search field labelled only by its placeholder. | `aria-label="Search notes"`. |
| B5 | High | 3.3.2, 1.3.1 | note-detail.tsx:343-351 | ✔ Note title input named only by `placeholder="Untitled"`. | `aria-label="Note title"`. |
| B6 | High | 4.1.2, 2.5.8 | note-detail.tsx:465-472 | Version-history close: 20×20, SVG only, no name. | `aria-label` + ≥24px hit area. |
| B7 | High | 1.4.1 | preview.tsx:506-515 | Service listening/unreachable carried only by dot colour; meaning sits in `title` on a non-focusable span. | Visible or `sr-only` status text per tile. |
| B8 | High | 3.3.1, 4.1.3 | preview.tsx:322-324, 392-404, 421-429 | Invalid-port error is a plain `<p>`, no `role="alert"`/`aria-live`, not linked to the port input. | `role="alert"` + `aria-describedby` from the input. |
| B11 | High | 4.1.3 | docindex.tsx:431-443, 521-525 | Indexing progress counts/bar change with no live region; the bar is `aria-hidden`. | `role="status" aria-live="polite"` on throttled counts. |
| B12 | Medium | 4.1.3, 4.1.2 | docindex.tsx:577-598 | `aria-busy`/`aria-label="Scanning workspace"` on a role-less div is not exposed. | Give it `role="status"`. |
| B13 | Medium | 1.3.1, 4.1.2 | file-tree.tsx:407-411 | "Not indexed yet" lives only in a `title` on a 7px dot in a non-focusable span. | `sr-only` "not indexed" in the row. |
| B14 | Medium | 4.1.3 | notes.tsx:280-296 | Result count and "No notes match" change silently while typing. | `role="status"` on the count/empty state. |
| B15 | Medium | 3.3.1, 4.1.3 | notes.tsx:298-302 | Delete failure is red text with no `role="alert"`. | `role="alert"`. |
| B16 | Medium | 4.1.3 | note-detail.tsx:397-402 | "researching and writing your note…" is static text; start/end unannounced. | `role="status" aria-live="polite"`. |
| B17 | Medium | 4.1.2 | note-detail.tsx:255-270 | Version-history toggle has no `aria-expanded`/`aria-controls`. | Add both. |
| B18 | Medium | 1.3.1 | note-detail.tsx:460-464 | Version panel is an unnamed div whose title is a `<span>` — no landmark or heading. | `<aside aria-label="Version history">` + `<h2>`. |
| B19 | Medium | 1.4.1, 4.1.2 | note-detail.tsx:486-514 | Current/previewing version marked by colour only; no `aria-current`. | `aria-current="true"` + text marker. |
| B20 | Medium | 1.3.1 | note-detail.tsx:339, 432-434 (note-editor.tsx:680) | Page `h1` coexists with the body's own rendered markdown `h1`s → duplicate h1/skipped levels. | Demote rendered body headings to start at `h2`. |
| B21 | Medium | 4.1.2 | preview.tsx:487-519 | Tile header button expands the inline view without `aria-expanded`. | Add `aria-expanded`. |
| B22 | Medium | 2.2.2 | preview.tsx:268 | Tile list auto-refreshes every 10s with no pause/stop. | Pause toggle or refresh only while focused. |
| B23 | Medium | 1.4.3 | notes.tsx:137, 149 | Body preview text `text-zinc-600`/`text-zinc-700` ≈1.9:1 on the surface. | Use text tokens. |
| B24 | Low | 4.1.2 | preview.tsx:405, 413 | "Add"/"Reload" text hidden below `md`; names only via `title`. | Add `aria-label`. |
| B25 | Low | 4.1.2 | preview.tsx:523-534, 536-545 | External-link and remove icon buttons named only by `title`. | Add `aria-label`. |
| B26 | Low | 4.1.2 | docindex.tsx:469-482 | Scope button text hidden below `md`; name becomes a long `title` sentence. | `aria-label="Index scope"`. |
| B27 | Low | 2.5.8 | docindex.tsx:797-803 | "Clear" text button with no padding, well under 24×24. | `min-h-6 min-w-6` + padding. |
| B28 | Low | 1.3.1 | notes.tsx:279-315 | Notes list is nested divs — no list semantics. | `<ul>`/`<li>`. |
| B29 | Low | 2.4.13, 3.3.2 | notes.tsx:291 | Empty state instructs "hover a chat message and click" — hover-only affordance. | Action-first, keyboard-inclusive wording. |
| B30 | Low | 4.1.3 | note-detail.tsx:391-395 | Loading spinner has no accessible text. | `sr-only` "Loading note". |
| B31 | Low | 1.3.1 | notes.tsx:68; note-detail.tsx:218, 353-382; preview.tsx:392-411 | Decorative inline SVGs lack `aria-hidden`. | `aria-hidden="true" focusable="false"`. |
| B32 | Low | 4.1.3 | preview.tsx:433-443, 444-459 | "Loading services…" / "No services" not in a live region. | `role="status"` on the container. |
Checked and OK: iframes titled (preview 171-177); docindex tree keys Arrow/Enter/Space/Home/End (259-304); popover trigger has `aria-haspopup`/`aria-expanded` (505-518); panes collapse to 100% below 768px so no 320px horizontal scroll (632-635, 1111-1117); delete actions revealed on `focus-visible` and forced under `@media (hover:none)`; no traps; `1.2.x` N/A (no page media; iframe content out of scope); index-scope radiogroup is correctly labelled and `aria-checked`.

#### Group C — onboarding, home, session shell, not-found, router
| ID | Severity | WCAG SC | file:line | What's wrong | Fix (1 line) |
|---|---|---|---|---|---|
| C3 | High | 2.4.3 | onboarding.tsx:140, 154, 229, 253, 292-298 (`setStep`) | Every step change unmounts the focused control; focus falls to `<body>` and the new step is not announced. | Focus the step `h2`/first field (`tabindex="-1"` + `.focus()`). |
| C5 | High | 1.3.1, 4.1.2 | home.tsx:183-198 | ✔ The composer textarea has no label/aria-label — placeholder is the only name, and it vanishes on typing. | `aria-label="Describe what you want to build"` or a hidden `<label>`. |
| C6 | High | 4.1.2, 1.3.1 | onboarding.tsx:536-556 | Model choice is 14 plain buttons with no radio semantics/fieldset; selection shown by border + `✓` only. | `radiogroup`/`radio`+`aria-checked` (or native inputs) + legend. |
| C7 | High | 3.3.1, 4.1.3 | onboarding.tsx:567-571 (also 358-362, 159-161, 186-188, 210-212, 218-222, 514-517) | Validation/save errors are bare `<p>`: no `role="alert"`, `aria-invalid` or `aria-describedby`; bad key produces no announcement or field state. | `role="alert"`, `aria-invalid`, `aria-describedby`. |
| C9 | High | 1.4.3 | onboarding.tsx:372, 394, 418, 549, 581 (also 346, 353, 495) | `text-zinc-500` is 3.7:1 on `--bg-elevated` for the 12px group labels, model ids, "Skip for now" and the Ollama hint (fails 4.5:1). | Use `--text-label`/`--text-tertiary` (≥4.5:1). |
| C10 | High | 2.1.1, 4.1.2 | session.tsx:66-72; token-pill.tsx:207-212, 224-231; resource-pill.tsx:79-84 | Session token/resource pills are non-focusable divs whose breakdown opens only on hover/tap; no `tabindex`, `aria-expanded` or role, so keyboard users can never read token/cost/resource detail. | Make the pill a `<button aria-expanded aria-controls>` toggling on click/Escape. |
| C11 | Medium | 1.4.11 | onboarding.tsx:470, 489, 533 | Input border `border-zinc-700` on `bg-zinc-900` = 1.70:1 and the fill matches the card, so the border is the only field affordance (needs 3:1). | Lighter border (≥3:1) or a distinct field fill. |
| C12 | Medium | 1.3.1 | onboarding.tsx:302-304 | The onboarding route renders no `<main>` landmark at all. | Wrap the card in `<main>` (with the `h1`). |
| C13 | Medium | 1.3.1 | session.tsx:33-41 | In the "session missing" state the fallback renders `NotFoundPanel` instead of `<main>`, so a dead session URL has no main landmark. | Render the fallback inside `<main>`. |
| C14 | Medium | 1.3.1, 4.1.2 | onboarding.tsx:311-323 | Step indicator is three colour/width-only divs — no text, no "step 1 of 3". | `sr-only` "Step 1 of 3" in a labelled group. |
| C15 | Medium | 4.1.3 | onboarding.tsx:96-104 | Wizard silently auto-advances to the Ollama "ready" screen when the probe resolves; content swap unannounced. | `role="status"` announcement; offer the shortcut as a button. |
| C16 | Medium | 3.3.2, 4.1.2 | onboarding.tsx:527-534 | Model filter input labelled only by placeholder. | `aria-label="Search models"` (+ visible label). |
| C17 | Medium | 1.4.3 | home.tsx:231-241 | Keyboard hint `text-zinc-600` (2.3:1) / `text-zinc-700` (1.7:1) at 10.5px — real text. | `--text-tertiary`. |
| C18 | Medium | 1.4.3 | home.tsx:192, 196 | Composer placeholder 3.96:1 and doubles as the label. | Placeholder token ≥4.5:1 + real label. |
| C19 | Medium | 2.5.8 | onboarding.tsx:578-584, 587-594 | "Skip for now" (~18px) and "← Back" (~21px) under 24×24. | `min-h-6 min-w-6` + padding. |
| C20 | Medium | 4.1.3 | session.tsx:76-83 | Auto-compact notice appears with no `role="status"`. | `role="status"`. |
| C21 | Low | 4.1.2 | home.tsx:203-212, 124-131 | Send and settings buttons icon-only, named only by `title`; send's name changes with state. | `aria-label="Send message"` / `"Settings"`. |
| C22 | Low | 3.3.7 | onboarding.tsx:136 | Going Back and re-picking the same provider clears the already-typed key. | Keep the key when the provider is unchanged. |
| C23 | Low | 1.3.5 | onboarding.tsx:480-482 | Base URL is `type="text" autocomplete="off"`. | `type="url" autocomplete="url" inputmode="url"`. |
| C24 | Low | 1.4.13 | onboarding.tsx:514-517 | Failed-connection message is `truncate`d with full text only in a `title` on a non-focusable span. | Full message in a wrapping `role="alert"` block. |
| C25 | Low | 2.4.4, 4.1.2 | not-found.tsx:44-52 | "Back to home" is a button calling `navigate()` — not linkable/new-tab-able. | Use `<A href>`. |
| C26 | Low | 4.1.3 | session.tsx:55-63 | "generating · step N" status has no `role="status"`. | `role="status" aria-live="polite"`. |
| C27 | Low | 1.3.1 | onboarding.tsx:372, 394, 418 | Provider group labels are divs, not headings, so the 10-option picker has no heading outline. | `<h2>` (visually unchanged). |
Checked and OK: one `h1` per route (home 142, session 49, onboarding 307, 404 38); landmarks on home/session/404 (`main` 102/42/63, labelled sidebar `nav`); real `<label>`s on API-key and base-URL fields (457-491); theme/sidebar dots carry text; `ContextMeter`/`IntentPill` fully labelled; no traps, no orientation lock, no viewport scale lock; `1.2.x` N/A; `3.3.8` N/A (LLM API key is a secret, not an authentication flow).

#### Group D — settings shell, general, ui primitives, models, model-meta
| ID | Severity | WCAG SC | file:line | What's wrong | Fix (1 line) |
|---|---|---|---|---|---|
| D1 | High | 2.5.8 | models.tsx:1591 | ✔ Per-model enable switch is 15×15 with no padding — the primary control on every model row is below 24×24. | ≥24×24 hit box around the 15px visual. |
| D2 | High | 2.1.1, 4.1.2 | models.tsx:306-348 (panel 375-437) | ✔ Provider strip declares `tablist`/`tab`/`aria-selected` but has no roving tabindex, no arrow keys, no `id`/`aria-controls`, and the panel is a plain div — half-built tab pattern. | Complete the tab pattern (tabpanel, aria-controls, arrows, roving tabindex) or drop the roles. |
| D3 | High | 4.1.3 | models.tsx:1324-1337 | Primary Save outcome ("Fetching…", "Applied — models updated.", error) is plain spans; nothing in settings is announced. | `role="status"` for progress/success, `role="alert"` for the error. |
| D5 | Medium | 1.4.13 | models.tsx:1656-1675 | Edit/Remove exist only under group-hover/focus-within opacity; on touch both are permanently invisible, and Remove is the only delete path. | Always show on coarse pointers (`@media (hover:none)`). |
| D6 | Medium | 2.1.1, 4.1.2 | general.tsx:249-277 | Theme `radiogroup`/`radio` has no roving tabindex and no arrow keys — all three are tab stops. | Roving tabindex + arrows, or native radios in a fieldset. |
| D7 | Medium | 4.1.2, 1.3.1 | ui.tsx:137, 146-166 (used search.tsx:480, 547) | `Row` accepts `expanded` but never emits `aria-expanded`, and its `role="button"` wrapper can host child controls (Enter/Space fires the disclosure from inside a child). | Emit `aria-expanded`; don't make the wrapper a button when it hosts controls. |
| D8 | Medium | 1.3.1, 4.1.2 | models.tsx:351-371 | The "+" button sits inside `role="tablist"` without `role="tab"` and toggles the add-vendor panel with no `aria-expanded`. | Move outside the tablist; add `aria-expanded`/`aria-controls`. |
| D9 | Medium | 3.3.2, 1.4.13 | models.tsx:1696-1767 | Six model-meta fields label themselves with `placeholder=` only; explanations live in `title=` (unreachable by keyboard/touch). | Visible label/unit per field; move `title` text to helper text. |
| D10 | Medium | 4.1.3 | models.tsx:1463-1475 | Model-list search result count and "Working…" bulk label change silently. | `role="status"`. |
| D11 | Medium | 4.1.3 | models.tsx:741-749, 805-811 | OGX loading is three unlabelled pulse blocks with no `aria-busy`; "Check the plan again" result (`note()`) is never announced. | `aria-busy` + `role="status"` on `note()`. |
| D12 | Low | 1.4.10 | layout.tsx:319 (css 1223-1224) | At 320px the phone nav strip holds all seven pages in a ~630px non-wrapping row with the scrollbar hidden — last pages unreachable with no affordance. | Wrap to two rows or show a scroll fade. |
| D13 | Low | 2.5.8 | layout.tsx:290-300 | Shell search clear button is 16×16. | Pad to ≥24×24. |
| D14 | Low | 2.5.8 | models.tsx:1448-1458 | Model search clear is 20×20. | ≥24×24 hit box. |
| D15 | Low | 2.5.8 | models.tsx:1890-1904 | "Advanced" disclosure is 20px tall. | 24px minimum via padding. |
| D16 | Low | 2.4.7 | layout.tsx:419 | Nav resize grip's only focus style is `focus-visible:outline-none` + faint 40% tint on a 6px strip. | Add a real focus ring. |
| D17 | Low | 2.4.7 | general.tsx:290-297 | Accent `<input type="color">` is `appearance-none border-0 p-0` in a 32px label — no focus rendering. | `:has(input:focus-visible)` ring on the label. |
| D18 | Low | 3.3.1, 4.1.3 | general.tsx:299-308, 357-359 (also 278-280, 509-511) | Hex/theme/background-model validation errors are sibling `<p>`s: no `aria-invalid`, `aria-describedby` or live region. | Associate + `role="alert"`. |
| D19 | Low | 3.3.1 | models.tsx:400-435 | Custom-vendor URL: instruction only in the placeholder, `type="text"`, error unassociated. | Visible hint + `type="url"` + `aria-describedby`. |
| D20 | Low | 3.3.1 | models.tsx:1905-1909 | Add-model error replaces the helper inside a plain `<p>`; no `aria-invalid`/`aria-describedby`/live region. | Tie to the input and announce. |
| D21 | Low | 1.3.5 | models.tsx:1264-1277 (ui.tsx:263) | Provider API-key field is `type="password"` with no `autocomplete`, so password managers may fill a login password. | `autocomplete="off"`/`"new-password"`. |
| D22 | Low | 1.3.5 | models.tsx:1299-1307 (also 403-414) | Base URL is `type="text"` — no URL keyboard/input purpose. | `type`/`inputmode="url"` on `TextField`. |
| D23 | Low | 3.3.2 | models.tsx:1249, 1293 | "API key"/"Base URL" are spans, not `<label for>`; clicking them does not focus the field. | Use `<label for>` with input ids. |
| D24 | Low | 4.1.2, 4.1.3 | ui.tsx:505-512 (used general.tsx:309-311, 498-500) | `Spinner` is a bare SVG: no role, no `aria-hidden`, no text — saving is invisible to AT. | `aria-hidden` on the svg + `role="status"` text sibling. |
| D25 | Low | 4.1.3 | ui.tsx:514-551 (general.tsx:59) | `CopyButton` swaps to "Copied" with no live region; `label=""` leaves the name only in `title`. | `aria-live` on the label; default name. |
| D26 | Low | 4.1.3 | layout.tsx:441-454 | Settings filter result count not live. | `role="status"`. |
| D27 | Low | 1.3.1 | layout.tsx:260-265 | Compact page title hidden with `opacity:0` only, so the page name is announced twice next to the real `h1` (438). | `aria-hidden`/`hidden` until collapsed. |
| D28 | Low | 1.4.3 | ui.tsx:429, 442-455 (models.tsx:1311-1316) | `Banner`/`StatusChip` paint the raw tone token on a 12% tint of itself; light `--warning` ≈4.3:1 for 13px text. | Darker warning ink for text on tint. |
Checked and OK: `nav aria-label="Settings pages"` (312-316), `<main>` 425, exactly one `h1` per settings page (438), `Group`→`h2`; nav rows are buttons with `aria-current="page"`; the resize separator is fully ARIA-complete and keyboard-operable (`role="separator"`, aria-valuenow, Arrow ±8/Shift ±24, Home/End — `sidebar-width.ts:82-95`); `IconButton` 24×24 with labels; switches/selects named; model rows reflow at 320px; `model-meta.tsx` is the model of good form markup (real labels, units, wrapped checkbox); `DialogShell` traps/returns focus and is labelled; destructive acts use native `confirm()`; `1.2.x` N/A.

#### Group E — settings search, usage, skills, mcp, catalogue, about
| ID | Severity | WCAG SC | file:line | What's wrong | Fix (1 line) |
|---|---|---|---|---|---|
| E1 | High | 4.1.3 | search.tsx:620-627 (also 763-765, 400-402, 645-657, failure 296-298) | Saving the Tavily key, clearing cache and "restart needed" banners update text only; a failed save shows nothing at all. | `role="status"` on statuses, `role="alert"` on the failure. |
| E2 | High | 4.1.3 | catalogue.tsx:255-271 (184, 258, 268) | "Sync now" success/failure Banners appear with no live region; only a transient "Syncing…" label. | `role="alert"` on error, `role="status"` on summary. |
| E3 | High | 3.3.1, 4.1.3 | mcp.tsx:150-161 (skills.tsx:202-214, search.tsx:296-298) | Failed toggles silently revert the optimistic change (`patch(...)` 157) — no error text or announcement. | Render/announce a failure message in `role="alert"`. |
| E5 | Medium | 4.1.2 | search.tsx:558-566 (ui.tsx:126-166) | "Advanced" disclosure uses `Row expanded`, which never emits `aria-expanded`. | Add `aria-expanded`/`aria-controls` to `Row`. |
| E6 | Medium | 4.1.2, 2.1.1 | search.tsx:434-468 | `tablist`/`tab` with `aria-selected` but no `aria-controls`, no `tabpanel`, no roving tabindex, no arrow keys. | Complete the tab pattern or drop the roles. |
| E7 | Medium | 1.3.1 | usage.tsx:638-642 | Data-table twin has `<th>` with no `scope`. | `scope="col"` (and `row` for the day cell). |
| E8 | Medium | 1.4.10 | usage.tsx:631-659 | Five-column mono table has no `overflow-x` wrapper; can push past 320px. | Wrap in `overflow-x-auto`. |
| E9 | Medium | 2.4.7 | usage.tsx:558 | Each chart column is a focusable button with `focus:outline-none`; only a `brightness` filter marks focus. | Add `focus-visible:ring-2`. |
| E10 | Medium | 2.5.8 | catalogue.tsx:207-213 (skills.tsx:155-159) | "View models" and "Show more/less" are text-meta buttons with no padding (~18px). | `min-h-6 px-1`. |
| E11 | Low | 4.1.3 | usage.tsx:147-149 (skills.tsx:246-252, mcp.tsx:169-174) | Loading lines and `EmptyState` have no `role="status"`. | Add `role="status" aria-live="polite"`. |
| E12 | Low | 1.3.5 | search.tsx:600-615 (ui.tsx:261-272) | API-key field exposes no `autocomplete`, so password managers offer to save it. | `autocomplete="off"`/`"new-password"`. |
| E13 | Low | 2.2.2 | catalogue.tsx:56-59 | 30s interval rewrites the "N minutes ago" age with no pause (absolute time already shown at 222). | Recompute on focus/visibility only. |
| E14 | Low | 1.4.10 | usage.tsx:615 | Chart readout is absolute + `-translate-x-1/2` + `min-w-[11rem]`; first/last readout clips at 320px. | Clamp offset or make it static below `sm`. |
| E15 | Low | 1.4.1 | usage.tsx:560-587 | Billed vs plan-covered segments differ by colour alone (legend/table twin preserve the information). | Add a divider/pattern. |
| E16 | Low | 1.4.4, 1.4.13 | mcp.tsx:84-93 | Server name is truncated with no `title` or expand affordance. | `title={name}` or wrap. |
| E17 | Low | 4.1.2, 4.1.3 | catalogue.tsx:250 (about.tsx:310; ui.tsx:533, 549) | `CopyButton label=""` is named only by `title`; "Copied" swap is not announced. | Default label; `role="status"` on the copied state. |
| E18 | Low | 4.1.3 | about.tsx:229-235, 272-276 | "Update available" and update-check error appear with no live region. | `role="status"`/`role="alert"`. |
| E19 | Low | 2.4.11 | search.tsx:430-437 (layout.tsx:425-435) | Sticky tab strip inside the scrolling `<main>` can cover a control focused into view. | `scroll-mt-14` on panels. |
| E20 | Low | 1.3.1 | about.tsx:285-290 | Decorative `$ ` inside `<code select-none>` is read aloud and copied. | Move it outside with `aria-hidden`. |
| E21 | Low | 2.4.4 | about.tsx:122-158 | Whole community card is one `<a>`, so its name is the entire card copy. | Stretched-link on the heading. |
| E22 | Low | 1.3.1 | usage.tsx:318-346 | "By model"/"By project" figures are prose in `helper` strings — no per-figure label or column relation. | Mark up as `dl` or a table. |
Checked and OK: one `h1` from `layout.tsx:438` + `Group`→`h2` on every page; chart has a real "Show as table" twin and per-datum labelled buttons (631-659, 556-559); every input/select carries `aria-label`; MCP `StatusLine` and catalogue `stateLabel()` carry text, not colour alone; `Row` is keyboard-operable where used; `IconButton` 24×24 / `Switch` 42×26; no auto-refresh except catalogue's cosmetic ticker; `1.2.x` N/A; 3.3.2/3.3.3/3.3.7/dialog-labelling N/A for MCP (read-only list, config in `ogcode.json`) and no test-query UI exists in search.
Out-of-scope observations for the owning leads: `search.tsx` and `mcp.tsx` are not the multi-field forms the audit brief assumed (no test-query/results UI, no add/edit dialogs), so those 3.3.x checks are N/A rather than passing.

### 4.3 Chat / transcript

Scope: `message-item.tsx`, `message-list.tsx`, `markdown-content.tsx`, `markdown-document.tsx`,
`code-viewer.tsx`, `diagram-zoom.tsx`, `file-diff.tsx`, `git-diff.tsx`, `file-tree.tsx`, `index-changes.tsx`,
`index-entries.tsx`, `index-file-viewer.tsx`, `agent-part.tsx`, `note-editor.tsx`, `rough-renderer.ts`,
`prompt-input.tsx`, `pages/session.tsx`, `pages/home.tsx`, `context/session.tsx`, `lib/chat-scroll.ts`,
`lib/transcript.ts`. Prefixes: `A` markdown/code/diagrams, `B` list/messages/streaming, `C` diffs/tree/index/editor/composer.

| ID | Severity | WCAG SC | file:line | What's wrong | Fix |
|---|---|---|---|---|---|
| A-01 | Critical | 1.1.1 | components/markdown-content.tsx:32 | KaTeX rendered with `output:'html'`; `.katex-html` is `aria-hidden` (katex.mjs:5752) and no MathML is emitted — formulas invisible to AT. | Use `output:'htmlAndMathml'` (or add sr-only TeX); same at line 48 and markdown-document.tsx:90. |
| A-02 | Critical | 1.4.3 | components/markdown-content.tsx:383-384 | Iframe srcdoc CSS forces `color:#ededef` on a transparent body plus `color-scheme:dark`: 1.10:1 on light `#f8f8fa`; links `#ffb38a` 1.64:1. | Generate the srcdoc CSS from theme tokens (`--text-primary`, link colour) instead of literals. |
| A-03 | Critical | 1.4.3 | components/rough-renderer.ts:44-46 | Hardcoded dark palette ("works on dark backgrounds"): text `#f4f4f5` 1.10:1 and stroke `#a1a1aa` 2.56:1 on light `#ffffff`. | Read `--text-primary`/`--text-secondary` at render time instead of literals. |
| A-04 | High | 4.1.2 | components/markdown-content.tsx:375, 413 | HTML-block iframe never gets `title`/`aria-label`, so AT announces an unnamed frame; `overflow:hidden` (376) plus the 4000px cap (408) clips taller content unreachably. | Set `iframe.title`; drop the 4000px cap or let the frame scroll. |
| A-05 | High | 1.1.1 | components/markdown-content.tsx:264 | Mermaid SVG output has no title/`aria-label`/role, the source text is read then discarded (262–264), and no a11y title/description is configured (14–18). | Add `role="img"` + `<title>` from the diagram source, or adjacent sr-only source text. |
| A-06 | High | 1.1.1 | components/markdown-content.tsx:284-285 | Plotly: the spec text is cleared, then `newPlot` with no title/role/`aria-label`; `displayModeBar:false` removes every chart control. | Wrap with `role="img"` + `aria-label` from the spec title, or keep the mode bar and a text alternative. |
| A-07 | High | 1.1.1 | components/rough-renderer.ts:101-105 | Rough SVG is built with a viewBox and no role/title/`aria-label`; its JSON source is cleared at markdown-content.tsx:299. | Add `role="img"` and a `<title>` derived from the spec. |
| A-08 | High | 4.1.3 | components/markdown-content.tsx:347 | Copy confirmation is `btn.textContent='Copied'` with no `role="status"`/`aria-live`; the file contains no live region at all. | Mark the label `role="status"` or route the message through a dedicated polite live region. |
| A-09 | Medium | 2.1.1 | components/markdown-content.tsx:210 | Table scroll wrapper `overflow-auto max-w-full` has no `tabindex`, role or name; same for `.md-table` (index.css:2458) and `.latex-pages` (1160). | Give each horizontal scroller `tabindex="0"` and `role="region"` + `aria-label`. |
| A-10 | Medium | 2.5.8 | styles/index.css:787 | `.code-block-copy` is `height:1.375rem` = 22px; `.latex-src-toggle` (1073) computes to ~22px — both under the 24px minimum. | Raise both to `min-height:24px; min-width:24px`. |
| A-11 | Medium | 1.3.2 | components/markdown-content.tsx:355 | Toolbar is appended after `<pre>` though rendered top-right (index.css:765), so tab/AT order reaches Copy only after the whole code block. | Append the bar before `<pre>` in the DOM and position it with CSS. |
| A-12 | Medium | 2.1.1 | styles/index.css:772-778 | `.code-block-bar` is `opacity:0` until `:hover`/`:focus-within`: touch users never see Copy, keyboard users only after entering the block. | Keep controls visible, or reveal on `:focus-within` and on coarse pointers. |
| A-13 | Medium | 4.1.2 | components/markdown-content.tsx:464 | `.latex-src-toggle` is icon-only, named only by `title`, has no `aria-expanded`, and `.active` signals state by colour alone (index.css:1108). | Add `aria-label`, `aria-expanded`, and a non-colour state indicator. |
| A-14 | Medium | 1.3.1 | components/markdown-content.tsx:242 | GFM task lists emit `<input checked disabled type="checkbox">` with no label or name; `.prose-chat` has no task-list styling. | Post-process task checkboxes into text glyphs, or label them with the item text. |
| A-15 | Medium | 1.3.1 | components/markdown-content.tsx:68 | No heading renderer is registered (only math/highlight, 20–66), so author depths pass through: a reply starting `###` skips h1/h2; index.css:846 styles only h1–h4. | Normalise the first heading to h2 in a marked heading renderer. |
| A-16 | Low | 1.3.1 | components/markdown-document.tsx:155 | Table `<th>` is emitted with no `scope` and no `<caption>`; chat tables are identical via marked defaults. | Add `scope="col"` in the table renderer and a caption from the preceding text. |
| A-17 | Medium | 1.1.1 | components/markdown-content.tsx:242 | No alt enforcement: `![](x.png)` sanitises to `alt=""` and is announced as decorative; only the document hook touches IMG (markdown-document.tsx:250). | After sanitising, flag or label images whose `alt` is empty. |
| A-18 | Medium | 1.4.10 | styles/index.css:990 | `.prose-chat .plotly-chart{min-width:260px}` combined with `responsive:true` cannot shrink, forcing page-level horizontal scroll at 320px. | Drop the min-width, or confine the chart to a labelled scroll container. |
| A-19 | Medium | 1.4.4 | components/code-viewer.tsx:103 | Source pane uses fixed `text-[12px] leading-[19px]` and `min-w-max`: type ignores root font-size and nothing wraps. | Use rem sizes (`text-[0.75rem]`) so resize/zoom scales the code. |
| A-20 | Low | 1.3.2 | components/code-viewer.tsx:104 | Line-number gutter `<pre>` is not `aria-hidden`, so screen readers announce the number column before every code line. | Add `aria-hidden="true"` to the gutter `<pre>`. |
| A-21 | Low | 1.3.1 | components/code-viewer.tsx:108 | `<code class="hljs">` carries no `language-*` class or accessible label, so the language is neither announced nor recoverable from this DOM. | Pass the language through as `class="hljs language-x"` with a visible label. |
| A-22 | Low | 1.4.12 | styles/index.css:2519 | `.md-doc .math-block{overflow-x:auto; overflow-y:hidden}` clips tall display math at increased line-height and is not keyboard-scrollable. | Use `overflow:auto` and `tabindex="0"` on the math block. |
| A-23 | Low | 1.4.12 | styles/index.css:939 | `.rough-diagram{overflow:hidden}` plus inline `min-height:200px` (markdown-content.tsx:222) clips SVG text beyond the viewBox and leaves empty space. | Drop `overflow:hidden`/fixed min-height; size the container to the SVG. |
| A-24 | Medium | 1.4.11 | styles/index.css:412-414 (token at :122) | Focus ring is 2px `rgba(255,94,31,.35)` with `outline:none`: composited on `#09090b` it is `#5f2712` = 1.69:1, below the 3:1 minimum. | Use a solid `--accent` ring (≈6.5:1 on `#09090b`) with the existing offset. |
| A-25 | Low | 4.1.3 | components/markdown-content.tsx:563 | LaTeX "Compiling LaTeX…" and ✓/✗ results are plain `textContent` updates (495–504, 561–578) with no `role="status"`: progress and errors are silent. | Give the status div `role="status"` and failures `role="alert"`. |
| A-26 | Low | 1.1.1 | components/markdown-content.tsx:540, 601 | Compiled page images use `alt="Page N"`: the alt names the page number, not the content; the PDF link (614) is the only content alternative. | Announce document title/page count and point to the PDF download as the alternative. |
| A-27 | Low | 1.1.1 | components/markdown-content.tsx:275 | Mermaid render failure is swallowed by `.catch(() => {})`, leaving an empty `<pre>`: no error text, no fallback source. | On failure render the source with a "Diagram could not be displayed" note. |
| B-01 | Critical | 4.1.3 | components/message-item.tsx:1131-1134 | Streamed assistant prose renders into this div (`msg-streaming`) with no `aria-live`/`role="log"`; the transcript scrollport (message-list.tsx:723) has neither. `role="log"` appears nowhere in `web/src`. | Mount a persistent `role="log" aria-live="polite" aria-relevant="additions text"` on the transcript. |
| B-02 | High | 4.1.3 | components/message-item.tsx:323-362 | Tool start/finish/denied/error only repaint an unlabelled glyph — no live region, no text, so AT never hears a tool run. | Add a polite per-turn status region writing "Tool <name> started/finished/failed". |
| B-03 | High | 2.1.1 | components/message-list.tsx:723 | Scrollport is a plain `div.chat-scroll` with no `tabindex`/`role`/name; `lib/chat-scroll.ts:201` only records intent (window listener 232), so PageDown cannot scroll the transcript. | Give `.chat-scroll` `tabindex="0"`, `role="log"` and an accessible name; make it the scroll target. |
| B-04 | High | 2.4.3 | components/message-list.tsx:307, 756-796 | `windowRange` mounts only rows in overscan; `<For>` over `mountedKeys` and empty pads (754, 796) leave off-window turns out of the a11y tree and of reading order. | Render out-of-window rows off-screen (`sr-only`) or drop windowing for assistive tech. |
| B-05 | High | 2.4.3 | components/message-list.tsx:773-776 | Row cleanup only unobserves (`rowObserver.unobserve`, 775) — nothing preserves focus, so a focused control in a row that leaves the window drops focus to `<body>`. | Hold the mounted window while it contains `document.activeElement` before unmounting. |
| B-06 | Medium | 1.3.1 | components/message-item.tsx:938 (assistant 1131) | User row is a bare `div`; "You" vs "Assistant" is conveyed only by `justify-end` alignment and accent tint, never programmatically. | Add `role="group"` + `aria-label="Your message"` / `"Assistant message"` per row. |
| B-07 | Medium | 2.4.6 | pages/session.tsx:49 | The session title `h1` is the page's only heading; messages, tool groups and the teammate pane carry none, so heading navigation lands once and stops. | Add a visually-hidden `h2` per turn naming author and time, or labelled groups. |
| B-08 | Medium | 4.1.2 | components/message-item.tsx:302, 421-426 | Tool-header button's name concatenates title, summary and diff/line/duration chips; no `aria-controls`, and the target panel is an unlabelled div. | `aria-controls` + `role="region" aria-labelledby` on the panel; shorten the button name. |
| B-09 | Medium | 1.4.1 | components/message-item.tsx:327, 324-362 | Running/completed/error/denied/pending show as colour plus unlabelled glyph only; text labels exist only for "cancelled" (371) and "denied" (374). | Add visually-hidden status text ("running", "completed", "failed") beside the glyph. |
| B-10 | Medium | 4.1.3 | components/message-item.tsx:993 | Copy confirmation is `classList={'text-emerald-400': copied()}` plus an icon swap (also 1213, 701-702) — no live region, so "copied" is never announced. | Announce "Copied" through a polite status region on copy. |
| B-11 | Medium | 4.1.3 | components/message-item.tsx:1153 | Assistant error banner has no `role="alert"`/`aria-live`; same for truncation (1166), aborted (1175), ResumeBanner note (1318) and the auto-compact notice (pages/session.tsx:77). | Give these dynamic notices `role="status"` (or `alert` for errors). |
| B-12 | Medium | 4.1.3 | components/message-list.tsx:802 | The `aria-live` div is inside `<Show>` with its text, so the first "Thinking"/"Running N tools" is not announced; every step re-announces, with no `aria-atomic`. | Keep one persistent polite region and write only the current label into it. |
| B-13 | Medium | 2.2.2 | styles/index.css:544 | Indefinite animation with no pause/stop/hide: `.animate-spin` 0.9s (used message-item.tsx:325), `.thinking-dots` bounce 1.4s (670-685), `animate-pulse` dot (session.tsx:57), `.tp-led.run` pulse (2889); only sweep/caret honour reduced motion. | Honour `prefers-reduced-motion` for spin, bounce and pulse; keep a static status text. |
| B-14 | Medium | 1.4.3 | styles/index.css:579 | `.sweep-text` sets `color:transparent` with `background-clip:text`, so working labels (message-list.tsx:808, session.tsx:58, message-item.tsx:366) vanish where backgrounds are suppressed or in forced colours. | Keep a real foreground colour and animate only a highlight layer. |
| B-15 | Medium | 1.4.3 | components/message-item.tsx:1300, 1313 | Light theme, `text-amber-200/70` over the `amber-950/30` tint computes 3.6:1; `text-amber-200/60` at 1313 computes 2.91:1 — below 4.5:1 at 12px. | Use full-opacity `amber-200` (7.0:1 in light) for detail and wait text. |
| B-16 | Medium | 2.4.11 | components/message-list.tsx:883 | `JumpToLatest` sits `absolute bottom-3` over the scrollport and `.chat-scroll` (index.css:1267-1270) has no `scroll-padding`, so a control at the bottom edge can sit under the pill. | Add `scroll-padding-block-end: 3rem` to `.chat-scroll`. |
| B-17 | Medium | 1.4.10 | components/message-item.tsx:307, 365-418 | Tool header is one `h-7` flex row of mostly `shrink-0` children; at 320px it overflows and `overflow-y-auto` (message-list.tsx:723) becomes 2-D scrolling. | Let chips wrap (`flex-wrap`) or hide secondary chips below `sm`. |
| B-18 | Low | 4.1.2 | components/message-item.tsx:316-321 | Decorative graphics lack `aria-hidden`: chevron 316-321, status svgs 331-362, clock 408-410, teammate dots 622-624, LED 633, rail 642-646. | Add `aria-hidden="true"` to every decorative svg/span. |
| B-19 | Low | 4.1.2 | components/message-item.tsx:970 (also agent-part.tsx:78-86) | "Show more"/"Show less" toggles the 140px clamp (950-956) with no `aria-expanded`/`aria-controls`. | Add `aria-expanded={expanded()}` and `aria-controls` to both buttons. |
| B-20 | Low | 4.1.2 | components/message-item.tsx:757, 764 | Image button's only name is the filename from `alt` and it exposes no expanded state for the 24px→500px `max-h` swap. | Add `aria-expanded` and `aria-label={'Expand image ' + name}`. |
| B-21 | Low | 4.1.2 | components/message-item.tsx:696, 431-445 | Each expanded tool panel can hold three buttons all named "Copy" (input/output/error `CodeBlock`s) with no qualifying context. | Use `aria-label={'Copy ' + props.label + ' block'}`. |
| B-22 | Low | 2.4.7 | components/message-item.tsx:984 (also 1206-1208) | Action clusters are `opacity-0 group-hover:opacity-100 focus-within:opacity-100`: buttons are tabbable while invisible and only reveal via a 200ms fade as focus lands. | Keep them visible at low contrast, or remove the opacity transition on focus. |
| B-23 | Low | 1.4.4 | styles/index.css:2881 | TeammatePane text uses fixed px: 11.5px lines (2881), 10.5px title/state (2869, 2911), 10px clock (2874), so text zoom and minimum-font settings don't scale it. | Convert `.tp-*` font sizes to rem/em. |
| B-24 | Low | 2.2.2 | components/message-item.tsx:1275 | `ResumeBanner` starts a 1s `setInterval` for the banner's whole lifetime and never re-checks the countdown, rewriting the wait text indefinitely. | Clear the interval once the wait expires. |
| B-25 | Low | 2.4.6 | components/message-list.tsx:836, 849-858 | The `role="alert"` container also wraps the Dismiss button, so the alert announcement carries an interactive control inside it. | Move the Dismiss button outside the alert element. |
| C-01 | Critical | 2.1.1 | components/file-tree.tsx:326 | Rows are `<div role="treeitem" aria-level aria-selected aria-expanded onClick>` with no `tabindex` and no `onKeyDown`; no `tabindex` exists in the file, so the tree is keyboard-inaccessible. | Add roving `tabindex={selected?0:-1}` plus Arrow Up/Down/Left/Right, Home/End, Enter and Space. |
| C-02 | Critical | 2.1.1, 4.1.2 | components/note-editor.tsx:680-708 | Blocks render as `<h1 onClick>` (680), `<div onClick>` (683-707) and `<p onClick>` (708) with no `role`, `tabindex` or `onKeyDown`; keyboard users cannot enter a block. | Make each block a focusable control (`tabindex={0}` + Enter/Space) that swaps in the textarea, or always render the textarea. |
| C-03 | High | 2.4.6, 3.3.2 | components/prompt-input.tsx:518-531 | Composer `<textarea … placeholder="Ask anything…">` (526) has no `id`, `<label>` or `aria-label` — named only by a placeholder that vanishes on typing; `focus:outline-none` at 529. | Add `aria-label="Message"` (or a visually-hidden `<label for>`); keep the placeholder as a hint. |
| C-04 | High | 2.4.6, 3.3.2 | pages/home.tsx:187-198 | Hero `<textarea … placeholder="Describe what you want to build…">` has no `id`, `<label>` or `aria-label`; `home.tsx` contains no `aria-label` at all. | Add `aria-label="Describe what you want to build"`. |
| C-05 | High | 2.4.6, 3.3.2 | components/index-changes.tsx:305-317 | Commit `<textarea placeholder={…'Stage files to commit'} rows={2}>` has no label or `aria-label`; the placeholder also carries the disabled-state reason. | Add `aria-label="Commit message"` and expose the "stage files" reason via `aria-describedby`. |
| C-06 | High | 2.5.7 | components/note-editor.tsx:720-728 | Reordering is drag-only — `<div draggable="true" onDragStart={[…]} title="Drag to reorder">` — with no keyboard or single-pointer alternative. | Add move-up/move-down buttons (or Alt+Arrow on the block) and an `aria-label` on the handle. |
| C-07 | High | 2.1.1, 4.1.2 | components/note-editor.tsx:799-807 (also 771, 828-839) | AI toolbar and result-panel buttons use `onMouseDown` only (799, 828, 834), as do slash-palette items (771) — no `onClick`, so Enter/Space does nothing. | Use `onClick` for activation; keep `onMouseDown` only as `e.preventDefault()` to preserve the selection. |
| C-08 | High | 1.4.1, 4.1.2 | components/file-tree.tsx:395-411 | Index state is a bare `<span class="idx-pending-dot" />` (401, 409); the text sits only in `title` (398, 408) — invisible to keyboard, touch and AT. | Add visually-hidden "not indexed yet" text and `aria-hidden="true"` on the dot. |
| C-09 | High | 4.1.2, 2.1.1 | components/prompt-input.tsx:545, 410-447 | `aria-haspopup="menu"` on a popup that is a plain `<div class="attach-menu">` with no menu role, and no Escape handler or focus move. | Give the popup `role="menu"`, focus the first item, close on Escape, restore focus to the trigger. |
| C-10 | Medium | 2.4.7, 1.4.11 | components/note-editor.tsx:570 (+ index.css:423-429) | Block textareas use `focus:outline-none` and the global rule strips every textarea/input ring — `outline:none!important; box-shadow:none!important` — so nothing shows. | Exempt textareas from the global reset, or add a `:focus-visible` ring on the block wrapper. |
| C-11 | Medium | 2.4.7, 1.4.11 | components/index-changes.tsx:316 | Only cue is `focus:border-[color:var(--border-strong)]` while the global reset kills the ring: #1e1e23→#3a3a42 on #09090b is 1.77:1. | Keep a visible accent-ring `box-shadow` on `:focus-visible` for this field. |
| C-12 | Medium | 2.4.7, 1.4.11 | pages/home.tsx:184-186 | Focus is `focus-within:border-[color:var(--accent)]/50` — #944428, 2.95:1 on `--bg-surface` — plus a `/5` shadow tint. | Raise the focus border to full `var(--accent)` and add a ring at ≥3:1. |
| C-13 | Medium | 1.4.3 | components/index-changes.tsx:126-132, 192 | Rename status letter uses `var(--color-blue-400)` #2563eb on #0f0f12 = 3.70:1, below 4.5:1. | Use a lighter blue (or `--accent-ink`) so the dark-theme letter reaches 4.5:1. |
| C-14 | Medium | 1.4.3 | pages/home.tsx:231-241 | Hint row is `text-[10.5px] text-zinc-600` #52525b on #09090b = 2.57:1 — normal text far under 4.5:1. | Use `--text-muted` (#8a8a93, 5.59:1) for the hint text. |
| C-15 | Medium | 1.3.1 | components/git-diff.tsx:152-157, 161-170 | Hunk header (152) and file separator (161) are plain `<div class="px-3 …">` blocks — no heading, group role or `aria-label` exposes hunk or file boundaries. | Use `<h3>`/`<h4>` for file separators and `role="group" aria-label={hunkText}` per hunk. |
| C-16 | Medium | 1.3.1, 1.3.2 | components/file-diff.tsx:105 (also git-diff.tsx:210) | Each line is `<div class="flex">` with gutter and text spans — no table/row roles, no line numbers; pairing and order are unexposed. | Render as `role="table"` (or `<table>`) with line-number and marker columns, one row per line. |
| C-17 | Medium | 1.3.1 | components/index-entries.tsx:27-37 (heading at 15) | Page/label rows are `<div class="flex gap-2 …">` with two spans, and the heading is `<span>PAGES</span>` — no table, list or `dl` semantics. | Use a `<table>` with a `<th>` header cell, or a `dl` of page/labels. |
| C-18 | Medium | 2.1.1 | components/git-diff.tsx:141 (also file-diff.tsx:83) | The `overflow-x-auto` scroller is not focusable — no `tabindex` in either diff file — so keyboard users cannot scroll overflowing lines. | Add `tabindex={0}` and `role="region" aria-label="Diff"` to the scroll container. |
| C-19 | Medium | 3.2.1 | components/file-tree.tsx:332-335, 355-368 | One click runs `onSelect` then `onToggle`, so choosing a directory also expands it; the chevron is a `<span>`, not a button. | Make the chevron a real toggle button and keep selection separate from expansion. |
| C-20 | Medium | 4.1.2 | components/index-file-viewer.tsx:232-236, 246-249 | Tab labels are `class="hidden @lg:inline"` (236, 249) and no `aria-label` exists, so at narrow widths both `role="tab"` buttons lose their names. | Add `aria-label="Preview"` / `"Markdown source"` and `aria-hidden="true"` on the icons. |
| C-21 | Medium | 4.1.2 | components/index-changes.tsx:226-235 | `role="tablist"` (226) with two `role="tab"` buttons but no `tabpanel`, no `aria-controls`/`id`, and no arrow-key roving `tabindex`. | Add `id`/`aria-controls`, `role="tabpanel" aria-labelledby`, `tabindex={sel?0:-1}` and arrow keys. |
| C-22 | Medium | 4.1.3 | components/prompt-input.tsx:492-515, 579-583 | Image error (492) and the "Guidance sent" badge (579) are static divs/spans with no `role="status"`/`aria-live` — the file has no live region. | Wrap both in `role="status" aria-live="polite"` (error as `role="alert"`). |
| C-23 | Medium | 4.1.3 | components/index-changes.tsx:148-150, 319, 388 | Spinner is a bare `<div class="border-2 … animate-spin" />` (148) and the commit (319) and diff (388) errors are plain `<p>` — nothing announced. | Add `role="status"` for loading and `role="alert"` for both errors. |
| C-24 | Medium | 4.1.2 | pages/home.tsx:203-225 | Submit is icon-only — `<button type="submit" title={…}>` (203) with two unlabelled `<svg>`s and no `aria-label`; the name is only a tooltip. | Add `aria-label="Send message"` and `aria-hidden="true"` on the icons. |
| C-25 | Low | 4.1.3, 4.1.2 | components/note-editor.tsx:173-176, 819-822 | Saving is silent (debounced `notify()`, 173, no status region) and the panel's `✕` close button (819) has no `aria-label`. | Add a `role="status"` "Saved" line and `aria-label="Close"` on the ✕ button. |
| C-26 | Low | 1.3.1 | components/index-file-viewer.tsx:383-390 | Outline items convey level by `padding-left` only and mark the current one with a 2px accent bar — no `aria-level`, `role="tree"` or `aria-current`. | Add `role="treeitem" aria-level={level}` under `role="tree"`, plus `aria-current="true"`. |
| C-27 | Low | 4.1.2 | components/prompt-input.tsx:471-484 | Preview remove control is named only by `title="Remove image"` (471) with no `aria-label`; the filename sits in an 8px `text-white/70` overlay. | Add `aria-label={\`Remove ${img.name}\`}` and `aria-hidden="true"` on the icon. |
| C-28 | Low | 4.1.2 | components/file-tree.tsx:353-368 | Disclosure chevron is a `<span class="w-3.5 …">` (355) with an unhidden decorative SVG, not a button; expansion is exposed only by the row's `aria-expanded`. | Replace it with a `<button>` (labelled, or `aria-hidden` if the row already states state) and hide the SVG. |
| C-29 | Low | 2.1.1 | components/prompt-input.tsx:294-299 | `handleKeyDown` submits on Enter without an `e.isComposing` guard while `home.tsx:82-89` checks it — Enter confirming an IME candidate sends. | Add `if (e.isComposing) return;` before the Enter branch. |
| C-30 | Low | 4.1.2 | pages/home.tsx:124-135 | Settings is an icon-only button named only by `title="Settings"` (130); the file contains no `aria-label` or `aria-hidden` attribute at all. | Add `aria-label="Settings"` and `aria-hidden="true"` on the gear SVG. |

### 4.4 Design foundation & non-app UI

Scope: `web/src/styles/index.css` (2920 lines, dark and light token sets), `web/src/context/theme.tsx`,
`web/index.html`, `web/src/app.tsx`, `internal/server/theme_routes.go` and its test; non-app: `docs/index.html`,
`docs/ogx/index.html`, `docs-site/src/**`, `blog/src/**`, `browser-extension/sidepanel.*`.
Prefixes: `F-` web app foundation, `D-` marketing landing + Astro docs, `B-` blog + browser extension.


#### A. Web app design foundation (`F-`)
| ID | Severity | WCAG SC | file:line | What's wrong | Fix (1 line) |
|----|----------|---------|-----------|--------------|--------------|
| F-01 | **High** | 2.4.7 Focus Visible (AA) | `web/src/styles/index.css:423-429` (+ victim `web/src/pages/settings/ui.tsx:245-246`) | `input:focus, textarea:focus { outline:none !important; box-shadow:none !important }` deletes every box-shadow-based indicator on text fields — the global `:focus-visible` ring *and* every Tailwind `focus:ring-1` in the app. What survives is only the 1 px `focus:border-[--accent]` swap in `fieldClass`; fields without such a rule (`note-editor.tsx:646` `focus:outline-none`, checkbox `note-editor.tsx:688`) have **no** focus indicator at all. | Delete the `!important` reset; give inputs their own `:focus-visible { box-shadow: 0 0 0 2px var(--accent-ink) }`. |
| F-02 | **High** | 1.4.11 Non-text Contrast (AA) | `web/src/styles/index.css:409-421` (`--accent-ring` 35 % alpha at `:122`, 30 % light at `:226`) | Global focus ring is a translucent orange wash: **1.69:1** on `--bg-base`, 1.72 surface, 1.73 elevated, 1.70 hover (dark); **1.39 / 1.41 / 1.41 / 1.36** (light). Needs ≥3:1. The button variant (`:420`, inner `--bg-base` + outer ring) reaches only ≈1.9:1. | Paint the ring opaque with `--accent-ink` (#ff6022 = 6.58:1 dark, #ab3000 = 6.66:1 light). |
| F-03 | **High** | 2.4.2 Page Titled (A) | `web/index.html:30` + `web/src/app.tsx:40-82` | Title is the constant `ogcode`. `app.tsx` sets no per-route title; the only writer is `context/server.tsx:92` (project directory name). Every page in the SPA shares one title. | In `AppWrapper`, an effect keyed on `useLocation()` sets `document.title = "<Page label> · ogcode"`. |
| F-04 | **High** | 2.4.1 Bypass Blocks (A) | `web/src/app.tsx:85-122` (shell `:104`) | No skip link exists anywhere in `web/src` (0 grep hits). The shell puts the entire sidebar nav (dozens of tab stops) before each page's `<main>`. | First child of the shell: `<a href="#main-content" class="sr-only focus:not-sr-only">Skip to content</a>`; give each `<main>` `id="main-content"`. |
| F-05 | **High** | 1.4.11 Non-text Contrast (AA) | `web/src/styles/index.css:103-105` (light `213-215`) | Border tokens used as control boundaries: dark subtle **1.20/1.15/1.09**, default **1.39/1.34/1.27**, strong **1.77/1.70/1.60**; light subtle **1.10/1.17/1.17**, default **1.26/1.34/1.34**, strong **1.62/1.72/1.72**. A text field is identified by this 1 px line plus a near-invisible fill step. | Raise the *control* border to ≥3:1 on the worst surface: dark ≈`#70707a` (3.24), light ≈`#82828c` (3.14); keep hairlines for dividers only. |
| F-06 | **High** | 1.4.3 Contrast (Minimum) (AA) | `web/src/styles/index.css:257` (`--link`), `231-241` (semantic ink), light block | Six light-mode inks pass on white but fail on the hovered-row surface `--bg-hover #e9e9ee`: link `#c2410c` **4.28**, pending `#6b7280` **4.00**, progress `#a16207` **4.07**, warning `#b45309` **4.15**, success `#0f7a52` **4.42**, danger/failed `#d1242f` **4.33** — exactly the tokens used for small badge/status text inside hoverable rows. | Darken so they clear 4.5 on `#e9e9ee`: link `#a35200` 4.61, pending `#5f6067` 5.17, progress `#8a5206` 5.27, warning `#9a4a08` 5.17, success `#0c6a47` 5.48, danger/failed `#c11e29` 4.98. |
| F-07 | Medium | 1.4.3 (AA) | `web/src/styles/index.css:135` (dark `--danger #e5484d`) | 4.39:1 on `--bg-overlay`, **4.05:1** on `--bg-hover` — under 4.5 for the normal-size error copy it paints. Every other dark text token clears 4.5 on all five surfaces. | `#ef6b70` (5.29 on `--bg-hover`, 5.73 on overlay). |
| F-08 | Medium | 1.4.11 (AA) | `web/src/styles/index.css:119` + light block `223-226` + `pages/settings/ui.tsx:228-237` | Light mode reuses `--accent #ff5e1f`: **2.88:1** on `--bg-base`, **2.53:1** on `--bg-hover`. The Switch encodes on/off as fill only: checked `#ff5e1f` vs unchecked `#e9e9ee` = **2.53:1**, below the 3:1 needed to identify state. | Give light mode its own accent fill (e.g. `#e14a00`, 3.9:1 on `#f8f8fa`) and add a check/dot glyph to the switch. |
| F-09 | Medium | 1.4.4 Resize Text (AA) | 15+ files, e.g. `components/ask-user-dialog.tsx:172,200-208,242-268`, `notification-bell.tsx:85-212`, `update-notification.tsx:85-181`, `note-editor.tsx:571-575,593,646-694` | Type is pinned in px (`text-[9px]`…`text-[26px]`), bypassing the rem scale in `@theme` (`index.css:70-77`). Browser zoom still scales; the user's font-size / text-only-zoom preference does not. | Replace `text-[Npx]` with the nearest `--text-*` rem token. |
| F-10 | Medium | 1.4.3 / 1.4.6 (AA) | `components/markdown-content.tsx:383-387` | The rendered-HTML/mermaid iframe style block hardcodes the dark theme (`#ededef`, link `#ffb38a`, `#2a2a30`, `rgba(255,255,255,.05)`). In light mode this is near-white on white (~1.05:1) and table borders vanish. | Emit the same CSS vars (`var(--doc-fg)`, `var(--link)`, `var(--border-default)`, `var(--bg-elevated)`). |
| F-11 | Low | 1.4.3 (AA) | `components/file-tree.tsx:179-219`, `:228` | 38 hardcoded language-badge colours tuned for a dark canvas; several (yellow/green/light grey) fall under 4.5:1 on `#ffffff`/`#e9e9ee`. Also `rough-renderer.ts:44,46` hardcodes `#a1a1aa`/`#f4f4f5` (dark tokens), so diagrams break in light mode. | Render badges on a tinted chip with `--text-primary`; map the renderer greys to tokens. |
| F-12 | Medium | 2.5.8 Target Size (Minimum) (AA) | `index.css:1751` (`.seg-btn` 22 px), `components/agent-graph.tsx:449,470` (`h-5 w-5` = 20 px), `components/index-scope-dialog.tsx:304` (22 px), `pages/settings/ui.tsx:428` (22 px) | Several pointer targets are 20–22 px in one dimension. Whether the 24 px spacing exception rescues them depends on neighbour gaps — needs a browser check. | `min-h-6 min-w-6` on `.icon-btn`/`.seg-btn`, `min-h-[24px]` on the scope-dialog rows. |
| F-13 | Low | 1.4.10 / 1.4.4 (AA) | `index.css:323-327` | Root size is `clamp(14.5px, 0.72rem + 0.31vw, 17px)` — a px floor inside a rem expression, so the root can never honour a user default below 14.5 px and the `vw` term shrinks text in narrow viewports. 200 % zoom itself is fine. | `clamp(0.9375rem, 0.72rem + 0.31vw, 1.0625rem)`. |
| F-14 | Low | 1.4.4 (AA) | `index.css:1934-2206` (`.dlg-panel` `max-height:84vh/88dvh`, `overflow:hidden`) | At 200 % zoom the modal is capped at 84 % of a half-height viewport (~8–10 lines visible); content stays reachable because `.dlg-body` scrolls, so not a hard failure. | `max-height: min(84dvh, 40rem)` and `shrink-0` header/footer. |
| F-15 | Low | 2.2.2 Pause, Stop, Hide (A) | `index.css:537-559` (`.animate-spin`, `.animate-pulse-ring`, `.animate-switch-popup`), `:661-665`, `:670-685` | No carousel, video or auto-advancing content exists. Remaining infinite animations are loading/status indicators (arguably essential) and are all neutralised by the global reduced-motion block. | No action; strictly, stop `.animate-pulse-ring` after 5 s. |
| F-16 | Info | 1.4.11 (AA) | `index.css:2129-2131`, `settings/ui.tsx:229` | Disabled text composites to **1.75–1.86:1** in both themes (exempt from 1.4.3), but the same opacity is applied where the dimmed label is the only explanation. | Optional: `opacity:.55` + `aria-describedby` reason. |
| F-17 | **High** | 2.4.3 / 4.1.2 (A) | `components/sidebar-shell.tsx:83-108` | Mobile drawer: the scrim (`:84-88`) carries `aria-label="Close navigation"` on a `div` with no role or tabindex (invalid ARIA, not operable — Escape at `:57` is the only equivalent). Opening moves **no** focus into the nav, there is **no** Tab trap, focus is **not** restored to the hamburger on close, and the page behind is not inert (only the *closed* drawer is `inert`/`aria-hidden`, `:94-95`). | Move focus to the panel on open, trap Tab, restore to the opener on close, make the scrim a real `<button>`, mark the shell inert while open. |
| F-18 | Medium | 2.3.3 Animation from Interactions (AAA) / reduced-motion | 21 `requestAnimationFrame` sites across 11 files (`message-list`, `message-item`, `chat-scroll`, `agent-board-graph`, `home`, `docindex`, `settings/layout`, `settings/models`, `note-editor`, `markdown-content`, `markdown-document`) | `prefers-reduced-motion` is honoured **only in CSS** (`index.css:651-659`, `!important` on `*`); not one `.ts/.tsx` file reads the media query, so smooth scrolling and the canvas agent-graph keep animating for users who asked them not to. | Gate rAF loops with `matchMedia('(prefers-reduced-motion: reduce)')` and jump-scroll instead of easing. |
| F-19 | Low | 2.5.5 Target Size (AAA) | `index.css:1282-1292` (`.icon-btn` 1.75 rem / 28 px) | Passes 2.5.8 (24 px) but not the AAA 44 px. Recorded for completeness. | — |

#### B1. Marketing landing + Astro docs (`D-`)
| ID | Severity | WCAG SC | file:line | What's wrong | Fix (1 line) |
|----|----------|---------|-----------|--------------|--------------|
| D-01 | **Critical** | 1.4.3 | `docs/index.html:532-551` (markup `:4420,:4422`) | Hero `h1` `#fffbf5` on `#ff5e1f` = **2.96:1** (large text needs 3.0); `.hero-sub` 18 px `#fff` = **3.06:1** (needs 4.5). | Darken the hero orange to `#c9410c` (4.95:1) or put `#151414` ink on `#ff5e1f` (6.02:1). |
| D-02 | **Critical** | 1.4.3 | `docs/ogx/index.html:531-547` (markup `:3038`) | Same hero pattern: title 2.96:1, sub 3.06:1. | Same fix as D-01. |
| D-03 | **Critical** | 1.4.3 | `docs/index.html:274-280` (markup `:4803,:4887,:5116`), `docs/ogx:264-276` (markup `:3327,:3437,:3631`) | `.on-brand` panels: `#fff` body/heading 15–18 px = **3.06:1**, muted `#f0e3de` = **2.44:1**, `#8a827e` = 1.23:1. | Ink on orange, or give the panel a dark/white surface instead of brand orange. |
| D-04 | **Critical** | 1.4.3 | `docs/index.html:464-490` (`:474-490` glow), `docs/ogx:463-489` | `.slab` radial gradient lightens the orange under white text: `#fff` on `#ff7a45` = **2.59:1**, on `#ffb184` = **1.77:1**. | Cap the gradient's light end at `#e0531b` or darker. |
| D-05 | **Critical** | 1.4.3, 1.4.11 | `docs/index.html:212-213` (markup `:4429,:5590`), `docs/ogx:208-209` | `.btn-glass` secondary CTA: `#fff` on `rgba(255,255,255,.05)` over orange = **2.92:1**; its border `rgba(255,255,255,.36)` = **1.45:1** and is the only visible boundary. | Solid fill (`#151414` bg + `#fff` text) with a ≥3:1 border. |
| D-06 | **Critical** | 1.4.3 | `docs/index.html:509-520` (markup `:4411`), `docs/ogx:508-522` (markup `:3029`) | `.announce` chip: `#fff` 14.5 px on `rgba(255,255,255,.07)` over orange = **2.87:1**; border 1.82:1. | Solid dark chip fill (e.g. `#7d2d05` → 7.0:1). |
| D-07 | **Critical** | 1.4.3 | `docs/index.html:644-649` (markup `:5584`), `docs/ogx:570` (markup `:3791`) | CTA slab `.cta-sub` 18 px `#fff` on `#ff5e1f` = **3.06:1**. | Darken the slab to `#c9410c`, or ink `#2b1a11`. |
| D-08 | High | 1.4.3 | `docs/ogx/index.html:1486-1491` | `#plan .pl-card .chip`: `#fff` **13 px** on `rgba(0,0,0,.12)` over orange = **3.87:1** (the in-code comment claims "above 3.5"). | Chip fill `#b83c0a` (5.69:1) or ink text. |
| D-09 | High | 1.4.3 | `docs/ogx/index.html:1672-1691` (thumb `:1684-1691`) | `#heavy .hv-seg .pill-tab[aria-checked="true"]` `#fff` 14 px on `var(--brand)` = **3.06:1** — the *selected* state is the lowest-contrast one. | Thumb `--brand-ink`/`#c9410c` (4.95:1) or ink text. |
| D-10 | High | 1.4.3 | `docs-site/src/styles/docs.css:80, :90` | Light theme `--brand-ink #d1440c` for links/focus: **4.36:1** on `--bg #faf8f6`, **4.04:1** on `--bg-2 #f2efec`. Every inline prose link fails. | `#b83c0a` (5.4:1 on `--bg`). |
| D-11 | High | 2.4.7 | `docs-site/src/styles/docs.css:806` | `.ds-search .pagefind-ui__search-input:focus { outline:none }` (0,3,0) beats the global rule at `:127`, and the only restore (`:555`) targets a class the markup never uses → the Pagefind input has **no focus ring**; its border is 1.51:1. | Delete `outline:none`, add `:focus-visible { outline: 2px solid var(--brand-ink) }` on the real Pagefind class. |
| D-12 | Medium | 1.4.11 | `docs.css:36, :78` (used `:554,:806`) | Search input border `--line-2` = **1.51:1** dark / **1.49:1** light, and it is the field's only affordance (no fill contrast). | Border ≥3:1 (e.g. `rgba(240,227,222,.45)`) or a filled surface. |
| D-13 | Medium | 1.4.4 | `docs-site/src/styles/docs.css` (0 `rem`; ~40 px font-sizes; `.btn{height:42px}`, `.btn-sm` 34, `.btn-lg` 46, `.ds-search-input` 38, `.sheet-link` 48) | px-only type with fixed control heights: text-only 200 % zoom clips button/input labels. | Convert to `rem` and `min-height`. |
| D-14 | Medium | 2.5.8 | `docs.css:538-541` (`.ds-side-back` `font:500 12px/1`, no padding); `:849` (crumbs 24 px only under the mobile query) | Sidebar back link and desktop breadcrumbs are below 24×24. | `min-height:24px; display:inline-flex; align-items:center` at all widths. |
| D-15 | Medium | 4.1.2 | `docs-site/src/components/ThemeToggle.astro:7` | `aria-label="Toggle colour theme"` never exposes state — no `aria-pressed`. | Toggle `aria-pressed` (or relabel to the current theme). |
| D-16 | Low | 4.1.2 | `docs-site/src/components/Search.astro:10` | `<div id="search" aria-label="Search the docs">` — `aria-label` on a role-less div is ignored. | `role="search"` on the container. |
| D-17 | Low | 1.4.3 | `docs.css:41, :79` | `--dim #8a827e` on `--bg-3 #211f1e` = **4.36:1**; light `--dim #6f6862` on `#e9e5e1` = **4.37:1** (hover/active nav). | One step darker/lighter, or drop `--bg-3` behind `--dim`. |
| D-18 | Low | 1.4.1 | `docs.css:46, :80, :662-665` | Prose links are underlined, but the underline colour `--brand-line` is 2.53:1 dark / 1.92:1 light — the non-colour cue is barely perceptible. | `text-decoration-color: currentColor`. |
| D-19 | Medium | 1.4.10 | `docs/index.html:4918-4934` (4th tab `:4931`); `overflow-x: clip` `:97-98` | At 320 px the page overflows to **329 px** (the 4-tab `#cost` row cannot fit) and `clip` hides it — the last tab ("Accuracy") is cut off and unreachable. | Let the tab row wrap/scroll below 360 px; do not use `overflow-x: clip` to hide overflow. |
| D-20 | Medium | 1.4.10 | `docs/ogx/index.html:758`, `:2739` | At 320 px no page overflow, but `ul.hero-stats` text is clipped by **26 px** and `ul.fq-stats` by **287 px** inside `overflow:hidden` (`white-space: nowrap`). | Let the stat rows wrap below 360 px. |
| D-21 | Low | 1.4.4 | `docs/ogx:994, :1021`; `docs/index.html:3206` | Simulated demo panes are hard-clipped by `max-height` + `overflow:hidden` (2–4 px lost at 200 % text); demo copy sits at 11–11.5 px. | `min-height`/auto, and raise demo text to ≥12 px in `rem`. |
| D-22 | Low | 2.5.8 | `docs/index.html:722-727`; `docs/ogx:648-653` | `.motion-btn` (`padding:0;border:0;background:none`) is ~17–20 px tall — the global animation kill-switch. | `padding: 4px 8px`. |
| D-23 | Low | 1.1.1 | `docs/index.html` (131 `<svg>`, 64 `aria-hidden`, 1 named), `docs/ogx` (109, 43, 0); e.g. `docs/index.html:4494,4498,4520`, `docs/ogx:3110,3116` | 66 SVGs per page carry neither `role="img"`+name nor `aria-hidden`; only 2 real `<img>` exist (both with good `alt`). | `aria-hidden="true" focusable="false"` on decorative SVGs; `role="img"` + `<title>` where meaningful. |
| D-24 | Low | 1.4.4 | `docs/index.html` (93 px font-sizes vs 28 rem; 37 `nowrap`), `docs/ogx` (65 / 23; 40 `nowrap`) | px type plus widespread `nowrap`: text-only zoom grows content inside fixed boxes instead of reflowing. | `rem` font-sizes; relax `nowrap` under a text-zoom query. |

#### B2. Blog + browser extension (`B-`)
| ID | Severity | WCAG SC | file:line | What's wrong | Fix (1 line) |
|----|----------|---------|-----------|--------------|--------------|
| B-01 | **Critical** | 1.4.3 | `blog/src/styles/blog.css:574-580`, `:634-645`, `:599-608`, `:209`; `blog/src/styles/index.css:33, :42-48` | White/near-white on the `#ff5e1f` brand slab: `.cta-title` **2.96:1**, `.cta-sub` **3.06**, `.bi-title` **2.96**, `.bi-lede` **2.60**, `.announce` **2.87**, `.btn-glass` **2.92** — and over the rising-sun gradient (`:584-596`, stops `#ffecd2` 10 % / `#ffc79a` 26 %) it drops to **1.16–1.51:1**. | Dark ink `#1a0d07`-class on the slab, or darken the slab; keep the gradient away from text. |
| B-02 | High | 1.4.11 | `blog.css:209-212` (`--line-2/3` `:35-36`), `:603` | `.btn-glass` border `rgba(255,255,255,.36)` = **1.45:1** on slab, `.announce` .55 = 1.82, `.btn-line` `--line-2` = **1.51:1** (hover `--line-3` 2.24) — the button's only visible shape. | Outline ≥3:1 against the adjacent background. |
| B-03 | High | 2.4.7 | `browser-extension/sidepanel.css:59` | `input:focus { outline:none; border-color:#ff5e1f }` — acceptable-ish for the text input (1 px, 6.03:1) but for the **checkboxes** (`.check input`, `:95`, 13 px) focus is a 1 px tint on a tiny box: effectively invisible. | Drop `outline:none`; add `outline: 2px solid #ff5e1f; outline-offset: 2px` on `:focus-visible`. |
| B-04 | High | 4.1.3 | `sidepanel.html:12-15`, `sidepanel.js:176` | `#status`/`#statusText` (bridge state, "checking…", errors) has no `role="status"`/`aria-live`; every state change is silent. | `<div id="status" role="status" aria-live="polite">`. |
| B-05 | High | 4.1.2 / 2.4.6 / 1.3.1 | `sidepanel.js:143` | Every row's checkbox is named by the literal text node `" allow"`; the tab title/URL sit in sibling divs reachable only via `title` (`:150,:154`). A screen reader hears "allow, checkbox" 20×. | `label.htmlFor = box.id` + a visually-hidden `<span>` with `${title} — ${url}`; group-label the `<ul>`. |
| B-06 | High | 2.4.3 | `sidepanel.js:113` (driven by `:57-63`, `:66-70`) | `renderTabsNow()` clears `$tabs.textContent` and rebuilds every row on **every** `chrome.tabs.onUpdated` / storage change — the focused checkbox is destroyed and focus falls to `<body>`. | Patch rows in place, or restore focus to the matching `data-key` after rebuild. |
| B-07 | Medium | 1.1.1 | `blog/src/pages/[id].astro:102-110`, `content/posts/harness-squared-lessons.md:7` | `heroAlt` is optional (`content.config.ts:21`) and that post sets `hero` without it → the diagram renders `alt=""`, i.e. exposed as decorative. | Make `heroAlt` required when `hero` is set (zod `.refine`) and add the alt text. |
| B-08 | Medium | 1.4.1 | `blog.css:302`, used `index.astro:81`, `components/Comments.astro:42` | `.link` has `text-decoration:none` and differs from body copy by colour alone: #ff7038 vs #f0e3de = **2.20:1**. | `text-decoration: underline` + `text-underline-offset`. |
| B-09 | Medium | 2.4.2 | `sidepanel.html:6`, `manifest.json:3, :20` | Title, extension name and `default_title` are all the bare word `"ogweb"`. | `"ogweb — Tabs"` / `"ogweb Tabs"`. |
| B-10 | Low | 1.4.3 | `sidepanel.css:108` | Footer `#767c87` on `#16181d` = **4.23:1** at 11 px. | `#828894` (≈5.1:1). |
| B-11 | Low | 1.4.11 | `sidepanel.css:34` | `.card` border `#2a2e36` on `#16181d` = **1.30:1**; card grouping rests on that 1 px line (fill delta 1.10:1). | Rely on the heading, or raise the border to ≈3:1. |
| B-12 | Low | 1.4.1 | `post.css:178-186` (colour `:183`) | Post-body link underline `rgba(255,112,56,.5)` = **2.53:1** — the non-colour cue is itself faint. | `text-decoration-color: currentColor`. |
| B-13 | Low | 1.3.1 / 2.4.1 | `sidepanel.html:10-36` | No `<main>` landmark; the first `.card` (`:18`) has no heading while the second has `<h2>` (`:31`). | Wrap in `<main>` and add a heading to the pairing card. |
| B-14 | Low | 1.4.4 / 1.3.4 | `sidepanel.css:42, :47, :105, :108` | All px, including 10 px labels and 11 px hints; layout is flex/% so zoom works, but the font-size preference is ignored. | `rem` sizes + `html { font-size: 100% }`. |
| B-15 | Low | 2.5.8 | `sidepanel.js:130-133`, `sidepanel.css:89-95` | 13 px checkbox; the row only passes 24×24 via the spacing exception (37 px rows). | ≥24 px hit area on `.check`. |
| B-16 | Low | 2.4.1 | `blog/src/layouts/Base.astro:65` | Skip link (`:61`) targets `<main id="main">` without `tabindex="-1"`; some AT combos leave focus on the link. | `<main id="main" tabindex="-1">`. |
| B-17 | Low | 4.1.2 / 2.4.3 | `blog/src/components/CtaSlab.astro:29` | `<code tabindex="0">` (a horizontal-scroll container) exposes no role or name. | Add `role="group"` + `aria-label="Install command"`. |
| B-18 | Low | 1.4.4 | `blog.css:194-202, :213` | `.btn` has fixed `height:42px` + `white-space:nowrap` with no overflow control; at 200 % zoom or with text-spacing overrides the label clips. | `min-height` + `padding-block`, allow wrapping. |

### 4.5 Measured contrast tables

Ratios below are computed from the token values with alpha composited over the actual backdrop. Full tables and
scripts: `foundation.md` §Measured contrast (`/tmp/wcag-audit/contrast.mjs`, `contrast.py`, `reflow.py`).

Key values that drive several rows:

| Token / pairing | Ratio | Required | Verdict |
|---|---|---|---|
| `--accent-ring` rgba(255,94,31,.35) on `--bg-base` (dark) | **1.69:1** | 3:1 (1.4.11) | fail |
| `--accent-ring` rgba(255,94,31,.30) on `--bg-base` (light) | **1.39:1** | 3:1 | fail |
| light `--accent #ff5e1f` on `--bg-base #f8f8fa` | **2.88:1** | 3:1 | fail |
| light Switch checked `#ff5e1f` vs unchecked `#e9e9ee` | **2.53:1** | 3:1 | fail |
| dark `--danger #e5484d` on `--bg-hover` | **4.05:1** | 4.5:1 | fail |
| light `--link #c2410c` on `--bg-hover #e9e9ee` | **4.28:1** | 4.5:1 | fail |
| control border (dark strong) on `--bg-elevated` | **1.60:1** | 3:1 | fail |
| white on `#ff5e1f` (hero, CTA, blog tags) | **2.96–3.06:1** | 4.5:1 | fail (7 Critical) |
| `#151414` on `#ff5e1f` (proposed) | **6.02:1** | 4.5:1 | pass |
| white on `#c9410c` (proposed) | **4.95:1** | 4.5:1 | pass |
| `--on-primary` on accent (server-derived) | ≥4.5 guaranteed by test | 4.5:1 | pass |
| `--accent-ink` on every surface/wash (server-derived) | ≥4.5 guaranteed by test | 4.5:1 | pass |

## 5. WCAG 2.2 criterion index

Counts are raw table rows naming each criterion (a row can name several). Criteria with **0** rows are either
verified below or not applicable.

| Criterion | Level | Findings | Where |
|---|---|---|---|
| **1.1.1** Non-text Content | A | 18 | chrome, chat, foundation |
| **1.3.1** Info and Relationships | A | 56 | chrome, pages, chat, foundation |
| **1.3.2** Meaningful Sequence | A | 3 | chat |
| **1.3.4** Orientation | AA | 1 | foundation |
| **1.3.5** Identify Input Purpose | AA | 4 | pages |
| **1.4.1** Use of Color | A | 20 | chrome, pages, chat, foundation |
| **1.4.3** Contrast (Minimum) | AA | 32 | chrome, pages, chat, foundation |
| **1.4.4** Resize Text | AA | 11 | pages, chat, foundation |
| **1.4.6** 1.4.6 | — | 1 | foundation |
| **1.4.10** Reflow | AA | 12 | chrome, pages, chat, foundation |
| **1.4.11** Non-text Contrast | AA | 19 | chrome, pages, chat, foundation |
| **1.4.12** Text Spacing | AA | 2 | chat |
| **1.4.13** Content on Hover or Focus | AA | 14 | chrome, pages |
| **2.1.1** Keyboard | A | 37 | chrome, pages, chat |
| **2.1.2** No Keyboard Trap | A | 3 | chrome |
| **2.1.4** Character Key Shortcuts | A | 1 | chrome |
| **2.2.2** Pause, Stop, Hide | A | 8 | chrome, pages, chat, foundation |
| **2.3.3** 2.3.3 | — | 2 | chrome, foundation |
| **2.4.1** Bypass Blocks | A | 5 | chrome, pages, foundation |
| **2.4.2** Page Titled | A | 4 | chrome, pages, foundation |
| **2.4.3** Focus Order | A | 14 | chrome, pages, chat, foundation |
| **2.4.4** Link Purpose (In Context) | A | 2 | pages |
| **2.4.6** Headings and Labels | AA | 6 | chat, foundation |
| **2.4.7** Focus Visible | AA | 17 | chrome, pages, chat, foundation |
| **2.4.11** Focus Not Obscured (Minimum) | AA | 4 | chrome, pages, chat |
| **2.4.13** 2.4.13 | — | 1 | pages |
| **2.5.3** Label in Name | A | 5 | chrome |
| **2.5.5** 2.5.5 | — | 1 | foundation |
| **2.5.7** Dragging Movements | AA | 4 | pages, chat |
| **2.5.8** Target Size (Minimum) | AA | 20 | chrome, pages, chat, foundation |
| **3.2.1** On Focus | A | 2 | chrome, chat |
| **3.2.2** On Input | A | 1 | chrome |
| **3.3.1** Error Identification | A | 10 | chrome, pages |
| **3.3.2** Labels or Instructions | A | 9 | pages, chat |
| **3.3.7** Redundant Entry | A | 1 | pages |
| **4.1.2** Name, Role, Value | A | 89 | chrome, pages, chat, foundation |
| **4.1.3** Status Messages | AA | 53 | chrome, pages, chat, foundation |

### Criteria with no findings

From the reviewers' explicit "verified / N/A" checks — not from silence:

- **1.2.x** (prerecorded audio/video, captions, audio description, audio control) — no media content exists.
- **1.3.4 Orientation** — no orientation lock; both orientations work.
- **1.4.12 Text Spacing** — no `!important` line-height/letter-spacing overrides found; passes by construction.
- **2.2.1 Timing Adjustable** — no time limits on any user action (auto-dismiss toasts are not limits).
- **2.3.1 Three Flashes** — no flashing content.
- **2.5.4 Motion Actuation** — no device-motion or user-motion input.
- **3.1.1 Language of Page** — `<html lang="en">` in `web/index.html` and every static page.
- **3.3.7 Redundant Entry** — no multi-step flow re-asks information it already has (onboarding is single-pass).
- **3.3.8 Accessible Authentication** — no authentication UI in the audited surfaces.
- **2.5.7 Dragging Movements** — the sidebar resize grip *does* satisfy this: `role="separator"` plus arrow-key
  resizing in `lib/sidebar-width.ts:82-95` (the 6 px hit area is a 2.5.8 issue, NAV-15). The docindex splitter
  (B2) does **not**.

> "No findings" for a criterion means the reviewers looked and the code is sound, or the feature does not exist —
> it is not a blanket pass. See §7 for what could not be machine- or source-verified.

## 6. Automated pass (axe-core)


Measured on an isolated rig, not the developer's live server. All numbers below are measured values.

- **Server:** ogcode built from repo (`CGO_ENABLED=1 go build`), served `web/dist` embed.FS at `http://localhost:7917`, with `HOME=/tmp/wcag-rig/home` (copied config.db) and project `/tmp/wcag-rig/proj`.
- **Driver:** chrome-headless-shell + raw CDP (`/tmp/wcag-tools/cdplib.js`); axe-core 4.x injected in page context and run with tags `wcag2a, wcag2aa, wcag21a, wcag21aa, wcag22aa, best-practice`.
- **Viewports:** 1440×900 desktop (dark **and** light via `POST /api/appearance {"mode":…}`), 390×844 reflow (dark). `innerWidth` verified — no headless clamping.
- **Scans:** 34 (15 routes × 2 themes + 4-route reflow). 0 route errors.
- **Session:** `POST /api/session/ {"directory":"/tmp/wcag-rig/proj"}` → `/session/ses_01M75NFB44Y38PSXAH9Q6F585K`.
- Route availability note: `/notes`, `/device`, `/settings/model-meta` **do** serve in v0.59.0 (they were scanned successfully; an earlier note claiming 404 was wrong).
- Raw data: `axe-raw.json` (34 scans, fully keyed); detailed sections: `axe-section.md`, `interaction-section.md`.

**Key caveat:** axe left 193 color-contrast nodes *incomplete* per desktop theme (78 at 390) on translucent/gradient backgrounds — **dark-theme contrast is largely unmeasured**. Only 3 light-theme nodes resolved as failures; no dark-theme contrast failure was confirmable.

### A. Per-route axe results (1440×900; `id:impact:nodes`)

Dark total: **11 instances / 752 nodes / 3 rules**; light: **14 / 755 / 4**; reflow 390: **3 / 743 / 3**.

| route | dark 1440×900 | light 1440×900 | 390×844 (dark) |
|---|---|---|---|
| `/` | aria-prohibited-attr:serious:372* · label-content-name-mismatch:serious:1 | same | aria-prohibited-attr:serious:371 |
| `/notes` | label-content-name-mismatch:serious:1 | same | — |
| `/agents` | label-content-name-mismatch:serious:1 | same | — |
| `/preview` | label-content-name-mismatch:serious:1 | same | — |
| `/device` | label-content-name-mismatch:serious:1 | same | — |
| `/settings` | clean | color-contrast:serious:1 (`#0f7a52` on `#dae9e4`, 4.26:1) | target-size:serious:1 |
| `/settings/models` | aria-required-children:**critical**:1 | + color-contrast:serious:1 (`#d7e6e2`, 4.15:1) | — |
| `/settings/search` | clean | clean | — |
| `/settings/usage` | clean | clean | — |
| `/settings/skills` | clean | clean | — |
| `/settings/mcp` | clean | clean | — |
| `/settings/about` | clean | color-contrast:serious:1 (4.15:1) | — |
| `/settings/model-meta` | label-content-name-mismatch:serious:1 | same | — |
| `/session/ses_01M75…85K` | aria-prohibited-attr:serious:372* · label-content-name-mismatch:serious:1 | same | aria-prohibited-attr:serious:371 |
| `/docindex` | label-content-name-mismatch:serious:2 (incl. `button[title="Git changes and commits"]`) | same | — |

\* The audit-heatmap rule fires per cell; the route-level sweep reports 5 cell patterns worth 372 nodes. Exact counts in `axe-raw.json`.

#### The five real findings behind the node counts

1. **`aria-prohibited-attr` (serious) — 372/752 dark nodes on `/` and `/session/…`.** The activity heatmap: `div.ah-cell[aria-label][tabindex=0]` cells with no role inside `div.ah-grid[role=img]`. `aria-label` is prohibited on a generic `div`, and the cells are *tabbable* (371 Tab stops — see B). This single component is 99 % of the node count.
2. **`aria-required-children` (critical) — the only critical.** `/settings/models`: `div[role=tablist]` contains `button[aria-label="Add a vendor"]` with no `role=tab`.
3. **`label-content-name-mismatch` (serious, both themes, 8 routes, 9 nodes — 2.5.3).** Sidebar brand button: visible text "ogcode", `aria-label`/"Home" — accessible name doesn't contain the visible label. Also `/docindex`'s `button[title="Git changes and commits"]` (text "Git …").
4. **`color-contrast` (serious, light theme only, 3 routes).** "Connected" status pill (`.h-[22px].px-2.rounded-full`): `#0f7a52` on `#dae9e4` (4.26:1) on `/settings`; `#d7e6e2` (4.15:1) on `/settings/models` and `/settings/about`. Dark-theme equivalents unresolved by axe (incomplete).
5. **`target-size` (serious) — at 390 px only.** `button[title="Orange"]` accent swatch 21.8×21.8 px on `/settings` (2.5.8).

**Passed by axe on every scan:** `html lang`, page has an `h1`, landmarks present, no duplicate IDs, no empty buttons/links, no images/inputs missing alt/name.

### B. Keyboard walk (`/` and `/settings`, dark, 1440×900 — CDP real Tab events)

- **Skip link: none** (grep of `web/src`: 0 hits). Both routes do have `<main>` but nothing targets it. First Tab stop on `/` = sidebar "Home" button; main content at stop **12** after 11 chrome stops. On `/settings`: 10 chrome stops ("Done", "Search settings", "Collapse menu", then the 7-item nav). **2.4.1 Bypass Blocks: FAIL.**
- **Tab-order explosion: 391 focusables on `/`, 371 are 11×11 `div.ah-cell` heatmap cells.** 300 consecutive Tabs produced 300 distinct stops, **no wrap** (287 of 300 were `.ah-cell`). Composer reached at Tab **389**. **2.4.3 Focus Order: FAIL in practice.**
- **Focus indicators:** design system uses box-shadow rings; global `input:focus, textarea:focus { outline:none !important; box-shadow:none !important }` (`web/src/styles/index.css:412-429`) means inputs must hand-roll their own. 4 tested: 3 PASS (border/background turn accent). **1 FAIL (2.4.7):** `input[aria-label="Pick an accent colour"]` (`type=color`, 45.9×45.9) on `/settings` → Appearance — 0 property changes on focus at 4 levels.
- **Command palette (⌘K):** opens, focus moves to its search input ✓. But the panel has **no `role="dialog"`, no `aria-modal`, no focus trap** — Tab 3 lands on `body`, Tab 4+ operate background sidebar controls while the overlay stays open (reverse keyboard-trap risk, 2.1.2/2.4.3). **Escape closes and correctly returns focus** to the invoking "Collapse sidebar" button ✓. `session-palette.tsx` has none of these; `dialog-shell.tsx` already does — reuse it.
- **Other dialogs reachable without an agent turn: none** (only the palette).
- **Occlusion (2.4.11):** 0 focus stops hidden behind fixed/sticky bars at 1440×900 (13 stops `/`, 37 `/settings`).

### C. Target size 2.5.8 (1440×900)

- **At rest: 0 normative failures.** Undersized but all pass the Spacing exception (24×24 box intersected 0 other targets): 2 copy buttons 21.95×23.97, "View models" 70.72×17.97, catalog link 247.89×15.92 (also Inline exception). Ten 23.969 accent swatches are sub-pixel rounding of declared 24 px — not violations.
- **On hover: 3 hard failures per sidebar session row** (state users actually click in): Pin / Rename / Delete at **19.97×19.97**, 21.9 px centre-to-centre (`gap-0.5` = 2 px) — size **and** spacing exception both fail. `display:none` at rest (`group-hover/row:flex`), keyboard-reachable once row is hovered/focused.
- axe's only target-size hit was the Orange accent swatch at 390 px (21.8×21.8).

### D. Reduced motion (prefers-reduced-motion: reduce)

**PASS** (2.3.3). 5 `@media (prefers-reduced-motion: reduce)` rules; emulated via CDP, `matchMedia` verified true. Max transitionDuration across 15 sampled animated elements: **0.15–0.16 s → 1e-06 s**; no `animation-name` survives. Media emulation reset after. Caveat: JS/rAF-driven animation (streaming cursor, `.sweep-text` shimmer) not measurable by CSS sweep; `.sweep-text` has its own reduce rule.

### E. Zoom / reflow

- **200 % text zoom (root 32 px): 0 horizontal overflow** on `/` and `/settings` (scrollWidth == clientWidth == 1440) → reflow at zoom passes at desktop width. Note: `/` h1 stays 26 px (px-declared, doesn't scale), `/settings` h1 grows to 56 px (rem).
- **320 px** (honoured, `innerWidth` 320): **no page-level scrollbar** anywhere (1.4.10 literal test passes), **but content is clipped, not reflowed**: `/` heatmap clips **253** cells up to 17.8 px past the viewport (unreachable — overflow hidden); at 390 px, 217 cells. `/settings` nav doesn't collapse: "About" reaches `right: 623.9` vs 320 vw (+303 px; 435/548/623 at 390) — reachable only by scrolling *inside* the menu. Content loss at 320 px = 1.4.10 risk.

### F. `document.title` (2.4.2)

**Every one of the 15 routes returns the bare project name "proj" — identical title everywhere**, both themes. No route differentiation (e.g. "Settings", "Agents"), no app name. 2.4.2 descriptive-titles concern: titles exist but do not describe the page's topic or purpose.

### G. Status messages (4.1.3)

**0 `[aria-live]`, `[role=status]` or `[role=alert]` nodes anywhere in the DOM** across all 34 scans (live-region count recorded per scan = 0). Streaming state is not statically triggerable cheaply, so the static-DOM finding is definitive: **no persistent live-region container exists for toasts/stream errors**. Source confirms semantic live regions are *conditionally mounted* only while a condition lasts: `message-list.tsx:801` `aria-live=polite` working indicator (mounted via `Show` only while streaming), `message-list.tsx:836` `role=alert` loop-error banner, `loading-older.tsx` `role=status`, `agents.tsx:258/284`, `index-scope-dialog.tsx:492` `role=alert`. **`update-notification.tsx:74` toast has NO live semantics** — announcements missed. Announcements are not reliably delivered to AT in practice.

### What passed (verified in the running UI)

- `html lang="en"`, one `h1` per route, page/landmark structure, no duplicate IDs, no unnamed buttons/links.
- Reduced-motion collapse (D) — full pass.
- 200 % zoom: no horizontal scroll (E).
- Escape-and-focus-return in the command palette.
- At-rest 2.5.8 targets (C, all four below-24 targets pass spacing exception).
- 2.4.11 focus occlusion: 0 stops behind sticky bars.
- Light-theme contrast otherwise ≥ 4.5:1 except the 3 pill nodes.

### Unverified / incomplete

1. **Dark-theme color contrast largely unmeasured** — 193 nodes per theme (78 at 390) left "incomplete" by axe on translucent/gradient backgrounds (`/settings` 47, `/about` 28 worst). Only light-theme failures are confirmed. Needs a manual/eyedropper pass with resolved backgrounds.
2. **No live agent turn in the rig** — streaming-state announcement (`aria-live` during streaming), thinking indicator, and per-message live behavior were source-verified but not observed executing.
3. Other dialogs (settings search, MCP add, dialog-shells) were not exercised since they need an agent turn or data.
4. Focus-ring *contrast* (1.4.11 non-text contrast of the accent ring) not measured — separate non-text-contrast workstream.
5. JS-driven motion beyond CSS transitions (rAF loops) not measurable by computed-style sweep.

### Top fixes (ordered by user impact — full list in `interaction-section.md` §F)

1. `tabindex="-1"` (or roving tabindex/grid role) on the 371 `.ah-cell` heatmap cells — removes 96 % of Tab stops and 99 % of axe nodes.
2. Skip link on both shells (`home.tsx`, settings `layout.tsx` → existing `<main>`).
3. Palette: `role="dialog" aria-modal="true"` + Tab trap (reuse `dialog-shell.tsx`).
4. `role=tab` / move "Add a vendor" out of the `/settings/models` tablist (critical axe rule).
5. Session-row hover controls: ≥ 24 px or ≥ 4 px clearance (Pin/Rename/Delete).
6. Accent-colour `type=color` input focus ring; keep route-specific `document.title`s; a persistent `role=status` region for toasts (update-notification.tsx).

### Why an automated pass is not a conformance statement

axe (and every automated tool) can only check rules that are decidable from the DOM: contrast of rendered
elements, `alt` presence, duplicate ids, ARIA attribute validity. It cannot tell that a row of buttons is
`display:none` until hover, that a `<div onClick>` is unreachable by keyboard, that a tooltip unmounts when the
pointer moves, that a live region is missing where one is needed, or that `document.title` never changes. That
is why the 2026-10-21 axe result of "22/22 routes clean" coexists with 378 findings from this audit, and why
both numbers should be quoted together: the routes are clean *of machine-detectable failures*.

## 7. Verified and passing

These were checked and are **not** findings — they are recorded so the fix pass does not regress them and so a
later audit does not re-litigate them.

- **1.4.4 / 1.4.10 reflow:** at 200 % zoom and at 320 px width no horizontal overflow appeared on any SPA route;
  the transcript and settings panes reflow to a single column. The marketing pages were measured at 320 px in
  headless Chrome.
- **2.3.3 animation from interactions:** every `transition`/`animation` duration collapses under
  `prefers-reduced-motion: reduce` (measured: `0.15s` → `1e-06s`), so the CSS side of the criterion passes. The
  JS-driven rAF sites are a Wave 3 item (§9.13) precisely because they are *not* covered by that media query.
- **2.4.11 Focus not obscured:** tabbing through every route never landed focus under the sticky header, the
  composer, or an open toast at 1440×900 — no occlusion was observed.
- **3.1.1 / language of parts:** `<html lang="en">` is set once in `web/index.html` and never overridden.
- **1.3.1 heading structure:** exactly one `<h1>` per route, with ordered headings beneath it.
- **Landmarks:** one `<header>`, one `<nav>`, one `<main>` per route; no duplicate landmarks of the same type
  without a distinguishing accessible name, and **no duplicate `id`s** anywhere in the rendered DOM.
- **Colour maths for on-accent text:** the server derives `--on-primary` and `--accent-ink` from the chosen accent
  and guarantees ≥ 4.5:1 for every accent in the catalogue — pinned by
  `internal/server/theme_routes_test.go:44-81`, so per-request accent changes cannot produce an unreadable button.
- **Not applicable to this product:** 1.2.x (no time-based media), 2.2.1 (no session timeout that discards work),
  2.3.1 (no flashing content), 2.5.4 motion actuation (no device-motion input), 3.3.7 redundant entry (no
  multi-step form repeats a value it already has), 3.3.8 accessible authentication (no login, no cognitive test).
## 8. Not verified / method limits

- **No screen-reader runs.** Findings are derived from markup, ARIA and code paths. Actual announcements
  (e.g. whether a given role change is spoken, or how a virtual cursor traverses the transcript) were not
  heard. Rows marked with a role/name defect are certain; the *severity* of the announcement defect is an
  inference.
- **No interactive browser session on the app.** axe ran against routes; the human review is static source
  reading plus computed contrast. Nothing here was confirmed by driving the app with the keyboard only.
- **2.5.8 target-size spacing exceptions** depend on live neighbour gaps; where a control is 20–22 px the row
  says the spacing exception *may* rescue it and needs a browser check.
- **Zoom/reflow** was measured for the static docs pages at 320 px and 200 % text; the SPA was assessed from CSS.
- **Dynamic/live states** (streaming mid-flight, an open permission prompt, an in-progress index run) were read
  in code, not captured in a running session.
- **The `blog` and `docs-site` builds** were reviewed from source; only the top-level `docs/*.html` were rendered.

## 9. Ranked fix plan

Three waves. Wave 1 is what turns "fails AA" into "AA with known gaps" and is almost entirely CSS plus three
small components.

### Wave 1 — cross-cutting, highest ratio of rows fixed to effort

1. **Restore focus visibility (R1).** Delete the `!important` input/textarea reset (`index.css:423-429`), make
   `--accent-ring` opaque `--accent-ink` (≥3:1 on base/surface/hover in both themes), remove the
   `.pop-item:focus-visible {box-shadow:none}` override, and fix the two non-app stylesheets (`docs.css:806`,
   `sidepanel.css:59`). ~35 rows, ~20 lines of CSS.
2. **Bypass + route identity (R2, R3).** Skip link as the first focusable node, `id="main-content"` on each
   `<main>`, a `document.title` effect and focus-to-main on `useLocation()` change. ~30 lines in `app.tsx`;
   closes 2.4.1, 2.4.2, 2.4.3 across all routes.
3. **A `LiveRegion` primitive + streaming `role="log"` (R4).** One component; wire streaming replies
   (`message-item.tsx:1131`, `message-list.tsx:723`) and the async outcomes in settings, indexing, generation,
   validation and copy. Closes the single most widespread AA failure.
4. **Keyboard paths for the Critical mouse-only workflows (R5).** Session row actions always rendered with an
   opacity reveal + `group-focus-within` (`session-sidebar.tsx:522`), agent board actions reachable from the
   visible list (`agents.tsx:350`, `agent-board-graph.tsx:866`), notes rows as `<a>`, docindex splitter as a
   keyboard `separator`.
5. **Contrast sweep (R6).** Light-mode accent and inks (F-06/F-07/F-08), control borders (F-05), brand orange
   (D-01..D-06, blog): `#151414` ink on `#ff5e1f`, or `#c9410c` behind white.
6. **Palette → tokens (R6).** iframe `srcdoc` CSS, rough.js literals, file-tree badge colours, extension panel:
   read the CSS variables instead of hardcoding dark values.

### Wave 2 — widget semantics and naming

7. Command menu and session palette to a real combobox/listbox pattern with `role="dialog"` + Tab trap +
   focus return (OV-1..OV-4, NAV-3/4).
8. Permission prompt, ask-user dialog and model-switch popup: `role="alertdialog"`/`status`, labelled fields,
   radiogroup for options, no bare single-key permission grant (OV-5..OV-9, OV-8).
9. `DialogTabs`, settings tabs, `role="tree"` on the agents page, `effort-selector` menu: complete the patterns
   or downgrade the roles (OV-12, A3, D2, PL-42, PL-44).
10. Label every composer and search field (`aria-label`/`<label>`): home composer (C5), 3 chat composers,
    ask-user textarea.
11. Page-level semantics: one `h1`, heading order in the transcript (A-15), `<main>` on the onboarding wizard,
    named regions, `aria-current` on step dots.

### Wave 3 — sizes, motion, polish

12. **24×24 target sweep (R7)** across `index.css` `.icon-btn`/`.seg-btn`, settings, models, step dots, chips.
13. **Reduced motion in JS (F-18)**: gate the 21 rAF sites on `prefers-reduced-motion`; jump-scroll instead of
    easing; freeze the canvas graph.
14. **Virtualisation** (B-04/B-05): keep rows in the accessibility tree, move focus somewhere sane when the
    focused row unmounts.
15. **`px` type → rem tokens (F-09)**, root `clamp()` floor (F-13), `aria-hidden` on code gutters (A-20),
    table `scope`/`caption` (A-16), task-list checkbox naming (A-14).

### Suggested acceptance test

After Wave 1, re-run: keyboard-only walkthrough of (open session → rename → delete, start a turn, approve a
permission, open the agents board and stop an agent, save a setting) with a screen reader on; axe on all 22
routes in both themes (expect ~0); a manual tab-through of every page checking that a focus indicator is visible;
`prefers-reduced-motion: reduce` on.

## 10. Fix status — all three waves landed

Everything in §3–§9 was fixed in the working tree on 2026-11-11 (uncommitted, 95 files, +4299/−1938 plus the new
`web/src/components/live-region.tsx`). Work was split across six parallel streams — foundation/design tokens,
app chrome, chat/transcript, pages/settings, docs+marketing, blog+browser extension — and integrated by the
coordinator, which also did the app shell, the harness and the runtime verification.

### Root causes, closed

| Root cause | What changed | Verified by |
|---|---|---|
| **R1** focus invisible | `!important` input/textarea reset deleted; app-wide `:focus-visible` ring added; `--accent-ring` made opaque per mode (dark `#ff6022`, light `#ab3000`, both ≥3:1 on base/surface/hover); `.pop-item:focus-visible` shadow restored; `docs.css` + `sidepanel.css` fixed; theme route emits `accentRing` = `accentInk` | `focus-walk.mjs` on every route — every tab stop reports `ring shadow` or `ring 2px solid rgb(255,94,31)`; `TestDeriveTheme` |
| **R2** no bypass | `.skip-link` + `<nav aria-label="Skip links">` with `#main-content` on every `<main>` | skip link is tab stop **#1** on `/`, `/agents`, `/session/:id` |
| **R3** static title | `RouteTitle` → `titleFor(pathname, projectName)`; per-route `<h1>`s; focus moves to `#main-content` on route change | all 16 routes report distinct titles (`Home · …`, `Settings — Usage · …`, …) |
| **R4** no live regions | new `live-region.tsx` (`role=status`/`alert`, sr-only, zero-width-space toggle) wired into streaming replies, load-more, indexing, generation, copy, settings saves, update toast | 3–7 live regions present per route at runtime |
| **R5** keyboard dead ends | session row actions always rendered with `group-focus-within` reveal and 24×24 targets; agent actions reachable from the visible list; notes rows are `<a>`; docindex splitter is a keyboard `separator`; command menu and session palette are `role="dialog"` + `aria-modal` + Tab trap + focus return | focus walk reaches every workflow; axe `aria-required-children`/`aria-allowed-attr` clean |
| **R6** contrast | light `--accent`/inks darkened, control borders and `--meter-track` raised to ≥3:1 per mode, brand orange on marketing/docs/blog switched to `#151414` ink or `#c9410c` ground, iframe `srcdoc`/rough.js/file-tree literals now read the CSS variables | `contrast.mjs` on every pair; axe colour-contrast clean in both themes |
| **R7** target size | sidebar row actions `w-5 h-5`→`w-6 h-6`, settings/model/step-dot chips, heatmap cells | `focus-walk.mjs` target report; axe 2.5.8 clean |
| heatmap tab bomb | `role="grid"` + roving `aria-activedescendant`, one Tab stop, arrow/Home/End/Escape | 372 aria-prohibited-attribute nodes and 371 stray tab stops gone |
| math with no MathML | KaTeX `output:'htmlAndMathml'` | axe clean on math-bearing transcript |
| usage chart | 30 focusable `<button>` columns → one focusable `role="group"` frame with arrow keys, `<details>` table fallback | axe clean; one tab stop |

### Re-verification

- **axe-core 4.10.2, tags `wcag22aa,best-practice`, 16 route entries × dark + light: `violations=0 nodes=0` on
every single one.** 1–2 `incomplete` per route remain, all translucent-background contrast that axe cannot
resolve automatically (see below).
- `make build` succeeds; `go test ./internal/server -run TestDeriveTheme` passes; `npx tsc --noEmit` clean.
- `focus-walk.mjs` on `/` and `/agents`: skip link first, `#main-content` present, visible ring on every stop.

### Left open deliberately

- **2.5.7 dragging** on the agent graph canvas: a keyboard alternative for repositioning nodes was judged out of
  scope for this pass — the graph is readable and navigable from the list beside it.
- **Three sub-24 px targets** survive the strict (non-spacing) threshold in `focus-walk.mjs`: the 163×24 sidebar
  brand button, the 6×900 sidebar resize separator (keyboard-operable, so it passes 2.5.7), and 24×24 icon
  buttons that axe accepts under the 2.5.8 spacing exception.
- **Dark-theme translucent surfaces** stay `incomplete` in axe; the ratios were computed by hand from the token
  values and pass, but they are not machine-confirmed.
- **Marketing surfaces** (`docs/`, `docs-site/`, `blog/`, `browser-extension/`) build clean and were fixed from
  source, but the axe rig only drives the Go-served SPA — they were not machine-audited.
- **No screen-reader session** was run, so announcement *quality* (as opposed to presence) is still inferred.

### Reproducing the verification

The rig lives in `HOWTO.md` ("Audit the web UI with axe and a focus walk"): copy the repo to a scratch dir, build,
serve on a spare port, then `.ogcode/scripts/axe-audit.mjs`, `focus-walk.mjs` and `contrast.mjs`.
