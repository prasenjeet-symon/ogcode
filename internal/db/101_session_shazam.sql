-- +goose Up
-- Shazam mode, per session: when on, the agent-callable compact_context tool
-- is withheld for this session's turns (no wire tool, no prompt section, no
-- read-pressure reminders naming it) and context is only ever reclaimed by
-- the loop's automatic overflow compaction. Off (the default) offers
-- compact_context automatically. Stored as INTEGER 0/1 like compact_turns.
ALTER TABLE session ADD COLUMN shazam INTEGER NOT NULL DEFAULT 0;

-- The machine-wide default a new session starts in (last toggle anywhere
-- wins, like the stored permission mode): off until Shazam is switched on
-- once. Lives on ui_prefs beside compact_turns, which it mirrors.
ALTER TABLE ui_prefs ADD COLUMN session_shazam INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE ui_prefs DROP COLUMN session_shazam;
ALTER TABLE session DROP COLUMN shazam;
