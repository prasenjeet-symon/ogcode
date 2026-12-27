import { Show, createEffect, createSignal, onMount } from 'solid-js';
import {
  getBackgroundModel,
  setBackgroundModel,
  getImageModel,
  setImageModel,
  getProviderConcurrency,
  setProviderConcurrency,
} from '../../api/client';
import { Group, Row, Spinner, TextField, matches, useShell } from './ui';
import { ModelPrefRow, type Hide } from './model-pref';

// ---------------------------------------------------------------------------
// Defaults — the models that run behind the scenes (background tasks, image
// analysis) and the process-wide request budget. These are the picks that
// apply when nobody chose anything, so they sit together on Agent.
// ---------------------------------------------------------------------------

const BACKGROUND_ICON =
  'M9.813 15.904L9 18.75l-.813-2.846a4.5 4.5 0 00-3.09-3.09L2.25 12l2.846-.813a4.5 4.5 0 003.09-3.09L9 5.25l.813 2.846a4.5 4.5 0 003.09 3.09L15.75 12l-2.846.813a4.5 4.5 0 00-3.09 3.09zM18.259 8.715L18 9.75l-.259-1.035a3.375 3.375 0 00-2.455-2.456L14.25 6l1.036-.259a3.375 3.375 0 002.455-2.456L18 2.25l.259 1.035a3.375 3.375 0 002.456 2.456L21.75 6l-1.035.259a3.375 3.375 0 00-2.456 2.456z';

const PROVIDER_ICON =
  'M7.5 21L3 16.5m0 0L7.5 12M3 16.5h13.5m0-13.5L21 7.5m0 0L16.5 12M21 7.5H7.5';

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

const PROVIDER_KEYWORDS = [
  'Provider requests',
  'Concurrent provider requests',
  'concurrency budget',
  'parallel requests',
  'rate limit',
  'throttle',
];

export default function DefaultsSettings() {
  const shell = useShell();

  createEffect(() => shell.report({ noun: 'settings' }));

  /** A row shows when the query appears anywhere a reader would look for it. */
  const hide: Hide = (...text) => !matches(shell.query(), ...text);

  return (
    <>
      <BackgroundModelGroup hide={hide} />
      <ProviderConcurrencyGroup hide={hide} />
    </>
  );
}

function BackgroundModelGroup(props: { hide: Hide }) {
  return (
    <Group
      id="background-tasks"
      title="Background tasks"
      icon={BACKGROUND_ICON}
      description="The models that run when you are not watching: titles, compaction, memory and the image-analysis tool."
    >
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
    </Group>
  );
}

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
    <Group id="provider" title="Provider requests" icon={PROVIDER_ICON}>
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
