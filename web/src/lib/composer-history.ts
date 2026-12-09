import type { MessageWithParts, Part, TextPartData } from '../api/client';

// Shell-style history for the composer: ArrowUp walks back through the
// prompts the user already sent in THIS session, ArrowDown walks forward
// again, exactly like a terminal's command line.
//
// The history is derived from the session's own transcript — there is no
// separate store to sync, cap, or leak into another session. Per-session
// isolation, persistence across reloads and server restarts, and deleting a
// message (which deletes its history entry) all come free from the messages
// on screen. A separate localStorage list would need its own lifecycle and
// would remember prompts the user has since deleted.
//
// Pure logic only — no SolidJS, no DOM — so the unit check
// (.ogcode/scripts/check-composer-history.mjs) can import it in plain Node.

/** One part's parsed data, as message-item.tsx reads it: a JSON string on the
 *  wire, or an object for an optimistic bubble built client-side. */
function parsePartData<T>(raw: unknown): T {
  if (typeof raw === 'string') {
    try {
      return JSON.parse(raw) as T;
    } catch {
      return {} as T;
    }
  }
  return (raw ?? {}) as T;
}

/**
 * The text one user message contributes to the history, or '' when it is not
 * something the user typed as a prompt:
 *  - assistant messages: never the user's words;
 *  - tool-result messages (every part a tool part — the canonical filter in
 *    message-list.tsx's isToolResultMessage): machine output, not a prompt;
 *  - bare board receipts (display-only, agent parts only — isBareReceipt in
 *    board-posts.ts): not something the user said.
 * Everything else — a normal prompt, a mid-loop guidance bubble, an
 * image-only send's caption — contributes its text parts joined in order
 * (userText in message-item.tsx takes the first; a user message has one).
 */
export function promptHistoryText(msg: MessageWithParts): string {
  if (!msg || msg.info?.role !== 'user') return '';
  const parts: Part[] = msg.parts || [];
  if (parts.length > 0 && parts.every((p) => p.type === 'tool')) return '';
  if (msg.info.displayOnly && parts.length > 0 && parts.every((p) => p.type === 'agent')) return '';
  return parts
    .filter((p) => p.type === 'text')
    .map((p) => parsePartData<TextPartData>(p.data).text || '')
    .join('\n\n');
}

/**
 * Every prompt a session holds, oldest first — the order ArrowUp walks
 * backwards through. Blank entries (an image-only send carries no text) are
 * skipped: there is nothing to put back in the composer. Consecutive
 * duplicates are kept as separate entries — the user sent the same text
 * twice, and silently collapsing it would make ArrowDown skip a step.
 */
export function promptHistory(messages: readonly MessageWithParts[]): string[] {
  const out: string[] = [];
  for (const msg of messages || []) {
    const text = promptHistoryText(msg);
    if (text.trim().length > 0) out.push(text);
  }
  return out;
}

/**
 * Whether the caret sits on the composer's first line (for ArrowUp) or its
 * last (for ArrowDown) — the only places history may take the key. A
 * multiline draft keeps caret movement between its lines; history engages
 * at the boundary, like a shell. `value`/`caret` are the textarea's value
 * and selectionStart; with a selection the caret edge that matters is the
 * selection's start (up) or end (down).
 */
export function caretOnFirstLine(value: string, caret: number): boolean {
  return Math.min(caret, value.length) <= value.indexOf('\n') || !value.includes('\n');
}

export function caretOnLastLine(value: string, caret: number): boolean {
  return Math.max(caret, 0) >= value.lastIndexOf('\n') + 1;
}

/**
 * The navigation state machine, shell-style:
 *  - `index` is the entry on screen, or history.length when at the bottom
 *    (the in-progress draft — the usual resting place);
 *  - `draft` is what was in the composer when browsing began, restored
 *    verbatim when ArrowDown steps past the newest entry.
 * Editing a recalled entry does not rewrite history: the edit lives only on
 * screen until sent, and stepping away and back shows the sent text again —
 * the same as a shell.
 */
export interface ComposerHistoryNav {
  /** Index into the history list, or null while at the bottom (the draft). */
  index: number | null;
  /** The in-progress draft stashed when browsing began. */
  draft: string;
}

/** The resting state: at the bottom, showing whatever is being typed. */
export const HISTORY_AT_BOTTOM: ComposerHistoryNav = { index: null, draft: '' };

/**
 * One step back (ArrowUp). Returns null when there is nothing to show —
 * an empty history, or already showing the oldest entry. `current` is the
 * composer's text now, stashed as the draft on the first step.
 */
export function historyUp(
  nav: ComposerHistoryNav,
  history: readonly string[],
  current: string,
): { nav: ComposerHistoryNav; text: string } | null {
  if (history.length === 0) return null;
  if (nav.index === null) {
    const index = history.length - 1;
    return { nav: { index, draft: current }, text: history[index] };
  }
  // The history can shrink under a browsing position (a message deleted, a
  // page replaced): clamp into range instead of landing off the end.
  const index = Math.min(nav.index, history.length - 1) - 1;
  if (index < 0) return null;
  return { nav: { ...nav, index }, text: history[index] };
}

/**
 * One step forward (ArrowDown). Stepping past the newest entry leaves
 * history and restores the stashed draft exactly. Returns null when not
 * browsing — the caret keeps its default meaning.
 */
export function historyDown(
  nav: ComposerHistoryNav,
  history: readonly string[],
): { nav: ComposerHistoryNav; text: string } | null {
  if (nav.index === null) return null;
  const index = nav.index + 1;
  if (index >= history.length) {
    return { nav: { index: null, draft: '' }, text: nav.draft };
  }
  return { nav: { ...nav, index }, text: history[index] };
}
