-- +goose Up
-- Machine-wide audio-analysis settings for the analyze_audio tool: which
-- engine runs by default ('auto' = native audio-input model first, falling
-- back to a dedicated speech-to-text model for files the native model cannot
-- take; 'native' / 'transcribe' pin one engine), the audio-input chat model,
-- and the dedicated transcription model. Empty model/provider means "auto"
-- for that engine (session model if it takes audio, else the first model a
-- provider serves that does; first Transcriber provider's transcription
-- model). Mirrors 078's image columns; 'voice_engine' (084) is the shape
-- precedent for the mode column.
ALTER TABLE ui_prefs ADD COLUMN audio_engine             TEXT NOT NULL DEFAULT 'auto';
ALTER TABLE ui_prefs ADD COLUMN audio_model              TEXT NOT NULL DEFAULT '';
ALTER TABLE ui_prefs ADD COLUMN audio_provider           TEXT NOT NULL DEFAULT '';
ALTER TABLE ui_prefs ADD COLUMN transcription_model      TEXT NOT NULL DEFAULT '';
ALTER TABLE ui_prefs ADD COLUMN transcription_provider   TEXT NOT NULL DEFAULT '';
-- Whether a model takes audio input natively, declared by the user on a
-- custom/listed row (the supports_images shape from 070: force-ON only, so a
-- catalogue or listing fact still answers for a model the user left alone).
ALTER TABLE model_preference ADD COLUMN supports_audio INTEGER NOT NULL DEFAULT 0;
-- Same flag on the persisted provider catalogue, so it survives a restart
-- exactly like supports_images does.
ALTER TABLE model_catalog ADD COLUMN supports_audio INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE model_catalog DROP COLUMN supports_audio;
ALTER TABLE model_preference DROP COLUMN supports_audio;
ALTER TABLE ui_prefs DROP COLUMN transcription_provider;
ALTER TABLE ui_prefs DROP COLUMN transcription_model;
ALTER TABLE ui_prefs DROP COLUMN audio_provider;
ALTER TABLE ui_prefs DROP COLUMN audio_model;
ALTER TABLE ui_prefs DROP COLUMN audio_engine;
