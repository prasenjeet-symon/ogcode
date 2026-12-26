-- +goose Up
-- The long-context tier's cache-WRITE rate, completing the set migration 093
-- started with input/output/cache-read. OpenAI, Anthropic (Haiku 5.5) and
-- Google publish long cache rates that scale with their long input price;
-- 0 where no long write rate is published (xAI publishes none).
ALTER TABLE model_catalog ADD COLUMN cache_write_price_per_m_long REAL NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE model_catalog DROP COLUMN cache_write_price_per_m_long;
