-- +goose Up
-- Machine-wide presentation preference: fold each turn's tool calls into one
-- activity line, leaving the plan, the answer and the changed files visible.
-- Stored beside the theme mode because both describe how the interface looks.
ALTER TABLE ui_prefs ADD COLUMN compact_turns INTEGER NOT NULL DEFAULT 1;

-- +goose Down
ALTER TABLE ui_prefs DROP COLUMN compact_turns;
