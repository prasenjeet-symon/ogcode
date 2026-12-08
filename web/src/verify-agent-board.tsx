// The Agents board, driven with a real mouse (vite.agent-board-verify.config.ts,
// /agent-board-verify.html).
//
// The hover tooltip is a DOM element teleported over a canvas: it is the one
// piece of the board whose behaviour pointer-driven tests cannot see by reading
// code. This page mounts the real AgentBoardGraph over a mock roster so a
// script can zoom, place the pointer on a dot and watch whether `.abg-tip` is
// there — the same page before and after a fix.
import { createSignal } from 'solid-js';
import { render } from 'solid-js/web';
import AgentBoardGraph from './components/agent-board-graph';
import { buildTree } from './lib/board-tree';
import type { BoardHandle } from './api/client';
import './styles/index.css';

const created = new Date(Date.now() - 42 * 60 * 1000).toISOString();

function h(id: string, extra: Partial<BoardHandle>): BoardHandle {
  return { id, handle: id, status: 'running', createdAt: created, updatedAt: created, ...extra };
}

// Two families (one nested three deep) and two lone sessions: enough to get a
// family cell, a chip card, every status hue, and a blocked agent's taller
// tooltip on one screen.
const handles: BoardHandle[] = [
  h('orch', {
    kind: 'session',
    status: 'running',
    sessionId: 'ses-orch',
    title: 'Refactor the ingest pipeline',
    model: 'gpt-5-codex',
  }),
  h('worker-a', {
    kind: 'teammate',
    status: 'running',
    sessionId: 'ses-a',
    spawnedBy: 'orch',
    title: 'Rewrite the parser',
    model: 'claude-sonnet',
    workload: 'write-heavy',
    complexity: 'hard',
  }),
  h('worker-b', {
    kind: 'task',
    status: 'done',
    sessionId: 'ses-b',
    spawnedBy: 'orch',
    title: 'Audit the retry path',
    workload: 'read-heavy',
  }),
  h('worker-c', {
    kind: 'teammate',
    status: 'idle',
    sessionId: 'ses-c',
    spawnedBy: 'worker-a',
    title: 'Check the cache keys',
  }),
  h('audit', {
    kind: 'session',
    status: 'running',
    sessionId: 'ses-audit',
    title: 'Server event audit',
    waiting: true,
  }),
  h('audit-kid', {
    kind: 'teammate',
    status: 'stale',
    sessionId: 'ses-audit-kid',
    spawnedBy: 'audit',
    title: 'Trace capture() call sites',
  }),
  h('solo-1', { kind: 'session', status: 'idle', sessionId: 'ses-solo-1', title: 'Docs indexer' }),
  h('solo-2', { kind: 'session', status: 'stopped', sessionId: 'ses-solo-2' }),
];

const rows = buildTree(handles);

function Harness() {
  const [now] = createSignal(Date.now());
  return (
    <div class="h-dvh w-full flex flex-col bg-[color:var(--bg-base)] text-[color:var(--text-primary)]">
      <header class="flex items-baseline gap-3 px-5 py-3 border-b border-[color:var(--border-subtle)]">
        <h1 class="text-ui font-semibold">agent board — hover tooltip</h1>
        <p class="text-meta text-[color:var(--text-muted)]">
          drive a real pointer at a dot; `.abg-tip` is the dialog under test
        </p>
      </header>
      <div class="relative flex-1 min-h-0">
        <AgentBoardGraph
          rows={rows}
          isMe="ses-orch"
          now={now()}
          stopArmed={null}
          stopping={new Set()}
          onOpen={() => {}}
          onStop={() => {}}
        />
      </div>
    </div>
  );
}

render(() => <Harness />, document.getElementById('root')!);
