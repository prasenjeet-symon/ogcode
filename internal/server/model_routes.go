package server

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

func (s *Server) handleSetModelPreference(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID          string `json:"id"`
		ProviderID  string `json:"providerId"`
		DisplayName string `json:"displayName"`
		Enabled     bool   `json:"enabled"`
		IsCustom    bool   `json:"isCustom"`
		Collection  string `json:"collection"`
		// What the user knows about the model — a window, output ceiling, price
		// and image support that stand in for, and win over, whatever a catalogue
		// or a provider's listing says. Zero means "not configured", so those
		// facts still answer.
		ContextWindow       int      `json:"contextWindow"`
		MaxOutputTokens     int      `json:"maxOutputTokens"`
		InputPricePerM      float64  `json:"inputPricePerM"`
		OutputPricePerM     float64  `json:"outputPricePerM"`
		CacheReadPricePerM  float64  `json:"cacheReadPricePerM"`
		CacheWritePricePerM float64  `json:"cacheWritePricePerM"`
		SupportsImages      bool     `json:"supportsImages"`
		SupportsAudio       bool     `json:"supportsAudio"`
		Efforts             []string `json:"efforts"`
		DefaultEffort       string   `json:"defaultEffort"`
		EffortField         string   `json:"effortField"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if input.ID == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}

	// A dedicated speech-to-text id is not a chat model: it is never added
	// here as a custom model nor overridden as one — the Audio settings'
	// transcription picker is its surface (it rides /audio/transcriptions,
	// not chat completions).
	if provider.IsTranscriptionModel(input.ID) {
		http.Error(w, "transcription models are not chat models — pick one in Settings → General → Audio (\"Transcription model\")", http.StatusBadRequest)
		return
	}

	// For custom models, validate provider exists
	if input.IsCustom {
		if input.ProviderID == "" {
			http.Error(w, "providerId is required for custom models", http.StatusBadRequest)
			return
		}
		if s.registry.Get(input.ProviderID) == nil {
			http.Error(w, "provider not available", http.StatusBadRequest)
			return
		}
	}

	now := session.Now()
	pref := &session.ModelPreference{
		ID:                  input.ID,
		Enabled:             input.Enabled,
		ProviderID:          input.ProviderID,
		DisplayName:         input.DisplayName,
		IsCustom:            input.IsCustom,
		Collection:          input.Collection,
		ContextWindow:       input.ContextWindow,
		MaxOutputTokens:     input.MaxOutputTokens,
		InputPricePerM:      input.InputPricePerM,
		OutputPricePerM:     input.OutputPricePerM,
		CacheReadPricePerM:  input.CacheReadPricePerM,
		CacheWritePricePerM: input.CacheWritePricePerM,
		SupportsImages:      input.SupportsImages,
		SupportsAudio:       input.SupportsAudio,
		Efforts:             input.Efforts,
		DefaultEffort:       input.DefaultEffort,
		EffortField:         input.EffortField,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	// Model preferences (custom definitions + enable/disable) are stored in the
	// global config DB so a custom model added in one project is available in all.
	if err := session.SetModelPreference(s.globalDB, pref); err != nil {
		slog.Error("set model preference", "err", err)
		http.Error(w, "failed to save preference", http.StatusInternalServerError)
		return
	}

	// Tell the registry what the user configured before answering, so the list
	// this response carries already reflects it.
	s.registerModelConfig(pref)
	if pref.IsCustom {
		slog.Info("registered custom model", "id", pref.ID, "provider", pref.ProviderID, "collection", pref.Collection,
			"contextWindow", pref.ContextWindow, "maxOutputTokens", pref.MaxOutputTokens)
	}

	// Re-fetch models to return updated list
	s.handleModels(w, r)
}

// registerModelConfig hands the registry what the user configured about a model,
// from a preference row. A custom model's record is its whole definition — it is
// not in any catalogue, so the user's figures are all there is. On a model a
// catalogue or a provider already lists the same facts are an override layered
// over theirs: routing, naming and every field the user left alone still answer
// exactly as before, and a record that configures nothing is no override at all
// (the user cleared it). The registry is the one copy of these numbers, so the
// loop's request path, the context meter and price accounting cannot disagree.
func (s *Server) registerModelConfig(p *session.ModelPreference) {
	info := provider.CustomModelInfo{
		ProviderID:          p.ProviderID,
		ContextWindow:       p.ContextWindow,
		MaxOutputTokens:     p.MaxOutputTokens,
		InputPricePerM:      p.InputPricePerM,
		OutputPricePerM:     p.OutputPricePerM,
		CacheReadPricePerM:  p.CacheReadPricePerM,
		CacheWritePricePerM: p.CacheWritePricePerM,
		SupportsImages:      p.SupportsImages,
		SupportsAudio:       p.SupportsAudio,
		Efforts:             p.Efforts,
		DefaultEffort:       p.DefaultEffort,
		EffortField:         p.EffortField,
	}
	if p.IsCustom {
		s.registry.RegisterCustomModelInfo(p.ID, info)
		return
	}
	s.registry.SetModelOverride(p.ID, info)
}

func (s *Server) handleDeleteModelPreference(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	providerID := r.URL.Query().Get("providerId")

	// Only allow deleting custom models. Match the provider too when the
	// caller said which: the same id can exist as a listed row under another
	// provider, and first-match-by-id alone would misclassify it.
	prefs, _ := session.GetModelPreferences(s.globalDB)
	var isCustom bool
	for _, p := range prefs {
		if p.ID == id && (providerID == "" || p.ProviderID == providerID) {
			isCustom = p.IsCustom
			break
		}
	}
	if !isCustom {
		http.Error(w, "can only delete custom models", http.StatusBadRequest)
		return
	}

	if err := session.DeleteModelPreference(s.globalDB, id, providerID); err != nil {
		slog.Error("delete model preference", "err", err)
		http.Error(w, "failed to delete preference", http.StatusInternalServerError)
		return
	}

	s.registry.UnregisterCustomModel(id)
	slog.Info("unregistered custom model", "id", id)

	w.WriteHeader(http.StatusNoContent)
}

// handleGetBackgroundModel returns the machine-wide model override for
// behind-the-scenes LLM tasks. Empty model means "inherit from active session".
func (s *Server) handleGetBackgroundModel(w http.ResponseWriter, r *http.Request) {
	pref, err := session.GetBackgroundModel(s.globalDB)
	if err != nil {
		slog.Error("get background model", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read background model"})
		return
	}
	writeJSON(w, http.StatusOK, pref)
}

// handleSetBackgroundModel updates the machine-wide model override for
// behind-the-scenes LLM tasks. An empty model clears the override so tasks
// inherit from the active session.
func (s *Server) handleSetBackgroundModel(w http.ResponseWriter, r *http.Request) {
	var req session.BackgroundModelPref
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	// Reject a model nothing serves rather than persisting it: every
	// behind-the-scenes call stamped with it would fail, and the feature is
	// meant to degrade to the session's model, not to break those calls.
	if req.Model != "" && s.registry != nil && !s.registry.ModelAvailable(req.Model, req.ProviderID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model not available"})
		return
	}
	if err := session.SetBackgroundModel(s.globalDB, req.Model, req.ProviderID); err != nil {
		slog.Error("set background model", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save background model"})
		return
	}
	pref, err := session.GetBackgroundModel(s.globalDB)
	if err != nil {
		slog.Error("get background model after save", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read background model"})
		return
	}
	slog.Info("updated background model preference", "model", pref.Model, "provider", pref.ProviderID)
	writeJSON(w, http.StatusOK, pref)
}

// resolveBackgroundModel returns the (model, providerID) to use for a
// behind-the-scenes LLM call: when the user has configured a background model
// that a registered provider actually serves, that choice overrides the
// inherited session model; otherwise the inherited (model, providerID) is used.
// A model nothing serves is treated as unset — the feature degrades to the
// session's model instead of failing every call it was stamped onto.
func (s *Server) resolveBackgroundModel(inheritedModel, inheritedProvider string) (string, string) {
	if s.globalDB != nil {
		if pref, err := session.GetBackgroundModel(s.globalDB); err == nil && pref.Model != "" {
			if s.registry == nil || s.registry.ModelAvailable(pref.Model, pref.ProviderID) {
				return pref.Model, pref.ProviderID
			}
		}
	}
	return inheritedModel, inheritedProvider
}

// handleGetImageModel returns the machine-wide image-analysis model override
// for the analyze_image tool. Empty model means "inherit from active session".
func (s *Server) handleGetImageModel(w http.ResponseWriter, r *http.Request) {
	pref, err := session.GetImageModel(s.globalDB)
	if err != nil {
		slog.Error("get image model", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read image model"})
		return
	}
	writeJSON(w, http.StatusOK, pref)
}

// handleSetImageModel updates the machine-wide image-analysis model override.
// An empty model clears the override so analyze_image inherits from the active
// session. Like the background preference, a model nothing serves is rejected
// rather than persisted; a model that cannot accept images is rejected too —
// the whole point of the setting is to hand the vision pipeline a
// vision-capable model.
func (s *Server) handleSetImageModel(w http.ResponseWriter, r *http.Request) {
	var req session.ImageModelPref
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	// Reject a model nothing serves rather than persisting it: every image
	// analysis stamped with it would fail, and the feature is meant to degrade
	// to the session's model, not to break those calls.
	if req.Model != "" && s.registry != nil && !s.registry.ModelAvailable(req.Model, req.ProviderID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model not available"})
		return
	}
	// Vision capability is mandatory for the image preference: a chosen model
	// that cannot see would turn every analyze_image call into an error deeper
	// in the pipeline, so the settings screen refuses it up front. The answer
	// comes from the same catalogue/user/listing rule /api/models uses.
	if req.Model != "" && s.registry != nil {
		if !s.registry.ModelSupportsImagesOn(req.ProviderID, req.Model) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model must support images"})
			return
		}
	}
	if err := session.SetImageModel(s.globalDB, req.Model, req.ProviderID); err != nil {
		slog.Error("set image model", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save image model"})
		return
	}
	pref, err := session.GetImageModel(s.globalDB)
	if err != nil {
		slog.Error("get image model after save", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read image model"})
		return
	}
	slog.Info("updated image model preference", "model", pref.Model, "provider", pref.ProviderID)
	writeJSON(w, http.StatusOK, pref)
}

// handleGetAudioPrefs returns the machine-wide audio settings for the
// analyze_audio tool: the engine mode and the model each engine uses.
// Empty pickers mean auto for that engine.
func (s *Server) handleGetAudioPrefs(w http.ResponseWriter, r *http.Request) {
	pref, err := session.GetAudioPrefs(s.globalDB)
	if err != nil {
		slog.Error("get audio prefs", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read audio prefs"})
		return
	}
	writeJSON(w, http.StatusOK, pref)
}

// handleSetAudioPrefs updates the whole audio section in one save — the
// settings screen writes engine mode and both pickers together, so the
// validation is all-or-nothing: a rejected POST persists nothing. The
// gates mirror handleSetImageModel: an unserved model is rejected, a
// native audio model that cannot take audio input is rejected, and a
// transcription model whose provider does not serve /audio/transcriptions
// (or does not serve that id) is rejected. An unknown engine value
// normalises to "auto" on the way in, exactly as it reads back out, so a
// hand-edited or stale client can never wedge the tool.
func (s *Server) handleSetAudioPrefs(w http.ResponseWriter, r *http.Request) {
	var req session.AudioPrefs
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	req.Engine = session.NormalizeAudioEngine(req.Engine)
	if s.registry != nil {
		if req.AudioModel != "" {
			if !s.registry.ModelAvailable(req.AudioModel, req.AudioProvider) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model not available"})
				return
			}
			// Provider-scoped: a model audio-capable on ANOTHER provider must
			// not vouch for it here (rank-aware picking downstream disagrees
			// with a cross-provider leak).
			if provider.IsTranscriptionModel(req.AudioModel) || !s.registry.ModelSupportsAudioOn(req.AudioProvider, req.AudioModel) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model must support audio input"})
				return
			}
		}
		if req.TranscriptionModel != "" {
			if !provider.IsTranscriptionModel(req.TranscriptionModel) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "not a transcription model"})
				return
			}
			pid := req.TranscriptionProv
			if pid == "" {
				if fp := s.registry.FirstTranscriber(); fp != nil {
					pid = fp.ID()
				}
			}
			// A cached definitive probe verdict (this process already POSTed
			// /audio/transcriptions and got a model-not-found) refuses the
			// pick up front rather than failing every later call; unknown
			// verdicts stay permissive (the pipeline probes at first use).
			if ok, known := s.registry.TranscriptionEndpointOK(pid, req.TranscriptionModel); known && !ok {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "provider cannot transcribe audio"})
				return
			}
			serves := false
			for _, id := range s.registry.TranscriptionModelsOn(pid) {
				if id == req.TranscriptionModel {
					serves = true
					break
				}
			}
			if !serves {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "provider cannot transcribe audio"})
				return
			}
		}
	}
	if err := session.SetAudioPrefs(s.globalDB, req); err != nil {
		slog.Error("set audio prefs", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save audio prefs"})
		return
	}
	pref, err := session.GetAudioPrefs(s.globalDB)
	if err != nil {
		slog.Error("get audio prefs after save", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read audio prefs"})
		return
	}
	slog.Info("updated audio prefs", "engine", pref.Engine, "audioModel", pref.AudioModel, "transcriptionModel", pref.TranscriptionModel)
	writeJSON(w, http.StatusOK, pref)
}
