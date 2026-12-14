-- +goose Up
-- Include-list for the machine-wide outbound proxy (internal/proxy,
-- migration 098): when proxy_only_proxy is non-empty, ONLY the hosts it
-- names reach the stored proxy and every other host dials direct, so a
-- tunnel can be scoped to one region-blocked provider (opencode-go's
-- opencode.ai) without rerouting every other lane through it. Empty
-- keeps the unscoped behaviour of 098. Migration 099 (next free after
-- 098; see MEMORY.md goose trap).
ALTER TABLE ui_prefs ADD COLUMN proxy_only_proxy TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE ui_prefs DROP COLUMN proxy_only_proxy;
