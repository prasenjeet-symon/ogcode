import { For, Show, createSignal } from 'solid-js';
import type { ModelInfo, CustomModelMeta } from '../../api/client';
import DialogShell, { DialogBody, DialogFooter, DialogHeader } from '../../components/dialog-shell';
import { fieldClass } from './ui';

/**
 * The metadata editor for one model: the figures a catalogue would otherwise
 * supply, and the ones the user supplies instead.
 *
 * It lives in a dialog rather than unfolding under the row on purpose. A row in
 * the model list is one line tall and carries a checkbox, an id, a window and a
 * price; the editor needs six fields, each with a unit and a fallback, and it
 * needs room to explain what a blank box means. Opening it over the page keeps
 * the list intact behind the dimmed backdrop, so the model being edited stays
 * visible while its figures change.
 */

/** The facts a catalogue would otherwise supply about a model, in the shape
 *  both the add row and the per-row editor edit them. Blank means "not set":
 *  the row keeps showing the catalogue's figure instead of a guess. */
export type MetaForm = {
  contextWindow: string;
  maxOutput: string;
  inputPrice: string;
  outputPrice: string;
  cacheReadPrice: string;
  cacheWritePrice: string;
  images: boolean;
  audio: boolean;
  efforts: string;
  defaultEffort: string;
  effortField: string;
};

export const EMPTY_META: MetaForm = {
  contextWindow: '',
  maxOutput: '',
  inputPrice: '',
  outputPrice: '',
  cacheReadPrice: '',
  cacheWritePrice: '',
  images: false,
  audio: false,
  efforts: '',
  defaultEffort: '',
  effortField: '',
};

/** Only what the user actually typed: a blank field is absent from the body,
 *  never NaN (which serialises to null and fails the server's decode). Absent
 *  means "not configured", so the catalogue and the provider answer instead. */
export function metaFrom(form: MetaForm): CustomModelMeta {
  const m: CustomModelMeta = {};
  const win = optNumber(form.contextWindow);
  if (win !== undefined) m.contextWindow = win;
  const out = optNumber(form.maxOutput);
  if (out !== undefined) m.maxOutputTokens = out;
  const inp = optNumber(form.inputPrice);
  if (inp !== undefined) m.inputPricePerM = inp;
  const outp = optNumber(form.outputPrice);
  if (outp !== undefined) m.outputPricePerM = outp;
  const cacheRead = optNumber(form.cacheReadPrice);
  if (cacheRead !== undefined) m.cacheReadPricePerM = cacheRead;
  const cacheWrite = optNumber(form.cacheWritePrice);
  if (cacheWrite !== undefined) m.cacheWritePricePerM = cacheWrite;
  if (form.images) m.supportsImages = true;
  if (form.audio) m.supportsAudio = true;
  const levels = parseLevels(form.efforts);
  if (levels.length) {
    m.efforts = levels;
    const d = form.defaultEffort.trim().toLowerCase();
    if (LEVELS.includes(d) && levels.includes(d)) m.defaultEffort = d;
    const f = EFFORT_FIELDS.find((x) => x.value === form.effortField)?.value;
    if (f) m.effortField = f;
  }
  return m;
}

/** The ogcode effort vocabulary (internal/provider Levels). A token outside
 *  it is not a level and would fail the request on a real host. */
const LEVELS = ['none', 'on', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];

/** The request fields a level can be sent in. The empty value is the OpenAI
 *  spelling, reasoning_effort, which most OpenAI-compatible hosts copy. */
export const EFFORT_FIELDS = [
  { value: 'reasoning_effort', label: 'reasoning_effort (OpenAI spelling)' },
  { value: 'thinking', label: 'thinking (a switch the host reads)' },
  { value: 'enable_thinking', label: 'enable_thinking (a switch the host reads)' },
  { value: 'reasoning', label: 'reasoning (OpenRouter object)' },
];

// Split a comma-separated ladder, keeping only ogcode's vocabulary, in the
// order given, without duplicates.
function parseLevels(raw: string): string[] {
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const t = part.trim().toLowerCase();
    if (LEVELS.includes(t) && !out.includes(t)) out.push(t);
  }
  return out;
}

// An optional numeric field: blank or unparseable reads as "not set"
// (undefined), never NaN — NaN serialises to null and would fail the server's
// decode of a number.
function optNumber(raw: string): number | undefined {
  const t = raw.trim();
  if (!t) return undefined;
  const n = Number(t);
  return Number.isFinite(n) && n > 0 ? n : undefined;
}

type FieldKey = 'contextWindow' | 'maxOutput' | 'inputPrice' | 'outputPrice' | 'cacheReadPrice' | 'cacheWritePrice';

type Field = {
  key: FieldKey;
  label: string;
  unit: string;
  step: string;
  /** What the model currently reports for this figure. */
  known: (m: ModelInfo) => number | undefined;
  /** How that figure is written into the box — bare, since the unit is
   *  already labelled above it. */
  fmt: (n: number) => string;
  hint: string;
};

const FIELDS: Field[] = [
  {
    key: 'contextWindow',
    label: 'Context window',
    unit: 'tokens',
    step: '1000',
    known: (m) => m.contextWindow,
    fmt: (n) => n.toLocaleString(),
    hint: 'How much history the loop keeps before it compacts.',
  },
  {
    key: 'maxOutput',
    label: 'Max output tokens',
    unit: 'tokens',
    step: '1000',
    known: (m) => m.maxOutputTokens,
    fmt: (n) => n.toLocaleString(),
    hint: 'The ceiling on what one reply may contain.',
  },
  {
    key: 'inputPrice',
    label: 'Input price',
    unit: '$ per 1M tokens',
    step: '0.01',
    known: (m) => m.inputPricePerM,
    fmt: (n) => n.toFixed(2),
    hint: 'What 1M input tokens cost.',
  },
  {
    key: 'outputPrice',
    label: 'Output price',
    unit: '$ per 1M tokens',
    step: '0.01',
    known: (m) => m.outputPricePerM,
    fmt: (n) => n.toFixed(2),
    hint: 'What 1M output tokens cost.',
  },
  {
    key: 'cacheReadPrice',
    label: 'Cache read price',
    unit: '$ per 1M tokens',
    step: '0.01',
    known: (m) => m.cacheReadPricePerM,
    fmt: (n) => n.toFixed(2),
    hint: 'What 1M tokens read from the prompt cache cost.',
  },
  {
    key: 'cacheWritePrice',
    label: 'Cache write price',
    unit: '$ per 1M tokens',
    step: '0.01',
    known: (m) => m.cacheWritePricePerM,
    fmt: (n) => n.toFixed(2),
    hint: 'What 1M tokens written to the prompt cache cost.',
  },
];

export default function ModelMetaDialog(props: {
  model: ModelInfo;
  onSave: (meta: CustomModelMeta) => Promise<void>;
  onClose: () => void;
}) {
  const own = () => props.model.override ?? {};
  const [form, setForm] = createSignal<MetaForm>({
    contextWindow: own().contextWindow ? String(own().contextWindow) : '',
    maxOutput: own().maxOutputTokens ? String(own().maxOutputTokens) : '',
    inputPrice: own().inputPricePerM ? String(own().inputPricePerM) : '',
    outputPrice: own().outputPricePerM ? String(own().outputPricePerM) : '',
    cacheReadPrice: own().cacheReadPricePerM ? String(own().cacheReadPricePerM) : '',
    cacheWritePrice: own().cacheWritePricePerM ? String(own().cacheWritePricePerM) : '',
    images: !!own().supportsImages,
    audio: !!own().supportsAudio,
    efforts: own().efforts?.join(', ') ?? '',
    defaultEffort: own().defaultEffort ?? '',
    effortField: own().effortField ?? 'reasoning_effort',
  });
  const [error, setError] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  const patch = (next: Partial<MetaForm>) => setForm({ ...form(), ...next });

  let firstField: HTMLInputElement | undefined;

  const save = async () => {
    if (busy()) return;
    setBusy(true);
    setError('');
    try {
      await props.onSave(metaFrom(form()));
      props.onClose();
    } catch (e: any) {
      setError(e?.message || 'Could not save those figures.');
    } finally {
      setBusy(false);
    }
  };

  // Enter saves from any field; Escape is DialogShell's job.
  const onKey = (e: KeyboardEvent) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      save();
    }
  };

  /** The figure in effect while a box is empty — the model's own current
   *  number, which is the catalogue's unless the user has set one. It rides
   *  the empty box as its placeholder, so the box never advertises a figure
   *  that would not be saved. */
  const inherited = (f: Field) => {
    const n = f.known(props.model);
    return n && n > 0 ? f.fmt(n) : '';
  };

  const uid = `model-meta-${props.model.id.replace(/[^a-zA-Z0-9_-]/g, '-')}`;

  return (
    <DialogShell
      labelledBy={`${uid}-title`}
      describedBy={`${uid}-desc`}
      onClose={props.onClose}
      widthClass="sm:max-w-[620px]"
      initialFocus={() => firstField ?? null}
      onKeyDown={onKey}
    >
      <DialogHeader
        id={`${uid}-title`}
        descriptionId={`${uid}-desc`}
        title={`Edit ${props.model.name}`}
        description={
          <>
            <span class="font-mono text-[color:var(--text-secondary)] [overflow-wrap:break-word]">{props.model.id}</span>
            {' — these figures sit over whatever the catalogue and the provider say.'}
          </>
        }
        onClose={props.onClose}
        icon={
          <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
            <path stroke-linecap="round" stroke-linejoin="round" d="M16.5 3.5a2.1 2.1 0 013 3L7 19l-4 1 1-4zM3 21h18" />
          </svg>
        }
      />

      {/* ---- Fields ---- */}
      <DialogBody>
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4 gap-y-3.5">
          <For each={FIELDS}>
            {(f, i) => (
              <label class="block">
                <span class="flex items-baseline justify-between gap-2 mb-1">
                  <span class="text-meta font-medium text-[color:var(--text-secondary)]">{f.label}</span>
                  <span class="text-micro text-[color:var(--text-muted)]">{f.unit}</span>
                </span>
                <input
                  ref={i() === 0 ? (el) => { firstField = el; } : undefined}
                  type="number"
                  min="0"
                  step={f.step}
                  value={form()[f.key]}
                  onInput={(e) => patch({ [f.key]: e.currentTarget.value } as Partial<MetaForm>)}
                  placeholder={inherited(f)}
                  aria-label={`${f.label} in ${f.unit}`}
                  class={`${fieldClass} w-full tabular-nums no-spin`}
                />
                <span class="mt-1 block text-micro text-[color:var(--text-muted)] leading-snug">
                  {f.hint}
                </span>
              </label>
            )}
          </For>
        </div>

        <label class="mt-3.5 flex items-center gap-2 text-meta text-[color:var(--text-secondary)] cursor-pointer">
          <input
            type="checkbox"
            checked={form().images}
            onChange={(e) => patch({ images: e.currentTarget.checked })}
            class="shrink-0 accent-[color:var(--accent-fg)] cursor-pointer pointer-coarse:w-5 pointer-coarse:h-5"
          />
          Takes images
          <Show when={props.model.supportsImages && !form().images}>
            <span class="text-micro text-[color:var(--text-muted)]">(already on)</span>
          </Show>
        </label>

        <label class="mt-2.5 flex items-center gap-2 text-meta text-[color:var(--text-secondary)] cursor-pointer">
          <input
            type="checkbox"
            checked={form().audio}
            onChange={(e) => patch({ audio: e.currentTarget.checked })}
            class="shrink-0 accent-[color:var(--accent-fg)] cursor-pointer pointer-coarse:w-5 pointer-coarse:h-5"
          />
          Takes audio input
          <Show when={props.model.supportsAudio && !form().audio}>
            <span class="text-micro text-[color:var(--text-muted)]">(already on)</span>
          </Show>
        </label>

        <div class="mt-5 space-y-3">
          <p class="text-meta font-medium text-[color:var(--text-secondary)]">Reasoning effort</p>
          <label class="block">
            <span class="block text-micro text-[color:var(--text-muted)] mb-1">Levels</span>
            <input
              type="text"
              value={form().efforts}
              onInput={(e) => patch({ efforts: e.currentTarget.value })}
              placeholder="none, low, medium, high"
              aria-label="Reasoning effort levels, comma separated"
              class={`${fieldClass} w-full font-mono`}
            />
            <span class="mt-1 block text-micro text-[color:var(--text-muted)] leading-snug">
              Comma-separated, lowest first — one of none, on, minimal, low, medium, high, xhigh, max. Blank keeps the catalogue's ladder.
            </span>
          </label>
          <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4 gap-y-3">
            <label class="block">
              <span class="block text-micro text-[color:var(--text-muted)] mb-1">Default level</span>
              <input
                type="text"
                value={form().defaultEffort}
                onInput={(e) => patch({ defaultEffort: e.currentTarget.value })}
                placeholder="medium"
                aria-label="Default reasoning effort level"
                class={`${fieldClass} w-full font-mono`}
              />
            </label>
            <label class="block">
              <span class="block text-micro text-[color:var(--text-muted)] mb-1">Send in field</span>
              <select
                value={form().effortField}
                onChange={(e) => patch({ effortField: e.currentTarget.value })}
                aria-label="Request field the level is sent in"
                class={`${fieldClass} w-full`}
              >
                <For each={EFFORT_FIELDS}>
                  {(f) => <option value={f.value}>{f.label}</option>}
                </For>
              </select>
            </label>
          </div>
        </div>
      </DialogBody>

      {/* ---- Footer ---- */}
      <DialogFooter
        hint={
          <Show when={error()} fallback="Blank keeps the greyed figure.">
            <span>{error()}</span>
          </Show>
        }
        tone={error() ? 'danger' : 'muted'}
      >
        <button type="button" onClick={props.onClose} class="dlg-btn">
          Cancel
        </button>
        <button type="button" onClick={save} disabled={busy()} class="dlg-btn dlg-btn-primary">
          {busy() ? 'Saving…' : 'Save'}
        </button>
      </DialogFooter>
    </DialogShell>
  );
}
