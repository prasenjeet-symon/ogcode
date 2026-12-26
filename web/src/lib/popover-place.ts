import type { JSX } from 'solid-js';

/**
 * Placement for a composer-anchored popover menu (effort, model, permission
 * chooser): a viewport-fixed panel of an explicit width, clamped inside the
 * VISIBLE viewport.
 *
 * Clamping uses visualViewport when present, not window.innerWidth: after an
 * OS window resize Chrome can keep reporting a stale layout viewport wider
 * than the window (MEMORY.md, "The shell must never scroll sideways"), and a
 * menu placed with innerWidth then lands partly off the visible window —
 * the effort menu clipped mid-word at the right edge. visualViewport.width
 * is the width actually on screen.
 *
 * `align: 'end'` lines the panel's right edge up with the trigger's right
 * edge (the effort/model triggers sit at the composer's right end, next to
 * the send button) instead of its left: a 288–384px panel left-aligned to a
 * trigger near the right edge runs off-screen or underneath the browser
 * panel's native view, which composites above web content and paints over
 * it — the menu looked cut off at the panel boundary. Right-aligned, the
 * panel only ever extends left of the trigger. The result is then clamped
 * into the visible viewport on both axes regardless, so a panel wider than
 * the space beside its trigger still lands fully on screen.
 */

export interface PopoverPlacement {
  style: JSX.CSSProperties;
}

const GAP = 6;
const MARGIN = 8;

export function visibleViewport(): { width: number; height: number; offsetLeft: number; offsetTop: number } {
  const vv = window.visualViewport;
  return {
    width: vv?.width ?? window.innerWidth,
    height: vv?.height ?? window.innerHeight,
    offsetLeft: vv?.offsetLeft ?? 0,
    offsetTop: vv?.offsetTop ?? 0,
  };
}

export function placePopover(opts: {
  /** The trigger's getBoundingClientRect(). */
  rect: DOMRect;
  /** The panel's intended width; shrunk to fit the visible viewport. */
  width: number;
  /** Prefer opening above the trigger (composer menus) or below it. */
  preferUp?: boolean;
  /** Which trigger edge the panel lines up with. Default 'end'. */
  align?: 'start' | 'end';
}): PopoverPlacement {
  const r = opts.rect;
  const { width: vw, height: vh, offsetLeft, offsetTop } = visibleViewport();
  const W = Math.min(opts.width, Math.max(0, vw - 2 * MARGIN));
  const rightEdge = offsetLeft + vw - MARGIN;
  const bottomEdge = offsetTop + vh - MARGIN;

  let left: number;
  if ((opts.align ?? 'end') === 'start') {
    left = Math.min(Math.max(offsetLeft + MARGIN, r.left), rightEdge - W);
  } else {
    left = Math.min(Math.max(offsetLeft + MARGIN, r.right - W), rightEdge - W);
  }
  if (left < offsetLeft + MARGIN) left = offsetLeft + MARGIN;

  const below = bottomEdge - r.bottom - GAP;
  const above = r.top - GAP - (offsetTop + MARGIN);
  const preferUp = opts.preferUp ?? true;
  const openUp = preferUp ? !(above < 200 && below > above) : below < 200 && above > below;

  const style: JSX.CSSProperties = { width: `${W}px`, left: `${left}px` };
  if (openUp) {
    style.bottom = `${offsetTop + vh - r.top + GAP}px`;
    style['max-height'] = `${Math.max(160, above)}px`;
  } else {
    style.top = `${r.bottom + GAP}px`;
    style['max-height'] = `${Math.max(160, below)}px`;
  }
  return { style };
}
