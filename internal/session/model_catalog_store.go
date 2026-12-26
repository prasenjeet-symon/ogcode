package session

import (
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

// CatalogModel is one entry of a provider's persisted model catalogue: the
// curated list that provider last reported, kept so a fresh process can populate
// the picker before its first background refresh finishes. It carries the
// ModelInfo fields that survive a round trip — the Default flag is not stored
// because it is recomputed per render from the provider's own default.
type CatalogModel struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	ProviderID      string  `json:"providerId"`
	ActiveByDefault bool    `json:"activeByDefault"`
	SupportsImages  bool    `json:"supportsImages"`
	SupportsAudio   bool    `json:"supportsAudio"`
	ContextWindow   int     `json:"contextWindow"`
	MaxOutputTokens int     `json:"maxOutputTokens"`
	Collection      string  `json:"collection"`
	InputPricePerM  float64 `json:"inputPricePerM"`
	OutputPricePerM float64 `json:"outputPricePerM"`
	// Per-million USD cache rates the provider published; 0 when it publishes
	// none.
	CacheReadPricePerM  float64 `json:"cacheReadPricePerM"`
	CacheWritePricePerM float64 `json:"cacheWritePricePerM"`
	// Long-context tier rates (0 = not published) and the prompt size at or
	// past which they apply. See provider.ModelPrice.
	LongContextThreshold    int     `json:"longContextThreshold,omitempty"`
	InputPricePerMLong      float64 `json:"inputPricePerMLong,omitempty"`
	OutputPricePerMLong     float64 `json:"outputPricePerMLong,omitempty"`
	CacheReadPricePerMLong  float64 `json:"cacheReadPricePerMLong,omitempty"`
	CacheWritePricePerMLong float64 `json:"cacheWritePricePerMLong,omitempty"`
	// Efforts and DefaultEffort are the reasoning levels the host reported for
	// the model (empty when it reported none).
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
}

// GetModelCatalog returns every persisted catalogue entry, across all providers.
func GetModelCatalog(database *db.DB) ([]CatalogModel, error) {
	rows, err := database.Query(
		`SELECT provider_id, model_id, name, active_by_default, supports_images, supports_audio,
		        context_window, max_output_tokens, collection,
		        input_price_per_m, output_price_per_m,
		        cache_read_price_per_m, cache_write_price_per_m,
		        long_context_threshold, input_price_per_m_long,
		        output_price_per_m_long, cache_read_price_per_m_long,
		        cache_write_price_per_m_long, efforts, default_effort
		 FROM model_catalog`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []CatalogModel
	for rows.Next() {
		var m CatalogModel
		var active, images, audio int
		var efforts string
		if err := rows.Scan(
			&m.ProviderID, &m.ID, &m.Name, &active, &images, &audio,
			&m.ContextWindow, &m.MaxOutputTokens, &m.Collection,
			&m.InputPricePerM, &m.OutputPricePerM,
			&m.CacheReadPricePerM, &m.CacheWritePricePerM,
			&m.LongContextThreshold, &m.InputPricePerMLong,
			&m.OutputPricePerMLong, &m.CacheReadPricePerMLong,
			&m.CacheWritePricePerMLong, &efforts, &m.DefaultEffort,
		); err != nil {
			return nil, err
		}
		m.ActiveByDefault = active == 1
		m.SupportsImages = images == 1
		m.SupportsAudio = audio == 1
		if efforts != "" {
			m.Efforts = strings.Split(efforts, ",")
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetModelCatalog replaces one provider's persisted catalogue with models. The
// delete-then-insert runs in a transaction so a reader never sees the catalogue
// half-written, and a model the endpoint stopped listing is dropped rather than
// lingering from a previous refresh. An empty models clears the provider.
func SetModelCatalog(database *db.DB, providerID string, models []CatalogModel) error {
	tx, err := database.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM model_catalog WHERE provider_id = ?`, providerID); err != nil {
		return err
	}
	now := Now()
	for _, m := range models {
		active, images, audio := 0, 0, 0
		if m.ActiveByDefault {
			active = 1
		}
		if m.SupportsImages {
			images = 1
		}
		if m.SupportsAudio {
			audio = 1
		}
		if _, err := tx.Exec(
			`INSERT INTO model_catalog
			   (provider_id, model_id, name, active_by_default, supports_images, supports_audio,
			    context_window, max_output_tokens, collection,
			    input_price_per_m, output_price_per_m,
			    cache_read_price_per_m, cache_write_price_per_m,
			    long_context_threshold, input_price_per_m_long,
			    output_price_per_m_long, cache_read_price_per_m_long,
			    cache_write_price_per_m_long, efforts, default_effort, fetched_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			providerID, m.ID, m.Name, active, images, audio,
			m.ContextWindow, m.MaxOutputTokens, m.Collection,
			m.InputPricePerM, m.OutputPricePerM,
			m.CacheReadPricePerM, m.CacheWritePricePerM,
			m.LongContextThreshold, m.InputPricePerMLong,
			m.OutputPricePerMLong, m.CacheReadPricePerMLong,
			m.CacheWritePricePerMLong,
			strings.Join(m.Efforts, ","), m.DefaultEffort, now,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteModelCatalog removes a provider's persisted catalogue, so the picker
// falls back to the static list until the next refresh. Used when a provider is
// unregistered (its credentials were cleared), so a stale catalogue cannot
// outlive the account it came from. A missing row is not an error.
func DeleteModelCatalog(database *db.DB, providerID string) error {
	_, err := database.Exec(`DELETE FROM model_catalog WHERE provider_id = ?`, providerID)
	return err
}
