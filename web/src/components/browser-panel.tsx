import { createEffect, createSignal, For, onCleanup, onMount, Show } from 'solid-js';
import {
  desktopBrowser,
  normalizeOmnibox,
  type DesktopBounds,
  type DesktopBrowserState,
  type DesktopBrowserTab,
} from '../lib/desktop-bridge';
import { createSidebarWidth } from '../lib/sidebar-width';
import { DEFAULT_SESSION_PANE_STATE, patchSessionPaneState, sessionPaneState } from '../lib/session-pane-state';

// The right-hand Browser panel: a real native WebContentsView per tab rendered
// by the ogcode desktop shell (`ogcode app`) over a placeholder div in this
// panel. The panel talks to the shell over window.ogcodeDesktop.browser
// (web/src/lib/desktop-bridge.ts); the Go server's browser_* tools drive the
// same views through the shell's control bridge. In a plain browser tab the
// bridge is absent and the panel shows the desktop-app hint instead.
//
// The panel folds per session (session_ui_prefs.browserPanelCollapsed) and
// resizes from its left edge via createSidebarWidth with a dedicated key —
// the helper drags from the right edge, so this panel inverts the delta.

function tabLabel(tab: DesktopBrowserTab): string {
  if (tab.title) return tab.title;
  if (tab.url && tab.url !== 'about:blank') {
    try {
      const u = new URL(tab.url);
      return u.hostname.replace(/^www\./, '') || tab.url;
    } catch {
      return tab.url;
    }
  }
  return 'New tab';
}

function errorText(e: unknown): string {
  if (e instanceof Error && e.message) return e.message;
  const text = typeof e === 'string' ? e : '';
  return text || 'browser did not respond';
}

export default function BrowserPanel(props: { sessionId: string }) {
  return (
    <Show when={props.sessionId} keyed>
      {(sessionId) => <SessionBrowserPanel sessionId={sessionId} />}
    </Show>
  );
}

// SessionBrowserPanel is keyed by session id at the call site, so a session
// switch remounts it: its pane detaches from the previous session's views and
// attaches to this session's own tabs/partition instead.
function SessionBrowserPanel(props: { sessionId: string }) {
  const open = () => !sessionPaneState(props.sessionId).browserPanelCollapsed;
  const setOpen = (v: boolean) => patchSessionPaneState(props.sessionId, { browserPanelCollapsed: !v });

  // Right-edge panel, resized from its left edge: createSidebarWidth's
  // invert option mirrors the drag/keyboard direction for a left grip.
  // The panel may grow until only a minimum chat column remains: the
  // ceiling is the live window width minus the sidebar's actual width
  // (read from its DOM box, so a collapsed 48px rail frees the same room)
  // minus MIN_CHAT live widths. It is re-read on every drag/key/set, and
  // the effect below re-clamps the rendered width when the window, the
  // sidebar, or the viewport signal moves — a 720px panel on a 1400px
  // window must shrink rather than squeeze the chat below its minimum.
  const MIN_CHAT_WIDTH = 400;
  const [windowWidth, setWindowWidth] = createSignal(typeof window === 'undefined' ? 0 : window.innerWidth);
  const syncWindowWidth = () => setWindowWidth(window.innerWidth);
  onMount(() => {
    syncWindowWidth();
    window.addEventListener('resize', syncWindowWidth);
    onCleanup(() => window.removeEventListener('resize', syncWindowWidth));
  });
  const sidebarWidth = () => {
    const nav = document.querySelector('nav[aria-label="Sessions"]')?.firstElementChild as HTMLElement | null;
    const w = nav ? nav.getBoundingClientRect().width : 0;
    return w > 0 ? w : 260;
  };
  const maxForViewport = () => Math.max(320, (windowWidth() || window.innerWidth) - sidebarWidth() - MIN_CHAT_WIDTH);
  const widthCtl = createSidebarWidth({ key: 'ogcode-browser-panel-width', min: 320, defaultWidth: 480, invert: true, maxForViewport });
  const effectiveWidth = () => Math.min(widthCtl.width(), widthCtl.max());
  createEffect(() => {
    if (widthCtl.width() > widthCtl.max()) widthCtl.setWidth(widthCtl.max());
  });

  return (
    <Show when={open()}>
      <aside
        id="ogcode-browser-panel"
        class="hidden lg:flex shrink-0 flex-col relative border-l border-border bg-card min-h-0"
        style={{ width: `${effectiveWidth()}px` }}
        aria-label="Browser panel"
      >
        {/* Resize grip on the panel's left edge. */}
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label="Resize browser panel"
          aria-valuenow={Math.round(effectiveWidth())}
          aria-valuemin={widthCtl.min}
          aria-valuemax={Math.round(widthCtl.max())}
          tabindex="0"
          class="absolute left-0 top-0 bottom-0 w-1.5 -ml-0.5 cursor-col-resize touch-none z-20 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
          onPointerDown={widthCtl.start}
          onKeyDown={widthCtl.nudge}
        />
        <PanelBody sessionId={props.sessionId} onClose={() => setOpen(false)} />
      </aside>
    </Show>
  );
}

function PanelBody(props: { sessionId: string; onClose: () => void }) {
  return (
    <div class="flex flex-col min-h-0 flex-1">
      <div class="flex items-center gap-1.5 px-2 py-1.5 border-b border-border shrink-0">
        <span class="text-micro font-medium text-muted-foreground uppercase tracking-wide mr-1">Browser</span>
        <div class="flex-1" />
        <button
          type="button"
          onClick={props.onClose}
          class="h-7 w-7 flex items-center justify-center rounded-md text-foreground hover:bg-accent-surface focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          aria-label="Close browser panel"
          title="Close browser panel"
        >
          <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M6 18L18 6M6 6l12 12" /></svg>
        </button>
      </div>
      {desktopBrowser() ? <DesktopPane sessionId={props.sessionId} /> : <DesktopUnavailable />}
    </div>
  );
}

// ---- Embedded desktop browser ----

const TOOLBAR_BUTTON =
  'h-7 w-7 shrink-0 flex items-center justify-center rounded-md text-foreground hover:bg-accent-surface focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring';

function DesktopPane(props: { sessionId: string }) {
  const bridge = desktopBrowser();
  const sessionURL = () =>
    sessionPaneState(props.sessionId).browserPanelUrl || DEFAULT_SESSION_PANE_STATE.browserPanelUrl;

  const [tabs, setTabs] = createSignal<DesktopBrowserTab[]>([]);
  const [activeTab, setActiveTab] = createSignal('');
  const [pageURL, setPageURL] = createSignal('');
  const [urlText, setUrlText] = createSignal('');
  const [error, setError] = createSignal('');
  const [ready, setReady] = createSignal(false);

  let placeholder: HTMLDivElement | undefined;
  let addressInput: HTMLInputElement | undefined;
  let destroyed = false;
  // restored flips once the first state tells us whether this session's shell
  // tabs already hold a live page; one on about:blank is sent to the saved URL.
  let restored = false;
  // focusPending flips on New tab: the next state whose active tab changed
  // moves focus to the address bar.
  let focusPending = false;
  let lastBounds: DesktopBounds = { x: 0, y: 0, width: 0, height: 0 };
  let resizeObserver: ResizeObserver | undefined;
  let unsubState: (() => void) | undefined;
  let unsubFocus: (() => void) | undefined;

  const focusAddress = () => {
    addressInput?.focus();
    addressInput?.select();
  };

  const onResult = (st: DesktopBrowserState) => {
    if (!destroyed && st && st.sessionId === props.sessionId) applyState(st);
  };

  const run = (action: Promise<DesktopBrowserState>, failure: string) => {
    action.then(onResult, (e) => {
      if (destroyed) return;
      focusPending = false;
      setError(`${failure}: ${errorText(e)}`);
    });
  };

  const navigateTo = (raw: string) => {
    if (!bridge) return;
    const url = normalizeOmnibox(raw);
    if (!url) return;
    setUrlText(url);
    setError('');
    patchSessionPaneState(props.sessionId, { browserPanelUrl: url });
    run(bridge.navigate(url), 'Could not open page');
  };

  const applyState = (st: DesktopBrowserState) => {
    setReady(true);
    setTabs(Array.isArray(st.tabs) ? st.tabs : []);
    setError(typeof st.error === 'string' ? st.error : '');
    const prevActive = activeTab();
    const nextActive = typeof st.activeTab === 'string' ? st.activeTab : '';
    setActiveTab(nextActive);
    if (focusPending && nextActive && nextActive !== prevActive) {
      focusPending = false;
      queueMicrotask(focusAddress);
    }
    const tabUrl = (Array.isArray(st.tabs) ? st.tabs : []).find((t) => t.id === nextActive)?.url || '';
    const activeUrl = typeof st.url === 'string' && st.url ? st.url : tabUrl;
    const prevUrl = pageURL();
    if (!restored) {
      restored = true;
      setPageURL(activeUrl);
      setUrlText(activeUrl && activeUrl !== 'about:blank' ? activeUrl : '');
      if ((!activeUrl || activeUrl === 'about:blank') && bridge) {
        const start = sessionURL();
        if (start && start !== 'about:blank') {
          setError('');
          run(bridge.navigate(start), 'Could not open page');
        }
      }
      return;
    }
    // Only overwrite the address bar when the active tab's URL really changed,
    // so a title/tab update never clobbers what the user is typing.
    if (activeUrl !== prevUrl) {
      setPageURL(activeUrl);
      setUrlText(activeUrl && activeUrl !== 'about:blank' ? activeUrl : '');
    }
  };

  // The native WebContentsView sits on top of the placeholder at this exact
  // CSS-pixel rect; push a new bound whenever the box moves or resizes.
  const measure = () => {
    if (!bridge || !placeholder || destroyed) return;
    const r = placeholder.getBoundingClientRect();
    const next: DesktopBounds = {
      x: Math.round(r.left),
      y: Math.round(r.top),
      width: Math.round(r.width),
      height: Math.round(r.height),
    };
    if (next.width < 10 || next.height < 10) return;
    if (
      next.x === lastBounds.x &&
      next.y === lastBounds.y &&
      next.width === lastBounds.width &&
      next.height === lastBounds.height
    ) return;
    lastBounds = next;
    bridge.setBounds(next).catch(() => {});
  };

  const newTab = () => {
    if (!bridge) return;
    focusPending = true;
    run(bridge.newTab(), 'Could not open a tab');
  };
  const selectTab = (id: string) => {
    if (!bridge || !id || id === activeTab()) return;
    run(bridge.selectTab(id), 'Could not select tab');
  };
  const closeTab = (id: string) => {
    if (!bridge || !id) return;
    run(bridge.closeTab(id), 'Could not close tab');
  };
  const back = () => { if (bridge) run(bridge.back(), 'Could not go back'); };
  const forward = () => { if (bridge) run(bridge.forward(), 'Could not go forward'); };
  const reload = () => { if (bridge) run(bridge.reload(), 'Could not reload'); };

  const onState = (st: DesktopBrowserState) => {
    // The shell broadcasts every session's changes; only this session's count.
    if (st && st.sessionId === props.sessionId) applyState(st);
  };

  onMount(() => {
    const b = bridge;
    if (!b) return;
    unsubState = b.onState(onState);
    unsubFocus = b.onFocusAddress(focusAddress);
    b.attach(props.sessionId).then(onResult, (e) => {
      if (!destroyed) setError(`Could not attach browser: ${errorText(e)}`);
    });
    resizeObserver = new ResizeObserver(measure);
    if (placeholder) resizeObserver.observe(placeholder);
    window.addEventListener('resize', measure);
    measure();
  });

  onCleanup(() => {
    destroyed = true;
    unsubState?.();
    unsubFocus?.();
    resizeObserver?.disconnect();
    window.removeEventListener('resize', measure);
    desktopBrowser()?.detach(props.sessionId).catch(() => {});
  });

  const submitURL = (e: Event) => {
    e.preventDefault();
    navigateTo(urlText());
  };

  return (
    <div class="flex flex-col min-h-0 flex-1">
      <Show when={tabs().length > 0}>
        <div
          class="flex items-center gap-1 px-2 pt-1.5 pb-1 border-b border-border shrink-0 overflow-x-auto"
          role="tablist"
          aria-label="Browser tabs"
        >
          <For each={tabs()}>
            {(tab) => (
              <div
                class={`group flex items-center min-w-0 max-w-[180px] h-7 rounded-md border shrink-0 transition-colors ${
                  tab.id === activeTab()
                    ? 'border-[color:var(--accent-edge)] bg-primary text-primary-foreground shadow-[inset_0_0_0_1px_var(--accent-edge)]'
                    : 'border-input text-muted-foreground hover:bg-accent-surface hover:text-foreground'
                }`}
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={tab.id === activeTab()}
                  onClick={() => selectTab(tab.id)}
                  title={tab.url && tab.url !== 'about:blank' ? tab.url : tabLabel(tab)}
                  class="min-w-0 flex-1 h-full pl-2 pr-1 text-left text-micro truncate focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-l-md"
                >
                  {tabLabel(tab)}
                </button>
                <button
                  type="button"
                  aria-label="Close tab"
                  title="Close tab"
                  onClick={() => closeTab(tab.id)}
                  class="h-full w-6 flex items-center justify-center rounded-r-md text-[color:inherit] opacity-70 hover:opacity-100 hover:bg-accent-surface focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M6 18L18 6M6 6l12 12" /></svg>
                </button>
              </div>
            )}
          </For>
          <button type="button" aria-label="New tab" title="New tab" onClick={newTab} class={TOOLBAR_BUTTON}>
            <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M12 5v14M5 12h14" /></svg>
          </button>
        </div>
      </Show>

      {/* Evidence strip: this page is the agent's page too. --border-default
          ground with --text-primary ink (bp-evidence in index.css) — no
          muted-on-tint combination that sinks below AA. */}
      <div class="bp-evidence flex items-center gap-1.5 px-2.5 py-1 text-micro font-medium shrink-0 border-b border-border">
        <svg class="w-3.5 h-3.5 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2" aria-hidden="true"><path stroke-linecap="round" stroke-linejoin="round" d="M2.036 12.322a1.012 1.012 0 010-.639C3.423 7.51 7.36 4.5 12 4.5c4.638 0 8.573 3.007 9.963 7.178.07.207.07.431 0 .639C20.577 16.49 16.64 19.5 12 19.5c-4.638 0-8.573-3.007-9.963-7.178z" /><path stroke-linecap="round" stroke-linejoin="round" d="M15 12a3 3 0 11-6 0 3 3 0 016 0z" /></svg>
        <span>You're viewing this page with the agent — actions here are visible to it.</span>
      </div>

      <div class="flex items-center gap-1 px-2 py-1.5 border-b border-border shrink-0">
        <button type="button" aria-label="Back" title="Back" onClick={back} class={TOOLBAR_BUTTON}>
          <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M15 19l-7-7 7-7" /></svg>
        </button>
        <button type="button" aria-label="Forward" title="Forward" onClick={forward} class={TOOLBAR_BUTTON}>
          <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M9 5l7 7-7 7" /></svg>
        </button>
        <button type="button" aria-label="Reload" title="Reload" onClick={reload} class={TOOLBAR_BUTTON}>
          <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M4 4v5h5M20 20v-5h-5M4.6 9A8 8 0 0119 12M19.4 15A8 8 0 015 12" /></svg>
        </button>
        <form onSubmit={submitURL} class="flex items-center gap-1.5 flex-1 min-w-0 ml-0.5">
          <input
            ref={addressInput}
            value={urlText()}
            onInput={(e) => setUrlText((e.currentTarget as HTMLInputElement).value)}
            class="flex-1 min-w-0 h-7 px-2 rounded-md bg-background border border-input text-ui text-foreground placeholder:text-[color:var(--text-tertiary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            aria-label="Address"
            placeholder="Search or enter address"
            spellcheck={false}
          />
          <button
            type="submit"
            class="h-7 px-2.5 rounded-md bg-primary text-primary-foreground text-micro font-medium shrink-0 shadow-[inset_0_0_0_1px_var(--accent-edge)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            Go
          </button>
        </form>
      </div>

      <Show when={error()}>
        <div class="bp-alert px-3 py-1.5 text-meta font-medium border-b border-border shrink-0" role="alert">
          {error()}
        </div>
      </Show>

      <div ref={placeholder} class="flex-1 min-h-0 relative bg-background">
        <Show when={!ready()}>
          <div class="absolute inset-0 flex items-center justify-center text-meta text-muted-foreground">
            Starting built-in browser…
          </div>
        </Show>
      </div>
    </div>
  );
}

function DesktopUnavailable() {
  return (
    <div class="flex flex-col items-center justify-center gap-2 flex-1 px-6 text-center">
      <p class="text-ui text-foreground font-medium">Open the ogcode desktop app for the built-in browser</p>
      <p class="text-meta text-muted-foreground">
        Run <code class="font-mono text-foreground">ogcode app</code> in the project and use the Browser panel there — the agent controls the same page you see, and its actions show here live.
      </p>
    </div>
  );
}
