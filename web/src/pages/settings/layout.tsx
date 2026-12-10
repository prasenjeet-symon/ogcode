import { useNavigate, useLocation, type RouteSectionProps } from '@solidjs/router';
import { For, Show, createEffect, createMemo, createSignal, onCleanup, onMount } from 'solid-js';
import { useServer } from '../../context/server';
import { useSession } from '../../context/session';
import { projectName } from '../../lib/paths';
import { createSidebarWidth } from '../../lib/sidebar-width';
import { loadNavState, navState, setNavCollapsed } from '../../lib/nav-state';
import { SettingsShell, type ShellReport } from './ui';

// ---------------------------------------------------------------------------
// The settings application shell.
//
//   ┌─ app bar ──────────────────── search ── workspace ─┐
//   │ nav     │  desk                                     │
//   │ drawer  │    ┌ paper ─────────────────────────┐     │
//   │ (pills) │    └────────────────────────────────┘     │
//   └─────────┴───────────────────────────────────────────┘
//
// The app bar and the drawer are fixed furniture; only the page scrolls, so
// navigation and search stay put no matter how long a page runs.
//
// Tone follows the rest of the app rather than inventing its own: the chrome —
// bar and drawer — takes the lighter surface, exactly as SessionSidebar does,
// and the content sits on the darker base beneath it. Settings
// used to invert that, which made crossing between a session and its settings
// feel like crossing between two apps.
// ---------------------------------------------------------------------------

// Module-level store so the entry route survives SettingsShell remounts as the
// user moves between settings sub-pages. Null until someone actually navigates
// in from elsewhere — a hard load straight onto /settings re-evaluates this
// module, so null reliably means "no in-app page to go back to" and the back
// button falls through to the mode-aware home route instead of guessing.
let storedPreviousRoute: string | null = null;

interface Page {
  id: string;
  label: string;
  href: string;
  icon: string;
  match: (pathname: string) => boolean;
}

const PAGES: Page[] = [
  {
    id: 'general',
    label: 'General',
    href: '/settings',
    match: (p) => p === '/settings' || p === '/settings/',
    icon: 'M10.5 6h9.75M10.5 6a1.5 1.5 0 11-3 0m3 0a1.5 1.5 0 10-3 0M3.75 6H7.5m3 12h9.75m-9.75 0a1.5 1.5 0 01-3 0m3 0a1.5 1.5 0 00-3 0m-3.75 0H7.5m9-6h3.75m-3.75 0a1.5 1.5 0 01-3 0m3 0a1.5 1.5 0 00-3 0m-9.75 0h9.75',
  },
  {
    id: 'models',
    label: 'Models',
    href: '/settings/models',
    match: (p) => p.startsWith('/settings/models'),
    icon: 'M8.25 3v1.5M4.5 8.25H3m18 0h-1.5M4.5 12H3m18 0h-1.5m-15 3.75H3m18 0h-1.5M8.25 19.5V21M12 3v1.5m0 15V21m3.75-18v1.5m0 15V21m-9-1.5h10.5a2.25 2.25 0 002.25-2.25V6.75a2.25 2.25 0 00-2.25-2.25H6.75A2.25 2.25 0 004.5 6.75v10.5a2.25 2.25 0 002.25 2.25zm.75-12h9v9h-9v-9z',
  },
  {
    id: 'voice',
    label: 'Voice',
    href: '/settings/voice',
    match: (p) => p.startsWith('/settings/voice'),
    icon: 'M11 5L6 9H2v6h4l5 4V5zM15.5 8.5a5 5 0 010 7M18.5 5.5a9 9 0 010 13',
  },
  {
    id: 'search',
    label: 'Search',
    href: '/settings/search',
    match: (p) => p.startsWith('/settings/search'),
    icon: 'M12 21a9 9 0 100-18 9 9 0 000 18zm0 0c2.485 0 4.5-4.03 4.5-9S14.485 3 12 3 7.5 7.03 7.5 12s2.015 9 4.5 9zm-8.716-5.25h17.432M3.284 8.25h17.432',
  },
  {
    id: 'usage',
    label: 'Usage',
    href: '/settings/usage',
    match: (p) => p.startsWith('/settings/usage'),
    icon: 'M3 13.125C3 12.504 3.504 12 4.125 12h2.25c.621 0 1.125.504 1.125 1.125v6.75C7.5 20.496 6.996 21 6.375 21h-2.25A1.125 1.125 0 013 19.875v-6.75zM9.75 8.625c0-.621.504-1.125 1.125-1.125h2.25c.621 0 1.125.504 1.125 1.125v11.25c0 .621-.504 1.125-1.125 1.125h-2.25a1.125 1.125 0 01-1.125-1.125V8.625zM16.5 4.125c0-.621.504-1.125 1.125-1.125h2.25C20.496 3 21 3.504 21 4.125v15.75c0 .621-.504 1.125-1.125 1.125h-2.25a1.125 1.125 0 01-1.125-1.125V4.125z',
  },
  {
    id: 'skills',
    label: 'Skills',
    href: '/settings/skills',
    match: (p) => p.startsWith('/settings/skills'),
    icon: 'M9.813 15.904L9 18.75l-.813-2.846a4.5 4.5 0 00-3.09-3.09L2.25 12l2.846-.813a4.5 4.5 0 003.09-3.09L9 5.25l.813 2.846a4.5 4.5 0 003.09 3.09L15.75 12l-2.846.813a4.5 4.5 0 00-3.09 3.09zM18.259 8.715L18 9.75l-.259-1.035a3.375 3.375 0 00-2.455-2.456L14.25 6l1.036-.259a3.375 3.375 0 002.455-2.456L18 2.25l.259 1.035a3.375 3.375 0 002.456 2.456L21.75 6l-1.035.259a3.375 3.375 0 00-2.456 2.456z',
  },
  {
    id: 'mcp',
    label: 'MCP Servers',
    href: '/settings/mcp',
    match: (p) => p.startsWith('/settings/mcp'),
    icon: 'M2.25 15a4.5 4.5 0 004.5 4.5H18a3.75 3.75 0 001.332-7.257 3 3 0 00-3.758-3.848 5.25 5.25 0 00-10.233 2.33A4.502 4.502 0 002.25 15z',
  },
  {
    id: 'about',
    label: 'About',
    href: '/settings/about',
    match: (p) => p.startsWith('/settings/about'),
    icon: 'M11.25 11.25l.041-.02a.75.75 0 011.063.852l-.708 2.836a.75.75 0 001.063.853l.041-.021M21 12a9 9 0 11-18 0 9 9 0 0118 0zm-9-3.75h.008v.008H12V8.25z',
  },
];

export default function SettingsLayout(props: RouteSectionProps) {
  const navigate = useNavigate();
  const location = useLocation();
  const server = useServer();
  const session = useSession();

  const [query, setQuery] = createSignal('');
  const [report, setReport] = createSignal<ShellReport>({ noun: 'settings' });
  const [shown, setShown] = createSignal(0);
  const [total, setTotal] = createSignal(0);
  // True once the large title has scrolled under the bar, at which point the
  // bar shows the page name instead. One threshold with a dead zone rather
  // than a continuous fade, so a slow scroll cannot leave both half-visible.
  const [collapsed, setCollapsed] = createSignal(false);
  // The nav column keeps its own width; the fold is stored per project
  // (lib/nav-state), so it survives navigation and a restart. Width is kept
  // per panel, so the two sidebars never fight over one remembered figure.
  const menuCollapsed = () => navState().settingsNavCollapsed;
  const setMenuCollapsed = (v: boolean) => setNavCollapsed('settingsNavCollapsed', v);
  const menu = createSidebarWidth({ key: 'ogcode-settings-nav-width' });
  void loadNavState();

  let deskEl: HTMLDivElement | undefined;
  let searchEl: HTMLInputElement | undefined;

  // Read the route we came from (passed as router state by each navigate('/settings') call site).
  const from = (location.state as Record<string, unknown> | null)?.from;
  if (typeof from === 'string' && !from.startsWith('/settings')) {
    storedPreviousRoute = from;
  }

  // Replace rather than push: leaving settings should pop the user back out,
  // not stack another entry so the browser's own Back button re-enters settings.
  const goBack = () =>
    navigate(storedPreviousRoute ?? '/', { replace: true });

  const currentPage = createMemo(() => PAGES.find((p) => p.match(location.pathname)) ?? PAGES[0]);

  // The value shown beside a nav row, where the page has a number worth
  // knowing before you open it. Only Models does: how many of its catalogue
  // actually reach the picker. Anything else would need its own fetch to
  // answer, and a drawer is not worth a round trip.
  const pageValue = (id: string): string => {
    if (id !== 'models') return '';
    const all = session.models();
    if (all.length === 0) return '';
    return `${all.filter((m) => m.enabled).length} on`;
  };

  // Counts are read off the rendered page rather than declared by it, so the
  // result line can never disagree with the rows actually on screen. Rows are
  // filtered by toggling `hidden`, which is an attribute change — without
  // attributeFilter the observer would never fire and every count would freeze.
  const rescan = () => {
    if (!deskEl) return;
    // One pass, not two: the observer below fires on every subtree change, and
    // two full walks of the page per frame is a lot of work for two numbers.
    const rows = deskEl.querySelectorAll('[data-setting]');
    let visible = 0;
    for (const row of rows) {
      if (!(row as HTMLElement).hasAttribute('hidden')) visible++;
    }
    setTotal(rows.length);
    setShown(visible);
  };

  onMount(() => {
    if (!deskEl) return;
    let frame = 0;
    const observer = new MutationObserver(() => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(rescan);
    });
    observer.observe(deskEl, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: ['hidden'],
    });
    rescan();
    onCleanup(() => {
      cancelAnimationFrame(frame);
      observer.disconnect();
    });
  });

  // Moving between pages resets the reading position and the filter — a query
  // typed against the model catalogue means nothing on the About page.
  createEffect(() => {
    location.pathname;
    setQuery('');
    setCollapsed(false);
    if (deskEl) deskEl.scrollTop = 0;
  });

  // One nav row, shared by the desktop column and the phone strip. `compact`
  // is the collapsed rail: icon only, with the name moved into the tooltip.
  const navRow = (page: Page, compact = false) => {
    const active = () => page.match(location.pathname);
    return (
      <button
        type="button"
        onClick={() => navigate(page.href)}
        aria-current={active() ? 'page' : undefined}
        title={compact ? page.label : undefined}
        aria-label={compact ? page.label : undefined}
        class={compact
          ? `w-8 h-8 pointer-coarse:w-11 pointer-coarse:h-11 rounded-lg flex items-center justify-center shrink-0 transition-all active:scale-[0.92]
             ${active()
               ? 'bg-[color:var(--bg-elevated)] text-[color:var(--text-primary)] font-medium'
               : 'text-[color:var(--text-tertiary)] hover:text-[color:var(--text-primary)] hover:bg-[color:var(--bg-hover)]'
             }`
          : `flex items-center gap-2 md:w-full h-8 pointer-coarse:h-11 px-3 rounded-lg text-left text-ui shrink-0
             transition-colors duration-150 whitespace-nowrap focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[color:var(--accent-ring)]
             ${active()
               ? 'bg-[color:var(--bg-elevated)] text-[color:var(--text-primary)] font-medium'
               : 'text-[color:var(--text-secondary)] hover:text-[color:var(--text-primary)] hover:bg-[color:var(--bg-hover)]'
             }`}
      >
        {/* The icon inherits the row's colour, exactly as the session
            sidebar's rows do: primary when active, secondary at rest. */}
        <svg
          class="w-4 h-4 shrink-0"
          fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8"
        >
          <path stroke-linecap="round" stroke-linejoin="round" d={page.icon} />
        </svg>
        <Show when={!compact}>
          <span class="text-ui truncate flex-1">{page.label}</span>
          <Show when={pageValue(page.id)}>
            {(v) => (
              <span class="text-micro tabular-nums text-[color:var(--text-muted)] shrink-0">{v()}</span>
            )}
          </Show>
        </Show>
      </button>
    );
  };

  return (
    <SettingsShell.Provider value={{ query, setQuery, report: setReport }}>
      <div class="h-dvh w-full flex flex-col bg-[color:var(--bg-base)]"
           style={{ 'padding-top': 'env(safe-area-inset-top)', 'padding-bottom': 'env(safe-area-inset-bottom)' }}>
        {/* Nav bar. The page title is centred and the back control names its
            destination, so the bar reads the same whichever page is open. */}
        <header
          class="h-12 shrink-0 grid grid-cols-[1fr_auto_1fr] items-center gap-2 px-2 sm:px-3
                 bg-[color:var(--bg-surface)]/90 backdrop-blur-xl
                 border-b border-[color:var(--border-subtle)] z-10"
        >
          <div class="flex items-center gap-2 min-w-0">
            <button
              type="button"
              onClick={goBack}
              title="Close settings"
              class="flex items-center gap-0.5 h-8 pointer-coarse:h-10 pl-1 pr-2 rounded-lg shrink-0 transition-colors
                     text-[color:var(--accent-ink)] hover:bg-[color:var(--bg-hover)]"
            >
              <svg class="w-[18px] h-[18px]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.4">
                <path stroke-linecap="round" stroke-linejoin="round" d="M15 19l-7-7 7-7" />
              </svg>
              <span class="text-ui">Done</span>
            </button>
          </div>

          {/* The compact title fades in as the large one scrolls away. */}
          <span
            class="text-ui font-semibold text-[color:var(--text-primary)] text-center truncate transition-opacity duration-150"
            style={{ opacity: collapsed() ? 1 : 0 }}
          >
            {currentPage().label}
          </span>

          <div class="flex items-center justify-end gap-2 min-w-0">
            <div class="relative w-[15rem] max-w-[40vw] min-w-0">
              <svg
                class="w-3.5 h-3.5 absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none text-[color:var(--text-muted)]"
                fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"
              >
                <path stroke-linecap="round" stroke-linejoin="round" d="M21 21l-4.35-4.35M17 10a7 7 0 11-14 0 7 7 0 0114 0z" />
              </svg>
              <input
                ref={searchEl}
                type="text"
                value={query()}
                onInput={(e) => setQuery(e.currentTarget.value)}
                onKeyDown={(e) => { if (e.key === 'Escape' && query()) { e.stopPropagation(); setQuery(''); } }}
                placeholder={`Search ${report().noun}`}
                aria-label={`Search ${report().noun}`}
                spellcheck={false}
                class="w-full h-8 pl-8 pr-8 rounded-[7px] bg-[color:var(--bg-elevated)]
                       border border-transparent text-meta text-[color:var(--text-primary)]
                       placeholder:text-[color:var(--text-muted)] focus:outline-none
                       focus:border-[color:var(--accent-fg)] transition-colors"
              />
              <Show when={query()}>
                <button
                  type="button"
                  onClick={() => { setQuery(''); searchEl?.focus(); }}
                  aria-label="Clear search"
                  class="absolute right-2 top-1/2 -translate-y-1/2 w-4 h-4 pointer-coarse:w-6 pointer-coarse:h-6 rounded-full flex items-center justify-center
                         bg-[color:var(--text-muted)] text-[color:var(--bg-base)] hover:bg-[color:var(--text-tertiary)] transition-colors"
                >
                  <svg class="w-2.5 h-2.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="3.5">
                    <path stroke-linecap="round" stroke-linejoin="round" d="M6 18L18 6M6 6l12 12" />
                  </svg>
                </button>
              </Show>
            </div>
          </div>
        </header>

        <div class="flex-1 min-h-0 flex flex-col md:flex-row">
          {/* Navigation. Desktop is a resizable column that folds to an icon
              rail — the same panel the session sidebar gives you, so both
              sides of the app behave alike. Phones keep the compact
              horizontal tab strip pinned under the header: a rail there would
              cost more height than a seven-item nav is worth. */}
          <nav
            class="relative border-b md:border-b-0 md:border-r md:overflow-hidden md:shrink-0 md:flex md:flex-col border-[color:var(--border-subtle)]"
            style={{ background: 'linear-gradient(var(--tint), var(--tint)) var(--bg-surface)' }}
            aria-label="Settings pages"
          >
            {/* Phones: the tab strip. Always rendered and never collapsible,
                so narrowing the window after a fold still leaves the nav. */}
            <div class="md:hidden px-2 py-1 flex gap-1 overflow-x-auto hide-scrollbar">
              <For each={PAGES}>{(page) => navRow(page)}</For>
            </div>

            <Show when={!menuCollapsed()}>
              <div
                class="hidden md:flex md:flex-col flex-1 min-h-0"
                style={{ width: `${menu.width()}px` }}
              >
                {/* The fold control sits where the session sidebar keeps its
                    own — top right of the panel. */}
                <div class="h-11 shrink-0 px-3 flex items-center gap-1">
                  <span class="flex-1 min-w-0 truncate text-meta font-medium text-[color:var(--text-label)] select-none">
                    Settings
                  </span>
                  <button
                    type="button"
                    onClick={() => setMenuCollapsed(true)}
                    title="Collapse menu"
                    aria-label="Collapse menu"
                    class="icon-btn transition-colors"
                  >
                    <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
                      <rect x="3" y="4" width="18" height="16" rx="2.5" />
                      <path stroke-linecap="round" d="M9.5 4v16" />
                    </svg>
                  </button>
                </div>

                {/* Rows flush, as in the session sidebar's scroll column:
                    px-2.5 on the column, px-3 on each row. */}
                <div class="flex-1 min-h-0 px-2.5 pb-2 flex flex-col overflow-y-auto hide-scrollbar">
                  <For each={PAGES}>{(page) => navRow(page)}</For>
                </div>

                {/* Which project these settings belong to — the same single
                    status line the session sidebar closes with: project
                    (and branch) in mono, connection dot at the right. */}
                <div
                  class="border-t border-[color:var(--border-subtle)] h-11 px-2.5 flex items-center gap-1"
                  title={server.directory() || 'No workspace open'}
                >
                  <span class="text-micro text-[color:var(--text-label)] truncate flex-1 font-mono">
                    {projectName(server.directory())}
                    <Show when={server.branch()}>{` · ${server.branch()}`}</Show>
                  </span>
                  <span
                    role="img"
                    title={server.connected() ? 'Connected' : 'Offline'}
                    aria-label={server.connected() ? 'Connected' : 'Offline'}
                    class="w-1.5 h-1.5 rounded-full shrink-0 mr-1"
                    style={{ background: server.connected() ? 'var(--success)' : 'var(--text-muted)' }}
                  />
                </div>
              </div>
            </Show>

            {/* Folded: the same 48px icon rail the session sidebar collapses to. */}
            <Show when={menuCollapsed()}>
              <div class="hidden md:flex md:flex-col flex-1 min-h-0 items-center md:py-2 gap-1 w-12">
                <button
                  type="button"
                  onClick={() => setMenuCollapsed(false)}
                  title="Expand menu"
                  aria-label="Expand menu"
                  class="w-8 h-8 pointer-coarse:h-11 pointer-coarse:w-11 rounded-lg text-[color:var(--text-tertiary)] hover:text-[color:var(--text-primary)] hover:bg-[color:var(--bg-hover)] flex items-center justify-center transition-all active:scale-[0.92]"
                >
                  <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
                    <rect x="3" y="4" width="18" height="16" rx="2.5" />
                    <path stroke-linecap="round" d="M9.5 4v16" />
                  </svg>
                </button>
                <For each={PAGES}>{(page) => navRow(page, true)}</For>
                <div class="flex-1" />
                <span
                  role="img"
                  title={server.connected() ? 'Connected' : 'Offline'}
                  aria-label={server.connected() ? 'Connected' : 'Offline'}
                  class="w-1.5 h-1.5 rounded-full shrink-0 mb-1"
                  style={{ background: server.connected() ? 'var(--success)' : 'var(--text-muted)' }}
                />
              </div>
            </Show>

            {/* Drag grip: resizes the column from its right edge. It is a
                focusable separator, so the panel is also resizable from the
                keyboard. */}
            <Show when={!menuCollapsed()}>
              <div
                role="separator"
                aria-orientation="vertical"
                aria-label="Resize settings menu"
                aria-valuenow={menu.width()}
                aria-valuemin={menu.min}
                aria-valuemax={menu.max}
                tabindex="0"
                onPointerDown={menu.start}
                onKeyDown={menu.nudge}
                title="Drag to resize"
                class="absolute top-0 -right-[4px] bottom-0 w-[10px] cursor-col-resize z-10 hidden md:block hover:bg-[color:var(--accent)]/25 focus-visible:bg-[color:var(--accent)]/40 focus-visible:outline-none transition-colors"
              />
            </Show>
          </nav>

          {/* Desk */}
          <main
            ref={deskEl}
            onScroll={() => {
              if (!deskEl) return;
              const y = deskEl.scrollTop;
              // Hysteresis: collapse past the title, restore well before it, so
              // scrolling across the boundary cannot flicker the two titles.
              if (y > 34) setCollapsed(true);
              else if (y < 18) setCollapsed(false);
            }}
            class="page-enter relative flex-1 min-w-0 overflow-y-auto"
          >
            <div class="max-w-[52rem] mx-auto px-3 sm:px-6 py-4 pb-28">
              <h1 class="px-1 sm:px-4 pb-2 text-[1.4rem] sm:text-[1.75rem] font-bold tracking-[-0.02em] text-[color:var(--text-primary)]">
                {currentPage().label}
              </h1>
              <Show when={query().trim()}>
                <div class="flex items-center gap-2 px-4 pb-2 text-meta text-[color:var(--text-tertiary)]">
                  <span class="tabular-nums">
                    {shown()} of {total()} {report().noun}
                  </span>
                  <button
                    type="button"
                    onClick={() => { setQuery(''); searchEl?.focus(); }}
                    class="text-[color:var(--accent-ink)] font-medium hover:underline underline-offset-2"
                  >
                    Clear
                  </button>
                </div>
              </Show>
              {props.children}
            </div>
          </main>
        </div>
      </div>
    </SettingsShell.Provider>
  );
}

