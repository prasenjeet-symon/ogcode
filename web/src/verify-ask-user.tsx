// Verification page for the ask_user surfaces (vite.ask-user-verify.config.ts,
// port 5198). It renders the real MessageItem against fixture messages: two
// batches still pending — whose prompt is the tool row's body — and three
// answered ones, including a part from before the tool wrote `metadata`.
import { For, type JSX } from 'solid-js';
import { render } from 'solid-js/web';
import MessageItem from './components/message-item';
import { JumpToQuestion } from './components/ask-user-card';
import {
  answeredBranch,
  answeredLegacy,
  answeredSingle,
  pendingBranchPart,
  pendingSinglePart,
} from './verify/ask-user-fixtures';
import type { MessageWithParts } from './api/client';
import './styles/index.css';

function Note(props: { children: JSX.Element }) {
  return (
    <div class="mt-7 mb-1.5 flex items-center gap-2 text-[10px] uppercase tracking-[.1em] text-[color:var(--text-muted)]">
      <span class="shrink-0">{props.children}</span>
      <span class="flex-1 h-px bg-[color:var(--border-subtle)]" />
    </div>
  );
}

const pending: MessageWithParts[] = [pendingSinglePart, pendingBranchPart];
const answered: MessageWithParts[] = [answeredSingle, answeredBranch, answeredLegacy];

function Harness() {
  return (
    <div class="min-h-dvh w-full bg-[color:var(--bg-base)] text-[color:var(--text-primary)]">
      <div class="mx-auto w-full max-w-[720px] px-6 pt-8 pb-24">
        <h1 class="text-ui font-semibold mb-1">ask_user</h1>
        <p class="text-meta text-[color:var(--text-muted)]">
          pending batch as the tool row's body · answered batch as a card under its row
        </p>

        <Note>pending — the prompt is the row</Note>
        <For each={pending}>{(msg) => <MessageItem msg={msg} />}</For>

        <Note>answered — resolved card, raw blocks one click down</Note>
        <For each={answered}>{(msg) => <MessageItem msg={msg} />}</For>

        <Note>older server — no metadata, plain row only</Note>
        <div class="text-meta text-[color:var(--text-muted)] italic">
          the row above keeps its disclosure and shows no card
        </div>
      </div>

      <div class="pointer-events-none fixed inset-x-0 bottom-6 flex justify-center">
        <JumpToQuestion onClick={() => undefined} />
      </div>
    </div>
  );
}

render(() => <Harness />, document.getElementById('root')!);
