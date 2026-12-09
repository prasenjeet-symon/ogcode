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
import { DrawerToggle } from '../components/sidebar-shell';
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
      <main class="page-enter flex-1 flex flex-col min-w-0 bg-[color:var(--bg-base)]">
        {/* Header. On phones the ambient resource sparkline is dropped and
            the remaining pills keep their compact labels; everything keeps
            the same order so muscle memory transfers. */}
        <header class="min-h-11 shrink-0 border-b border-[color:var(--border-subtle)] flex items-center px-2 sm:px-3.5 gap-2 backdrop-blur-md overflow-visible" style={{ background: 'linear-gradient(var(--tint), var(--tint)) color-mix(in srgb, var(--bg-surface) 82%, transparent)', 'z-index': 100, [ 'padding-top']: 'env(safe-area-inset-top)' }}>
          <DrawerToggle drawer="sessions" label="Open sessions" />
          <div class="flex items-baseline gap-2.5 min-w-0 flex-1">
            <h1 class="text-ui font-medium text-[color:var(--text-primary)] truncate">
              {session.activeSession()?.title || 'New session'}
            </h1>
            {/* Live state lives next to the title rather than in the transcript
                header so it stays visible when the user has scrolled away from
                the tail of the conversation. */}
            <Show when={session.loading() || session.hasRunningTools()}>
              <span class="flex items-baseline gap-1.5 shrink-0">
                <span class="w-1.5 h-1.5 rounded-full bg-[color:var(--accent)] animate-pulse self-center" />
                <span class="sweep-text text-micro font-medium max-[419px]:hidden">
                  {session.waitingForSummary() ? 'summarizing last turn' : session.hasRunningTools() ? 'running tools' : 'generating'}
                  {session.turnStepCount() > 0 ? ` · step ${session.turnStepCount()}` : ''}
                </span>
              </span>
            </Show>
          </div>

          <div class="flex items-center gap-1.5 shrink-0">
            <IntentPill />
            <ContextMeter />
            <TokenPill />
            {/* The server's CPU/RAM sparkline is ambient; on a phone the header
                is too narrow for it and the session title would collapse to
                nothing. sm+ keeps all six controls. */}
            <div class="hidden sm:flex">
              <ResourcePill />
            </div>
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
          <PromptInput />
        </div>
      </main>
      </Show>

      {/* The agent's question, if it is blocked on one: this session's own batch
          renders inline, as the body of its ask_user tool row, so the question
          sits where the agent asked it. The dialog is left for a teammate's
          batch mirrored into this session, which has no row of its own here. */}
      <AskUserDialog />
    </div>
  );
}
