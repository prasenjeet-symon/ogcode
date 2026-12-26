import { createSignal, For, Show, createMemo, onCleanup, createEffect } from 'solid-js';
import { Portal } from 'solid-js/web';
import { useSession } from '../context/session';
import type { ModelInfo } from '../api/client';
import { placePopover } from '../lib/popover-place';

// The reasoning-effort picker that sits beside the model picker in the
// composer. Effort is how long the model thinks before it acts: the levels on
// offer are the selected model's own, as the server reports them for its
// provider (ModelInfo.efforts), so Claude offers Low → Max, gpt-oss Low → High,
// and a model that only switches thinking on or off offers Off / On. A model
// with no effort control shows nothing — unless it reasons and simply can't be
// asked to through this provider, in which case the server says why
// (effortNote) and the picker shows that instead of disappearing silently.

const LABEL: Record<string, string> = {
  none: 'Off',
  on: 'On',
  minimal: 'Minimal',
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'Extra high',
  max: 'Max',
};

const HINT: Record<string, string> = {
  none: 'No thinking — fastest and cheapest',
  on: 'Thinks before it acts',
  minimal: 'Barely thinks — very fast',
  low: 'Quick — routine edits and questions',
  medium: 'Balances speed and depth',
  high: 'Thorough — harder problems',
  xhigh: 'Deeper still — long, tricky tasks',
  max: 'Thinks as long as it needs — slowest',
};

// How many of the gauge's four bars a level fills.
const BARS: Record<string, number> = {
  none: 0, minimal: 1, low: 1, on: 2, medium: 2, high: 3, xhigh: 4, max: 4,
};

export function effortLabel(level: string): string {
  return LABEL[level] ?? level;
}

function EffortGauge(props: { level: string; class?: string }) {
  const filled = () => BARS[props.level] ?? 2;
  return (
    <svg
      class={props.class ?? 'w-3 h-3'}
      classList={{ 'text-[color:var(--accent-ink)]': props.level === 'max' }}
      viewBox="0 0 12 12"
      fill="currentColor"
      aria-hidden="true"
    >
      <For each={[0, 1, 2, 3]}>
        {(i) => (
          <rect
            x={i * 3}
            y={8 - i * 2}
            width="2"
            height={4 + i * 2}
            rx="0.6"
            opacity={i < filled() ? 1 : 0.28}
          />
        )}
      </For>
    </svg>
  );
}

interface EffortSelectorProps {
  /** The model the levels belong to; defaults to the session's selection. */
  modelId?: () => string;
  providerId?: () => string;
  /** The current level ('' = the model's default); defaults to the session's. */
  value?: () => string;
  onSelect?: (level: string) => void;
  placement?: 'top' | 'bottom';
}

export default function EffortSelector(props: EffortSelectorProps = {}) {
  const session = useSession();
  const [open, setOpen] = createSignal(false);
  const [pos, setPos] = createSignal<{ style: ReturnType<typeof placePopover>['style'] } | null>(null);
  let triggerRef: HTMLButtonElement | undefined;

  const modelId = () => (props.modelId ? props.modelId() : session.selectedModel());
  const providerId = () => (props.providerId ? props.providerId() : session.selectedProvider());

  const info = createMemo((): ModelInfo | undefined => {
    const id = modelId();
    const pid = providerId();
    const list = session.models();
    return (pid ? list.find((m) => m.id === id && m.providerId === pid) : undefined)
      ?? list.find((m) => m.id === id);
  });
  const levels = () => info()?.efforts ?? [];
  const defaultLevel = () => info()?.defaultEffort ?? '';
  const note = () => info()?.effortNote ?? '';
  const value = () => (props.value ? props.value() : session.selectedEffort());
  // What the model will actually run at: the pick, else its default.
  const effective = () => value() || defaultLevel();

  const triggerLabel = () => (effective() ? effortLabel(effective()) : 'Default');

  // Place the menu as a viewport-fixed popover clamped to the VISIBLE
  // viewport, right-anchored to the trigger — the trigger sits at the
  // composer's right end, so left-aligning a 288px menu to it ran the menu
  // off the window edge (and under the browser panel's native view, which
  // paints over web content). On phones (<640px) the .model-dropdown CSS
  // turns it into a bottom sheet and this math is skipped — !important wins
  // over the inline styles.
  const place = () => {
    const r = triggerRef?.getBoundingClientRect();
    if (!r) return;
    setPos(placePopover({ rect: r, width: 288, preferUp: (props.placement ?? 'top') === 'top' }));
  };

  const toggleOpen = () => {
    if (open()) { setOpen(false); return; }
    if (window.matchMedia('(max-width: 640px)').matches) { setOpen(true); return; }
    place();
    setOpen(true);
  };

  // Escape closes the menu — and only the menu: the composer reads Escape as
  // "stop the agent", which must not fire while a picker is in the way.
  createEffect(() => {
    if (!open()) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      e.preventDefault();
      e.stopPropagation();
      setOpen(false);
      triggerRef?.focus();
    };
    // A resize, rotation, sidebar fold, or scroll under the trigger must
    // not strand the open menu off-viewport — re-place it. (The phone
    // bottom sheet is CSS-owned, so there is nothing to recompute.)
    const onMove = () => {
      if (window.matchMedia('(max-width: 640px)').matches) return;
      place();
    };
    window.addEventListener('keydown', onKey, true);
    window.addEventListener('resize', onMove);
    window.addEventListener('scroll', onMove, true);
    onCleanup(() => {
      window.removeEventListener('keydown', onKey, true);
      window.removeEventListener('resize', onMove);
      window.removeEventListener('scroll', onMove, true);
    });
  });

  const choose = (level: string) => {
    if (props.onSelect) props.onSelect(level);
    else void session.selectEffort(level);
    setOpen(false);
  };

  // The rows: the model's levels, plus a "Default" row first when the model's
  // own default is not known — the only way back to it then.
  const rows = createMemo((): { level: string; label: string; hint: string }[] => {
    const list = levels().map((l) => ({ level: l, label: effortLabel(l), hint: HINT[l] ?? '' }));
    if (!defaultLevel() && list.length > 0) {
      list.unshift({ level: '', label: 'Default', hint: 'Whatever the model does on its own' });
    }
    return list;
  });

  return (
    <Show when={levels().length > 0 || note()}>
      <div class="relative min-w-0 shrink-0">
        <button
          ref={triggerRef}
          type="button"
          onClick={toggleOpen}
          aria-haspopup="menu"
          aria-expanded={open()}
          aria-label={`Reasoning effort: ${levels().length > 0 ? triggerLabel() : 'not adjustable'}`}
          title={levels().length > 0
            ? `Reasoning effort: ${triggerLabel()} — how hard the model thinks before it acts`
            : note()}
          class="flex items-center gap-1.5 px-2 py-1 h-8 pointer-coarse:h-11 text-meta font-medium rounded-md transition-colors whitespace-nowrap
                 hover:bg-accent-surface"
          classList={{
            'text-zinc-300': levels().length > 0,
            'text-zinc-500': levels().length === 0,
            'bg-accent-surface': open(),
          }}
        >
          <EffortGauge level={levels().length > 0 ? effective() : 'none'} class="w-3 h-3 shrink-0" />
          {/* @container here is the .composer (or the home box's @container):
              the label yields below 460px of container width — staged with
              Shazam's icon-only point — so the toolbar keeps every control
              on one line instead of wrapping. The gauge + title carry it. */}
          <span class="effort-trigger-label hidden @min-[460px]:inline">{levels().length > 0 ? triggerLabel() : 'Effort'}</span>
          <svg class="w-3 h-3 text-zinc-500 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
            <path stroke-linecap="round" stroke-linejoin="round" d="M19 9l-7 7-7-7" />
          </svg>
        </button>
        <Show when={open()}>
          <Portal>
            <div class="fixed inset-0 z-[210]" onClick={() => setOpen(false)} />
            <div
              role="menu"
              aria-label="Reasoning effort"
              class="model-dropdown fixed max-w-[calc(100vw-1rem)] bg-popover border border-border rounded-xl shadow-[0_16px_40px_rgba(0,0,0,0.5)] z-[211] py-1 overflow-y-auto overscroll-contain"
              style={pos()?.style ?? { left: '8px', bottom: '8px', width: '288px', 'max-height': '384px' }}
            >
              <div class="px-3 pt-2 pb-1 text-micro font-semibold uppercase tracking-wider text-zinc-500">
                Reasoning effort
              </div>
              <Show when={levels().length === 0}>
                <p class="px-3 pb-2.5 pt-0.5 text-meta leading-relaxed text-zinc-400">{note()}</p>
              </Show>
              <For each={rows()}>
                {(row) => {
                  // Never picked: the default is what runs, so it is what is
                  // checked — the model's own level when known, else "Default".
                  const isSelected = () => (value()
                    ? row.level === value()
                    : defaultLevel() ? row.level === defaultLevel() : row.level === '');
                  return (
                    <button
                      type="button"
                      role="menuitemradio"
                      aria-checked={isSelected()}
                      aria-label={`${row.label}${row.level !== '' && row.level === defaultLevel() ? ' (default)' : ''}${row.hint ? ` — ${row.hint}` : ''}`}
                      onClick={() => choose(row.level)}
                      class={`w-full text-left px-3 py-1.5 pointer-coarse:py-2.5 transition-colors flex items-center gap-2
                              ${isSelected()
                                ? 'bg-[color:var(--accent-soft)] text-[color:var(--accent-ink)]'
                                : 'text-zinc-200 hover:bg-accent-surface'
                              }`}
                    >
                      <Show when={isSelected()} fallback={<span class="w-3.5 shrink-0" />}>
                        <svg class="w-3.5 h-3.5 shrink-0 text-[color:var(--accent-ink)]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.5">
                          <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
                        </svg>
                      </Show>
                      <EffortGauge level={row.level || 'medium'} class="w-3 h-3 shrink-0 opacity-90" />
                      <span class="min-w-0 flex-1">
                        <span class="block text-ui leading-tight">{row.label}</span>
                        <Show when={row.hint}>
                          <span class="block text-micro leading-tight text-zinc-500">{row.hint}</span>
                        </Show>
                      </span>
                      <Show when={row.level !== '' && row.level === defaultLevel()}>
                        <span class="text-[9.5px] text-zinc-500 uppercase tracking-wider shrink-0">default</span>
                      </Show>
                    </button>
                  );
                }}
              </For>
              <Show when={levels().length > 0}>
                <div class="mt-1 border-t border-[color:var(--border-subtle)] px-3 pt-2 pb-1.5 text-micro leading-snug text-zinc-500">
                  More effort thinks longer: better on hard problems, slower and more tokens. Applies from the next turn.
                </div>
              </Show>
            </div>
          </Portal>
        </Show>
      </div>
    </Show>
  );
}
