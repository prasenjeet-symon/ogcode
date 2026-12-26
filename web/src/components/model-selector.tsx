import { createSignal, For, Show, createMemo, createEffect, onCleanup } from 'solid-js';
import { Portal } from 'solid-js/web';
import { useSession } from '../context/session';
import type { ModelInfo } from '../api/client';
import { modelGroup } from '../lib/providers';
import { placePopover } from '../lib/popover-place';

const PROVIDER_LABELS: Record<string, string> = {
  anthropic: 'Anthropic',
  openai: 'OpenAI',
  openrouter: 'OpenRouter',
  ollama: 'Ollama',
  ogx: 'OGX',
  'opencode-go': 'OpenCode Go',
  'opencode-zen': 'OpenCode Zen',
  Go: 'OpenCode Go',
  Zen: 'OpenCode Zen',
  google: 'Google',
  mistral: 'Mistral',
};

const PROVIDER_DOT: Record<string, string> = {
  anthropic: 'bg-orange-400',
  openai: 'bg-emerald-400',
  openrouter: 'bg-violet-400',
  ollama: 'bg-sky-400',
  ogx: 'bg-cyan-400',
  'opencode-go': 'bg-teal-400',
  'opencode-zen': 'bg-cyan-400',
  google: 'bg-blue-400',
  mistral: 'bg-rose-400',
};

const PROVIDER_TEXT: Record<string, string> = {
  anthropic: 'text-orange-400',
  openai: 'text-emerald-400',
  openrouter: 'text-violet-400',
  ollama: 'text-sky-400',
  ogx: 'text-cyan-400',
  'opencode-go': 'text-teal-400',
  'opencode-zen': 'text-cyan-400',
  google: 'text-blue-400',
  mistral: 'text-rose-400',
};

// Collection/group color and label overrides so OpenAI-compatible providers
// (Gemini, DeepSeek, Groq, …) get their own visual identity in the picker
// instead of all appearing as "OpenAI".
const COLLECTION_DOT: Record<string, string> = {
  Gemini: 'bg-blue-400',
  DeepSeek: 'bg-indigo-400',
  Groq: 'bg-amber-400',
  Together: 'bg-teal-400',
  Mistral: 'bg-rose-400',
  Go: 'bg-teal-400',
  Zen: 'bg-cyan-400',
};

const COLLECTION_TEXT: Record<string, string> = {
  Gemini: 'text-blue-400',
  DeepSeek: 'text-indigo-400',
  Groq: 'text-amber-400',
  Together: 'text-teal-400',
  Mistral: 'text-rose-400',
  Go: 'text-teal-400',
  Zen: 'text-cyan-400',
};

export function groupLabel(group: string): string {
  return PROVIDER_LABELS[group] || group;
}
export function groupDot(group: string): string {
  return COLLECTION_DOT[group] || PROVIDER_DOT[group] || 'bg-zinc-500';
}
function groupText(group: string): string {
  return COLLECTION_TEXT[group] || PROVIDER_TEXT[group] || 'text-zinc-500';
}

interface ModelSelectorProps {
  selectedModel?: () => string;
  models?: () => ModelInfo[];
  onSelect?: (modelId: string, providerId: string) => void;
  placement?: 'top' | 'bottom';
}

export default function ModelSelector(props: ModelSelectorProps = {}) {
  const session = useSession();
  const [open, setOpen] = createSignal(false);
  const [pos, setPos] = createSignal<{ style: ReturnType<typeof placePopover>['style'] } | null>(null);
  let triggerRef: HTMLButtonElement | undefined;

  // Map model IDs to their pinned hotkey slot (1–4) for badge display.
  const slotMap = createMemo((): Map<string, number> => {
    const map = new Map<string, number>();
    const slots = session.modelSlots();
    for (let i = 0; i < slots.length; i++) {
      if (slots[i]) map.set(slots[i]!, i + 1);
    }
    return map;
  });

  // Place the dropdown as a viewport-fixed, clamped popover anchored to the
  // trigger so it stays fully visible — even inside a right-edge drawer or
  // near a screen edge. On phones (<640px) the .model-dropdown CSS in
  // index.css overrides the inline coordinates into a bottom sheet; at that
  // width place() is skipped because !important wins over inline styles
  // anyway and computing it is wasted work.
  const place = () => {
    const r = triggerRef?.getBoundingClientRect();
    if (!r) return;
    // Right-anchored + visualViewport-clamped (see lib/popover-place): a
    // 384px menu left-aligned to this right-end trigger ran off the window
    // edge and under the browser panel's native view.
    setPos(placePopover({ rect: r, width: 384, preferUp: (props.placement ?? 'top') === 'top' }));
  };

  const toggleOpen = () => {
    if (open()) { setOpen(false); return; }
    if (window.matchMedia('(max-width: 640px)').matches) { setOpen(true); return; }
    place();
    setOpen(true);
  };

  // While open, keep the popover clamped to the viewport: a resize, a
  // rotation, a sidebar fold, or the page scrolling under the trigger must
  // not strand it off-screen. Escape closes only the menu (the composer
  // reads Escape as "stop the agent") and returns focus to the trigger.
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

  const allModels = () => (props.models ? props.models() : session.models());
  const enabledModels = createMemo(() => allModels().filter((m) => m.enabled));

  const grouped = createMemo((): Map<string, ModelInfo[]> => {
    const map = new Map<string, ModelInfo[]>();
    for (const m of enabledModels()) {
      const group = modelGroup(m);
      const list = map.get(group) || [];
      list.push(m);
      map.set(group, list);
    }
    return map;
  });

  const selectedModelInfo = (): ModelInfo | undefined => {
    const id = props.selectedModel ? props.selectedModel() : session.selectedModel();
    // Prefer enabled models, but fall back to all models so a session whose
    // model has since been disabled still shows the correct label in the trigger.
    return enabledModels().find((m) => m.id === id) ?? allModels().find((m) => m.id === id);
  };

  const handleSelect = (modelId: string, providerId: string) => {
    if (props.onSelect) {
      props.onSelect(modelId, providerId);
    } else {
      session.selectModel(modelId, providerId);
    }
    setOpen(false);
  };

  return (
    <div class="relative min-w-0">
      <button
        ref={triggerRef}
        type="button"
        onClick={toggleOpen}
        aria-haspopup="listbox"
        aria-expanded={open()}
        title={selectedModelInfo()?.name}
        class="flex min-w-0 items-center gap-1.5 px-2 py-1 h-8 pointer-coarse:h-11 text-meta font-medium text-zinc-300
               hover:bg-accent-surface rounded-md
               transition-colors whitespace-nowrap max-w-[min(170px,38cqw)] @min-[400px]:max-w-[min(200px,42cqw)]"
      >
        <span class={`w-1.5 h-1.5 rounded-full ${
          selectedModelInfo() ? groupDot(modelGroup(selectedModelInfo()!)) : 'bg-zinc-500'
        }`} />
        <span class="truncate">{selectedModelInfo()?.name || 'Select model'}</span>
        <svg class="w-3 h-3 text-zinc-500 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
          <path stroke-linecap="round" stroke-linejoin="round" d="M19 9l-7 7-7-7" />
        </svg>
      </button>
      <Show when={open()}>
        <Portal>
          <div class="fixed inset-0 z-[210]" onClick={() => setOpen(false)} />
          <div
            class="model-dropdown fixed max-w-[calc(100vw-1rem)] bg-popover border border-border rounded-xl shadow-[0_16px_40px_rgba(0,0,0,0.5)] z-[211] py-1 overflow-y-auto overscroll-contain"
            style={pos()?.style ?? { left: '8px', bottom: '8px', width: '384px', 'max-height': '384px' }}
          >
          <For each={[...grouped().entries()]}>
            {([group, models]) => (
              <div>
                <div class={`px-3 pt-2 pb-1 text-micro font-semibold uppercase tracking-wider flex items-center gap-1.5 ${
                  groupText(group)
                }`}>
                  <span class={`w-1.5 h-1.5 rounded-full ${groupDot(group)}`} />
                  {groupLabel(group)}
                </div>
                <For each={models}>
                  {(model) => {
                    const isSelected = () => (props.selectedModel ? props.selectedModel() : session.selectedModel()) === model.id;
                    return (
                      <button
                        type="button"
                        onClick={() => handleSelect(model.id, model.providerId)}
                        title={model.name}
                        class={`w-full text-left px-3 py-1.5 pointer-coarse:py-2.5 text-ui transition-colors
                                flex items-center justify-between gap-2
                                ${isSelected()
                                  ? 'bg-[color:var(--accent-soft)] text-[color:var(--accent-ink)]'
                                  : 'text-zinc-200 hover:bg-accent-surface'
                                }`}
                      >
                        <span class="min-w-0 truncate flex items-center gap-2">
                          <Show when={isSelected()} fallback={<span class="w-3.5 shrink-0" />}>
                            <svg class="w-3.5 h-3.5 text-[color:var(--accent-ink)]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.5">
                              <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
                            </svg>
                          </Show>
                          {model.name}
                        </span>
                        <div class="flex items-center gap-1 shrink-0">
                          <Show when={model.inputPricePerM > 0 || model.outputPricePerM > 0}>
                            <span class="text-[9px] text-zinc-500 bg-zinc-500/10 px-1 py-0.5 rounded font-mono tabular-nums">
                              ${fmtPrice(model.inputPricePerM)}/${fmtPrice(model.outputPricePerM)}
                            </span>
                          </Show>
                          <Show when={model.isCustom}>
                            <span class="text-[9px] text-violet-400 bg-violet-500/10 px-1 py-0.5 rounded">custom</span>
                          </Show>
                          <Show when={model.default}>
                            <span class="text-[9.5px] text-zinc-500 uppercase tracking-wider">default</span>
                          </Show>
                          <Show when={slotMap().get(model.id)}>
                            {(n) => (
                              <span class="text-[9px] text-[color:var(--accent-ink)] bg-[color:var(--accent-soft)] px-1 py-0.5 rounded font-mono font-semibold">
                                Alt+{n()}
                              </span>
                            )}
                          </Show>
                        </div>
                      </button>
                    );
                  }}
                </For>
              </div>
            )}
          </For>
          <Show when={enabledModels().length === 0}>
            <div class="px-3 py-4 text-meta text-zinc-500 text-center">
              No models available
            </div>
          </Show>
          </div>
        </Portal>
      </Show>
    </div>
  );
}

function fmtPrice(n: number): string {
  if (n === 0) return '0';
  if (n < 0.01) return n.toFixed(2);
  if (n < 1) return n.toFixed(2).replace(/0+$/, '').replace(/\.$/, '');
  if (Number.isInteger(n)) return String(n);
  return n.toFixed(2).replace(/0+$/, '').replace(/\.$/, '');
}