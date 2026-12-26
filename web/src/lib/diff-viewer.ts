import { createSignal } from 'solid-js';

// The side-panel diff viewer has two screens: the FILES list (this
// session's mutated files only — never the workspace's uncommitted
// files) and ONE file's DIFF. A request in this module means the panel
// is on the DIFF screen for that file; no request means the FILES list.
// A transcript click (the compact turn's end-of-turn list, a write/edit
// tool row) sets a request and opens the panel straight onto the DIFF
// screen. A click on a FILES row sets a request too — the same swap,
// panel already open. The panel's back button (and folding the panel,
// and the header toggle) clear the request, landing back on FILES.
//
// A request carries the call's own before/after texts when the caller has
// them, so a file the cumulative baseline cannot diff yet (first mutated
// before a baseline existed, a failed/running edit's intended hunks) still
// shows exactly what the click promised. Those texts are the fallback;
// the panel prefers the cumulative detail from the server when it has one.
export interface DiffViewRequest {
  sessionId: string;
  path: string;
  oldText?: string;
  newText?: string;
  mode?: 'create' | 'edit' | 'overwrite' | 'delete';
  omitted?: boolean;
}

const [request, setRequest] = createSignal<DiffViewRequest | null>(null);

export function diffViewRequest(): DiffViewRequest | null {
  return request();
}

export function openDiffViewer(req: DiffViewRequest): void {
  if (!req.sessionId || !req.path) return;
  setRequest(req);
}

// clearDiffViewRequest drops the current request — the panel folds, the
// header toggle (re)opens onto the file list, the DIFF screen's back
// button returns to the list, or the active session changes away from
// the request's session.
export function clearDiffViewRequest(sessionId?: string): void {
  const cur = request();
  if (!cur) return;
  if (sessionId && cur.sessionId !== sessionId) return;
  setRequest(null);
}
