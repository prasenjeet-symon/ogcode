package session

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

// Voice engine ids for spoken turn summaries: the browser's built-in
// speechSynthesis voice, or any OpenAI-compatible /audio/speech endpoint
// (Ollama, OpenAI, ElevenLabs, ...) named by base URL + model + voice.
const (
	VoiceEngineBrowser = "browser"
	VoiceEngineOpenAI  = "openai"
)

// VoiceTTSPref holds the machine-wide text-to-speech voice for spoken turn
// summaries. Engine "browser" speaks locally; engine "openai" sends the text
// to BaseURL + "/audio/speech" with Model and Voice. Empty BaseURL/Model
// means the endpoint is unconfigured and the browser voice is used.
type VoiceTTSPref struct {
	Engine  string `json:"engine"`
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
	Voice   string `json:"voice"`
	APIKey  string `json:"apiKey"`
}

// normalizeVoiceEngine collapses a caller-supplied engine to a known value,
// defaulting to the browser voice.
func normalizeVoiceEngine(engine string) string {
	if strings.TrimSpace(strings.ToLower(engine)) == VoiceEngineOpenAI {
		return VoiceEngineOpenAI
	}
	return VoiceEngineBrowser
}

// GetVoiceTTS returns the stored machine-wide TTS voice preference, defaulting
// to the browser voice when nothing is stored yet.
func GetVoiceTTS(database *db.DB) (VoiceTTSPref, error) {
	if database == nil {
		return VoiceTTSPref{Engine: VoiceEngineBrowser}, nil
	}
	var pref VoiceTTSPref
	err := database.QueryRow(`SELECT voice_engine, voice_base_url, voice_model, voice_voice, voice_api_key FROM ui_prefs WHERE id = 1`).
		Scan(&pref.Engine, &pref.BaseURL, &pref.Model, &pref.Voice, &pref.APIKey)
	if err == sql.ErrNoRows {
		return VoiceTTSPref{Engine: VoiceEngineBrowser}, nil
	}
	if err != nil {
		return VoiceTTSPref{}, fmt.Errorf("get voice tts: %w", err)
	}
	pref.Engine = normalizeVoiceEngine(pref.Engine)
	pref.BaseURL = strings.TrimSpace(pref.BaseURL)
	pref.Model = strings.TrimSpace(pref.Model)
	pref.Voice = strings.TrimSpace(pref.Voice)
	return pref, nil
}

// SetVoiceTTS upserts the machine-wide TTS voice preference on the singleton
// ui_prefs row.
func SetVoiceTTS(database *db.DB, pref VoiceTTSPref) error {
	if database == nil {
		return nil
	}
	pref.Engine = normalizeVoiceEngine(pref.Engine)
	pref.BaseURL = strings.TrimSpace(pref.BaseURL)
	pref.Model = strings.TrimSpace(pref.Model)
	pref.Voice = strings.TrimSpace(pref.Voice)
	_, err := database.Exec(`
		INSERT INTO ui_prefs (id, voice_engine, voice_base_url, voice_model, voice_voice, voice_api_key, time_updated)
		VALUES (1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			voice_engine   = excluded.voice_engine,
			voice_base_url = excluded.voice_base_url,
			voice_model    = excluded.voice_model,
			voice_voice    = excluded.voice_voice,
			voice_api_key  = excluded.voice_api_key,
			time_updated   = excluded.time_updated
	`, pref.Engine, pref.BaseURL, pref.Model, pref.Voice, pref.APIKey, Now())
	if err != nil {
		return fmt.Errorf("set voice tts: %w", err)
	}
	return nil
}

// MaskedVoiceTTS returns a copy with the API key replaced by the mask sentinel
// so it can be sent to the UI without leaking the real value.
func MaskedVoiceTTS(p VoiceTTSPref) VoiceTTSPref {
	if p.APIKey != "" {
		p.APIKey = MaskedAPIKey
	}
	return p
}
