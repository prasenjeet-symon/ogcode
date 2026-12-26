-- +goose Up
-- The Changes panel's fold state in session_ui_prefs (migration 105). Default
-- 1 = collapsed, matching the Browser panel's resting behaviour.
ALTER TABLE session_ui_prefs ADD COLUMN changes_panel_collapsed INTEGER NOT NULL DEFAULT 1;

-- +goose Down
ALTER TABLE session_ui_prefs DROP COLUMN changes_panel_collapsed;
