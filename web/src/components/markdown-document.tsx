import { createEffect, on, onCleanup } from 'solid-js';
import { Marked, type Tokens } from 'marked';
import hljs from 'highlight.js';
import DOMPurify from 'dompurify';
import mermaid from 'mermaid';
import katex from 'katex';
import 'katex/dist/katex.min.css';
import { hljsLanguage } from './code-viewer';
import { highlightInlineCode } from '../lib/inline-code';
import { revealWithin, scrollParent } from '../lib/reveal';
import { renderRoughDiagram, type RoughSpec } from './rough-renderer';

// Plotly is ~1MB minified — lazy-load it only when a rich document actually
// contains a chart, mirroring markdown-content.tsx (the chat renderer).
type PlotlyModule = typeof import('plotly.js-dist-min');
let plotlyModule: PlotlyModule['default'] | null = null;
function loadPlotly(): Promise<PlotlyModule> {
  if (plotlyModule) return Promise.resolve({ default: plotlyModule } as unknown as PlotlyModule);
  return import('plotly.js-dist-min').then((m) => {
    plotlyModule = m.default;
    return m;
  });
}

/**
 * Renders a Markdown file from the workspace the way a reader expects to see it
 * — the Preview side of the file viewer's Preview/Source switch.
 *
 * This is deliberately not MarkdownContent, the chat renderer. A chat reply and
 * a project document want different things from the same syntax: the chat turns
 * an ```html fence into a live iframe and a ```latex fence into compiled pages,
 * because there the model is showing its work; in a README the same fences are
 * code samples, and running them would be both wrong and surprising. Chat
 * also treats single newlines as line breaks, where a document (and GitHub)
 * joins them into one paragraph. So this has its own Marked instance and its own
 * DOMPurify instance, and neither touches the chat's global configuration.
 *
 * What a document needs that chat does not: relative links and images resolved
 * against the file's own folder (images served by the workspace asset route,
 * links to other files opened in the viewer), heading anchors that in-page links
 * and the outline can jump to, front matter shown as a table, and GitHub's
 * `> [!NOTE]` alerts.
 *
 * The exception is `richBlocks` (the Wiki): a saved note's ```plotly,
 * ```rough and ```html fences are not code samples — they are the NoteAgent's
 * output, written to be rendered. With the flag on, those three fences
 * render the way chat renders them (Plotly chart, Rough diagram, sandboxed
 * HTML iframe) while everything else about document rendering — links,
 * anchors, front matter, alerts, paragraph joining — stays document-shaped.
 * The ```latex document fence stays a code block either way: compiling it
 * needs the chat's server round-trip, and a saved file keeps its source.
 */

export interface DocHeading {
  id: string;
  text: string;
  level: number;
}

export interface MarkdownDocumentProps {
  text: string;
  /** Absolute path of the file — relative references resolve against its folder. */
  path: string;
  /** Workspace root — a root-relative reference ("/docs/a.md") resolves against it. */
  root: string;
  /** URL an <img> can load a workspace image from. */
  assetURL: (absPath: string) => string;
  /** Opens another workspace file, optionally at a heading. */
  onOpenFile: (absPath: string, anchor?: string) => void;
  /** Called after each render with the article element and its outline. */
  onRendered?: (article: HTMLElement, headings: DocHeading[]) => void;
  /** Heading to bring into view once rendered (a link's #fragment). */
  anchor?: string;
  /** Render ```plotly / ```rough / ```html fences like chat (the Wiki). */
  richBlocks?: boolean;
}

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

const MAX_HIGHLIGHT = 60_000;

function escapeHtml(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

function decodeEntities(s: string): string {
  return s
    .replace(/&#(\d+);/g, (_m, n: string) => String.fromCodePoint(parseInt(n, 10)))
    .replace(/&#x([0-9a-fA-F]+);/g, (_m, n: string) => String.fromCodePoint(parseInt(n, 16)))
    .replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'").replace(/&amp;/g, '&');
}

// GitHub's anchor rule, so a link written for github.com lands here too:
// lower-case, drop everything but letters, digits, spaces, hyphens and
// underscores, then turn each space into a hyphen (without collapsing runs).
function slugify(text: string): string {
  return text.trim().toLowerCase().replace(/[^\p{L}\p{N}\s_-]/gu, '').replace(/\s/g, '-');
}

// Per-render state for the heading renderer. Parsing is synchronous, so a
// module-level collector reset before each parse is safe.
let headings: DocHeading[] = [];
let slugCounts = new Map<string, number>();
// Per-render rich-blocks flag (see MarkdownDocumentProps.richBlocks) and the
// raw HTML fences it collects, indexed exactly as chat collects them: the
// fence body rides here, never through DOMPurify, and a placeholder div
// carries its index into the sanitized fragment.
let richBlocksOn = false;
let richHtmlBlocks: string[] = [];

// Base64 over UTF-8 bytes (chunked, surrogate-safe) — the same codec chat
// uses for its srcdoc blocks (markdown-content.tsx), so a fence body
// survives the round trip byte-for-byte.
function encodeRichHtml(html: string): string {
  const bytes = new TextEncoder().encode(html);
  let bin = '';
  const CHUNK = 0x8000;
  for (let i = 0; i < bytes.length; i += CHUNK) {
    bin += String.fromCharCode.apply(null, bytes.subarray(i, i + CHUNK) as unknown as number[]);
  }
  return btoa(bin);
}

function decodeRichHtml(encoded: string): string {
  const bin = atob(encoded);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return new TextDecoder().decode(bytes);
}

function uniqueSlug(text: string): string {
  const base = slugify(text) || 'section';
  const n = slugCounts.get(base) ?? 0;
  slugCounts.set(base, n + 1);
  return n === 0 ? base : `${base}-${n}`;
}

function renderMath(tex: string, displayMode: boolean): string {
  try {
    return katex.renderToString(tex, { displayMode, throwOnError: false, output: 'html' });
  } catch {
    return `<code>${escapeHtml(tex)}</code>`;
  }
}

const md = new Marked({ gfm: true, breaks: false });

md.use({
  extensions: [
    {
      name: 'blockMath',
      level: 'block',
      start(src: string) { return src.indexOf('$$'); },
      tokenizer(src: string) {
        const m = /^\$\$([\s\S]+?)\$\$/.exec(src);
        if (m) return { type: 'blockMath', raw: m[0], text: m[1].trim() };
      },
      renderer(token) {
        return `<div class="math-block">${renderMath(String(token.text), true)}</div>\n`;
      },
    },
    {
      // Same rule as chat (markdown-content.tsx), and for the same reason:
      // documents quote prices too. The opening $ must hug its first
      // character, the closing $ its last, and no digit may follow — so
      // "costs $5 and $10" stays prose.
      name: 'inlineMath',
      level: 'inline',
      start(src: string) { return src.indexOf('$'); },
      tokenizer(src: string) {
        const m = /^\$(?=\S)((?:\\\$|[^$\n])+?)(?<=\S)\$(?!\d)/.exec(src);
        if (m) return { type: 'inlineMath', raw: m[0], text: m[1] };
      },
      renderer(token) {
        return renderMath(String(token.text), false);
      },
    },
  ],
  renderer: {
    heading(this: { parser: any }, { tokens, depth }: Tokens.Heading) {
      const html = this.parser.parseInline(tokens);
      const text = decodeEntities(this.parser.parseInline(tokens, this.parser.textRenderer)).trim();
      const id = uniqueSlug(text);
      headings.push({ id, text, level: depth });
      return `<h${depth} id="md-${id}">${html}</h${depth}>\n`;
    },
    codespan({ text }: Tokens.Codespan) {
      // Inline code gets chat's shape tokenizer (lib/inline-code.ts), so a
      // backticked path or identifier reads the same in a document as in
      // chat; the .ic-* inks are shared in styles/index.css.
      return `<code>${highlightInlineCode(text)}</code>`;
    },
    code({ text, lang }: Tokens.Code) {
      const language = (lang || '').trim().split(/\s+/)[0].toLowerCase();
      if (language === 'mermaid') return `<pre class="mermaid">${escapeHtml(text)}</pre>\n`;
      if (language === 'math') return `<div class="math-block">${renderMath(text, true)}</div>\n`;
      // Rich fences (the Wiki only): same placeholder shapes chat produces,
      // so the post-render pass below can draw them identically. Without the
      // flag they fall through to highlighted code, as in any README.
      if (richBlocksOn && language === 'plotly') return `<div class="plotly-chart" style="min-height:300px">${escapeHtml(text)}</div>\n`;
      if (richBlocksOn && language === 'rough') return `<div class="rough-diagram" style="min-height:200px">${escapeHtml(text)}</div>\n`;
      if (richBlocksOn && language === 'html') {
        const idx = richHtmlBlocks.length;
        richHtmlBlocks.push(encodeRichHtml(text));
        return `<div class="html-render" data-srcdoc-idx="${idx}"></div>\n`;
      }
      const grammar = hljsLanguage(language);
      let body = escapeHtml(text);
      if (grammar && text.length <= MAX_HIGHLIGHT) {
        try { body = hljs.highlight(text, { language: grammar }).value; } catch { /* keep plain */ }
      }
      const cls = language ? `hljs language-${escapeHtml(language)}` : 'hljs';
      return `<pre><code class="${cls}">${body}</code></pre>\n`;
    },
    table(this: { parser: any }, token: Tokens.Table) {
      // Wrapped so a wide table scrolls inside the page column instead of
      // pushing the whole document sideways.
      const cell = (c: Tokens.TableCell, tag: 'th' | 'td') => {
        const align = c.align ? ` align="${c.align}"` : '';
        return `<${tag}${align}>${this.parser.parseInline(c.tokens)}</${tag}>`;
      };
      const head = `<tr>${token.header.map((c) => cell(c, 'th')).join('')}</tr>`;
      const body = token.rows.map((row) => `<tr>${row.map((c) => cell(c, 'td')).join('')}</tr>`).join('');
      return `<div class="md-table"><table><thead>${head}</thead>${body ? `<tbody>${body}</tbody>` : ''}</table></div>\n`;
    },
  },
});

function mermaidTheme(): 'default' | 'dark' {
  const t = document.documentElement.dataset.theme;
  if (t === 'light') return 'default';
  if (t === 'dark') return 'dark';
  return window.matchMedia('(prefers-color-scheme: light)').matches ? 'default' : 'dark';
}

mermaid.initialize({ startOnLoad: false, theme: mermaidTheme(), securityLevel: 'antiscript' });

// ---------------------------------------------------------------------------
// Front matter
// ---------------------------------------------------------------------------

const FRONT_MATTER = /^---\r?\n([\s\S]*?)\r?\n(?:---|\.\.\.)\r?\n?/;

/** Splits YAML front matter off the top of a document and renders it as a table. */
function frontMatter(src: string): { html: string; body: string } {
  const m = FRONT_MATTER.exec(src);
  if (!m) return { html: '', body: src };

  // Only the flat `key: value` shape (plus `- item` lists under a key) is laid
  // out as a table; anything richer is shown verbatim rather than half-parsed.
  const rows: { key: string; value: string[] }[] = [];
  let flat = true;
  for (const line of m[1].split(/\r?\n/)) {
    if (!line.trim() || line.trim().startsWith('#')) continue;
    const kv = /^([A-Za-z0-9_.-][\w .-]*?):\s*(.*)$/.exec(line);
    const item = /^\s+-\s+(.*)$/.exec(line);
    if (kv && !line.startsWith(' ')) {
      rows.push({ key: kv[1], value: kv[2] ? [kv[2]] : [] });
    } else if (item && rows.length) {
      rows[rows.length - 1].value.push(item[1]);
    } else {
      flat = false;
      break;
    }
  }

  const unquote = (v: string) => v.replace(/^(['"])(.*)\1$/, '$2');
  const html = flat && rows.length
    ? `<div class="md-front">${rows.map((r) =>
        `<div class="md-front-row"><div class="md-front-key">${escapeHtml(r.key)}</div>` +
        `<div class="md-front-val">${escapeHtml(r.value.map(unquote).join(', ')) || '&nbsp;'}</div></div>`).join('')}</div>`
    : `<pre><code class="hljs language-yaml">${escapeHtml(m[1])}</code></pre>`;
  return { html, body: src.slice(m[0].length) };
}

// ---------------------------------------------------------------------------
// References
// ---------------------------------------------------------------------------

const IMAGE_EXT = /\.(png|jpe?g|gif|webp|avif|svg|ico|bmp)$/i;

function dirname(p: string): string {
  const i = p.lastIndexOf('/');
  return i > 0 ? p.slice(0, i) : '/';
}

function normalize(p: string): string {
  const out: string[] = [];
  for (const seg of p.split('/')) {
    if (!seg || seg === '.') continue;
    if (seg === '..') out.pop();
    else out.push(seg);
  }
  return '/' + out.join('/');
}

type Ref =
  | { kind: 'external' }
  | { kind: 'anchor'; anchor: string }
  | { kind: 'file'; path: string; anchor?: string };

function resolveRef(href: string, fileDir: string, root: string): Ref {
  if (href.startsWith('#')) return { kind: 'anchor', anchor: safeDecode(href.slice(1)) };
  if (/^[a-z][a-z0-9+.-]*:/i.test(href) || href.startsWith('//')) return { kind: 'external' };
  const [pathPart, ...frag] = href.split('#');
  const clean = safeDecode(pathPart.split('?')[0]);
  const anchor = frag.length ? safeDecode(frag.join('#')) : undefined;
  if (!clean) return anchor ? { kind: 'anchor', anchor } : { kind: 'external' };
  const path = normalize(clean.startsWith('/') ? `${root}/${clean}` : `${fileDir}/${clean}`);
  return { kind: 'file', path, anchor };
}

function safeDecode(s: string): string {
  try { return decodeURIComponent(s); } catch { return s; }
}

// ---------------------------------------------------------------------------
// Sanitizing — a private DOMPurify instance, so these hooks never reach chat
// ---------------------------------------------------------------------------

const purify = DOMPurify(window);
let refContext: { fileDir: string; root: string; assetURL: (p: string) => string } | null = null;

purify.addHook('afterSanitizeAttributes', (node) => {
  const ctx = refContext;
  if (!ctx) return;
  const el = node as Element;
  if (el.tagName === 'IMG') {
    const src = el.getAttribute('src');
    if (src) {
      const ref = resolveRef(src, ctx.fileDir, ctx.root);
      if (ref.kind === 'file') el.setAttribute('src', ctx.assetURL(ref.path));
    }
    el.setAttribute('loading', 'lazy');
    el.setAttribute('decoding', 'async');
  } else if (el.tagName === 'SOURCE') {
    // <picture> sources (GitHub's light/dark logo idiom). One URL per srcset
    // is the case worth handling; descriptors are kept as written.
    const srcset = el.getAttribute('srcset');
    if (srcset && !srcset.includes(',')) {
      const [url, ...desc] = srcset.trim().split(/\s+/);
      const ref = resolveRef(url, ctx.fileDir, ctx.root);
      if (ref.kind === 'file') el.setAttribute('srcset', [ctx.assetURL(ref.path), ...desc].join(' '));
    }
  } else if (el.tagName === 'A') {
    const href = el.getAttribute('href');
    if (!href) return;
    const ref = resolveRef(href, ctx.fileDir, ctx.root);
    if (ref.kind === 'external') {
      el.setAttribute('target', '_blank');
      el.setAttribute('rel', 'noopener noreferrer');
    } else if (ref.kind === 'anchor') {
      el.setAttribute('data-md-anchor', ref.anchor);
    } else if (IMAGE_EXT.test(ref.path)) {
      // A link to an image opens the image, not a "binary file" notice.
      el.setAttribute('href', ctx.assetURL(ref.path));
      el.setAttribute('target', '_blank');
      el.setAttribute('rel', 'noopener noreferrer');
    } else {
      el.setAttribute('data-md-file', ref.path);
      if (ref.anchor) el.setAttribute('data-md-anchor', ref.anchor);
      el.setAttribute('title', el.getAttribute('title') || 'Open in viewer');
    }
  }
});

// ---------------------------------------------------------------------------
// Post-processing
// ---------------------------------------------------------------------------

const ALERTS: Record<string, { label: string; icon: string }> = {
  note: { label: 'Note', icon: 'M11.25 11.25l.041-.02a.75.75 0 011.063.852l-.708 2.836a.75.75 0 001.063.853l.041-.021M21 12a9 9 0 11-18 0 9 9 0 0118 0zm-9-3.75h.008v.008H12V8.25z' },
  tip: { label: 'Tip', icon: 'M12 18v-5.25m0 0a6.01 6.01 0 001.5-.189m-1.5.189a6.01 6.01 0 01-1.5-.189m3.75 7.478a12.06 12.06 0 01-4.5 0m3.75 2.383a14.406 14.406 0 01-3 0M14.25 18v-.192c0-.983.658-1.823 1.508-2.316a7.5 7.5 0 10-7.517 0c.85.493 1.509 1.333 1.509 2.316V18' },
  important: { label: 'Important', icon: 'M7.5 8.25h9m-9 3H12m-9.75 1.51c0 1.6 1.123 2.994 2.707 3.227 1.129.166 2.27.293 3.423.379.35.026.67.21.865.501L12 21l2.755-4.133a1.14 1.14 0 01.865-.501 48.172 48.172 0 003.423-.379c1.584-.233 2.707-1.626 2.707-3.228V6.741c0-1.602-1.123-2.995-2.707-3.228A48.394 48.394 0 0012 3c-2.392 0-4.744.175-7.043.513C3.373 3.746 2.25 5.14 2.25 6.741v6.018z' },
  warning: { label: 'Warning', icon: 'M12 9v3.75m-9.303 3.376c-.866 1.5.217 3.374 1.948 3.374h14.71c1.73 0 2.813-1.874 1.948-3.374L13.949 3.378c-.866-1.5-3.032-1.5-3.898 0L2.697 16.126zM12 15.75h.007v.008H12v-.008z' },
  caution: { label: 'Caution', icon: 'M12 9v3.75m9-.75a9 9 0 11-18 0 9 9 0 0118 0zm-9 3.75h.008v.008H12v-.008z' },
};

const SVG_NS = 'http://www.w3.org/2000/svg';

function alertIcon(d: string): SVGSVGElement {
  const svg = document.createElementNS(SVG_NS, 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '1.8');
  svg.setAttribute('width', '15');
  svg.setAttribute('height', '15');
  const path = document.createElementNS(SVG_NS, 'path');
  path.setAttribute('stroke-linecap', 'round');
  path.setAttribute('stroke-linejoin', 'round');
  path.setAttribute('d', d);
  svg.appendChild(path);
  return svg;
}

/** Turns GitHub's `> [!NOTE]` blockquotes into titled alerts. */
function decorateAlerts(root: DocumentFragment) {
  root.querySelectorAll('blockquote').forEach((bq) => {
    const p = bq.firstElementChild;
    if (!p || p.tagName !== 'P') return;
    const first = p.firstChild;
    if (!first || first.nodeType !== Node.TEXT_NODE) return;
    const m = /^\s*\[!(note|tip|important|warning|caution)\]\s*/i.exec(first.textContent ?? '');
    if (!m) return;
    const kind = m[1].toLowerCase();
    first.textContent = (first.textContent ?? '').slice(m[0].length);
    if (!p.textContent?.trim() && !p.querySelector('img')) p.remove();

    const box = document.createElement('div');
    box.className = `md-alert md-alert-${kind}`;
    const title = document.createElement('p');
    title.className = 'md-alert-title';
    title.append(alertIcon(ALERTS[kind].icon), ALERTS[kind].label);
    box.append(title, ...Array.from(bq.childNodes));
    bq.replaceWith(box);
  });
}

/** Gives each fenced block the chat's language chip and copy button. */
function decorateCodeBlocks(root: DocumentFragment) {
  root.querySelectorAll('pre').forEach((pre) => {
    const code = pre.querySelector('code');
    if (!code) return;
    const wrap = document.createElement('div');
    wrap.className = 'code-block';
    pre.replaceWith(wrap);
    wrap.appendChild(pre);

    const bar = document.createElement('div');
    bar.className = 'code-block-bar';
    const lang = Array.from(code.classList).find((c) => c.startsWith('language-'))?.slice(9) ?? '';
    if (lang && lang !== 'plaintext') {
      const chip = document.createElement('span');
      chip.className = 'code-block-lang';
      chip.textContent = lang;
      bar.appendChild(chip);
    }
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'code-block-copy';
    btn.textContent = 'Copy';
    btn.setAttribute('aria-label', 'Copy code');
    bar.appendChild(btn);
    wrap.appendChild(bar);
  });
}

function renderDocument(text: string, path: string, root: string, assetURL: (p: string) => string, richBlocks = false) {
  headings = [];
  slugCounts = new Map();
  richBlocksOn = richBlocks;
  richHtmlBlocks = [];
  const { html: front, body } = frontMatter(text);
  const html = front + (md.parse(body, { async: false }) as string);
  const htmlBlocks = richHtmlBlocks.slice();

  refContext = { fileDir: dirname(path), root, assetURL };
  let fragment: DocumentFragment;
  try {
    fragment = purify.sanitize(html, {
      USE_PROFILES: { html: true, svg: true },
      ADD_ATTR: ['target', 'style', 'data-srcdoc-idx'],
      RETURN_DOM_FRAGMENT: true,
    });
  } finally {
    refContext = null;
  }
  decorateAlerts(fragment);
  decorateCodeBlocks(fragment);
  return { fragment, headings: headings.slice(), htmlBlocks };
}

// ---------------------------------------------------------------------------
// Component
// ---------------------------------------------------------------------------

/**
 * Scrolls a rendered heading to the top of its pane and briefly marks it.
 * Returns false when there is no such heading or nothing to scroll yet.
 */
export function revealHeading(article: HTMLElement, id: string, smooth = true): boolean {
  const el = article.querySelector<HTMLElement>(`[id="md-${CSS.escape(id)}"]`)
    ?? article.querySelector<HTMLElement>(`[id="md-${CSS.escape(id.toLowerCase())}"]`);
  const sc = el && scrollParent(article);
  if (!el || !sc) return false;
  revealWithin(sc, el, { block: 'start', margin: 16, smooth });
  el.classList.remove('md-flash');
  void el.offsetWidth;
  el.classList.add('md-flash');
  return true;
}

export default function MarkdownDocument(props: MarkdownDocumentProps) {
  let article!: HTMLElement;
  let copyTimer: ReturnType<typeof setTimeout> | undefined;
  // Window listeners for the latest render's HTML iframes, and the Plotly
  // hosts to purge — both rebuilt per render, detached before the DOM is
  // replaced and on teardown, exactly as chat (markdown-content.tsx) does.
  const detachFrameListeners: Array<() => void> = [];
  const plotHosts: HTMLElement[] = [];
  const teardownRich = () => {
    for (const detach of detachFrameListeners.splice(0)) detach();
    for (const el of plotHosts.splice(0)) {
      try { plotlyModule?.purge(el); } catch { /* already discarded */ }
    }
  };
  onCleanup(() => { clearTimeout(copyTimer); teardownRich(); });

  createEffect(on(
    () => [props.text, props.path, props.root] as const,
    ([text, path, root]) => {
      teardownRich();
      let outline: DocHeading[] = [];
      let htmlBlocks: string[] = [];
      try {
        const rendered = renderDocument(text, path, root, props.assetURL, props.richBlocks);
        outline = rendered.headings;
        htmlBlocks = rendered.htmlBlocks;
        article.replaceChildren(rendered.fragment);
      } catch (err) {
        // A document the renderer chokes on still gets read, as plain text.
        console.error('markdown preview failed:', err);
        const note = document.createElement('p');
        note.className = 'md-img-missing';
        note.textContent = "Couldn't render this document — showing it as plain text.";
        const pre = document.createElement('pre');
        pre.textContent = text;
        article.replaceChildren(note, pre);
      }

      const diagrams = article.querySelectorAll<HTMLElement>('.mermaid');
      if (diagrams.length) {
        mermaid.initialize({ startOnLoad: false, theme: mermaidTheme(), securityLevel: 'antiscript' });
        requestAnimationFrame(() => {
          mermaid.run({ nodes: diagrams }).catch((err: unknown) => {
            const message = err instanceof Error ? err.message : String(err);
            diagrams.forEach((node) => {
              if (node.querySelector('svg')) return;
              node.textContent = 'Invalid Mermaid diagram: ' + message;
            });
          });
        });
      }
      // Rich blocks (richBlocks only): draw Plotly charts, Rough diagrams
      // and sandboxed HTML iframes the way chat draws them
      // (markdown-content.tsx). A document has no streaming, so a malformed
      // spec is shown as invalid immediately rather than left to re-render.
      if (props.richBlocks) {
        const plotIsLight = document.documentElement?.dataset?.theme === 'light' ||
          (!document.documentElement?.dataset?.theme && window.matchMedia?.('(prefers-color-scheme: light)').matches);
        article.querySelectorAll<HTMLElement>('.plotly-chart').forEach((el) => {
          let spec: unknown;
          try { spec = JSON.parse(el.textContent || '{}'); } catch {
            el.textContent = 'Invalid Plotly spec';
            return;
          }
          if (typeof spec !== 'object' || spec === null || Array.isArray(spec) || !Array.isArray((spec as { data?: unknown }).data)) {
            el.textContent = 'Invalid Plotly spec';
            return;
          }
          const s = spec as { data: unknown[]; layout?: Record<string, unknown> };
          const layout = {
            paper_bgcolor: 'rgba(0,0,0,0)',
            plot_bgcolor: 'rgba(0,0,0,0)',
            font: { color: plotIsLight ? '#1a1a1e' : '#ededef' },
            ...(s.layout ?? {}),
          } as Record<string, unknown>;
          el.textContent = '';
          plotHosts.push(el);
          void loadPlotly()
            .then((m) => m.default.react(el, s.data, layout, { responsive: true, displayModeBar: false }))
            .catch(() => { el.textContent = 'Invalid Plotly spec'; });
          if (window.ResizeObserver) {
            const ro = new ResizeObserver(() => {
              try { plotlyModule?.Plots.resize(el); } catch { /* not plotted yet */ }
            });
            ro.observe(el);
            detachFrameListeners.push(() => ro.disconnect());
          }
        });
        article.querySelectorAll<HTMLElement>('.rough-diagram').forEach((el) => {
          try {
            const spec = JSON.parse(el.textContent || '{}') as RoughSpec;
            el.textContent = '';
            renderRoughDiagram(el, spec);
          } catch {
            el.textContent = 'Invalid Rough diagram spec';
          }
        });
        article.querySelectorAll<HTMLElement>('.html-render').forEach((el) => {
          const idx = parseInt(el.getAttribute('data-srcdoc-idx') || '-1', 10);
          if (idx < 0 || idx >= htmlBlocks.length) {
            el.textContent = 'Invalid HTML block';
            return;
          }
          const rawHtml = decodeRichHtml(htmlBlocks[idx]);
          const iframe = document.createElement('iframe');
          iframe.style.cssText = 'width:100%;border:none;overflow:hidden;background:transparent;';
          iframe.sandbox.add('allow-scripts');
          const htmlIsLight = document.documentElement?.dataset?.theme === 'light' ||
            (!document.documentElement?.dataset?.theme && window.matchMedia?.('(prefers-color-scheme: light)').matches);
          const htmlScheme = htmlIsLight ? 'light' : 'dark';
          const htmlFg = htmlIsLight ? '#1a1a1e' : '#ededef';
          const htmlLink = htmlIsLight ? '#0b57d0' : (getComputedStyle(document.documentElement).getPropertyValue('--link').trim() || '#ffb38a');
          const htmlBorder = htmlIsLight ? '#d5d5da' : '#2a2a30';
          const htmlThBg = htmlIsLight ? 'rgba(0, 0, 0, 0.04)' : 'rgba(255, 255, 255, 0.05)';
          const frameDoc = `<!DOCTYPE html><html style="color-scheme:${htmlScheme};"><head><meta charset="utf-8"><style>
body { margin: 0; padding: 0; background: transparent; color: ${htmlFg}; font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; color-scheme: ${htmlScheme}; }
a { color: ${htmlLink}; }
table { border-collapse: collapse; margin: 0.75em 0; }
th, td { border: 1px solid ${htmlBorder}; padding: 6px 12px; text-align: left; }
th { background: ${htmlThBg}; }
img { max-width: 100%; height: auto; }
</style></head><body>${rawHtml}<script>
(function () {
  function post() {
    var h = Math.max(
      document.body ? document.body.scrollHeight : 0,
      document.documentElement ? document.documentElement.scrollHeight : 0
    );
    parent.postMessage({ type: 'ogcode-html-height', height: h }, '*');
  }
  window.addEventListener('load', function () { post(); setTimeout(post, 200); setTimeout(post, 1000); });
  if (window.ResizeObserver) { new ResizeObserver(post).observe(document.documentElement); }
})();
</script></body></html>`;
          const onFrameMessage = (e: MessageEvent) => {
            if (e.source !== iframe.contentWindow) return;
            // Sandboxed without allow-same-origin: the frame posts from an
            // opaque origin, nested frames included — require it before
            // trusting a height (same guard as chat).
            if (e.origin !== 'null' && e.origin !== '') return;
            const d = e.data as { type?: string; height?: number } | null;
            if (d?.type !== 'ogcode-html-height' || typeof d.height !== 'number' || d.height <= 0) return;
            iframe.style.height = `${Math.min(d.height, 4000)}px`;
          };
          window.addEventListener('message', onFrameMessage);
          detachFrameListeners.push(() => window.removeEventListener('message', onFrameMessage));
          iframe.srcdoc = frameDoc;
          el.textContent = '';
          el.appendChild(iframe);
        });
      }
      props.onRendered?.(article, outline);
      // Straight away when the pane is already laid out; a frame later when
      // this render is what gives it something to scroll.
      const anchor = props.anchor;
      if (anchor && !revealHeading(article, anchor, false)) {
        requestAnimationFrame(() => revealHeading(article, anchor, false));
      }
    },
  ));

  const onClick = (e: MouseEvent) => {
    const target = e.target as HTMLElement;

    const copy = target.closest<HTMLButtonElement>('.code-block-copy');
    if (copy) {
      const code = copy.closest('.code-block')?.querySelector('code');
      navigator.clipboard.writeText(code?.textContent ?? '').then(() => {
        copy.textContent = 'Copied';
        copy.classList.add('is-copied');
        clearTimeout(copyTimer);
        copyTimer = setTimeout(() => {
          copy.textContent = 'Copy';
          copy.classList.remove('is-copied');
        }, 1500);
      }).catch(() => {});
      return;
    }

    const link = target.closest<HTMLAnchorElement>('a');
    if (!link || e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const file = link.getAttribute('data-md-file');
    const anchor = link.getAttribute('data-md-anchor') ?? undefined;
    if (file) {
      e.preventDefault();
      if (file !== props.path) props.onOpenFile(file, anchor);
      else if (anchor) revealHeading(article, anchor);
      else scrollParent(article)?.scrollTo({ top: 0, behavior: 'smooth' });
    } else if (anchor) {
      e.preventDefault();
      revealHeading(article, anchor);
    }
  };

  // A picture that will not load is replaced by a note naming it, so a moved
  // screenshot reads as "Image not found: Architecture" rather than a
  // broken-image glyph.
  const onError = (e: Event) => {
    const img = e.target as HTMLElement;
    if (img.tagName !== 'IMG') return;
    const alt = img.getAttribute('alt')?.trim();
    const note = document.createElement('span');
    note.className = 'md-img-missing';
    note.textContent = alt ? `Image not found: ${alt}` : 'Image not found';
    note.title = img.getAttribute('src') ?? '';
    img.replaceWith(note);
  };

  return (
    <article
      ref={(el) => {
        article = el;
        el.addEventListener('error', onError, true);
      }}
      class="md-doc"
      onClick={onClick}
    />
  );
}
