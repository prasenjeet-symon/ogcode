package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// voicePayload is the wire shape for the machine-wide TTS preference. The
// API key travels masked: a stored key is sent as the "__SET__" sentinel.
type voicePayload struct {
	Engine  string `json:"engine"`
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
	Voice   string `json:"voice"`
	APIKey  string `json:"apiKey,omitempty"`
}

func voicePayloadFromPref(p session.VoiceTTSPref) voicePayload {
	return voicePayload{
		Engine:  p.Engine,
		BaseURL: p.BaseURL,
		Model:   p.Model,
		Voice:   p.Voice,
		APIKey:  p.APIKey,
	}
}

// handleGetVoice reports the stored TTS preference (key masked).
func (s *Server) handleGetVoice(w http.ResponseWriter, r *http.Request) {
	pref, err := session.GetVoiceTTS(s.globalDB)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read voice settings"})
		return
	}
	writeJSON(w, http.StatusOK, voicePayloadFromPref(session.MaskedVoiceTTS(pref)))
}

// handleSetVoice stores the TTS preference. A masked sentinel key means the
// caller echoed back the redacted value, so the stored key is preserved.
func (s *Server) handleSetVoice(w http.ResponseWriter, r *http.Request) {
	var req voicePayload
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	pref := session.VoiceTTSPref{
		Engine:  req.Engine,
		BaseURL: req.BaseURL,
		Model:   req.Model,
		Voice:   req.Voice,
		APIKey:  req.APIKey,
	}
	if req.APIKey == "" || req.APIKey == session.MaskedAPIKey {
		existing, err := session.GetVoiceTTS(s.globalDB)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read voice settings"})
			return
		}
		pref.APIKey = existing.APIKey
	}
	if err := session.SetVoiceTTS(s.globalDB, pref); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save voice settings"})
		return
	}
	stored, err := session.GetVoiceTTS(s.globalDB)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read voice settings"})
		return
	}
	writeJSON(w, http.StatusOK, voicePayloadFromPref(session.MaskedVoiceTTS(stored)))
}

// voiceSpeechRequest is the body POSTed to /api/voice/speech.
type voiceSpeechRequest struct {
	Text string `json:"text"`
}

// handleVoiceSpeech proxies text to the configured OpenAI-compatible
// /audio/speech endpoint and streams the audio bytes back. The browser cannot
// reach endpoints like http://localhost:11434 directly (mixed content / host
// sandboxing), and the key must never leave the server, so the server fans
// out here. Works with OpenAI, Ollama (e.g. model "phonon"), ElevenLabs and
// any other server speaking the audio/speech shape.
func (s *Server) handleVoiceSpeech(w http.ResponseWriter, r *http.Request) {
	var req voiceSpeechRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "text is required"})
		return
	}
	if len(text) > 2000 {
		text = text[:2000]
	}

	pref, err := session.GetVoiceTTS(s.globalDB)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read voice settings"})
		return
	}
	if pref.Engine != session.VoiceEngineOpenAI || strings.TrimSpace(pref.BaseURL) == "" || strings.TrimSpace(pref.Model) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "voice endpoint is not configured"})
		return
	}

	body, _ := json.Marshal(map[string]string{
		"model":           pref.Model,
		"input":           text,
		"voice":           pref.Voice,
		"response_format": "wav",
	})
	endpoint := strings.TrimRight(pref.BaseURL, "/") + "/audio/speech"
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to build speech request"})
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	if pref.APIKey != "" {
		upReq.Header.Set("Authorization", "Bearer "+pref.APIKey)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	upResp, err := client.Do(upReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "speech endpoint unreachable: " + err.Error()})
		return
	}
	defer upResp.Body.Close()
	const maxAudioBytes = 10 << 20
	audio, err := io.ReadAll(io.LimitReader(upResp.Body, maxAudioBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to read speech response"})
		return
	}
	if upResp.StatusCode < 200 || upResp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(audio))
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "speech endpoint returned " + upResp.Status + ": " + snippet})
		return
	}
	if len(audio) > maxAudioBytes {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "speech response too large"})
		return
	}
	contentType := upResp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "audio/wav"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(audio)))
	w.WriteHeader(http.StatusOK)
	w.Write(audio)
}
