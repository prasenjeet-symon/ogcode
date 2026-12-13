-- +goose Up
-- Probed audio support, beside the image verdict the 023 table already carries:
-- whether the model accepted a native audio part when probed, and when. The row
-- stays keyed by model_id alone (the learned-window and image-probe upserts are
-- model-shaped); provider_id records which endpoint a verdict was probed ON, so
-- a same-id model served elsewhere can be told apart by the readers that care.
-- images_probed separates "an image verdict exists" from probed_at, which the
-- learned-window writer also bumps — an audio-only row must not read as a
-- probed image "no".
ALTER TABLE model_capability ADD COLUMN provider_id             TEXT NOT NULL DEFAULT '';
ALTER TABLE model_capability ADD COLUMN supports_audio         INTEGER NOT NULL DEFAULT 0;
ALTER TABLE model_capability ADD COLUMN supports_audio_probed_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE model_capability ADD COLUMN images_probed          INTEGER NOT NULL DEFAULT 0;
-- A row with context_window = 0 can only have been written by the image probe
-- (the learn helper always writes a positive window), so its verdict is real.
-- Rows with a learned window are ambiguous (probe-then-learn vs learn-only);
-- they stay images_probed = 0 and resolveImageSupport re-probes once, lazily.
UPDATE model_capability SET images_probed = 1 WHERE probed_at > 0 AND context_window = 0;

-- +goose Down
ALTER TABLE model_capability DROP COLUMN images_probed;
ALTER TABLE model_capability DROP COLUMN supports_audio_probed_at;
ALTER TABLE model_capability DROP COLUMN supports_audio;
ALTER TABLE model_capability DROP COLUMN provider_id;
