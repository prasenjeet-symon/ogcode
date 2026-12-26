import { createStore } from 'solid-js/store';
import { getSessionPaneState, setSessionPaneState, type SessionPaneState } from '../api/client';

// The right-hand Browser panel is part of a session, not the project: whether
// it is open and the page it last showed live here keyed by session id, loaded
// from the server on session switch. Until a session's read lands (or when it
// has never stored one) it rests closed.
export const DEFAULT_SESSION_PANE_STATE: SessionPaneState = {
  browserPanelCollapsed: true,
  browserPanelUrl: 'https://example.com/',
  changesPanelCollapsed: true,
};

interface PaneEntry extends SessionPaneState {
  loaded: boolean;
}

const [entries, setEntries] = createStore<Record<string, PaneEntry>>({});
const inflight = new Map<string, Promise<void>>();
// Per-session write counter so a slow read or write cannot overwrite a newer
// local state.
const versions = new Map<string, number>();

function normalize(stored: Partial<SessionPaneState>): SessionPaneState {
  return {
    browserPanelCollapsed: stored.browserPanelCollapsed !== false,
    browserPanelUrl: stored.browserPanelUrl || DEFAULT_SESSION_PANE_STATE.browserPanelUrl,
    changesPanelCollapsed: stored.changesPanelCollapsed !== false,
  };
}

export function sessionPaneState(sessionId: string): SessionPaneState {
  return entries[sessionId] ?? DEFAULT_SESSION_PANE_STATE;
}

// loadSessionPaneState fetches one session's stored Browser panel state. Every
// session switch calls it; a read already in flight for the same session is
// shared rather than duplicated.
export function loadSessionPaneState(sessionId: string): Promise<void> {
  if (!sessionId) return Promise.resolve();
  const existing = inflight.get(sessionId);
  if (existing) return existing;
  const mine = versions.get(sessionId) ?? 0;
  const p = getSessionPaneState(sessionId)
    .then(
      (stored) => {
        if ((versions.get(sessionId) ?? 0) !== mine) {
          // A local fold/change landed while the read was in flight: keep it.
          setEntries(sessionId, { ...sessionPaneState(sessionId), loaded: true });
          return;
        }
        setEntries(sessionId, { ...normalize(stored), loaded: true });
      },
      () => {
        // Keep the defaults: a server that cannot answer must not block the UI.
        setEntries(sessionId, { ...sessionPaneState(sessionId), loaded: true });
      },
    )
    .finally(() => {
      inflight.delete(sessionId);
    });
  inflight.set(sessionId, p);
  return p;
}

// applyRemoteSessionPaneState folds a server-broadcast panel state (the
// agent's browser_panel tool, a pane auto-open, or another tab's toggle)
// into the store. It bumps the write version so an in-flight load/patch
// cannot overwrite the newer remote state. A partial payload merges into
// what the session currently shows.
export function applyRemoteSessionPaneState(sessionId: string, state: Partial<SessionPaneState>): void {
  if (!sessionId) return;
  versions.set(sessionId, (versions.get(sessionId) ?? 0) + 1);
  const current = sessionPaneState(sessionId);
  setEntries(sessionId, {
    browserPanelCollapsed: state.browserPanelCollapsed ?? current.browserPanelCollapsed,
    browserPanelUrl: state.browserPanelUrl || current.browserPanelUrl,
    changesPanelCollapsed: state.changesPanelCollapsed ?? current.changesPanelCollapsed,
    loaded: true,
  });
}

// openChangesPanel opens the diff viewer panel for a session and closes the
// Browser panel (the two right-hand panels never share the column). Local
// only: the open flag persists as before, but the file being viewed does
// not — a reload rests on the empty viewer, not a stale diff.
export function openDiffPanel(sessionId: string): void {
  if (!sessionId) return;
  patchSessionPaneState(sessionId, { changesPanelCollapsed: false, browserPanelCollapsed: true });
}

// patchSessionPaneState records a partial change for one session. The signal
// moves at once so the panel never waits on the round trip; a failed write
// restores what it showed before.
export function patchSessionPaneState(sessionId: string, patch: Partial<SessionPaneState>): void {
  if (!sessionId) return;
  const had = entries[sessionId];
  const previous: PaneEntry | null = had ? { ...had } : null;
  const previousState = sessionPaneState(sessionId);
  const mine = (versions.get(sessionId) ?? 0) + 1;
  versions.set(sessionId, mine);
  setEntries(sessionId, { ...previousState, ...patch, loaded: had?.loaded ?? false });
  setSessionPaneState(sessionId, patch).then(
    (stored) => {
      if ((versions.get(sessionId) ?? 0) !== mine) return;
      setEntries(sessionId, { ...normalize(stored), loaded: true });
    },
    () => {
      if ((versions.get(sessionId) ?? 0) !== mine) return;
      setEntries(sessionId, previous ?? { ...DEFAULT_SESSION_PANE_STATE, loaded: true });
    },
  );
}
