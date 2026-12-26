package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/prasenjeet-symon/ogcode/internal/panebrowser"
)

// paneBrowser WS protocol (panel <-> server), one JSON object per frame:
//
//	server -> panel  {type:"frame", data:"<base64 jpeg>", width, height, deviceScaleFactor}
//	                 {type:"state", running, url, title, tabs:[{id,url,title}], activeTab, error}
//	panel  -> server {type:"navigate", url}
//	                 {type:"newTab"} | {type:"selectTab", tab} | {type:"closeTab", tab}
//	                 {type:"mouse", phase, x, y, button, clickCount, modifiers}
//	                 {type:"wheel", x, y, deltaX, deltaY}
//	                 {type:"key", phase, key, code, text, keyCode, modifiers}
//	                 {type:"resize", width, height, scale}
//
// The built-in pane is a server-side headless Chromium (internal/panebrowser);
// the panel is only a canvas + input translator. Loopback peers only — the
// pane drives a real browser on this machine.
//
// Both the status and WS routes take ?session=<id>: the pane belongs to the
// session, not the project, so every session has its own browser profile
// (cookies, logins, storage) and its own live page.

const paneFrameWriteTimeout = 10 * time.Second

func (s *Server) handlePaneBrowserStatus(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackPeer(r) {
		refuseForeignPeer(w, "the built-in browser pane")
		return
	}
	sessionID := r.URL.Query().Get("session")
	if s.paneBrowser != nil && s.paneBrowser.DesktopAttached() {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		st, _ := s.paneBrowser.DesktopState(ctx, sessionID)
		writeJSON(w, http.StatusOK, map[string]any{
			"available": true, "running": true, "desktop": true,
			"browserPath": "ogcode desktop app", "url": st.URL, "title": st.Title,
		})
		return
	}
	available := panebrowser.Available()
	var pane *panebrowser.Pane
	if s.paneBrowser != nil {
		if sessionID != "" {
			// Read-only: a status poll (the panel polls it) must not flip the
			// active session that tab-less Manager.Status/Dispatch resolve to.
			pane = s.paneBrowser.Get(sessionID)
		} else {
			pane = s.paneBrowser.ActivePane()
		}
	}
	running := pane != nil && pane.Running()
	payload := map[string]any{
		"available":   available,
		"running":     running,
		"desktop":     false,
		"browserPath": panebrowser.BrowserPath(),
	}
	if pane != nil {
		payload["url"] = pane.URL()
		payload["title"] = pane.Title()
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handlePaneBrowserWS(w http.ResponseWriter, r *http.Request) {
	if s.paneBrowser == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "built-in browser pane is not wired into this server",
		})
		return
	}
	if s.paneBrowser.DesktopAttached() {
		// The native browser lives in the desktop shell now; there is no
		// headless pane to screencast. The panel uses the shell's IPC bridge.
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "the built-in browser is running in the ogcode desktop app",
		})
		return
	}
	if !isLoopbackPeer(r) {
		refuseForeignPeer(w, "the built-in browser pane")
		return
	}
	sessionID := r.URL.Query().Get("session")
	pane := s.paneBrowser.Pane(sessionID)
	if pane == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "built-in browser pane is closed",
		})
		return
	}
	s.paneBrowser.SetActive(sessionID)

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Same-origin only: the panel loads from this server's own origin.
		OriginPatterns: []string{r.Host},
	})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusInternalError, "pane handler returned")
	conn.SetReadLimit(1 << 20)

	// The handler must return (and so detach the viewer) when the client goes
	// away. coder/websocket does not cancel r.Context() on disconnect and
	// conn.CloseRead would consume the read stream the input goroutine needs,
	// so the reader goroutine cancels this derived context when it returns and
	// the writer loop below exits on ctx.Done().
	ctx, cancelView := context.WithCancel(r.Context())
	defer cancelView()
	frames, states, detach, err := pane.AttachViewer(ctx)
	if err != nil {
		_ = writePaneJSON(conn, map[string]any{
			"type": "state", "running": false, "error": err.Error(),
			"available": panebrowser.Available(),
		})
		return
	}
	defer detach()

	stateMsg := func(st panebrowser.PaneState) map[string]any {
		return map[string]any{
			"type": "state", "running": true,
			"url": st.URL, "title": st.Title,
			"tabs": st.Tabs, "activeTab": st.Active,
		}
	}
	if err := writePaneJSON(conn, stateMsg(pane.State())); err != nil {
		return
	}

	// Input reader. cancelView on return ties the writer loop to the client.
	go func() {
		defer cancelView()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var ev map[string]any
			if err := json.Unmarshal(data, &ev); err != nil {
				continue
			}
			ictx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if err := pane.Input(ictx, ev); err != nil {
				slog.Debug("panebrowser: input", "err", err)
				_ = writePaneJSON(conn, map[string]any{"type": "state", "running": true, "error": err.Error()})
			}
			cancel()
		}
	}()

	// Frame and tab-state writer.
	for {
		select {
		case <-ctx.Done():
			return
		case st, ok := <-states:
			if !ok {
				return
			}
			if err := writePaneJSON(conn, stateMsg(st)); err != nil {
				return
			}
		case fr, ok := <-frames:
			if !ok {
				return
			}
			msg := map[string]any{
				"type":              "frame",
				"data":              fr.Data,
				"width":             fr.Width,
				"height":            fr.Height,
				"deviceScaleFactor": fr.DeviceScaleFactor,
			}
			if fr.Metadata != "" {
				msg["metadata"] = fr.Metadata
			}
			if err := writePaneJSON(conn, msg); err != nil {
				return
			}
		}
	}
}

func writePaneJSON(conn *websocket.Conn, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(context.Background(), paneFrameWriteTimeout)
	defer cancel()
	return conn.Write(writeCtx, websocket.MessageText, data)
}
