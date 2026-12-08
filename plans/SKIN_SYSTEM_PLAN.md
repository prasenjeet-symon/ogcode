# Skin system: agent-authorable themes for ogcode

Status: research done, decisions made, no code written. Date: 2026-11-27.

A **skin** is a small data file that restyles the whole app (colours, type, radius,
density, shadow, motion). Users can pick one, and the ogcode agent can write one for
them. This document records what we decided, what the research found, the architecture,
and the build order.

## 1. Decisions (owner, 2026-11-27)

| Question | Decision | Consequence |
|---|---|---|
| How much can a skin change? | **Closed tokens.** Colour, type, radius, density, shadow, motion via seeds and fixed choices. No CSS, no URLs. | No injection class; the agent only writes values a validator can check. |
| Who applies a skin? | **Agent proposes, human confirms.** | There is no "apply" tool. Apply is an HTTP endpoint the UI calls from a Keep button. |
| Where does it apply? | **Per-folder skin.** (Research recommended global + per-folder accent; the owner chose per-folder.) | A third scope next to machine-wide mode and per-folder accent. See open decisions A and B. |
| Build order? | **Prerequisites first, then the engine.** Agent path stays off until the safety code is proven. | Phase 0 is a no-visible-change refactor. |

Reference mocks (static HTML with sample data, not the real app): `plans/skin-mocks/workbench.html`
(open with `?v=chat|settings&t=graphite|paper`) shows one layout in two skins that differ only
by a token block; `plans/skin-mocks/paper-ink.html` is the earlier Paper/Ink study
(`?v=chat|home&t=light|dark`). Graphite and Paper become built-in skins and the acceptance
test for the engine.

## 2. What exists today (verified in the code, 2026-11-27)

- **Three theming inputs.** Light/dark/system is machine-wide (`ui_prefs.theme_mode`,
  `internal/session/appearance_store.go`, mirrored in localStorage `ogcode-theme-mode`
  and applied by the pre-paint script in `web/index.html`). Accent is one hex per
  directory (project DB `theme` table; `internal/server/theme_routes.go`). Everything
  else is static CSS in `web/src/styles/index.css` (`:root`, `:root[data-theme="light"]`,
  Tailwind `@theme`).
- **The Go accent engine is the asset to keep.** `deriveTheme`, `inkFor`, `labelFor`,
  `clampForLabel` (`theme_routes.go`) turn one hex into the accent family and walk
  lightness until WCAG AA holds. It has tests across the presets.
- **`data-theme` already means light|dark** and is read by 45 CSS selectors plus a few
  TS readers. A skin needs its own attribute, `data-skin`.
- **Cascade bug.** `web/src/context/theme.tsx` writes the accent family as inline styles
  on `<html>` (`--accent-hover`, `--accent-soft`, `--glow`, `--tint`, ...). Inline beats any
  stylesheet, so a skin's values for those would be dead, and the light block's own
  values for them already are.
- **The contrast guard assumes stock surfaces.** `darkSurfaces` / `lightSurfaces` are
  hard-coded hex lists (`theme_routes.go:144-147`). A skin with other surfaces would
  have its accent checked against the wrong backgrounds.
- **Colour bypasses** (regex counts, approximate): ~494 Tailwind palette classes (301
  zinc), ~232 `text-[Npx]`, ~25 `rounded-[..]`, ~90-112 hex literals in TS/TSX, 8-19
  literal brand-orange values in CSS, hand-written light code-highlight colours, Mermaid
  mapped only to built-in `dark|default`, Plotly and the HTML-block iframe using literal
  colours.
- **Fonts:** only Geist and Geist Mono (4 woff2 files). No CDN, by design.

Rough reach today: colour ~60-65%; layout, density, icons, motion ~10%.

## 3. Architecture

### 3.1 The skin file (tiered, closed schema)

Illustrative shape, not final. Every object is closed (`additionalProperties:false`),
every choice is an enum, no recursion.

```json
{
  "schema": 1,
  "id": "paper",
  "name": "Paper",
  "modes": ["light", "dark"],
  "seed":  { "neutral": { "hue": 75, "tint": "warm" }, "accent": "#c2461a" },
  "style": { "surface": "layered", "contrast": "standard", "radius": "compact",
             "density": "default", "shadow": "lifted", "motion": "calm", "border": "hairline" },
  "type":  { "sans": "geist", "mono": "geist-mono", "prose": "serif", "scale": "default" },
  "code":  "paper"
}
```

- **Tier 1 (what the agent writes):** seeds plus enums as above.
- **Tier 2 (optional):** an allowlisted override list `{role, mode, value}` for roles the
  seeds can't express. Unknown roles are rejected, never ignored.
- **No Tier 3.** No custom CSS in v1. If it is ever added it is user-authored only,
  parsed with a real CSS parser, and can never select guard components.

### 3.2 Compile in Go (`internal/skin`, new)

`Validate(raw) -> Report`, `Compile(skin) -> {dark, light variable maps, theme-color,
font stack, code palette}`. The browser only applies the result, so there is one
deterministic code path for the UI and the agent's tool.

- Generalise `deriveTheme` so the surface lists are parameters, not globals.
- Move colour maths from HSL to OKLCH with a bisection solver: hold hue and chroma,
  bisect lightness until the ratio is met, then reduce chroma if the colour leaves
  sRGB. (The research found no vetted Go library; plan golden tests against CSS Color 4
  reference values.)
- Emit the legacy bridge the app still needs (`--color-zinc-*` inverted ramp and the
  semantic palette steps) until components move to semantic tokens.
- WCAG 2.x ratios are the gate. APCA may appear as an advisory field only.

### 3.3 Contrast pair table (hard gate)

Text roles on every surface step including hover: 4.5:1. Accent ink on surfaces and on its
12% wash: 4.5:1. On-primary on accent and accent-hover: 4.5:1. Status text: 4.5:1.
Control borders, meter track and focus ring against both neighbouring surfaces: 3:1.
Derived values are auto-nudged and reported; Tier 2 overrides below the floor are
rejected. `contrast: high` raises targets (7:1) and is a user preference.

### 3.4 Guard tokens (the approval UI is sealed)

The permission prompt (`permission-prompt.tsx`), the mode toggle, the ask-user card and
dialog, consent dialogs and the Keep/Revert controls read **only** `--guard-*` tokens
(surface, text, allow-fill, allow-text, deny-outline, danger, ring, border). The loader
never writes them; the server derives and clamps them and falls back to built-ins. Allow
and Reject differ by structure (filled vs outline plus label), not hue alone. A CI lint
forbids guard components from referencing `--accent`, `--on-primary`, `--color-*` or
Tailwind palette classes. Geometry floors: text >= 11/12/13/14px by role, guard buttons
>= 32px (40px coarse pointer), radius/shadow/motion caps, `--chat-col` clamped.

### 3.5 Client apply

- `data-skin="<id>"` on `<html>` next to `data-theme`.
- One `<style id="ogcode-skin">` with `:root[data-skin=...][data-theme="dark"]` and the
  light twin, appended last. Values are written as literals per mode (no reliance on
  `light-dark()` or relative colour syntax).
- Remove the inline accent writes. `GET /api/theme` gains `custom: boolean` so the
  client applies a per-folder accent only when the user chose one.
- Mirror the compiled CSS (or id + hash) to localStorage for the pre-paint script.
- Mermaid, Plotly and the iframe block take colours from computed tokens and re-render
  on skin change (watch the transcript hold-the-reader invariant).

### 3.6 Scope and storage (per-folder)

- **Library:** built-in skins are embedded; user skins are files at
  `~/.ogcode/skins/<id>.skin.json` (id regex `^[a-z0-9][a-z0-9-]{0,39}$`, paths built
  server-side).
- **Selection:** a skin id stored per folder (project DB, migration **085**; the latest
  today is 084) plus a global default in `ui_prefs`. Resolution: folder -> global ->
  built-in `ogcode`.
- **Never auto-load from a repo.** A project may ship skins in `.agents/skills`-style
  folders; they are listed and need an explicit Import click that copies them into the
  library with provenance and a sha256. A cloned repo can't restyle the app.
- Light/dark/system mode stays machine-wide; a skin declares which modes it supports.

### 3.7 Agent workflow and lifecycle

- One lazy tool `skin` with actions `schema`, `validate`, `draft`, `preview`, `list`,
  `get`. **No apply action.** Registered next to `BoardTool` in `server.go`, gated to the
  build agent like the browser tools.
- Built-in skill `skin-authoring` (in `internal/skill/embedded.go`): the schema, a token
  role table, 2-3 worked examples (dark neutral, warm paper, high contrast), design
  guidance, and the rule "never author derived values".
- Results are structured and fix-oriented:
  `{ok, errors:[{path, expected, got, fix}], corrected:[{path, from, to, reason}],
  contrast:[{pair, ratio, floor, mode}], swatches}` plus the canonical JSON.
- Lifecycle: `draft -> validated -> previewed -> kept`. Drafts live under
  `~/.ogcode/skins/.drafts/`. Preview is client-local and ephemeral; nothing persists
  until a human presses **Keep**. A 15-30 s countdown reverts by default, and a reload or
  crash reverts for free.
- Live apply uses the existing SSE bus (`skin.preview`, `skin.changed` carry only an id
  and version; the client refetches, since delivery is lossy).
- **Provenance:** the server records origin (builtin | user | agent | imported), sha256
  and approver in the DB. A file whose hash differs from the approved one is never
  applied; an agent editing the active file reverts it to the last approved version.

### 3.8 Recovery (must work with an unusable UI)

`?safe=1` and a Shift-at-load flag read by the pre-paint script before any skin is
applied; a boot-failure counter with a post-mount self-test (composer, settings entry and
command palette reachable) that auto-reverts after two unconfirmed boots;
`ogcode skin reset` and `OGCODE_SKIN=default` working without the server; an unskinned
`/safe` page; a command-palette "Reset appearance"; a built-in last-known-good skin.

### 3.9 UI

- Skin gallery in Settings -> General -> Appearance beside `ThemeGroup`: live specimen
  cards, import/export of `.skin.json`, delete, reset.
- `SkinProposalCard` in the transcript, like the `ask_user` card: specimen in both modes,
  token diff, contrast badges, Preview / Keep / Revert. The adjustments report is shown
  to the human as well as the agent.
- A `/skin-specimen` route that renders every component state, used for review and for
  the computed-style audit in CI.

## 4. Build order

**Phase 0: make the app skinnable (no visible change).** Verify with golden diffs of the
default skin output and pixel-diffs of key screens.
- 0a Security hardening, as its own PR (section 5).
- 0b `data-skin`, the `<style>` block, `custom` flag, remove inline accent writes.
- 0c Guard tokens and the refactor of the approval components, with the CI lint.
- 0d Tokenise bypasses, in order of leverage: brand-orange literals -> `color-mix`;
  `text-[Npx]` -> type tokens (the branch `ui/polish-home-settings` already did six
  files); `rounded-[..]`; `--hl-*` code palette; file-tree and board hex; Mermaid/Plotly
  from computed tokens; palette classes -> semantic roles (the largest piece).
- Exit: a CI check forbids new colour literals outside the token files.

**Phase 1: engine, agent path off.** `internal/skin`, migration 085, the endpoints,
Graphite and Paper as skin files, the gallery, the preview countdown, recovery.
Exit: every built-in passes the contrast matrix and golden tests; a corpus of hostile
skins (fuzz) is rejected; Paper and Graphite render like the mock tokens.

**Phase 2: agent.** `skin` tool, `skin-authoring` skill, proposal card, events,
provenance, project-skin import. Exit: an authoring eval of ~20 prompts
("cyberpunk", "solarised", "calm and bookish") measuring first-pass validity, validator
rounds, and the share of final skins that pass AA.

**Phase 3.** Density, motion and icon-stroke scalars (needs the 136 px classes and a
shared icon component first), layout enums (sidebar width, chat column, prose font role,
composer style), extra bundled fonts, a DTCG exporter.

## 5. Security prerequisites (separate from skins, verified but not exploited)

- `corsMiddleware` reflects any `Origin` (`internal/server/routes.go`, ~line 237-262).
- The router has no auth middleware, and `serve` listens on all interfaces unless the
  `Loopback` option is set (`server.go` ~line 875). This may be deliberate for remote
  workers; it needs a dedicated review, because a skin-apply endpoint inherits it.
- The markdown sanitizer allows `style` (`markdown-content.tsx:318`): model, web or MCP
  output can carry inline CSS (overlays, `url()` beacons).
- The main UI sends no Content-Security-Policy (only docindex, public and preview do).
  Plan: report-only first; `default-src 'self'; font-src 'self'; connect-src 'self'`, and
  check how remote images in model output behave.
- Yolo skips every Ask (`loop.go` ~4478), so nothing that must be human-approved can be a
  tool. This is why apply is not a tool.

## 6. Open decisions

- **A. Skin vs per-folder accent.** Proposed default: the skin carries its own accent
  seed; the existing per-folder accent picker stays as an optional override that the
  engine re-derives against the skin's surfaces. Confirm.
- **B. Inheritance.** Proposed: folder -> global default -> built-in. Confirm that
  folders without a choice inherit rather than fall back to the built-in.
- **C. Modes.** What happens when the user picks light and the skin is dark-only
  (derive the other mode from seeds, or fall back)?
- **D. Fonts.** Which faces to bundle (one serif, one alternate mono?) and the size
  budget (~70 KB per variable woff2). Downloading a font needs explicit approval.
- **E. CSP rollout and how much API hardening belongs in this project.**
- **F. How many built-in skins at launch** and who owns their contrast guarantees.
- **G. Preview countdown length** and whether Keep needs a keypress (accessibility).

## 7. Risks and what was not verified

- Nothing was run in a browser; counts are regex-based; `web/dist` may lag the source.
- No data exists on how often LLMs get contrast wrong; the design avoids depending on it
  (seeds are derived, overrides are checked), and phase 2 measures it.
- OKLCH gamut mapping and the contrast solver are new numerical code (bounded
  iterations, golden tests, fallback to a safe ink).
- Contrast nudges can differ from what was asked; they must be visible in the UI.
- Silent no-ops: Tailwind only emits theme variables that are used. Every built-in skin
  needs a computed-style test.
- A mock detail to fix: the mock used `data-theme="graphite|paper"`; the real app needs
  `data-skin` (section 3.5).

## 8. Key sources

Prior art: Linear custom themes (3 inputs replaced 98 variables); Claude Code Desktop
theme data and its refusal of low-contrast palettes
(https://code.claude.com/docs/en/plugins/mods/interface.md); Claude Code CLI themes
(https://code.claude.com/docs/en/terminal-config.md); Zed, VS Code, Obsidian, Warp,
Base16. Standards: W3C DTCG 2025.10 (https://www.designtokens.org/tr/2025.10/format/,
kept as an export target only); Anthropic structured outputs
(https://platform.claude.com/docs/en/build-with-claude/structured-outputs: no
min/max, no recursion, no oneOf, so ranges are enforced in Go); Tailwind v4 theme docs
(https://tailwindcss.com/docs/theme). Code references are in the sections above.

## 9. Phase 0 progress (2026-11-27)

Branch `skin/phase0-skinnable` (worktree `../ogcode-skin-phase0`, cut from `dc51931`; not pushed).

| Slice | State | Commit |
|---|---|---|
| 0b `data-skin`, managed `<style id="ogcode-skin">`, no inline accent, `custom` flag | done | `1077d5c` |
| 0c sealed `--guard-*` tokens, permission prompt + mode toggle moved onto them, `check:guard` lint (CI) | done | `66673be` |
| 0d(1) CSS brand-orange literals now derive from `--accent` | done | `dc24df6` |
| 0c follow-up: sealed focus ring, stricter lint with tests, selector hardening | done | `737a69a` |
| 0d(2) code-highlight `--hl-*`, board/diff/meter/status colours, `--embed-*` for Plotly and the HTML preview iframe | done | `7b9f713` |
| 0a security hardening (own PR) | **not started**, needs decisions (section 5) | |
| 0c remainder: ask-user card/dialog, dialog shell, consent dialogs | not started | |
| 0d remainder: `text-[Npx]` off-ladder sizes (10/14/9.5/… px) and `rounded-[..]` (exact 11/12/13/15px done in 0d (3/n)), Mermaid `themeVariables`, usage-chart colours, popover/toggle shadow literals, palette classes (the Phase 1 `--color-*` bridge covers them) | not started | |

**How "no visible change" was checked.** A fixed fixture (3 sessions, a transcript with
markdown, code, table, tool rows; fixed timestamps) rendered by headless Chrome over the
DevTools protocol: 11 screens x light/dark x default/custom accent = 44 screenshots plus all
227 computed CSS variables and console errors; a second harness mounts the real approval
components against a mocked session (32 scenes incl. hover and focus). Compared pixel by
pixel (tolerance 2). The baseline was proven deterministic by repeating it. Both the dev
server and a production build of baseline vs branch were compared. Result: identical at the
default accent. The intended differences are all "orange no longer leaks under a custom
accent" (Home dot grid; the focus glow on buttons and in the approval UI).

**Findings that change the plan**

- **The focus ring was unsealed.** A global unlayered `button:focus-visible` rule beats Tailwind's
  layered ring utilities, so a utility class on a guard component cannot seal anything. Guard
  controls now carry `data-guard` and a more specific rule. Lesson: sealing is a CSS-cascade
  problem as much as a token one; the lint cannot see global rules, so the visual harness
  stays part of the contract.
- **Guard text sits on an unsealed background.** The prompt has no surface of its own; it lives
  on the composer card, which uses ordinary tokens. Phase 1 should give the prompt (and the mode
  toggle) its own sealed surface, which is a small visible change and needs design sign-off.
- **Default-accent light mode uses dark-tuned values.** Because the old inline style always
  applied the server's derived default, light mode's own `--accent-hover`, `--glow`, `--tint`
  were dead. Phase 0 preserved that on purpose. Phase 1 should let the skin supply the
  light-mode accent family (a deliberate, small visible change).
- **Existing quirk (not introduced here):** `DELETE /api/theme/{directory}` cannot match a real
  path (the route parameter is one URL segment and is not decoded), so a folder's accent cannot
  be reset through the API.
- Native `<select>` arrow corners flicker by a few pixels between captures (browser noise).

**Decisions still open**

- **H.** Commit the visual-regression toolkit (capture scripts, fixture seed, comparer,
  guard harness) under `web/scripts/visual/`? It is what proves "no visible change" and is
  the seed of the Phase 1 golden-screenshot and contrast CI. It currently lives outside the repo.
- **I.** Scope and owner for 0a (CORS origin policy, auth, bind address, sanitizer `style`, CSP).

**Decision J — RESOLVED 2026-11-27: option (a), applied in `skin phase 0d (3/n)`.** Measured at
1280/1440/1920 on 12 routes: no horizontal overflow, no newly clipped or ellipsised text; 0.2-1.2%
of pixels change on the pages that use the converted classes (largest at 1280 and 1920; at 1920
text is ~6% larger and a footnote may wrap one more line). Not rendered in the harness: ask-user
card, command menu, session palette, note editor (notes API is flag-gated). Original question:

**Decision J (was blocking the px tokenisation).** The type tokens are `rem`, so they follow the
fluid root (`clamp(14.5px, .72rem + .31vw, 17px)`), while the ~232 `text-[Npx]` literals do
not. Converting them is what lets a skin scale type, but it changes text size by up to about
9% at widths other than ~1440px, and the tokens also carry line-heights the literals do not.
Options: (a) convert exact 11/12/13/15px matches to `text-micro/meta/ui/chat` and accept the
fluid scaling as the intended behaviour; (b) convert to a font-size-only form
(`text-[length:var(--text-ui)]`) that keeps today's line-heights but still scales; (c) leave
px literals and give skins a single global type-scale multiplier instead. Radius `rounded-[..]`
has the same shape of question (the ladder is 4/7/9px).

**Radius slice (0d 4/n, done 2026-11-27).** Named `rounded-*` already read `--radius-*`. Converted the
exact matches (4/7/9px) in TSX and CSS and the 53 bare `rounded` classes (Tailwind 4.2 hard-codes
bare `rounded` to .25rem, so it ignored the ladder). Only visible change: 3.99px -> 4px at 1440.
Proof: per-route histogram of computed border-radius (identical except that value). Screenshot
diffs under heavy machine load were dominated by late-loading data, so use the histogram.

**Decision K — RESOLVED 2026-11-27: option C, applied in `skin phase 0d (5/n)`.** `--radius-scale` is a
registered `<number>` (default 1, document-wide: rungs resolve on `:root`, so a descendant cannot set
it), every rung is `calc(Npx * scale)`, new rungs 2xs=2px and xs=3px, and the off-ladder sites moved
(2/3 exact; 5->sm, 6/8->md, 13->xl, 1px each; 4 elements at 1440 go 13->12px, 18 go 5->4px). Left
unscaled by design: pills/circles, the 1px caret, SVG `rx` (agent-graph cluster rx=16, icon rx), Mermaid
and Plotly content. Engine follow-ups from the review: the skin schema must take `radiusScale` as a
plain number in 0..2 (step 0.25) and write `String(Number(x))`; add a capped `--guard-radius` for the
approval UI (scale >= ~3 makes overflow:hidden containers clip, a global unlayered `:focus-visible`
rule also sets a focused button's radius); decide whether skins ever apply below `:root` (then the
rungs must be redeclared in that scope or registered via `@property`).

**Harness notes (for the repo toolkit, decision H).** Capture three viewport widths once J is
decided. Known noise floor: native `<select>` arrow corners (a few pixels) and the board graph's
running-node pulse (up to ~40 px). A one-shot reference can be an outlier under machine load:
recapture before concluding a regression. A Mac sleep can hang a capture; poll and restart.
