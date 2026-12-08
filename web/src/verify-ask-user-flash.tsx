// The moment an ask_user batch is presented, replayed frame by frame
// (vite.ask-user-verify.config.ts, /ask-user-flash.html).
//
// The question event is applied to the pending queue the moment it lands, while
// the tool part carrying it reaches the client on the debounced message refresh
// (150ms in session.tsx) behind it. This page replays that ordering with the
// real AskUserDialog over the real tool row: a dialog that decides by looking
// at the transcript opens inside the gap — a backdrop over the whole screen for
// one refresh — and closes again when the row arrives. That is the flash.
//
//   /ask-user-flash.html            the part arrives 1.2s after the question
//   /ask-user-flash.html?hold=1     the part never arrives (the gap, frozen)
//   /ask-user-flash.html?teammate=1 a batch mirrored from a teammate session
//                                   (no row here at all — the modal's own case)
//
// With the fix nothing renders until the row it belongs to lands; the frozen
// variant then stays empty instead of showing a modal, and the teammate one
// still opens the dialog.
import { createSignal, Show } from 'solid-js';
import { render } from 'solid-js/web';
import AskUserDialog from './components/ask-user-dialog';
import MessageItem from './components/message-item';
import { pendingSingle, pendingSinglePart, pendingTeammate } from './verify/ask-user-fixtures';
import { verifySession } from './verify/ask-user-session-mock';
import './styles/index.css';

const params = new URLSearchParams(location.search);
const hold = params.has('hold');
const teammate = params.has('teammate');

// The question is on the queue before the page renders — it beat the part here.
verifySession.setPending([teammate ? pendingTeammate : pendingSingle]);

function Harness() {
  const [delivered, setDelivered] = createSignal(false);
  if (!hold && !teammate) {
    setTimeout(() => {
      verifySession.setMessages([pendingSinglePart]);
      setDelivered(true);
    }, 1200);
  }

  return (
    <div class="min-h-dvh w-full bg-[color:var(--bg-base)] text-[color:var(--text-primary)]">
      <div class="mx-auto w-full max-w-[720px] px-6 pt-8 pb-24">
        <h1 class="text-ui font-semibold mb-1">ask_user — presenting a batch</h1>
        <p class="text-meta text-[color:var(--text-muted)]">
          {teammate
            ? 'teammate batch mirrored in · it has no row on this page'
            : hold
              ? 'question queued · its tool part never arrives'
              : 'question queued · its tool part arrives 1.2s later'}
        </p>
        <p class="mt-1 text-meta text-[color:var(--text-tertiary)]">
          {delivered() ? 'part delivered — the row owns the prompt' : 'waiting for the row'}
        </p>

        <div class="mt-7 mb-1.5 flex items-center gap-2 text-[10px] uppercase tracking-[.1em] text-[color:var(--text-muted)]">
          <span class="shrink-0">transcript</span>
          <span class="flex-1 h-px bg-[color:var(--border-subtle)]" />
        </div>
        <Show when={delivered()}>
          <MessageItem msg={pendingSinglePart} />
        </Show>
      </div>

      <AskUserDialog />
    </div>
  );
}

render(() => <Harness />, document.getElementById('root')!);
