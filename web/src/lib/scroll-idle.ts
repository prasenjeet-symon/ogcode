// Work that must not land in the middle of a scroll.
//
// The transcript scrolls on the compositor, so a long main-thread task does
// not stop the scroll — it stops the page from keeping up with it: rows the
// reader is flying toward are not mounted, and the view shows bare background
// until the task ends. requestIdleCallback alone does not help, because the
// main thread *is* idle between two scroll frames; a 50 ms diagram layout
// started there overruns the next several. So: wait until no scroller has
// moved for a moment, then take an idle period.

let lastScrollAt = Number.NEGATIVE_INFINITY;
let listening = false;

function listen() {
  if (listening || typeof document === 'undefined') return;
  listening = true;
  // Scroll events do not bubble, but they do pass through capture: one
  // listener on the document hears every scroller on the page.
  document.addEventListener(
    'scroll',
    () => {
      lastScrollAt = performance.now();
    },
    { capture: true, passive: true },
  );
}

/** Whether any scroller moved within the last `quietMs`. */
export function scrolledRecently(quietMs = 250): boolean {
  listen();
  return performance.now() - lastScrollAt < quietMs;
}

/**
 * Run `task` once nothing has scrolled for `quietMs` and the main thread has
 * an idle period. Returns a cancel function; a cancelled task never runs.
 */
export function whenScrollIdle(task: () => void, quietMs = 250): () => void {
  listen();
  let cancelled = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let idle: number | undefined;

  const attempt = () => {
    timer = undefined;
    if (cancelled) return;
    const since = performance.now() - lastScrollAt;
    if (since < quietMs) {
      timer = setTimeout(attempt, quietMs - since + 8);
      return;
    }
    if (typeof window.requestIdleCallback !== 'function') {
      task();
      return;
    }
    idle = window.requestIdleCallback(
      () => {
        idle = undefined;
        if (cancelled) return;
        // A scroll may have started while this waited for its idle period.
        if (performance.now() - lastScrollAt < quietMs) attempt();
        else task();
      },
      { timeout: 1500 },
    );
  };
  // Never synchronously: callers schedule from inside a render effect.
  timer = setTimeout(attempt, 0);

  return () => {
    cancelled = true;
    if (timer !== undefined) clearTimeout(timer);
    if (idle !== undefined && typeof window.cancelIdleCallback === 'function') window.cancelIdleCallback(idle);
  };
}
