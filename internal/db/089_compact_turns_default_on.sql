-- +goose Up
-- 088 added compact_turns defaulting on (DEFAULT 1 for new rows); this brings
-- installs that already ran 088 onto that same default in their stored row.
UPDATE ui_prefs SET compact_turns = 1;

-- +goose Down
UPDATE ui_prefs SET compact_turns = 0;
