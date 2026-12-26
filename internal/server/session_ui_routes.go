package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// Session UI state: the right-hand Browser panel belongs to a conversation,
// so whether it is open and the page it showed are stored per session
// (session_ui_prefs, migration 105) and restored on session switch.

// sessionUIBodyLimit caps the session UI write body: the payload is two flags
// and a URL, so anything near this is not a legitimate request.
const sessionUIBodyLimit = 64 << 10

// sessionUIExists answers the unknown-session case the way the other
// /api/session/{id} handlers do: 404 when the store has no such session. It
// returns false after writing the response.
func (s *Server) sessionUIExists(w http.ResponseWriter, r *http.Request, id session.SessionID) bool {
	sess, err := s.store.Get(id)
	if err != nil {
		slog.ErrorContext(r.Context(), "get session for ui state", "session", id, "err", err)
		writeError(w, http.StatusInternalServerError, "failed to read session")
		return false
	}
	if sess == nil {
		writeError(w, http.StatusNotFound, "session not found")
		return false
	}
	return true
}

// syncPanelStateToPaneBrowser pushes the stored panel open state into the
// pane-browser Manager, which owns the per-episode auto-open flag (contract
// C2). SetPanelOpenState only records — the server has already persisted and
// broadcast — so the user's header toggle reaches the Manager and a close
// ends the episode (the next pane op reopens the panel once).
func (s *Server) syncPanelStateToPaneBrowser(id session.SessionID, state session.SessionUIState) {
	if s.paneBrowser == nil {
		return
	}
	if err := s.paneBrowser.SetPanelOpenState(string(id), !state.BrowserPanelCollapsed); err != nil {
		slog.Warn("sync panel open state to pane browser", "session", id, "err", err)
	}
}

// setSessionUIStateAndPublish stores a partial session UI state and
// broadcasts the full stored state as session.ui.updated, so an open web UI
// (the originator's other tabs included) applies panel open/close live —
// whether the change came from the user's header toggle, the agent's
// browser_panel tool, or a pane auto-open. The bus is nil-tolerated (tests
// construct bare Servers); the write still lands.
func (s *Server) setSessionUIStateAndPublish(id session.SessionID, collapsed *bool, pageURL *string, changesCollapsed *bool) (session.SessionUIState, error) {
	state, err := session.SetSessionUIState(s.db, id, collapsed, pageURL, changesCollapsed)
	if err != nil {
		return session.SessionUIState{}, err
	}
	if s.bus != nil {
		s.bus.Publish("session.ui.updated", map[string]any{
			"sessionId": string(id),
			"state":     state,
		})
	}
	return state, nil
}

// handleGetSessionUI reports one session's Browser panel state, defaults when
// it has never stored any.
func (s *Server) handleGetSessionUI(w http.ResponseWriter, r *http.Request) {
	id := session.SessionID(chi.URLParam(r, "sessionID"))
	if !s.sessionUIExists(w, r, id) {
		return
	}
	state, err := session.GetSessionUIState(s.db, id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read session UI state"})
		return
	}
	s.syncPanelStateToPaneBrowser(id, state)
	writeJSON(w, http.StatusOK, state)
}

// handleSetSessionUI stores a partial Browser panel state for one session: a
// field left out keeps its stored value, and the full state comes back.
func (s *Server) handleSetSessionUI(w http.ResponseWriter, r *http.Request) {
	id := session.SessionID(chi.URLParam(r, "sessionID"))
	if !s.sessionUIExists(w, r, id) {
		return
	}
	var req struct {
		BrowserPanelCollapsed *bool   `json:"browserPanelCollapsed"`
		BrowserPanelURL       *string `json:"browserPanelUrl"`
		ChangesPanelCollapsed *bool   `json:"changesPanelCollapsed"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, sessionUIBodyLimit)).Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	state, err := s.setSessionUIStateAndPublish(id, req.BrowserPanelCollapsed, req.BrowserPanelURL, req.ChangesPanelCollapsed)
	if err != nil {
		slog.Error("set session UI state", "session", id, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save session UI state"})
		return
	}
	s.syncPanelStateToPaneBrowser(id, state)
	writeJSON(w, http.StatusOK, state)
}
