-- +goose Up
-- The right-hand Browser panel's fold state, beside the left-hand panels in
-- project_ui_prefs (migration 080). Default 0 = expanded, matching its first
-- appearance; the panel mounts open only when the user opens it.
ALTER TABLE project_ui_prefs ADD COLUMN browser_panel_collapsed INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE project_ui_prefs DROP COLUMN browser_panel_collapsed;
