-- +goose Up
-- One-time probing: record that a modality was ATTEMPTED even when the probe
-- was inconclusive (rate limit, auth, timeout, gateway error text the
-- classifier does not recognise, empty reply...).
--
-- Before this migration a definitive verdict was the only thing ever
-- persisted, so every model whose probe came back inconclusive stayed
-- "uncertain" forever and was re-pinged by the background sweep on EVERY
-- server restart / project open and by the lazy loop probe on use — a
-- 348-target sweep that learned one verdict and burned hundreds of probe
-- requests per boot, over and over.
--
-- images_attempted_at / audio_attempted_at stamp the one allowed attempt
-- per modality. Readers treat a stamped attempt exactly like a settled
-- verdict for DECIDING whether to probe again (never re-probe); the
-- capability ANSWERS still come from catalogue/listing/name-heuristic
-- because an attempt carries no verdict. The manual capability clear
-- (POST /api/models/capability/clear) deletes the row, which is the one
-- sanctioned way to ask for a fresh probe.
--
-- Legacy audio rows written by the pre-canary acceptance probe
-- (audio_probe_method = '' with a timestamp) are NOT attempts under this
-- scheme: they were written by the old probe and the sweep's job of
-- re-probing them with the canary protocol is preserved by the code
-- (AudioVerdictVerified gate), not by this column.
ALTER TABLE model_capability ADD COLUMN images_attempted_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE model_capability ADD COLUMN audio_attempted_at  INTEGER NOT NULL DEFAULT 0;
-- Rows that already carry a definitive verdict necessarily used their one
-- attempt; stamp it so the invariant "verdict ⇒ attempted" holds for every
-- reader, present and future.
UPDATE model_capability SET images_attempted_at = probed_at
 WHERE images_probed = 1 AND images_attempted_at = 0;
UPDATE model_capability SET audio_attempted_at = supports_audio_probed_at
 WHERE supports_audio_probed_at > 0 AND audio_probe_method <> '' AND audio_attempted_at = 0;

-- +goose Down
ALTER TABLE model_capability DROP COLUMN audio_attempted_at;
ALTER TABLE model_capability DROP COLUMN images_attempted_at;
