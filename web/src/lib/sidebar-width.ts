import { createSignal, type Accessor } from 'solid-js';

// The left panels are drag-resizable from their right edge. Width lives in
// localStorage (there is no server setting for it), clamped to a range that
// keeps the icon rail usable and the panel from swallowing the chat column.
const STORAGE_KEY = 'ogcode-sidebar-width';
const MIN_WIDTH = 208;
const MAX_WIDTH = 420;
const DEFAULT_WIDTH = 260;

export interface SidebarWidthOptions {
  /** Panel width is remembered per panel, so each one gets its own key. */
  key?: string;
  min?: number;
  max?: number;
  /**
   * Dynamic ceiling, re-evaluated on every drag, key press and programmatic
   * set (e.g. the viewport width minus a reserved chat width). Wins over
   * `max` when both are supplied; never drops below `min`.
   */
  maxForViewport?: () => number;
  defaultWidth?: number;
  /**
   * The grip sits on the panel's LEFT edge (a right-hand panel): dragging
   * left widens, and ArrowLeft widens. Home jumps to max (widest), End to
   * min — the mirror of the left panels' Home=min.
   */
  invert?: boolean;
}

function clamp(n: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, n));
}

function loadWidth(key: string, min: number, max: number, fallback: number): number {
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return fallback;
    const n = Number.parseInt(raw, 10);
    return Number.isFinite(n) ? clamp(n, min, max) : fallback;
  } catch {
    return fallback;
  }
}

export interface SidebarWidth {
  width: Accessor<number>;
  /** Programmatic width (clamped + persisted) — e.g. a saved-size restore. */
  setWidth: (n: number) => void;
  start: (e: PointerEvent) => void;
  /** Keyboard resizing — the grip is a focusable separator, so arrows move it. */
  nudge: (e: KeyboardEvent) => void;
  min: number;
  /** Current ceiling: the fixed `max`, or `maxForViewport()` when supplied. */
  max: Accessor<number>;
}

export function createSidebarWidth(options: SidebarWidthOptions = {}): SidebarWidth {
  const key = options.key ?? STORAGE_KEY;
  const min = options.min ?? MIN_WIDTH;
  const fixedMax = options.max ?? MAX_WIDTH;
  const dynamicMax = options.maxForViewport;
  const max = () => Math.max(min, dynamicMax ? dynamicMax() : fixedMax);
  const invert = options.invert ?? false;
  const fallback = clamp(options.defaultWidth ?? DEFAULT_WIDTH, min, max());
  const [width, setWidth] = createSignal(loadWidth(key, min, max(), fallback));

  const persist = () => {
    try {
      localStorage.setItem(key, String(width()));
    } catch {
      // private mode / quota — resizing still works for this session
    }
  };

  const setWidthClamped = (n: number) => {
    setWidth(clamp(n, min, max()));
    persist();
  };

  const start = (e: PointerEvent) => {
    e.preventDefault();
    // Capture the pointer on the grip: without it a release outside the window
    // never delivers pointerup, and every later move keeps resizing the panel.
    const grip = e.currentTarget as HTMLElement | null;
    try { grip?.setPointerCapture(e.pointerId); } catch { /* not supported */ }
    const x0 = e.clientX;
    const w0 = width();
    const onMove = (ev: PointerEvent) => setWidth(clamp(invert ? w0 + (x0 - ev.clientX) : w0 + (ev.clientX - x0), min, max()));
    const stop = () => {
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', stop);
      window.removeEventListener('pointercancel', stop);
      try { if (grip?.hasPointerCapture(e.pointerId)) grip.releasePointerCapture(e.pointerId); } catch { /* gone */ }
      persist();
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', stop);
    window.addEventListener('pointercancel', stop);
  };

  // Arrows step by 8 (Shift 24); Home/End jump to the limits. The element is
  // declared a separator with aria-valuednow/min/max, so these are the
  // conventional separator keys.
  const nudge = (e: KeyboardEvent) => {
    const step = e.shiftKey ? 24 : 8;
    let next: number;
    switch (e.key) {
      case 'ArrowLeft': next = width() + (invert ? step : -step); break;
      case 'ArrowRight': next = width() + (invert ? -step : step); break;
      case 'Home': next = invert ? max() : min; break;
      case 'End': next = invert ? min : max(); break;
      default: return;
    }
    e.preventDefault();
    setWidth(clamp(next, min, max()));
    persist();
  };

  return { width, setWidth: setWidthClamped, start, nudge, min, max };
}
