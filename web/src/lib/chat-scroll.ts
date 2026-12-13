import { createSignal, onCleanup } from 'solid-js';
import { saveScroll, getScroll, SavedScroll } from './scroll-memory';

// Distance from the bottom (px) within which the transcript counts as "at the
// bottom" and should follow new content. Deliberately generous: one streamed
// chunk can add several lines at once, and a tight threshold detaches the view
// mid-answer.
const BOTTOM_THRESHOLD = 96;

// How long after a wheel / touch / key gesture a scroll event still counts as
// the user's own. Trackpad and touch momentum keep firing scroll events well
// after the fingers leave, so the window is refreshed while motion continues.
const USER_INTENT_MS = 700;

// Following the bottom while a turn streams glides instead of jumping. The
// server flushes an answer in bursts (every 600 ms), so an instant pin moved
// the view by a whole burst — about a third of the screen — in one frame. The
// glide is a critically damped spring toward the bottom: it starts from rest
// (no kick when a burst lands), never overshoots, and a burst landing
// mid-glide only moves the target, so the motion carries its speed into the
// next burst instead of restarting. Angular frequency in rad/s: at 12 a
// 325 px burst peaks near 24 px a frame and settles in about half a second,
// so bursts 600 ms apart read as one continuous climb.
const FOLLOW_OMEGA = 12;

// "Jump to latest" uses the same spring, stiffer: the reader asked to be taken
// there. It replaces a native smooth scroll, which any scrollTop write — the
// next streamed chunk's pin — cancels on the spot.
const JUMP_OMEGA = 20;

// The spring is done once it is within this many px of the bottom and slower
// than GLIDE_REST_PX_PER_S; it lands the remainder.
const GLIDE_REST_PX = 0.5;
const GLIDE_REST_PX_PER_S = 8;

// Farther than this many viewports from the bottom, the view lands instantly:
// gliding across screens of text reads as a scroll nobody asked for.
const MAX_GLIDE_VIEWPORTS = 2;

// A frame gap this long means the page was hidden or stalled; land rather than
// resume a glide from where it stopped.
const GLIDE_STALL_MS = 250;

// After a restore the rows below settle from estimates to real heights. Pins in
// this window stay instant and before paint, so opening a conversation never
// visibly moves.
const SETTLE_MS = 700;

const NAV_KEYS = new Set([
  'PageUp', 'PageDown', 'Home', 'End', 'ArrowUp', 'ArrowDown', ' ', 'Spacebar',
]);

/**
 * Scroll behaviour for a streaming transcript.
 *
 * Two rules, and everything here exists to keep them true:
 *
 *  1. While the view is at the bottom it follows new content.
 *  2. Anywhere else it holds its place — content appearing or resizing above
 *     or below the viewport must not move what the reader is looking at.
 *
 * The subtle part is rule 1's *exit* condition. Only a real gesture may detach
 * the view from the bottom. Scroll events also come from the browser's own
 * scroll anchoring, from late-loading images and iframes, and from our own
 * scrollTop writes; treating those as "the user scrolled up" is what made a
 * long answer jitter — the view detached, the next chunk snapped it back down,
 * and the two fought for the length of the response.
 */
export function createChatScroll(options: {
  /** Per-conversation key for the saved scroll position. */
  key: () => string;
  /** Called whenever the view settles at the bottom (clears unread state). */
  onAtBottom?: () => void;
  /**
   * Told the scrollTop this module just wrote, outside the ResizeObserver
   * callback, so a virtualized list can render the rows at the new position
   * before the frame is painted instead of a frame later. Writes made inside
   * the observer are not reported: rendering rows there would resize the
   * content mid-observation and trip the browser's ResizeObserver loop error.
   */
  onWrite?: (top: number) => void;
  /**
   * Offered the saved record first; return true when the list positioned the
   * view itself. A virtualized list can mount the rows the anchor lives among
   * (fetching older pages if the anchor predates what it holds), which a
   * pixel write cannot. May start async work and still return true.
   */
  onRestore?: (saved: SavedScroll) => boolean;
  /**
   * True when the list holds the reading position itself (message-list does,
   * off the DOM, in the same frame as every change). The ResizeObserver then
   * only follows the bottom — a second scrollTop writer after the list's own
   * correction is what made upward scroll jitter: both landed, moving the view
   * twice per change.
   */
  anchoredByList?: boolean;
  /**
   * The list's own reading anchor — first mounted row at or after the
   * viewport top, as {anchorId, anchorOffset} — or null when no row can
   * anchor yet. When provided, it (not captureAnchor) builds the saved
   * record on non-bottom scrolls: the list reads real DOM rects off rows
   * it mounted, while captureAnchor binary-searches offsetTop over
   * content children, pads and working indicator included. With
   * anchoredByList, a null here saves nothing rather than overwriting
   * the last good record with a pixel fallback.
   */
  getAnchor?: () => { anchorId: string; anchorOffset: number } | null;
  /**
   * True while content is arriving live (a turn is running). Only then does
   * following the bottom glide; growth at any other time — rows settling, a
   * finished transcript re-rendering — is pinned instantly, before paint.
   */
  live?: () => boolean;
}) {
  const [stickToBottom, setStickToBottom] = createSignal(true);
  const [isScrolledUp, setIsScrolledUp] = createSignal(false);

  let scrollEl: HTMLElement | undefined;
  let contentEl: HTMLElement | undefined;
  let observer: ResizeObserver | undefined;

  let userIntentAt = -Infinity;
  // The glide toward the bottom (see FOLLOW_OMEGA): the pending frame, the
  // previous frame's timestamp, and the curve it runs on. The target is not
  // stored — every frame re-reads the bottom, so content landing mid-glide
  // simply moves it.
  let glideRaf = 0;
  let glideLast = 0;
  let glideOmega = FOLLOW_OMEGA;
  // The spring's velocity, px/s toward the bottom.
  let glideVel = 0;
  // Pins stay instant until this time (see SETTLE_MS).
  let settleUntil = 0;
  // scrollTop as of the previous scroll event. A single event that moved
  // the view more than two viewports away from the bottom counts as user
  // motion even outside the intent window (see onScroll).
  let lastTopSeen = -1;
  // The scrollTop we last wrote ourselves. A scroll event landing exactly on
  // it is our own echo, not the reader moving the view.
  let ownTop = -1;
  // The row the reading position is pinned to while scrolled up, plus its
  // distance from the top of the scrollport when it was captured.
  let anchorEl: HTMLElement | null = null;
  let anchorOffset = 0;
  let restored = false;
  // True while the ResizeObserver callback runs (see onWrite).
  let inObserver = false;

  const now = () => (typeof performance !== 'undefined' ? performance.now() : 0);

  const distanceFromBottom = () =>
    scrollEl ? scrollEl.scrollHeight - scrollEl.scrollTop - scrollEl.clientHeight : 0;

  const nearBottom = () => distanceFromBottom() <= BOTTOM_THRESHOLD;

  const write = (top: number) => {
    if (!scrollEl) return;
    scrollEl.scrollTop = top;
    // Read back so the value is the clamped one the element actually took.
    ownTop = scrollEl.scrollTop;
    if (!inObserver) options.onWrite?.(ownTop);
  };

  const maxTop = () => (scrollEl ? Math.max(0, scrollEl.scrollHeight - scrollEl.clientHeight) : 0);

  const reducedMotion = () =>
    typeof matchMedia !== 'undefined' && matchMedia('(prefers-reduced-motion: reduce)').matches;

  // Gliding needs frames to run in and a distance worth animating.
  const canGlide = (distance: number) =>
    !!scrollEl &&
    distance <= MAX_GLIDE_VIEWPORTS * scrollEl.clientHeight &&
    !reducedMotion() &&
    !(typeof document !== 'undefined' && document.hidden);

  const stopGlide = () => {
    if (glideRaf) cancelAnimationFrame(glideRaf);
    glideRaf = 0;
    glideVel = 0;
  };

  const glideStep = (ts: number) => {
    glideRaf = 0;
    if (!scrollEl || !stickToBottom()) {
      glideVel = 0;
      return;
    }
    const cur = scrollEl.scrollTop;
    // Position and target are read afresh: a write the list made to hold a
    // row (or content landing below) moved them, and the spring carries on
    // from where things are now.
    const target = maxTop();
    const dt = glideLast ? ts - glideLast : 1000 / 60;
    glideLast = ts;
    if (dt > GLIDE_STALL_MS) {
      glideVel = 0;
      write(scrollEl.scrollHeight);
      return;
    }
    // Critically damped spring, x = distance past the target (negative while
    // short of the bottom), integrated in small steps so a long frame stays
    // stable.
    const k = glideOmega * glideOmega;
    const c = 2 * glideOmega;
    let x = cur - target;
    let v = glideVel;
    for (let left = dt / 1000; left > 0; ) {
      const h = Math.min(left, 0.004);
      v += (-k * x - c * v) * h;
      x += v * h;
      left -= h;
    }
    glideVel = v;
    if (Math.abs(x) < GLIDE_REST_PX && Math.abs(v) < GLIDE_REST_PX_PER_S) {
      glideVel = 0;
      write(scrollEl.scrollHeight);
      return;
    }
    write(Math.min(target, target + x));
    // A write the element would not take (rounded away at the device pixel,
    // or already clamped at the bottom) ends the glide rather than spinning.
    if (Math.abs(scrollEl.scrollTop - cur) < 0.25 && target - scrollEl.scrollTop < 1) {
      glideVel = 0;
      write(scrollEl.scrollHeight);
      return;
    }
    glideRaf = requestAnimationFrame(glideStep);
  };

  const startGlide = (omega: number) => {
    glideOmega = omega;
    if (glideRaf) return; // already running: it re-reads the bottom every frame
    glideLast = 0;
    glideRaf = requestAnimationFrame(glideStep);
  };

  /**
   * Bring the view to the bottom. 'auto' glides while content is arriving
   * live (see options.live) and settles instantly otherwise; 'instant' always
   * lands now, before paint when called from the ResizeObserver.
   */
  const pinToBottom = (mode: 'auto' | 'instant' = 'auto') => {
    if (!scrollEl) return;
    const distance = maxTop() - scrollEl.scrollTop;
    if (mode === 'auto') {
      // A glide already in flight — a jump, or the tail of the last burst —
      // keeps going even if the turn just ended: snapping its remainder is
      // the very jump the glide exists to remove.
      if (glideRaf && canGlide(distance)) return;
      if (options.live?.() && now() >= settleUntil && canGlide(distance)) {
        if (distance >= 0.5) startGlide(FOLLOW_OMEGA);
        return;
      }
    }
    stopGlide();
    write(scrollEl.scrollHeight);
  };

  // Pick the topmost row still on screen. Children are laid out in document
  // order so offsetTop is monotonic — binary search keeps this O(log n) even
  // in a transcript hundreds of messages long, which matters because it runs
  // on every scroll event.
  const captureAnchor = () => {
    if (!scrollEl || !contentEl) return;
    const kids = contentEl.children as HTMLCollectionOf<HTMLElement>;
    const target = scrollEl.scrollTop;
    let lo = 0;
    let hi = kids.length - 1;
    let pick = -1;
    while (lo <= hi) {
      const mid = (lo + hi) >> 1;
      const el = kids[mid];
      if (el.offsetTop + el.offsetHeight > target) {
        pick = mid;
        hi = mid - 1;
      } else {
        lo = mid + 1;
      }
    }
    // A virtualized list's spacer stands in for rows that are not mounted; it
    // never moves when they change, so it cannot hold a reading position.
    // Anchor to the first real row after it instead.
    while (pick >= 0 && pick < kids.length && kids[pick].classList.contains('chat-pad')) pick++;
    anchorEl = pick >= 0 && pick < kids.length ? kids[pick] : null;
    // offsetTop is measured against the offsetParent, but only the *change* in
    // (offsetTop - scrollTop) is ever used, so the shared baseline cancels out.
    anchorOffset = anchorEl ? anchorEl.offsetTop - target : 0;
  };

  // Re-apply the captured anchor after a layout change. Called from the
  // ResizeObserver, which runs after layout and before paint, so the
  // correction is never painted.
  const holdAnchor = () => {
    if (!scrollEl || !anchorEl || !anchorEl.isConnected) return;
    const delta = (anchorEl.offsetTop - scrollEl.scrollTop) - anchorOffset;
    if (Math.abs(delta) < 1) return;
    write(scrollEl.scrollTop + delta);
  };

  const onScroll = () => {
    if (!scrollEl) return;
    const key = options.key();
    const atBottom = nearBottom();

    const isOwn = Math.abs(scrollEl.scrollTop - ownTop) < 1;
    ownTop = -1;

    if (atBottom) {
      // Re-sticking is always allowed: whatever put the view back at the
      // bottom, following from there is what the reader expects.
      anchorEl = null;
      if (!stickToBottom()) setStickToBottom(true);
      if (isScrolledUp()) setIsScrolledUp(false);
      options.onAtBottom?.();
    } else {
      const intentActive = now() - userIntentAt < USER_INTENT_MS;
      // A jump of more than two viewports away from the bottom in a single
      // event is the reader's own motion even outside the intent window —
      // a fast flick's first events can be delayed by jank past the window,
      // and without this the view would stay stuck following while the
      // reader is hundreds of rows up the transcript. Own writes (restore,
      // jumps) are excluded by isOwn, and jumps toward the bottom (rising
      // scrollTop) never detach.
      const largeJumpUp =
        !isOwn &&
        lastTopSeen >= 0 &&
        scrollEl.scrollTop < lastTopSeen &&
        Math.abs(scrollEl.scrollTop - lastTopSeen) > 2 * scrollEl.clientHeight;
      // Only motion away from the bottom detaches. While a glide trails a
      // burst, the view sits short of the bottom, and a wheel or key DOWN
      // there is the reader heading where the view is already going.
      const movedUp = lastTopSeen < 0 || scrollEl.scrollTop < lastTopSeen - 0.5;
      if (!isOwn && movedUp && (intentActive || largeJumpUp)) {
        if (intentActive) userIntentAt = now(); // keep the window alive through momentum
        if (stickToBottom()) setStickToBottom(false);
        if (!isScrolledUp()) setIsScrolledUp(true);
      }
      // When the list supplies the saving anchor (getAnchor with
      // anchoredByList) captureAnchor has nothing left to feed — holdAnchor
      // never runs for anchored lists — so skip its per-scroll search.
      if (!stickToBottom() && !(options.getAnchor && options.anchoredByList)) captureAnchor();
    }

    // Saved last, once this event's anchor is known, so the record describes
    // the view as of THIS event. The anchor row id and its distance from the
    // top of the viewport restore the same reading position whatever the
    // rows around it later measure — a pixel offset only does that in a list
    // whose every row is already mounted at its final height.
    if (key) {
      // Still following (a glide trailing the last burst) is "the end" too:
      // the view is on its way there, not parked short of it.
      if (atBottom || stickToBottom()) {
        // "The end" rather than a position: a reader who left at the end
        // expects to land there, whatever streamed in since.
        saveScroll(key, { anchorId: '', anchorOffset: 0, atBottom: true, top: 0 });
      } else {
        const listAnchor = options.getAnchor?.();
        if (listAnchor && listAnchor.anchorId) {
          saveScroll(key, {
            anchorId: listAnchor.anchorId,
            anchorOffset: listAnchor.anchorOffset,
            atBottom: false,
            top: scrollEl.scrollTop,
          });
        } else if (options.getAnchor && options.anchoredByList) {
          // The list anchor is transiently null (no mounted row to anchor
          // to yet). Save nothing: a pixel fallback would overwrite the
          // last good record with a position that lands on a different
          // message once rows measure. The next scroll with a real anchor
          // replaces it.
        } else if (anchorEl && anchorEl.isConnected && anchorEl.dataset.vkey) {
          saveScroll(key, {
            anchorId: anchorEl.dataset.vkey,
            // Signed: the anchor is the row cut by the top edge, so it usually
            // starts above the viewport — and how far above is the reading
            // position. Clamping it put the row's top edge back instead.
            anchorOffset: anchorEl.offsetTop - scrollEl.scrollTop,
            atBottom: false,
            top: scrollEl.scrollTop,
          });
        } else {
          saveScroll(key, { anchorId: '', anchorOffset: 0, atBottom: false, top: scrollEl.scrollTop });
        }
      }
    }
    // Tracked at the end of every event (own writes included) so the next
    // event can tell a large jump away from the bottom from a small settle.
    lastTopSeen = scrollEl.scrollTop;
  };

  // A gesture takes the view back from the glide at once; the glide would
  // otherwise keep writing under the reader's own scroll. If the view is
  // still following afterwards, the next growth starts a fresh glide.
  const noteIntent = () => {
    userIntentAt = now();
    stopGlide();
  };
  const onKeyDown = (e: KeyboardEvent) => {
    if (!NAV_KEYS.has(e.key)) return;
    // Only gestures aimed at the transcript itself count as intent to
    // scroll it. The composer is outside the scrollport, and its arrows /
    // PageUp move the caret, not the view — counting them detached the
    // view from the bottom while the reader was typing. A target on a
    // control inside a row (a focused tool button) still counts.
    const target = e.target as Node | null;
    if (scrollEl && target && (target === scrollEl || scrollEl.contains(target))) noteIntent();
  };

  // The two ref callbacks fire in whatever order the renderer emits them, and
  // a ResizeObserver delivers its first observation immediately — so wiring is
  // deferred until both halves are known, or that first observation lands with
  // nothing to scroll and the transcript opens at the top.
  const observeWhenReady = () => {
    if (!scrollEl || !contentEl || observer) return;
    observer = new ResizeObserver(() => {
      if (!scrollEl) return;
      // Runs after layout and before paint, so the correction is never painted.
      inObserver = true;
      try {
        if (stickToBottom()) pinToBottom();
        else if (!options.anchoredByList) holdAnchor();
      } finally {
        inObserver = false;
      }
    });
    observer.observe(contentEl);
  };

  /** ref callback for the scrollport. */
  const attachScroll = (el: HTMLElement) => {
    scrollEl = el;
    observeWhenReady();
    el.addEventListener('scroll', onScroll, { passive: true });
    el.addEventListener('wheel', noteIntent, { passive: true });
    el.addEventListener('touchstart', noteIntent, { passive: true });
    el.addEventListener('touchmove', noteIntent, { passive: true });
    el.addEventListener('pointerdown', noteIntent, { passive: true });
    window.addEventListener('keydown', onKeyDown);
  };

  /** ref callback for the element that wraps the message rows. */
  const attachContent = (el: HTMLElement) => {
    contentEl = el;
    observeWhenReady();
  };

  onCleanup(() => {
    stopGlide();
    observer?.disconnect();
    window.removeEventListener('keydown', onKeyDown);
    if (!scrollEl) return;
    scrollEl.removeEventListener('scroll', onScroll);
    scrollEl.removeEventListener('wheel', noteIntent);
    scrollEl.removeEventListener('touchstart', noteIntent);
    scrollEl.removeEventListener('touchmove', noteIntent);
    scrollEl.removeEventListener('pointerdown', noteIntent);
  });

  /**
   * Restore the position saved for this conversation. Runs once per
   * conversation, on the first render that has messages. Deferred a frame so
   * the rows have a layout to restore into; anything that resolves its height
   * later (images, iframes, diagrams) is absorbed by the anchor instead.
   */
  const restore = () => {
    if (restored || !scrollEl) return;
    restored = true;
    const key = options.key();
    const saved = key ? getScroll(key) : undefined;
    requestAnimationFrame(() => {
      if (!scrollEl) return;
      settleUntil = now() + SETTLE_MS;
      if (saved && !saved.atBottom && options.onRestore && options.onRestore(saved)) {
        // The list put the view where the reader left it (or is doing so
        // async, fetching the pages in between); anything but following new
        // content is wrong from here.
        setStickToBottom(false);
        setIsScrolledUp(true);
        return;
      }
      if (saved && !saved.atBottom && saved.top > 0) {
        write(saved.top);
        const atBottom = nearBottom();
        setStickToBottom(atBottom);
        setIsScrolledUp(!atBottom);
        if (!atBottom) captureAnchor();
      } else {
        setStickToBottom(true);
        setIsScrolledUp(false);
        pinToBottom('instant');
      }
    });
  };

  /** Called when the conversation changes. */
  const reset = () => {
    restored = false;
    anchorEl = null;
    userIntentAt = -Infinity;
    ownTop = -1;
    stopGlide();
    // Instant until restore() opens its own settle window: the outgoing
    // conversation's glide must not carry into the incoming one.
    settleUntil = Infinity;
    lastTopSeen = -1;
    setStickToBottom(true);
    setIsScrolledUp(false);
  };

  /**
   * Follow new content if the view is at the bottom. The ResizeObserver
   * already covers every height change; this is the same pin driven from the
   * message signal, for content that changes without changing height.
   */
  const follow = () => { if (stickToBottom()) pinToBottom(); };

  const jumpToBottom = () => {
    anchorEl = null;
    setStickToBottom(true);
    setIsScrolledUp(false);
    if (!scrollEl) return;
    // Long jumps land instantly: a glide over thousands of pixels mounts every
    // row along the path, and nobody watches a multi-viewport scroll animate.
    // Short hops glide, and pins arriving mid-hop (streamed chunks) only move
    // the target the glide is already closing on.
    const distance = maxTop() - scrollEl.scrollTop;
    if (!canGlide(distance)) {
      stopGlide();
      write(scrollEl.scrollHeight);
      return;
    }
    settleUntil = 0;
    startGlide(JUMP_OMEGA);
  };

  return {
    stickToBottom,
    isScrolledUp,
    /** True while a glide toward the bottom is in flight. */
    gliding: () => glideRaf !== 0,
    /**
     * Record the scrollport's current scrollTop as this module's own, for a
     * write the list made itself (holding a row while a glide runs) — so the
     * scroll event it raises is never taken for the reader moving the view.
     */
    markOwn: () => { if (scrollEl) ownTop = scrollEl.scrollTop; },
    /** True within a moment of a gesture on the transcript (wheel, touch, key, drag). */
    userActive: () => now() - userIntentAt < USER_INTENT_MS,
    hasRestored: () => restored,
    attachScroll,
    attachContent,
    restore,
    reset,
    follow,
    jumpToBottom,
  };
}
