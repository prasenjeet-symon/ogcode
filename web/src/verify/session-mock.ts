// Stand-in for ../context/session used only by the dock verification page
// (vite.dock-verify.config.ts aliases the module). The real provider drags in
// the whole session store; the dock only reads session.messages().
const started = Date.now();

// `title` is the tool name, exactly as the loop seeds a RUNNING part's state —
// the dock must derive its label from the args, never from that title. One task
// carries no `description` (a model may omit it) and must still read as its
// prompt, not as "task".
function task(callId: string, description: string, prompt: string, workload: string, ageMs: number) {
  const input: Record<string, unknown> = { prompt, workload };
  if (description) input.description = description;
  return {
    info: { id: `msg-${callId}`, role: 'assistant' },
    parts: [{
      type: 'tool',
      createdAt: started - ageMs,
      updatedAt: started - ageMs,
      data: JSON.stringify({
        tool: 'task',
        callId,
        state: {
          status: 'running',
          title: 'task',
          input,
          time: { start: started - ageMs },
        },
      }),
    }],
  };
}

const messages = [
  task('a', 'Explore Google Cloud Product docs and capture pricing', 'Explore the Google Cloud product docs and capture every pricing tier you find.', 'read-heavy', 12_000),
  task('b', 'Audit server-side events for PII in props', 'Audit every server-side capture() call and report which ones put PII in the event properties.', 'write-heavy', 31_000),
  task('c', 'Trace every capture() call site', 'Trace every capture() call site in the web app.', 'read-heavy', 64_000),
  task('d', '', 'Map the billing webhook retry path, and report every place a delivery can stall.\n\nStart in internal/billing and follow the provider callbacks.', 'read-heavy', 5_000),
  task('e', 'Rewrite the docs indexer', 'Rewrite the docs indexer so a page is labelled once.', 'write-heavy', 95_000),
  task('f', 'Check the CI cache keys', 'Check the CI cache keys and report any that never hit.', 'read-heavy', 2_000),
];

export function useSession() {
  return { messages: () => messages };
}
