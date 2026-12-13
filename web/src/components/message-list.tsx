import { Show, For, batch, createEffect, createMemo, on, createSignal, onMount, onCleanup } from 'solid-js';
import { useSession } from '../context/session';
import { useTheme } from '../context/theme';
import MessageItem, { summarizeInput } from './message-item';
import CompactTurn from './compact-turn';
import { createChatScroll } from '../lib/chat-scroll';
import { SavedScroll } from '../lib/scroll-memory';
import JumpToLatest from './jump-to-latest';
import { JumpToQuestion } from './ask-user-card';
import LoadingOlder from './loading-older';
import { whenScrollIdle } from '../lib/scroll-idle';
import Logo from './logo';
import { ActivityHeatmap } from './activity-heatmap';

function isToolResultMessage(msg: any): boolean {
  if (msg.info.role !== 'user') return false;
  const parts = msg.parts || [];
  return parts.length > 0 && parts.every((p: any) => p.type === 'tool');
}

function isEmptyInProgress(msg: any): boolean {
  if (msg.info.role !== 'assistant') return false;
  if (msg.info.finish || msg.info.error) return false;
  return (msg.parts || []).length === 0;
}

// How far outside the viewport rows are mounted: every row within REACH_PX of
// the viewport is, always. The transcript scrolls on the compositor, which
// does not wait for this list — a row that is not mounted by the time the
// view gets there is a band of bare background. So the distance is a head
// start, measured in time: at a 7,000 px/s fling, mounting one tall row on a
// busy machine (100–140 ms measured at a quarter of this machine's speed)
// costs about 1,000 px of travel, and 2,800 px leaves room for two of those
// back to back. It also means a flick shorter than that mounts nothing while
// it moves: the rows were mounted while the reader was reading.
const REACH_PX = 2800;

// A mounted row stays until it is this far out. The gap to REACH_PX is the
// hysteresis: the small shifts that follow a measurement cross one line or
// the other, never both, so they cannot mount a row and unmount it again.
const RELEASE_PX = REACH_PX + 700;

// A session opens with only this much mounted either side, so its first paint
// waits on about a screenful of rows, and the reach then grows a step per
// idle period (growReach). SCROLL_REACH_PX is the floor once the reader
// starts moving before that has finished.
const OPEN_REACH_PX = 500;
const SCROLL_REACH_PX = 1400;
const REACH_STEP_PX = 600;

// The reach is constant, never banked from scroll speed: measured on a
// 1,484-message session, widening it while the view moved and narrowing it
// after mounted ~65% more rows, and every long task was one of those bursts.

// Start fetching the page above once the reader is this close to the top, so
// it has landed before they get there. A page is tens of thousands of pixels
// of history, so asking early costs nothing; asking late is a wall at the top
// for as long as the page takes to arrive — through a tunnel, with a
// multi-megabyte page, that is most of a second.
const LOAD_OLDER_PX = 6000;

// The height assumed for a row before any row has been measured. Once rows
// have been measured, an unmeasured row is assumed to be the average of every
// row of its kind measured so far.
const DEFAULT_ROW_H = 96;

interface Row {
  key: string;
  msg: any;
  user: boolean;
  /** Compact mode only: every message of the turn, the user's first. */
  turn?: any[];
}

interface Rows {
  list: Row[];
  byKey: Map<string, Row>;
  index: Map<string, number>;
}

// The row the reader is looking at, and the distance from the top of the
// scrollport to its top edge (negative when the row starts above it).
interface Anchor {
  key: string;
  offset: number;
}

const sameKeys = (a: string[], b: string[]) => a.length === b.length && a.every((k, i) => k === b[i]);
const sameAnchor = (a: Anchor | null, b: Anchor | null) =>
  a === b || (!!a && !!b && a.key === b.key && Math.abs(a.offset - b.offset) < 0.5);

/**
 * The transcript.
 *
 * A long conversation is thousands of DOM nodes — a 300-message session is
 * ~9k nodes and ~1s of layout on every switch. Only the rows near the viewport
 * are mounted here; the rest are represented by the two pad divs that keep the
 * scrollbar honest. `lib/chat-scroll.ts` still sees a flow of child rows, so
 * restore / follow / jump-to-latest work as before.
 *
 * The pads are estimates until their rows have been seen, so the layout above
 * the reader keeps changing: a row mounts at its real height in place of an
 * estimate, a measurement moves the estimate behind the pads, a page of
 * history lands, a diagram finishes rendering. None of that may move what the
 * reader is looking at. The row they are on is held instead (see holdReader):
 * after any change that is not their own scroll it is put back at the same
 * offset from the top of the scrollport, read off the DOM rather than the
 * height model, before the frame is painted.
 *
 * Rows are keyed by message id, never by position: a page of history landing
 * above, or a message updating as it streams, keeps every mounted row's DOM —
 * and so the row being held.
 *
 * Each row's rhythm gap (see .chat-flow in the stylesheet) is applied inline
 * rather than by CSS, because the row above it may be unmounted and the sibling
 * selectors cannot see it.
 */
export default function MessageList() {
  const session = useSession();
  const theme = useTheme();
  const compact = () => theme.compactTurns();
  const [unreadCount, setUnreadCount] = createSignal(0);
  // The newest message the reader has seen. Unread is what is newer than it,
  // so history paged in above never counts as news.
  const [lastSeenId, setLastSeenId] = createSignal('');

  // What the working indicator says. A slow tool call is where the user most
  // needs to know the agent is not stuck, so with one call in flight the line
  // names it and what it is working on — "Running bash  npm test" — rather than
  // a generic "Running tools" that could mean anything, for any length of time.
  // "Preparing" is the stretch before that: the model is still writing the
  // call's arguments (a long file for write, say), so nothing is running yet.
  const working = createMemo((): { label: string; detail: string | null } => {
    if (session.waitingForSummary()) return { label: 'Finishing the last turn’s summary', detail: null };
    const live = session.liveTools();
    if (live.length === 0) return { label: 'Thinking', detail: null };
    const preparing = live.every((t) => t.state?.status === 'pending');
    if (live.length === 1) {
      const t = live[0];
      const name = t.state?.title || t.tool || 'tool';
      return preparing
        ? { label: `Preparing ${name}`, detail: null }
        : { label: `Running ${name}`, detail: summarizeInput(t.tool, t.state?.input) };
    }
    const names = [...new Set(live.map((t) => t.state?.title || t.tool).filter(Boolean))];
    return {
      label: preparing ? `Preparing ${live.length} tool calls` : `Running ${live.length} tools`,
      detail: names.join(', ') || null,
    };
  });

  const visibleMessages = createMemo(() => {
    const activeId = session.activeSession()?.id;
    return session.messages()
      .filter((msg: any) => msg.info.sessionId === activeId)
      .filter((msg: any) => !isToolResultMessage(msg) && !isEmptyInProgress(msg));
  });

  const rows = createMemo<Rows>(() => {
    const msgs = visibleMessages();
    const list: Row[] = [];
    const byKey = new Map<string, Row>();
    const index = new Map<string, number>();
    if (!compact()) {
      for (let i = 0; i < msgs.length; i++) {
        const msg = msgs[i];
        const row = { key: msg.info.id, msg, user: msg.info.role === 'user' };
        list.push(row);
        byKey.set(row.key, row);
        index.set(row.key, i);
      }
      return { list, byKey, index };
    }
    // Compact mode: one row per turn, keyed by the turn's first message so a
    // streaming reply keeps the row (and the reading position) it already had.
    // A display-only user message (mid-turn guidance, a board receipt) was
    // delivered INTO the running turn, never sent as a new prompt, so it
    // folds into the turn it landed in instead of splitting it in two.
    for (const msg of msgs) {
      const isUser = msg.info.role === 'user';
      const tail = list[list.length - 1];
      if (isUser && msg.info.displayOnly && tail?.turn) {
        tail.turn.push(msg);
      } else if (isUser || !tail) {
        const row: Row = { key: msg.info.id, msg, user: isUser, turn: [msg] };
        list.push(row);
        byKey.set(row.key, row);
        index.set(row.key, list.length - 1);
      } else {
        tail.turn!.push(msg);
      }
    }
    return { list, byKey, index };
  });

  // A compact row is far taller than the user bubble it starts with, so its
  // unmeasured estimate comes from the other-rows average, not the user one.
  const rowEstimateUser = (row: Row) => !!row.user && !row.turn;

  const tailKey = () => {
    const { list } = rows();
    return list.length ? list[list.length - 1].key : '';
  };

  const newestId = () => {
    const { list } = rows();
    return list.length ? list[list.length - 1].key : '';
  };

  const markSeen = () => {
    setUnreadCount(0);
    setLastSeenId(newestId());
  };
  const countUnread = () => {
    const seen = lastSeenId();
    const { list } = rows();
    let n = 0;
    for (let i = list.length - 1; i >= 0 && list[i].key > seen; i--) n++;
    return n;
  };

  const [scrollTop, setScrollTop] = createSignal(0);
  const [viewportHeight, setViewportHeight] = createSignal(0);

  // The row the reader is on (see holdReader). Re-read from the DOM on every
  // scroll the reader makes; null while the view follows the bottom, where
  // chat-scroll pins it instead.
  const [reader, setReader] = createSignal<Anchor | null>(null, { equals: sameAnchor });

  // The scroll position as of the last frame: whatever the reader saw last,
  // after this list's own corrections. A scroll event's distance from it is
  // the reader's own scroll.
  let lastTop = 0;

  // Until when a turn that just ended still counts as live for following
  // the bottom (see the live option below).
  let liveGraceUntil = 0;
  createEffect(on(
    () => session.loading() || session.hasRunningTools(),
    (running, was) => {
      if (was && !running) liveGraceUntil = performance.now() + 1500;
    },
  ));

  // A session's first page that is slow to land (a remote server, a cold
  // one) gets the loading pill; one that lands within a few frames gets
  // nothing, so a quick switch never shows a pill for a blink.
  const [slowOpening, setSlowOpening] = createSignal(false);
  createEffect(() => {
    if (!session.opening()) {
      setSlowOpening(false);
      return;
    }
    const timer = setTimeout(() => setSlowOpening(true), 400);
    onCleanup(() => clearTimeout(timer));
  });

  // The row on screen while the view follows the bottom. An instant pin hides
  // every change above the viewport — the bottom is fixed, so they move
  // nothing visible. A glide (chat-scroll) leaves the view short of the bottom
  // for a few frames, and a change above it then would shove the visible text
  // down: a burst re-measures the streaming row, the averages move, and the
  // pad standing in for the unmounted rows above grows by hundreds of pixels.
  // So while a glide runs this row is held like the reader's (holdReader),
  // and only growth at the bottom is left for the glide to close. Re-read
  // after every glide write and scroll; non-reactive, it positions nothing.
  let followAnchor: Anchor | null = null;

  // Follows new content only while the view is at the bottom, and holds the
  // reading position anywhere else. See lib/chat-scroll.ts.
  const scroll = createChatScroll({
    key: () => {
      const id = session.activeSession()?.id || '';
      return id ? `chat:${id}` : '';
    },
    onAtBottom: markSeen,
    // A restore or a jump moves the view to a position of its own choosing:
    // mount the rows there in the same frame rather than paint the spacer for
    // one, and let the next scroll event read the row that is on screen.
    onWrite: (top) => {
      lastTop = top;
      followAnchor = scroll.stickToBottom() ? readAnchor() : null;
      batch(() => {
        setReader(null);
        setScrollTop(top);
      });
    },
    // This list holds the reader's row itself (holdReader), off the DOM, in
    // the same frame as every change; a second writer after it would move the
    // view twice per change.
    anchoredByList: true,
    // The saved anchor is this list's own reading-row anchor (§1), never
    // chat-scroll's offsetTop search over content children (pads and the
    // working indicator included, no row keys): reader() first — cheapest,
    // already DOM-derived — else a fresh DOM read. An anchor whose row is
    // not in the transcript is no anchor: returning null lets chat-scroll
    // skip saving rather than overwrite a good record with a pixel guess.
    getAnchor: () => {
      const { byKey } = rows();
      // Fresh DOM read FIRST. chat-scroll's scroll listener runs before
      // onScrollEvt updates reader(), so reader() here is the previous
      // event's anchor — saving it lands restore one wheel-burst stale
      // (~240px in testing). readAnchor() reads rects off the DOM as of
      // THIS event. reader() is only the fallback for the frame where no
      // mounted row can be read yet.
      const a = readAnchor();
      if (a && byKey.has(a.key)) return { anchorId: a.key, anchorOffset: a.offset };
      const held = reader();
      return held && byKey.has(held.key) ? { anchorId: held.key, anchorOffset: held.offset } : null;
    },
    // Put the view back on the anchor row the reader left it on. The anchor
    // can sit in history this mount does not hold yet, so older pages are
    // fetched until it is present, then the window is placed on it.
    onRestore: (saved) => restoreToAnchor(saved),
    // A running turn is when content arrives in bursts; following the bottom
    // glides then (see lib/chat-scroll.ts) instead of jumping a burst a frame.
    // The grace after it ends covers the turn's last landing: in compact mode
    // the whole answer appears only once its message finishes, which is the
    // moment the turn stops being live.
    live: () =>
      session.loading() || session.hasRunningTools() || performance.now() < liveGraceUntil,
  });

  // Measured heights, keyed by message id. Non-reactive on purpose; the
  // version signal below is what schedules a re-layout.
  const heights = new Map<string, number>();
  const [heightsVersion, setHeightsVersion] = createSignal(0);

  // Heights from recently visited sessions, so a switch back starts with the
  // layout already accurate instead of estimating and jumping. The map holds
  // copies: heights above is swapped in place, so nothing aliases it.
  const heightsBySession = new Map<string, {
    heights: Map<string, number>;
    kinds: Map<string, boolean>;
    userSum: number;
    userN: number;
    otherSum: number;
    otherN: number;
  }>();

  // Running totals over every row measured so far, by kind, for the rows never
  // shown. The estimate must not follow the mounted window: one that did moved
  // the window, which changed the estimate, which moved the window back — two
  // layouts that alternated every frame and remounted rows forever at rest.
  // Totals over all measured rows only ever converge.
  let userSum = 0;
  let userN = 0;
  let otherSum = 0;
  let otherN = 0;
  // Which bucket each measured key was counted in. A row can change kind
  // without changing its key — toggling compact mode turns a folded turn
  // (keyed by its user message, "other" bucket) back into a plain user row
  // ("user" bucket) — and record() must move the height between buckets
  // rather than apply the delta twice and drift both sums on every toggle.
  const heightKind = new Map<string, boolean>();
  const estimate = (user: boolean) => {
    if (user && userN) return userSum / userN;
    if (!user && otherN) return otherSum / otherN;
    const n = userN + otherN;
    return n ? (userSum + otherSum) / n : DEFAULT_ROW_H;
  };
  // Record a row's measured height; reports whether the layout changed.
  const record = (key: string, user: boolean, h: number) => {
    const prev = heights.get(key);
    const prevKind = heightKind.get(key);
    if (prev !== undefined && prevKind === user && Math.abs(prev - h) < 0.5) return false;
    const bucket = (isUser: boolean, delta: number, countDelta: number) => {
      if (isUser) { userSum += delta; userN += countDelta; }
      else { otherSum += delta; otherN += countDelta; }
    };
    if (prev !== undefined && prevKind !== undefined && prevKind !== user) {
      // The row migrated buckets: take its old height out of the old bucket in
      // full, then count the new height in the new one.
      bucket(prevKind, -prev, -1);
      bucket(user, h, 1);
    } else {
      bucket(user, h - (prev ?? 0), prev === undefined ? 1 : 0);
    }
    heightKind.set(key, user);
    heights.set(key, h);
    return true;
  };

  // Drop every measured height whose row is gone (a deleted message), taking
  // its height back out of its bucket so the averages stay honest (§9). A
  // height with no recorded kind (a legacy cache entry) is dropped without a
  // bucket adjustment — its bucket is unknowable — rather than guessed.
  const pruneHeightsTo = (keep: Set<string>) => {
    for (const [key, h] of heights) {
      if (keep.has(key)) continue;
      const kind = heightKind.get(key);
      if (kind === true) { userSum -= h; userN -= 1; }
      else if (kind === false) { otherSum -= h; otherN -= 1; }
      heights.delete(key);
      heightKind.delete(key);
    }
  };
  // rem is viewport-scaled (see :root in the stylesheet), so the gaps are
  // resolved against it, and re-resolved when the viewport resizes.
  const rootRem = () => {
    const v = parseFloat(getComputedStyle(document.documentElement).fontSize);
    return Number.isFinite(v) && v > 0 ? v : 16;
  };
  const [rem, setRem] = createSignal(rootRem());

  // Content chrome in layout coordinates (§4): the content div's own padding
  // (pt-6/pb-4) sits outside the row model below, so DOM scrollTop and layout
  // coordinates disagreed by that padding — anchors, pads and the mounted
  // window all read ~24px off. chromeTop/chromeBottom put the padding inside
  // the model (tops offset by chromeTop, total carries both), so scrollTop
  // and layout coordinates are the same space. Measured from the computed
  // style, re-read on resize/rem change in scrollPortObserver and at mount
  // in the content ref.
  const [chromeTop, setChromeTop] = createSignal(0);
  const [chromeBottom, setChromeBottom] = createSignal(0);
  // Height of the trailing in-flow content after the bottom pad (the working
  // indicator, margin included), measured when it renders and 0 when hidden,
  // so layout().total matches the DOM height either way.
  const [trailingH, setTrailingH] = createSignal(0);
  let workingEl: HTMLElement | undefined;
  const measureChrome = () => {
    if (!contentEl) return;
    const cs = getComputedStyle(contentEl);
    const pt = parseFloat(cs.paddingTop);
    const pb = parseFloat(cs.paddingBottom);
    batch(() => {
      if (Number.isFinite(pt)) setChromeTop(pt);
      if (Number.isFinite(pb)) setChromeBottom(pb);
    });
  };
  const measureTrailing = (el: HTMLElement) => {
    workingEl = el;
    const mt = parseFloat(getComputedStyle(el).marginTop);
    setTrailingH(el.offsetHeight + (Number.isFinite(mt) ? mt : 0));
  };
  // The indicator unmounts without its ref firing again, so zero the
  // trailing height when its condition goes false.
  createEffect(on(
    () => !compact() && (session.loading() || session.hasRunningTools()),
    (shown) => {
      if (!shown) {
        workingEl = undefined;
        setTrailingH(0);
      } else if (workingEl) measureTrailing(workingEl);
    },
  ));

  // Cumulative layout: where each row's margin-box begins, the gap that
  // precedes it, and the total content height.
  const layout = createMemo(() => {
    heightsVersion();
    const r = rem();
    const { list } = rows();
    const tight = 0.625 * r;
    const afterUser = 1.125 * r;
    const beforeUser = 1.875 * r;

    const gaps = new Array<number>(list.length);
    const tops = new Array<number>(list.length);
    let acc = chromeTop();
    for (let i = 0; i < list.length; i++) {
      let gap = 0;
      if (i > 0) {
        if (list[i].user) gap = beforeUser;
        else if (list[i - 1].user) gap = afterUser;
        else gap = tight;
      }
      gaps[i] = gap;
      tops[i] = acc;
      const h = heights.get(list[i].key);
      acc += gap + (h === undefined ? estimate(rowEstimateUser(list[i])) : h);
    }
    return { gaps, tops, total: acc + chromeBottom() + trailingH() };
  });

  // The mounted window, remembered as its first and last message ids so that a
  // page landing above (which shifts every index) still means the same rows.
  let held: { first: string; last: string } | null = null;

  // Where the viewport starts, in layout coordinates. While a row is held the
  // viewport is wherever that row puts it — holdReader is about to scroll it
  // there — so a change to the estimates above (a page landing, a measurement
  // moving the average) moves the window with the row instead of leaving it at
  // a pixel offset that now means different rows and unmounting the one held.
  const viewTop = () => {
    const a = reader();
    if (a && !scroll.stickToBottom()) {
      const i = rows().index.get(a.key);
      if (i !== undefined) {
        const lay = layout();
        return lay.tops[i] + lay.gaps[i] - a.offset;
      }
    }
    return scrollTop();
  };

  // How far the mounted window reaches past the viewport right now: REACH_PX
  // once a session has settled, less while it is still opening (growReach).
  const [reach, setReach] = createSignal(OPEN_REACH_PX);

  // Grow the reach to REACH_PX a step per idle period, never during a scroll:
  // each step mounts the next rows out, and that is exactly the work a scroll
  // should not have to wait for.
  let cancelGrow = () => {};
  const growReach = () => {
    cancelGrow();
    if (reach() >= REACH_PX) return;
    cancelGrow = whenScrollIdle(() => {
      // Nothing to mount yet — the session's first page is still on its way.
      // Growing now would hand that page the full reach to mount in its
      // first paint; the effect below starts this again when rows land.
      if (rows().list.length === 0) return;
      setReach((r) => Math.min(REACH_PX, r + REACH_STEP_PX));
      growReach();
    }, 120);
  };
  onCleanup(() => cancelGrow());
  createEffect(on(
    () => rows().list.length > 0,
    (has) => {
      if (has) growReach();
    },
    { defer: true },
  ));

  // The mounted window: every row within reach of the viewport, plus the rows
  // already mounted that are still within RELEASE_PX. Rows enter one at a
  // time as the reach line crosses them, and leave the same way.
  const windowRange = createMemo(
    () => {
      const { list, index } = rows();
      const n = list.length;
      if (n === 0) {
        held = null;
        return { start: 0, end: 0 };
      }
      const { tops, total } = layout();
      const vh = viewportHeight();
      // Clamped so a position past the end (the "open at the bottom" default
      // below) mounts the last screenful rather than a single row.
      const top = Math.min(viewTop(), Math.max(0, total - vh));
      const bottom = top + vh;

      // Binary searches keep this cheap — it runs on every scroll frame.
      // The last row starting at or above `y`: the row `y` falls in.
      const rowAt = (y: number) => {
        let lo = 0;
        let hi = n - 1;
        let at = 0;
        while (lo <= hi) {
          const mid = (lo + hi) >> 1;
          if (tops[mid] <= y) {
            at = mid;
            lo = mid + 1;
          } else {
            hi = mid - 1;
          }
        }
        return at;
      };
      // The first row starting below `y`, from `from` on.
      const firstBelow = (y: number, from: number) => {
        let lo = from;
        let hi = n - 1;
        let at = n;
        while (lo <= hi) {
          const mid = (lo + hi) >> 1;
          if (tops[mid] > y) {
            at = mid;
            hi = mid - 1;
          } else {
            lo = mid + 1;
          }
        }
        return at;
      };

      const r = reach();
      let start = rowAt(top - r);
      let end = Math.max(firstBelow(bottom + r, start), start + 1);

      if (held) {
        const s = index.get(held.first);
        const e = index.get(held.last);
        // Only a window that touches the new one is carried over. After a
        // jump (restore, jump to latest) the two are far apart, and joining
        // them would mount everything in between.
        if (s !== undefined && e !== undefined && s <= e && s <= end && e + 1 >= start) {
          const keepStart = rowAt(top - RELEASE_PX);
          const keepEnd = firstBelow(bottom + RELEASE_PX, keepStart);
          start = Math.max(keepStart, Math.min(s, start));
          end = Math.min(keepEnd, Math.max(e + 1, end));
        }
      }
      held = { first: list[start].key, last: list[end - 1].key };
      return { start, end };
    },
    undefined,
    { equals: (a, b) => a.start === b.start && a.end === b.end },
  );

  const mountedKeys = createMemo(
    () => {
      const { start, end } = windowRange();
      const { list } = rows();
      const out = new Array<string>(end - start);
      for (let i = start; i < end; i++) out[i - start] = list[i].key;
      return out;
    },
    undefined,
    { equals: sameKeys },
  );

  // Pads are DOM heights inside the content padding, so in layout
  // coordinates they stop at the chrome (§4): the top pad is everything
  // above the first mounted row minus paddingTop, the bottom pad is
  // everything below the last mounted row minus paddingBottom and the
  // trailing working indicator.
  const topPad = () => {
    const { start } = windowRange();
    return start > 0 ? layout().tops[start] - chromeTop() : 0;
  };
  const bottomPad = () => {
    const { end } = windowRange();
    const lay = layout();
    return end < rows().list.length
      ? Math.max(0, lay.total - lay.tops[end] - chromeBottom() - trailingH())
      : 0;
  };

  let scrollEl: HTMLElement | undefined;
  let contentEl: HTMLElement | undefined;

  // The mounted row elements by message id.
  const rowEls = new Map<string, HTMLElement>();

  // The row to hold, as the DOM has it right now: the first mounted row whose
  // top edge is on screen. Not the row cut by the top edge — that one is
  // mostly out of sight, and is usually the row that just scrolled in and is
  // still growing (a diagram rendering, a long prompt collapsing behind "Show
  // more"); holding its top would push everything the reader is looking at
  // down by the growth. Only when one row fills the whole screen is it held.
  const readAnchor = (): Anchor | null => {
    if (!scrollEl) return null;
    const top = scrollEl.getBoundingClientRect().top;
    const bottom = top + scrollEl.clientHeight;
    let cut: Anchor | null = null;
    for (const key of mountedKeys()) {
      const el = rowEls.get(key);
      if (!el) continue;
      const r = el.getBoundingClientRect();
      if (r.top >= bottom) break;
      if (r.top >= top) return { key, offset: r.top - top };
      if (r.bottom > top && !cut) cut = { key, offset: r.top - top };
    }
    return cut;
  };

  // Put the reader's row back where they last saw it. Read off the DOM, so it
  // is exact whatever the height model believes, and applied as a relative
  // scrollTop write, which composes with a scroll the compositor has applied
  // but not yet reported. Writes nothing reactive, so it is safe inside a
  // ResizeObserver callback.
  const holdReader = () => {
    if (!scrollEl) return;
    if (scroll.stickToBottom()) {
      // Following the bottom: hold the on-screen row only while a glide
      // runs (see followAnchor); otherwise keep it fresh for the next one.
      if (!scroll.gliding()) {
        followAnchor = readAnchor();
      } else if (followAnchor) {
        const el = rowEls.get(followAnchor.key);
        if (el) {
          const delta = el.getBoundingClientRect().top - scrollEl.getBoundingClientRect().top - followAnchor.offset;
          if (Math.abs(delta) >= 0.5) {
            scrollEl.scrollTop += delta;
            scroll.markOwn();
          }
        }
      }
      lastTop = scrollEl.scrollTop;
      return;
    }
    const a = reader();
    const el = a ? rowEls.get(a.key) : undefined;
    if (a && el) {
      const delta = el.getBoundingClientRect().top - scrollEl.getBoundingClientRect().top - a.offset;
      if (Math.abs(delta) >= 0.5) scrollEl.scrollTop += delta;
    }
    lastTop = scrollEl.scrollTop;
  };

  // Bring the held row up to date before anything reads where the reader is.
  // Since the last frame it has moved by their own scroll and by nothing else:
  // a layout change that has not been painted yet — a diagram that finished
  // rendering, an image that decoded — is taken back out here, where reading
  // positions off the DOM afresh would take it in as where the reader is.
  const catchUpReader = () => {
    const a = reader();
    if (!a || !scrollEl) return;
    setReader({ key: a.key, offset: a.offset - (scrollEl.scrollTop - lastTop) });
    holdReader();
  };

  // New heights reach the layout — and so the pads, and the estimate behind
  // them — on the next frame, never inside the observer: re-rendering the pads
  // there would resize what is being observed mid-callback. The reader's row
  // is held across it in the same frame.
  let commitRaf = 0;
  const scheduleCommit = () => {
    if (commitRaf) return;
    commitRaf = requestAnimationFrame(() => {
      commitRaf = 0;
      setHeightsVersion((v) => v + 1);
      holdReader();
      if (scrollEl) setScrollTop(scrollEl.scrollTop);
    });
  };

  // Every mounted row is observed, so its height is known after the layout
  // that gives it one and before that layout is painted: the first observation
  // of a row just mounted carries its real height in place of the estimate, a
  // later one an image, a diagram or a disclosure that changed it.
  const rowObserver = new ResizeObserver((entries) => {
    const { byKey } = rows();
    let changed = false;
    for (const entry of entries) {
      const el = entry.target as HTMLElement;
      const key = el.dataset.vkey;
      if (!key || rowEls.get(key) !== el) continue;
      const row = byKey.get(key);
      if (!row) continue;
      const h = entry.borderBoxSize?.[0]?.blockSize ?? el.getBoundingClientRect().height;
      // A row that is not rendered (a hidden ancestor) reports 0; recording
      // it would collapse the row in the model.
      if (!(h > 0)) continue;
      if (record(key, rowEstimateUser(row), h)) changed = true;
    }
    holdReader();
    if (changed) scheduleCommit();
  });

  // One in-flight older-page load, shared by every awaiter (§5).
  // session.loadOlder no-ops (resolves false) while a load is running, so
  // restore's ensure() awaiting it directly resolved immediately and
  // silently dropped the placement. Holding the promise here lets ensure()
  // and maybeLoadOlder() both wait for the load that is actually running;
  // it clears on settle so the next call starts the next page.
  let loadingOlderHere = false;
  let loadOlderPromise: Promise<boolean> | null = null;
  const loadOlderOnce = (around?: (merge: () => void) => void): Promise<boolean> => {
    if (loadOlderPromise) return loadOlderPromise;
    const p = session.loadOlder(around);
    loadOlderPromise = p;
    const clear = () => {
      if (loadOlderPromise === p) loadOlderPromise = null;
    };
    void p.then(clear, clear);
    return p;
  };
  // Put the view back on the anchor row the reader left it on. Returns false
  // when this list cannot (no anchor, or history holds nothing older), so
  // chat-scroll falls back to its own restore logic. Otherwise that row is
  // held at its saved offset: the window mounts around it as soon as it is in
  // the transcript — older pages are fetched until it is — and holdReader puts
  // it in place once mounted. This outlives the rAF restore() calls it in,
  // which is fine: the hook already answered true and the fallback path is not
  // taken.
  const restoreToAnchor = (saved: SavedScroll): boolean => {
    if (!saved.anchorId || !scrollEl) return false;
    const sess = session.activeSession();
    if (!sess) return false;
    // A compact row folds a whole turn into one key, so an anchor saved for a
    // message that is now folded resolves to its turn's row instead of paging
    // the whole history looking for a row that can never appear.
    let anchorId = saved.anchorId;
    if (!rows().byKey.has(anchorId) && compact()) {
      const carrier = rows().list.find((r) => r.turn?.some((m: any) => m.info.id === anchorId));
      if (carrier) anchorId = carrier.key;
    }
    if (!rows().byKey.has(anchorId) && !session.hasOlder()) return false;
    const sessionId = sess.id;
    lastTop = scrollEl.scrollTop;
    setReader({ key: anchorId, offset: saved.anchorOffset });
    const place = () => {
      if (session.activeSession()?.id !== sessionId || !scrollEl) return;
      holdReader();
      setScrollTop(scrollEl.scrollTop);
    };
    const ensure = (left = 40): Promise<void> => {
      if (rows().byKey.has(anchorId)) return Promise.resolve();
      if (session.activeSession()?.id !== sessionId) return Promise.resolve();
      if (left <= 0 || !session.hasOlder()) return Promise.resolve();
      // A load is already in flight (maybeLoadOlder's, or a previous ensure
      // pass): wait it out and re-check rather than resolve over a row that
      // is about to arrive. Otherwise start the next page and recurse —
      // bounded, so a missing anchor cannot page the whole history forever.
      if (loadOlderPromise) return loadOlderPromise.then(() => ensure(left - 1));
      return loadOlderOnce().then(() => ensure(left - 1));
    };
    void ensure().then(place);
    return true;
  };

  // Rows mounted because the reader scrolled to them are history; only a
  // message that arrives while the session is open plays the entrance
  // animation. Undefined until the transcript first renders, so the opening
  // rows rise in as they always have. A signal, not a plain let: the gate
  // closes a frame after the opening rows mount (restore's own rAF), and a
  // plain let is read once at mount, so rows rendered with the gate open
  // kept data-fresh forever — switching back to a session replayed the
  // msgRise entrance (fade from opacity 0 + 6px rise) on its opening window
  // instead of just appearing: the session-switch jitter. As a signal the
  // gate re-evaluates in the rows already mounted, so they lose data-fresh
  // (and the CSS suppression kills .animate-msg-in) in the same frame the
  // gate closes, before the next paint.
  const [freshAfter, setFreshAfter] = createSignal<string | undefined>(undefined);

  // Restore scroll once messages first appear after mount/navigation.
  createEffect(on(
    () => visibleMessages().length,
    (count) => {
      if (count === 0) return;
      // Everything present on arrival counts as seen.
      if (!lastSeenId()) setLastSeenId(newestId());
      if (!scroll.hasRestored()) {
        scroll.restore();
        // After restore's own frame, so the rows it scrolls to still count as
        // the opening render.
        const id = session.activeSession()?.id;
        requestAnimationFrame(() => {
          if (session.activeSession()?.id === id) setFreshAfter(newestId());
        });
      }
    },
  ));

  // The current session's row keys, kept current while a session is stable,
  // so its height cache can be pruned to exactly its rows on switch-out
  // (§9) — keyed by the session those rows belong to, because a switch
  // restores the incoming transcript before the active id flips, and rows
  // belonging to another session must not be taken for the outgoing one's.
  // Also runs the one-time prune owed after a cache restore (prunePending),
  // once rows exist to prune against.
  let lastRowKeys = new Set<string>();
  let lastRowKeysFor = '';
  const [prunePending, setPrunePending] = createSignal(false);
  createEffect(() => {
    const list = rows().list;
    const pending = prunePending();
    if (list.length) {
      lastRowKeysFor = list[0].msg.info.sessionId || '';
      lastRowKeys = new Set(list.map((r) => r.key));
    }
    if (pending && list.length > 0) {
      // Legacy cache entries may lack a kind; rebuild from these rows first
      // so the prune can take their heights out of the right bucket.
      const { byKey } = rows();
      for (const k of heights.keys()) {
        if (!heightKind.has(k)) {
          const r = byKey.get(k);
          if (r) heightKind.set(k, rowEstimateUser(r));
        }
      }
      pruneHeightsTo(lastRowKeys);
      setPrunePending(false);
      setHeightsVersion((v) => v + 1);
    }
  });
  // When the session changes, reset state and stick to bottom. Measurements
  // belong to the session they were taken in: the outgoing one's are stashed
  // for a later return, the incoming one's are restored when we have them.
  createEffect(on(
    () => session.activeSession()?.id,
    (id, prevId) => {
      if (prevId) {
        // Prune to the outgoing session's own rows (§9) — unless the key
        // tracker has already moved on to the incoming session, in which
        // case the unpruned copy is pruned on switch-back instead.
        if (lastRowKeysFor === prevId && lastRowKeys.size > 0) pruneHeightsTo(lastRowKeys);
        heightsBySession.delete(prevId);
        heightsBySession.set(prevId, {
          heights: new Map(heights),
          kinds: new Map(heightKind),
          userSum,
          userN,
          otherSum,
          otherN,
        });
        if (heightsBySession.size > 8) {
          const oldest = heightsBySession.keys().next().value;
          if (oldest !== undefined) heightsBySession.delete(oldest);
        }
      }
      scroll.reset();
      setUnreadCount(0);
      setLastSeenId('');
      setFreshAfter(undefined);
      held = null;
      // Open small, then grow: the first paint of the session waits on the
      // rows it shows, not on the ones around them.
      setReach(OPEN_REACH_PX);
      growReach();
      const cached = id ? heightsBySession.get(id) : undefined;
      setPrunePending(false);
      if (cached) {
        heights.clear();
        heightKind.clear();
        for (const [k, v] of cached.heights) heights.set(k, v);
        for (const [k, kind] of cached.kinds) heightKind.set(k, kind);
        // Legacy entries predating cached kinds: rebuild each kind from the
        // current rows where present (§9); the prune effect above rebuilds
        // any still missing once rows have landed.
        const { byKey } = rows();
        if (byKey.size) {
          for (const k of heights.keys()) {
            if (!heightKind.has(k)) {
              const row = byKey.get(k);
              if (row) heightKind.set(k, rowEstimateUser(row));
            }
          }
        }
        userSum = cached.userSum;
        userN = cached.userN;
        otherSum = cached.otherSum;
        otherN = cached.otherN;
        // Cached heights may name deleted messages; prune them to the
        // incoming rows once those exist (effect above).
        setPrunePending(true);
      } else {
        heights.clear();
        heightKind.clear();
        userSum = userN = otherSum = otherN = 0;
      }
      setHeightsVersion((v) => v + 1);
      // A conversation opens at the bottom unless a saved position says
      // otherwise, so start the window there (windowRange clamps this) and
      // mount the rows the reader will actually see first.
      setReader(null);
      setScrollTop(Number.MAX_SAFE_INTEGER);
      // A cached transcript is already in place when the session flips, and
      // its length can equal the outgoing session's — the length effect
      // above would then never re-run. Restore here as well; the restored
      // flag makes whichever effect gets there first the only one.
      if (visibleMessages().length > 0) {
        scroll.restore();
        // After restore's own frame, so the rows it scrolls to still count
        // as the opening render.
        requestAnimationFrame(() => {
          if (session.activeSession()?.id === id) setFreshAfter(newestId());
        });
      }
    },
  ));

  // Follow new content during streaming, or count what arrived while away.
  createEffect(on(
    () => {
      const msgs = session.messages();
      const last = msgs[msgs.length - 1];
      let tailMark = 0;
      if (last?.parts) {
        for (const p of last.parts) {
          if (p.updatedAt > tailMark) tailMark = p.updatedAt;
        }
      }
      const loadingKey = session.loading() || session.hasRunningTools() ? '1' : '0';
      return msgs.length + ':' + tailMark + ':' + loadingKey;
    },
    (_curr, prev) => {
      if (prev === undefined && !scroll.hasRestored()) return;
      if (scroll.stickToBottom()) {
        scroll.follow();
        markSeen();
      } else {
        // Scrolled up — count only what is newer than the last message seen.
        setUnreadCount(countUnread());
      }
    },
  ));

  // Fetch the previous page while the reader is near the top. The page lands
  // above the reader's row: the window is recomputed around that row as the
  // merge renders, and the row is put back where it was before the frame is
  // painted, so nothing is drawn at the old position.
  const maybeLoadOlder = () => {
    if (!scrollEl || loadingOlderHere) return;
    if (scrollEl.scrollTop >= LOAD_OLDER_PX) return;
    if (!session.hasOlder() || session.loadingOlder()) return;
    loadingOlderHere = true;
    let loaded = false;
    loadOlderOnce((merge) => {
      // The view may have moved since the last scroll event; holding the
      // row where that event left it would pull the view back.
      catchUpReader();
      merge();
    })
      .then((ok) => {
        // The batch has rendered the taller content. Still before the next
        // paint.
        loaded = ok;
        holdReader();
        if (scrollEl) setScrollTop(scrollEl.scrollTop);
      })
      .finally(() => {
        loadingOlderHere = false;
        // Chained prefetch (§6): the page landed but the reader is still
        // near the top — fetch the next one now rather than wait for a
        // scroll event that may not come. Only on a landed page: a failed
        // or dropped load re-chaining here would hammer the endpoint in a
        // tight loop; the next scroll or wheel-up asks again instead.
        if (loaded && scrollEl && scrollEl.scrollTop < LOAD_OLDER_PX) maybeLoadOlder();
      });
  };

  const onScrollEvt = () => {
    if (!scrollEl) return;
    // chat-scroll's listener has already run, so stickToBottom is current.
    if (scroll.stickToBottom()) {
      batch(() => {
        setReader(null);
        setScrollTop(scrollEl!.scrollTop);
      });
      followAnchor = readAnchor();
    } else {
      catchUpReader();
      // The window follows the scroll synchronously, in this frame. Rows that
      // mount above the held row take their real height in place of an
      // estimate, and rows that leave become pad; either moves the row, and it
      // goes back before the frame is painted.
      batch(() => {
        // The reader set off before the reach finished growing: take the
        // moving floor now rather than wait for an idle period that a scroll
        // does not have. Only for the reader's own scroll — this list's
        // writes raise scroll events too, at rest.
        if (reach() < SCROLL_REACH_PX && scroll.userActive()) setReach(SCROLL_REACH_PX);
        setScrollTop(scrollEl!.scrollTop);
      });
      holdReader();
      // Hold whichever row is on screen now. With none held before (the
      // first scroll away from the bottom, or a drag past the window) that is
      // the first row the reader will see here.
      setReader(readAnchor());
    }
    lastTop = scrollEl.scrollTop;
    maybeLoadOlder();
  };

  // At the very top a further wheel-up fires no scroll event; it should still
  // fetch what is above.
  const onWheel = (e: WheelEvent) => {
    if (e.deltaY < 0) maybeLoadOlder();
  };

  // The scrollport sits above everything this changes, so re-rendering here
  // stays clear of the ResizeObserver loop limit; the rows that reflow are
  // re-measured by rowObserver later in the same frame.
  const scrollPortObserver = new ResizeObserver(() => {
    if (scrollEl) setViewportHeight(scrollEl.clientHeight);
    const r = rootRem();
    if (r !== rem()) setRem(r);
    // rem scales the content padding too, so the chrome re-reads here (§4).
    measureChrome();
    holdReader();
  });

  onMount(() => {
    if (scrollEl) {
      setViewportHeight(scrollEl.clientHeight);
      scrollPortObserver.observe(scrollEl);
    }
  });

  onCleanup(() => {
    scrollEl?.removeEventListener('scroll', onScrollEvt);
    scrollEl?.removeEventListener('wheel', onWheel);
    scrollPortObserver.disconnect();
    rowObserver.disconnect();
    if (commitRaf) cancelAnimationFrame(commitRaf);
  });

  const scrollToBottom = () => {
    scroll.jumpToBottom();
    markSeen();
  };

  return (
    <div class="flex-1 min-h-0 relative flex flex-col">
      <div
        ref={(el) => {
          scrollEl = el;
          // Exact viewport height before the first window computation, so
          // the opening window is a full screenful, not a sliver (§10).
          setViewportHeight(el.clientHeight);
          // After chat-scroll's own listener, so onScrollEvt sees whether this
          // scroll left the bottom (or reached it) before deciding to hold
          // the reader's row.
          scroll.attachScroll(el);
          el.addEventListener('scroll', onScrollEvt, { passive: true });
          el.addEventListener('wheel', onWheel, { passive: true });
        }}
        class="chat-scroll flex-1 min-w-0 overflow-y-auto"
      >
        {/* Spacing is rhythmic rather than uniform (see .chat-flow): a wide gap
            opens before each new user prompt, a medium one under it, and the
            agent's own run of tool calls and replies stays tightly packed —
            so the transcript reads as turns, not as an evenly spaced list.
            Rows carry that gap inline; the pads stand in for the rows that are
            not mounted, so the scrollbar and the reading position stay true. */}
        <div
          ref={(el) => {
            scroll.attachContent(el);
            contentEl = el;
            measureChrome();
          }}
          class="chat-col chat-flow px-4 md:px-8 pt-6 pb-4"
        >
          {/* Not while the session's first page is still loading: the list is
              empty then without the session being empty, and drawing this for
              those few frames reads as a flash on every first visit. */}
          <Show when={rows().list.length === 0 && !session.loading() && !session.opening()}>
            <div class="flex flex-col items-center justify-center py-24 text-center animate-fade-in-up">
              <div class="w-11 h-11 rounded-xl bg-[color:var(--accent-soft)] border border-[color:var(--border-subtle)] flex items-center justify-center mb-3.5">
                <Logo class="w-6 h-6 text-[color:var(--accent-ink)]" />
              </div>
              <p class="text-ui font-medium text-[color:var(--text-primary)] mb-1">Ready when you are</p>
              <p class="text-meta text-[color:var(--text-tertiary)] break-words">Describe a task, ask a question, or paste an error.</p>
              <div class="w-full max-w-[640px] mt-8">
                <ActivityHeatmap compact />
              </div>
            </div>
          </Show>

          {/* Pad above the mounted rows. Kept in the DOM even at zero height so
              the row order — and the binary search for the anchor — never
              shifts under chat-scroll. */}
          <div class="chat-pad" style={{ height: `${topPad()}px` }} />

          <For each={mountedKeys()}>
            {(key) => {
              // Tracked, not a mount-time snapshot: freshAfter closes a
              // frame after the opening rows mount, and this row must lose
              // data-fresh then or it replays msgRise on every switch back.
              const fresh = () => {
                const after = freshAfter();
                return after === undefined || key > after;
              };
              // The row outlives its message by at most one update — the key
              // leaving the window is what unmounts it — so it keeps showing
              // the last version it had rather than read a missing one.
              let last: any;
              // The whole turn in compact mode, so the row can render its plan,
              // its one activity line and its files as a single block.
              const row = () => rows().byKey.get(key);
              const msg = () => {
                const m = rows().byKey.get(key)?.msg;
                if (m) last = m;
                return last;
              };
              const gap = () => {
                const i = rows().index.get(key);
                return i === undefined ? 0 : layout().gaps[i];
              };
              let rowEl: HTMLElement | undefined;
              onCleanup(() => {
                if (!rowEl) return;
                rowObserver.unobserve(rowEl);
                if (rowEls.get(key) === rowEl) rowEls.delete(key);
              });
              return (
                <div
                  ref={(el) => {
                    rowEl = el;
                    rowEls.set(key, el);
                    rowObserver.observe(el);
                  }}
                  class="chat-vrow"
                  data-vrow
                  data-vkey={key}
                  data-fresh={fresh() ? '' : undefined}
                  style={{ 'margin-top': `${gap()}px` }}
                >
                  <Show
                    when={!!row()?.turn}
                    fallback={<MessageItem msg={msg()} />}
                  >
                    <CompactTurn
                      turn={row()!.turn!}
                      live={row()!.key === tailKey() && (session.loading() || session.hasRunningTools())}
                    />
                  </Show>
                </div>
              );
            }}
          </For>

          <div class="chat-pad" style={{ height: `${bottomPad()}px` }} />

          {/* Working indicator — a swept label rather than a spinner or avatar,
              so it sits in the flow of the transcript at the exact spot the
              answer will appear, and says what the agent is doing right now. */}
          <Show when={!compact() && (session.loading() || session.hasRunningTools())}>
            <div
              ref={(el) => measureTrailing(el)}
              data-working
              class="flex items-center gap-2 h-7 min-w-0 animate-fade-in"
              aria-live="polite"
            >
              <div class="thinking-dots shrink-0">
                <span></span>
                <span></span>
                <span></span>
              </div>
              <span class="sweep-text text-meta font-medium shrink-0">
                {working().label}
              </span>
              <Show when={working().detail}>
                <span class="text-[color:var(--text-muted)] font-mono text-micro truncate min-w-0">
                  {working().detail}
                </span>
              </Show>
            </div>
          </Show>

          {/* The loop stopped and nothing in the transcript says why — a server
              error before any assistant message existed, or a panic. Sits at the
              same spot as the working indicator it replaces, so the eye lands on
              it where it was already waiting for the answer.
              reason==='aborted' is a user stop that landed between messages —
              after the tool results were written, before the next model call —
              leaving no aborted marker in the transcript to explain it. It is
              not a failure, so it gets the same neutral amber "Generation
              cancelled" notice the in-message marker uses (message-item.tsx),
              not this red banner. */}
          <Show when={session.loopError()}>
            {(failure) => (
              <Show
                when={failure().reason === 'aborted'}
                fallback={
                  <div
                    class="flex items-start gap-2 rounded-md border border-red-800/40 bg-red-950/30 px-3 py-2 text-meta text-red-300 animate-fade-in"
                    role="alert"
                  >
                    <svg class="w-3.5 h-3.5 shrink-0 mt-0.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                      <path stroke-linecap="round" stroke-linejoin="round" d="M12 9v3.75m-9.303 3.376c-.866 1.5.217 3.374 1.948 3.374h14.71c1.73 0 2.813-1.874 1.948-3.374L13.949 3.378c-.866-1.5-3.032-1.5-3.898 0L2.697 16.126zM12 15.75h.007v.008H12v-.008z" />
                    </svg>
                    <div class="min-w-0 flex-1">
                      <div class="font-medium">
                        {failure().reason === 'panic'
                          ? 'The agent loop crashed'
                          : 'The agent loop stopped early'}
                      </div>
                      <div class="mt-0.5 break-words opacity-90">{failure().message}</div>
                    </div>
                    <button
                      type="button"
                      class="shrink-0 opacity-60 hover:opacity-100 inline-flex items-center justify-center pointer-coarse:min-w-11 pointer-coarse:min-h-11"
                      aria-label="Dismiss"
                      onClick={() => session.dismissLoopError()}
                    >
                      <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                        <path stroke-linecap="round" stroke-linejoin="round" d="M6 18L18 6M6 6l12 12" />
                      </svg>
                    </button>
                  </div>
                }
              >
                <div class="flex items-center gap-2 rounded-md border border-amber-700/40 bg-amber-950/30 px-3 py-1.5 text-meta text-amber-300 animate-fade-in">
                  <svg class="w-3.5 h-3.5 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                    <path stroke-linecap="round" stroke-linejoin="round" d="M18.364 18.364A9 9 0 005.636 5.636m12.728 12.728A9 9 0 015.636 5.636m12.728 12.728L5.636 5.636" />
                  </svg>
                  <span>Generation cancelled</span>
                </div>
              </Show>
            )}
          </Show>

        </div>

      </div>

      <Show when={session.loadingOlder()}>
        <LoadingOlder />
      </Show>
      <Show when={slowOpening()}>
        <LoadingOlder label="Loading conversation" />
      </Show>

      {/* Anchored to the message column and just above the composer, so it
          centres on the conversation and never overlaps a grown input. */}
      <Show when={scroll.isScrolledUp()}>
        <div class="pointer-events-none absolute inset-x-0 bottom-3 flex justify-center">
          {/* A blocked question outranks unread messages: it names the question
              and jumps back to the card, which is the last thing the agent
              wrote and the one thing the turn cannot get past without. */}
          <Show
            when={session.pendingQuestions().length > 0}
            fallback={<JumpToLatest count={unreadCount()} onClick={scrollToBottom} />}
          >
            <JumpToQuestion onClick={scrollToBottom} />
          </Show>
        </div>
      </Show>
    </div>
  );
}
