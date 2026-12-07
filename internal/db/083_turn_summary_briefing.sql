-- +goose Up
-- Spoken briefing alongside the continuity summary: one extra LLM output per
-- turn, phrased for text-to-speech, delivered to the client as turn.briefing.
-- Existing rows default to '' (pre-briefing turns simply have no briefing).
ALTER TABLE turn_summary ADD COLUMN briefing TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE turn_summary DROP COLUMN briefing;
