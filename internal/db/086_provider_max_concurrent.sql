-- +goose Up
-- Per-provider ceiling on in-flight provider requests. 0 means unset: the
-- machine-wide provider concurrency setting (ui_prefs.provider_max_concurrent,
-- migration 079) or the OGCODE_PROVIDER_MAX_CONCURRENT environment variable
-- applies. Stored globally beside the credentials because it is provider
-- configuration, and read by the teammate scheduler to bound parallel work.
ALTER TABLE provider_config ADD COLUMN max_concurrent INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE provider_config DROP COLUMN max_concurrent;
