// Stand-in for ../context/server used only by the composer-history
// verification page. PromptInput reads only eventTick/lastEvent (the
// turn-remembered bloom); an idle ticker keeps the page deterministic and
// offline — no SSE, no fetches, no server-global appearance writes.
export function useServer() {
  return {
    eventTick: () => 0,
    lastEvent: () => null,
    directory: () => '',
    branch: () => '',
    notesEnabled: () => false,
  };
}
