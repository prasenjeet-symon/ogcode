-- +goose Up
-- Machine-wide outbound proxy (internal/proxy): the route every ogcode
-- transport dials through when one is set, so a region-blocked provider
-- (opencode-go answering 403 RegionError) can be reached through a local
-- tunnel — ssh -D as socks5://127.0.0.1:1089, privoxy as
-- http://127.0.0.1:8118 — without a launch script exporting the
-- environment. Empty means nothing is stored and the HTTP_PROXY /
-- HTTPS_PROXY / ALL_PROXY environment alone decides, exactly as before.
-- The per-scheme columns mirror the variables; proxy_all is the
-- ALL_PROXY catch-all. proxy_no_proxy bypasses hosts (loopback always
-- does) so a local model is never tunnelled. Migration 098 (092 was
-- taken by a never-landed branch; see MEMORY.md goose trap).
ALTER TABLE ui_prefs ADD COLUMN proxy_http     TEXT NOT NULL DEFAULT '';
ALTER TABLE ui_prefs ADD COLUMN proxy_https    TEXT NOT NULL DEFAULT '';
ALTER TABLE ui_prefs ADD COLUMN proxy_all      TEXT NOT NULL DEFAULT '';
ALTER TABLE ui_prefs ADD COLUMN proxy_no_proxy TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE ui_prefs DROP COLUMN proxy_no_proxy;
ALTER TABLE ui_prefs DROP COLUMN proxy_all;
ALTER TABLE ui_prefs DROP COLUMN proxy_https;
ALTER TABLE ui_prefs DROP COLUMN proxy_http;
