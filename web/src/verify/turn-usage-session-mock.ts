// Stand-in for ../context/session used only by the turn-usage verification page
// (vite.turn-usage-verify.config.ts aliases the module). The real provider drags
// in the whole session store; this page renders finished messages that never
// touch it.
export function useSession() {
  return {
    messages: () => [],
    sendFailed: () => false,
    pendingQuestions: () => [],
    respondQuestion: async () => undefined,
    resume: async () => ({}),
    activeSession: () => ({ id: 'verify-session' }),
  };
}

// Extra surface the compact-turn harness reaches (the user bubble reads the
// selected model/provider when it offers "send to notes").
export function selectedModel() {
  return '';
}
export function selectedProvider() {
  return '';
}
