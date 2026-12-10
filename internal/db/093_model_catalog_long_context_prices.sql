-- +goose Up
-- The long-context tier xAI (and any other vendor that prices one) publishes for
-- a model: the prompt/output/cache-read rates that apply once a request's prompt
-- reaches long_context_threshold, and the threshold itself. Kept with the rest of
-- the fetched catalogue so a restart still quotes a long-context request at the
-- long rate. 0/null where the provider publishes no tier.
ALTER TABLE model_catalog ADD COLUMN long_context_threshold        INTEGER NOT NULL DEFAULT 0;
ALTER TABLE model_catalog ADD COLUMN input_price_per_m_long        REAL NOT NULL DEFAULT 0;
ALTER TABLE model_catalog ADD COLUMN output_price_per_m_long       REAL NOT NULL DEFAULT 0;
ALTER TABLE model_catalog ADD COLUMN cache_read_price_per_m_long   REAL NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE model_catalog DROP COLUMN cache_read_price_per_m_long;
ALTER TABLE model_catalog DROP COLUMN output_price_per_m_long;
ALTER TABLE model_catalog DROP COLUMN input_price_per_m_long;
ALTER TABLE model_catalog DROP COLUMN long_context_threshold;
