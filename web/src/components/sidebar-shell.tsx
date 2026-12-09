import { Show, createEffect, createSignal, onCleanup, onMount, type JSX } from 'solid-js';
import { drawerIsOpen, openDrawer, closeDrawer } from '../lib/mobile-drawer';

interface SidebarShellProps {
  // Which drawer this sidebar acts as on small screens.
  drawer: 'sessions';
  children: JSX.Element;
}

// Responsive sidebar wrapper.
//
// On lg+ screens the children render inline exactly as before — the shell is
// invisible to the layout. Below lg the same children become an overlay
// drawer that slides in from the left when opened via openDrawer(id) (the
// hamburger buttons in each page header) and closes on: scrim tap, Escape,
// or any navigation.
//
// The children are kept mounted while the drawer is closed — they stay in the
// DOM behind the translateX(-102%) transform, which keeps sidebar state
// (search text, rename-in-progress, collapsed rail) alive across open/close
// cycles and keeps the closed state free of layout cost.
//
// IMPORTANT: only ONE of the two insertion sites renders at a time. Putting
// props.children at both sites built two live SessionSidebars on every page —
// two roster polls, two board-SSE debouncers, two ⌘K listeners and two copies
// of the pinned/collapsed/width state that could disagree. The breakpoint picks
// the site instead, so crossing 1024px remounts the panel (rare) rather than
// doubling every effect for the life of the tab.
export default function SidebarShell(props: SidebarShellProps) {
  const isOpen = () => drawerIsOpen(props.drawer);
  const label = () => 'Sessions';

  const [desktop, setDesktop] = createSignal(
    typeof window === 'undefined' || window.matchMedia('(min-width: 1024px)').matches,
  );
  onMount(() => {
    const mq = window.matchMedia('(min-width: 1024px)');
    const onChange = () => { setDesktop(mq.matches); if (mq.matches) closeDrawer(); };
    onChange();
    mq.addEventListener('change', onChange);
    onCleanup(() => mq.removeEventListener('change', onChange));
  });

  // Close-on-navigation lives in DrawerNavCloser (app.tsx), which mounts once
  // above the router outlet and survives page swaps — a shell here unmounts
  // mid-navigation and the next page's shell would initialize lastPath after
  // the route already changed, never observing the navigation.

  // While open, Escape closes and the page behind must not scroll (iOS
  // rubber-bands the whole document otherwise). The cleanup pair runs when
  // the drawer closes or the shell unmounts.
  createEffect(() => {
    if (!isOpen()) return;
    const onKey = (e: KeyboardEvent) => {
      // A dialog opened above the drawer owns Escape; closing both at once left
      // the user looking at a sheet whose backdrop had already gone.
      if (e.key === 'Escape' && !document.querySelector('[aria-modal="true"]')) closeDrawer();
    };
    document.addEventListener('keydown', onKey);
    document.body.classList.add('drawer-open');
    onCleanup(() => {
      document.removeEventListener('keydown', onKey);
      document.body.classList.remove('drawer-open');
    });
  });

  return (
    <>
      {/* Inline on desktop — zero cost, unchanged layout. */}
      <Show when={desktop()}>
        <nav class="hidden lg:flex shrink-0" aria-label={label()}>{props.children}</nav>
      </Show>

      <Show when={!desktop()}>
        {/* Scrim — a SIBLING of the drawer, never a child. The drawer carries a
            CSS transform, and a transformed element becomes the containing
            block for position:fixed descendants: a scrim inside it would cover
            only the drawer's own 320px box (dimming the sidebar instead of the
            page behind) and paint above the sidebar content, swallowing every
            tap on session rows. As a sibling under the root it covers the
            real viewport, sits under the drawer (z 59 < 60), and its tap
            closes the drawer. */}
        <Show when={isOpen()}>
          <button
            type="button"
            class="sidebar-drawer-scrim is-active block w-full border-0 p-0"
            onClick={closeDrawer}
            aria-label="Close navigation"
          />
        </Show>

        {/* Drawer below lg */}
        <nav
          class={`sidebar-drawer lg:hidden ${isOpen() ? 'is-open' : ''}`}
          aria-hidden={!isOpen()}
          inert={!isOpen()}
          aria-label={label()}
        >
          <div
            class="sidebar-drawer-viewport"
            onClick={(e) => {
              // Taps on the sidebar's own empty padding (not its controls) also
              // close it, matching how mobile apps treat a drawer surface.
              if (e.target === e.currentTarget) closeDrawer();
            }}
          >
            {props.children}
          </div>
        </nav>
      </Show>
    </>
  );
}

// Hamburger — the control in each page header that opens the drawer. Hidden
// at lg+ where the inline sidebar is always visible.
export function DrawerToggle(props: { drawer: 'sessions'; label?: string }) {
  return (
    <button
      type="button"
      onClick={() => openDrawer(props.drawer)}
      class="lg:hidden shrink-0 flex items-center justify-center h-8 w-8 pointer-coarse:h-11 pointer-coarse:w-11 -ml-1 rounded-md text-zinc-400 hover:text-zinc-100 hover:bg-[color:var(--bg-hover)] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[color:var(--accent-ring)]"
      aria-label={props.label ?? 'Open navigation'}
      title={props.label ?? 'Open navigation'}
    >
      <svg class="w-[18px] h-[18px]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
        <path stroke-linecap="round" stroke-linejoin="round" d="M4 6h16M4 12h16M4 18h16" />
      </svg>
    </button>
  );
}
