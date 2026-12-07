-- +goose Up
-- Machine-wide TTS voice for spoken turn summaries. Engine 'browser' is the
-- built-in speechSynthesis path (no network); engine 'openai' proxies through
-- POST /api/voice/speech to any OpenAI-compatible /audio/speech endpoint
-- (Ollama, OpenAI, ElevenLabs, ...). Empty base_url/model means unconfigured.
ALTER TABLE ui_prefs ADD COLUMN voice_engine   TEXT NOT NULL DEFAULT 'browser';
ALTER TABLE ui_prefs ADD COLUMN voice_base_url TEXT NOT NULL DEFAULT '';
ALTER TABLE ui_prefs ADD COLUMN voice_model    TEXT NOT NULL DEFAULT '';
ALTER TABLE ui_prefs ADD COLUMN voice_voice    TEXT NOT NULL DEFAULT '';
ALTER TABLE ui_prefs ADD COLUMN voice_api_key  TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE ui_prefs DROP COLUMN voice_api_key;
ALTER TABLE ui_prefs DROP COLUMN voice_voice;
ALTER TABLE ui_prefs DROP COLUMN voice_model;
ALTER TABLE ui_prefs DROP COLUMN voice_base_url;
ALTER TABLE ui_prefs DROP COLUMN voice_engine;
