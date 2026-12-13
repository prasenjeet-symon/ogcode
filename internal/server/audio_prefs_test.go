package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// transcribingStub is a provider that both lists chat models and serves
// /audio/transcriptions — the shape the transcription picker needs.
type transcribingStub struct {
	stubProvider
}

func (s transcribingStub) TranscribeAudio(_ context.Context, _ provider.AudioTranscriptionRequest) (provider.AudioTranscription, error) {
	return provider.AudioTranscription{Text: "ok"}, nil
}

// TestAudioPrefsEndpoints pins the audio section's route the way
// TestImageModelEndpoints pins the image one: round-trip, the capability
// gates (non-audio model 400 on the native row, non-Transcriber provider
// 400 on the transcription row), all-or-nothing persistence, and unknown
// engine normalising to auto.
func TestAudioPrefsEndpoints(t *testing.T) {
	srv := newTestServer(t)
	srv.registry.ReplaceProviders(map[string]provider.Provider{
		"test": transcribingStub{stubProvider{id: "test", models: []provider.ModelInfo{
			{ID: "ear-model", ProviderID: "test", SupportsAudio: true},
			{ID: "chat-only", ProviderID: "test"},
		}}},
		"plain": stubProvider{id: "plain", models: []provider.ModelInfo{
			{ID: "plain-ear", ProviderID: "plain", SupportsAudio: true},
		}},
	})
	mux := srv.routes()

	post := func(body session.AudioPrefs) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/audio-prefs", bytes.NewReader(b)))
		return rec
	}
	get := func() session.AudioPrefs {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/audio-prefs", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/audio-prefs = %d (%s), want 200", rec.Code, rec.Body.String())
		}
		var pref session.AudioPrefs
		if err := json.NewDecoder(rec.Body).Decode(&pref); err != nil {
			t.Fatalf("decode GET: %v", err)
		}
		return pref
	}

	// Default: auto engine, both pickers empty.
	if pref := get(); pref.Engine != "auto" || pref.AudioModel != "" || pref.TranscriptionModel != "" {
		t.Fatalf("initial prefs = %+v, want auto with empty pickers", pref)
	}

	// Round-trip a full section in one save.
	rec := post(session.AudioPrefs{
		Engine:             "native",
		AudioModel:         "ear-model",
		AudioProvider:      "test",
		TranscriptionModel: "gpt-transcribe",
		TranscriptionProv:  "test",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST valid = %d (%s), want 200", rec.Code, rec.Body.String())
	}
	if pref := get(); pref.Engine != "native" || pref.AudioModel != "ear-model" || pref.AudioProvider != "test" ||
		pref.TranscriptionModel != "gpt-transcribe" || pref.TranscriptionProv != "test" {
		t.Fatalf("round-trip prefs = %+v, want the saved section", pref)
	}

	// A model that cannot take audio input is refused — and persists
	// nothing (the previous section survives untouched).
	rec = post(session.AudioPrefs{
		Engine:        "transcribe",
		AudioModel:    "chat-only",
		AudioProvider: "test",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST non-audio model = %d (%s), want 400", rec.Code, rec.Body.String())
	}
	if pref := get(); pref.Engine != "native" || pref.AudioModel != "ear-model" {
		t.Fatalf("after rejected POST prefs = %+v, want the previous section unchanged", pref)
	}

	// An unserved model is refused the same way.
	rec = post(session.AudioPrefs{AudioModel: "ghost-model", AudioProvider: "test"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST unserved model = %d (%s), want 400", rec.Code, rec.Body.String())
	}
	if pref := get(); pref.AudioModel != "ear-model" {
		t.Fatalf("after unserved POST prefs = %+v, want unchanged", pref)
	}

	// A transcription model on a provider that cannot transcribe is refused.
	rec = post(session.AudioPrefs{
		TranscriptionModel: "gpt-transcribe",
		TranscriptionProv:  "plain",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST non-Transcriber provider = %d (%s), want 400", rec.Code, rec.Body.String())
	}
	if pref := get(); pref.TranscriptionModel != "gpt-transcribe" || pref.TranscriptionProv != "test" {
		t.Fatalf("after non-Transcriber POST prefs = %+v, want unchanged", pref)
	}

	// A chat model cannot pose as the transcription picker.
	rec = post(session.AudioPrefs{TranscriptionModel: "ear-model", TranscriptionProv: "test"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST chat model as transcription = %d (%s), want 400", rec.Code, rec.Body.String())
	}

	// An unknown engine normalises to auto and clearing a picker clears
	// only that picker.
	rec = post(session.AudioPrefs{
		Engine:             "bogus",
		TranscriptionModel: "gpt-transcribe",
		TranscriptionProv:  "test",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST unknown engine = %d (%s), want 200 (normalised)", rec.Code, rec.Body.String())
	}
	if pref := get(); pref.Engine != "auto" {
		t.Fatalf("engine after bogus POST = %q, want auto", pref.Engine)
	}
	if pref := get(); pref.AudioModel != "" || pref.AudioProvider != "" {
		t.Fatalf("audio picker after clear = %+v, want empty", pref)
	}
}

// Transcription ids ride /api/models marked Transcription (the picker’s
// source) and never as chat models; supportsAudio is listed beside
// supportsImages.
func TestModelsListingCarriesAudioFlags(t *testing.T) {
	srv := newTestServer(t)
	srv.registry.ReplaceProviders(map[string]provider.Provider{
		"test": transcribingStub{stubProvider{id: "test", models: []provider.ModelInfo{
			{ID: "ear-model", ProviderID: "test", SupportsAudio: true, ActiveByDefault: true},
			{ID: "whisper-1", ProviderID: "test", ActiveByDefault: true},
		}}},
	})
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/models = %d, want 200", rec.Code)
	}
	var models []struct {
		ID            string `json:"id"`
		SupportsAudio bool   `json:"supportsAudio"`
		Transcription bool   `json:"transcription"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &models); err != nil {
		t.Fatalf("decode models: %v", err)
	}
	type audioFlags struct {
		SupportsAudio bool `json:"supportsAudio"`
		Transcription bool `json:"transcription"`
	}
	byID := map[string]audioFlags{}
	for _, m := range models {
		byID[m.ID] = audioFlags{SupportsAudio: m.SupportsAudio, Transcription: m.Transcription}
	}
	if e, ok := byID["ear-model"]; !ok || !e.SupportsAudio || e.Transcription {
		t.Fatalf("ear-model entry = %+v (present %v), want a chat entry with supportsAudio", e, ok)
	}
	// whisper-1 as listed by the stub is a transcription id: it must not
	// appear as a chat entry — only the marked Transcription entries (one
	// per serverd id) carry it.
	for _, m := range models {
		if m.ID == "whisper-1" && !m.Transcription {
			t.Fatalf("whisper-1 listed as a chat model: %+v", m)
		}
	}
	found := false
	for _, m := range models {
		if m.ID == "whisper-1" && m.Transcription {
			found = true
		}
	}
	if !found {
		t.Fatalf("no Transcription-marked whisper-1 entry in %+v", models)
	}
}
