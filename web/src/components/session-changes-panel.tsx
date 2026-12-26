import { createEffect, createSignal, on, onCleanup, onMount, Show, For } from 'solid-js';
import {
  getSessionChangeDetail, getSessionChanges,
  type SessionChange, type SessionChangeDetail,
} from '../api/client';
import { createSidebarWidth } from '../lib/sidebar-width';
import { patchSessionPaneState, sessionPaneState } from '../lib/session-pane-state';
import { clearDiffViewRequest, diffViewRequest, openDiffViewer } from '../lib/diff-viewer';
import FileDiff from './file-diff';

// The right-hand diff panel has TWO screens, never both at once:
//
//   1. FILES — the list of files mutated in this session (the server's
//      cumulative changes, with +n −n). This is where the header toggle
//      lands. It lists ONLY this session's mutations — never the
//      workspace's uncommitted files; that list lives in the Changes
//      screen, not here.
//   2. DIFF — one file's full GitHub-style diff (the cumulative
//      baseline-vs-disk diff, falling back to a transcript click's own
//      call texts), with a back button to the FILES screen.
//
// Clicking a file in the list swaps FILES → DIFF for that file. Clicking
// a file anywhere in the transcript — an end-of-turn changed-files row
// (compact-turn.tsx) or a write/edit tool row (message-item.tsx) — opens
// the panel directly on DIFF for that file. Folding the panel clears the
// selection; the header toggle also clears it, so opening from the header
// always lands on FILES. It folds per session (changesPanelCollapsed)
// and resizes from its left edge like the Browser panel, with which it
// is mutually exclusive.
//
// Polling (5s while open, list, and the viewed file's detail) must never
// flicker: a refetch keeps the settled payload on screen and an identical
// payload settles to the SAME object, so nothing re-renders. A spinner
// shows only before the first load lands — never in place of content
// already on screen (the old createResource gates flipped to their
// loading fallbacks on every poll, blanking the panel each interval).
//
// Changed-file counts live in a module signal keyed by session id so the
// header toggle can badge the active session without owning the panel's
// fetch: the panel updates it on every list fetch (mount, open, poll).

const [counts, setCounts] = createSignal<Record<string, number>>({});

export function sessionChangesCount(sessionId: string): number {
  return counts()[sessionId] ?? 0;
}

function setSessionChangesCount(sessionId: string, n: number): void {
  setCounts((prev) => (prev[sessionId] === n ? prev : { ...prev, [sessionId]: n }));
}

function statusOf(status: SessionChange['status']): { letter: string; title: string; color: string } {
  if (status === 'created') return { letter: 'A', title: 'Created', color: 'var(--success)' };
  if (status === 'deleted') return { letter: 'D', title: 'Deleted', color: 'var(--danger)' };
  return { letter: 'M', title: 'Modified', color: 'var(--warning)' };
}

function baseNameOf(path: string): string {
  const trimmed = path.replace(/\/+$/, '');
  return trimmed.split('/').pop() || path;
}

function dirOf(path: string): string {
  const trimmed = path.replace(/\/+$/, '');
  const i = trimmed.lastIndexOf('/');
  return i > 0 ? trimmed.slice(0, i) : '';
}

// Identical poll payloads must settle to the identical object: returning
// `prev` skips the set, so Solid never re-renders the list/diff.
function sameChanges(a: SessionChange[], b: SessionChange[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    const x = a[i], y = b[i];
    if (x.path !== y.path || x.status !== y.status || x.adds !== y.adds || x.dels !== y.dels ||
        x.changes !== y.changes || !!x.diffOmitted !== !!y.diffOmitted) return false;
  }
  return true;
}

function sameDetail(a: SessionChangeDetail, b: SessionChangeDetail): boolean {
  return a.path === b.path && a.status === b.status && a.oldText === b.oldText &&
    a.newText === b.newText && !!a.truncated === !!b.truncated && !!a.diffOmitted === !!b.diffOmitted;
}

const Spinner = (props: { class?: string }) => (
  <div class={`border-2 border-[color:var(--accent-fg)] border-t-transparent rounded-full animate-spin ${props.class ?? 'w-3.5 h-3.5'}`} />
);

export default function SessionChangesPanel(props: { sessionId: string }) {
  return (
    <Show when={props.sessionId} keyed>
      {(sessionId) => <SessionChangesPanelBody sessionId={sessionId} />}
    </Show>
  );
}

function SessionChangesPanelBody(props: { sessionId: string }) {
  const open = () => !sessionPaneState(props.sessionId).changesPanelCollapsed;
  const setOpen = (v: boolean) => {
    patchSessionPaneState(props.sessionId, { changesPanelCollapsed: !v });
    // Folding the viewer drops what it was showing: reopening rests on
    // the file list (the header toggle clears the request too).
    if (!v) clearDiffViewRequest(props.sessionId);
  };

  // Right-edge panel, resized from its left edge — same viewport ceiling
  // logic as the Browser panel: the panel may grow until only a minimum
  // chat column remains, re-clamped whenever the window/sidebar moves.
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
  const widthCtl = createSidebarWidth({ key: 'ogcode-changes-panel-width', min: 320, defaultWidth: 480, invert: true, maxForViewport });
  const effectiveWidth = () => Math.min(widthCtl.width(), widthCtl.max());
  createEffect(() => {
    if (widthCtl.width() > widthCtl.max()) widthCtl.setWidth(widthCtl.max());
  });

  // A viewer request for another session is not this panel's to show.
  // The request IS the screen switch: present → DIFF screen, absent →
  // FILES screen.
  const request = () => {
    const r = diffViewRequest();
    return r && r.sessionId === props.sessionId ? r : null;
  };
  const showDiff = () => request() !== null;

  // --- The session list -------------------------------------------------
  // Fetched on mount (seeding the header badge even while the panel is
  // closed), refetched when the panel opens, and polled while it stays
  // open so a running turn's edits appear without a remount. `null`
  // means "never landed" — the only state that shows a spinner.
  const [changes, setChanges] = createSignal<SessionChange[] | null>(null);
  let listSeq = 0;
  const loadChanges = () => {
    const mine = ++listSeq;
    return getSessionChanges(props.sessionId).then(
      (r) => {
        if (mine !== listSeq) return;
        const next = r.changes ?? [];
        setSessionChangesCount(props.sessionId, next.length);
        setChanges((prev) => (prev && sameChanges(prev, next) ? prev : next));
      },
      () => { /* keep whatever is on screen; the next poll retries */ },
    );
  };
  onMount(() => { void loadChanges(); });
  createEffect(
    on(open, (isOpen) => {
      if (!isOpen) return;
      void loadChanges();
      const t = setInterval(() => { void loadChanges(); }, 5000);
      onCleanup(() => clearInterval(t));
    }),
  );

  // --- The viewed file's cumulative detail ------------------------------
  // Settled per request key (session + path): `data: null` means the
  // server has no baseline for the file (404), so the request's own call
  // texts render instead. A poll that lands identical bytes keeps the
  // settled object — the diff on screen is not touched.
  const detailKey = () => {
    const r = request();
    return r ? `${props.sessionId}\n${r.path}` : null;
  };
  const [detailState, setDetailState] = createSignal<{ key: string; data: SessionChangeDetail | null } | null>(null);
  const settledDetail = (): SessionChangeDetail | null | undefined => {
    const key = detailKey();
    const ds = detailState();
    return key && ds && ds.key === key ? ds.data : undefined;
  };
  let detailSeq = 0;
  const loadDetail = (key: string) => {
    const mine = ++detailSeq;
    const [id, file] = key.split('\n');
    return getSessionChangeDetail(id, file).then(
      (data) => {
        if (mine !== detailSeq || detailKey() !== key) return;
        setDetailState((prev) =>
          prev && prev.key === key && prev.data && sameDetail(prev.data, data) ? prev : { key, data });
      },
      () => {
        if (mine !== detailSeq || detailKey() !== key) return;
        // No baseline (404) or a failed fetch: the request's fallback
        // texts render. Settling keeps the spinner from spinning forever.
        setDetailState((prev) => (prev && prev.key === key && prev.data === null ? prev : { key, data: null }));
      },
    );
  };
  const diffScrollRef: { el?: HTMLDivElement } = {};
  createEffect(
    on(
      () => request()?.path,
      (path) => {
        const key = detailKey();
        if (!path || !key) {
          setDetailState(null);
          return;
        }
        // New file: nothing settled for it yet (the fallback texts, when
        // the click carried them, render meanwhile — see view()).
        setDetailState((prev) => (prev && prev.key === key ? prev : null));
        void loadDetail(key);
        const t = setInterval(() => { void loadDetail(key); }, 5000);
        onCleanup(() => clearInterval(t));
        // A newly viewed file's diff restarts at the top.
        queueMicrotask(() => {
          if (diffScrollRef.el) diffScrollRef.el.scrollTop = 0;
        });
      },
    ),
  );

  // Clicking a row in the FILES list swaps to the DIFF screen for that
  // file, asking for the cumulative session diff. The panel is already
  // open — it stays open, on the new screen.
  const pickSessionFile = (path: string) => {
    openDiffViewer({ sessionId: props.sessionId, path });
  };
  // Back from DIFF to FILES: drop the request (the list is still loaded
  // underneath — polls kept it fresh while the diff was up).
  const backToList = () => clearDiffViewRequest(props.sessionId);

  const selectedChange = () => {
    const r = request();
    if (!r) return undefined;
    return (changes() ?? []).find((c) => c.path === r.path);
  };

  // What renders: the server's cumulative texts when the detail landed,
  // else the clicked call's own. The mode/label follow the same source —
  // a detail's status, else the status implied by the request's fallback.
  const view = () => {
    const r = request();
    if (!r) return null;
    const d = settledDetail();
    if (d) {
      const dst = statusOf(d.status);
      return {
        path: d.path,
        status: d.status,
        letter: dst.letter,
        title: dst.title,
        color: dst.color,
        adds: selectedChange()?.adds,
        dels: selectedChange()?.dels,
        changes: selectedChange()?.changes,
        diffOmitted: d.diffOmitted,
        oldText: d.oldText ?? '',
        newText: d.newText ?? '',
        mode: (d.status === 'created' ? 'create' : d.status === 'deleted' ? 'delete' : 'edit') as 'create' | 'edit' | 'delete',
        truncated: d.truncated,
      };
    }
    const sel = selectedChange();
    const mode = r.mode ?? (sel ? (sel.status === 'created' ? 'create' : sel.status === 'deleted' ? 'delete' : 'edit') : 'edit');
    const vst = statusOf(sel?.status ?? (mode === 'create' ? 'created' : mode === 'delete' ? 'deleted' : 'modified'));
    return {
      path: r.path,
      status: sel?.status ?? (mode === 'create' ? 'created' : mode === 'delete' ? 'deleted' : 'modified'),
      letter: vst.letter,
      title: vst.title,
      color: vst.color,
      adds: sel?.adds,
      dels: sel?.dels,
      changes: sel?.changes,
      diffOmitted: r.omitted ?? sel?.diffOmitted,
      oldText: r.oldText ?? '',
      newText: r.newText ?? '',
      mode: mode as 'create' | 'edit' | 'overwrite' | 'delete',
      truncated: false,
    };
  };

  // The diff is ready when its detail settled, or when the click itself
  // carried fallback texts (they render at once — no spinner flash while
  // the cumulative detail is in flight).
  const diffReady = () => {
    if (settledDetail() !== undefined) return true;
    const r = request();
    return !!r && (!!r.oldText || !!r.newText || !!r.omitted);
  };

  const close = () => setOpen(false);

  // The FILES list keeps its scroll position across a trip to DIFF and
  // back: the container unmounts on the swap, so restore on mount.
  const [listScrollTop, setListScrollTop] = createSignal(0);
  const listRef = (el: HTMLDivElement) => {
    queueMicrotask(() => { el.scrollTop = listScrollTop(); });
  };

  return (
    <Show when={open()}>
      <aside
        id="ogcode-changes-panel"
        data-screen={showDiff() ? 'diff' : 'files'}
        class="hidden lg:flex shrink-0 flex-col relative border-l border-border bg-card min-h-0"
        style={{ width: `${effectiveWidth()}px` }}
        aria-label="Diff viewer panel"
      >
        {/* Resize grip on the panel's left edge. */}
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label="Resize diff viewer panel"
          aria-valuenow={Math.round(effectiveWidth())}
          aria-valuemin={widthCtl.min}
          aria-valuemax={Math.round(widthCtl.max())}
          tabindex="0"
          class="absolute left-0 top-0 bottom-0 w-1.5 -ml-0.5 cursor-col-resize touch-none z-20 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
          onPointerDown={widthCtl.start}
          onKeyDown={widthCtl.nudge}
        />
        <div class="flex items-center gap-1.5 px-2 py-1.5 border-b border-border shrink-0">
          <Show
            when={showDiff()}
            fallback={<span class="text-micro font-medium text-muted-foreground uppercase tracking-wide mr-1">Diff</span>}
          >
            <button
              type="button"
              onClick={backToList}
              class="h-7 w-7 flex items-center justify-center rounded-md text-foreground hover:bg-accent-surface focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              aria-label="Back to changed files"
              title="Back to changed files"
            >
              <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M15 18l-6-6 6-6" /></svg>
            </button>
            <Show when={request()}>
              {(r) => (
                <span class="min-w-0 truncate font-mono text-meta text-foreground" title={r().path}>
                  {r().path.split('/').pop() || r().path}
                </span>
              )}
            </Show>
          </Show>
          <div class="flex-1" />
          <button
            type="button"
            onClick={close}
            class="h-7 w-7 flex items-center justify-center rounded-md text-foreground hover:bg-accent-surface focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            aria-label="Close diff viewer panel"
            title="Close diff viewer panel"
          >
            <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M6 18L18 6M6 6l12 12" /></svg>
          </button>
        </div>

        <Show
          when={showDiff()}
          fallback={
            /* SCREEN 1 — FILES: every file mutated in this session, and
               only those. The whole panel height is the list. */
            <div
              ref={listRef}
              onScroll={(e) => setListScrollTop((e.currentTarget as HTMLDivElement).scrollTop)}
              class="flex-1 min-h-0 overflow-y-auto"
              aria-label="Files mutated in this session"
            >
              <Show
                when={changes() !== null}
                fallback={
                  <div class="flex items-center gap-2 px-3 py-2.5 text-meta text-[color:var(--text-muted)]">
                    <Spinner /> Loading files…
                  </div>
                }
              >
                <Show
                  when={(changes() ?? []).length > 0}
                  fallback={
                    <p class="px-3 py-2.5 text-meta text-[color:var(--text-muted)] leading-relaxed">
                      No files mutated in this session.
                    </p>
                  }
                >
                  <div class="sticky top-0 z-[1] px-3 py-1.5 bg-card text-micro font-semibold uppercase tracking-wide text-[color:var(--text-muted)]">
                    Mutated in this session · {(changes() ?? []).length}
                  </div>
                  <For each={changes()}>
                    {(c) => {
                      const st = statusOf(c.status);
                      return (
                        <button
                          type="button"
                          data-diff-path={c.path}
                          data-diff-source="session"
                          onClick={() => pickSessionFile(c.path)}
                          title={`${c.path} — view diff`}
                          class="w-full h-7 pointer-coarse:h-9 px-3 flex items-center gap-2 text-left hover:bg-secondary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
                        >
                          <span class="shrink-0 w-3.5 text-center font-mono text-micro font-bold" style={{ color: st.color }} title={st.title}>{st.letter}</span>
                          <span class="shrink-0 max-w-[55%] truncate text-ui text-foreground">{baseNameOf(c.path)}</span>
                          <span class="min-w-0 flex-1 truncate text-micro font-mono text-[color:var(--text-muted)]">{dirOf(c.path)}</span>
                          <Show when={!c.diffOmitted}>
                            <span class="shrink-0 font-mono text-micro tabular-nums">
                              <span style={{ color: 'var(--success)' }}>+{c.adds}</span>{' '}
                              <span style={{ color: 'var(--danger)' }}>−{c.dels}</span>
                            </span>
                          </Show>
                          <Show when={(c.changes ?? 0) > 1}>
                            <span class="shrink-0 text-micro text-[color:var(--text-muted)]">{c.changes} changes</span>
                          </Show>
                        </button>
                      );
                    }}
                  </For>
                </Show>
              </Show>
            </div>
          }
        >
          {/* SCREEN 2 — DIFF: the selected file's full diff, panel-high. */}
          <Show when={view()}>
            {(v) => (
              <div class="flex-1 min-h-0 flex flex-col">
                <div class="shrink-0 px-3 py-2 border-b border-[color:var(--border-subtle)] flex flex-col gap-1">
                  <p class="font-mono text-meta break-all leading-snug" title={v().path}>{v().path}</p>
                  <p class="flex items-center gap-2 text-micro text-[color:var(--text-muted)]">
                    <span class="font-mono font-bold" style={{ color: v().color }}>{v().letter}</span>
                    <span>{v().title}</span>
                    <Show when={v().adds != null && !v().diffOmitted}>
                      <span class="font-mono tabular-nums">
                        <span style={{ color: 'var(--success)' }}>+{v().adds}</span>{' '}
                        <span style={{ color: 'var(--danger)' }}>−{v().dels}</span>
                      </span>
                    </Show>
                    <Show when={v().diffOmitted}><span>too large</span></Show>
                    <Show when={(v().changes ?? 0) > 1}><span>· {v().changes} changes</span></Show>
                  </p>
                </div>
                <div ref={(el) => { diffScrollRef.el = el; }} data-diff-body class="flex-1 min-h-0 overflow-y-auto p-3">
                  <Show
                    when={diffReady()}
                    fallback={
                      <div class="flex items-center justify-center gap-2 text-meta text-[color:var(--text-muted)] py-10">
                        <Spinner /> Loading diff…
                      </div>
                    }
                  >
                    <FileDiff
                      oldText={('oldText' in v() ? v().oldText : undefined) ?? ''}
                      newText={('newText' in v() ? v().newText : undefined) ?? ''}
                      mode={('mode' in v() ? v().mode : undefined) ?? 'edit'}
                      omitted={v().diffOmitted}
                    />
                    <Show when={v().truncated}>
                      <p class="mt-2 text-micro text-[color:var(--text-muted)]">Diff truncated.</p>
                    </Show>
                  </Show>
                </div>
              </div>
            )}
          </Show>
        </Show>
      </aside>
    </Show>
  );
}
