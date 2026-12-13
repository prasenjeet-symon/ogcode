// One shared 1s clock for every live elapsed readout in the transcript.
//
// A running tool row used to own a setInterval each — dozens of timers all
// firing on the same second, each forcing its own row to re-measure while the
// virtual list was trying to hold its heights. One module-level signal plus
// one ref-counted interval gives every running row the same tick for the cost
// of a single timer, and the timer exists only while a subscriber is mounted.
//
// Usage (must be called in reactive scope, i.e. a component body):
//
//   const ticker = createElapsedTicker();
//   const elapsedMs = () => ticker.now() - startedAt;
//
// `now()` is a plain Solid accessor: read it inside a memo/effect/render and
// that computation re-runs once a second while any subscriber lives. The
// subscription itself is component-scoped — created on mount, dropped by
// onCleanup — so callers must NOT create it inside an effect that re-runs
// (a pane whose lines change every chunk would churn the refcount for
// nothing). Gate on "something is running" by not reading `now()` until then,
// exactly as the old per-row clocks did.
import { createSignal, onCleanup } from 'solid-js';

const [sharedNow, setSharedNow] = createSignal(Date.now());

let subscribers = 0;
let interval: ReturnType<typeof setInterval> | undefined;

function acquire(): void {
  subscribers++;
  if (subscribers === 1) {
    // A fresh subscriber may mount long after the last tick (or be the first
    // ever), so seed the clock to this instant rather than leaving a stale
    // reading for its first paint.
    setSharedNow(Date.now());
    interval = setInterval(() => setSharedNow(Date.now()), 1000);
  }
}

function release(): void {
  subscribers = Math.max(0, subscribers - 1);
  if (subscribers === 0 && interval !== undefined) {
    clearInterval(interval);
    interval = undefined;
  }
}

/** Subscribe to the shared 1s clock for the lifetime of the current owner. */
export function createElapsedTicker(): { now: () => number } {
  acquire();
  onCleanup(release);
  return { now: sharedNow };
}
