// Verification page for the compact (Spine) turn — vite.compact-turn-verify.config.ts,
// port 5201. Renders the real CompactTurn against fixtures shaped like the
// transcript stores them, so the plan spine, the struck-through superseded step,
// the live activity line, the answer, the files footer and the turn footer can
// be inspected in one page.
import { For } from 'solid-js';
import { render } from 'solid-js/web';
import CompactTurn from '../components/compact-turn';
import type { MessageWithParts, Part } from '../api/client';
import '../styles/index.css';

let n = 0;
function part(type: Part['type'], data: unknown, at: number): Part {
  const k = ++n;
  return {
    id: `part-${k}`,
    messageId: 'msg',
    sessionId: 'verify-session',
    type,
    data: data as Part['data'],
    createdAt: at,
    updatedAt: at,
  };
}

function textPart(text: string, at: number): Part {
  return part('text', { text }, at);
}

function toolPart(tool: string, state: Record<string, unknown>, at: number): Part {
  return part('tool', { tool, callId: `call-${++n}`, state }, at);
}

function intentPart(steps: { step: string; status: string }[], at: number): Part {
  return toolPart('update_intent', { status: 'completed', input: { steps }, time: { start: at, end: at + 40 } }, at);
}

function userMsg(text: string, at: number): MessageWithParts {
  const id = `msg-user-${++n}`;
  return {
    info: { id, sessionId: 'verify-session', role: 'user', createdAt: at },
    parts: [textPart(text, at)],
  };
}

function assistantMsg(parts: Part[], at: number, extra: Record<string, unknown> = {}): MessageWithParts {
  const id = `msg-asst-${++n}`;
  return {
    info: {
      id,
      sessionId: 'verify-session',
      role: 'assistant',
      finish: 'stop',
      createdAt: at,
      ...extra,
    },
    parts: parts.map((p) => ({ ...p, messageId: id })),
  };
}

const now = Date.now();
const start = now - 62_000;

// A finished turn whose plan was revised twice: the first revision's "Align
// heading sizes" step never appears again, so it is kept and struck through.
const finished: MessageWithParts[] = [
  userMsg('Fix the zero-gap card collision and the heading typography on the student portal pages.', start),
  assistantMsg([
    intentPart([
      { step: 'Scan the student portal pages', status: 'done' },
      { step: 'Align heading sizes', status: 'active' },
      { step: 'Verify the build', status: 'pending' },
    ], start + 4_000),
    toolPart('read', { status: 'completed', input: { path: 'src/pages/tests/TestDetail.tsx' }, output: '…', time: { start: start + 6_000, end: start + 6_200 } }, start + 6_000),
    toolPart('edit', {
      status: 'completed',
      input: { path: 'src/pages/tests/TestDetail.tsx', description: 'Wrap the leaderboard in spacing', edits: [{ at: 12, find: '  <LeaderboardSection />', replace: '  <div class="mt-[22px]">\n    <LeaderboardSection />\n  </div>' }] },
      title: 'edit',
      time: { start: start + 20_000, end: start + 20_300 },
    }, start + 20_000),
  ], start + 3_000),
  assistantMsg([
    intentPart([
      { step: 'Scan the student portal pages', status: 'done' },
      { step: 'Fix the card gap', status: 'active' },
      { step: 'Verify the build', status: 'pending' },
    ], start + 32_000),
    toolPart('edit', {
      status: 'completed',
      input: { path: 'src/pages/tests/TestDetail.tsx', description: 'Align the heading scale', edits: [{ at: 40, find: '.card h2 { font-size: 17px; }', replace: '.card h2 { font-size: 15px; }' }] },
      title: 'edit',
      time: { start: start + 34_000, end: start + 34_400 },
    }, start + 34_000),
  ], start + 31_000),
  assistantMsg([
    intentPart([
      { step: 'Scan the student portal pages', status: 'done' },
      { step: 'Fix the card gap', status: 'done' },
      { step: 'Verify the build', status: 'done' },
    ], start + 52_000),
    textPart(
      'Fixed the zero-gap card collision and the heading mismatch in `TestDetail.tsx`.\n\n' +
      '- Wrapped `LeaderboardSection` in `mt-[22px]` so it no longer touches the instructions card.\n' +
      '- Aligned all three headings to the 15px app scale.\n\n' +
      '`tsc --noEmit`, `eslint` and `vitest run` — 35 tests passed.',
      start + 60_000,
    ),
  ], start + 51_000, { ttftMs: 1_240, delivery: { ttftMs: 1_240, firstTokenKind: 'text' }, skills: ['ogcode-knowledge'] }),
];

// A turn still running: one active step, a bash call in flight, no answer yet.
const live: MessageWithParts[] = [
  userMsg('Run the test suite and fix whatever fails.', now - 14_000),
  assistantMsg([
    intentPart([
      { step: 'Run the test suite', status: 'active' },
      { step: 'Fix the failing tests', status: 'pending' },
    ], now - 13_000),
    toolPart('bash', {
      status: 'running',
      input: { command: 'pnpm vitest run' },
      title: 'bash',
      time: { start: now - 12_000 },
    }, now - 12_000),
  ], now - 13_500),
];

// A finished turn with no plan at all: the header alone reports its span.
const plain: MessageWithParts[] = [
  userMsg('What does this project do?', now - 26_000),
  assistantMsg([textPart('A browser-native coding agent that runs entirely on your machine.', now - 20_000)], now - 21_000, {
    ttftMs: 860,
    delivery: { ttftMs: 860 },
  }),
];

function Harness() {
  return (
    <div class="min-h-dvh w-full bg-[color:var(--bg-base)] text-[color:var(--text-primary)]">
      <div class="mx-auto w-full max-w-[760px] px-6 pt-10 pb-24">
        <h1 class="text-ui font-semibold mb-1">Compact turn — Spine</h1>
        <p class="text-meta text-[color:var(--text-muted)] mb-6">
          finished turn with a revised plan · live turn · finished turn with no plan
        </p>
        <div class="chat-flow">
          <For each={[finished, live, plain]}>
            {(turn, i) => <CompactTurn turn={turn} live={i() === 1} />}
          </For>
        </div>
      </div>
    </div>
  );
}

const theme = new URLSearchParams(location.search).get('theme') === 'light' ? 'light' : 'dark';
document.documentElement.dataset.theme = theme;
document.documentElement.style.colorScheme = theme;

render(() => <Harness />, document.getElementById('root')!);
