import { Show, createEffect, createSignal, onMount } from 'solid-js';
import { isTurnVoiceEnabled, setTurnVoiceEnabled, speakVoiceTTSConfigured } from '../../lib/turn-voice';
import { getVoiceTTS, setVoiceTTS, type VoiceTTSPref } from '../../api/client';
import {
  Banner,
  Button,
  Chip,
  Group,
  Mono,
  Row,
  StatusChip,
  Switch,
  TextField,
  matches,
  useShell,
} from './ui';

// ---------------------------------------------------------------------------
// Voice — one page, three groups: the announcement toggle, the engine picker,
// and the endpoint form. The old tab strip is gone: it split the toggle from
// the config and duplicated the engine choice (tabs AND a select), so picking
// a voice meant answering the same question twice on two screens.
// ---------------------------------------------------------------------------

const SPEAKER_ICON =
  'M11 5L6 9H2v6h4l5 4V5zM15.5 8.5a5 5 0 010 7M18.5 5.5a9 9 0 010 13';

const PRESETS = {
  ollama: { label: 'Ollama', baseUrl: 'http://localhost:11434/v1', model: 'phonon' },
  openai: { label: 'OpenAI', baseUrl: 'https://api.openai.com/v1', model: 'gpt-4o-mini-tts' },
} as const;

export default function VoiceSettings() {
  const shell = useShell();

  /** A row shows when the query appears anywhere a reader would look for it. */
  const hide = (...text: (string | undefined)[]) => !matches(shell.query(), ...text);

  const [enabled, setEnabled] = createSignal(isTurnVoiceEnabled());
  const supported =
    typeof window !== 'undefined' && typeof window.speechSynthesis !== 'undefined';

  const [engine, setEngine] = createSignal('browser');
  const [baseUrl, setBaseUrl] = createSignal('');
  const [model, setModel] = createSignal('');
  const [voice, setVoice] = createSignal('');
  // Never echoed into the field: blank means "keep the stored key", and the
  // save sends the sentinel in that case (the Models page Credentials pattern).
  const [apiKey, setApiKey] = createSignal('');
  const [keyStored, setKeyStored] = createSignal(false);
  const [loaded, setLoaded] = createSignal(false);
  const [loadError, setLoadError] = createSignal('');
  const [saving, setSaving] = createSignal(false);
  const [testing, setTesting] = createSignal(false);
  const [saved, setSaved] = createSignal(false);
  const [voiceError, setVoiceError] = createSignal('');
  const [testNote, setTestNote] = createSignal('');

  createEffect(() => shell.report({ noun: 'settings' }));

  onMount(() => {
    getVoiceTTS()
      .then((p: VoiceTTSPref) => {
        setEngine(p.engine === 'openai' ? 'openai' : 'browser');
        setBaseUrl(p.baseUrl || '');
        setModel(p.model || '');
        setVoice(p.voice || '');
        setApiKey('');
        setKeyStored(p.apiKey === '__SET__');
        setLoaded(true);
      })
      .catch(() => {
        setLoadError('Could not load the saved voice settings. Saving from here could overwrite them — reload first.');
        setLoaded(true);
      });
  });

  const markDirty = () => setSaved(false);

  // The server preserves the stored key ONLY on the "__SET__" sentinel (or,
  // for this route, on ""); every other value is written verbatim. So an
  // untouched, empty key field must send the sentinel — sending "" is the
  // same result here, but the sentinel states the intent.
  const keyToSend = () => (apiKey().trim() === '' && keyStored() ? '__SET__' : apiKey());

  const payload = (): VoiceTTSPref => ({
    engine: engine(),
    baseUrl: baseUrl().trim(),
    model: model().trim(),
    voice: voice().trim(),
    apiKey: keyToSend(),
  });

  const save = () => {
    setSaving(true);
    setVoiceError('');
    setVoiceTTS(payload())
      .then((p) => {
        setEngine(p.engine === 'openai' ? 'openai' : 'browser');
        setBaseUrl(p.baseUrl || '');
        setModel(p.model || '');
        setVoice(p.voice || '');
        setApiKey('');
        setKeyStored(p.apiKey === '__SET__');
        setSaved(true);
        setSaving(false);
      })
      .catch((e) => {
        setVoiceError(e instanceof Error ? e.message : 'Failed to save voice settings.');
        setSaving(false);
      });
  };

  const speakBrowser = (text: string) => {
    try {
      const synth = window.speechSynthesis;
      synth.cancel();
      synth.speak(new SpeechSynthesisUtterance(text));
      return true;
    } catch {
      return false;
    }
  };

  const testVoice = () => {
    setTesting(true);
    setTestNote('');
    setVoiceError('');
    // Save first so the test speaks through exactly what is on screen.
    setVoiceTTS(payload())
      .then(async (p) => {
        setApiKey('');
        setKeyStored(p.apiKey === '__SET__');
        if (engine() === 'openai') {
          const ok = await speakVoiceTTSConfigured('Voice test. Turn summaries will sound like this.');
          setTestNote(
            ok
              ? 'Played through the configured endpoint.'
              : 'Endpoint did not speak — check the base URL and model below.',
          );
        } else {
          const ok = supported && speakBrowser('Voice test. Turn summaries will sound like this.');
          setTestNote(ok ? 'Played with the browser voice.' : '');
          if (!ok) setVoiceError('This browser has no speech synthesis support, so turn summaries stay silent here.');
        }
        setTesting(false);
      })
      .catch((e) => {
        setTesting(false);
        setVoiceError(e instanceof Error ? e.message : 'Voice test failed.');
      });
  };

  const applyPreset = (name: keyof typeof PRESETS) => {
    setBaseUrl(PRESETS[name].baseUrl);
    setModel(PRESETS[name].model);
    markDirty();
  };
  const presetOn = (name: keyof typeof PRESETS) =>
    baseUrl().trim() === PRESETS[name].baseUrl && model().trim() === PRESETS[name].model;

  const engineCard = (id: 'browser' | 'openai', title: string, body: string) => {
    const on = () => engine() === id;
    return (
      <button
        type="button"
        aria-pressed={on()}
        onClick={() => {
          setEngine(id);
          markDirty();
        }}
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
          <span class="text-ui font-medium text-[color:var(--text-primary)]">{title}</span>
        </span>
        <span class="mt-1 block text-meta leading-[1.5] text-[color:var(--text-tertiary)]">{body}</span>
      </button>
    );
  };

  return (
    <>
      <Show when={loadError()}>
        <div class="mb-2">
          <Banner tone="danger">{loadError()}</Banner>
        </div>
      </Show>

      <Group
        id="voice-announcements"
        title="Turn summaries"
        icon={SPEAKER_ICON}
        description="Speaks a short rundown when a turn finishes — alongside the completion chime. Stored in this browser only: speech is an output-device concern, not machine state."
      >
        <Row
          label="Speak turn summaries"
          helper="Off until you flip it. Needs a browser with speech synthesis (below)."
          hidden={hide('Speak turn summaries', 'announce summary audio tts talk speak')}
        >
          <Switch
            checked={supported && enabled()}
            onChange={(v) => {
              setTurnVoiceEnabled(v);
              setEnabled(v);
            }}
            disabled={!supported}
            label="Speak turn summaries"
          />
        </Row>
        <Row label="This browser" hidden={hide('browser status supported connection')}>
          <Show when={supported} fallback={<StatusChip tone="danger">Unsupported</StatusChip>}>
            <StatusChip tone={enabled() ? 'ok' : 'muted'}>{enabled() ? 'On' : 'Off'}</StatusChip>
          </Show>
        </Row>
      </Group>

      <Group
        id="voice-engine"
        title="Voice"
        icon={SPEAKER_ICON}
        description={
          <>
            Browser voice speaks locally — nothing is sent anywhere. The endpoint sends the summary
            text to an <Mono>/audio/speech</Mono> server for a natural voice.
          </>
        }
      >
        <Row
          label="Engine"
          stacked
          hidden={hide('Engine', 'browser voice endpoint openai ollama elevenlabs provider')}
        >
          <div class="flex gap-2 flex-col sm:flex-row">
            {engineCard('browser', 'Browser voice', 'Free, offline, private.')}
            {engineCard('openai', 'Endpoint', 'Natural voices via Ollama, OpenAI, ElevenLabs.')}
          </div>
        </Row>
      </Group>

      <Show when={engine() === 'openai'}>
        <Group
          id="voice-endpoint"
          title="Endpoint"
          icon={SPEAKER_ICON}
          description="The API key stays on this machine — the browser never sees it; the server proxies the audio back."
        >
          <Row
            stackOnMobile
            label="Preset"
            helper="Fills in the server and model below. You can still edit either by hand."
            hidden={hide('Preset', 'ollama openai fill defaults')}
          >
            <span class="flex gap-2 flex-wrap justify-end max-sm:justify-start">
              <Chip active={presetOn('ollama')} onClick={() => applyPreset('ollama')} title="Use Ollama's TTS server">
                Ollama
              </Chip>
              <Chip active={presetOn('openai')} onClick={() => applyPreset('openai')} title="Use OpenAI's TTS server">
                OpenAI
              </Chip>
            </span>
          </Row>
          <Row
            stackOnMobile
            label="Base URL"
            helper={
              <>
                Server hosting <Mono>/audio/speech</Mono> — e.g. <Mono>{PRESETS.ollama.baseUrl}</Mono> for Ollama.
              </>
            }
            hidden={hide('Base URL', 'endpoint host server url ollama openai')}
          >
            <TextField
              grow
              value={baseUrl()}
              onInput={(v) => { setBaseUrl(v); markDirty(); }}
              placeholder={PRESETS.ollama.baseUrl}
              mono
              ariaLabel="Voice endpoint base URL"
            />
          </Row>
          <Row
            stackOnMobile
            label="Model"
            helper={
              <>
                TTS model at the endpoint — e.g. <Mono>{PRESETS.ollama.model}</Mono> for Ollama.
              </>
            }
            hidden={hide('Model', 'tts model phonon voice model name')}
          >
            <TextField
              grow
              value={model()}
              onInput={(v) => { setModel(v); markDirty(); }}
              placeholder={PRESETS.ollama.model}
              mono
              ariaLabel="Voice TTS model"
            />
          </Row>
          <Row
            stackOnMobile
            label="Voice"
            helper="Voice name passed to the model — e.g. Easton."
            hidden={hide('Voice', 'voice name speaker easton alloy')}
          >
            <TextField
              grow
              value={voice()}
              onInput={(v) => { setVoice(v); markDirty(); }}
              placeholder="Easton"
              mono
              ariaLabel="Voice TTS voice name"
            />
          </Row>
          <Row
            stackOnMobile
            label={
              <span class="inline-flex items-center gap-2">
                API key
                <Show when={keyStored()}>
                  <span
                    class="inline-flex items-center gap-1.5 text-micro font-medium"
                    style={{ color: 'var(--success)' }}
                  >
                    <span class="w-1.5 h-1.5 rounded-full shrink-0" style={{ background: 'var(--success)' }} />
                    Stored on this machine
                  </span>
                </Show>
              </span>
            }
            helper="Bearer token for the endpoint, if it needs one. Ollama usually needs none."
            hidden={hide('API key', 'credentials token secret bearer')}
          >
            <TextField
              grow
              value={apiKey()}
              onInput={(v) => { setApiKey(v); markDirty(); }}
              placeholder={keyStored() ? 'leave blank to keep the saved key' : 'sk-… (optional)'}
              password
              mono
              ariaLabel="Voice endpoint API key"
            />
          </Row>
        </Group>
      </Show>

      <div class="pt-5">
        <div class="flex items-center justify-end gap-2 flex-wrap">
          <Button variant="filled" onClick={save} disabled={!loaded() || saving()}>
            {saving() ? 'Saving…' : 'Save voice settings'}
          </Button>
          <Button variant="outlined" onClick={testVoice} disabled={!loaded() || testing()}>
            {testing() ? 'Testing…' : 'Save & test'}
          </Button>
          <Show when={saved()}>
            <span class="text-meta text-[color:var(--text-tertiary)]">Saved.</span>
          </Show>
          <Show when={testNote()}>
            <span class="text-meta text-[color:var(--text-tertiary)]">{testNote()}</span>
          </Show>
        </div>
        <Show when={voiceError()}>
          <div class="mt-2">
            <Banner tone="danger">{voiceError()}</Banner>
          </div>
        </Show>
      </div>
    </>
  );
}
