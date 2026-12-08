// Stand-in for ../context/server used only by the compact-turn verification page.
export function useServer() {
  return {
    notesEnabled: () => false,
    directory: () => '',
    branch: () => '',
    connected: () => true,
  };
}
