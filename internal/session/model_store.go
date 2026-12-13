package session

import (
	"database/sql"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

func modelStore() *ModelPreferenceStore {
	return &ModelPreferenceStore{}
}

type ModelPreferenceStore struct{}

// GetModelPreferences returns all model preference overrides from the database.
func GetModelPreferences(database *db.DB) ([]*ModelPreference, error) {
	rows, err := database.Query(
		`SELECT id, enabled, provider_id, display_name, is_custom, collection,
		        context_window, max_output_tokens, input_price_per_m, output_price_per_m,
		        cache_read_price_per_m, cache_write_price_per_m, supports_images, supports_audio,
		        efforts, default_effort, effort_field,
		        time_created, time_updated
		 FROM model_preference ORDER BY time_created ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var prefs []*ModelPreference
	for rows.Next() {
		var p ModelPreference
		var enabled int
		var isCustom int
		var supportsImages int
		var supportsAudio int
		var collection sql.NullString
		var efforts sql.NullString
		// Scan order must match the SELECT above exactly: a column listed there
		// but missed here is a silent runtime error, not a compile error.
		if err := rows.Scan(
			&p.ID, &enabled, &p.ProviderID, &p.DisplayName, &isCustom, &collection,
			&p.ContextWindow, &p.MaxOutputTokens, &p.InputPricePerM, &p.OutputPricePerM,
			&p.CacheReadPricePerM, &p.CacheWritePricePerM, &supportsImages, &supportsAudio,
			&efforts, &p.DefaultEffort, &p.EffortField,
			&p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		p.Enabled = enabled == 1
		p.IsCustom = isCustom == 1
		p.SupportsImages = supportsImages == 1
		p.SupportsAudio = supportsAudio == 1
		p.Collection = collection.String
		p.Efforts = nil
		if efforts.String != "" {
			p.Efforts = strings.Split(efforts.String, ",")
		}
		prefs = append(prefs, &p)
	}
	return prefs, rows.Err()
}

// SetModelPreference upserts a model preference into the database.
//
// Keyed by (id, provider_id): the same model id can be served by two providers
// (glm-5.3-flash exists under both the OGX plan and a custom OpenAI-compatible
// endpoint), and each provider's enabled state is its own — a toggle on one
// must not overwrite the other's row.
func SetModelPreference(database *db.DB, p *ModelPreference) error {
	enabled := 0
	if p.Enabled {
		enabled = 1
	}
	isCustom := 0
	if p.IsCustom {
		isCustom = 1
	}
	supportsImages := 0
	if p.SupportsImages {
		supportsImages = 1
	}
	supportsAudio := 0
	if p.SupportsAudio {
		supportsAudio = 1
	}
	_, err := database.Exec(
		`INSERT INTO model_preference (id, enabled, provider_id, display_name, is_custom, collection,
				context_window, max_output_tokens, input_price_per_m, output_price_per_m,
				cache_read_price_per_m, cache_write_price_per_m, supports_images, supports_audio,
				efforts, default_effort, effort_field,
				time_created, time_updated)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id, provider_id) DO UPDATE SET
			enabled = excluded.enabled,
			display_name = excluded.display_name,
			is_custom = excluded.is_custom,
			collection = excluded.collection,
			context_window = excluded.context_window,
			max_output_tokens = excluded.max_output_tokens,
			input_price_per_m = excluded.input_price_per_m,
			output_price_per_m = excluded.output_price_per_m,
			cache_read_price_per_m = excluded.cache_read_price_per_m,
			cache_write_price_per_m = excluded.cache_write_price_per_m,
			supports_images = excluded.supports_images,
			supports_audio = excluded.supports_audio,
			efforts = excluded.efforts,
			default_effort = excluded.default_effort,
			effort_field = excluded.effort_field,
			time_updated = excluded.time_updated`,
		p.ID, enabled, p.ProviderID, p.DisplayName, isCustom, p.Collection,
		p.ContextWindow, p.MaxOutputTokens, p.InputPricePerM, p.OutputPricePerM,
		p.CacheReadPricePerM, p.CacheWritePricePerM, supportsImages, supportsAudio,
		strings.Join(p.Efforts, ","), p.DefaultEffort, p.EffortField,
		p.CreatedAt, p.UpdatedAt,
	)
	return err
}

// DeleteModelPreference removes the one provider's preference for a model; the
// same id under another provider keeps its own row.
func DeleteModelPreference(database *db.DB, id string, providerID string) error {
	_, err := database.Exec(
		`DELETE FROM model_preference WHERE id = ? AND provider_id = ?`, id, providerID,
	)
	return err
}

// capabilityColumns is the one SELECT list for capability rows; keep the Scan
// order in scanCapability in step with it (a shifted column is a silent runtime
// error, not a compile error).
const capabilityColumns = `model_id, provider_id, supports_images, images_probed, probed_at, supports_audio, supports_audio_probed_at, audio_probe_method, context_window, images_attempted_at, audio_attempted_at`

func scanCapability(row interface{ Scan(...any) error }) (*ModelCapability, error) {
	var c ModelCapability
	var supportsImages, imagesProbed, supportsAudio int
	if err := row.Scan(&c.ModelID, &c.ProviderID, &supportsImages, &imagesProbed, &c.ProbedAt,
		&supportsAudio, &c.AudioProbedAt, &c.AudioProbeMethod, &c.ContextWindow,
		&c.ImagesAttemptedAt, &c.AudioAttemptedAt); err != nil {
		return nil, err
	}
	c.SupportsImages = supportsImages == 1
	c.ImagesProbed = imagesProbed == 1
	c.SupportsAudio = supportsAudio == 1
	return &c, nil
}

// GetModelCapability returns the persisted capability record for a model.
// The second return value is false when no record exists (not yet probed).
func GetModelCapability(database *db.DB, modelID string) (*ModelCapability, bool, error) {
	c, err := scanCapability(database.QueryRow(
		`SELECT `+capabilityColumns+` FROM model_capability WHERE model_id = ?`, modelID))
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, false, nil
		}
		return nil, false, err
	}
	return c, true, nil
}

// GetModelCapabilityOn returns the record for modelID only when it was probed on
// providerID — the same id served by two endpoints need not share a verdict, and
// a row probed on one must not answer for the other. An empty providerID asks
// for the model-keyed record (legacy behaviour).
func GetModelCapabilityOn(database *db.DB, modelID, providerID string) (*ModelCapability, bool, error) {
	if providerID == "" {
		return GetModelCapability(database, modelID)
	}
	c, ok, err := GetModelCapability(database, modelID)
	if err != nil || !ok || c.ProviderID != providerID {
		return nil, false, err
	}
	return c, true, nil
}

// AllModelCapabilities returns every persisted capability record. Automatic
// capability probing was removed on 2026-12-13; the table now carries the
// learned context window, and the probe columns are legacy.
func AllModelCapabilities(database *db.DB) ([]*ModelCapability, error) {
	rows, err := database.Query(`SELECT ` + capabilityColumns + ` FROM model_capability`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ModelCapability
	for rows.Next() {
		c, err := scanCapability(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetModelCapability upserts a probed capability record for a model.
//
// The upsert MERGES rather than replaces, per modality: an incoming record
// carries only the verdicts it probed — ImagesProbed for the image verdict,
// AudioProbedAt > 0 for the audio one — and only those overwrite. A background
// audio probe writing SupportsImages=false (the zero value) must never erase a
// probed image verdict, nor an image probe an audio one. A learned context
// window likewise survives a write that carries none (probes always write 0);
// only an explicit positive ContextWindow overwrites. The timestamps follow
// their verdicts: probed_at rides the image verdict, supports_audio_probed_at
// the audio one. provider_id is first-non-empty-wins — provenance, not a key.
//
// Attempt stamps (migration 097) merge per modality the same way: a
// positive ImagesAttemptedAt overwrites images_attempted_at (and a
// definitive image verdict stamps the attempt from its own timestamp, so
// every caller — including writers predating the field — keeps the
// invariant verdict ⇒ attempted), likewise for audio. An inconclusive probe
// writes ONLY its attempt stamp: the verdict columns keep whatever they held
// (usually nothing), and ImagesSettled/AudioSettled close the modality to
// further probes until the manual clear deletes the row.
func SetModelCapability(database *db.DB, c *ModelCapability) error {
	b2i := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	// A definitive verdict stamps its own attempt when the caller did not:
	// the verdict is proof the attempt happened, and readers rely on
	// verdict ⇒ attempted (ImagesSettled/AudioSettled).
	imgAttempt := c.ImagesAttemptedAt
	if imgAttempt == 0 && c.ImagesProbed {
		imgAttempt = c.ProbedAt
	}
	audAttempt := c.AudioAttemptedAt
	if audAttempt == 0 && c.AudioProbedAt > 0 && c.AudioProbeMethod != "" {
		audAttempt = c.AudioProbedAt
	}
	_, err := database.Exec(
		`INSERT INTO model_capability (model_id, provider_id, supports_images, images_probed, probed_at, supports_audio, supports_audio_probed_at, audio_probe_method, context_window, images_attempted_at, audio_attempted_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(model_id) DO UPDATE SET
		   provider_id = CASE WHEN model_capability.provider_id <> '' THEN model_capability.provider_id ELSE excluded.provider_id END,
		   supports_images = CASE WHEN excluded.images_probed = 1 THEN excluded.supports_images ELSE model_capability.supports_images END,
		   images_probed = CASE WHEN excluded.images_probed = 1 THEN 1 ELSE model_capability.images_probed END,
		   probed_at = CASE WHEN excluded.images_probed = 1 THEN excluded.probed_at ELSE model_capability.probed_at END,
		   supports_audio = CASE WHEN excluded.supports_audio_probed_at > 0 THEN excluded.supports_audio ELSE model_capability.supports_audio END,
		   supports_audio_probed_at = CASE WHEN excluded.supports_audio_probed_at > 0 THEN excluded.supports_audio_probed_at ELSE model_capability.supports_audio_probed_at END,
		   audio_probe_method = CASE WHEN excluded.supports_audio_probed_at > 0 THEN excluded.audio_probe_method ELSE model_capability.audio_probe_method END,
		   context_window = CASE WHEN excluded.context_window > 0
		                          THEN excluded.context_window
		                          ELSE model_capability.context_window END,
		   images_attempted_at = CASE WHEN excluded.images_attempted_at > 0 THEN excluded.images_attempted_at ELSE model_capability.images_attempted_at END,
		   audio_attempted_at = CASE WHEN excluded.audio_attempted_at > 0 THEN excluded.audio_attempted_at ELSE model_capability.audio_attempted_at END`,
		c.ModelID, c.ProviderID, b2i(c.SupportsImages), b2i(c.ImagesProbed), c.ProbedAt,
		b2i(c.SupportsAudio), c.AudioProbedAt, c.AudioProbeMethod, c.ContextWindow,
		imgAttempt, audAttempt,
	)
	return err
}

// LearnModelContextWindow records a context window discovered from a
// context-overflow error body, without disturbing whatever else is known about
// the model. Windows ≤ 0 (nothing parsed) are ignored. When no capability
// record exists yet, one is created carrying only the window — supports_images
// stays at its default 0 until a probe writes it. On conflict only the window
// and probed_at change; supports_images is left untouched, so learning a
// window can never clobber an image probe (and the single upsert cannot race
// one the way a Get-then-Set pair could).
func LearnModelContextWindow(database *db.DB, modelID string, window int) error {
	if window <= 0 {
		return nil
	}
	_, err := database.Exec(
		`INSERT INTO model_capability (model_id, supports_images, probed_at, context_window)
		 VALUES (?, 0, ?, ?)
		 ON CONFLICT(model_id) DO UPDATE SET
		   context_window = excluded.context_window,
		   probed_at = excluded.probed_at`,
		modelID, Now(), window,
	)
	return err
}

// DeleteModelCapability clears a model's cached capability so it is re-probed on
// next use. An empty modelID clears every cached capability. Used by the
// manual-refresh path.
func DeleteModelCapability(database *db.DB, modelID string) error {
	if modelID == "" {
		_, err := database.Exec(`DELETE FROM model_capability`)
		return err
	}
	_, err := database.Exec(`DELETE FROM model_capability WHERE model_id = ?`, modelID)
	return err
}

// DeleteModelCapabilityForProvider clears only the rows probed on providerID —
// the disconnect half of credential change (unlike DeleteModelCapability's
// manual-refresh wipe, which forgets across providers because the user asked).
func DeleteModelCapabilityForProvider(database *db.DB, providerID string) error {
	if providerID == "" {
		return nil
	}
	_, err := database.Exec(`DELETE FROM model_capability WHERE provider_id = ?`, providerID)
	return err
}
