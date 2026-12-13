-- +goose Up
-- Audio probe method, and the invalidation of acceptance-only audio verdicts.
--
-- Before this migration the audio probe sent a silent sine burst beside
-- "Reply with: ok": any endpoint that merely TOLERATED the audio part
-- (a gateway silently stripping unknown parts, a text-only model behind a
-- permissive router) was recorded as audio-capable. Those "yes" rows are
-- lies of unknown scope, and they outrank catalogue/listing in every
-- reader — Amazon Ergo via OGX being the observed case.
--
-- The strengthened probe (provider.ProbeAudioSupport, probe_audio.go) is
-- content-verified: the model must repeat a code word + digit sequence
-- that exists ONLY in the spoken clip. Rows written by it carry
-- audio_probe_method = 'canary'. Every pre-existing audio verdict is
-- method '' (acceptance-only) and is re-probed:
--
--   - a legacy "yes" no longer outranks catalogue/listing (readers gate
--     on method, below), and the sweep re-probes it (the write stamps the
--     new method). supports_audio_probed_at is left as-is: the timestamp
--     still records when SOME verdict was reached, and the method column
--     says how much to trust it.
--   - Legacy "no" rows (capability refusals) were reliable under the old
--     probe too — a refusal is a refusal — so they keep their verdict but
--     gain method 'refusal', which readers treat as verified.
--
-- Readers: an audio verdict counts as PROBED-VERIFIED iff
-- audio_probe_method IN ('canary','refusal'). '' (legacy) verdicts are
-- advisory only: below catalogue/listing, above nothing. The sweep treats
-- a legacy "yes" as still-uncertain and re-probes it; a legacy
-- refusal-method "no" settles the question.
ALTER TABLE model_capability ADD COLUMN audio_probe_method TEXT NOT NULL DEFAULT '';
UPDATE model_capability SET audio_probe_method = 'refusal'
 WHERE supports_audio_probed_at > 0 AND supports_audio = 0;

-- +goose Down
ALTER TABLE model_capability DROP COLUMN audio_probe_method;
