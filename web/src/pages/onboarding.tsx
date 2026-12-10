import { useNavigate } from '@solidjs/router';
import { For, Show, createEffect, createSignal, createMemo, onMount } from 'solid-js';
import { useOnboarding } from '../context/onboarding';
import { useSession } from '../context/session';
import {
  getProviderConfigs,
  setProviderConfig,
  validateProviderConfig,
  type ModelInfo,
  type ProviderConfig,
} from '../api/client';
import { PROVIDER_DEFS, COMPATIBLE_PRESETS, type ProviderDef, type CompatiblePreset } from '../lib/providers';

// Providers that work without an API key (local).
const KEYLESS = new Set(['ollama']);
const OLLAMA_DEFAULT_BASE_URL = 'http://localhost:11434/v1';

const KEY_HINTS: Record<string, string> = {
  anthropic: 'sk-ant-...',
  openai: 'sk-...',
  openrouter: 'sk-or-...',
  ollama: 'Optional — only for secured/remote Ollama',
  'opencode-go': 'Console API key — Go subscription included usage',
  'opencode-zen': 'Console API key — OPENCODE_API_KEY works for both lanes',
};

// isCloudURL mirrors the backend (internal/provider.openai.go isCloudURL) so the
// onboarding wizard can decide whether Ollama is pointing at a remote/cloud
// endpoint that may require an API key, versus a local install that never does.
// An empty base URL is treated as local (defaults to the Ollama localhost URL).
function isCloudURL(baseURL: string): boolean {
  const u = baseURL.trim().toLowerCase();
  if (!u) return false;
  if (u.includes('localhost') || u.includes('127.0.0.1') || u.includes('0.0.0.0')) {
    return false;
  }
  if (u.includes('://10.') || u.includes('://192.168.')) return false;
  for (let i = 16; i <= 31; i++) {
    if (u.includes(`://172.${i}.`)) return false;
  }
  return true;
}

// Onboarding wizard shown on first run when no LLM provider is configured.
// Step 1 pick provider → step 2 enter credentials → step 3 choose default model.
//
// When a local Ollama server is detected as running, a dedicated "ready to go"
// screen is shown instead of the credential steps — the user can pick a model
// and start chatting immediately (zero-config flow).
export default function Onboarding() {
  const onboarding = useOnboarding();
  const session = useSession();
  const navigate = useNavigate();

  // 'ready' is a special step shown when Ollama is detected as running. It
  // skips credentials and goes straight to model selection.
  const [step, setStep] = createSignal<1 | 2 | 3 | 'ready'>(1);
  const [providerId, setProviderId] = createSignal('');
  const [apiKey, setApiKey] = createSignal('');
  const [baseUrl, setBaseUrl] = createSignal('');
  // When the user picks an OpenAI-compatible provider (DeepSeek, Gemini, …) we
  // record the preset so step 2 can show the right base URL + key hint and step
  // 3 can group models under the collection name.
  const [compatPreset, setCompatPreset] = createSignal<CompatiblePreset | null>(null);
  const [saving, setSaving] = createSignal(false);
  const [error, setError] = createSignal('');
  const [selectedModelId, setSelectedModelId] = createSignal('');
  const [modelQuery, setModelQuery] = createSignal('');
  const [testing, setTesting] = createSignal(false);
  const [testResult, setTestResult] = createSignal<'idle' | 'ok' | 'fail'>('idle');
  const [testMessage, setTestMessage] = createSignal('');

  // Credentials already on the server, read once on mount. This wizard can be
  // reopened for a provider that already has a key, and its key field then
  // starts blank — so a blank field must send the "__SET__" sentinel (the one
  // value the server preserves) rather than "", which would erase the key.
  const [stored, setStored] = createSignal<Record<string, ProviderConfig>>({});
  const storedKey = (id: string) => stored()[id]?.apiKey === '__SET__';
  const storedBase = (id: string) => stored()[id]?.baseUrl || '';

  const ollamaStatus = () => onboarding.ollamaStatus();

  // The server may already hold credentials for the provider picked below, so
  // read them now: a blank key field means "keep the stored key", and the base
  // URL starts from what was saved rather than from a blank.
  onMount(async () => {
    const list = await getProviderConfigs().catch(() => [] as ProviderConfig[]);
    const map: Record<string, ProviderConfig> = {};
    for (const c of list) map[c.providerId] = c;
    setStored(map);
  });

  // Ollama detection resolves after the first paint, so this watches the probe
  // rather than reading it once on mount — otherwise a cold load lands on the
  // provider picker and the "ready to go" screen is never offered. It fires at
  // most once, and never after the user has picked a provider.
  let offeredOllama = false;
  createEffect(() => {
    if (offeredOllama) return;
    if (!onboarding.ollamaStatus()?.running) return;
    if (step() !== 1 || providerId()) return;
    offeredOllama = true;
    setProviderId('ollama');
    setBaseUrl(OLLAMA_DEFAULT_BASE_URL);
    setStep('ready');
  });

  const def = createMemo<ProviderDef | undefined>(() =>
    PROVIDER_DEFS.find((p) => p.id === providerId()),
  );
  // A key field is shown for non-keyless providers, and also for Ollama when the
  // base URL points at a remote/cloud endpoint (where a key may be required).
  const showKey = createMemo(() => !KEYLESS.has(providerId()) || isCloudURL(baseUrl()));
  // The key is strictly required only for non-keyless providers. For Ollama
  // (local or cloud) the key remains optional even when the field is shown.
  const keyRequired = createMemo(() => !KEYLESS.has(providerId()));
  const providerModels = createMemo<ModelInfo[]>(() =>
    session.models().filter((m) => m.providerId === providerId()),
  );
  const filteredModels = createMemo<ModelInfo[]>(() => {
    const q = modelQuery().trim().toLowerCase();
    const models = providerModels();
    if (!q) return models;
    return models.filter(
      (m) => m.name.toLowerCase().includes(q) || m.id.toLowerCase().includes(q),
    );
  });

  const resetTest = () => {
    setTestResult('idle');
    setTestMessage('');
  };

  const pickProvider = (id: string) => {
    setProviderId(id);
    setCompatPreset(null);
    setError('');
    setApiKey('');
    setBaseUrl(storedBase(id) || (id === 'ollama' ? OLLAMA_DEFAULT_BASE_URL : ''));
    setModelQuery('');
    resetTest();
    setStep(2);
  };

  // Pick an OpenAI-compatible provider (DeepSeek, Gemini, Groq, …). These are
  // routed through the OpenAI provider with a custom base URL, and their models
  // are grouped in the picker under the collection name.
  const pickCompatible = (preset: CompatiblePreset) => {
    setProviderId('openai');
    setCompatPreset(preset);
    setError('');
    setApiKey('');
    setBaseUrl(preset.baseURL);
    setModelQuery('');
    resetTest();
    setStep(2);
  };

  const testKey = async () => {
    setError('');
    if (keyRequired() && !apiKey().trim()) {
      setError('Please enter your API key first.');
      return;
    }
    setTesting(true);
    resetTest();
    try {
      const res = await validateProviderConfig(providerId(), {
        apiKey: apiKey().trim(),
        baseUrl: baseUrl().trim(),
      });
      if (res.ok) {
        setTestResult('ok');
      } else {
        setTestResult('fail');
        setTestMessage(res.error || 'Connection failed.');
      }
    } catch (e: any) {
      setTestResult('fail');
      setTestMessage(e?.message || 'Connection failed.');
    } finally {
      setTesting(false);
    }
  };

  const saveAndContinue = async () => {
    setError('');
    if (keyRequired() && !apiKey().trim() && !storedKey(providerId())) {
      setError('Please enter your API key.');
      return;
    }
    setSaving(true);
    const typed = apiKey().trim();
    try {
      await setProviderConfig(providerId(), {
        apiKey: typed === '' && storedKey(providerId()) ? '__SET__' : typed,
        baseUrl: baseUrl().trim(),
        maxConcurrent: stored()[providerId()]?.maxConcurrent ?? 0,
      });
    } catch (e: any) {
      setError(e?.message || 'Failed to save provider configuration.');
      setSaving(false);
      return;
    }
    // The credentials are stored now. A failed refresh is a different problem,
    // so it gets its own message rather than "could not save".
    try {
      // Reload, not refresh: refreshModels re-reads the cached catalogue, and
      // the whole point here is to fetch the provider's list with the key that
      // was just saved.
      await session.reloadModels();
    } catch {
      setError(
        'Credentials saved, but ogcode could not refresh the model list. Check that the server is running, then press Continue again.',
      );
      setSaving(false);
      return;
    }
    setSaving(false);
    const models = providerModels();
    if (models.length === 0) {
      setError(
        'Saved, but no models were found for this provider. Double-check your API key or base URL.',
      );
      return;
    }
    const preferred =
      models.find((m) => m.default && m.enabled) ||
      models.find((m) => m.enabled) ||
      models[0];
    setSelectedModelId(preferred.id);
    setStep(3);
  };

  // Ollama is already running and registered server-side — no credentials to
  // save. Refresh the model list (which fetches pulled models from Ollama) and
  // go straight to model selection.
  const goReadyToModels = async () => {
    setError('');
    setSaving(true);
    try {
      // Reload so the endpoint is actually asked for its models; refreshModels
      // would only re-read the cached catalogue.
      await session.reloadModels();
      const models = providerModels();
      if (models.length === 0) {
        setError('Ollama is running, but no models are pulled. Run `ollama pull <model>` first, then refresh.');
        setSaving(false);
        return;
      }
      const preferred =
        models.find((m) => m.default && m.enabled) ||
        models.find((m) => m.enabled) ||
        models[0];
      setSelectedModelId(preferred.id);
      setStep(3);
    } catch (e: any) {
      setError(e?.message || 'Failed to load Ollama models.');
    } finally {
      setSaving(false);
    }
  };

  const finish = async () => {
    const modelId = selectedModelId();
    if (!modelId) {
      setError('Please choose a model.');
      return;
    }
    // Make sure the chosen model is enabled so it shows up in the model picker.
    const model = providerModels().find((m) => m.id === modelId);
    if (model && !model.enabled) {
      try {
        await session.toggleModel(model, true);
      } catch {
        /* non-fatal */
      }
    }
    session.selectModel(modelId, model?.providerId); // persists as the default (localStorage)
    await onboarding.refresh(); // clears needs-onboarding so the gate won't bounce
    navigate('/', { replace: true });
  };

  const skip = () => {
    onboarding.dismiss();
    navigate('/', { replace: true });
  };

  const back = () => {
    // A save in flight owns the step: leaving now would let its promise land on
    // the step the user just left.
    if (saving()) return;
    setError('');
    setStep((s) => {
      if (s === 3 || s === 'ready') return 2;
      if (s === 2) {
        setCompatPreset(null);
        return 1;
      }
      return s;
    });
  };

  return (
    <div class="flex h-dvh w-full items-center justify-center bg-[color:var(--bg-base)] px-4 py-6 overflow-y-auto"
         style={{ 'padding-top': 'max(1.5rem, env(safe-area-inset-top))', 'padding-bottom': 'max(1.5rem, env(safe-area-inset-bottom))' }}>
      <div class="w-full max-w-lg rounded-2xl border border-[color:var(--border-default)] bg-[color:var(--bg-elevated)] p-5 sm:p-8 shadow-xl my-auto">
        {/* Header + step indicator */}
        <div class="mb-6 text-center">
          <h1 class="text-2xl font-semibold text-[color:var(--text-primary)]">Welcome to Ogcode</h1>
          <p class="mt-2 text-sm text-[color:var(--text-tertiary)]">
            Connect an AI provider to start coding. Takes about a minute.
          </p>
          <Show when={step() !== 'ready'}>
            <div class="mt-5 flex items-center justify-center gap-2">
              <For each={[1, 2, 3]}>
                {(n) => (
                  <div
                    class={`h-1.5 rounded-full transition-all ${
                      (step() === n || (step() === 'ready' && n === 1)) ? 'w-8 bg-[color:var(--text-primary)]' : 'w-4 bg-[color:var(--border-strong)]'
                    }`}
                  />
                )}
              </For>
            </div>
          </Show>
        </div>

        {/* Ollama detected — ready to go (zero-config) */}
        <Show when={step() === 'ready'}>
          <div class="space-y-5">
            <div class="flex flex-col items-center gap-3 text-center">
              <div class="flex h-14 w-14 items-center justify-center rounded-2xl bg-[color:var(--accent-soft)] ring-1 ring-[color:var(--border-default)]">
                <svg class="h-7 w-7 text-[color:var(--success)]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
                </svg>
              </div>
              <div>
                <h2 class="text-lg font-semibold text-[color:var(--text-primary)]">Ollama detected — you're all set</h2>
                <p class="mt-1.5 text-sm text-[color:var(--text-tertiary)]">
                  A running Ollama instance was found on your machine. No API key or
                  configuration needed — pick a model and start coding.
                </p>
              </div>
            </div>

            <div class="rounded-xl border border-[color:var(--border-default)] bg-[color:var(--bg-surface)] px-4 py-3">
              <div class="flex items-center justify-between text-xs">
                <span class="text-[color:var(--text-muted)]">Status</span>
                <span class="flex items-center gap-1.5 font-medium text-[color:var(--success)]">
                  <span class="h-1.5 w-1.5 rounded-full bg-[color:var(--success)] animate-pulse" />
                  Running
                </span>
              </div>
              <div class="mt-2 flex items-center justify-between text-xs">
                <span class="text-[color:var(--text-muted)]">Endpoint</span>
                <span class="font-mono text-[color:var(--text-secondary)] text-right min-w-0 [overflow-wrap:anywhere]">{ollamaStatus()?.baseUrl || OLLAMA_DEFAULT_BASE_URL}</span>
              </div>
            </div>

            <Show when={error()}>
              <p class="rounded-lg border border-[color:var(--danger)]/40 bg-[color:var(--bg-surface)] px-3 py-2 text-xs text-[color:var(--danger)]">
                {error()}
              </p>
            </Show>
          </div>
        </Show>

        {/* Step 1 — pick provider */}
        <Show when={step() === 1}>
          <div class="space-y-5">
            {/* First-party providers — these have native API support and a
                dedicated onboarding flow. */}
            <div>
              <div class="mb-2 text-xs font-medium uppercase tracking-wider text-[color:var(--text-muted)]">
                Recommended
              </div>
              <div class="grid grid-cols-1 min-[400px]:grid-cols-2 gap-3">
                <For each={PROVIDER_DEFS.filter((p) => p.firstParty)}>
                  {(p) => (
                    <button
                      type="button"
                      onClick={() => pickProvider(p.id)}
                      class={`flex items-center gap-3 rounded-xl border border-[color:var(--border-default)] ${p.bg} p-4 text-left ring-1 ${p.ring} transition hover:border-[color:var(--border-strong)]`}
                    >
                      <span class={`h-2.5 w-2.5 rounded-full ${p.dot}`} />
                      <span class="text-sm font-medium text-[color:var(--text-primary)]">{p.label}</span>
                    </button>
                  )}
                </For>
              </div>
            </div>

            {/* OpenAI-compatible providers — routed through the OpenAI provider
                with a custom base URL. Models are grouped by collection name. */}
            <div>
              <div class="mb-2 text-xs font-medium uppercase tracking-wider text-[color:var(--text-muted)]">
                OpenAI-compatible
              </div>
              <div class="grid grid-cols-1 gap-2">
                <For each={COMPATIBLE_PRESETS}>
                  {(preset) => (
                    <button
                      type="button"
                      onClick={() => pickCompatible(preset)}
                      class="flex items-center gap-3 rounded-xl border border-[color:var(--border-default)] bg-[color:var(--bg-surface)] p-3.5 text-left transition hover:border-[color:var(--border-strong)]"
                    >
                      <span class={`h-2.5 w-2.5 rounded-full ${preset.dot}`} />
                      <div class="min-w-0">
                        <div class="text-sm font-medium text-[color:var(--text-primary)]">{preset.collection}</div>
                        <div class="truncate text-[11px] text-[color:var(--text-muted)]">{preset.baseURL}</div>
                      </div>
                    </button>
                  )}
                </For>
              </div>
            </div>

            {/* Other / local providers */}
            <div>
              <div class="mb-2 text-xs font-medium uppercase tracking-wider text-[color:var(--text-muted)]">
                Local &amp; aggregator
              </div>
              <div class="grid grid-cols-1 min-[400px]:grid-cols-2 gap-3">
                <For each={PROVIDER_DEFS.filter((p) => !p.firstParty)}>
                  {(p) => (
                    <button
                      type="button"
                      onClick={() => pickProvider(p.id)}
                      class={`flex items-center gap-3 rounded-xl border border-[color:var(--border-default)] ${p.bg} p-4 text-left ring-1 ${p.ring} transition hover:border-[color:var(--border-strong)]`}
                    >
                      <span class={`h-2.5 w-2.5 rounded-full ${p.dot}`} />
                      <span class="text-sm font-medium text-[color:var(--text-primary)]">{p.label}</span>
                    </button>
                  )}
                </For>
              </div>
            </div>
          </div>
        </Show>

        {/* Step 2 — credentials */}
        <Show when={step() === 2}>
          <div class="space-y-4">
            <div class="flex items-center gap-2 text-sm text-[color:var(--text-secondary)]">
              <span class={`h-2.5 w-2.5 rounded-full ${compatPreset()?.dot || def()?.dot}`} />
              <span class="font-medium">
                {compatPreset() ? compatPreset()!.label : def()?.label}
              </span>
            </div>

            <Show when={compatPreset()}>
              <p class="rounded-lg border border-[color:var(--border-default)] bg-[color:var(--bg-surface)] px-3 py-2 text-xs text-[color:var(--text-tertiary)]">
                {compatPreset()!.collection} uses an OpenAI-compatible API. Your
                models will be grouped under <span class="font-medium text-[color:var(--text-secondary)]">{compatPreset()!.collection}</span> in the model picker and routed through the OpenAI provider.
              </p>
            </Show>

            <Show when={showKey()}>
              <label class="block">
                <span class="mb-1.5 block text-xs font-medium text-[color:var(--text-tertiary)]">
                  API key{keyRequired() ? '' : ' (optional)'}
                </span>
                <input
                  type="password"
                  autocomplete="off"
                  value={apiKey()}
                  onInput={(e) => {
                    setApiKey(e.currentTarget.value);
                    resetTest();
                  }}
                  placeholder={compatPreset()?.keyHint || KEY_HINTS[providerId()] || ''}
                  class="w-full rounded-lg border border-[color:var(--border-default)] bg-[color:var(--bg-surface)] text-[color:var(--text-primary)] placeholder:text-[color:var(--text-muted)] px-3 py-2 pointer-coarse:h-11 pointer-coarse:text-base text-sm outline-none focus:border-[color:var(--accent-fg)] focus:ring-1 focus:ring-[color:var(--accent-ring)]"
                />
              </label>
            </Show>

            <Show when={def()?.hasBaseURL}>
              <label class="block">
                <span class="mb-1.5 block text-xs font-medium text-[color:var(--text-tertiary)]">
                  Base URL{providerId() === 'ollama' || compatPreset() ? '' : ' (optional)'}
                </span>
                <input
                  type="text"
                  autocomplete="off"
                  value={baseUrl()}
                  onInput={(e) => {
                    setBaseUrl(e.currentTarget.value);
                    resetTest();
                  }}
                  placeholder="https://..."
                  class="w-full rounded-lg border border-[color:var(--border-default)] bg-[color:var(--bg-surface)] text-[color:var(--text-primary)] placeholder:text-[color:var(--text-muted)] px-3 py-2 pointer-coarse:h-11 pointer-coarse:text-base text-sm outline-none focus:border-[color:var(--accent-fg)] focus:ring-1 focus:ring-[color:var(--accent-ring)]"
                />
              </label>
            </Show>

            <Show when={providerId() === 'ollama'}>
              <p class="text-xs text-[color:var(--text-muted)]">
                {isCloudURL(baseUrl())
                  ? 'Cloud Ollama endpoint detected — enter your API key if the endpoint requires one, then confirm the base URL.'
                  : 'Ollama runs locally — no API key needed. Just confirm the base URL.'}
              </p>
            </Show>

            <div class="flex items-center gap-3">
              <button
                type="button"
                onClick={testKey}
                disabled={testing()}
                class="rounded-lg border border-[color:var(--border-default)] px-3 py-1.5 pointer-coarse:h-10 text-xs font-medium text-[color:var(--text-secondary)] transition hover:border-[color:var(--border-strong)] hover:text-[color:var(--text-primary)] disabled:opacity-50"
              >
                {testing() ? 'Testing…' : 'Test connection'}
              </button>
              <Show when={testResult() === 'ok'}>
                <span class="text-xs text-[color:var(--success)]">✓ Connected</span>
              </Show>
              <Show when={testResult() === 'fail'}>
                <span class="min-w-0 text-xs text-[color:var(--danger)] [overflow-wrap:anywhere]" title={testMessage()}>
                  ✗ {testMessage()}
                </span>
              </Show>
            </div>
          </div>
        </Show>

        {/* Step 3 — choose default model */}
        <Show when={step() === 3}>
          <div class="space-y-3">
            <p class="text-sm text-[color:var(--text-tertiary)]">Choose your default model:</p>
            <input
              type="text"
              autocomplete="off"
              value={modelQuery()}
              onInput={(e) => setModelQuery(e.currentTarget.value)}
              placeholder="Search models…"
              class="w-full rounded-lg border border-[color:var(--border-default)] bg-[color:var(--bg-surface)] text-[color:var(--text-primary)] placeholder:text-[color:var(--text-muted)] px-3 py-2 pointer-coarse:h-11 pointer-coarse:text-base text-sm outline-none focus:border-[color:var(--accent-fg)] focus:ring-1 focus:ring-[color:var(--accent-ring)]"
            />
            <div class="max-h-64 space-y-1.5 overflow-y-auto pr-1">
              <For each={filteredModels()}>
                {(m) => (
                  <button
                    type="button"
                    onClick={() => setSelectedModelId(m.id)}
                    class={`flex w-full items-center justify-between rounded-lg border px-3 py-2.5 text-left transition ${
                      selectedModelId() === m.id
                        ? 'border-[color:var(--border-strong)] bg-[color:var(--bg-hover)]'
                        : 'border-[color:var(--border-default)] hover:border-[color:var(--border-strong)]'
                    }`}
                  >
                    <span class="min-w-0">
                      <span class="block truncate text-sm text-[color:var(--text-primary)]">{m.name}</span>
                      <span class="block truncate text-xs text-[color:var(--text-muted)]">{m.id}</span>
                    </span>
                    <Show when={selectedModelId() === m.id}>
                      <span class="ml-3 shrink-0 text-xs text-[color:var(--text-secondary)]">✓</span>
                    </Show>
                  </button>
                )}
              </For>
              <Show when={filteredModels().length === 0}>
                <p class="px-1 py-6 text-center text-xs text-[color:var(--text-muted)]">
                  No models match “{modelQuery()}”.
                </p>
              </Show>
            </div>
          </div>
        </Show>

        {/* Error */}
        <Show when={error() && step() !== 'ready'}>
          <p class="mt-4 rounded-lg border border-[color:var(--danger)]/40 bg-[color:var(--bg-surface)] px-3 py-2 text-xs text-[color:var(--danger)]">
            {error()}
          </p>
        </Show>

        {/* Footer actions */}
        <div class="mt-7 flex items-center justify-between">
          <Show
            when={step() !== 1}
            fallback={
              <button
                type="button"
                onClick={skip}
                class="inline-flex items-center min-h-8 pointer-coarse:min-h-11 text-xs text-[color:var(--text-muted)] underline underline-offset-4 hover:text-[color:var(--text-primary)]"
              >
                Skip for now
              </button>
            }
          >
            <button
              type="button"
              onClick={back}
              disabled={saving()}
              class="inline-flex items-center min-h-8 pointer-coarse:min-h-11 text-sm text-[color:var(--text-tertiary)] hover:text-[color:var(--text-primary)] disabled:opacity-50"
            >
              ← Back
            </button>
          </Show>

          <Show when={step() === 2}>
            <button
              type="button"
              onClick={saveAndContinue}
              disabled={saving()}
              class="rounded-lg bg-[color:var(--accent)] px-4 py-2 pointer-coarse:h-11 pointer-coarse:inline-flex pointer-coarse:items-center text-sm font-medium text-[color:var(--on-primary)] transition hover:bg-[color:var(--accent-hover)] disabled:opacity-50"
            >
              {saving() ? 'Saving…' : 'Continue'}
            </button>
          </Show>

          <Show when={step() === 'ready'}>
            <button
              type="button"
              onClick={goReadyToModels}
              disabled={saving()}
              class="rounded-lg bg-[color:var(--accent)] px-4 py-2 pointer-coarse:h-11 pointer-coarse:inline-flex pointer-coarse:items-center text-sm font-medium text-[color:var(--on-primary)] transition hover:bg-[color:var(--accent-hover)] disabled:opacity-50"
            >
              {saving() ? 'Loading models…' : 'Choose a model'}
            </button>
          </Show>

          <Show when={step() === 3}>
            <button
              type="button"
              onClick={finish}
              class="rounded-lg bg-[color:var(--accent)] px-4 py-2 pointer-coarse:h-11 pointer-coarse:inline-flex pointer-coarse:items-center text-sm font-medium text-[color:var(--on-primary)] transition hover:bg-[color:var(--accent-hover)]"
            >
              Start coding
            </button>
          </Show>
        </div>
      </div>
    </div>
  );
}