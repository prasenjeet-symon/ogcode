package server

import (
	"encoding/json"
	"net/http"

	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// appearancePayload is the wire shape for the machine-wide UI preferences.
type appearancePayload struct {
	Mode         string `json:"mode"`
	CompactTurns bool   `json:"compactTurns"`
}

// appearancePatch is a partial update: a field left out of the request keeps its
// stored value, so saving the theme cannot silently reset the compact-turn
// switch (and the reverse).
type appearancePatch struct {
	Mode         *string `json:"mode"`
	CompactTurns *bool   `json:"compactTurns"`
}

// currentAppearance reads both machine-wide preferences; the theme mode falls
// back to "system" when nothing is stored.
func (s *Server) currentAppearance() (appearancePayload, error) {
	mode, err := session.GetThemeMode(s.globalDB)
	if err != nil {
		return appearancePayload{}, err
	}
	compact, err := session.GetCompactTurns(s.globalDB)
	if err != nil {
		return appearancePayload{}, err
	}
	return appearancePayload{Mode: mode, CompactTurns: compact}, nil
}

// handleGetAppearance reports the stored UI preferences. They are global (one
// machine-wide choice), so they are read from the global config DB.
func (s *Server) handleGetAppearance(w http.ResponseWriter, r *http.Request) {
	payload, err := s.currentAppearance()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read appearance"})
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// handleSetAppearance stores the theme mode and/or the compact-turn switch,
// normalising the mode to a known value.
func (s *Server) handleSetAppearance(w http.ResponseWriter, r *http.Request) {
	var req appearancePatch
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if req.Mode != nil {
		if err := session.SetThemeMode(s.globalDB, session.NormalizeThemeMode(*req.Mode)); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save appearance"})
			return
		}
	}
	if req.CompactTurns != nil {
		if err := session.SetCompactTurns(s.globalDB, *req.CompactTurns); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save appearance"})
			return
		}
	}
	payload, err := s.currentAppearance()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read appearance"})
		return
	}
	writeJSON(w, http.StatusOK, payload)
}
