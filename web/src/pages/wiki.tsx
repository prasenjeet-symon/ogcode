import { createSignal, createEffect, createMemo, on, onCleanup, For, Show } from 'solid-js';
import { useNote } from '../context/note';
import { useServer } from '../context/server';
import { listWiki, getWikiFile, docAssetURL, type WikiPage } from '../api/client';
import SessionSidebar from '../components/session-sidebar';
import { DrawerToggle } from '../components/sidebar-shell';
import MarkdownDocument, { revealHeading, type DocHeading } from '../components/markdown-document';
import { createSidebarWidth } from '../lib/sidebar-width';

function formatTime(ts: number): string {
  const d = new Date(ts);
  const now = new Date();
  const diffMs = now.getTime() - d.getTime();
  const diffMin = Math.floor(diffMs / 60000);
  if (diffMin < 1) return 'just now';
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 30) return `${diffDay}d ago`;
  return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' });
}

function readingTime(words: number): string {
  const mins = Math.max(1, Math.round(words / 200));
  return `~${mins} min read`;
}

const BookIcon = (props: { class?: string }) => (
  <svg class={props.class ?? 'w-4 h-4'} fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
    <path stroke-linecap="round" stroke-linejoin="round" d="M17.593 3.322c1.1.128 1.907 1.077 1.907 2.185V21L12 17.25 4.5 21V5.507c0-1.108.806-2.057 1.907-2.185a48.507 48.507 0 0111.186 0z" />
  </svg>
);

function StatusChip(props: { page: WikiPage }) {
  const p = () => props.page;
  return (
    <span class="inline-flex items-center gap-1 shrink-0">
      <Show when={p().status === 'generating'}>
        <span class="inline-flex items-center gap-1 rounded-full px-1.5 py-px text-[10px] font-medium border border-[color:var(--border-subtle)] bg-[color:var(--bg-elevated)] text-[color:var(--warning)]">
          <span class="w-1.5 h-1.5 rounded-full bg-[color:var(--warning)] animate-pulse" />
          Generating
        </span>
      </Show>
      <Show when={p().status === 'error'}>
        <span class="inline-flex items-center rounded-full px-1.5 py-px text-[10px] font-medium border border-[color:var(--border-subtle)] bg-[color:var(--bg-elevated)] text-[color:var(--danger)]">
          Error
        </span>
      </Show>
      <Show when={p().status === 'done' && (p().version ?? 0) > 0}>
        <span class="inline-flex items-center rounded-full px-1.5 py-px text-[10px] font-medium font-mono border border-[color:var(--border-subtle)] bg-[color:var(--bg-elevated)] text-[color:var(--text-tertiary)]">
          v{p().version}
        </span>
      </Show>
      <Show when={p().onDisk}>
        <span
          class="inline-flex items-center gap-1 rounded-full px-1.5 py-px text-[10px] font-medium border border-[color:var(--border-subtle)] bg-[color:var(--bg-elevated)] text-[color:var(--text-tertiary)]"
          title="Markdown file in .ogcode/notes/ without a stored note row"
        >
          <svg class="w-2.5 h-2.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
            <path stroke-linecap="round" stroke-linejoin="round" d="M19.5 14.25v-2.625a3.375 3.375 0 00-3.375-3.375h-1.5A1.125 1.125 0 0113.5 7.125v-1.5a3.375 3.375 0 00-3.375-3.375H8.25m2.25 0H5.625c-.621 0-1.125.504-1.125 1.125v17.25c0 .621.504 1.125 1.125 1.125h12.75c.621 0 1.125-.504 1.125-1.125V11.25a9 9 0 00-9-9z" />
          </svg>
          File
        </span>
      </Show>
    </span>
  );
}

export default function WikiPage() {
  const server = useServer();
  const noteCtx = useNote();

  const [pages, setPages] = createSignal<WikiPage[]>([]);
  const [loading, setLoading] = createSignal(true);
  const [loadError, setLoadError] = createSignal('');
  const [search, setSearch] = createSignal('');
  const [selectedId, setSelectedId] = createSignal<string | null>(null);
  const [readerContent, setReaderContent] = createSignal<string | null>(null);
  const [readerLoading, setReaderLoading] = createSignal(false);
  const [readerError, setReaderError] = createSignal('');
  const [headings, setHeadings] = createSignal<DocHeading[]>([]);
  const [copied, setCopied] = createSignal(false);

  // The library panel is drag-resizable and folds to a 48px rail, like the
  // session/settings navs (lib/sidebar-width.ts). Width and fold are both
  // remembered locally — per-browser layout prefs, not project state, so
  // they stay out of the server-side nav fold (lib/nav-state.ts).
  const libNav = createSidebarWidth({ key: 'ogcode-wiki-nav-width', min: 240, max: 560, defaultWidth: 340 });
  const [libCollapsed, setLibCollapsed] = createSignal((() => {
    try { return localStorage.getItem('ogcode-wiki-nav-collapsed') === '1'; } catch { return false; }
  })());
  const setLibFold = (v: boolean) => {
    setLibCollapsed(v);
    try { localStorage.setItem('ogcode-wiki-nav-collapsed', v ? '1' : '0'); } catch { /* private mode — fold still applies this session */ }
  };
  const [activeHeadingId, setActiveHeadingId] = createSignal('');
  let headingEls = new Map<string, HTMLElement>();
  let readerScrollEl: HTMLDivElement | undefined;

  let article: HTMLElement | undefined;
  let copyTimer: ReturnType<typeof setTimeout> | undefined;
  onCleanup(() => clearTimeout(copyTimer));

  const pagePath = (p: WikiPage) =>
    p.path || `${server.directory() || ''}/.ogcode/notes/${p.id}.md`;

  const selected = createMemo(() => {
    const id = selectedId();
    if (!id) return null;
    return pages().find((p) => p.id === id) ?? null;
  });

  const filtered = createMemo(() => {
    const q = search().trim().toLowerCase();
    const all = pages();
    if (!q) return all;
    return all.filter(
      (p) =>
        p.title.toLowerCase().includes(q) ||
        (p.query ?? '').toLowerCase().includes(q) ||
        p.id.toLowerCase().includes(q),
    );
  });

  const totals = createMemo(() => ({
    count: pages().length,
    words: pages().reduce((n, p) => n + (p.wordCount || 0), 0),
    generating: pages().some((p) => p.status === 'generating'),
  }));

  async function loadWiki(): Promise<void> {
    const dir = server.directory();
    if (!dir) return;
    try {
      const list = await listWiki(dir);
      setPages(list || []);
      setLoadError('');
    } catch (e) {
      console.error('load wiki failed:', e);
      setLoadError('Could not load the Wiki. Check that the server is running, then retry.');
    } finally {
      setLoading(false);
    }
  }

  // Load on mount/directory change, and keep the library current when a
  // note is created or finalized (the main agent's create_note publishes
  // the same note.* events the Notes UI tracks).
  createEffect(on(() => server.directory(), (dir) => { if (dir) void loadWiki(); }));
  createEffect(on(server.eventTick, () => {
    const last = server.lastEvent();
    if (last && last.type.startsWith('note.')) void loadWiki();
  }));

  // While anything is generating, poll the library (and the open page) until
  // it settles — the detail page's pattern, lifted to the list.
  let pollTimer: ReturnType<typeof setInterval> | null = null;
  const stopPoll = () => { if (pollTimer) { clearInterval(pollTimer); pollTimer = null; } };
  onCleanup(stopPoll);
  createEffect(() => {
    if (totals().generating && !pollTimer) {
      pollTimer = setInterval(() => {
        void loadWiki().then(async () => {
          const sel = selected();
          if (sel && !sel.onDisk && sel.status === 'generating') {
            const n = await noteCtx.refreshNote(sel.id);
            if (n) setReaderContent(n.content || '');
          }
          if (!pages().some((p) => p.status === 'generating')) stopPoll();
        });
      }, 2500);
    } else if (!totals().generating) {
      stopPoll();
    }
  });

  async function openPage(p: WikiPage): Promise<void> {
    setSelectedId(p.id);
    setCopied(false);
    setReaderError('');
    setReaderContent(null);
    setHeadings([]);
    setActiveHeadingId('');
    setReaderLoading(true);
    try {
      if (p.onDisk) {
        const res = await getWikiFile(pagePath(p), server.directory() || undefined);
        setReaderContent(res.content ?? '');
      } else {
        const known = noteCtx.notes().find((n) => n.id === p.id);
        const note = known?.content ? known : await noteCtx.refreshNote(p.id);
        setReaderContent(note?.content ?? '');
      }
    } catch (e) {
      console.error('open wiki page failed:', e);
      setReaderError('Could not open this page. It may have been moved or deleted.');
    } finally {
      setReaderLoading(false);
    }
  }

  // Headings render with md--prefixed ids (markdown-document.tsx), so an
  // outline click must go through revealHeading — a bare `#slug` lookup
  // never matches and the click appears dead. Falls back to scrollIntoView
  // when the reader pane itself is not the scroller (short page).
  const scrollToHeading = (id: string): boolean => {
    setActiveHeadingId(id);
    if (article && revealHeading(article, id)) return true;
    const el = headingEls.get(id)
      ?? article?.querySelector<HTMLElement>(`[id="md-${CSS.escape(id)}"]`)
      ?? article?.querySelector<HTMLElement>(`#${CSS.escape(id)}`);
    if (!el) return false;
    el.scrollIntoView({ behavior: 'smooth', block: 'start' });
    return true;
  };

  // Highlight the outline entry for the section at the top of the reader.
  const handleReaderScroll = () => {
    const scroller = readerScrollEl;
    if (!scroller || headings().length === 0) return;
    const top = scroller.getBoundingClientRect().top + 96;
    let current = activeHeadingId();
    for (const h of headings()) {
      const el = headingEls.get(h.id);
      if (!el) continue;
      if (el.getBoundingClientRect().top <= top) current = h.id;
      else break;
    }
    if (current && current !== activeHeadingId()) setActiveHeadingId(current);
  };

  // A relative link inside a page resolves against the notes folder: open
  // the matching library page when there is one, otherwise fetch the file
  // directly (still inside the server's guarded reader).
  async function openLinked(absPath: string, anchor?: string): Promise<void> {
    const hit = pages().find((p) => pagePath(p) === absPath);
    if (hit) {
      await openPage(hit);
    } else {
      const synthetic: WikiPage = {
        id: absPath.split('/').pop()?.replace(/\.md$/i, '') || absPath,
        title: absPath.split('/').pop()?.replace(/\.md$/i, '') || 'Page',
        version: 0,
        wordCount: 0,
        path: absPath,
        onDisk: true,
        updatedAt: 0,
      };
      setPages((prev) => (prev.some((p) => p.path === absPath) ? prev : [synthetic, ...prev]));
      await openPage(synthetic);
    }
    if (anchor) {
      requestAnimationFrame(() => {
        if (!scrollToHeading(anchor)) setTimeout(() => scrollToHeading(anchor), 80);
      });
    }
  }

  async function handleCopy(): Promise<void> {
    const text = readerContent();
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      clearTimeout(copyTimer);
      copyTimer = setTimeout(() => setCopied(false), 1500);
    } catch { /* clipboard unavailable */ }
  }



  return (
    <div class="flex h-dvh w-full">
      <SessionSidebar />

      <main class="page-enter flex-1 flex flex-col overflow-hidden relative bg-[color:var(--bg-base)] min-w-0">
        {/* Header */}
        <div class="shrink-0 border-b border-[color:var(--border-subtle)] px-3 sm:px-6 py-3 sm:py-4 flex flex-wrap items-center gap-x-3 gap-y-2"
             style={{ 'padding-top': 'max(0.75rem, env(safe-area-inset-top))' }}>
          <div class="flex items-center gap-2.5 min-w-0">
            <DrawerToggle drawer="sessions" label="Open navigation" />
            <span class="hidden sm:flex w-8 h-8 rounded-lg bg-[color:var(--accent-soft)] text-[color:var(--accent-ink)] items-center justify-center shrink-0">
              <BookIcon class="w-4 h-4" />
            </span>
            <div class="min-w-0">
              <h1 class="text-[15px] font-semibold text-[color:var(--text-primary)] leading-tight">Wiki</h1>
              <p class="text-[11px] text-[color:var(--text-tertiary)] mt-0.5 truncate">
                <Show when={totals().generating} fallback={
                  <>{totals().count} {totals().count === 1 ? 'page' : 'pages'} · {totals().words.toLocaleString()} words · written by the NoteAgent</>
                }>
                  <span class="inline-flex items-center gap-1.5">
                    <span class="w-1.5 h-1.5 rounded-full bg-[color:var(--warning)] animate-pulse" />
                    A page is being written…
                  </span>
                </Show>
              </p>
            </div>
          </div>

          <div class="flex items-center gap-2 ml-auto">
            <div class="relative">
              <svg class="w-3.5 h-3.5 text-[color:var(--text-tertiary)] absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                <path stroke-linecap="round" stroke-linejoin="round" d="M21 21l-4.35-4.35M17 10a7 7 0 11-14 0 7 7 0 0114 0z" />
              </svg>
              <input
                type="text"
                value={search()}
                onInput={(e) => setSearch(e.currentTarget.value)}
                placeholder="Search the wiki…"
                aria-label="Search the wiki"
                class="h-8 w-36 sm:w-52 pl-8 pr-3 bg-[color:var(--bg-surface)] border border-[color:var(--border-subtle)] rounded-md text-[12px] pointer-coarse:text-[16px] text-[color:var(--text-primary)] placeholder-[color:var(--text-tertiary)] focus:outline-none focus:border-[color:var(--border-default)] focus:ring-2 focus:ring-[color:var(--accent-ring)]/30 transition"
              />
            </div>
          </div>
        </div>

        <Show when={loadError()}>
          <div class="shrink-0 px-3 sm:px-6 pt-3">
            <p class="max-w-3xl text-[12px] text-[color:var(--danger)] bg-[color:color-mix(in_srgb,var(--danger)_10%,transparent)] border border-[color:color-mix(in_srgb,var(--danger)_30%,transparent)] rounded-md px-3 py-2 flex items-center gap-2">
              <span class="flex-1">{loadError()}</span>
              <button onClick={() => void loadWiki()} class="font-medium text-[color:var(--text-primary)] hover:underline shrink-0">Retry</button>
            </p>
          </div>
        </Show>

        <div class="flex-1 min-h-0 flex">
          {/* ── Library ─────────────────────────────────────────── */}
          <section
            aria-label="Wiki pages"
            data-wiki-nav={libCollapsed() ? 'collapsed' : 'expanded'}
            class={`${selected() ? 'hidden md:flex' : 'flex'} wiki-nav-panel relative shrink-0 flex-col min-h-0 border-r border-[color:var(--border-subtle)] bg-[color:var(--bg-surface)]/40`}
            style={{ width: libCollapsed() ? '48px' : `${libNav.width()}px` }}
          >
            <div class={`flex-1 min-h-0 flex-col ${libCollapsed() ? 'flex md:hidden' : 'flex'}`}>
              <div class="shrink-0 h-10 flex items-center justify-between pl-4 pr-2 border-b border-[color:var(--border-subtle)]">
                <span class="text-[12px] font-medium text-[color:var(--text-tertiary)]">
                  Pages <span class="text-[color:var(--text-label)]">· {filtered().length}</span>
                </span>
                <button
                  type="button"
                  onClick={() => setLibFold(true)}
                  title="Collapse pages panel"
                  aria-label="Collapse pages panel"
                  class="icon-btn"
                >
                  <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                    <path stroke-linecap="round" stroke-linejoin="round" d="M11 19l-7-7 7-7m8 14l-7-7 7-7" />
                  </svg>
                </button>
              </div>
            <div class="flex-1 overflow-y-auto min-h-0">
              <Show when={loading() && pages().length === 0}>
                <div class="p-4 space-y-3" aria-hidden="true">
                  <For each={[0, 1, 2, 3, 4]}>
                    {() => <div class="shimmer h-16 rounded-lg border border-[color:var(--border-subtle)]" />}
                  </For>
                </div>
              </Show>

              <Show when={!loading() && filtered().length === 0}>
                <div class="flex flex-col items-center justify-center text-center gap-3 px-6 py-16 wiki-reader-in">
                  <span class="w-12 h-12 rounded-2xl bg-[color:var(--bg-elevated)] border border-[color:var(--border-subtle)] flex items-center justify-center text-[color:var(--text-tertiary)]">
                    <BookIcon class="w-5 h-5" />
                  </span>
                  <div>
                    <p class="text-[13px] font-medium text-[color:var(--text-secondary)]">
                      {search() ? 'No pages match your search' : 'No wiki pages yet'}
                    </p>
                    <Show when={!search()}>
                      <p class="text-[12px] text-[color:var(--text-tertiary)] mt-1 leading-relaxed">
                        Ask the agent to <span class="text-[color:var(--accent-ink)] font-medium">create a wiki page</span> on a topic — the
                        NoteAgent researches it and saves the markdown to <span class="font-mono">.ogcode/notes/</span>.
                      </p>
                    </Show>
                  </div>
                </div>
              </Show>

              <div class="anim-stagger">
                <For each={filtered()}>
                  {(p) => {
                    const isSel = () => selectedId() === p.id;
                    return (
                      <button
                        type="button"
                        onClick={() => void openPage(p)}
                        aria-current={isSel() ? 'true' : undefined}
                        class={`group relative w-full text-left px-4 py-3 border-b border-[color:var(--border-subtle)] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[color:var(--accent-ring)]
                          ${isSel()
                            ? 'bg-[color:var(--bg-elevated)]'
                            : 'hover:bg-[color:var(--bg-hover)]'}`}
                      >
                        <Show when={isSel()}>
                          <span class="absolute inset-y-0 left-0 w-[3px] bg-[color:var(--accent)]" />
                        </Show>
                        <span class="flex items-start gap-2">
                          <span class={`min-w-0 flex-1 text-[13px] leading-snug line-clamp-2 transition-colors ${isSel() ? 'font-semibold text-[color:var(--text-primary)]' : 'font-medium text-[color:var(--text-primary)] group-hover:text-[color:var(--accent-ink)]'}`}>
                            {p.title || p.query || 'Untitled'}
                          </span>
                          <StatusChip page={p} />
                        </span>
                        <span class="mt-1.5 flex items-center gap-1.5 text-[11px] text-[color:var(--text-tertiary)]">
                          <span>{formatTime(p.updatedAt)}</span>
                          <Show when={p.wordCount > 0}>
                            <span aria-hidden="true">·</span>
                            <span>{p.wordCount.toLocaleString()} words</span>
                            <span aria-hidden="true">·</span>
                            <span>{readingTime(p.wordCount)}</span>
                          </Show>
                        </span>
                        <Show when={p.query && p.query !== p.title}>
                          <span class="mt-1 block text-[11px] italic text-[color:var(--text-tertiary)] truncate">{p.query}</span>
                        </Show>
                      </button>
                    );
                  }}
                </For>
              </div>
            </div>
            </div>

            {/* Collapsed rail (md+): the same 48px fold the settings nav
                uses — expand control plus one icon per page, so switching
                pages still works while the panel is minimized. Below md
                the expanded column above always shows instead. */}
            <div class={`flex-1 min-h-0 flex-col items-center py-2 gap-1 ${libCollapsed() ? 'hidden md:flex' : 'hidden'}`}>
              <button
                type="button"
                onClick={() => setLibFold(false)}
                title="Expand pages panel"
                aria-label="Expand pages panel"
                class="icon-btn"
              >
                <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
                  <rect x="3" y="4" width="18" height="16" rx="2.5" />
                  <path stroke-linecap="round" d="M9.5 4v16" />
                </svg>
              </button>
              <div class="flex-1 min-h-0 overflow-y-auto flex flex-col items-center gap-1 py-1 px-2 w-full">
                <For each={filtered()}>
                  {(p) => (
                    <button
                      type="button"
                      onClick={() => void openPage(p)}
                      title={p.title || p.query || 'Untitled'}
                      aria-label={p.title || p.query || 'Untitled'}
                      aria-current={selectedId() === p.id ? 'true' : undefined}
                      class={`w-8 h-8 pointer-coarse:w-10 pointer-coarse:h-10 rounded-lg flex items-center justify-center shrink-0 transition-colors ${selectedId() === p.id ? 'bg-[color:var(--bg-elevated)] text-[color:var(--text-primary)]' : 'text-[color:var(--text-label)] hover:text-[color:var(--text-primary)] hover:bg-[color:var(--bg-hover)]'}`}
                    >
                      <BookIcon class="w-4 h-4" />
                    </button>
                  )}
                </For>
              </div>
            </div>

            {/* Drag grip: resizes the panel from its right edge. It is a
                focusable separator, so the panel is also resizable from
                the keyboard — the settings nav's grip, verbatim. */}
            <Show when={!libCollapsed()}>
              <div
                role="separator"
                aria-orientation="vertical"
                aria-label="Resize wiki pages"
                aria-valuenow={libNav.width()}
                aria-valuemin={libNav.min}
                aria-valuemax={libNav.max}
                tabindex="0"
                onPointerDown={libNav.start}
                onKeyDown={libNav.nudge}
                title="Drag to resize"
                class="absolute top-0 -right-[3px] bottom-0 w-[6px] cursor-col-resize z-10 hidden md:block hover:bg-[color:var(--accent)]/25 focus-visible:bg-[color:var(--accent)]/40 focus-visible:outline-none transition-colors"
              />
            </Show>
          </section>

          {/* ── Reader ──────────────────────────────────────────── */}
          <section
            aria-label="Wiki page"
            class={`${selected() ? 'flex' : 'hidden md:flex'} flex-1 flex-col min-w-0 min-h-0 bg-[color:var(--bg-base)]`}
          >
            <Show when={selected()} fallback={
              <div class="flex-1 flex flex-col items-center justify-center text-center px-8 gap-3">
                <span class="w-14 h-14 rounded-2xl bg-[color:var(--bg-elevated)] border border-[color:var(--border-subtle)] flex items-center justify-center text-[color:var(--text-tertiary)] wiki-reader-in">
                  <BookIcon class="w-6 h-6" />
                </span>
                <div class="wiki-reader-in" style={{ 'animation-delay': '60ms' }}>
                  <p class="text-[14px] font-medium text-[color:var(--text-secondary)]">Select a page to read it</p>
                  <p class="text-[12px] text-[color:var(--text-tertiary)] mt-1 max-w-sm leading-relaxed">
                    Every page here is a markdown file in <span class="font-mono">.ogcode/notes/</span>, written by the NoteAgent.
                  </p>
                </div>
              </div>
            }>
              {(sel) => (
                <>
                  {/* Reader header */}
                  <div class="shrink-0 border-b border-[color:var(--border-subtle)] bg-[color:var(--bg-surface)]/60 backdrop-blur px-3 sm:px-6 py-3">
                    <div class="flex items-center gap-2 min-w-0">
                      <button
                        type="button"
                        onClick={() => setSelectedId(null)}
                        class="md:hidden shrink-0 w-8 h-8 pointer-coarse:w-10 pointer-coarse:h-10 rounded-md flex items-center justify-center text-[color:var(--text-secondary)] hover:bg-[color:var(--bg-hover)] transition"
                        aria-label="Back to wiki pages"
                      >
                        <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                          <path stroke-linecap="round" stroke-linejoin="round" d="M15 19l-7-7 7-7" />
                        </svg>
                      </button>
                      <div class="min-w-0 flex-1">
                        <h2 class="text-[15px] font-semibold text-[color:var(--text-primary)] truncate">{sel().title || sel().query || 'Untitled'}</h2>
                        <p class="text-[11px] text-[color:var(--text-tertiary)] mt-0.5 truncate">
                          {formatTime(sel().updatedAt)}
                          <Show when={sel().wordCount > 0}> · {sel().wordCount.toLocaleString()} words · {readingTime(sel().wordCount)}</Show>
                          {' · '}<span class="font-mono">{pagePath(sel()).replace(server.directory() || '', '')}</span>
                        </p>
                      </div>
                      <StatusChip page={sel()} />
                      <button
                        type="button"
                        onClick={handleCopy}
                        disabled={!readerContent()}
                        class="shrink-0 h-8 px-2.5 flex items-center gap-1.5 rounded-md text-[11px] font-medium text-[color:var(--text-secondary)] border border-[color:var(--border-subtle)] bg-[color:var(--bg-elevated)] hover:text-[color:var(--text-primary)] hover:border-[color:var(--border-default)] active:scale-[0.97] disabled:opacity-40 transition"
                        title="Copy markdown"
                      >
                        <Show when={copied()} fallback={
                          <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
                            <path stroke-linecap="round" stroke-linejoin="round" d="M15.75 17.25v3.375c0 .621-.504 1.125-1.125 1.125h-9.75a1.125 1.125 0 01-1.125-1.125V7.875c0-.621.504-1.125 1.125-1.125H6.75m9.75-4.5v3.375c0 .621-.504 1.125-1.125 1.125H8.25a1.125 1.125 0 01-1.125-1.125V4.125c0-.621.504-1.125 1.125-1.125h9.75c.621 0 1.125 1.125 1.125v3.375" />
                          </svg>
                        }>
                          <svg class="w-3.5 h-3.5 text-[color:var(--success)]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.5">
                            <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
                          </svg>
                        </Show>
                        {copied() ? 'Copied' : 'Copy'}
                      </button>
                    </div>
                  </div>

                  {/* Reader body */}
                  <div class="flex-1 min-h-0 flex">
                    <div ref={readerScrollEl} onScroll={handleReaderScroll} class="flex-1 min-w-0 overflow-y-auto overflow-x-hidden">
                      <Show when={readerLoading()}>
                        <div class="h-full flex items-center justify-center gap-2 text-[color:var(--text-tertiary)] text-[13px]">
                          <span class="w-4 h-4 border-2 border-[color:var(--accent-fg)] border-t-transparent rounded-full animate-spin" />
                          Opening page…
                        </div>
                      </Show>
                      <Show when={!readerLoading() && readerError()}>
                        <div class="h-full flex flex-col items-center justify-center text-center px-8 gap-2">
                          <p class="text-[13px] font-medium text-[color:var(--text-secondary)]">Couldn't open this page</p>
                          <p class="text-[12px] text-[color:var(--text-tertiary)] font-mono break-all max-w-md">{readerError()}</p>
                        </div>
                      </Show>
                      <Show when={!readerLoading() && !readerError() && sel().status === 'generating' && !readerContent()}>
                        <div class="h-full flex flex-col items-center justify-center text-center px-8 gap-3">
                          <span class="w-4 h-4 border-2 border-[color:var(--warning)] border-t-transparent rounded-full animate-spin" />
                          <p class="text-[13px] text-[color:var(--warning)]">The NoteAgent is writing this page…</p>
                        </div>
                      </Show>
                      <Show when={!readerLoading() && !readerError() && readerContent() !== null}>
                        <div class="wiki-reader-in max-w-3xl mx-auto px-4 sm:px-8 py-6 sm:py-10">
                          <MarkdownDocument
                            text={readerContent() ?? ''}
                            path={pagePath(sel())}
                            root={server.directory() || ''}
                            assetURL={(p) => docAssetURL(p, server.directory() || undefined)}
                            onOpenFile={(abs, anchor) => void openLinked(abs, anchor)}
                            onRendered={(el, hs) => {
                              article = el;
                              setHeadings(hs);
                              headingEls = new Map();
                              for (const h of hs) {
                                const hEl = el.querySelector<HTMLElement>(`[id="md-${CSS.escape(h.id)}"]`);
                                if (hEl) headingEls.set(h.id, hEl);
                              }
                            }}
                            richBlocks
                          />
                        </div>
                      </Show>
                    </div>

                    {/* Outline rail */}
                    <Show when={headings().length > 1}>
                      <aside class="hidden xl:block w-60 shrink-0 border-l border-[color:var(--border-subtle)] overflow-y-auto px-4 py-5" aria-label="On this page">
                        <p class="text-[10px] font-semibold uppercase tracking-[0.14em] text-[color:var(--text-label)] mb-2.5">On this page</p>
                        <nav class="space-y-0.5">
                          <For each={headings()}>
                            {(h) => (
                              <button
                                type="button"
                                onClick={() => scrollToHeading(h.id)}
                                aria-current={activeHeadingId() === h.id ? 'true' : undefined}
                                class={`block w-full text-left cursor-pointer text-[12px] leading-snug rounded px-2 py-1 transition truncate ${activeHeadingId() === h.id ? 'text-[color:var(--accent-ink)] bg-[color:var(--bg-hover)] font-medium' : 'text-[color:var(--text-secondary)] hover:text-[color:var(--accent-ink)] hover:bg-[color:var(--bg-hover)]'}`}
                                style={{ 'padding-left': `${8 + (h.level - 1) * 12}px` }}
                                title={h.text}
                              >
                                {h.text}
                              </button>
                            )}
                          </For>
                        </nav>
                      </aside>
                    </Show>
                  </div>
                </>
              )}
            </Show>
          </section>
        </div>
      </main>
    </div>
  );
}
