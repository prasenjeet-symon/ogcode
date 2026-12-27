import { render } from 'solid-js/web';
import { createSignal } from 'solid-js';
import BoardPostsPanel from './components/board-posts-panel';
import type { BoardHandle, BoardPost } from './api/client';
import './styles/index.css';

// Visual harness for the Agents page's Posts panel: a stand-in graph area so the
// panel sits where it does in the app, with sample posts covering every row
// shape (user post, long post, broadcast, addressed agent note). Query flags:
// ?collapsed=1 starts folded, ?empty=1 shows the empty state, ?error=1 the
// error strip, ?light=1 the light theme.

const q = new URLSearchParams(location.search);
if (q.get('light')) {
  document.documentElement.dataset.theme = 'light';
  document.documentElement.style.colorScheme = 'light';
}
if (q.get('collapsed')) localStorage.setItem('ogcode.boardPosts.collapsed', '1');
else localStorage.setItem('ogcode.boardPosts.collapsed', '0');

const now = Date.now();
const ago = (min: number) => new Date(now - min * 60000).toISOString();

const agents: BoardHandle[] = [
  { id: 'u', handle: 'user', status: 'idle', createdAt: ago(60), updatedAt: ago(60) },
  { id: 'p', handle: 'orchestrator', status: 'running', createdAt: ago(55), updatedAt: ago(55) },
  { id: 'a', handle: 'auth-api', status: 'running', createdAt: ago(40), updatedAt: ago(40) },
  { id: 'b', handle: 'ui-shell', status: 'running', createdAt: ago(38), updatedAt: ago(38) },
  { id: 'c', handle: 'db-migrations', status: 'idle', createdAt: ago(30), updatedAt: ago(30) },
  { id: 'd', handle: 'docs-pass', status: 'done', createdAt: ago(20), updatedAt: ago(20) },
];

const sample: BoardPost[] = [
  { seq: 1, id: 'p1', topic: 'contract', from: 'orchestrator', to: 'auth-api', text: 'Session cookie name is og_session on the auth routes — do not rename it.', createdAt: ago(42) },
  { seq: 2, id: 'p2', topic: 'contract', from: 'auth-api', text: 'Token refresh endpoint is POST /api/auth/refresh, returns { token, expiresAt }. Everything else stays as is.', createdAt: ago(31) },
  { seq: 3, id: 'p3', topic: 'handoff', from: 'ui-shell', to: 'orchestrator', text: "The sidebar fold is wired to the per-project route now. I'm moving on to the settings nav; the old localStorage key still wins on a cold load, so please check it on your side before we ship.", createdAt: ago(18) },
  { seq: 4, id: 'p4', topic: 'build', from: 'orchestrator', text: 'Build is green on main after the lockfile bump.', createdAt: ago(12) },
  { seq: 5, id: 'p5', topic: 'contract', from: 'user', text: 'Keep the error copy sentence-case and do not add a prefix.', createdAt: ago(6) },
  { seq: 6, id: 'p6', topic: 'blocked', from: 'db-migrations', to: 'orchestrator', text: 'Waiting on migration 093 — the lock is held by the previous run.', createdAt: ago(2) },
];

function Harness() {
  const [posts] = createSignal(q.get('empty') ? [] : sample);
  const [note, setNote] = createSignal('');
  return (
    <div class="flex h-dvh w-full">
      <main class="flex-1 flex flex-col min-w-0 bg-background">
        <header class="h-11 shrink-0 border-b border-[color:var(--border-subtle)] flex items-center px-3.5 gap-2">
          <h1 class="text-ui font-medium truncate">Agents</h1>
        </header>
        <div class="flex-1 min-h-0 overflow-hidden px-4 py-4">
          <div class="w-full h-full rounded-lg border border-dashed border-[color:var(--border-subtle)] flex items-center justify-center text-meta text-[color:var(--text-tertiary)]">
            agent graph
            <span class="ml-2 text-micro">{note()}</span>
          </div>
        </div>
        <BoardPostsPanel
          posts={posts()}
          agents={agents}
          loaded={true}
          error={q.get('error') ? 'Could not reach the board: connection refused.' : ''}
          now={now}
          onSend={async (body) => {
            const line = `Queued for ${body.to ?? 'everyone'} · topic #${body.topic ?? 'general'}`;
            setNote(line);
            return line;
          }}
          onRetry={() => setNote('retry')}
        />
      </main>
    </div>
  );
}

render(() => <Harness />, document.getElementById('root')!);
