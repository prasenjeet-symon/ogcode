// Stand-in for ../context/session used only by the ask_user verification pages
// (vite.ask-user-verify.config.ts aliases the module). The real provider drags
// in the whole session store; these pages read only the pending queue and the
// transcript, and the tool row matches its batch by callId against the queue.
import { createSignal } from 'solid-js';
import type { MessageWithParts, PendingQuestionAPI } from '../api/client';
import { pendingBranch, pendingSingle, pendingTeammate } from './ask-user-fixtures';

// A batch is filed under the page the human is watching, but `sessionId` names
// the loop the reply has to reach — for a teammate's batch that is the
// teammate's own session, exactly as session.tsx reshapes the event before it
// reaches the queue. Kept faithful here because the dialog decides by owner.
const asFiled = (q: PendingQuestionAPI): PendingQuestionAPI =>
  q.ownerSessionId ? { ...q, sessionId: q.ownerSessionId } : q;

const [pending, setPending] = createSignal<PendingQuestionAPI[]>(
  [pendingTeammate, pendingSingle, pendingBranch].map(asFiled),
);
const [messages, setMessages] = createSignal<MessageWithParts[]>([]);

// Controls for the presentation page (verify-ask-user-flash.tsx), which replays
// the real ordering: the question is applied at once, its tool part one
// debounced refresh behind it.
export const verifySession = { setPending, setMessages };

export function useSession() {
  return {
    messages,
    pendingQuestions: pending,
    activeSession: () => ({ id: 'verify-session' }),
    respondQuestion: async (_questionId: string, _answers: unknown) => undefined,
    resume: async () => ({}),
  };
}
