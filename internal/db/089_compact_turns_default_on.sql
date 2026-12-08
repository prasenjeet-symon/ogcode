-- +goose Up
-- 088 added compact_turns defaulting to off; the switch is now on by default, so
-- installs that already ran 088 adopt the new default for the stored row.
UPDATE ui_prefs SET compact_turns = 1;

-- +goose Down
UPDATE ui_prefs SET compact_turns = 0;
