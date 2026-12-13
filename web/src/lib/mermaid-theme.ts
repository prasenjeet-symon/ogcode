// Mermaid theming shared by the chat renderer (markdown-content.tsx) and
// the document reader (markdown-document.tsx).
//
// Why this module exists: the base theme ('dark'/'default') only sets the
// colours of nodes that carry no explicit styling. LLM-authored diagrams
// routinely ship `classDef svc fill:#eef2ff,stroke:#333` with no `color:` —
// mermaid then pairs the author's light fill with the dark theme's near-white
// text (#eee), which measures ~1.0:1 and is unreadable (the screenshot bug).
// The inverse happens in light mode: a dark fill:#222 with the default
// theme's dark text. Switching the page theme can never fix either case,
// because the fill is author-chosen while the text colour is theme-chosen.
//
// Two layers, both needed:
//  1. themeVariables pinned to the page tokens (--text-primary/--bg-surface/
//     --code-bg) so unstyled nodes, actors, clusters, notes and edge labels
//     match the surrounding chrome in both modes, instead of mermaid's
//     stock palette (which is why unstyled nodes ignored custom accents etc.).
//  2. normalizeMermaidSource(): for every classDef / inline `style` that sets
//     an explicit fill/background but no text colour, inject a `color:` whose
//     luminance contrasts with that fill (dark ink on light fills, light ink
//     on dark fills). Author-explicit colours are never touched.
//
// Everything here is pure string/colour maths (no DOM), so a Node harness
// (.ogcode/scripts/check-mermaid-contrast.mjs) can pin it without a browser.

export type MermaidPageTheme = 'dark' | 'default';

export function mermaidPageTheme(): MermaidPageTheme {
  const t = document.documentElement?.dataset?.theme;
  if (t === 'light') return 'default';
  if (t === 'dark') return 'dark';
  return window.matchMedia?.('(prefers-color-scheme: light)').matches ? 'default' : 'dark';
}

// Page tokens per mode (web/src/styles/index.css :root / [data-theme=light]).
// Dark text ink is --text-primary light (#16161a); light text ink is the
// dark-mode --text-primary (#ededef). Node fills from the base themes are
// dark in dark mode (#212121-ish) and light in light mode (#ececff-ish), so
// textColour below (primaryTextColor/nodeTextColor/...) is what unstyled
// nodes get — matched to their theme fill, NOT to the page background.
const DARK_VARS = {
  primaryColor: '#212121',
  primaryTextColor: '#ededef',
  primaryBorderColor: '#8b8b94',
  secondaryColor: '#1b1b1f',
  secondaryTextColor: '#ededef',
  tertiaryColor: '#161619',
  tertiaryTextColor: '#ededef',
  lineColor: '#9d9da6',
  textColor: '#ededef',
  mainBkg: '#212121',
  nodeBorder: '#8b8b94',
  nodeTextColor: '#ededef',
  clusterBkg: '#161619',
  clusterBorder: '#3a3a42',
  defaultLinkColor: '#9d9da6',
  edgeLabelBackground: '#0f0f12',
  actorBkg: '#212121',
  actorTextColor: '#ededef',
  actorBorder: '#8b8b94',
  actorLineColor: '#9d9da6',
  signalColor: '#9d9da6',
  signalTextColor: '#ededef',
  noteBkgColor: '#2e2a1a',
  noteTextColor: '#ededef',
  noteBorderColor: '#8b8b94',
  labelTextColor: '#ededef',
  loopTextColor: '#ededef',
  sectionBkgColor: '#1b1b1f',
  altSectionBkgColor: '#161619',
  gridColor: '#2a2a30',
  todayLineColor: '#ef6b70',
  taskBkgColor: '#9d9da6',
  taskTextColor: '#16161a',
  taskTextLightColor: '#ededef',
  taskTextGreyColor: '#16161a',
  doneTaskBkgColor: '#0f766e',
  activeTaskBkgColor: '#9a4a08',
  critBkgColor: '#8f1d27',
  critBorderColor: '#ef6b70',
  critTextColor: '#ffffff',
 NowColor: '#ededef',
};

const LIGHT_VARS = {
  primaryColor: '#eef0ff',
  primaryTextColor: '#16161a',
  primaryBorderColor: '#82828c',
  secondaryColor: '#e9e9ee',
  secondaryTextColor: '#16161a',
  tertiaryColor: '#f0f0f3',
  tertiaryTextColor: '#16161a',
  lineColor: '#494952',
  textColor: '#16161a',
  mainBkg: '#eef0ff',
  nodeBorder: '#82828c',
  nodeTextColor: '#16161a',
  clusterBkg: '#f0f0f3',
  clusterBorder: '#c5c5cd',
  defaultLinkColor: '#494952',
  edgeLabelBackground: '#ffffff',
  actorBkg: '#eef0ff',
  actorTextColor: '#16161a',
  actorBorder: '#82828c',
  actorLineColor: '#494952',
  signalColor: '#494952',
  signalTextColor: '#16161a',
  // Notes stay pale yellow (mermaid convention) with dark text — readable
  // because the fill itself is light in BOTH modes.
  noteBkgColor: '#fdf6d8',
  noteTextColor: '#16161a',
  noteBorderColor: '#82828c',
  labelTextColor: '#16161a',
  loopTextColor: '#16161a',
  sectionBkgColor: '#e9e9ee',
  altSectionBkgColor: '#f0f0f3',
  gridColor: '#dedee4',
  todayLineColor: '#c11e29',
  taskBkgColor: '#494952',
  taskTextColor: '#ffffff',
  taskTextLightColor: '#ffffff',
  taskTextGreyColor: '#16161a',
  doneTaskBkgColor: '#047857',
  activeTaskBkgColor: '#9a5206',
  critBkgColor: '#fbe4e6',
  critBorderColor: '#c11e29',
  critTextColor: '#8f1d27',
 NowColor: '#16161a',
};

export function mermaidThemeVariables(theme: MermaidPageTheme): Record<string, string> {
  return theme === 'dark' ? { ...DARK_VARS } : { ...LIGHT_VARS };
}

// The theme the last ensureMermaidTheme() call initialized with. Mermaid
// keeps one global config, shared by chat, the document reader and the
// zoom re-render — re-initializing per chunk would be wasteful, and
// skipping a real flip would strand diagrams in the previous mode.
let initializedTheme: MermaidPageTheme | null = null;

export function ensureMermaidTheme(
  api: { initialize: (config: ReturnType<typeof mermaidInitConfig>) => void },
  force = false,
): MermaidPageTheme {
  const theme = mermaidPageTheme();
  if (force || theme !== initializedTheme) {
    initializedTheme = theme;
    api.initialize(mermaidInitConfig(theme));
  }
  return theme;
}

export function mermaidInitConfig(theme: MermaidPageTheme) {
  return {
    startOnLoad: false,
    theme,
    themeVariables: mermaidThemeVariables(theme),
    securityLevel: 'antiscript' as const,
  };
}

// ---------------------------------------------------------------- colours --

export interface Rgb { r: number; g: number; b: number; a: number }

const NAMED: Record<string, [number, number, number]> = {
  black: [0, 0, 0], white: [255, 255, 255], red: [255, 0, 0], green: [0, 128, 0],
  blue: [0, 0, 255], yellow: [255, 255, 0], orange: [255, 165, 0], purple: [128, 0, 128],
  gray: [128, 128, 128], grey: [128, 128, 128], silver: [192, 192, 192], maroon: [128, 0, 0],
  olive: [128, 128, 0], lime: [0, 255, 0], aqua: [0, 255, 255], teal: [0, 128, 128],
  navy: [0, 0, 128], fuchsia: [255, 0, 255], pink: [255, 192, 203], brown: [165, 42, 42],
  cyan: [0, 255, 255], magenta: [255, 0, 255], gold: [255, 215, 0], beige: [245, 245, 220],
  ivory: [255, 255, 240], coral: [255, 127, 80], salmon: [250, 128, 114], khaki: [240, 230, 140],
  lavender: [230, 230, 250], violet: [238, 130, 238], indigo: [75, 0, 130], crimson: [220, 20, 60],
  transparent: [0, 0, 0],
};

/** Parse the colour spellings mermaid classDef/style values actually carry. */
export function parseColor(raw: string): Rgb | null {
  const s = raw.trim().toLowerCase();
  if (!s || s === 'none' || s === 'transparent') return null;
  const named = NAMED[s];
  if (named) return { r: named[0], g: named[1], b: named[2], a: 1 };
  const hex = /^#([0-9a-f]{3}|[0-9a-f]{4}|[0-9a-f]{6}|[0-9a-f]{8})$/.exec(s);
  if (hex) {
    const h = hex[1];
    if (h.length === 3 || h.length === 4) {
      const r = parseInt(h[0] + h[0], 16), g = parseInt(h[1] + h[1], 16), b = parseInt(h[2] + h[2], 16);
      const a = h.length === 4 ? parseInt(h[3] + h[3], 16) / 255 : 1;
      return { r, g, b, a };
    }
    const r = parseInt(h.slice(0, 2), 16), g = parseInt(h.slice(2, 4), 16), b = parseInt(h.slice(4, 6), 16);
    const a = h.length === 8 ? parseInt(h.slice(6, 8), 16) / 255 : 1;
    return { r, g, b, a };
  }
  const fn = /^rgba?\(([^)]+)\)$/.exec(s);
  if (fn) {
    const parts = fn[1].split(/[\s,/]+/).filter(Boolean).map((p) => {
      if (p.endsWith('%')) return (parseFloat(p) / 100) * 255;
      return parseFloat(p);
    });
    if (parts.length >= 3 && parts.slice(0, 3).every(Number.isFinite)) {
      return { r: parts[0], g: parts[1], b: parts[2], a: parts.length > 3 ? parts[3] : 1 };
    }
  }
  return null;
}

export function relativeLuminance(c: Rgb): number {
  const chan = (v: number) => {
    const s = v / 255;
    return s <= 0.04045 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
  };
  return 0.2126 * chan(c.r) + 0.7152 * chan(c.g) + 0.0722 * chan(c.b);
}

export function contrastRatio(a: Rgb, b: Rgb): number {
  const [hi, lo] = [relativeLuminance(a), relativeLuminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

export const MIN_TEXT_CONTRAST = 4.5;

// Candidate inks, best first per fill lightness. Black/white always clear
// 4.5:1 against any fill whose luminance is far enough from mid-grey; the
// walk below handles the mid band by darkening/lightening the ink itself.
const DARK_INK: Rgb = { r: 22, g: 22, b: 26, a: 1 };      // #16161a (--text-primary light)
const LIGHT_INK: Rgb = { r: 237, g: 237, b: 239, a: 1 };  // #ededef (--text-primary dark)

function blend(c: Rgb, toward: Rgb, t: number): Rgb {
  return {
    r: Math.round(c.r + (toward.r - c.r) * t),
    g: Math.round(c.g + (toward.g - c.g) * t),
    b: Math.round(c.b + (toward.b - c.b) * t),
    a: 1,
  };
}

const toHex = (c: Rgb) =>
  '#' + [c.r, c.g, c.b].map((v) => Math.max(0, Math.min(255, Math.round(v))).toString(16).padStart(2, '0')).join('');

/**
 * Pick a text colour with >= MIN_TEXT_CONTRAST against `fill`. Tries the
 * mode's ink first; if that ink fails (mid-luminance fills fail BOTH pure
 * inks at 4.5:1), walks it toward black/white until it passes — the fill is
 * the author's choice, the ink bends. Returns null only for a transparent
 * fill (nothing to contrast against; the theme text colour shows through).
 */
export function readableTextColor(fill: Rgb): string | null {
  if (fill.a <= 0.05) return null;
  // Composite a translucent fill over the page surface it would sit on is
  // unknowable here; treat alpha by blending toward mid-grey so a wash of
  // e.g. fill:#f00a still picks a sane ink.
  const eff: Rgb = fill.a < 1
    ? blend(fill, { r: 128, g: 128, b: 128, a: 1 }, 1 - fill.a)
    : fill;
  const candidates: Array<[Rgb, Rgb]> = [
    [DARK_INK, { r: 0, g: 0, b: 0, a: 1 }],
    [LIGHT_INK, { r: 255, g: 255, b: 255, a: 1 }],
  ];
  let best: { ink: Rgb; ratio: number } | null = null;
  for (const [ink, extreme] of candidates) {
    if (contrastRatio(eff, ink) >= MIN_TEXT_CONTRAST) return toHex(ink);
    for (let step = 1; step <= 20; step++) {
      const walked = blend(ink, extreme, step / 20);
      const ratio = contrastRatio(eff, walked);
      if (!best || ratio > best.ratio) best = { ink: walked, ratio };
      if (ratio >= MIN_TEXT_CONTRAST) return toHex(walked);
    }
  }
  // Unreachable in practice (pure black or pure white clears 4.5:1 against
  // every fill: worst case ~4.58:1 at the crossover luminance), but never
  // emit nothing when a fill was given.
  return best ? toHex(best.ink) : toHex(DARK_INK);
}

// ------------------------------------------------------------- normalizer --

const FILL_PROPS = new Set(['fill', 'background', 'background-color']);
// `color` and `fill` are both text-bearing in different diagram types;
// classDef `color:` is the text colour mermaid honours for flowchart nodes.
const TEXT_PROPS = new Set(['color']);

interface StyleProp { key: string; value: string; raw: string }

/** Split a classDef/style declaration list on top-level commas/semicolons. */
function splitDecls(body: string): StyleProp[] {
  const out: StyleProp[] = [];
  let depth = 0;
  let start = 0;
  const flush = (end: number) => {
    const raw = body.slice(start, end);
    const colon = raw.indexOf(':');
    if (colon > 0) {
      const key = raw.slice(0, colon).trim().toLowerCase();
      const value = raw.slice(colon + 1).trim().replace(/!important\s*$/, '').trim();
      if (key) out.push({ key, value, raw });
    }
  };
  for (let i = 0; i < body.length; i++) {
    const ch = body[i];
    if (ch === '(') depth++;
    else if (ch === ')') depth = Math.max(0, depth - 1);
    else if ((ch === ',' || ch === ';') && depth === 0) { flush(i); start = i + 1; }
  }
  flush(body.length);
  return out;
}

/**
 * Rewrite one declaration body: keep every author declaration verbatim,
 * and append a `color:` iff the body sets a fill/background colour, sets
 * no text colour of its own, and that fill parses. Idempotent — running
 * it on its own output changes nothing (the injected color: is then the
 * author's).
 */
export function normalizeStyleBody(body: string): string {
  const props = splitDecls(body);
  if (props.some((p) => TEXT_PROPS.has(p.key))) return body;
  const fillProp = [...props].reverse().find((p) => FILL_PROPS.has(p.key));
  if (!fillProp) return body;
  const fill = parseColor(fillProp.value);
  if (!fill) return body;
  const ink = readableTextColor(fill);
  if (!ink) return body;
  const sep = /[;,]\s*$/.test(body) ? ' ' : ',';
  return `${body}${sep}color:${ink}`;
}

/**
 * Normalize a mermaid source so explicit fills always carry readable text.
 * Handles `classDef name prop:val,...`, inline `style <ids> prop:val,...`
 * and `class <ids> <class>`-adjacent per-node styles (the `style` keyword
 * covers those). Node labels and every other line pass through untouched.
 * Works for both page themes: the injected ink contrasts with the fill
 * itself, not with the theme, so one pass serves dark and light alike.
 */
export function normalizeMermaidSource(src: string): string {
  return src.replace(
    /^(\s*(?:classDef\s+\S+\s+|style\s+\S+\s+))(.+)$/gm,
    (_m, head: string, body: string) => head + normalizeStyleBody(body.trimEnd()),
  );
}
