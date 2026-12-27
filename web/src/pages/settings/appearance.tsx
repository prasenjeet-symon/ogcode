import { Show, For, createEffect, createSignal, onCleanup } from 'solid-js';
import { useTheme } from '../../context/theme';
import { type ThemeMode } from '../../api/client';
import { Group, Row, Switch, Spinner, fieldClass, matches, useShell } from './ui';
import type { Hide } from './model-pref';

// ---------------------------------------------------------------------------
// Appearance — theme, accent colour and compact turns. Split out of the old
// General page so the look-and-feel choices sit together under Personal.
// ---------------------------------------------------------------------------

const PALETTE_ICON =
  'M9.53 16.122a3 3 0 00-5.78 1.128 2.25 2.25 0 01-2.4 2.245 4.5 4.5 0 008.4-2.245c0-.399-.078-.78-.22-1.128zm0 0a15.998 15.998 0 003.388-1.62m-5.043-.025a15.994 15.994 0 011.622-3.395m3.42 3.42a15.995 15.995 0 004.764-4.648l3.876-5.814a1.151 1.151 0 00-1.597-1.597L14.146 6.32a15.996 15.996 0 00-4.649 4.763m3.42 3.42a6.776 6.776 0 00-3.42-3.42';

// Defaults, matching session.SearchConfig in Go.
const DEFAULTS = { primaryColor: '#000000' };

const PRESETS = [
  { label: 'Black', hex: '#000000' },
  { label: 'Orange', hex: '#ff5e1f' },
  { label: 'Violet', hex: '#5e6ad2' },
  { label: 'Blue', hex: '#3b82f6' },
  { label: 'Indigo', hex: '#6366f1' },
  { label: 'Purple', hex: '#8b5cf6' },
  { label: 'Rose', hex: '#f43f5e' },
  { label: 'Amber', hex: '#f59e0b' },
  { label: 'Emerald', hex: '#10b981' },
  { label: 'Cyan', hex: '#06b6d4' },
  { label: 'Pink', hex: '#ec4899' },
];

// The three-way appearance control. Machine-wide, stored on the server.
const MODES: { value: ThemeMode; label: string; icon: string }[] = [
  {
    value: 'light',
    label: 'Light',
    icon: 'M12 3v2.25m6.364.386l-1.591 1.591M21 12h-2.25m-.386 6.364l-1.591-1.591M12 18.75V21m-4.773-4.227l-1.591 1.591M5.25 12H3m4.227-4.773L5.636 5.636M15.75 12a3.75 3.75 0 11-7.5 0 3.75 3.75 0 017.5 0z',
  },
  {
    value: 'dark',
    label: 'Dark',
    icon: 'M21.752 15.002A9.718 9.718 0 0118 15.75c-5.385 0-9.75-4.365-9.75-9.75 0-1.33.266-2.597.748-3.752A9.753 9.753 0 003 11.25C3 16.635 7.365 21 12.75 21a9.753 9.753 0 009.002-5.998z',
  },
  {
    value: 'system',
    label: 'System',
    icon: 'M9 17.25v1.007a3 3 0 01-.879 2.122L7.5 21h9l-.621-.621A3 3 0 0115 18.257V17.25m6-12V15a2.25 2.25 0 01-2.25 2.25H5.25A2.25 2.25 0 013 15V5.25m18 0A2.25 2.25 0 0018.75 3H5.25A2.25 2.25 0 003 5.25m18 0V12a2.25 2.25 0 01-2.25 2.25H5.25A2.25 2.25 0 013 12V5.25',
  },
];

export default function AppearanceSettings() {
  const shell = useShell();

  createEffect(() => shell.report({ noun: 'settings' }));

  /** A row shows when the query appears anywhere a reader would look for it. */
  const hide: Hide = (...text) => !matches(shell.query(), ...text);

  return (
    <>
      <ThemeGroup hide={hide} />
      <AccentGroup hide={hide} />
    </>
  );
}

function ThemeGroup(props: { hide: Hide }) {
  const themeCtx = useTheme();
  const [modeError, setModeError] = createSignal('');
  const [compactError, setCompactError] = createSignal('');
  const [savingCompact, setSavingCompact] = createSignal(false);

  const selectMode = async (m: ThemeMode) => {
    if (themeCtx.mode() === m) return;
    setModeError('');
    try {
      await themeCtx.setMode(m);
    } catch {
      setModeError('Could not save the theme.');
    }
  };

  const saveCompact = async (on: boolean) => {
    setCompactError('');
    setSavingCompact(true);
    try {
      await themeCtx.setCompactTurns(on);
    } catch {
      setCompactError('Could not save the setting.');
    } finally {
      setSavingCompact(false);
    }
  };

  return (
    <Group id="theme" title="Theme" icon={PALETTE_ICON}>
      <Row
        stackOnMobile
        label="Theme"
        helper="Follows your operating system, or pin light or dark. Saved for the whole machine."
        hidden={props.hide('Theme', 'light dark mode system appearance colour scheme')}
      >
        <div
          role="radiogroup"
          aria-label="Theme mode"
          class="inline-flex items-center gap-0.5 rounded-[5px] border border-border p-0.5"
        >
          <For each={MODES}>
            {(m) => {
              const active = () => themeCtx.mode() === m.value;
              return (
                <button
                  type="button"
                  role="radio"
                  aria-checked={active()}
                  onClick={() => selectMode(m.value)}
                  class="inline-flex items-center gap-1.5 rounded-[4px] px-2.5 py-1.5 text-meta font-medium transition-colors"
                  style={{
                    background: active() ? 'var(--accent)' : 'transparent',
                    // A black fill needs its --accent-edge ring to read
                    // against the dark track (see styles/index.css).
                    'box-shadow': active() ? 'inset 0 0 0 1px var(--accent-edge)' : 'none',
                    color: active() ? 'var(--on-primary)' : 'var(--text-secondary)',
                  }}
                >
                  <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
                    <path stroke-linecap="round" stroke-linejoin="round" d={m.icon} />
                  </svg>
                  {m.label}
                </button>
              );
            }}
          </For>
        </div>
        <Show when={modeError()}>
          <p class="mt-2 text-meta" style={{ color: 'var(--danger)' }}>{modeError()}</p>
        </Show>
      </Row>

      <Row
        label="Compact turns"
        helper="Collapse a turn's tool calls into one activity line. The plan, the answer, and the files it changed stay; the header plan pill hides, since the plan is already in each turn."
        hidden={props.hide('Compact turns', 'compact turn transcript tool calls activity line collapse')}
      >
        <Switch
          checked={themeCtx.compactTurns()}
          onChange={saveCompact}
          disabled={savingCompact()}
          label="Compact turns"
        />
        <Show when={compactError()}>
          <p class="mt-2 text-meta" style={{ color: 'var(--danger)' }}>{compactError()}</p>
        </Show>
      </Row>
    </Group>
  );
}

function AccentGroup(props: { hide: Hide }) {
  const themeCtx = useTheme();
  const [saving, setSaving] = createSignal(false);
  const [error, setError] = createSignal('');
  const [draft, setDraft] = createSignal<string | null>(null);

  const isValidHex = (s: string) => /^#[0-9a-fA-F]{6}$/.test(s) || /^#[0-9a-fA-F]{3}$/.test(s);
  // The stored form and the colour input's language: expand "#abc" to
  // "#aabbcc" so the swatch and the hex field can never disagree.
  const canonicalHex = (s: string) => {
    const v = s.trim().toLowerCase();
    return /^#[0-9a-f]{3}$/.test(v) ? `#${v[1]}${v[1]}${v[2]}${v[2]}${v[3]}${v[3]}` : v;
  };
  const current = () => draft() ?? themeCtx.primaryColor();

  // Every save takes a ticket, and only the newest may touch the UI when it
  // settles — a slow earlier request must not clear the draft or the spinner
  // under a later one.
  let applySeq = 0;
  // The native colour picker fires `input` continuously while the user drags.
  // Show the value at once, save once the drag settles.
  let colorTimer: number | undefined;
  onCleanup(() => clearTimeout(colorTimer));

  const apply = async (raw: string) => {
    const hex = canonicalHex(raw);
    clearTimeout(colorTimer);
    setError('');
    if (!isValidHex(hex)) {
      // Nothing was saved, so nothing may pose as the current colour: the
      // fields fall back to the colour actually applied.
      setDraft(null);
      setError('Use a six-digit hex colour, for example #000000.');
      return;
    }
    setDraft(hex);
    setSaving(true);
    const seq = ++applySeq;
    try {
      await themeCtx.setPrimaryColor(hex);
      if (seq !== applySeq) return;
      setDraft(null);
      setSaving(false);
    } catch {
      if (seq !== applySeq) return;
      // The save failed; showing the unsaved value as current would lie.
      setDraft(null);
      setError('Could not save the theme.');
      setSaving(false);
    }
  };

  // A debounced picker save that never landed must not overwrite a choice
  // made after it (a preset click inside the debounce window), so every
  // non-picker save cancels the pending timer; apply() above does that, and
  // the ticket check here drops a save a newer choice already superseded.
  const applyPicked = async (hex: string) => {
    const seq = ++applySeq;
    try {
      await themeCtx.setPrimaryColor(hex);
      if (seq !== applySeq) return;
      setDraft(null);
      setSaving(false);
    } catch {
      if (seq !== applySeq) return;
      setDraft(null);
      setError('Could not save the theme.');
      setSaving(false);
    }
  };

  const pickColour = (hex: string) => {
    setDraft(hex);
    setError('');
    clearTimeout(colorTimer);
    setSaving(true);
    colorTimer = window.setTimeout(() => { void applyPicked(hex); }, 150);
  };

  return (
    <Group
      id="accent"
      title="Accent colour"
      icon={PALETTE_ICON}
      description="One colour drives the whole palette — buttons, focus rings, highlights. Light, dark and system-following stay a per-machine choice."
    >
      <Row
        label="Accent colour"
        helper="Pick a colour, type a hex value, or start from a preset. Saved for this project only."
        stacked
        hidden={props.hide('Accent colour', 'theme primary color palette hex')}
      >
        <div class="flex items-center gap-2 flex-wrap">
          <label class="relative w-8 h-8 shrink-0 rounded-[3px] overflow-hidden border border-border cursor-pointer" style={{ background: current() }}>
            <input
              type="color"
              value={current()}
              onInput={(e) => pickColour(e.currentTarget.value)}
              aria-label="Pick an accent colour"
              class="absolute -inset-2 w-[calc(100%+1rem)] h-[calc(100%+1rem)] cursor-pointer bg-transparent appearance-none border-0 p-0"
            />
          </label>
          <input
            type="text"
            value={current()}
            onChange={(e) => apply(e.currentTarget.value)}
            disabled={saving()}
            placeholder={DEFAULTS.primaryColor}
            aria-label="Accent colour hex"
            spellcheck={false}
            class={`${fieldClass} w-[6.75rem] font-mono text-meta`}
          />
          <Show when={saving()}>
            <Spinner class="w-4 h-4 text-[color:var(--text-muted)]" />
          </Show>
          <Show when={current().toLowerCase() !== DEFAULTS.primaryColor}>
            <button
              type="button"
              onClick={() => apply(DEFAULTS.primaryColor)}
              class="text-meta font-medium text-[color:var(--text-tertiary)] hover:text-foreground transition-colors"
            >
              Reset
            </button>
          </Show>
        </div>

        <div class="mt-2 flex items-center gap-1.5 flex-wrap">
          <For each={PRESETS}>
            {(p) => {
              const active = () => current().toLowerCase() === p.hex;
              return (
                <button
                  type="button"
                  onClick={() => apply(p.hex)}
                  title={p.label}
                  aria-label={`Use ${p.label}`}
                  aria-pressed={active()}
                  class="theme-swatch w-6 h-6 rounded-full shrink-0 flex items-center justify-center transition-transform hover:scale-110"
                  style={{
                    // The active swatch paints the derived accent (slightly
                    // clamped from the preset) so the checkmark's label colour,
                    // --on-primary, is the one guaranteed to clear AA on it.
                    background: active() ? 'var(--accent)' : p.hex,
                    'box-shadow': active()
                      ? '0 0 0 2px var(--bg-surface), 0 0 0 4px var(--text-primary)'
                      : 'inset 0 0 0 1px rgba(255,255,255,0.14)',
                  }}
                >
                  <Show when={active()}>
                    <svg class="w-3 h-3 text-primary-foreground" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="3.5">
                      <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
                    </svg>
                  </Show>
                </button>
              );
            }}
          </For>
        </div>

        <Show when={error()}>
          <p class="mt-2 text-meta" style={{ color: 'var(--danger)' }}>{error()}</p>
        </Show>
      </Row>
    </Group>
  );
}
