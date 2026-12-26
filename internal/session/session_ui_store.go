package session

import (
	"database/sql"
	"fmt"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

const defaultSessionPaneURL = "https://example.com/"

// SessionUIState is the per-session state of the right-hand Browser panel.
// Each session remembers whether the pane is open and the page it last
// showed, so switching sessions restores that session's own pane instead of
// leaking the previous session's layout.
type SessionUIState struct {
	BrowserPanelCollapsed bool   `json:"browserPanelCollapsed"`
	BrowserPanelURL       string `json:"browserPanelUrl"`
	// ChangesPanelCollapsed is the session Changes panel's fold state,
	// beside the Browser panel's. Default true (collapsed).
	ChangesPanelCollapsed bool `json:"changesPanelCollapsed"`
}

// DefaultSessionUIState is what a session with no stored row reports: the
// panel closed, on the example page.
func DefaultSessionUIState() SessionUIState {
	return SessionUIState{
		BrowserPanelCollapsed: true,
		BrowserPanelURL:       defaultSessionPaneURL,
		ChangesPanelCollapsed: true,
	}
}

// GetSessionUIState returns one session's Browser panel state, or the defaults
// when the session has never stored any.
func GetSessionUIState(database *db.DB, sessionID SessionID) (SessionUIState, error) {
	if database == nil || sessionID == "" {
		return DefaultSessionUIState(), nil
	}
	var collapsed, changesCollapsed int
	var url string
	err := database.QueryRow(`
		SELECT browser_panel_collapsed, browser_panel_url, changes_panel_collapsed
		FROM session_ui_prefs WHERE session_id = ?
	`, string(sessionID)).Scan(&collapsed, &url, &changesCollapsed)
	if err == sql.ErrNoRows {
		return DefaultSessionUIState(), nil
	}
	if err != nil {
		return SessionUIState{}, fmt.Errorf("get session UI state: %w", err)
	}
	state := SessionUIState{
		BrowserPanelCollapsed: collapsed != 0,
		BrowserPanelURL:       url,
		ChangesPanelCollapsed: changesCollapsed != 0,
	}
	if state.BrowserPanelURL == "" {
		state.BrowserPanelURL = defaultSessionPaneURL
	}
	return state, nil
}

// SetSessionUIState upserts one session's Browser panel state. A nil field
// keeps its stored value (or the column default on a fresh row), mirroring
// SetNavState's single-upsert merge so concurrent partial writes cannot revert
// each other. The stored state is read back and returned.
func SetSessionUIState(database *db.DB, sessionID SessionID, collapsed *bool, url *string, changesCollapsed *bool) (SessionUIState, error) {
	if database == nil || sessionID == "" {
		return DefaultSessionUIState(), nil
	}
	hasCollapsed, collapsedVal := 0, boolColumn(true)
	if collapsed != nil {
		hasCollapsed, collapsedVal = 1, boolColumn(*collapsed)
	}
	hasURL, urlVal := 0, defaultSessionPaneURL
	if url != nil {
		hasURL, urlVal = 1, *url
	}
	hasChanges, changesVal := 0, boolColumn(true) // seeded fresh-row default matches the column default
	if changesCollapsed != nil {
		hasChanges, changesVal = 1, boolColumn(*changesCollapsed)
	}
	// Parameter order is load-bearing (see SetNavState): ?1 is the session id,
	// ?2..?3 are the two values (also seeding a fresh row), ?4 is the stamp,
	// and ?5..?6 are the presence flags for the conflict CASE branches.
	_, err := database.Exec(`
		INSERT INTO session_ui_prefs
			(session_id, browser_panel_collapsed, browser_panel_url, changes_panel_collapsed, time_updated)
		VALUES (?1, ?2, ?3, ?7, ?4)
		ON CONFLICT(session_id) DO UPDATE SET
			browser_panel_collapsed = CASE WHEN ?5 = 1 THEN ?2 ELSE session_ui_prefs.browser_panel_collapsed END,
			browser_panel_url       = CASE WHEN ?6 = 1 THEN ?3 ELSE session_ui_prefs.browser_panel_url END,
			changes_panel_collapsed = CASE WHEN ?8 = 1 THEN ?7 ELSE session_ui_prefs.changes_panel_collapsed END,
			time_updated            = excluded.time_updated
	`, string(sessionID), collapsedVal, urlVal, Now(), hasCollapsed, hasURL, changesVal, hasChanges)
	if err != nil {
		return SessionUIState{}, fmt.Errorf("set session UI state: %w", err)
	}
	return GetSessionUIState(database, sessionID)
}

// SetSessionBrowserURL records just the pane's current top-level URL, called
// from the browser's navigation events so a restarted server can reopen the
// page the session was on. Empty and about:blank URLs are ignored.
func SetSessionBrowserURL(database *db.DB, sessionID SessionID, pageURL string) error {
	if database == nil || sessionID == "" || pageURL == "" || pageURL == "about:blank" {
		return nil
	}
	_, err := database.Exec(`
		INSERT INTO session_ui_prefs (session_id, browser_panel_url, time_updated)
		VALUES (?1, ?2, ?3)
		ON CONFLICT(session_id) DO UPDATE SET
			browser_panel_url = excluded.browser_panel_url,
			time_updated      = excluded.time_updated
	`, string(sessionID), pageURL, Now())
	if err != nil {
		return fmt.Errorf("set session browser url: %w", err)
	}
	return nil
}
