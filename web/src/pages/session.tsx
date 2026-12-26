import { useParams } from '@solidjs/router';
import { useSession } from '../context/session';
import { createEffect, createMemo, createSignal, on, Show } from 'solid-js';
import MessageList from '../components/message-list';
import PromptInput from '../components/prompt-input';
import SessionSidebar from '../components/session-sidebar';
import TokenPill from '../components/token-pill';
import IntentPill from '../components/intent-pill';
import ContextMeter from '../components/context-meter';
import ResourcePill from '../components/resource-pill';
import SubagentIndicator from '../components/subagent-indicator';
import DreamingCard from '../components/dreaming-card';
import { DrawerToggle } from '../components/sidebar-shell';
import BrowserPanel from '../components/browser-panel';
import SessionChangesPanel, { sessionChangesCount } from '../components/session-changes-panel';
import { loadSessionPaneState, patchSessionPaneState, sessionPaneState } from '../lib/session-pane-state';
import { clearDiffViewRequest } from '../lib/diff-viewer';
import AskUserDialog from '../components/ask-user-dialog';
import { NotFoundPanel } from './not-found';

export default function Chat() {
  return <ChatContent />;
}

function ChatContent() {
  const session = useSession();
  const params = useParams();

  createEffect(on(() => params.id, (id) => {
    if (id) {
      session.selectSession(id);
      void loadSessionPaneState(id);
    }
  }));

  return (
    <div class="flex h-dvh w-full">
      <SessionSidebar />
      <Show
        when={!session.sessionMissing()}
        fallback={
          <NotFoundPanel
            title="Session not found"
            message="This session no longer exists. It may have been deleted from another window."
          />
        }
      >
      <main class="page-enter flex-1 flex flex-col min-w-0 bg-background">
        {/* Header. On phones the ambient resource sparkline is dropped and
            the remaining pills keep their compact labels; everything keeps
            the same order so muscle memory transfers. */}
        <header class="session-header min-h-11 shrink-0 border-b border-[color:var(--border-subtle)] flex items-center px-2 sm:px-3.5 gap-2 backdrop-blur-md overflow-visible" style={{ background: 'linear-gradient(var(--tint), var(--tint)) color-mix(in srgb, var(--bg-surface) 82%, transparent)', 'z-index': 100, [ 'padding-top']: 'env(safe-area-inset-top)' }}>
          <DrawerToggle drawer="sessions" label="Open sessions" />
          {/* Below lg the title + live tool text hide entirely — the pills
              are already icon-only there (index.css), so five icons plus a
              squeezed title is worse than five icons alone. */}
          <div class="hidden lg:flex items-baseline gap-2.5 min-w-0 flex-1">
            <h1 class="text-ui font-medium text-foreground truncate">
              {session.activeSession()?.title || 'New session'}
            </h1>
            {/* Live state lives next to the title rather than in the transcript
                header so it stays visible when the user has scrolled away from
                the tail of the conversation. */}
            <Show when={session.loading() || session.hasRunningTools()}>
              <span class="flex items-baseline gap-1.5 shrink-0">
                <span class="w-1.5 h-1.5 rounded-full bg-primary animate-pulse self-center" />
                <span class="sweep-text text-micro font-medium max-[419px]:hidden">
                  {session.waitingForSummary() ? 'summarizing last turn' : session.hasRunningTools() ? 'running tools' : 'generating'}
                  {session.turnStepCount() > 0 ? ` · step ${session.turnStepCount()}` : ''}
                </span>
              </span>
            </Show>
          </div>
          {/* Icon-only title below lg: the session's presence, tooltip = title. */}
          <span class="lg:hidden flex items-center h-7 w-7 rounded-md border border-[color:var(--border-subtle)] bg-secondary text-foreground shrink-0" aria-hidden="true" title={session.activeSession()?.title || 'New session'}>
            <svg class="w-3.5 h-3.5 mx-auto" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8"><path stroke-linecap="round" stroke-linejoin="round" d="M21 11.5a8.38 8.38 0 01-.9 3.8 8.5 8.5 0 01-7.6 4.7 8.38 8.38 0 01-3.8-.9L3 21l1.9-5.7a8.38 8.38 0 01-.9-3.8 8.5 8.5 0 014.7-7.6 8.38 8.38 0 013.8-.9h.5a8.48 8.48 0 018 8v.5z" /></svg>
          </span>

          <div class="flex items-center gap-1.5 shrink-0 ml-auto lg:ml-0">
            <ChangesToggle sessionId={params.id || session.activeSession()?.id || ''} />
            <BrowserToggle sessionId={params.id || session.activeSession()?.id || ''} />
            <IntentPill />
            <ContextMeter />
            <TokenPill />
            {/* The server's CPU/RAM: full figures at xl+, its pulse icon
                alone below (index.css .hdr-spark/.hdr-vals) — values stay
                in the title and hover breakdown. */}
            <ResourcePill />
          </div>
        </header>

        {/* Auto-compact notice */}
        <Show when={session.compacted()}>
          <div class="shrink-0 flex items-center gap-2 px-4 py-1.5 text-meta text-amber-300 bg-amber-400/10 border-b border-amber-400/20 animate-slide-down">
            <svg class="w-3.5 h-3.5 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
              <path stroke-linecap="round" stroke-linejoin="round" d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z" />
            </svg>
            Context auto-compacted — conversation history trimmed to fit model context window.
          </div>
        </Show>

        {/* Messages */}
        <MessageList />

        {/* Input (the tool-permission prompt now surfaces inside the composer).
            The sub-agent dock is anchored to this wrapper rather than the
            header: it floats in the bottom-right corner just above the input,
            so running agents never squeeze the header title, and it sits
            outside the message scroller so it stays put while reading. */}
        <div class="relative">
          <SubagentIndicator />
          <DreamingCard />
          <PromptInput />
        </div>
      </main>
      <SessionChangesPanel sessionId={params.id || session.activeSession()?.id || ''} />
      <BrowserPanel sessionId={params.id || session.activeSession()?.id || ''} />
      </Show>

      {/* The agent's question, if it is blocked on one: this session's own batch
          renders inline, as the body of its ask_user tool row, so the question
          sits where the agent asked it. The dialog is left for a teammate's
          batch mirrored into this session, which has no row of its own here. */}
      <AskUserDialog />
    </div>
  );
}

// BrowserToggle opens/closes the right-hand Browser panel (web/src/components/
// browser-panel.tsx). Hidden below lg, where the panel itself does not render
// inline — a phone has no room for a third column.
function BrowserToggle(props: { sessionId: string }) {
  const open = () => !sessionPaneState(props.sessionId).browserPanelCollapsed;
  const toggle = () => {
    if (props.sessionId) patchSessionPaneState(props.sessionId, { browserPanelCollapsed: open(), changesPanelCollapsed: true });
  };
  return (
    <button
      type="button"
      onClick={toggle}
      aria-pressed={open()}
      aria-label="Toggle browser panel"
      title="Browser panel"
      class={`hidden lg:flex h-8 w-8 items-center justify-center rounded-md transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
        open()
          ? 'bg-primary text-primary-foreground shadow-[inset_0_0_0_1px_var(--accent-edge)]'
          : 'text-muted-foreground hover:bg-accent-surface hover:text-foreground'
      }`}
    >
      <svg class="w-[18px] h-[18px]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2" aria-hidden="true">
        <rect x="3" y="4" width="18" height="16" rx="2" />
        <path stroke-linecap="round" d="M3 9h18M12 9v11" />
      </svg>
    </button>
  );
}

// ChangesToggle opens/closes the right-hand diff panel (web/src/components/
// session-changes-panel.tsx), badged with this session's changed-file count.
// Opening it from the header always lands on the panel's FILES screen (this
// session's mutated files) — any diff a transcript click left showing is
// dropped. Opening it closes the Browser panel and vice versa
// (see BrowserToggle), so the two right-hand panels never share the
// column. Hidden below lg, where the panel itself does not render inline.
function ChangesToggle(props: { sessionId: string }) {
  const open = () => !sessionPaneState(props.sessionId).changesPanelCollapsed;
  const count = () => sessionChangesCount(props.sessionId);
  const toggle = () => {
    if (!props.sessionId) return;
    const opening = open();
    patchSessionPaneState(props.sessionId, { changesPanelCollapsed: open(), browserPanelCollapsed: true });
    if (!opening) clearDiffViewRequest(props.sessionId);
  };
  return (
    <button
      type="button"
      onClick={toggle}
      aria-pressed={open()}
      aria-label="Toggle diff viewer panel"
      title="Diff viewer panel"
      class={`relative hidden lg:flex h-8 w-8 items-center justify-center rounded-md transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
        open()
          ? 'bg-primary text-primary-foreground shadow-[inset_0_0_0_1px_var(--accent-edge)]'
          : 'text-muted-foreground hover:bg-accent-surface hover:text-foreground'
      }`}
    >
      <svg class="w-[18px] h-[18px]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2" aria-hidden="true">
        <rect x="3" y="4" width="7" height="16" rx="1.5" />
        <rect x="14" y="4" width="7" height="16" rx="1.5" />
        <path stroke-linecap="round" d="M5.8 9h1.4M5.8 13h1.4M5.8 17h1.4M16.8 9h1.4M16.8 13h1.4M16.8 17h1.4" />
      </svg>
      <Show when={count() > 0}>
        <span class="absolute -top-1 -right-1 min-w-4 h-4 px-1 flex items-center justify-center rounded-full text-[0.625rem] font-semibold tabular-nums bg-primary text-primary-foreground border border-[color:var(--bg-surface)]">
          {count() > 99 ? '99+' : count()}
        </span>
      </Show>
    </button>
  );
}
