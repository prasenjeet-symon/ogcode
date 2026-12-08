# Plan: CTA coordinate index — stable identity → live coordinates (phase 1 built)

> **DISCARDED 2026-12-02 — DO NOT BUILD.** CTA work collapsed to one live-tab tool,
> `cta_enumerate`; the engine, fixture runtime, `cta_query`/`cta_fixture` and source→coordinate
> prediction this plan describes were deleted (see `MEMORY.md`). Kept as history only.

Status: PHASE 1 BUILT 2026-11-28 (superseded) — engine + Flutter-first fixture runtime behind one seam; harness/corpus (§7–§8) still gates ship/no-ship.
Owner: build agent + developer
Scope: `browser-extension/background.js`, `browser-extension/PROTOCOL.md`, `browser-extension/pipeline.test.js`, `browser-extension/native_pair.test.js`, `internal/tool/browser.go`, `internal/cta/` (new: seam, engine, web/flutter/macos resolvers, fixturegen), `internal/tool/cta.go` (`cta_query`, `cta_fixture`), `internal/server/cta.go` (wiring), `internal/agent/fixture_session.go` (LLM session)
Date: 2026-11-28

## 1. Objective

For any given app screen (web first, then Flutter / Android / iOS), map out **all
CTAs** — every **clickable** (button, link, role=button/tab/checkbox/radio,
`[onclick]`, `[tabindex]`, contenteditable host) and every **typeable**
(input, textarea, select-via-click, `[contenteditable]`) — and answer an agent
intent ("click Sign in", "fill email") with **coordinates it can act on
immediately**, without a slow/inaccurate PNG→LLM coordinate guess per turn.

Success = the agent asks for a CTA by intent and gets back an **actionable,
revalidated target** in milliseconds, not a stale pixel pair.

## 2. Core decision (locks the season — change only by amending this doc)

**Do NOT index source → coordinates. Index stable identity → live coordinates.**

- Source (HTML, Flutter widgets, Compose/XML, SwiftUI) gives **identity**:
  what the CTA is (role, label, resource-id, semantics key).
- Only the **live runtime tree** gives **coordinates**:
  `getBoundingClientRect()` on web, `boundsInScreen` / AX frame on mobile —
  because the box shifts with CSS/JS layout, viewport size, scroll offset,
  overlays/cookie banners, devicePixelRatio, font loading, orientation.
- A cached `(x, y)` without a fresh resolver is a **stale guess**. Every index
  hit must revalidate through the live resolver + hit-test before acting.
  **Never blind-replay stored coordinates.**

Why: a static parse of source without rendering cannot survive layout
(CSS/JS/viewport/scroll/overlay/density all move the box). The experiment in
§8 exists to measure exactly how badly it fails, so nobody relitigates this.

## 3. Terms (use these words all season)

- **CTA**: one clickable or typeable component on a screen.
- **Identity**: the stable handle for a CTA — web: CSS selector chain
  (` >> ` shadow-piercing) + role + aria-label/text/href/value/placeholder;
  Android: resource-id + text + content-desc + AX node path;
  iOS: accessibilityIdentifier + label; Flutter: semantics label / key.
- **Live resolver**: the per-platform call that turns identity into a fresh
  rect at query time (web: snapshot + aim eval; mobile: UIAutomator / XCUITest /
  semantics-tree dump + rect).
- **Coordinate systems** (never mix without labelling):
  CSS px (layout) vs device px (CSS px × DPR) vs screenshot px
  (delivered JPEG dims after the ≤1024 long-edge q0.8 re-encode).
  The web screenshot op always delivers JPEG ≤1024 px long edge
  (`background.js:1399-1411`, `PROTOCOL.md` screenshot row); rects must state
  which space they are in.

## 4. Current pipeline (grounded 2026-11-28 — the floor we build on)

- `browser_snapshot` → compact numbered view (`internal/tool/browser.go:206-238`,
  render `240-299`). Refs belong to that snapshot and go stale on navigation.
- `browser_click` by ref-or-selector (`browser.go:355-388`),
  `browser_type` by ref (`browser.go:390-422`).
- Extension enumerates `a[href],button,input,select,textarea,[onclick],
  [tabindex]:not(-1),[aria-labelledby],role=button|link|tab|checkbox|radio,
  contenteditable` (`background.js:908-1053` `snapshotExpression`), drops
  zero-area / `display:none` / `visibility:hidden`, caps 300 elements /
  ~120 chars text / ~50 KB JSON, pierces open shadow roots to depth 6 with
  ` >> ` chains, keeps ORIGINAL DOM-order refs under query/limit filtering.
- One aim eval per click/type (`aimExpression`, `background.js:1064-1104`):
  resolve (shadow-aware) → drift-gate ref tag/text → scrollIntoView →
  clamp into element box then viewport → `elementFromPoint` hit-test.
  `aimPoint` (`1277-1299`) throws on drift ("snapshot stale — run snapshot
  again"), offscreen, unmatched selector, or occlusion
  ("click point blocked by overlay: <tag> <text>") — no mouse event on block.
- `click`/`type` return post-op read-back (`PROTOCOL.md` ops table):
  click → `x,y,url,title,changed`; type → `typed,submit,cleared,value`.
- Screenshots are for **seeing, not aiming** (JPEG q0.8, long edge ≤1024).
- Harnesses to reuse, never by eye: `pipeline.test.js`,
  `native_pair.test.js` (MEMORY.md §Browser takeover).

## 5. Proposed cache shape (proposal — §8 measures whether it pays)

Key (one entry per screen state):

- `(app_id, screen_id, viewport_w_h, dpr, dom_hash)`

Per-CTA value:

- `stable_id`, `role` (button | link | input | select | textarea |
  contenteditable | role=*), `text/value/placeholder/label`,
  `rect` (CSS px + screenshot px, labelled), `visible`, `enabled`,
  `occlusion_state`, `captured_at`, `resolver_version`

Query contract:

- agent sends intent + platform only (app/screen IDs are optional overrides,
  never geometry or hashes — the agent cannot compute them without the live
  tree). The server derives the key from the live tree: web from the
  snapshot + granted tab (app = URL host, screen = tab title, viewport from
  the snapshot, dom_hash over element identities); Flutter/macOS from the
  attached dump once their attach lands.
- → index lookup → **hit + fresh** returns cached rect + selector
  → **live resolver revalidates + hit-tests + acts**.
- miss / stale (dom_hash or viewport/DPR moved) → live resolver
  (snapshot/AX dump + rect) → revalidate → act → optionally refresh entry.

Freshness rule TBD by §8 (dom_hash vs URL+title vs AX hash); until measured,
assume **any scroll, navigate, resize, or overlay change invalidates rects**.

## 6. Platform matrix (web first, others behind the same interface)

| Platform | Identity | Live rect |
|---|---|---|
| Web | selector chain + ` >> ` shadow piercing, aria-label, text | `getBoundingClientRect()` + `elementFromPoint` |
| Android | resource-id, text, content-desc, AX node path | UIAutomator / Compose semantics `boundsInScreen` |
| iOS | accessibilityIdentifier, label | XCUITest frame |
| Flutter | semantics label / key, semantics tree path | semantics `boundsInScreen` |

One query API across all four; only the resolver differs.

## 7. Experiment harness (the 10–20 screen test — run before building)

Three arms on the same screens (start: 1 static web, 1 dynamic web app,
1 native or Flutter; grow to 10–20):

- **A — PNG→LLM**: ask a model for `(x, y)` from the JPEG; act; log
  `elementFromPoint` hit verdict, IoU vs live rect, end-to-end latency, tokens.
- **B — static source→coords**: parse markup/widgets without rendering,
  predict the box. Expected to fail on any CSS/JS/viewport/scroll case —
  that failure is the point (kills the source→coords idea with numbers).
- **C — live source→rect** (ceiling): snapshot/AX dump + rect; predicted
  winner on accuracy and latency.

Ground truth per CTA per screen:

- log the resolver's `selector/identity`, both rect spaces, viewport + DPR,
  `dom_hash`, `elementFromPoint` hit verdict, occlusion string,
  post-op `url/title/changed` (click) or `value` (type), latency, tokens.

**"Correct" = the `aimPoint` path succeeds with no overlay-block**
(drift-gate passes, point inside element box + viewport, hit-test lands on
the element/descendant/wrapper ancestor, op read-back sane) — **not** pixel
distance from a human label. Pixel distance without a hit-test is vanity.

Reuse `pipeline.test.js` (+ `native_pair.test.js` patterns) for the web arms;
add the equivalent AX-dump fixture per mobile arm before scoring it.

## 8. Metrics that decide

- Action success rate (aim + hit-test + op read-back) per arm.
- Latency p50/p95 per CTA (index hit vs live resolver vs PNG→LLM).
- Tokens + bytes per CTA (snapshot JSON vs JPEG vs AX dump).
- IoU of predicted vs live rect (diagnostic only — §7's verdict rules).
- Staleness rate: fraction of index hits that fail revalidation.

Ship the index only if C-backed hits beat A on success rate AND latency at
equal or lower token cost. Otherwise keep the live-resolver-only path.

## 9. Risks / open questions (do not hand-wave these during the season)

1. **Invalidation — what is "same screen"?** URL+title is too coarse
   (SPA re-renders), dom_hash may be too strict (timestamps/ads). Needs
   measurement, not an opinion.
2. **Scroll / overlay**: any stored rect dies on scroll or banner/modal.
   The revalidate step is mandatory, not an optimisation.
3. **Canvas / custom-rendered UI**: no DOM/AX nodes → falls back to vision
   (arm A). The index must mark these explicitly, never fake a rect.
4. **Cross-app generality**: the web path exists today; each mobile platform
  needs its own resolver before its screens enter the corpus.
5. **Privacy**: DOM/AX dumps carry PII (field values, page text). Cache
   scope, retention, and redaction rules must be set before any shared store.

## 10. Phases (gated — no phase starts until the prior verdict lands)

1. **Harness + 3 screens** (§7 on web only) → verdict A vs B vs C.
2. **Cache shape spike** (§5) on the 3 screens → staleness + invalidation data.
3. **10–20 screen corpus** → ship/no-ship call per §8.
4. **Mobile resolver(s)** → one platform at a time, same harness.
5. **Shared index + query API** → only on a ship verdict from phase 3.

## 11. Consistency contract (how to use this doc all season)

- Every CTA-related turn references this file by name before changing code.
- Naming follows §3 exactly — no synonyms (`target`, `hotspot`, `widget`
  must map to CTA/identity/rect or be renamed).
- Any change to §2, §5-key, coordinate spaces, or the definition of
  "correct" amends THIS doc first, then the code — never the reverse.
- New platforms add one row to §6 and one harness arm to §7; they do not
  invent a second query flow.
- Unverified claims stay marked proposal/expected until §7–§8 measure them.

## Open questions for the developer

- Which 3 seed screens do we start with (URLs / apps)?
- Where does the future index live (in-extension map, server SQLite like
  `webcache`/session FTS, or separate store)?
- What is the per-CTA privacy boundary (do we ever cache `value`/page text)?
