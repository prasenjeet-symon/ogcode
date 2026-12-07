import type { BoardHandle, BoardPost } from '../api/client';

// Board posts: the pure logic behind the Posts panel on the Agents page —
// merging the live stream into the list, deriving topic chips, filtering, and
// who the compose box can address. No SolidJS, no DOM, no fetches: every
// function takes what it needs and returns a fresh value, so the panel can
// memoise over them and the unit test (board-posts.test.mjs) can run them in
// plain Node.
//
// The wire shapes and limits mirror internal/board (Post, NormalizeTopic,
// MaxPostBytes, MaxTopicLen); the server is the authority and re-normalizes
// whatever is sent, so these exist only to preview and to refuse early.

export const DEFAULT_TOPIC = 'general';
export const MAX_POST_BYTES = 4096;
export const MAX_TOPIC_LEN = 32;
/** The topics the prompt suggests; offered in the compose box, never required. */
export const SUGGESTED_TOPICS = ['general', 'contract', 'handoff', 'build', 'review', 'blocked'] as const;
/** The panel keeps this many posts; older ones are dropped from the list. */
export const POST_LIST_CAP = 200;
/** What the panel asks for on load and on resync. */
export const POST_FETCH_LIMIT = 100;
/** The filter value that shows every topic. */
export const ALL_TOPICS = 'all';

/**
 * A faithful port of board.NormalizeTopic (internal/board/posts.go): the same
 * state machine, so the preview in the compose box can never disagree with what
 * the server stores.
 *
 *  - lower-case; letters, digits and '_' are kept;
 *  - any other run of characters becomes ONE '-', written only when a kept
 *    character follows it and something is already written (so it never leads
 *    and never trails);
 *  - a literal '-' is kept as typed — runs are NOT collapsed, and a dash that
 *    follows a separator run cancels that run's own dash (so "build - api" is
 *    "build--api", while "a  b" is "a-b"). A leading '-' is dropped;
 *  - cut to MAX_TOPIC_LEN, trailing '-' trimmed, empty → 'general'.
 *
 * Go lower-cases rune by rune; JS lower-cases 'İ' (U+0130) to two code points
 * ('i' plus a combining dot), Go to a plain 'i' — handled below so the two
 * agree.
 */
export function normalizeTopic(t: string): string {
  let out = '';
  let pendingDash = false;
  for (const ch of t ?? '') {
    const r = ch === '\u0130' ? 'i' : ch.toLowerCase();
    // Only ASCII survives; a lower-cased rune that grew into several code
    // points is judged by its first, as Go's single-rune mapping would.
    const c = r.length > 0 ? r[0] : '';
    if ((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c === '_') {
      if (pendingDash && out.length > 0) out += '-';
      pendingDash = false;
      out += c;
    } else if (c === '-') {
      if (out.length > 0) out += '-';
      pendingDash = false;
    } else {
      pendingDash = true;
    }
  }
  if (out.length > MAX_TOPIC_LEN) out = out.slice(0, MAX_TOPIC_LEN);
  out = out.replace(/^-+|-+$/g, '');
  return out || DEFAULT_TOPIC;
}

/** UTF-8 size of a post body, the unit the server's 4 KB cap counts. */
export function postBytes(text: string): number {
  return new TextEncoder().encode(text).length;
}

/** Why a draft cannot be sent, or '' when it can. */
export function draftProblem(text: string): string {
  if (!text.trim()) return 'Write something to post.';
  if (postBytes(text) > MAX_POST_BYTES) return `Too long — a post is at most ${MAX_POST_BYTES / 1024} KB.`;
  return '';
}

function isPost(v: unknown): v is BoardPost {
  if (!v || typeof v !== 'object') return false;
  const p = v as Record<string, unknown>;
  return (
    typeof p.seq === 'number' &&
    p.seq > 0 &&
    typeof p.from === 'string' &&
    typeof p.text === 'string' &&
    typeof p.topic === 'string'
  );
}

/**
 * The post carried by a `board.post` SSE event, or null when the payload is not
 * one. The server publishes the post itself as the event's properties; a
 * `{post}` wrapper is accepted too, as the POST route's reply uses it.
 */
export function postFromEvent(properties: unknown): BoardPost | null {
  if (isPost(properties)) return properties;
  const wrapped = (properties as { post?: unknown } | null | undefined)?.post;
  return isPost(wrapped) ? wrapped : null;
}

/**
 * The list with `incoming` folded in: keyed on seq (a post seen twice — the
 * live event and the refetch that followed — is one row, the later copy
 * winning), oldest first, trimmed to the newest `cap`. Returns the same array
 * when nothing changed, so a signal holding it does not notify.
 */
export function mergePosts(
  list: readonly BoardPost[],
  incoming: BoardPost | readonly BoardPost[],
  cap: number = POST_LIST_CAP,
): BoardPost[] {
  const add = Array.isArray(incoming) ? incoming : [incoming as BoardPost];
  if (add.length === 0) return list as BoardPost[];
  const bySeq = new Map<number, BoardPost>();
  for (const p of list) bySeq.set(p.seq, p);
  let changed = false;
  for (const p of add as readonly BoardPost[]) {
    const prev = bySeq.get(p.seq);
    if (!prev || prev.id !== p.id || prev.text !== p.text) changed = true;
    bySeq.set(p.seq, p);
  }
  if (!changed) return list as BoardPost[];
  const merged = [...bySeq.values()].sort((a, b) => a.seq - b.seq);
  return merged.length > cap ? merged.slice(merged.length - cap) : merged;
}

export interface TopicChip {
  topic: string;
  count: number;
}

/**
 * One chip per topic present in `posts`, busiest first (ties alphabetical, so
 * the row does not reshuffle as posts arrive on equally-busy topics).
 */
export function topicChips(posts: readonly BoardPost[]): TopicChip[] {
  const counts = new Map<string, number>();
  for (const p of posts) {
    const t = p.topic || DEFAULT_TOPIC;
    counts.set(t, (counts.get(t) ?? 0) + 1);
  }
  return [...counts.entries()]
    .map(([topic, count]) => ({ topic, count }))
    .sort((a, b) => b.count - a.count || a.topic.localeCompare(b.topic));
}

/** The posts on `topic`; 'all' or empty shows every one. Order is kept. */
export function filterPosts(posts: readonly BoardPost[], topic: string): BoardPost[] {
  if (!topic || topic === ALL_TOPICS) return posts as BoardPost[];
  return posts.filter((p) => (p.topic || DEFAULT_TOPIC) === topic);
}

/** `from → to` for a row: no recipient means the whole board. */
export function postRoute(p: BoardPost): { from: string; to: string } {
  return { from: p.from || 'board', to: p.to ? p.to : 'everyone' };
}

/**
 * The handles the compose box can address: agents still running or idle (a
 * finished agent will never read a post), the 'user' pseudo row excluded, running
 * ones first. The page's own session is included — posting to your own
 * teammate or parent is the common case.
 */
export function composeTargets(agents: readonly BoardHandle[]): string[] {
  const live = agents.filter((h) => h.handle !== 'user' && (h.status === 'running' || h.status === 'idle'));
  const rank = (s: string) => (s === 'running' ? 0 : 1);
  return live
    .slice()
    .sort((a, b) => rank(a.status) - rank(b.status) || a.handle.localeCompare(b.handle))
    .map((h) => h.handle);
}

/** Compact age of a post: 'just now', '4m', '3h', then a short date. */
export function formatPostAge(createdAt: string, now: number): string {
  const t = Date.parse(createdAt);
  if (Number.isNaN(t)) return '';
  const min = Math.floor(Math.max(0, now - t) / 60000);
  if (min < 1) return 'just now';
  if (min < 60) return `${min}m ago`;
  const hr = Math.floor(min / 60);
  if (hr < 24) return `${hr}h ago`;
  return new Date(t).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
}

/**
 * The server's own line out of a failed request. fetchAPI throws
 * "API error NNN: <body>"; the page shows the body, not that wrapper.
 */
export function apiErrorText(e: unknown): string {
  const raw = e instanceof Error ? e.message : String(e);
  const m = raw.match(/^API error \d+: ([\s\S]*)$/);
  const text = (m ? m[1] : raw).trim();
  return text || 'request failed';
}

/**
 * Whether a transcript message is a bare board receipt: display-only and made
 * solely of agent parts. Such a message is not something the user said, so the
 * transcript draws the quoted block alone — no accent bubble, no "steered
 * mid-turn" label. Guidance (text parts), or a mix, keeps the bubble.
 */
export function isBareReceipt(displayOnly: boolean | undefined, parts: readonly { type: string }[]): boolean {
  return !!displayOnly && parts.length > 0 && parts.every((p) => p.type === 'agent');
}
