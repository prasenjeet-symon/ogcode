import { createSignal, Show } from 'solid-js';
import { useSession } from '../context/session';

/**
 * Dreaming prompt card: shown inline in the active session after a turn
 * ends, at most about once every 2 days (the server's throttle decides —
 * see internal/server/dreaming_routes.go). Accepting starts the prepared
 * dreaming prompt as a new turn in THIS session; "Not now" snoozes for a
 * full interval and starts nothing.
 */
export default function DreamingCard() {
  const session = useSession();
  const [busy, setBusy] = createSignal(false);

  async function accept() {
    if (busy()) return;
    setBusy(true);
    try {
      await session.acceptDreaming();
    } finally {
      setBusy(false);
    }
  }

  return (
    <Show when={session.dreamingDue()}>
      <div class="chat-col px-4 md:px-8">
        <div
          role="region"
          aria-label="Dreaming memory cleanup due"
          class="shrink-0 flex flex-wrap items-center gap-x-3 gap-y-2 rounded-[13px] border border-border bg-secondary px-3.5 py-2.5 shadow-sm animate-fade-in-up"
        >
          <span class="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-[color:var(--accent-soft)] text-[color:var(--accent-fg)]">
            <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2" aria-hidden="true">
              <path stroke-linecap="round" stroke-linejoin="round" d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
            </svg>
          </span>
          <div class="flex-1 min-w-0">
            <p class="text-ui font-medium text-foreground">
              Time for dreaming?
            </p>
            <p class="text-meta text-muted-foreground">
              Doing so improves accuracy and speed in this project.
            </p>
          </div>
          <div class="flex items-center gap-2 shrink-0 ml-auto">
            <button
              type="button"
              disabled={busy()}
              onClick={() => void session.dismissDreaming()}
              class="text-ui px-3 py-1.5 rounded-md border border-border text-muted-foreground hover:bg-accent-surface hover:text-foreground disabled:opacity-50"
            >
              Not now
            </button>
            <button
              type="button"
              disabled={busy()}
              onClick={() => void accept()}
              class="text-ui font-medium px-3 py-1.5 rounded-md bg-primary text-primary-foreground shadow-sm hover:opacity-90 disabled:opacity-50"
            >
              {busy() ? 'Starting…' : 'Start dreaming'}
            </button>
          </div>
        </div>
      </div>
    </Show>
  );
}
