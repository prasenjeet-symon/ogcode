// Stand-in for ../context/note used only by the compact-turn verification page.
export function useNote() {
  return {
    createNote: async () => undefined,
  };
}
