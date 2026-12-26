package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/desktop"
)

// The ogcode desktop shell (`ogcode app`) owns the real built-in browser:
// native WebContentsViews laid over the side panel. `ogcode app` starts the
// shell's loopback control bridge and registers it here, so the agent's
// browser_* tools drive the same views the user sees. These routes are
// loopback-only, like the pane browser socket they replace while attached.
//
//	POST /api/desktop/attach {"controlUrl":"http://127.0.0.1:<port>"}
//	POST /api/desktop/detach
//	GET  /api/desktop/status
//	POST /api/desktop/identity

type desktopAttachRequest struct {
	ControlURL string `json:"controlUrl"`
}

func (s *Server) handleDesktopAttach(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackPeer(r) {
		refuseForeignPeer(w, "the desktop shell browser bridge")
		return
	}
	if s.paneBrowser == nil {
		writeError(w, http.StatusServiceUnavailable, "the built-in browser is not wired into this server")
		return
	}
	var req desktopAttachRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.ControlURL) == "" {
		writeError(w, http.StatusBadRequest, "controlUrl is required")
		return
	}
	if err := s.paneBrowser.AttachDesktop(req.ControlURL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"attached": true,
		"desktop":  true,
	})
}

func (s *Server) handleDesktopDetach(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackPeer(r) {
		refuseForeignPeer(w, "the desktop shell browser bridge")
		return
	}
	if s.paneBrowser != nil {
		s.paneBrowser.DetachDesktop()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"attached": false,
		"desktop":  false,
	})
}

func (s *Server) handleDesktopStatus(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackPeer(r) {
		refuseForeignPeer(w, "the desktop shell browser bridge")
		return
	}
	attached := s.paneBrowser != nil && s.paneBrowser.DesktopAttached()
	writeJSON(w, http.StatusOK, map[string]any{"attached": attached, "desktop": attached})
}

// handleDesktopIdentity answers the desktop shell's poll for the project's
// window identity: the name beside "ogcode" (the shell builds it from the
// project name it was launched with) and the colour its icon is tinted with.
// The colour is the project's accent colour from Settings, or a colour
// derived from the project directory while the accent is the default black.
// When the colour changed (the user picked a new accent) the tinted icon set
// is re-rendered on disk and its paths returned, so the open window can swap
// its icon without a relaunch.
func (s *Server) handleDesktopIdentity(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackPeer(r) {
		refuseForeignPeer(w, "the desktop shell window identity")
		return
	}
	if strings.TrimSpace(s.dir) == "" {
		writeError(w, http.StatusServiceUnavailable, "no project directory is loaded")
		return
	}
	accent := defaultPrimaryColor
	var stored string
	if err := s.db.QueryRow("SELECT primary_color FROM theme WHERE directory = ?", s.dir).Scan(&stored); err == nil && strings.TrimSpace(stored) != "" {
		accent = stored
	}
	identity, err := desktop.WriteProjectIcons(s.dir, accent)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project":     identity.Project,
		"displayName": identity.DisplayName,
		"color":       identity.Color,
		"iconPng":     identity.IconPNG,
		"iconIcns":    identity.IconICNS,
		"iconIco":     identity.IconICO,
	})
}
