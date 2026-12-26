import { createSignal } from 'solid-js';
import type { MessageWithParts } from '../api/client';

// Stand-in for ../context/session used only by the composer-history
// verification page (vite.history-verify.config.ts aliases the module). The
// real provider drags in the whole session store; PromptInput reads
// messages(), activeSession(), loading(), hasRunningTools() and the selector
// surface. Messages are signals so the page can seed a session, send a
// prompt (which appends its optimistic bubble, like session.prompt does),
// and switch sessions — the three transitions history must survive correctly.
const text = (t: string) => ({ type: 'text' as const, data: JSON.stringify({ text: t }) });

function userMsg(id: string, t: string): MessageWithParts {
  return {
    info: { id, sessionId: 'verify-a', role: 'user', createdAt: 1 },
    parts: [{ id: `${id}-p`, messageId: id, sessionId: 'verify-a', type: 'text', data: JSON.stringify({ text: t }), createdAt: 1, updatedAt: 1 }],
  } as unknown as MessageWithParts;
}

function assistantMsg(id: string, t: string): MessageWithParts {
  return {
    info: { id, sessionId: 'verify-a', role: 'assistant', createdAt: 2 },
    parts: [{ id: `${id}-p`, messageId: id, sessionId: 'verify-a', type: 'text', data: JSON.stringify({ text: t }), createdAt: 2, updatedAt: 2 }],
  } as unknown as MessageWithParts;
}

// Session A: two real prompts, one answer, then the rows history must skip —
// a tool-result message and a bare board receipt.
const sessionA: MessageWithParts[] = [
  userMsg('a1', 'first prompt in A'),
  assistantMsg('a2', 'an answer in A'),
  {
    info: { id: 'a3', sessionId: 'verify-a', role: 'user', createdAt: 3 },
    parts: [{
      id: 'a3-p', messageId: 'a3', sessionId: 'verify-a', type: 'tool',
      data: JSON.stringify({ tool: 'bash', callId: 'c1', state: { status: 'completed', input: {}, output: 'ok' } }),
      createdAt: 3, updatedAt: 3,
    }],
  } as unknown as MessageWithParts,
  {
    info: { id: 'a4', sessionId: 'verify-a', role: 'user', createdAt: 4, displayOnly: true },
    parts: [{
      id: 'a4-p', messageId: 'a4', sessionId: 'verify-a', type: 'agent',
      data: JSON.stringify({ handle: 'peer', direction: 'in', seq: 1, text: 'a board post' }),
      createdAt: 4, updatedAt: 4,
    }],
  } as unknown as MessageWithParts,
  userMsg('a5', 'second prompt in A'),
];

// Session B: a different, independent history.
const sessionB: MessageWithParts[] = [
  userMsg('b1', 'only prompt in B'),
];

const bySession: Record<string, MessageWithParts[]> = {
  'verify-a': [...sessionA],
  'verify-b': [...sessionB],
};

const [activeId, setActiveId] = createSignal('verify-a');
const [messagesSig, setMessagesSig] = createSignal<MessageWithParts[]>(bySession['verify-a']);
let sentCount = 0;

export function useSession() {
  return {
    messages: messagesSig,
    activeSession: () => ({ id: activeId(), title: activeId() }),
    loading: () => false,
    hasRunningTools: () => false,
    guidanceStatus: () => 'idle' as const,
    pendingPermissions: () => [],
    // One enabled model with effort levels so ModelSelector/EffortSelector
    // render their real triggers in the checker (check-permission-chooser):
    // the toolbar squeeze and the effort menu placement are pinned there.
    models: () => [{
      id: 'muse-ember-1.1', name: 'muse-ember-1.1', providerId: 'ogx',
      default: true, enabled: true, isCustom: false, collection: '',
      inputPricePerM: 0, outputPricePerM: 0, supportsImages: true,
      efforts: ['minimal', 'low', 'medium', 'high', 'xhigh', 'max'],
      defaultEffort: 'medium',
    }] as unknown as ReturnType<typeof useSession>['models'] extends () => infer T ? T : never,
    selectedModel: () => 'muse-ember-1.1',
    selectedProvider: () => 'ogx',
    selectedEffort: () => '',
    modelSlots: () => [null, null, null, null],
    permissionMode: () => 'ask' as const,
    prompt: async (content: string) => {
      // Mirror session.prompt's optimistic bubble: object data, appended at once.
      const id = `verify-sent-${++sentCount}`;
      setMessagesSig((prev) => [...prev, {
        info: { id, sessionId: activeId(), role: 'user', createdAt: Date.now() },
        parts: [{
          id: `${id}-part`, messageId: id, sessionId: activeId(), type: 'text',
          data: { text: content }, createdAt: Date.now(), updatedAt: Date.now(),
        }],
      } as unknown as MessageWithParts]);
    },
    guidance: async () => true,
    abort: async () => undefined,
    respondPermission: async () => undefined,
    selectModel: () => undefined,
    selectEffort: async () => undefined,
    setPermissionMode: async () => undefined,
    shazam: () => false,
    setShazam: async () => undefined,
    modelSwitchPopup: () => null,
  };
}

// Verification-only controls, reached by the checker through the page (the
// harness exposes them on window). Not part of the session surface.
export function __switchSession(id: string) {
  // Like the real store, the session's messages persist server-side: keep
  // whatever was sent here, don't restore the seed snapshot.
  bySession[activeId()] = messagesSig();
  setActiveId(id);
  setMessagesSig(bySession[id]);
}
export function __sessionId() {
  return activeId();
}
export { text as __text };
