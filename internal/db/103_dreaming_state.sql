-- +goose Up
-- Dreaming: the at-most-once-every-~2-days prompt to defragment this
-- project's memory files. One singleton row per project DB holding when the
-- prompt was last shown, dismissed, or run to completion; eligibility is a
-- pure function of the newest of the three (see internal/session/dreaming_store.go).
CREATE TABLE dreaming_state (
    id                INTEGER PRIMARY KEY CHECK (id = 1),
    last_shown_at     INTEGER NOT NULL DEFAULT 0,
    last_dismissed_at INTEGER NOT NULL DEFAULT 0,
    last_completed_at INTEGER NOT NULL DEFAULT 0,
    time_updated      INTEGER NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS dreaming_state;
