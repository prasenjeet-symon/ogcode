import { createEffect, createSignal, For, onCleanup, Show } from 'solid-js';
import { Portal } from 'solid-js/web';
import { placePopover } from '../lib/popover-place';
import { useSession } from '../context/session';

// A compact segmented control in the composer toolbar that switches how tool
// calls are gated for the active session:
//   Ask  — prompt before every bash / write / edit (default, safest)
//   Auto — auto-run low-risk commands; still ask for risky ones (the backend
//          classifies risk with rules + an LLM check for the unclear middle)
//   Yolo — run everything without asking and without a risk classification;
//          an explicit Deny rule still denies.
//
// Wide screens keep the inline segmented control. Below 641px the three
// pills collapse to ONE chooser trigger (icon + active label + chevron)
// opening a model-selector-style menu — same modes, same titles, same
// setPermissionMode calls, just reached through the chooser. 641px is the
// .model-dropdown bottom-sheet breakpoint in index.css, so the menu is a
// sheet exactly where the trigger replaces the pills.
type PermissionMode = 'ask' | 'auto' | 'yolo';

const MODES: { mode: PermissionMode; label: string; hint: string; title: string }[] = [
  { mode: 'ask', label: 'Ask', hint: 'Approve every command, file write, and edit before it runs', title: 'Ask — approve every command, file write, and edit before it runs (default, safest)' },
  { mode: 'auto', label: 'Auto', hint: 'Run safe commands automatically; still ask for risky ones', title: 'Auto — run safe commands automatically; still ask for risky ones (rm, git push, sudo, writes outside the project, …)' },
  { mode: 'yolo', label: 'Yolo', hint: 'Run everything without asking — no guardrails', title: 'Yolo — run every command, file write, and edit without asking (no guardrails)' },
];

function ModeIcon(props: { mode: PermissionMode }) {
  const path = () =>
    props.mode === 'ask'
      ? 'M9 12.75L11.25 15 15 9.75m-3-7.036A11.96 11.96 0 013.598 6 11.99 11.99 0 003 9.75c0 5.592 3.824 10.29 9 11.623 5.176-1.332 9-6.03 9-11.622 0-1.31-.21-2.571-.598-3.751h-.152A11.96 11.96 0 0112 2.714z'
      : props.mode === 'auto'
        ? 'M3.75 13.5l10.5-11.25L12 10.5h8.25L9.75 21.75 12 13.5H3.75z'
        : 'M13.5 10.5V6.75a4.5 4.5 0 119 0v3.75M3.75 21.75h10.5a2.25 2.25 0 002.25-2.25v-6.75a2.25 2.25 0 00-2.25-2.25H3.75a2.25 2.25 0 002.25 2.25z';
  return (
    <svg class="w-[13px] h-[13px] shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
      <path stroke-linecap="round" stroke-linejoin="round" d={path()} />
    </svg>
  );
}

export default function PermissionModeToggle() {
  const session = useSession();
  const mode = () => session.permissionMode();

  const [open, setOpen] = createSignal(false);
  const [pos, setPos] = createSignal<{ style: ReturnType<typeof placePopover>['style'] } | null>(null);
  let triggerRef: HTMLButtonElement | undefined;

  // Place the chooser as a viewport-fixed, clamped popover anchored to the
  // trigger, exactly like ModelSelector. On phones (<640px) the
  // .model-dropdown CSS overrides the inline coordinates into a bottom
  // sheet, so the math is skipped there — !important wins anyway.
  const place = () => {
    const r = triggerRef?.getBoundingClientRect();
    if (!r) return;
    // Left-aligned (the trigger is at the composer's left end) but clamped
    // to the visible viewport (see lib/popover-place).
    setPos(placePopover({ rect: r, width: 320, align: 'start' }));
  };

  const toggleOpen = () => {
    if (open()) { setOpen(false); return; }
    if (window.matchMedia('(max-width: 640px)').matches) { setOpen(true); return; }
    place();
    setOpen(true);
  };

  // While open, keep the popover clamped to the viewport; Escape closes
  // only the menu (the composer reads Escape as "stop the agent") and
  // returns focus to the trigger — the ModelSelector contract.
  createEffect(() => {
    if (!open()) return;
    const onMove = () => {
      if (window.matchMedia('(max-width: 640px)').matches) return; // CSS bottom sheet owns placement
      place();
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      e.preventDefault();
      e.stopPropagation();
      setOpen(false);
      triggerRef?.focus();
    };
    window.addEventListener('resize', onMove);
    window.addEventListener('scroll', onMove, true);
    window.addEventListener('keydown', onKey, true);
    onCleanup(() => {
      window.removeEventListener('resize', onMove);
      window.removeEventListener('scroll', onMove, true);
      window.removeEventListener('keydown', onKey, true);
    });
  });

  const choose = (m: PermissionMode) => {
    void session.setPermissionMode(m);
    setOpen(false);
  };

  const pill = (active: boolean) =>
    `inline-flex h-[26px] pointer-coarse:h-10 shrink-0 items-center gap-1.5 rounded-md px-2 text-meta font-medium transition-all ${
      active
        ? 'bg-secondary text-foreground shadow-sm'
        : 'text-[color:var(--text-tertiary)] hover:text-muted-foreground'
    }`;

  return (
    <>
    {/* Wide composer: the full segmented control, unchanged. Narrow
        composer (<640px of the .composer container's own width — NOT the
        viewport: a wide window with the browser panel open squeezes the
        column to ~460px): one chooser button naming the active mode,
        opening the same choices as a menu — three pills plus Shazam, the
        model selector and the send button cannot fit one row there. */}
    <div
      class="permission-segmented hidden @min-[640px]:inline-flex h-8 pointer-coarse:h-12 shrink-0 items-center gap-0.5 rounded-lg border border-border bg-background p-[3px]"
      role="group"
      aria-label="Command approval mode"
    >
      <button
        type="button"
        onClick={() => session.setPermissionMode('ask')}
        aria-pressed={mode() === 'ask'}
        class={pill(mode() === 'ask')}
        title="Ask — approve every command, file write, and edit before it runs (default, safest)"
      >
        <svg class="w-[13px] h-[13px]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
          <path stroke-linecap="round" stroke-linejoin="round" d="M9 12.75L11.25 15 15 9.75m-3-7.036A11.96 11.96 0 013.598 6 11.99 11.99 0 003 9.75c0 5.592 3.824 10.29 9 11.623 5.176-1.332 9-6.03 9-11.622 0-1.31-.21-2.571-.598-3.751h-.152A11.96 11.96 0 0112 2.714z" />
        </svg>
        Ask
      </button>
      <button
        type="button"
        onClick={() => session.setPermissionMode('auto')}
        aria-pressed={mode() === 'auto'}
        class={pill(mode() === 'auto')}
        title="Auto — run safe commands automatically; still ask for risky ones (rm, git push, sudo, writes outside the project, …)"
      >
        <svg class="w-[13px] h-[13px]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
          <path stroke-linecap="round" stroke-linejoin="round" d="M3.75 13.5l10.5-11.25L12 10.5h8.25L9.75 21.75 12 13.5H3.75z" />
        </svg>
        Auto
      </button>
      <button
        type="button"
        onClick={() => session.setPermissionMode('yolo')}
        aria-pressed={mode() === 'yolo'}
        class={pill(mode() === 'yolo')}
        title="Yolo — run every command, file write, and edit without asking (no guardrails)"
      >
        <svg class="w-[13px] h-[13px]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
          <path stroke-linecap="round" stroke-linejoin="round" d="M13.5 10.5V6.75a4.5 4.5 0 119 0v3.75M3.75 21.75h10.5a2.25 2.25 0 002.25-2.25v-6.75a2.25 2.25 0 00-2.25-2.25H3.75a2.25 2.25 0 00-2.25 2.25v6.75a2.25 2.25 0 002.25 2.25z" />
        </svg>
        Yolo
      </button>
    </div>
    <div class="relative shrink-0 @min-[640px]:hidden">
      <button
        ref={triggerRef}
        type="button"
        onClick={toggleOpen}
        aria-haspopup="menu"
        aria-expanded={open()}
        aria-label={`Command approval mode: ${MODES.find((m) => m.mode === mode())?.label}`}
        title={MODES.find((m) => m.mode === mode())?.title}
        class="flex items-center gap-1.5 px-2 py-1 h-8 pointer-coarse:h-12 text-meta font-medium rounded-md transition-colors whitespace-nowrap hover:bg-accent-surface text-zinc-300"
        classList={{ 'bg-accent-surface': open() }}
      >
        <ModeIcon mode={mode()} />
        <span>{MODES.find((m) => m.mode === mode())?.label}</span>
        <svg class="w-3 h-3 text-zinc-500 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2" aria-hidden="true">
          <path stroke-linecap="round" stroke-linejoin="round" d="M19 9l-7 7-7-7" />
        </svg>
      </button>
      <Show when={open()}>
        <Portal>
          <div class="fixed inset-0 z-[210]" onClick={() => setOpen(false)} />
          <div
            role="menu"
            aria-label="Command approval mode"
            class="model-dropdown fixed max-w-[calc(100vw-1rem)] bg-popover border border-border rounded-xl shadow-[0_16px_40px_rgba(0,0,0,0.5)] z-[211] py-1 overflow-y-auto overscroll-contain"
            style={pos()?.style ?? { left: '8px', bottom: '8px', width: '320px', 'max-height': '384px' }}
          >
            <div class="px-3 pt-2 pb-1 text-micro font-semibold uppercase tracking-wider text-zinc-500">
              Command approval
            </div>
            <For each={MODES}>
              {(m) => {
                const isSelected = () => mode() === m.mode;
                return (
                  <button
                    type="button"
                    role="menuitemradio"
                    aria-checked={isSelected()}
                    aria-label={`${m.label} — ${m.hint}`}
                    title={m.title}
                    onClick={() => choose(m.mode)}
                    class={`w-full text-left px-3 py-1.5 pointer-coarse:py-2.5 transition-colors flex items-center gap-2 ${isSelected() ? 'bg-[color:var(--accent-soft)] text-[color:var(--accent-ink)]' : 'text-zinc-200 hover:bg-accent-surface'}`}
                  >
                    <Show when={isSelected()} fallback={<span class="w-3.5 shrink-0" />}>
                      <svg class="w-3.5 h-3.5 shrink-0 text-[color:var(--accent-ink)]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.5" aria-hidden="true">
                        <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
                      </svg>
                    </Show>
                    <ModeIcon mode={m.mode} />
                    <span class="min-w-0 flex-1">
                      <span class="block text-ui leading-tight">{m.label}</span>
                      <span class="block text-micro leading-tight text-zinc-500">{m.hint}</span>
                    </span>
                    <Show when={m.mode === 'ask'}>
                      <span class="text-[9.5px] text-zinc-500 uppercase tracking-wider shrink-0">default</span>
                    </Show>
                  </button>
                );
              }}
            </For>
          </div>
        </Portal>
      </Show>
    </div>
    </>
  );
}
