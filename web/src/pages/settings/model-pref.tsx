import { Show, createMemo, createSignal, onMount } from 'solid-js';
import { useSession } from '../../context/session';
import { Row, Select, Spinner } from './ui';

// ---------------------------------------------------------------------------
// The one model-preference row, shared by the background-model, image-analysis
// and audio selects: the same control wired to different endpoints. It lives
// on its own because the picks are split across Settings — Defaults holds the
// background and image models, Audio & Voice holds the audio ones.
// ---------------------------------------------------------------------------

/** A row shows when the query appears anywhere a reader would look for it. */
export type Hide = (...text: (string | undefined)[]) => boolean;

export function encodeModelKey(providerId: string, modelId: string): string {
  if (!modelId) return '';
  return `${providerId}\t${modelId}`;
}

export function decodeModelKey(key: string): { providerId: string; model: string } {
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
export function modelOptionLabel(m: { name: string; providerId?: string }): string {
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
export function normalizedModelName(m: { name: string; id: string }): string {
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

/** The one model-preference row, shared by the background-model and
 *  image-analysis selects: the same control wired to different endpoints.
 *
 *  `visionOnly` narrows the offer to enabled models that can actually see
 *  images — the image-analysis tool needs a model that can. */
export function ModelPrefRow(props: {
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
