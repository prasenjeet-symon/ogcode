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
    return localStorage.getItem(COLLAPSE_KEY) !== '0';
  } catch {
    return true;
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
    <li class="group relative pl-3 pr-2 py-2 rounded-md transition-colors hover:bg-[color:var(--bg-elevated)]">
      <span
        aria-hidden="true"
        class="absolute left-0 top-2 bottom-2 w-[2px] rounded-full"
        classList={{
          'bg-[color:var(--accent-fg)]': fromUser(),
          'bg-[color:var(--border-default)]': !fromUser(),
        }}
      />
      <div class="flex items-center flex-wrap gap-x-1.5 gap-y-0.5 text-micro">
        <span
          class="font-mono font-medium"
          classList={{ 'text-[color:var(--accent-ink)]': fromUser(), 'text-foreground': !fromUser() }}
        >
          {route().from}
        </span>
        <span aria-hidden="true" class="text-[color:var(--text-muted)]">
          →
        </span>
        <span class="font-mono text-[color:var(--text-tertiary)]">{route().to}</span>
        <span class="inline-flex items-center h-[1.125rem] px-1.5 rounded bg-[color:var(--bg-elevated)] text-[color:var(--text-tertiary)] group-hover:bg-[color:var(--bg-hover)] transition-colors">
          #{props.post.topic}
        </span>
        <span class="ml-auto pl-2 tabular-nums text-[color:var(--text-tertiary)]">
          {formatPostAge(props.post.createdAt, props.now)}
        </span>
      </div>
      <div
        class={`mt-1 text-meta whitespace-pre-wrap break-words leading-[1.55] ${
          fromUser() ? 'text-foreground' : 'text-muted-foreground'
        } ${long() && !expanded() ? 'line-clamp-3' : ''}`}
      >
        {props.post.text}
      </div>
      <Show when={long()}>
        <button
          type="button"
          onClick={() => setExpanded(!expanded())}
          aria-expanded={expanded()}
          class="mt-0.5 inline-flex items-center gap-1 py-1 pointer-coarse:py-2 text-micro text-[color:var(--text-tertiary)] hover:text-foreground transition-colors"
        >
          {expanded() ? 'Show less' : 'Show more'}
          <svg
            class="w-2.5 h-2.5 transition-transform"
            classList={{ 'rotate-180': expanded() }}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2.4"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="m6 9 6 6 6-6" />
          </svg>
        </button>
      </Show>
    </li>
  );
}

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
  // The newest post, for the folded header's one-line teaser.
  const latest = () => props.posts[props.posts.length - 1] ?? null;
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
    `shrink-0 inline-flex items-center gap-1 h-5 pointer-coarse:h-7 px-2 rounded-full border text-micro transition-colors ${
      on
        ? 'border-transparent bg-[color:var(--accent-soft)] text-[color:var(--accent-ink)] shadow-[inset_0_0_0_1px_var(--accent-ring)]'
        : 'border-[color:var(--border-subtle)] text-[color:var(--text-tertiary)] hover:text-muted-foreground hover:bg-[color:var(--bg-elevated)]'
    }`;
  const canSend = () => !sending() && problem() === '';

  return (
    <section
      aria-label="Board posts"
      class="shrink-0 border-t border-[color:var(--border-subtle)] bg-background flex flex-col"
    >
      <div class="h-9 pointer-coarse:h-11 shrink-0 flex items-center gap-2 px-3 sm:px-4">
        <button
          type="button"
          onClick={toggle}
          aria-expanded={!collapsed()}
          class="group flex items-center gap-1.5 h-full text-ui font-semibold text-foreground hover:text-[color:var(--accent-ink)] transition-colors pointer-coarse:min-h-11"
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
          <span class="inline-flex items-center justify-center min-w-5 h-[1.125rem] px-1.5 rounded-full bg-[color:var(--bg-elevated)] text-micro font-normal tabular-nums text-[color:var(--text-tertiary)] group-hover:bg-[color:var(--bg-hover)] transition-colors">
            {props.posts.length}
          </span>
        </button>
        <Show when={!collapsed() && chips().length > 0}>
          <div class="flex items-center gap-1 overflow-x-auto min-w-0 ml-auto" role="group" aria-label="Filter by topic">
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
                  <span class="tabular-nums opacity-60">{c.count}</span>
                </button>
              )}
            </For>
          </div>
        </Show>
        <Show when={collapsed() && latest()}>
          <div
            aria-hidden="true"
            class="ml-auto min-w-0 hidden sm:flex items-center gap-1.5 text-micro text-[color:var(--text-tertiary)] pointer-events-none"
          >
            <span class="shrink-0 font-mono text-muted-foreground">
              {postRoute(latest()!).from} → {postRoute(latest()!).to}
            </span>
            <span class="truncate">· {latest()!.text.replace(/\s+/g, ' ')}</span>
            <span class="shrink-0 tabular-nums">{formatPostAge(latest()!.createdAt, props.now)}</span>
          </div>
        </Show>
      </div>

      <Show when={!collapsed()}>
        <Show when={props.error}>
          <div role="alert" class="mx-3 sm:mx-4 mb-1.5 px-2.5 py-1.5 flex items-start gap-2 rounded-md text-micro text-red-300 bg-red-500/10 border border-red-500/20">
            <span class="flex-1 min-w-0 break-words leading-[1.4]">{props.error}</span>
            <button type="button" onClick={props.onRetry} class="shrink-0 font-medium underline underline-offset-2">
              Retry
            </button>
          </div>
        </Show>

        <div
          ref={listEl}
          onScroll={onScroll}
          class="h-[clamp(168px,26vh,280px)] overflow-y-auto overscroll-contain px-2 sm:px-3 pb-1 [scrollbar-width:thin]"
          aria-live="polite"
        >
          <Show
            when={shown().length > 0}
            fallback={
              <p class="px-4 py-8 text-center text-meta text-[color:var(--text-tertiary)] leading-[1.5] max-w-[56ch] mx-auto">
                {props.loaded || props.error
                  ? 'Posts are short notes agents leave each other on the board — a signature to build against, a question for the spec’s owner. They never interrupt: a running agent reads one at its next step. You can post too.'
                  : 'Loading posts…'}
              </p>
            }
          >
            <ul class="space-y-0.5">
              <For each={shown()}>{(p) => <PostRow post={p} now={props.now} />}</For>
            </ul>
          </Show>
        </div>

        <form
          class="shrink-0 px-3 sm:px-4 pt-1.5 pb-2.5"
          onSubmit={(e) => {
            e.preventDefault();
            send();
          }}
        >
          <div class="rounded-[10px] border border-[color:var(--border-default)] bg-card shadow-sm transition-[border-color,box-shadow] focus-within:border-[color:var(--accent-fg)] focus-within:shadow-[0_0_0_3px_var(--accent-soft)]">
            <textarea
              value={text()}
              onInput={(e) => setText(e.currentTarget.value)}
              onKeyDown={onKey}
              rows={2}
              placeholder="Post to the board as you…"
              aria-label="Post text"
              class="block w-full bg-transparent px-3 pt-2 pb-1 text-meta leading-[1.5] text-foreground placeholder:text-[color:var(--text-muted)] resize-none focus:outline-none pointer-coarse:text-[16px]"
            />
            <div class="flex items-center gap-1 px-2 pb-2">
              <label class="inline-flex items-center gap-1 h-6 pointer-coarse:h-8 pl-1.5 pr-1 rounded-md text-micro text-[color:var(--text-tertiary)] hover:bg-[color:var(--bg-elevated)] focus-within:bg-[color:var(--bg-elevated)] transition-colors">
                To
                <select
                  onChange={(e) => setTo(e.currentTarget.value)}
                  aria-label="Post to"
                  class="bg-transparent text-meta text-foreground font-mono cursor-pointer focus:outline-none max-w-[8rem] sm:max-w-[11rem]"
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
              <label class="inline-flex items-center gap-1 h-6 pointer-coarse:h-8 pl-1.5 pr-1 rounded-md text-micro text-[color:var(--text-tertiary)] hover:bg-[color:var(--bg-elevated)] focus-within:bg-[color:var(--bg-elevated)] transition-colors">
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
                  class="w-20 bg-transparent text-meta text-foreground placeholder:text-[color:var(--text-muted)] focus:outline-none pointer-coarse:text-[16px]"
                />
                <datalist id="board-post-topics">
                  <For each={SUGGESTED_TOPICS}>{(t) => <option value={t} />}</For>
                </datalist>
              </label>
              <span class="flex-1 min-w-0" />
              <Show when={text().trim() !== '' && problem() !== ''}>
                <span class="truncate text-micro text-red-300">{problem()}</span>
              </Show>
              <Show when={bytes() > MAX_POST_BYTES * 0.8}>
                <span
                  class="shrink-0 tabular-nums text-micro"
                  classList={{
                    'text-red-300': bytes() > MAX_POST_BYTES,
                    'text-[color:var(--text-tertiary)]': bytes() <= MAX_POST_BYTES,
                  }}
                >
                  {bytes()} / {MAX_POST_BYTES}
                </span>
              </Show>
              <span class="hidden sm:inline shrink-0 text-micro text-[color:var(--text-tertiary)]">⌘/Ctrl+Enter</span>
              <button
                type="submit"
                disabled={!canSend()}
                aria-label="Send post"
                title={sending() ? 'Sending…' : problem() || 'Send (⌘/Ctrl+Enter)'}
                class="send-btn"
                classList={{ 'is-ready': canSend() }}
              >
                <Show
                  when={sending()}
                  fallback={
                    <svg class="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                      <path d="M12 19V5m0 0l-6 6m6-6l6 6" />
                    </svg>
                  }
                >
                  <svg class="w-3.5 h-3.5 animate-spin" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" aria-hidden="true">
                    <path d="M21 12a9 9 0 1 1-6.2-8.56" />
                  </svg>
                </Show>
              </button>
            </div>
          </div>
          <Show when={result()}>
            <p
              role="status"
              class="mt-1.5 px-1 text-micro break-words"
              classList={{ 'text-emerald-400': !result()!.bad, 'text-red-300': result()!.bad }}
            >
              {result()!.text}
            </p>
          </Show>
        </form>
      </Show>
    </section>
  );
}
