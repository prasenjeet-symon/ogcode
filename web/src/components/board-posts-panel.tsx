import { For, Show, createEffect, createMemo, createSignal, on } from 'solid-js';
import type { BoardHandle, BoardPost } from '../api/client';
import {
  ALL_TOPICS,
  MAX_POST_BYTES,
  MAX_TOPIC_LEN,
  SUGGESTED_TOPICS,
  apiErrorText,
  composeTargets,
  draftProblem,
  filterPosts,
  formatPostAge,
  normalizeTopic,
  postBytes,
  postRoute,
  topicChips,
} from '../lib/board-posts';

// The Posts panel on the Agents page: what the agents (and you) have posted to
// each other on the board, newest last, with topic chips to narrow it and a
// compose box that posts as the user.
//
// A post is not a chat message and not an instruction to stop anything: it
// reaches a running agent at its next step and an idle one when its next turn
// starts, so the compose box says what happened ("queued for …") instead of
// pretending it was read. Rows reuse the transcript receipt's visual language
// (agent-part.tsx): a quiet left rule, mono handles, a clamped body.

const COLLAPSE_KEY = 'ogcode.boardPosts.collapsed';

function readCollapsed(): boolean {
  try {
    return localStorage.getItem(COLLAPSE_KEY) === '1';
  } catch {
    return false;
  }
}

function writeCollapsed(v: boolean) {
  try {
    localStorage.setItem(COLLAPSE_KEY, v ? '1' : '0');
  } catch {
    /* per-viewer convenience only */
  }
}

function PostRow(props: { post: BoardPost; now: number }) {
  const [expanded, setExpanded] = createSignal(false);
  const route = () => postRoute(props.post);
  const fromUser = () => props.post.from === 'user';
  const long = () => props.post.text.length > 320 || props.post.text.split('\n').length > 3;
  return (
    <li class="border-l-2 pl-3 py-1" classList={{
      'border-[color:var(--accent-fg)]': fromUser(),
      'border-[color:var(--border-subtle)]': !fromUser(),
    }}>
      <div class="flex items-center flex-wrap gap-x-1.5 gap-y-0.5 text-micro text-[color:var(--text-tertiary)]">
        <span class="font-mono" classList={{ 'text-[color:var(--accent-ink)]': fromUser(), 'text-[color:var(--text-secondary)]': !fromUser() }}>
          {route().from}
        </span>
        <span aria-hidden="true">→</span>
        <span class="font-mono">{route().to}</span>
        <span aria-hidden="true">·</span>
        <span>#{props.post.topic}</span>
        <span aria-hidden="true">·</span>
        <span class="tabular-nums">{formatPostAge(props.post.createdAt, props.now)}</span>
      </div>
      <div
        class={`mt-0.5 text-meta whitespace-pre-wrap break-words leading-[1.55] text-[color:var(--text-secondary)] ${
          long() && !expanded() ? 'line-clamp-3' : ''
        }`}
      >
        {props.post.text}
      </div>
      <Show when={long()}>
        <button
          type="button"
          onClick={() => setExpanded(!expanded())}
          class="mt-0.5 inline-block py-1 pointer-coarse:py-2 text-micro text-[color:var(--text-tertiary)] hover:text-[color:var(--text-secondary)] transition-colors"
        >
          {expanded() ? 'Show less' : 'Show more'}
        </button>
      </Show>
    </li>
  );
}

const fieldCls =
  'h-7 px-2 rounded-md bg-[color:var(--bg-elevated)] border border-[color:var(--border-default)] text-meta ' +
  'text-[color:var(--text-primary)] placeholder:text-[color:var(--text-muted)] focus:outline-none ' +
  'focus:border-[color:var(--accent-fg)] transition-colors disabled:opacity-50 pointer-coarse:text-[16px]';

export default function BoardPostsPanel(props: {
  posts: BoardPost[];
  agents: BoardHandle[];
  loaded: boolean;
  error: string;
  now: number;
  /** Posts as the user; resolves with the server's delivery line. */
  onSend: (body: { to?: string; topic?: string; text: string }) => Promise<string>;
  onRetry: () => void;
}) {
  const [collapsed, setCollapsed] = createSignal(readCollapsed());
  const [filter, setFilter] = createSignal(ALL_TOPICS);
  const [to, setTo] = createSignal('');
  const [topic, setTopic] = createSignal('');
  const [text, setText] = createSignal('');
  const [sending, setSending] = createSignal(false);
  const [result, setResult] = createSignal<{ text: string; bad: boolean } | null>(null);

  const chips = createMemo(() => topicChips(props.posts));
  // A filter whose topic has no posts left (the list was trimmed) would show an
  // empty panel with no chip to undo it; fall back to all.
  const activeFilter = createMemo(() =>
    filter() !== ALL_TOPICS && !chips().some((c) => c.topic === filter()) ? ALL_TOPICS : filter(),
  );
  const shown = createMemo(() => filterPosts(props.posts, activeFilter()));
  const targets = createMemo(() => composeTargets(props.agents));
  // The recipient the select shows: a handle that has since finished falls
  // back to everyone rather than posting to a dead agent.
  const recipient = () => (to() && targets().includes(to()) ? to() : '');
  // The topic a send uses: what was typed, else the topic being viewed, else
  // the server's default.
  const effectiveTopic = () => normalizeTopic(topic() || (activeFilter() !== ALL_TOPICS ? activeFilter() : ''));
  const problem = () => draftProblem(text());
  const bytes = createMemo(() => postBytes(text()));

  let listEl: HTMLDivElement | undefined;
  let stuck = true;
  const onScroll = () => {
    if (!listEl) return;
    stuck = listEl.scrollHeight - listEl.scrollTop - listEl.clientHeight < 24;
  };
  // Newest last: follow the tail while the reader is at it, hold still when
  // they have scrolled up to read.
  createEffect(
    on(
      () => [shown().length, collapsed()] as const,
      () => {
        queueMicrotask(() => {
          if (listEl && stuck) listEl.scrollTop = listEl.scrollHeight;
        });
      },
    ),
  );

  function toggle() {
    const next = !collapsed();
    setCollapsed(next);
    writeCollapsed(next);
  }

  async function send() {
    if (sending() || problem()) return;
    setSending(true);
    setResult(null);
    try {
      const delivery = await props.onSend({
        to: recipient() || undefined,
        topic: effectiveTopic(),
        text: text().trim(),
      });
      setText('');
      stuck = true;
      setResult({ text: delivery || 'Posted.', bad: false });
    } catch (e) {
      setResult({ text: apiErrorText(e), bad: true });
    } finally {
      setSending(false);
    }
  }

  function onKey(e: KeyboardEvent) {
    // Enter is a newline; the modifier sends, so a multi-line post never goes
    // out half-written.
    if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      send();
    }
  }

  const chipCls = (on: boolean) =>
    `shrink-0 inline-flex items-center h-5 pointer-coarse:h-7 px-1.5 rounded-md text-micro transition-colors ${
      on
        ? 'bg-[color:var(--accent-soft)] text-[color:var(--accent-ink)] shadow-[inset_0_0_0_1px_var(--accent-ring)]'
        : 'text-[color:var(--text-tertiary)] hover:text-[color:var(--text-secondary)] hover:bg-[color:var(--bg-hover)]'
    }`;

  return (
    <section
      aria-label="Board posts"
      class="shrink-0 border-t border-[color:var(--border-subtle)] bg-[color:var(--bg-base)] flex flex-col"
    >
      <div class="h-8 pointer-coarse:h-11 shrink-0 flex items-center gap-2 px-3 sm:px-4">
        <button
          type="button"
          onClick={toggle}
          aria-expanded={!collapsed()}
          class="flex items-center gap-1.5 text-ui font-semibold text-[color:var(--text-primary)] hover:text-[color:var(--accent-ink)] transition-colors pointer-coarse:min-h-11"
        >
          <svg
            class="w-3 h-3 shrink-0 transition-transform"
            classList={{ '-rotate-90': collapsed() }}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="m6 9 6 6 6-6" />
          </svg>
          Posts
          <span class="text-micro font-normal tabular-nums text-[color:var(--text-tertiary)]">{props.posts.length}</span>
        </button>
        <Show when={!collapsed() && chips().length > 0}>
          <div class="flex items-center gap-0.5 overflow-x-auto min-w-0" role="group" aria-label="Filter by topic">
            <button
              type="button"
              class={chipCls(activeFilter() === ALL_TOPICS)}
              aria-pressed={activeFilter() === ALL_TOPICS}
              onClick={() => setFilter(ALL_TOPICS)}
            >
              all
            </button>
            <For each={chips()}>
              {(c) => (
                <button
                  type="button"
                  class={chipCls(activeFilter() === c.topic)}
                  aria-pressed={activeFilter() === c.topic}
                  onClick={() => setFilter(c.topic)}
                >
                  #{c.topic}
                  <span class="ml-1 tabular-nums opacity-60">{c.count}</span>
                </button>
              )}
            </For>
          </div>
        </Show>
      </div>

      <Show when={!collapsed()}>
        <Show when={props.error}>
          <div role="alert" class="px-3 sm:px-4 py-1 flex items-start gap-2 text-micro text-red-300 bg-red-500/10">
            <span class="flex-1 min-w-0 break-words leading-[1.4]">{props.error}</span>
            <button type="button" onClick={props.onRetry} class="shrink-0 font-medium underline underline-offset-2">
              Retry
            </button>
          </div>
        </Show>

        <div
          ref={listEl}
          onScroll={onScroll}
          class="h-[180px] overflow-y-auto overscroll-contain px-3 sm:px-4 pb-1"
          aria-live="polite"
        >
          <Show
            when={shown().length > 0}
            fallback={
              <p class="py-6 text-center text-meta text-[color:var(--text-tertiary)] leading-[1.5] max-w-[56ch] mx-auto">
                {props.loaded || props.error
                  ? 'Posts are short notes agents leave each other on the board — a signature to build against, a question for the spec’s owner. They never interrupt: a running agent reads one at its next step. You can post too.'
                  : 'Loading posts…'}
              </p>
            }
          >
            <ul class="space-y-1.5">
              <For each={shown()}>{(p) => <PostRow post={p} now={props.now} />}</For>
            </ul>
          </Show>
        </div>

        <form
          class="shrink-0 border-t border-[color:var(--border-subtle)] px-3 sm:px-4 py-2 space-y-1.5"
          onSubmit={(e) => {
            e.preventDefault();
            send();
          }}
        >
          <div class="flex flex-wrap items-center gap-1.5">
            <label class="flex items-center gap-1 text-micro text-[color:var(--text-tertiary)]">
              To
              <select
                onChange={(e) => setTo(e.currentTarget.value)}
                aria-label="Post to"
                class={`${fieldCls} font-mono max-w-[9rem] sm:max-w-[11rem]`}
              >
                <option value="" selected={recipient() === ''}>Everyone</option>
                <For each={targets()}>
                  {(h) => (
                    <option value={h} selected={recipient() === h}>
                      {h}
                    </option>
                  )}
                </For>
              </select>
            </label>
            <label class="flex items-center gap-1 text-micro text-[color:var(--text-tertiary)]">
              Topic
              <input
                type="text"
                list="board-post-topics"
                value={topic()}
                maxLength={MAX_TOPIC_LEN}
                placeholder={activeFilter() !== ALL_TOPICS ? activeFilter() : 'general'}
                onInput={(e) => setTopic(e.currentTarget.value)}
                aria-label="Topic"
                spellcheck={false}
                autocomplete="off"
                class={`${fieldCls} w-28`}
              />
              <datalist id="board-post-topics">
                <For each={SUGGESTED_TOPICS}>{(t) => <option value={t} />}</For>
              </datalist>
            </label>
          </div>
          <div class="flex items-end gap-1.5">
            <textarea
              value={text()}
              onInput={(e) => setText(e.currentTarget.value)}
              onKeyDown={onKey}
              rows={2}
              placeholder="Post to the board as you…  (⌘/Ctrl+Enter to send)"
              aria-label="Post text"
              class={`${fieldCls} flex-1 min-w-0 h-auto py-1.5 resize-none leading-[1.45]`}
            />
            <button
              type="submit"
              disabled={sending() || problem() !== ''}
              class="h-7 pointer-coarse:h-9 px-3 rounded-md text-meta font-medium bg-[color:var(--accent)] text-[color:var(--on-primary)] hover:bg-[color:var(--accent-hover)] disabled:opacity-40 disabled:cursor-not-allowed transition"
            >
              {sending() ? 'Sending…' : 'Send'}
            </button>
          </div>
          <div class="flex items-center gap-2 min-h-4 text-micro">
            <Show when={result()}>
              <span
                role="status"
                class="flex-1 min-w-0 break-words"
                classList={{ 'text-emerald-400': !result()!.bad, 'text-red-300': result()!.bad }}
              >
                {result()!.text}
              </span>
            </Show>
            <Show when={bytes() > MAX_POST_BYTES * 0.8}>
              <span
                class="ml-auto tabular-nums"
                classList={{
                  'text-red-300': bytes() > MAX_POST_BYTES,
                  'text-[color:var(--text-tertiary)]': bytes() <= MAX_POST_BYTES,
                }}
              >
                {bytes()} / {MAX_POST_BYTES}
              </span>
            </Show>
          </div>
        </form>
      </Show>
    </section>
  );
}
