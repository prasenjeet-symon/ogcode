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
		        cache_read_price_per_m, cache_write_price_per_m, supports_images,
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
		var collection sql.NullString
		var efforts sql.NullString
		// Scan order must match the SELECT above exactly: a column listed there
		// but missed here is a silent runtime error, not a compile error.
		if err := rows.Scan(
			&p.ID, &enabled, &p.ProviderID, &p.DisplayName, &isCustom, &collection,
			&p.ContextWindow, &p.MaxOutputTokens, &p.InputPricePerM, &p.OutputPricePerM,
			&p.CacheReadPricePerM, &p.CacheWritePricePerM, &supportsImages,
			&efforts, &p.DefaultEffort, &p.EffortField,
			&p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		p.Enabled = enabled == 1
		p.IsCustom = isCustom == 1
		p.SupportsImages = supportsImages == 1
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
	_, err := database.Exec(
		`INSERT INTO model_preference (id, enabled, provider_id, display_name, is_custom, collection,
				context_window, max_output_tokens, input_price_per_m, output_price_per_m,
				cache_read_price_per_m, cache_write_price_per_m, supports_images,
				efforts, default_effort, effort_field,
				time_created, time_updated)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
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
			efforts = excluded.efforts,
			default_effort = excluded.default_effort,
			effort_field = excluded.effort_field,
			time_updated = excluded.time_updated`,
		p.ID, enabled, p.ProviderID, p.DisplayName, isCustom, p.Collection,
		p.ContextWindow, p.MaxOutputTokens, p.InputPricePerM, p.OutputPricePerM,
		p.CacheReadPricePerM, p.CacheWritePricePerM, supportsImages,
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

// GetModelCapability returns the persisted capability record for a model.
// The second return value is false when no record exists (not yet probed).
func GetModelCapability(database *db.DB, modelID string) (*ModelCapability, bool, error) {
	row := database.QueryRow(
		`SELECT model_id, supports_images, probed_at, context_window FROM model_capability WHERE model_id = ?`,
		modelID,
	)
	var c ModelCapability
	var supportsImages int
	if err := row.Scan(&c.ModelID, &supportsImages, &c.ProbedAt, &c.ContextWindow); err != nil {
		if err == sql.ErrNoRows {
			return nil, false, nil
		}
		return nil, false, err
	}
	c.SupportsImages = supportsImages == 1
	return &c, true, nil
}

// SetModelCapability upserts a probed capability record for a model.
//
// The upsert MERGES rather than replaces: supports_images and probed_at are
// taken from the incoming record (an image probe is authoritative each time it
// runs), but a learned context window survives a write that carries none —
// otherwise the image probe (which always writes ContextWindow 0) would erase
// a window the loop learned from an overflow error. Only an explicit positive
// ContextWindow in the incoming record overwrites the stored one.
func SetModelCapability(database *db.DB, c *ModelCapability) error {
	supportsImages := 0
	if c.SupportsImages {
		supportsImages = 1
	}
	_, err := database.Exec(
		`INSERT INTO model_capability (model_id, supports_images, probed_at, context_window)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(model_id) DO UPDATE SET
		   supports_images = excluded.supports_images,
		   probed_at = excluded.probed_at,
		   context_window = CASE WHEN excluded.context_window > 0
		                          THEN excluded.context_window
		                          ELSE model_capability.context_window END`,
		c.ModelID, supportsImages, c.ProbedAt, c.ContextWindow,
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
