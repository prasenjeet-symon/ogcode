import { Show, For, createMemo, createSignal, createEffect, onCleanup, onMount, type JSX } from 'solid-js';
import { useServer } from '../../context/server';
import { useSession } from '../../context/session';
import { useTheme } from '../../context/theme';
import { useDocIndex } from '../../context/docindex';
import {
  getBackgroundModel,
  setBackgroundModel,
  getImageModel,
  setImageModel,
  getAudioPrefs,
  setAudioPrefs,
  type AudioEngine,
  type AudioPrefs,
  getProviderConcurrency,
  setProviderConcurrency,
  getProxyConfig,
  setProxyConfig,
  type ThemeMode,
} from '../../api/client';
import {
  Group,
  Row,
  Switch,
  Select,
  Value,
  StatusChip,
  Kbd,
  Spinner,
  CopyButton,
  TextField,
  fieldClass,
  matches,
  useShell,
} from './ui';
import { CatalogueGroup } from './catalogue';

const ICONS = {
  workspace: 'M2.25 12.75V12A2.25 2.25 0 014.5 9.75h15A2.25 2.25 0 0121.75 12v.75m-8.69-6.44l-2.12-2.12a1.5 1.5 0 00-1.061-.44H4.5A2.25 2.25 0 002.25 6v12a2.25 2.25 0 002.25 2.25h15A2.25 2.25 0 0021.75 18V9a2.25 2.25 0 00-2.25-2.25h-5.379a1.5 1.5 0 01-1.06-.44z',
  palette: 'M9.53 16.122a3 3 0 00-5.78 1.128 2.25 2.25 0 01-2.4 2.245 4.5 4.5 0 008.4-2.245c0-.399-.078-.78-.22-1.128zm0 0a15.998 15.998 0 003.388-1.62m-5.043-.025a15.994 15.994 0 011.622-3.395m3.42 3.42a15.995 15.995 0 004.764-4.648l3.876-5.814a1.151 1.151 0 00-1.597-1.597L14.146 6.32a15.996 15.996 0 00-4.649 4.763m3.42 3.42a6.776 6.776 0 00-3.42-3.42',
  keyboard: 'M6.75 3.75h.008v.008H6.75v-.008zM6.75 7.5h.008v.008H6.75V7.5zm0 3.75h.008v.008H6.75v-.008zM10.5 3.75h.008v.008H10.5v-.008zM10.5 7.5h.008v.008H10.5V7.5zm0 3.75h.008v.008H10.5v-.008zM14.25 3.75h.008v.008h-.008v-.008zM14.25 7.5h.008v.008h-.008V7.5zm0 3.75h.008v.008h-.008v-.008zM17.25 3.75h.008v.008h-.008v-.008zM17.25 7.5h.008v.008h-.008V7.5zm0 3.75h.008v.008h-.008v-.008zM4.5 18.75h15a.75.75 0 00.75-.75v-1.5a.75.75 0 00-.75-.75h-15a.75.75 0 00-.75.75v1.5a.75.75 0 00.75.75z',
  hotkey: 'M15.75 15.75V18m-7.5-6.75h.008v.008H8.25v-.008zM12 15.75V18m3.75-3.75V18M4.5 4.5h15a1.5 1.5 0 011.5 1.5v12a1.5 1.5 0 01-1.5 1.5h-15A1.5 1.5 0 013 18V6a1.5 1.5 0 011.5-1.5z',
  index: 'M21 21l-5.197-5.197m0 0A7.5 7.5 0 105.196 5.196a7.5 7.5 0 0010.607 10.607z',
  background: 'M9.813 15.904L9 18.75l-.813-2.846a4.5 4.5 0 00-3.09-3.09L2.25 12l2.846-.813a4.5 4.5 0 003.09-3.09L9 5.25l.813 2.846a4.5 4.5 0 003.09 3.09L15.75 12l-2.846.813a4.5 4.5 0 00-3.09 3.09zM18.259 8.715L18 9.75l-.259-1.035a3.375 3.375 0 00-2.455-2.456L14.25 6l1.036-.259a3.375 3.375 0 002.455-2.456L18 2.25l.259 1.035a3.375 3.375 0 002.456 2.456L21.75 6l-1.035.259a3.375 3.375 0 00-2.456 2.456z',
  provider: 'M7.5 21L3 16.5m0 0L7.5 12M3 16.5h13.5m0-13.5L21 7.5m0 0L16.5 12M21 7.5H7.5',
  audio: 'M9 19V6l8-3v13m-8 0a3 3 0 11-6 0 3 3 0 016 0zm8 0a3 3 0 11-6 0 3 3 0 016 0z',
};

// Defaults, matching session.SearchConfig in Go.
const DEFAULTS = { primaryColor: '#000000' };

export default function GeneralSettings() {
  const server = useServer();
  const shell = useShell();
  const docIndex = useDocIndex();

  createEffect(() => shell.report({ noun: 'settings' }));

  /** A row shows when the query appears anywhere a reader would look for it. */
  const hide = (...text: (string | undefined)[]) => !matches(shell.query(), ...text);

  return (
    <>
      <Group id="workspace" title="Workspace" icon={ICONS.workspace}>
        <Row
          label="Directory"
          helper="Sessions, themes and indexes are scoped to this folder."
          hidden={hide('Directory', 'folder workspace path')}
        >
          <span class="min-w-0 max-w-[11rem] sm:max-w-none"><Value>{shortPath(server.directory())}</Value></span>
          <Show when={server.directory()}>
            <CopyButton text={server.directory()!} label="" />
          </Show>
        </Row>
        <Row label="Git branch" hidden={hide('Git branch', 'repository vcs')}>
          <Show when={server.branch()} fallback={<Value mono={false} tone="muted">Not a git repository</Value>}>
            <Value>{server.branch()}</Value>
          </Show>
        </Row>
        <Row label="Server" helper="This window's link to the ogcode process." hidden={hide('Server connection status')}>
          <Show when={server.connected()} fallback={<StatusChip tone="danger">Disconnected</StatusChip>}>
            <StatusChip tone="ok">Connected</StatusChip>
          </Show>
        </Row>
      </Group>

      <ThemeGroup hide={hide} />

      <BackgroundModelGroup hide={hide} />

      <AudioGroup hide={hide} />

      <ProviderConcurrencyGroup hide={hide} />

      <ProxyGroup hide={hide} />

      <Group id="index" title="Source" icon={ICONS.index}>
        <Row
          label="Index large projects automatically"
          helper={`Projects with more than ${docIndex.consent()?.limit ?? 500} files wait for your say-so before ogcode indexes them automatically. The manual index button always runs.`}
          hidden={hide('Index large projects automatically', 'source index automatic', 'project index automatic', 'consent index')}
        >
          <Switch
            checked={docIndex.consent()?.allowed ?? false}
            onChange={(v) => docIndex.setConsent(v)}
            disabled={docIndex.consent()?.autoIndexEnabled === false}
            label="Index large projects automatically"
          />
        </Row>
      </Group>


      <CatalogueGroup hide={hide} />

      <Group
        id="hotkeys"
        title="Model hotkeys"
        icon={ICONS.hotkey}
        description="Pin a model to a numbered slot and switch to it from anywhere in the app."
      >
        <HotkeyRows hide={hide} />
      </Group>

      <Group id="keyboard" title="Keyboard shortcuts" icon={ICONS.keyboard}>
        <For each={SHORTCUTS}>
          {(s) => (
            <Row label={s.action} hidden={hide(s.action, s.keys.join(' '), 'shortcut keyboard')}>
              <span class="flex items-center gap-1 flex-wrap justify-end">
                <For each={s.keys}>
                  {(k, i) => (
                    <>
                      <Show when={i() > 0}>
                        <span class="text-micro text-[color:var(--text-muted)]">+</span>
                      </Show>
                      <Kbd>{k}</Kbd>
                    </>
                  )}
                </For>
              </span>
            </Row>
          )}
        </For>
      </Group>
    </>
  );
}

const SHORTCUTS = [
  { action: 'Send message', keys: ['Enter'] },
  { action: 'Insert newline', keys: ['Shift', 'Enter'] },
  { action: 'Start new session', keys: ['⌘', 'N'] },
  { action: 'Switch to pinned model slot', keys: ['Alt', '1–4'] },
];

/** Absolute paths are long and their tail is the informative half. */
function shortPath(dir: string): string {
  if (!dir) return '—';
  const home = dir.match(/^\/(Users|home)\/[^/]+/);
  return home ? `~${dir.slice(home[0].length)}` : dir;
}

type Hide = (...text: (string | undefined)[]) => boolean;

// ---------------------------------------------------------------------------
// Appearance
// ---------------------------------------------------------------------------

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

function ThemeGroup(props: { hide: Hide }) {
  const themeCtx = useTheme();
  const [saving, setSaving] = createSignal(false);
  const [error, setError] = createSignal('');
  const [draft, setDraft] = createSignal<string | null>(null);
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
      id="appearance"
      title="Appearance"
      icon={ICONS.palette}
      description="Choose a light, dark, or system-following interface. One colour drives the whole palette."
    >
      <Row
        stackOnMobile
        label="Theme"
        helper="Follows your operating system, or pin light or dark. Saved for the whole machine."
        hidden={props.hide('Theme', 'light dark mode system appearance colour scheme')}
      >
        <div
          role="radiogroup"
          aria-label="Theme mode"
          class="inline-flex items-center gap-0.5 rounded-[5px] border border-[color:var(--border-default)] p-0.5"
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

      <Row
        label="Accent colour"
        helper="Pick a colour, type a hex value, or start from a preset. Saved for this project only."
        stacked
        hidden={props.hide('Accent colour', 'theme primary color palette hex')}
      >
        <div class="flex items-center gap-2 flex-wrap">
          <label class="relative w-8 h-8 shrink-0 rounded-[3px] overflow-hidden border border-[color:var(--border-default)] cursor-pointer" style={{ background: current() }}>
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
              class="text-meta font-medium text-[color:var(--text-tertiary)] hover:text-[color:var(--text-primary)] transition-colors"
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
                    <svg class="w-3 h-3 text-[color:var(--on-primary)]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="3.5">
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

// ---------------------------------------------------------------------------
// Background tasks model — machine-wide override for behind-the-scenes LLM calls.
// ---------------------------------------------------------------------------

function encodeModelKey(providerId: string, modelId: string): string {
  if (!modelId) return '';
  return `${providerId}\t${modelId}`;
}

function decodeModelKey(key: string): { providerId: string; model: string } {
  if (!key) return { providerId: '', model: '' };
  const idx = key.indexOf('\t');
  if (idx === -1) return { providerId: '', model: key };
  return {
    providerId: key.slice(0, idx),
    model: key.slice(idx + 1),
  };
}

/**
 * The display identity of one model in the preference selects: always
 * "<name> · <providerId>" so the same model id served by two endpoints
 * (or a raw-id name that IS the id) stays tellable apart at a glance.
 * The provider suffix is omitted only when there is no provider to show.
 */
function modelOptionLabel(m: { name: string; providerId?: string }): string {
  const name = m.name?.trim() || '';
  const provider = m.providerId?.trim() || '';
  if (name && provider) return `${name} · ${provider}`;
  return name || provider;
}

/**
 * A spelling-insensitive identity for a model row: what a reader would
 * call "the same model". Display names differ cosmetically across
 * providers ("Muse Ember 1.0" vs "muse-ember-1.0", "Gemini 4 Argon" vs
 * "models/gemini-4-argon"), and gateway listings often publish no display
 * name at all so `name` IS the raw id. Folding separators, case, spacing
 * and punctuation to one space — and stripping a leading org/channel
 * prefix segment ("models/", "anthropic/") — makes those spellings
 * collide, which is exactly the duplicate the picker must disambiguate.
 */
function normalizedModelName(m: { name: string; id: string }): string {
  const fold = (s: string) =>
    s
      .toLowerCase()
      .replace(/[_\-./:]+/g, ' ')
      .replace(/\s+/g, ' ')
      .trim();
  const fromName = fold(m.name ?? '');
  const fromId = fold(m.id ?? '');
  // Prefer the display name; fall back to the id when the name is empty
  // or is itself just the id with different separators/case (the fold
  // already makes those equal, so this only matters for org prefixes,
  // which the id carries and the display name usually does not).
  const stripOrg = (s: string) =>
    s
      .replace(/^(models|anthropic|openai|google)\s+/, '')
      // The OGX house prefix (ids are `ogx-` + the model name): without
      // this, ogx-muse-ember-1.0 never collides with muse-ember-1.0.
      .replace(/^ogx\s+/, '');
  const nameKey = fromName ? stripOrg(fromName) : '';
  const idKey = fromId ? stripOrg(fromId) : '';
  if (nameKey && idKey && nameKey !== idKey) {
    // Display name and id genuinely differ (e.g. "Amazon Ergo" vs
    // "ogx-ergo"): identity must match BOTH spellings, so key on the
    // pair — two rows collide only if both folds collide.
    return `${nameKey}\t${idKey}`;
  }
  return nameKey || idKey;
}

// Keyword phrases each row matches in the settings search, passed one phrase
// per `matches` field so a multi-word query like "scanned pages" still matches
// the phrase it names while single words match individually.
const BACKGROUND_KEYWORDS = [
  'Background tasks',
  'Background model',
  'behind the scenes llm model',
  'auxiliary',
  'utility',
  'subagent',
  'title',
  'compaction',
  'memory',
  'summary',
  'indexing',
];

const IMAGE_KEYWORDS = [
  'Background tasks',
  'Image analysis model',
  'analyze image tool',
  'screenshots',
  'scanned pages',
  'vision',
];

/** The one model-preference row, shared by the background-model and
 *  image-analysis selects: the same control wired to different endpoints.
 *
 *  `visionOnly` narrows the offer to enabled models that can actually see
 *  images — the image-analysis tool needs a model that can. */
function ModelPrefRow(props: {
  /** Where the stored preference comes from. */
  load: () => Promise<{ model: string; providerId: string }>;
  /** Where an edit is persisted; resolves to the stored value to show. */
  save: (pref: { model: string; providerId: string }) => Promise<{ model: string; providerId: string }>;
  visionOnly?: boolean;
  /** Narrows the offer to enabled models that take native audio input. */
  audioOnly?: boolean;
  /** Narrows the offer to dedicated speech-to-text ids (not chat models). */
  transcriptionOnly?: boolean;
  /** Label for the empty (auto) option; defaults to inheriting the session. */
  neutralLabel?: string;
  label: string;
  helper: string;
  ariaLabel: string;
  /** What a failed save reports when the thrown error carries no message. */
  errorLabel: string;
  keywords: readonly string[];
  hide: Hide;
}) {
  const session = useSession();
  const [model, setModel] = createSignal('');
  const [providerId, setProviderId] = createSignal('');
  const [saving, setSaving] = createSignal(false);
  const [error, setError] = createSignal<string | null>(null);

  onMount(() => {
    props
      .load()
      .then((pref) => {
        setModel(pref.model || '');
        setProviderId(pref.providerId || '');
      })
      .catch(() => {
        // Leave default ("Inherit from active session") on initial load failure.
      });
  });

  const enabledModels = createMemo(() =>
    session
      .models()
      .filter(
        (m) =>
          m.enabled &&
          (!props.visionOnly || m.supportsImages) &&
          (!props.audioOnly || m.supportsAudio) &&
          (!props.transcriptionOnly || m.transcription) &&
          (props.transcriptionOnly || !m.transcription),
      )
      .sort((a, b) => normalizedModelName(a).localeCompare(normalizedModelName(b)) || a.name.localeCompare(b.name)),
  );

  // Duplicate identities (normalized name+id fold) across providers.
  // Kept for the search `hide` helper and future disambiguation; the
  // option labels themselves always carry the provider (see
  // modelOptionLabel), so duplicates are tellable apart regardless.
  const duplicateNames = createMemo(() => {
    const counts = new Map<string, number>();
    for (const m of enabledModels()) {
      const key = normalizedModelName(m);
      counts.set(key, (counts.get(key) ?? 0) + 1);
    }
    return counts;
  });
  void duplicateNames;

  const selectedKey = createMemo(() => {
    const m = model();
    if (!m) return '';
    const p = providerId();
    const list = enabledModels();
    const exact = list.find((item) => item.id === m && (!p || item.providerId === p));
    if (exact) return encodeModelKey(exact.providerId, exact.id);
    return encodeModelKey(p, m);
  });

  const options = createMemo(() => {
    const list = enabledModels();
    const items = [
      { value: '', label: props.neutralLabel ?? 'Inherit from active session' },
      ...list.map((m) => ({
        value: encodeModelKey(m.providerId, m.id),
        label: modelOptionLabel(m),
      })),
    ];
    const currentKey = selectedKey();
    if (currentKey && !items.some((item) => item.value === currentKey)) {
      const known = session.models().find((item) => item.id === model() && (!providerId() || item.providerId === providerId()));
      items.push({
        value: currentKey,
        label: known ? modelOptionLabel(known) : modelOptionLabel({ name: model(), providerId: providerId() }),
      });
    }
    return items;
  });

  const selectedLabel = createMemo(() => {
    const m = model();
    if (!m) return props.neutralLabel ?? 'Inherit from active session';
    const known = session.models().find((item) => item.id === m && (!providerId() || item.providerId === providerId()));
    return known ? modelOptionLabel(known) : modelOptionLabel({ name: m, providerId: providerId() });
  });

  const apply = async (nextKey: string) => {
    const prevModel = model();
    const prevProvider = providerId();
    const next = decodeModelKey(nextKey);
    setModel(next.model);
    setProviderId(next.providerId);
    setSaving(true);
    setError(null);
    try {
      const saved = await props.save({
        model: next.model,
        providerId: next.providerId,
      });
      setModel(saved.model || '');
      setProviderId(saved.providerId || '');
    } catch (e: any) {
      setModel(prevModel);
      setProviderId(prevProvider);
      setError(e?.message || `Failed to save ${props.errorLabel}`);
    } finally {
      setSaving(false);
    }
  };

  return (
    <Row
      stackOnMobile
      label={props.label}
      helper={props.helper}
      hidden={props.hide(...props.keywords, selectedLabel())}
    >
      <div class="flex items-center gap-2 min-w-0 max-sm:w-full">
        <Show when={saving()}>
          <Spinner class="w-4 h-4 text-[color:var(--text-muted)]" />
        </Show>
        <Select
          grow
          value={selectedKey()}
          options={options()}
          ariaLabel={props.ariaLabel}
          disabled={saving()}
          onChange={(val) => apply(val)}
        />
      </div>
      <Show when={error()}>
        <p class="mt-2 text-meta" style={{ color: 'var(--danger)' }}>{error()}</p>
      </Show>
    </Row>
  );
}

// The Audio section's shared state. The engine mode and both pickers save
// together through the one /audio-prefs endpoint, so the group's rows read
// and write through this holder rather than each fetching on its own: the
// mode row loads once, and the model rows' load/save shapers below project
// one field of the held prefs. A rejected save persists nothing server-side
// (the route validates all three together), and the row rolls back to the
// held value.
let audioPrefsCache: AudioPrefs | null = null;
let audioPrefsInflight: Promise<AudioPrefs> | null = null;

function loadAudioPrefs(): Promise<AudioPrefs> {
  if (!audioPrefsInflight) {
    audioPrefsInflight = getAudioPrefs()
      .then((p) => {
        audioPrefsCache = p;
        return p;
      })
      .finally(() => {
        audioPrefsInflight = null;
      });
  }
  return audioPrefsInflight;
}

async function saveAudioPrefs(patch: Partial<AudioPrefs>): Promise<AudioPrefs> {
  const base: AudioPrefs =
    audioPrefsCache ??
    (await loadAudioPrefs().catch(() => ({
      engine: 'auto' as AudioEngine,
      audioModel: '',
      audioProvider: '',
      transcriptionModel: '',
      transcriptionProvider: '',
    })));
  const saved = await setAudioPrefs({ ...base, ...patch });
  audioPrefsCache = saved;
  return saved;
}

function BackgroundModelGroup(props: { hide: Hide }) {
  return (
    <Group id="background-tasks" title="Background tasks" icon={ICONS.background}>
      <ModelPrefRow
        hide={props.hide}
        load={getBackgroundModel}
        save={setBackgroundModel}
        label="Background model"
        helper="Choose a dedicated model for behind-the-scenes tasks, or inherit the active session's model."
        ariaLabel="Model for background tasks"
        errorLabel="background model"
        keywords={BACKGROUND_KEYWORDS}
      />

      <ImageModelRow hide={props.hide} />
    </Group>
  );
}

// ---------------------------------------------------------------------------
// Image analysis — the machine-wide model the analyze_image tool runs on.
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// Audio — which model hears recordings for the analyze_audio tool: a native
// audio-input model, a dedicated speech-to-text model, or auto (native
// first, transcription for files too long for one native request).
// ---------------------------------------------------------------------------

const AUDIO_KEYWORDS = [
  'Audio',
  'analyze audio tool',
  'transcribe',
  'speech to text',
  'voice notes',
  'meetings',
];

const AUDIO_ENGINES: { value: AudioEngine; title: string; body: string }[] = [
  {
    value: 'auto',
    title: 'Auto',
    body: 'Prefers the audio model; long recordings fall back to transcription.',
  },
  {
    value: 'native',
    title: 'Native audio model',
    body: 'Hears the recording itself — words, tone and non-speech sound.',
  },
  {
    value: 'transcribe',
    title: 'Speech-to-text model',
    body: 'A dedicated transcription model returns a timestamped transcript.',
  },
];

function AudioGroup(props: { hide: Hide }) {
  const [engine, setEngine] = createSignal<AudioEngine>('auto');
  const [saving, setSaving] = createSignal(false);
  const [error, setError] = createSignal<string | null>(null);

  onMount(() => {
    loadAudioPrefs()
      .then((p) => setEngine(p.engine))
      .catch(() => {
        // Leave the auto default on initial load failure.
      });
  });

  const apply = async (next: AudioEngine) => {
    const prev = engine();
    setEngine(next);
    setSaving(true);
    setError(null);
    try {
      const saved = await saveAudioPrefs({ engine: next });
      setEngine(saved.engine);
    } catch (e: any) {
      setEngine(prev);
      setError(e?.message || 'Failed to save audio engine');
    } finally {
      setSaving(false);
    }
  };

  const engineCard = (e: { value: AudioEngine; title: string; body: string }) => {
    const on = () => engine() === e.value;
    return (
      <button
        type="button"
        aria-pressed={on()}
        disabled={saving()}
        onClick={() => apply(e.value)}
        class={`min-w-0 flex-1 rounded-lg border p-3 text-left transition-colors ${
          on()
            ? 'border-[color:var(--accent-fg)] bg-[color-mix(in_srgb,var(--accent-fg)_8%,transparent)]'
            : 'border-[color:var(--border-default)] hover:border-[color:var(--border-strong)]'
        }`}
      >
        <span class="flex items-center gap-2">
          <span
            class={`w-2 h-2 rounded-full shrink-0 ${on() ? 'bg-[color:var(--accent-fg)]' : 'bg-[color:var(--border-strong)]'}`}
          />
          <span class="text-ui font-medium text-[color:var(--text-primary)]">{e.title}</span>
        </span>
        <span class="mt-1 block text-meta leading-[1.5] text-[color:var(--text-tertiary)]">{e.body}</span>
      </button>
    );
  };

  return (
    <Group id="audio" title="Audio" icon={ICONS.audio}>
      <Row
        stacked
        label="Audio engine"
        helper="Which model hears a recording when analyze_audio runs. Auto prefers the audio model and falls back to transcription for recordings too long for one native request."
        hidden={props.hide(...AUDIO_KEYWORDS, 'Audio engine')}
      >
        <div class="flex flex-col gap-2.5 w-full">
          <div class="flex flex-wrap gap-2.5" role="radiogroup" aria-label="Audio engine">
            <For each={AUDIO_ENGINES}>{(e) => engineCard(e)}</For>
          </div>
          <Show when={error()}>
            <p class="text-meta" style={{ color: 'var(--danger)' }}>{error()}</p>
          </Show>
        </div>
      </Row>

      <ModelPrefRow
        hide={props.hide}
        load={async () => {
          const p = await loadAudioPrefs();
          return { model: p.audioModel, providerId: p.audioProvider };
        }}
        save={async (pref) => {
          const saved = await saveAudioPrefs({
            audioModel: pref.model,
            audioProvider: pref.providerId,
          });
          return { model: saved.audioModel, providerId: saved.audioProvider };
        }}
        audioOnly
        neutralLabel="Auto"
        label="Audio model"
        helper="A model that takes audio natively and hears the recording itself. Auto uses the active session's model when it takes audio, else the first audio model a provider serves."
        ariaLabel="Model for native audio analysis"
        errorLabel="audio model"
        keywords={AUDIO_KEYWORDS}
      />

      <ModelPrefRow
        hide={props.hide}
        load={async () => {
          const p = await loadAudioPrefs();
          return { model: p.transcriptionModel, providerId: p.transcriptionProvider };
        }}
        save={async (pref) => {
          const saved = await saveAudioPrefs({
            transcriptionModel: pref.model,
            transcriptionProvider: pref.providerId,
          });
          return { model: saved.transcriptionModel, providerId: saved.transcriptionProvider };
        }}
        transcriptionOnly
        neutralLabel="Auto"
        label="Transcription model"
        helper="A dedicated speech-to-text model. Used for meetings and recordings too long for the audio model, or when you pick Speech-to-text above."
        ariaLabel="Model for audio transcription"
        errorLabel="transcription model"
        keywords={AUDIO_KEYWORDS}
      />
    </Group>
  );
}

function ImageModelRow(props: { hide: Hide }) {
  return (
    <ModelPrefRow
      hide={props.hide}
      load={getImageModel}
      save={setImageModel}
      visionOnly
      label="Image analysis model"
      helper="Model the image-analysis tool uses for screenshots and scanned pages. Inherit runs it on the active session's model, which itself must be able to see images."
      ariaLabel="Model for image analysis"
      errorLabel="image analysis model"
      keywords={IMAGE_KEYWORDS}
    />
  );
}

// ---------------------------------------------------------------------------
// Provider concurrency — the process-wide cap on in-flight LLM requests.
// ---------------------------------------------------------------------------

const PROVIDER_KEYWORDS = [
  'Provider requests',
  'Concurrent provider requests',
  'concurrency budget',
  'parallel requests',
  'rate limit',
  'throttle',
];

/** The ceiling applies to the whole ogcode process: every session, teammate
 *  and the background index draw from the same budget. It is stored in the
 *  machine-wide config, so one setting covers every project, and the
 *  OGCODE_PROVIDER_MAX_CONCURRENT environment variable overrides it. */
function ProviderConcurrencyGroup(props: { hide: Hide }) {
  const [value, setValue] = createSignal('');
  const [saved, setSaved] = createSignal(0);
  const [min, setMin] = createSignal(2);
  const [defaultValue, setDefaultValue] = createSignal(8);
  const [envSet, setEnvSet] = createSignal(false);
  const [saving, setSaving] = createSignal(false);
  const [error, setError] = createSignal<string | null>(null);

  const apply = (state: { value: number; envSet: boolean; min: number; defaultValue: number }) => {
    setSaved(state.value);
    setValue(String(state.value));
    setMin(state.min);
    setDefaultValue(state.defaultValue);
    setEnvSet(state.envSet);
  };

  onMount(() => {
    getProviderConcurrency()
      .then(apply)
      .catch(() => {
        // Leave the default in place on a failed initial load.
      });
  });

  const save = async () => {
    if (saving() || envSet()) return;
    const next = Number.parseInt(value().trim(), 10);
    if (!Number.isFinite(next) || next < min()) {
      setError(`Use a whole number of at least ${min()}.`);
      return;
    }
    if (next === saved()) return;
    setSaving(true);
    setError(null);
    try {
      apply(await setProviderConcurrency(next));
    } catch (e: any) {
      setValue(String(saved()));
      setError(e?.message || 'Failed to save concurrent provider requests');
    } finally {
      setSaving(false);
    }
  };

  return (
    <Group id="provider" title="Provider requests" icon={ICONS.provider}>
      <Row
        stackOnMobile
        label="Concurrent provider requests"
        helper={`The most LLM requests ogcode sends at once. Every session, teammate and the background index share this budget. Defaults to ${defaultValue()}.`}
        hidden={props.hide(...PROVIDER_KEYWORDS)}
      >
        <div class="flex items-center gap-2 min-w-0 max-sm:w-full">
          <Show when={saving()}>
            <Spinner class="w-4 h-4 text-[color:var(--text-muted)]" />
          </Show>
          <TextField
            grow
            value={value()}
            onInput={setValue}
            onEnter={save}
            onBlur={save}
            width="w-20"
            disabled={saving() || envSet()}
            ariaLabel="Concurrent provider requests"
          />
        </div>
        <Show when={envSet()}>
          <p class="mt-2 text-meta text-[color:var(--text-muted)]">
            Set by <span class="font-mono">OGCODE_PROVIDER_MAX_CONCURRENT</span>, which overrides this setting.
          </p>
        </Show>
        <Show when={error()}>
          <p class="mt-2 text-meta" style={{ color: 'var(--danger)' }}>{error()}</p>
        </Show>
      </Row>
    </Group>
  );
}

// ---------------------------------------------------------------------------
// Model hotkeys — one row per slot, each a plain dropdown.
// ---------------------------------------------------------------------------

function HotkeyRows(props: { hide: Hide }) {
  const session = useSession();

  const options = createMemo(() => [
    { value: '', label: 'None' },
    ...session
      .models()
      .filter((m) => m.enabled)
      .sort((a, b) => a.name.localeCompare(b.name))
      .map((m) => ({ value: m.id, label: m.name })),
  ]);

  const nameOf = (id: string | null) => session.models().find((m) => m.id === id)?.name ?? '';

  return (
    <For each={session.modelSlots()}>
      {(modelId, index) => (
        <Row
          stackOnMobile
          label={
            <span class="flex items-center gap-1.5">
              <Kbd>Alt</Kbd>
              <span class="text-micro text-[color:var(--text-muted)]">+</span>
              <Kbd>{index() + 1}</Kbd>
            </span>
          }
          hidden={props.hide(`Alt ${index() + 1}`, 'hotkey model slot switch', nameOf(modelId))}
        >
          <Select
            grow
            value={modelId || ''}
            options={options()}
            ariaLabel={`Model for Alt+${index() + 1}`}
            onChange={(id) => session.setModelSlot(index(), id || null)}
          />
        </Row>
      )}
    </For>
  );
}

// ---------------------------------------------------------------------------
// Outbound proxy — how this process reaches providers, gateways and search.
// ---------------------------------------------------------------------------

const PROXY_KEYWORDS = [
  'Proxy',
  'Outbound proxy',
  'HTTP proxy',
  'HTTPS proxy',
  'SOCKS5 proxy',
  'ALL_PROXY',
  'region',
  'country',
  'tunnel',
  'privoxy',
  'ssh',
  'only these hosts',
  'only proxy',
];

/** Everything ogcode sends — model providers, the OGX/OpenCode gateways,
 *  web search — leaves through one resolver (internal/proxy). This row is
 *  that resolver's stored setting: one URL covers every scheme, a local
 *  tunnel does the rest, and the running process reroutes on save. The
 *  environment (HTTP_PROXY/HTTPS_PROXY/ALL_PROXY) still wins when set,
 *  and loopback is never proxied either way. */
function ProxyGroup(props: { hide: Hide }) {
  const [all, setAll] = createSignal('');
  const [noProxy, setNoProxy] = createSignal('');
  const [onlyProxy, setOnlyProxy] = createSignal('');
  const [savedAll, setSavedAll] = createSignal('');
  const [savedNoProxy, setSavedNoProxy] = createSignal('');
  const [savedOnlyProxy, setSavedOnlyProxy] = createSignal('');
  const [envSet, setEnvSet] = createSignal(false);
  const [saving, setSaving] = createSignal(false);
  const [error, setError] = createSignal<string | null>(null);

  const apply = (state: { all: string; noProxy: string; onlyProxy?: string; envSet: boolean }) => {
    setSavedAll(state.all);
    setAll(state.all);
    setSavedNoProxy(state.noProxy);
    setNoProxy(state.noProxy);
    setSavedOnlyProxy(state.onlyProxy ?? '');
    setOnlyProxy(state.onlyProxy ?? '');
    setEnvSet(state.envSet);
  };

  onMount(() => {
    getProxyConfig()
      .then(apply)
      .catch(() => {
        // Leave the fields empty on a failed initial load.
      });
  });

  const save = async () => {
    if (saving()) return;
    const nextAll = all().trim();
    const nextNoProxy = noProxy().trim();
    const nextOnlyProxy = onlyProxy().trim();
    if (nextAll === savedAll() && nextNoProxy === savedNoProxy() && nextOnlyProxy === savedOnlyProxy()) return;
    setSaving(true);
    setError(null);
    try {
      const state = await setProxyConfig({
        http: '',
        https: '',
        all: nextAll,
        noProxy: nextNoProxy,
        onlyProxy: nextOnlyProxy,
      });
      apply(state);
    } catch (e: any) {
      setAll(savedAll());
      setNoProxy(savedNoProxy());
      setOnlyProxy(savedOnlyProxy());
      setError(e?.message || 'Failed to save proxy settings');
    } finally {
      setSaving(false);
    }
  };

  return (
    <Group id="proxy" title="Proxy" icon={ICONS.provider}>
      <Row
        stackOnMobile
        label="Route everything through a proxy"
        helper="One proxy for every provider, gateway and search request — for example socks5://127.0.0.1:1089 (ssh -D) or http://127.0.0.1:8118 (privoxy). Leave empty to connect directly. Applies immediately, no restart."
        hidden={props.hide(...PROXY_KEYWORDS)}
      >
        <div class="flex items-center gap-2 min-w-0 max-sm:w-full">
          <Show when={saving()}>
            <Spinner class="w-4 h-4 text-[color:var(--text-muted)]" />
          </Show>
          <TextField
            grow
            value={all()}
            onInput={setAll}
            onEnter={save}
            onBlur={save}
            disabled={saving()}
            ariaLabel="Proxy URL"
            placeholder="socks5://127.0.0.1:1089"
          />
        </div>
        <Show when={envSet()}>
          <p class="mt-2 text-meta text-[color:var(--text-muted)]">
            The environment (<span class="font-mono">HTTP_PROXY</span> /{' '}
            <span class="font-mono">HTTPS_PROXY</span> / <span class="font-mono">ALL_PROXY</span>) overrides
            this setting while it is set.
          </p>
        </Show>
        <Show when={error()}>
          <p class="mt-2 text-meta" style={{ color: 'var(--danger)' }}>{error()}</p>
        </Show>
      </Row>
      <Row
        stackOnMobile
        label="Never proxy these hosts"
        helper="Comma-separated hosts that always connect directly. Loopback (localhost, 127.*) is always direct; add a local model or internal host here."
        hidden={props.hide(...PROXY_KEYWORDS)}
      >
        <div class="flex items-center gap-2 min-w-0 max-sm:w-full">
          <TextField
            grow
            value={noProxy()}
            onInput={setNoProxy}
            onEnter={save}
            onBlur={save}
            disabled={saving()}
            ariaLabel="Hosts that bypass the proxy"
            placeholder="localhost, ollama.local"
          />
        </div>
      </Row>
      <Row
        stackOnMobile
        label="Proxy only these hosts"
        helper="Leave empty to proxy everything above. Otherwise only these hosts use the proxy and everything else connects directly — for example opencode.ai, to tunnel just the opencode-go lane. Loopback stays direct either way; an HTTP_PROXY / HTTPS_PROXY / ALL_PROXY variable in the environment still routes everything."
        hidden={props.hide(...PROXY_KEYWORDS)}
      >
        <div class="flex items-center gap-2 min-w-0 max-sm:w-full">
          <TextField
            grow
            value={onlyProxy()}
            onInput={setOnlyProxy}
            onEnter={save}
            onBlur={save}
            disabled={saving()}
            ariaLabel="Hosts to proxy"
            placeholder="opencode.ai"
          />
        </div>
      </Row>
    </Group>
  );
}
