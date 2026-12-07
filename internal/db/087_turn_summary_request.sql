-- +goose Up
-- The user message that opened the summarized turn, so a resumed turn replaces
-- its earlier row instead of adding a second one. '' on older rows.
ALTER TABLE turn_summary ADD COLUMN request_id TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE turn_summary DROP COLUMN request_id;
