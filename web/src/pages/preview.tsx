import { createSignal, createEffect, createMemo, on, For, Show, onCleanup, onMount, type JSX } from 'solid-js';
import { createStore, reconcile } from 'solid-js/store';
import { useLocation, useNavigate, useSearchParams } from '@solidjs/router';
import { useServer } from '../context/server';
import {
  getPreviewServices,
  getPublicFiles,
  publishPreviewPort,
  unpublishPreviewPort,
  type PreviewService,
  type PublicFile,
} from '../api/client';
import SessionSidebar from '../components/session-sidebar';
import { DrawerToggle } from '../components/sidebar-shell';
import { trackPreviewOpened } from '../lib/analytics';

function Sidebar() {
  return <SessionSidebar />;
}

// How often the grid re-checks which loopback services are up and re-lists
// the public/ files in case the agent wrote a new one meanwhile.
const POLL_MS = 10_000;

// parsePort reads a port the way the server does: 1–5 digits, no sign and no
// leading zero, in 1–65535. Number() alone would also take "0x1F90", "1e3" or
// " 80 ", naming a port the user never typed.
function parsePort(v: unknown): number {
  if (typeof v !== 'string' || !/^[1-9][0-9]{0,4}$/.test(v)) return 0;
  const n = Number(v);
  return n <= 65535 ? n : 0;
}

// isLoopbackHost reports whether a hostname names the machine the browser runs
// on — which is where a *.localhost preview link lands, whatever machine serves
// this page.
function isLoopbackHost(hostname: string): boolean {
  const h = hostname.toLowerCase().replace(/^\[|\]$/g, '');
  return h === 'localhost' || h.endsWith('.localhost') || h === '::1' || /^127\.\d+\.\d+\.\d+$/.test(h);
}

function hostnameOf(url: string): string {
  try {
    return new URL(url).hostname;
  } catch {
    return '';
  }
}

// formatBytes renders a file size the way the index viewer does: the raw
// byte count under a kilobyte, one-decimal units above it.
function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  const units = ['KB', 'MB', 'GB', 'TB'];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(1)} ${units[i]}`;
}

// fileKindLabel names what a public file is by its folder when it has one
// ('fonts/inter-var.woff2' reads as font), else by its extension's family.
// Empty when the type is unknown — the size still tells the story.
function fileKindLabel(f: PublicFile): string {
  const fam = (f.contentType || '').split('/')[0];
  if (fam === 'image') return 'Image';
  if (fam === 'video') return 'Video';
  if (fam === 'audio') return 'Audio';
  if (f.contentType === 'application/pdf') return 'PDF';
  if (f.contentType === 'text/html') return 'Page';
  if (fam === 'font' || (f.contentType || '').includes('font')) return 'Font';
  if (fam === 'text') return 'Text';
  if (f.contentType === 'application/json') return 'JSON';
  if ((f.contentType || '').includes('zip') || (f.contentType || '').includes('archive')) return 'Archive';
  if ((f.contentType || '').includes('octet-stream')) return 'File';
  return '';
}

// errorText pulls the server's own message out of an API error ("API error
// 400: {"error":"…"}"), falling back to the raw text.
function errorText(e: unknown): string {
  const msg = e instanceof Error ? e.message : String(e);
  const m = /\{.*\}\s*$/s.exec(msg);
  if (m) {
    try {
      const j = JSON.parse(m[0]);
      if (typeof j.error === 'string') return j.error;
    } catch {
      /* not JSON */
    }
  }
  return msg;
}

// matchesQuery is the dedicated search box's one rule: the whole trimmed
// query must appear in a single field (port, title, path, URL…), case-folded.
// A space-joined keyword string therefore only matches as that exact phrase.
function matchesQuery(q: string, ...fields: (string | number)[]): boolean {
  const needle = q.trim().toLowerCase();
  if (!needle) return true;
  return fields.some((f) => String(f).toLowerCase().includes(needle));
}

/**
 * PreviewPage is the Artifacts page. Two categories: the files the agent
 * left in this project's public/ folder (Files — a renderable asset opens
 * in a new tab, anything else downloads), and the live services published
 * for this project (Live previews — ports the agent handed back a
 * live-preview URL for, or ones added here by hand — each labelled with the
 * page's own title and opened in a new tab, never embedded inline). The two
 * sit behind tabs (Files / Live previews, named by ?tab= in the URL) under
 * one dedicated search that filters the open tab, so neither list scrolls
 * behind the other. Each service is served at its own origin
 * (<port>.<preview-domain>), so the new tab loads the app exactly as it
 * would run on its own.
 */
export default function PreviewPage() {
  const server = useServer();
  const location = useLocation();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();

  // The port named by the URL: a legacy /preview/<port>/ link is still a
  // client-side navigation that lands here with the port in the PATH. A ?port=
  // query spells the same thing.
  const pathPort = (): number => {
    const m = /^\/preview\/([^/]+)/.exec(location.pathname);
    return m ? parsePort(m[1]) : 0;
  };
  const deepLinkPort = (): number => pathPort() || parsePort(searchParams.port);

  // Reconciled in place, keyed by port. <For> keys its rows by object identity,
  // so swapping in the fresh objects each poll returns would remount every tile.
  const [services, setServices] = createStore<PreviewService[]>([]);
  // The workspace public/ files, reconciled in place by path like the
  // services by port, so a poll never remounts a row under the cursor.
  const [files, setFiles] = createStore<PublicFile[]>([]);
  const [checking, setChecking] = createSignal(true);
  // One dedicated search per tab, remembered while switching tabs: the query
  // filtering the list in view, so searching ports never hides files (or the
  // reverse) when the user comes back.
  const [filesQuery, setFilesQuery] = createSignal('');
  const [previewsQuery, setPreviewsQuery] = createSignal('');
  const [addValue, setAddValue] = createSignal('');
  const [notice, setNotice] = createSignal('');
  // The port a publish/unpublish is in flight for, so its buttons can't double-fire.
  const [busyPort, setBusyPort] = createSignal(0);

  // Artifacts is organised as two tabs — Files (public/) and Live previews —
  // so one list never scrolls behind the other. ?tab= names the open one
  // (written with replace, like the device pickers, so tab clicks don't stack
  // history entries); no param means Files, except that a ?port= deep link
  // implies Live previews and a first load with no files opens Previews.
  type TabId = 'files' | 'previews';
  const tabFromParam = (): TabId | '' => {
    const v = searchParams.tab;
    return typeof v === 'string' && (v === 'files' || v === 'previews') ? v : '';
  };
  const defaultTab = (): TabId => (deepLinkPort() ? 'previews' : 'files');
  const requestedTab = (): TabId => tabFromParam() || defaultTab();
  const [activeTab, setActiveTab] = createSignal<TabId>(requestedTab());
  createEffect(
    on(
      () => searchParams.tab,
      () => setActiveTab(requestedTab()),
    ),
  );
  const selectTab = (id: TabId) => {
    setActiveTab(id);
    // Re-send ?port= so a tab click never drops a deep-linked tile.
    const p = deepLinkPort();
    setSearchParams({ tab: id, port: p ? String(p) : undefined }, { replace: true });
  };
  const tabRefs: (HTMLButtonElement | undefined)[] = [];
  const onTabKeyDown = (e: KeyboardEvent, i: number) => {
    const ids: TabId[] = ['files', 'previews'];
    let next: number | undefined;
    if (e.key === 'ArrowRight') next = (i + 1) % ids.length;
    else if (e.key === 'ArrowLeft') next = (i + ids.length - 1) % ids.length;
    else if (e.key === 'Home') next = 0;
    else if (e.key === 'End') next = ids.length - 1;
    if (next === undefined) return;
    e.preventDefault();
    selectTab(ids[next]);
    // Automatic activation (the APG tabs pattern): moving selects, and focus
    // follows so the next arrow press continues from the new tab.
    tabRefs[next]?.focus();
  };
  // First load with no ?tab= (and no deep-linked port): open whichever tab
  // actually has content, once, instead of an empty Files panel.
  let tabAutoChosen = false;
  createEffect(
    on(
      () => checking(),
      (isChecking) => {
        if (isChecking || tabAutoChosen) return;
        tabAutoChosen = true;
        if (tabFromParam() || deepLinkPort()) return;
        const want: TabId = files.length ? 'files' : services.length ? 'previews' : 'files';
        if (want !== activeTab()) selectTab(want);
      },
    ),
  );

  // The ports the grid must list whether or not they are published: any the
  // URL names. Everything else is a port this project published.
  const requested = (): number[] => {
    const d = deepLinkPort();
    return d ? [d] : [];
  };

  let timer: ReturnType<typeof setInterval> | undefined;
  let refreshSeq = 0;
  const refresh = (ports: number[] = requested()) => {
    const seq = ++refreshSeq;
    const dir = server.directory();
    const servicesDone = getPreviewServices(ports, dir)
      .then((r) => {
        // A response a newer refresh has superseded must not land: a poll
        // snapshotted before a Publish would otherwise drop the new tile.
        if (seq !== refreshSeq) return;
        setServices(reconcile(r.services ?? [], { key: 'port' }));
      })
      .catch(() => {
        // Keep the last list: a blip must not blank the grid.
      });
    const filesDone = getPublicFiles(dir || undefined)
      .then((r) => {
        if (seq !== refreshSeq) return;
        setFiles(reconcile(r.files ?? [], { key: 'path' }));
      })
      .catch(() => {
        // Keep the last list, same as the services.
      });
    return Promise.all([servicesDone, filesDone]).then(() => {
      if (seq === refreshSeq) setChecking(false);
    });
  };

  // The grid is scoped to the project in view, so the workspace has to be read
  // before the first query and re-read when it changes — otherwise switching
  // projects would keep the previous project's tiles. on() tracks the directory
  // alone, so the location read inside refresh — which changes on its own — does
  // not also re-trigger it. This also stands in for the initial fetch, so
  // onMount does not call refresh itself.
  createEffect(
    on(
      () => server.directory(),
      () => refresh(),
    ),
  );

  onMount(() => {
    // Normalize /preview/<port>/… to /preview?port=<port> so an agent's
    // handed-back link settles into the page's canonical URL.
    const p = pathPort();
    if (p) navigate(`/preview?port=${p}`, { replace: true });
    timer = setInterval(() => { if (!document.hidden) refresh(); }, POLL_MS);
  });
  onCleanup(() => {
    if (timer) clearInterval(timer);
  });

  const publish = async (n: number) => {
    setBusyPort(n);
    setNotice('');
    // Publishing from the header (or a tile) lands on the tab that shows it.
    selectTab('previews');
    try {
      await publishPreviewPort(n, server.directory() || undefined);
      // The new row must be visible: a stale search could filter it out.
      setPreviewsQuery('');
      trackPreviewOpened({ port: n, source: 'publish' });
      await refresh(Array.from(new Set([...requested(), n])));
    } catch (e) {
      setNotice(errorText(e));
    } finally {
      setBusyPort(0);
    }
  };

  const removeTile = async (svc: PreviewService) => {
    const n = svc.port;
    if (svc.published) {
      if (!confirm(`Stop previewing port ${n}? Its preview link stops working until the port is added again.`)) return;
      setBusyPort(n);
      try {
        await unpublishPreviewPort(n);
      } catch (e) {
        setNotice(errorText(e));
        setBusyPort(0);
        return;
      }
      setBusyPort(0);
    }
    // A deep-linked port lives in the URL: removing its tile must drop the link
    // too, or requested() adds it back on the next refresh. The /preview/:port
    // route means the pathname can be what names it, and setSearchParams cannot
    // change the pathname — so navigate to the bare page (keeping the
    // Previews tab), which clears both.
    const wasDeepLink = n === deepLinkPort();
    if (wasDeepLink) navigate('/preview?tab=previews', { replace: true });
    refresh(wasDeepLink ? [] : requested());
  };

  const submitAdd = (e: Event) => {
    e.preventDefault();
    const n = parsePort(addValue().trim());
    if (!n) {
      setNotice('Enter a port between 1 and 65535.');
      return;
    }
    setAddValue('');
    publish(n);
  };

  const reloadAll = () => refresh();

  const upCount = () => services.filter((s) => s.up).length;
  const label = (svc: PreviewService) => svc.title || `127.0.0.1:${svc.port}`;
  // The open tab's list narrowed by its dedicated search: previews match on
  // port, title or URL; files on name, path or kind. An empty query lists all.
  const filteredServices = createMemo(() => {
    const q = previewsQuery();
    return q.trim()
      ? services.filter((s) => matchesQuery(q, s.port, label(s), `127.0.0.1:${s.port}`, s.url))
      : services.slice();
  });
  const filteredFiles = createMemo(() => {
    const q = filesQuery();
    return q.trim()
      ? files.filter((f) => matchesQuery(q, f.name, f.path, fileKindLabel(f)))
      : files.slice();
  });
  const summary = () => {
    const parts: string[] = [];
    if (files.length) parts.push(`${files.length} file${files.length === 1 ? '' : 's'}`);
    if (services.length) parts.push(`${services.length} live · ${upCount()} up`);
    return parts.length ? parts.join(' · ') : 'nothing yet';
  };
  // Per-tab empty states, for when that tab is picked while the other still
  // has content (the both-empty case keeps the combined one in the body).
  const filesEmptyState = (
    <div class="rounded-xl border border-dashed border-[color:var(--border-default)] bg-[color:var(--bg-surface)] px-6 py-10 text-center">
      <p class="text-[13px] font-semibold text-[color:var(--text-primary)]">No files in public/ yet</p>
      <p class="text-[12px] text-[color:var(--text-tertiary)] mt-1.5 leading-relaxed">
        Files the agent writes to this project's <code class="font-mono text-[11px]">public/</code> folder appear here.
      </p>
    </div>
  );
  const previewsEmptyState = (
    <div class="rounded-xl border border-dashed border-[color:var(--border-default)] bg-[color:var(--bg-surface)] px-6 py-10 text-center">
      <p class="text-[13px] font-semibold text-[color:var(--text-primary)]">No live previews</p>
      <p class="text-[12px] text-[color:var(--text-tertiary)] mt-1.5 leading-relaxed">
        Live services the agent hands back a preview URL for — or a port you add above — appear here.
      </p>
    </div>
  );
  // A search with no hits is its own state, distinct from a list that is
  // empty to begin with: say so, and offer the way back (clear the search).
  const noMatchState = (what: string, hint: string, clear: () => void) => (
    <div class="rounded-xl border border-dashed border-[color:var(--border-default)] bg-[color:var(--bg-surface)] px-6 py-10 text-center">
      <p class="text-[13px] font-semibold text-[color:var(--text-primary)]">No {what} match your search</p>
      <p class="text-[12px] text-[color:var(--text-tertiary)] mt-1.5 leading-relaxed">{hint}</p>
      <button
        type="button"
        onClick={clear}
        class="mt-3 h-7 px-2.5 rounded-lg text-[12px] font-medium text-[color:var(--accent-ink)] hover:bg-[color:var(--bg-hover)] transition"
      >
        Clear search
      </button>
    </div>
  );

  // One tab in the strip under the header, modelled on the Settings provider
  // strip: quiet text, the accent underline riding the strip's bottom border
  // when selected, and a plain count rather than a badge. Roving tabindex —
  // only the selected tab is in the page tab order; arrows move between them.
  const renderTab = (id: TabId, i: number, labelStr: string, count: () => string, icon: JSX.Element) => (
    <button
      ref={(el) => { tabRefs[i] = el; }}
      type="button"
      role="tab"
      id={`artifacts-tab-${id}`}
      aria-selected={activeTab() === id ? 'true' : 'false'}
      aria-controls={`artifacts-panel-${id}`}
      tabIndex={activeTab() === id ? 0 : -1}
      onClick={() => selectTab(id)}
      onKeyDown={(e) => onTabKeyDown(e, i)}
      class={`relative flex items-center gap-1.5 h-9 pointer-coarse:h-11 px-2.5 rounded-t-lg text-[13px] whitespace-nowrap shrink-0 ${
        activeTab() === id
          ? 'text-[color:var(--text-primary)] font-medium'
          : 'text-[color:var(--text-secondary)] hover:text-[color:var(--text-primary)] hover:bg-[color:var(--bg-hover)]/50'
      }`}
    >
      {icon}
      {labelStr}
      <Show when={count()}>
        <span class="text-[11px] font-mono tabular-nums text-[color:var(--text-muted)]">{count()}</span>
      </Show>
      <Show when={activeTab() === id}>
        <span class="absolute left-2 right-2 -bottom-px h-0.5 rounded-full bg-[color:var(--accent)]" />
      </Show>
    </button>
  );
  const tabStrip = (
    <div class="shrink-0 border-b border-[color:var(--border-subtle)] bg-[color:var(--bg-surface)] px-3 sm:px-4">
      <div role="tablist" aria-label="Artifacts" class="flex gap-1 overflow-x-auto hide-scrollbar">
        {renderTab('files', 0, 'Files', () => (files.length ? String(files.length) : ''), (
          <svg class="w-4 h-4 text-[color:var(--text-secondary)]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.6" aria-hidden="true">
            <path stroke-linecap="round" stroke-linejoin="round" d="M19.5 14.25v-2.625a3.375 3.375 0 00-3.375-3.375h-1.5a1.125 1.125 0 011.125-1.125v-1.5a3.375 3.375 0 00-3.375-3.375H8.25m2.25 0H5.625c-.621 0-1.125.504-1.125 1.125v17.25c0 .621.504 1.125 1.125 1.125h12.75c.621 0 1.125-.504 1.125-1.125v-9.75" />
          </svg>
        ))}
        {renderTab('previews', 1, 'Live previews', () => (services.length ? String(services.length) : ''), (
          <svg class="w-4 h-4 text-[color:var(--text-secondary)]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.6" aria-hidden="true">
            <path stroke-linecap="round" stroke-linejoin="round" d="M12 21a9 9 0 100-18 9 9 0 000 18zM3.6 9h16.8M3.6 15h16.8M12 3a15 15 0 010 18 15 15 0 010-18z" />
          </svg>
        ))}
      </div>
    </div>
  );

  // A *.localhost preview link resolves to the machine the BROWSER runs on. When
  // this page itself was reached by some other name, the browser is probably on
  // another machine, and the tiles will point it at its own loopback — say so
  // rather than leave the user staring at a connection error.
  const loopbackOnlyPreviews = createMemo(() => {
    if (isLoopbackHost(window.location.hostname)) return '';
    const h = services.map((s) => hostnameOf(s.url)).find((x) => x && isLoopbackHost(x));
    return h ? h.replace(/^[^.]+\./, '*.') : '';
  });

  const headerBtn =
    'h-8 px-3 rounded-lg text-[12px] bg-[color:var(--bg-elevated)] border border-[color:var(--border-subtle)] text-[color:var(--text-secondary)] hover:text-[color:var(--text-primary)] hover:border-[color:var(--border-default)] disabled:opacity-50 disabled:cursor-not-allowed transition flex items-center gap-1.5 shrink-0';
  const iconBtn =
    'h-7 w-7 pointer-coarse:h-9 pointer-coarse:w-9 rounded-md flex items-center justify-center text-[color:var(--text-tertiary)] hover:text-[color:var(--text-primary)] hover:bg-[color:var(--bg-hover)] disabled:opacity-50 transition shrink-0';

  // The dedicated search field (mirrors the sidebar's): quiet at rest, the
  // accent border when focused, and its own clear button while a query is in.
  const searchField = (
    get: () => string,
    set: (v: string) => void,
    placeholder: string,
    ariaLabel: string,
  ) => (
    <div class="relative flex-1 max-w-md">
      <svg class="w-4 h-4 text-[color:var(--text-label)] absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2" aria-hidden="true">
        <path stroke-linecap="round" stroke-linejoin="round" d="M21 21l-4.35-4.35M17 10a7 7 0 11-14 0 7 7 0 0114 0z" />
      </svg>
      <input
        type="text"
        value={get()}
        onInput={(e) => set(e.currentTarget.value)}
        placeholder={placeholder}
        aria-label={ariaLabel}
        class="w-full h-9 pointer-coarse:h-11 pl-9 pr-8 rounded-lg text-[13px] pointer-coarse:text-[16px] bg-[color:var(--bg-elevated)] border border-[color:var(--border-subtle)] text-[color:var(--text-primary)] placeholder:text-[color:var(--text-label)] focus:outline-none focus:border-[color:var(--accent-fg)] focus:bg-[color:var(--bg-surface)] transition-colors"
      />
      <Show when={get()}>
        <button
          type="button"
          onClick={() => set('')}
          aria-label="Clear search"
          title="Clear search"
          class="absolute right-1 top-1/2 -translate-y-1/2 h-7 w-7 pointer-coarse:h-9 pointer-coarse:w-9 rounded-md flex items-center justify-center text-[color:var(--text-tertiary)] hover:text-[color:var(--text-primary)] hover:bg-[color:var(--bg-hover)] transition shrink-0"
        >
          <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
            <path stroke-linecap="round" stroke-linejoin="round" d="M6 18L18 6M6 6l12 12" />
          </svg>
        </button>
      </Show>
    </div>
  );

  return (
    <div class="flex h-dvh w-full">
      <Sidebar />

      <main class="flex-1 flex flex-col overflow-hidden bg-[color:var(--bg-base)]">
        {/* ---- Header ---- */}
        <header class="shrink-0 border-b border-[color:var(--border-subtle)] bg-[color:var(--bg-surface)] pl-2 pr-2 sm:pl-3 sm:pr-2.5 h-12 flex items-center gap-2 sm:gap-3"
                style={{ [ 'padding-top']: 'env(safe-area-inset-top)' }}>
          <DrawerToggle drawer="sessions" label="Open navigation" />
          <div class="flex items-center gap-2.5 min-w-0">
            <div class="w-6 h-6 rounded-md bg-[color:var(--accent-soft)] flex items-center justify-center shrink-0">
              <svg class="w-3.5 h-3.5 text-[color:var(--accent-ink)]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
                <path stroke-linecap="round" stroke-linejoin="round" d="M2.25 15.75l5.159-5.159a2.25 2.25 0 013.182 0l5.159 5.159m-1.5-1.5l1.409-1.409a2.25 2.25 0 013.182 0l2.909 2.909m-18 3.75h16.5a1.5 1.5 0 001.5-1.5V6a1.5 1.5 0 00-1.5-1.5H3.75A1.5 1.5 0 002.25 6v12a1.5 1.5 0 001.5 1.5zm10.5-11.25h.008v.008h-.008V8.25zm.375 0a.375.375 0 11-.75 0 .375.375 0 01.75 0z" />
              </svg>
            </div>
            <div class="min-w-0">
              <h1 class="text-[13px] font-semibold text-[color:var(--text-primary)] leading-tight">Artifacts</h1>
              <p class="text-[10px] text-[color:var(--text-muted)] font-mono truncate leading-tight">
                {checking() ? 'loading…' : summary()}
              </p>
            </div>
          </div>

          <div class="flex-1" />

          {/* Add a port by hand: a service the agent did not start (or did not
              hand back) is previewed only once someone chooses to. */}
          <form onSubmit={submitAdd} class="flex items-center gap-1.5 shrink-0">
            <input
              value={addValue()}
              onInput={(e) => {
                setAddValue(e.currentTarget.value);
                setNotice('');
              }}
              inputmode="numeric"
              maxlength={5}
              placeholder="Port"
              aria-label="Port to preview"
              class="h-8 w-[64px] sm:w-[80px] px-2.5 rounded-lg text-[12px] pointer-coarse:text-[16px] font-mono bg-[color:var(--bg-elevated)] border border-[color:var(--border-subtle)] text-[color:var(--text-primary)] placeholder:text-[color:var(--text-muted)] focus:outline-none focus:border-[color:var(--border-default)]"
            />
            <button type="submit" class={headerBtn} disabled={!addValue().trim() || busyPort() !== 0} title="Preview the service on this port">
              <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                <path stroke-linecap="round" stroke-linejoin="round" d="M12 4.5v15m7.5-7.5h-15" />
              </svg>
              <span class="hidden md:inline">Add</span>
            </button>
          </form>

          <button onClick={reloadAll} class={headerBtn} title="Re-check every service">
            <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
              <path stroke-linecap="round" stroke-linejoin="round" d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15" />
            </svg>
            <span class="hidden md:inline">Reload</span>
          </button>
        </header>

        <Show when={notice()}>
          <div class="shrink-0 px-3 sm:px-4 py-2 text-[12px] border-b border-[color:var(--border-subtle)] bg-[color:var(--bg-surface)] text-[color:var(--text-secondary)] flex items-center gap-2">
            <span class="flex-1 min-w-0 break-words">{notice()}</span>
            <button onClick={() => setNotice('')} class={iconBtn} title="Dismiss">
              <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                <path stroke-linecap="round" stroke-linejoin="round" d="M6 18L18 6M6 6l12 12" />
              </svg>
            </button>
          </div>
        </Show>

        {/* ---- Body ---- */}
        <Show
          when={!checking()}
          fallback={
            <div class="flex-1 flex items-center justify-center">
              <div class="flex flex-col items-center gap-3">
                <div class="w-5 h-5 border-2 border-[color:var(--accent-fg)] border-t-transparent rounded-full animate-spin" />
                <p class="text-[12px] text-[color:var(--text-tertiary)]">Loading artifacts…</p>
              </div>
            </div>
          }
        >
          {tabStrip}
          {/* Dedicated search for the open tab, pinned under the tab strip so
              it stays reachable at any scroll depth (the sidebar search takes
              the same spot), with the match count beside it while filtering.
              Hidden while its list is empty — the empty state below already
              says what to do there. */}
          <Show when={activeTab() === 'previews' ? services.length : files.length}>
            <div class="shrink-0 border-b border-[color:var(--border-subtle)] bg-[color:var(--bg-surface)] px-3 sm:px-4 py-2.5 flex items-center gap-3">
              <Show
                when={activeTab() === 'previews'}
                fallback={searchField(() => filesQuery(), setFilesQuery, 'Search files', 'Search files')}
              >
                {searchField(() => previewsQuery(), setPreviewsQuery, 'Search by port or title', 'Search live previews')}
              </Show>
              <Show when={activeTab() === 'previews' ? previewsQuery().trim() : filesQuery().trim()}>
                <span class="text-[11px] font-mono tabular-nums text-[color:var(--text-muted)] shrink-0">
                  {activeTab() === 'previews'
                    ? `${filteredServices().length} of ${services.length}`
                    : `${filteredFiles().length} of ${files.length}`}
                </span>
              </Show>
            </div>
          </Show>
          <div
            role="tabpanel"
            id={`artifacts-panel-${activeTab()}`}
            aria-labelledby={`artifacts-tab-${activeTab()}`}
            class="flex-1 overflow-y-auto p-3 sm:p-4"
          >
          <Show
            when={services.length || files.length}
            fallback={
              <div class="min-h-full flex flex-col items-center justify-center text-center px-8 py-10">
                <div class="w-14 h-14 rounded-2xl bg-[color:var(--bg-surface)] border border-[color:var(--border-subtle)] flex items-center justify-center mb-4">
                  <svg class="w-6 h-6 text-[color:var(--text-muted)]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.4">
                    <path stroke-linecap="round" stroke-linejoin="round" d="M2.25 15.75l5.159-5.159a2.25 2.25 0 013.182 0l5.159 5.159m-1.5-1.5l1.409-1.409a2.25 2.25 0 013.182 0l2.909 2.909m-18 3.75h16.5a1.5 1.5 0 001.5-1.5V6a1.5 1.5 0 00-1.5-1.5H3.75A1.5 1.5 0 002.25 6v12a1.5 1.5 0 001.5 1.5zm10.5-11.25h.008v.008h-.008V8.25zm.375 0a.375.375 0 11-.75 0 .375.375 0 01.75 0z" />
                  </svg>
                </div>
                <p class="text-[14px] font-semibold text-[color:var(--text-primary)]">Nothing here yet</p>
                <p class="text-[12px] text-[color:var(--text-tertiary)] mt-1.5 max-w-[400px] leading-relaxed">
                  Files the agent leaves in this project's <code class="font-mono text-[11px]">public/</code> folder appear
                  here, as do live services once it hands you a preview URL. To preview a service you started yourself,
                  add its port above.
                </p>
              </div>
            }
          >
              {/* ---- Files tab: everything the agent left in public/ ---- */}
              <Show when={activeTab() === 'files'}>
                <Show when={filteredFiles().length} fallback={files.length ? noMatchState('files', 'Try a different name or folder.', () => setFilesQuery('')) : filesEmptyState}>
                  <div class="rounded-xl border border-[color:var(--border-subtle)] bg-[color:var(--bg-surface)] overflow-hidden">
                    <For each={filteredFiles()}>
                      {(f) => {
                        const href = f.renderable ? f.url : `${f.url}?download=1`;
                        const kind = fileKindLabel(f);
                        const dir = f.path.includes('/') ? f.path.slice(0, f.path.lastIndexOf('/')) : '';
                        return (
                          <div class="flex items-center gap-3 px-3 py-2.5 border-b border-[color:var(--border-subtle)] last:border-b-0 hover:bg-[color:var(--bg-hover)] transition-colors">
                            <div class="w-8 h-8 rounded-lg bg-[color:var(--bg-elevated)] border border-[color:var(--border-subtle)] flex items-center justify-center shrink-0">
                              <svg class="w-4 h-4 text-[color:var(--text-secondary)]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.6">
                                <path stroke-linecap="round" stroke-linejoin="round" d="M19.5 14.25v-2.625a3.375 3.375 0 00-3.375-3.375h-1.5a1.125 1.125 0 011.125-1.125v-1.5a3.375 3.375 0 00-3.375-3.375H8.25m2.25 0H5.625c-.621 0-1.125.504-1.125 1.125v17.25c0 .621.504 1.125 1.125 1.125h12.75c.621 0 1.125-.504 1.125-1.125v-9.75" />
                              </svg>
                            </div>
                            <div class="min-w-0 flex-1">
                              <p class="text-[13px] font-medium text-[color:var(--text-primary)] truncate leading-tight" title={f.path}>{f.name}</p>
                              <p class="text-[11px] font-mono text-[color:var(--text-muted)] truncate leading-tight mt-0.5">
                                <Show when={dir} fallback={<span>public/</span>}><span>{dir}/</span></Show>
                                {kind ? ` · ${kind}` : ''} · {formatBytes(f.size)}
                              </p>
                            </div>
                            <a
                              href={href}
                              target="_blank"
                              rel="noopener noreferrer"
                              class={f.renderable ? iconBtn : `${iconBtn} shrink-0`}
                              title={f.renderable ? 'Open in a new tab' : 'Download'}
                              aria-label={f.renderable ? `Open ${f.name} in a new tab` : `Download ${f.name}`}
                            >
                              <Show when={f.renderable} fallback={
                                <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                                  <path stroke-linecap="round" stroke-linejoin="round" d="M3 16.5v2.25A2.25 2.25 0 005.25 21h13.5A2.25 2.25 0 0021 18.75V16.5M16.5 12L12 16.5m0 0L7.5 12m4.5 4.5V3" />
                                </svg>
                              }>
                                <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                                  <path stroke-linecap="round" stroke-linejoin="round" d="M13.5 6H5.25A2.25 2.25 0 003 8.25v10.5A2.25 2.25 0 005.25 18.75h10.5A2.25 2.25 0 0018 16.5V8.25m-10.5 6L21 3m0 0h-5.25M21 3v5.25" />
                                </svg>
                              </Show>
                            </a>
                          </div>
                        );
                      }}
                    </For>
                  </div>
                </Show>
              </Show>

              {/* ---- Live previews tab: published ports, opened in a new tab ---- */}
              <Show when={activeTab() === 'previews'}>
                <Show when={loopbackOnlyPreviews()}>
                  <div class="mb-3 sm:mb-4 rounded-xl border border-[color:var(--border-subtle)] bg-[color:var(--bg-surface)] px-3 py-2.5 text-[12px] leading-relaxed text-[color:var(--text-secondary)]">
                    Preview links use <code class="font-mono text-[11px]">{loopbackOnlyPreviews()}</code>, which a browser
                    resolves to its own machine. You opened ogcode at{' '}
                    <code class="font-mono text-[11px]">{window.location.hostname}</code>, so unless this browser runs on
                    the ogcode machine the previews will not load here. Open ogcode through an SSH tunnel (
                    <code class="font-mono text-[11px]">ssh -L</code>), or set{' '}
                    <code class="font-mono text-[11px]">OGCODE_PREVIEW_DOMAIN</code> on the server to a wildcard DNS name
                    that points at it.
                  </div>
                </Show>
                <Show when={filteredServices().length} fallback={services.length ? noMatchState('previews', 'Try a port number or a title.', () => setPreviewsQuery('')) : previewsEmptyState}>
                  {/* One quiet row per port, the same list shape as Files: the
                      service itself is never embedded here — a published port
                      opens in its own tab, an unpublished one is previewed
                      from its row. No expansion, no detail panel. */}
                  <div class="rounded-xl border border-[color:var(--border-subtle)] bg-[color:var(--bg-surface)] overflow-hidden">
                    <div class="hidden sm:flex items-center gap-3 px-3 py-2 border-b border-[color:var(--border-subtle)]">
                      <span class="w-2 shrink-0" aria-hidden="true" />
                      <span class="flex-1 min-w-0 text-meta text-[color:var(--text-label)] select-none">Preview</span>
                      <span class="w-[120px] shrink-0 text-meta text-[color:var(--text-label)] select-none">Status</span>
                      <span class="w-[76px] shrink-0" aria-hidden="true" />
                    </div>
                    <For each={filteredServices()}>
                      {(svc) => (
                        <div class="flex items-center gap-3 px-3 py-2.5 border-b border-[color:var(--border-subtle)] last:border-b-0 hover:bg-[color:var(--bg-hover)] transition-colors">
                          <span
                            class={`w-2 h-2 rounded-full shrink-0 ${
                              !svc.published
                                ? 'border-2 border-[color:var(--border-control)] bg-transparent'
                                : svc.up
                                  ? 'bg-[color:var(--success)]'
                                  : 'bg-[color:var(--warning)]'
                            }`}
                            title={!svc.published ? 'Not published' : svc.up ? 'Listening' : 'Not reachable'}
                          />
                          <div class="min-w-0 flex-1">
                            <p class="text-[13px] font-medium text-[color:var(--text-primary)] truncate leading-tight" title={label(svc)}>
                              {label(svc)}
                            </p>
                            <p class="text-[11px] font-mono text-[color:var(--text-muted)] truncate leading-tight mt-0.5">
                              127.0.0.1:{svc.port}
                              {svc.published ? '' : ' · not previewed'}
                            </p>
                          </div>
                          <span class="hidden sm:block w-[120px] shrink-0 text-[12px] text-[color:var(--text-secondary)]">
                            {!svc.published ? 'Not published' : svc.up ? 'Listening' : 'Not reachable'}
                          </span>
                          <div class="flex items-center gap-1 shrink-0 sm:w-[76px] sm:justify-end">
                            <Show
                              when={svc.published}
                              fallback={
                                <button
                                  type="button"
                                  onClick={() => publish(svc.port)}
                                  disabled={busyPort() === svc.port}
                                  title={`Preview port ${svc.port}`}
                                  class="h-7 px-2.5 rounded-lg text-[12px] font-medium bg-[color:var(--accent)] text-[color:var(--on-primary)] hover:opacity-90 disabled:opacity-50 transition"
                                >
                                  {busyPort() === svc.port ? 'Publishing…' : 'Preview'}
                                </button>
                              }
                            >
                              <a
                                href={svc.url}
                                target="_blank"
                                rel="noopener noreferrer"
                                onClick={() => trackPreviewOpened({ port: svc.port, source: 'new_tab' })}
                                title={`Open ${label(svc)} in a new tab`}
                                aria-label={`Open ${label(svc)} in a new tab`}
                                class="h-7 px-2.5 rounded-lg text-[12px] font-medium bg-[color:var(--accent)] text-[color:var(--on-primary)] hover:opacity-90 transition inline-flex items-center gap-1"
                              >
                                Open
                                <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2" aria-hidden="true">
                                  <path stroke-linecap="round" stroke-linejoin="round" d="M13.5 6H5.25A2.25 2.25 0 003 8.25v10.5A2.25 2.25 0 005.25 21h10.5A2.25 2.25 0 0018 18.75V10.5m-10.5 6L21 3m0 0h-5.25M21 3v5.25" />
                                </svg>
                              </a>
                            </Show>
                            <button
                              type="button"
                              onClick={() => removeTile(svc)}
                              disabled={busyPort() === svc.port}
                              class={iconBtn}
                              title={svc.published ? `Stop previewing port ${svc.port}` : `Remove port ${svc.port}`}
                              aria-label={svc.published ? `Stop previewing port ${svc.port}` : `Remove port ${svc.port}`}
                            >
                              <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2" aria-hidden="true">
                                <path stroke-linecap="round" stroke-linejoin="round" d="M6 18L18 6M6 6l12 12" />
                              </svg>
                            </button>
                          </div>
                        </div>
                      )}
                    </For>
                  </div>
                </Show>
              </Show>
            </Show>
          </div>
        </Show>
      </main>
    </div>
  );
}
