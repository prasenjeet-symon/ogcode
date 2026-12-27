import { Show, For, createEffect, createSignal, onMount } from 'solid-js';
import {
  getAudioPrefs,
  setAudioPrefs,
  type AudioEngine,
  type AudioPrefs,
} from '../../api/client';
import { Group, Row, matches, useShell } from './ui';
import { ModelPrefRow, type Hide } from './model-pref';
import VoiceSettings from './voice';

// ---------------------------------------------------------------------------
// Audio & Voice — which model hears a recording (the analyze_audio tool) and
// how the app speaks back (turn summaries, TTS endpoint). The audio half used
// to live on General and the voice half on its own page; they are one screen
// now because both answer "what does ogcode do with sound".
// ---------------------------------------------------------------------------

const AUDIO_ICON =
  'M9 19V6l8-3v13m-8 0a3 3 0 11-6 0 3 3 0 016 0zm8 0a3 3 0 11-6 0 3 3 0 016 0z';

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

export default function AudioSettings() {
  const shell = useShell();

  createEffect(() => shell.report({ noun: 'settings' }));

  /** A row shows when the query appears anywhere a reader would look for it. */
  const hide: Hide = (...text) => !matches(shell.query(), ...text);

  return (
    <>
      <AudioGroup hide={hide} />
      <VoiceSettings />
    </>
  );
}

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
            : 'border-border hover:border-[color:var(--border-strong)]'
        }`}
      >
        <span class="flex items-center gap-2">
          <span
            class={`w-2 h-2 rounded-full shrink-0 ${on() ? 'bg-[color:var(--accent-fg)]' : 'bg-[color:var(--border-strong)]'}`}
          />
          <span class="text-ui font-medium text-foreground">{e.title}</span>
        </span>
        <span class="mt-1 block text-meta leading-[1.5] text-[color:var(--text-tertiary)]">{e.body}</span>
      </button>
    );
  };

  return (
    <Group id="audio" title="Audio" icon={AUDIO_ICON}>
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
