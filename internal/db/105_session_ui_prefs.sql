-- +goose Up
-- Per-session UI state for the right-hand Browser panel. The browser pane is
-- part of a conversation: whether it is open, which mode it was in, and the
-- page it last showed belong to the session and restore when switching back
-- to it. A session with no row gets the defaults — closed, Local mode, the
-- example page — matching the panel's resting behaviour.
CREATE TABLE session_ui_prefs (
    session_id              TEXT PRIMARY KEY,
    browser_panel_collapsed INTEGER NOT NULL DEFAULT 1,
    browser_panel_mode      TEXT NOT NULL DEFAULT 'local',
    browser_panel_url       TEXT NOT NULL DEFAULT 'https://example.com/',
    time_updated            INTEGER NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS session_ui_prefs;
