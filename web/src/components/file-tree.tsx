import { For, Show, createSignal, onCleanup } from 'solid-js';
import { type IndexFile } from '../api/client';

// ---------------------------------------------------------------------------
// Tree model
// ---------------------------------------------------------------------------

export interface TreeNode {
  /** Stable identity: the relative path for folders, the absolute path for files. */
  id: string;
  /** Display label. Collapsed folder chains render as "a/b/c". */
  name: string;
  kind: 'dir' | 'file';
  children: TreeNode[];
  /** Whether this file is already in the index. */
  indexed: boolean;
  fileCount: number;
  /** Indexed files only — count of pages the index holds for this document. */
  pageCount: number;
  /** Count of indexed files within this subtree (folders only). */
  indexedCount: number;
}

interface RawDir {
  name: string;
  path: string;
  dirs: Map<string, RawDir>;
  files: IndexFile[];
}

export function basename(path: string): string {
  return path.split('/').pop() || path;
}

export function fileExt(name: string): string {
  const dot = name.lastIndexOf('.');
  return dot > 0 ? name.slice(dot + 1).toLowerCase() : '';
}

/** Longest common directory prefix across all file paths. */
export function commonPrefix(files: { path: string }[]): string {
  if (files.length === 0) return '';
  const parts = files.map((f) => f.path.split('/').slice(0, -1));
  const minLen = Math.min(...parts.map((p) => p.length));
  let len = 0;
  for (let i = 0; i < minLen; i++) {
    if (parts.every((p) => p[i] === parts[0][i])) len = i + 1;
    else break;
  }
  return parts[0].slice(0, len).join('/');
}

/** Path of a doc relative to the tree root. */
export function relPath(docPath: string, prefix: string): string {
  if (!prefix) return docPath;
  return docPath.startsWith(prefix + '/') ? docPath.slice(prefix.length + 1) : docPath;
}

function toNode(raw: RawDir, isRoot: boolean): TreeNode {
  const dirs = [...raw.dirs.values()]
    .map((d) => toNode(d, false))
    .sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));

  const files: TreeNode[] = raw.files
    .slice()
    .sort((a, b) => basename(a.path).localeCompare(basename(b.path), undefined, { numeric: true }))
    .map((file) => ({
      id: file.path,
      name: basename(file.path),
      kind: 'file' as const,
      children: [],
      indexed: file.indexed,
      fileCount: 1,
      pageCount: file.indexed ? file.pageCount : 0,
      indexedCount: file.indexed ? 1 : 0,
    }));

  let node: TreeNode = {
    id: raw.path,
    name: raw.name,
    kind: 'dir',
    children: [...dirs, ...files],
    indexed: false,
    fileCount: 0,
    pageCount: 0,
    indexedCount: 0,
  };

  // Collapse single-child folder chains the way file browsers do: a folder that
  // holds nothing but one subfolder renders as "parent/child" on one row.
  if (!isRoot && files.length === 0 && dirs.length === 1 && dirs[0].kind === 'dir') {
    node = { ...dirs[0], name: `${raw.name}/${dirs[0].name}` };
  }

  node.fileCount = node.children.reduce((s, c) => s + (c.kind === 'file' ? 1 : c.fileCount), 0);
  node.pageCount = node.children.reduce((s, c) => s + c.pageCount, 0);
  node.indexedCount = node.children.reduce((s, c) => s + (c.kind === 'file' ? (c.indexed ? 1 : 0) : c.indexedCount), 0);
  return node;
}

/** Build a nested folder tree from a flat file list, rooted at their common prefix. */
export function buildTree(files: IndexFile[]): { root: TreeNode; prefix: string } {
  const prefix = commonPrefix(files);
  const root: RawDir = { name: '', path: '', dirs: new Map(), files: [] };

  for (const file of files) {
    const dir = file.path.split('/').slice(0, -1).join('/');
    const rel = dir === prefix ? '' : dir.startsWith(prefix + '/') ? dir.slice(prefix.length + 1) : dir;
    const segs = rel ? rel.split('/') : [];
    let cur = root;
    for (const seg of segs) {
      let next = cur.dirs.get(seg);
      if (!next) {
        next = { name: seg, path: cur.path ? `${cur.path}/${seg}` : seg, dirs: new Map(), files: [] };
        cur.dirs.set(seg, next);
      }
      cur = next;
    }
    cur.files.push(file);
  }

  return { root: toNode(root, true), prefix };
}

export interface FlatRow {
  node: TreeNode;
  depth: number;
}

/** Depth-first walk of the rows currently visible under the expansion state. */
export function flattenTree(root: TreeNode, isExpanded: (id: string) => boolean): FlatRow[] {
  const out: FlatRow[] = [];
  const walk = (nodes: TreeNode[], depth: number) => {
    for (const n of nodes) {
      out.push({ node: n, depth });
      if (n.kind === 'dir' && isExpanded(n.id)) walk(n.children, depth + 1);
    }
  };
  walk(root.children, 0);
  return out;
}

export function allDirIds(root: TreeNode): Set<string> {
  const ids = new Set<string>();
  const walk = (nodes: TreeNode[]) => {
    for (const n of nodes) {
      if (n.kind !== 'dir') continue;
      ids.add(n.id);
      walk(n.children);
    }
  };
  walk(root.children);
  return ids;
}

/**
 * Open folders breadth-first until roughly `budget` rows are on screen, so a
 * small project lands fully expanded and a large one stays scannable.
 */
export function defaultExpanded(root: TreeNode, budget = 50): Set<string> {
  const open = new Set<string>();
  let visible = root.children.length;
  const queue = root.children.filter((n) => n.kind === 'dir');
  while (queue.length) {
    const n = queue.shift()!;
    if (visible + n.children.length > budget) break;
    visible += n.children.length;
    open.add(n.id);
    for (const c of n.children) if (c.kind === 'dir') queue.push(c);
  }
  return open;
}

// ---------------------------------------------------------------------------
// Language colors
// ---------------------------------------------------------------------------

const LANG_COLORS: Record<string, string> = {
  go: '#00add8',
  ts: '#6cb6ff',
  tsx: '#6cb6ff',
  js: '#f7df1e',
  jsx: '#f7df1e',
  py: '#3fa66c',
  rs: '#e07b53',
  java: '#e76f00',
  kt: '#a97bff',
  swift: '#f05138',
  c: '#7f9fbf',
  h: '#7f9fbf',
  cpp: '#9c72c9',
  cs: '#a78bfa',
  rb: '#f47067',
  php: '#7b7fb5',
  dart: '#0f9d99',
  sh: '#89e051',
  sql: '#c084fc',
  css: '#38bdf8',
  scss: '#e0559a',
  html: '#f69d50',
  json: '#cbd5e1',
  yaml: '#e0b34d',
  yml: '#e0b34d',
  toml: '#a6a29a',
  md: '#94a3b8',
  mdx: '#94a3b8',
  txt: '#8b8b95',
  pdf: '#ef4444',
  docx: '#6cb6ff',
  doc: '#6cb6ff',
  xlsx: '#22c55e',
  csv: '#22c55e',
  png: '#f472b6',
  jpg: '#f472b6',
  svg: '#fbbf24',
};

// Light-mode counterparts: the dark map above was brightened for dark
// surfaces (ts #6cb6ff = 2.03:1 on #f8f8fa), so on light surfaces every
// vivid chip fell under the 3:1 non-text floor — js #f7df1e was 1.27:1,
// effectively invisible beside its file name. Each light value is the same
// hue deepened to clear 3.1:1 on --bg-base #f8f8fa (the palest surface a
// chip can sit on); swift/cpp/php/scss/txt/pdf/fallback already cleared
// and keep their dark values.
const LANG_COLORS_LIGHT: Record<string, string> = {
  go: '#0284c7',
  ts: '#1d4ed8',
  tsx: '#1d4ed8',
  js: '#a16207',
  jsx: '#a16207',
  py: '#15803d',
  rs: '#c2410c',
  java: '#9a3412',
  kt: '#7c3aed',
  c: '#527ca3',
  h: '#527ca3',
  cs: '#6d28d9',
  rb: '#dc2626',
  dart: '#0f766e',
  sh: '#4d7c0f',
  sql: '#9333ea',
  css: '#0369a1',
  html: '#d1530a',
  json: '#64748b',
  yaml: '#92700c',
  yml: '#92700c',
  toml: '#78716c',
  md: '#475569',
  mdx: '#475569',
  docx: '#2563eb',
  doc: '#2563eb',
  xlsx: '#16a34a',
  csv: '#16a34a',
  png: '#db2777',
  jpg: '#db2777',
  svg: '#b45309',
};

function isLightTheme(): boolean {
  return typeof document !== 'undefined' && document.documentElement.dataset.theme === 'light';
}

export function langColor(ext: string): string {
  if (isLightTheme()) return LANG_COLORS_LIGHT[ext] || LANG_COLORS[ext] || '#8a8a93';
  return LANG_COLORS[ext] || '#8a8a93';
}

// Reactive light/dark flag for chip consumers: the theme flips at runtime
// (settings Appearance, server-global), so a row rendered in dark must
// repaint its chip when the mode changes without remounting the tree.
function createLightSignal(): () => boolean {
  const [light, setLight] = createSignal(isLightTheme());
  if (typeof document !== 'undefined') {
    const obs = new MutationObserver(() => setLight(isLightTheme()));
    obs.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
    onCleanup(() => obs.disconnect());
  }
  return light;
}

/** Translucent version of a hex color, for chips and bars. */
export function tint(hex: string, alpha: number): string {
  const h = hex.replace('#', '');
  const r = parseInt(h.slice(0, 2), 16);
  const g = parseInt(h.slice(2, 4), 16);
  const b = parseInt(h.slice(4, 6), 16);
  return `rgba(${r}, ${g}, ${b}, ${alpha})`;
}

// ---------------------------------------------------------------------------
// Row rendering
// ---------------------------------------------------------------------------

function FolderGlyph(props: { open: boolean }) {
  return (
    <Show
      when={props.open}
      fallback={
        <svg class="w-[13px] h-[13px] shrink-0 text-[color:var(--text-muted)]" viewBox="0 0 16 16" fill="currentColor">
          <path d="M1.75 2.5A1.75 1.75 0 000 4.25v7.5C0 12.716.784 13.5 1.75 13.5h12.5A1.75 1.75 0 0016 11.75v-6A1.75 1.75 0 0014.25 4H7.81l-1.2-1.2a1.75 1.75 0 00-1.238-.513H1.75z" />
        </svg>
      }
    >
      <svg class="w-[13px] h-[13px] shrink-0 text-[color:var(--text-secondary)]" viewBox="0 0 16 16" fill="currentColor">
        <path d="M1.75 2.5h3.622c.464 0 .909.184 1.237.513L7.81 4.22h4.44c.966 0 1.75.784 1.75 1.75v.53H4.6a1.75 1.75 0 00-1.68 1.257L1.2 13.5A1.75 1.75 0 010 11.75v-7.5C0 3.284.784 2.5 1.75 2.5z" />
        <path d="M4.6 7.75h10.4a1 1 0 01.958 1.288l-1.2 4A1.75 1.75 0 0113.07 14.3H2.4a1 1 0 01-.958-1.288l1.482-4.95A1 1 0 014.6 7.75z" />
      </svg>
    </Show>
  );
}

function FileGlyph(props: { ext: string }) {
  const light = createLightSignal();
  const color = () => {
    light();
    return langColor(props.ext);
  };
  return (
    <svg class="w-[13px] h-[13px] shrink-0" viewBox="0 0 16 16" fill="none" style={{ color: color() }}>
      <path
        d="M9.5 1.5H4.25A1.75 1.75 0 002.5 3.25v9.5c0 .966.784 1.75 1.75 1.75h7.5a1.75 1.75 0 001.75-1.75V5.5L9.5 1.5z"
        fill={tint(color(), 0.16)}
        stroke="currentColor"
        stroke-width="1.2"
        stroke-linejoin="round"
      />
      <path d="M9.25 1.75V5.25h3.5" stroke="currentColor" stroke-width="1.2" stroke-linejoin="round" />
    </svg>
  );
}

/** Case-insensitive match highlighting for the filter query. */
function Highlight(props: { text: string; query: string }) {
  const parts = () => {
    const q = props.query.trim().toLowerCase();
    if (!q) return [{ text: props.text, hit: false }];
    const out: { text: string; hit: boolean }[] = [];
    const lower = props.text.toLowerCase();
    let i = 0;
    while (i < props.text.length) {
      const at = lower.indexOf(q, i);
      if (at < 0) {
        out.push({ text: props.text.slice(i), hit: false });
        break;
      }
      if (at > i) out.push({ text: props.text.slice(i, at), hit: false });
      out.push({ text: props.text.slice(at, at + q.length), hit: true });
      i = at + q.length;
    }
    return out;
  };
  return (
    <For each={parts()}>
      {(p) => (
        <Show when={p.hit} fallback={<>{p.text}</>}>
          <mark class="tree-mark">{p.text}</mark>
        </Show>
      )}
    </For>
  );
}

export const ROW_HEIGHT = 26;
const INDENT = 14;

export interface TreeRowProps {
  node: TreeNode;
  depth: number;
  expanded: boolean;
  selected: boolean;
  query: string;
  onToggle: (id: string) => void;
  onSelect: (node: TreeNode) => void;
  attach?: (el: HTMLDivElement) => void;
}

/**
 * One row of the index tree. Status marks the exceptions: once a project is
 * indexed, "indexed" is every row, so a check on each said nothing and buried
 * the one file that was not. A file the index does not hold yet carries a ring,
 * and so does every folder above it, next to the folder's file count.
 */
export function TreeRow(props: TreeRowProps) {
  const light = createLightSignal();
  const isDir = () => props.node.kind === 'dir';
  const ext = () => (isDir() ? '' : fileExt(props.node.name));
  const pending = () => props.node.fileCount - props.node.indexedCount;

  return (
    <div
      ref={(el) => props.attach?.(el)}
      role="treeitem"
      aria-level={props.depth + 1}
      aria-selected={props.selected ? "true" : "false"}
      aria-expanded={isDir() ? props.expanded : undefined}
      onClick={() => {
        props.onSelect(props.node);
        if (isDir()) props.onToggle(props.node.id);
      }}
      class="group relative flex items-center gap-1.5 pr-2.5 cursor-pointer select-none pointer-coarse:min-h-9"
      classList={{
        'tree-row-selected': props.selected,
        'hover:bg-[color:var(--bg-elevated)]': !props.selected,
      }}
      style={{ height: `${ROW_HEIGHT}px`, 'padding-left': `${props.depth * INDENT + 6}px` }}
      title={props.node.id}
    >
      {/* Indent guides */}
      <For each={Array.from({ length: props.depth })}>
        {(_, i) => (
          <span
            class="pointer-events-none absolute top-0 bottom-0 w-px bg-[color:var(--border-subtle)]"
            style={{ left: `${i() * INDENT + 13}px` }}
          />
        )}
      </For>

      {/* Disclosure */}
      <span class="w-3.5 shrink-0 flex items-center justify-center">
        <Show when={isDir()}>
          <svg
            class="w-2.5 h-2.5 text-[color:var(--text-muted)] group-hover:text-[color:var(--text-secondary)] transition-transform duration-150"
            classList={{ '-rotate-90': !props.expanded }}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="3"
          >
            <path stroke-linecap="round" stroke-linejoin="round" d="M19 9l-7 7-7-7" />
          </svg>
        </Show>
      </span>

      <Show when={isDir()} fallback={<FileGlyph ext={ext()} />}>
        <FolderGlyph open={props.expanded} />
      </Show>

      <span
        class="flex-1 min-w-0 truncate text-ui leading-none"
        classList={{
          'text-[color:var(--text-primary)] font-medium': isDir(),
          'text-[color:var(--text-secondary)] group-hover:text-[color:var(--text-primary)]': !isDir() && !props.selected,
          'text-[color:var(--text-primary)]': !isDir() && props.selected,
        }}
      >
        <Highlight text={props.node.name} query={props.query} />
      </span>

      <Show when={!isDir() && props.node.pageCount > 1}>
        <span
          class="shrink-0 text-[0.5625rem] font-mono px-1 py-px rounded"
          style={{
            color: (() => {
              light();
              return langColor(ext());
            })(),
            background: tint(
              (() => {
                light();
                return langColor(ext());
              })(),
              0.1,
            ),
          }}
          title={`${props.node.pageCount} pages in the index`}
        >
          {props.node.pageCount}p
        </span>
      </Show>

      <Show when={isDir()}>
        <span
          class="shrink-0 flex items-center gap-1.5 text-[0.625rem] tabular-nums text-[color:var(--text-muted)] group-hover:text-[color:var(--text-tertiary)]"
          title={pending() > 0 ? `${pending()} of ${props.node.fileCount} not indexed yet` : `${props.node.fileCount} files, all indexed`}
        >
          <Show when={pending() > 0}>
            <span class="idx-pending-dot" />
          </Show>
          {props.node.fileCount}
        </span>
      </Show>

      <Show when={!isDir() && !props.node.indexed}>
        <span class="shrink-0 w-3 h-3 flex items-center justify-center" title="Not indexed yet">
          <span class="idx-pending-dot" />
        </span>
      </Show>
    </div>
  );
}
