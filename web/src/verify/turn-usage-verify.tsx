// Verification page for the per-turn skill/MCP footer (vite.turn-usage-verify.config.ts,
// port 5199). Renders the real MessageItem against fixture messages so the
// footer can be inspected in every state it can take: skills only, MCP only,
// both, neither, and a list long enough to truncate.
import { For, type JSX } from 'solid-js';
import { render } from 'solid-js/web';
import MessageItem from '../components/message-item';
import type { MessageWithParts } from '../api/client';
import '../styles/index.css';

function Note(props: { children: JSX.Element }) {
  return (
    <div class="mt-7 mb-1.5 flex items-center gap-2 text-[10px] uppercase tracking-[.1em] text-[color:var(--text-muted)]">
      <span class="shrink-0">{props.children}</span>
      <span class="flex-1 h-px bg-[color:var(--border-subtle)]" />
    </div>
  );
}

let n = 0;
function assistant(opts: {
  text: string;
  ttftMs?: number;
  skills?: string[];
  mcpServers?: string[];
  continuity?: { summarizedAt?: number; memoryAt?: number };
  ageMs?: number;
}): MessageWithParts {
  const id = `msg-${++n}`;
  return {
    info: {
      id,
      sessionId: 'verify-session',
      role: 'assistant',
      finish: 'stop',
      createdAt: Date.now() - (opts.ageMs ?? 5 * 60_000),
      delivery: opts.ttftMs ? { ttftMs: opts.ttftMs } : undefined,
      skills: opts.skills,
      mcpServers: opts.mcpServers,
      continuity: opts.continuity,
    },
    parts: [{
      id: `part-${n}`,
      messageId: id,
      sessionId: 'verify-session',
      type: 'text',
      data: { text: opts.text },
      createdAt: Date.now(),
      updatedAt: Date.now(),
    }],
  };
}

const both = assistant({
  text: 'Loaded the knowledge skill, then opened a PR through GitHub and created the tracking issue in Linear.',
  ttftMs: 1_100,
  skills: ['ogcode-knowledge', 'browser-takeover'],
  mcpServers: ['github', 'linear'],
  continuity: { summarizedAt: Date.now() - 4 * 60_000, memoryAt: Date.now() - 3.5 * 60_000 },
  ageMs: 4 * 60_000,
});

const skillsOnly = assistant({
  text: 'The knowledge skill guided this one: it pinned the layout rules the answer had to follow.',
  ttftMs: 2_600,
  skills: ['ogcode-knowledge'],
  ageMs: 11 * 60_000,
});

const mcpOnly = assistant({
  text: 'Pulled the failing job log straight from the github server and posted the summary to the review thread.',
  ttftMs: 840,
  mcpServers: ['github'],
  ageMs: 26 * 60_000,
});

const continuityOnly = assistant({
  text: 'No skill and no MCP server, but both background continuity writes landed — memory written and summary generated beside the latency figure.',
  ttftMs: 980,
  continuity: { summarizedAt: Date.now() - 20 * 60_000, memoryAt: Date.now() - 19 * 60_000 },
  ageMs: 21 * 60_000,
});

const summaryOnly = assistant({
  text: 'Only the summary landed so far — the memory writer is still synthesizing, so only its pill is missing.',
  ttftMs: 1_050,
  continuity: { summarizedAt: Date.now() - 30 * 60_000 },
  ageMs: 31 * 60_000,
});

const neither = assistant({
  text: 'A plain answer with no skill loaded, no MCP server called and no continuity stamp yet — the footer reads exactly as it did before these features.',
  ttftMs: 1_150,
  ageMs: 42 * 60_000,
});

const long = assistant({
  text: 'A busy turn: several skills and several servers, so both pills clip their own run with an ellipsis.',
  ttftMs: 1_400,
  skills: ['ogcode-knowledge', 'browser-takeover', 'deep-search', 'document-io'],
  mcpServers: ['github', 'linear', 'postgres', 'slack'],
  ageMs: 90 * 60_000,
});

const noTtft = assistant({
  text: 'Resources without a latency figure — the usage reading simply leads the footer.',
  skills: ['ogcode-knowledge'],
  mcpServers: ['github'],
  ageMs: 3 * 60_000,
});

const states = [both, skillsOnly, mcpOnly, continuityOnly, summaryOnly, neither, long, noTtft];

const notes = [
  'skills + MCP servers',
  'skills only',
  'MCP only',
  'continuity only — memory + summary landed',
  'summary only — memory still writing',
  'neither — unchanged from before',
  'many of each — each pill clips; full list in the tooltip',
  'no latency figure',
];

function Harness() {
  return (
    <div class="min-h-dvh w-full bg-[color:var(--bg-base)] text-[color:var(--text-primary)]">
      <div class="mx-auto w-full max-w-[720px] px-6 pt-8 pb-24">
        <h1 class="text-ui font-semibold mb-1">Per-turn skill &amp; MCP usage</h1>
        <p class="text-meta text-[color:var(--text-muted)]">
          the footer of a finished assistant turn — beside “to first token”, before the timestamp
        </p>

        <For each={states}>
          {(msg, i) => (
            <>
              <Note>{notes[i()]}</Note>
              <MessageItem msg={msg} />
            </>
          )}
        </For>
      </div>
    </div>
  );
}

const theme = new URLSearchParams(location.search).get('theme') === 'light' ? 'light' : 'dark';
document.documentElement.dataset.theme = theme;
document.documentElement.style.colorScheme = theme;

render(() => <Harness />, document.getElementById('root')!);
