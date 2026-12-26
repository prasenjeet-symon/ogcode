package session

import (
	"database/sql"
	"fmt"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

// NavState is the folded/expanded state of the left-hand navigation panels. It
// is read from the project database, so each project remembers its own layout.
type NavState struct {
	SidebarCollapsed     bool `json:"sidebarCollapsed"`
	SettingsNavCollapsed bool `json:"settingsNavCollapsed"`
	// BrowserPanelCollapsed is the right-hand Browser panel's fold
	// (migration 104). Collapsed is the panel's resting state: it opens on
	// demand from the session header.
	BrowserPanelCollapsed bool `json:"browserPanelCollapsed"`
}

// GetNavState returns the stored navigation state for this project. A project
// that has never folded a panel reports both expanded — the behaviour from
// before the setting existed.
func GetNavState(database *db.DB) (NavState, error) {
	var state NavState
	if database == nil {
		return state, nil
	}
	var sidebar, settings, browserPanel int
	err := database.QueryRow(`
		SELECT sidebar_collapsed, settings_nav_collapsed, browser_panel_collapsed
		FROM project_ui_prefs WHERE id = 1
	`).Scan(&sidebar, &settings, &browserPanel)
	if err == sql.ErrNoRows {
		return state, nil
	}
	if err != nil {
		return state, fmt.Errorf("get nav state: %w", err)
	}
	state.SidebarCollapsed = sidebar != 0
	state.SettingsNavCollapsed = settings != 0
	state.BrowserPanelCollapsed = browserPanel != 0
	return state, nil
}

// SetNavState upserts the navigation state on the singleton row. A nil field
// leaves that panel as it was, so a client can report one fold at a time.
//
// The merge happens in the single upsert, not in a Get-then-write pair: each
// column takes its incoming value only when that argument is present
// (hasSidebar/hasSettings = 1) and otherwise keeps the stored column, so two
// concurrent one-panel reports cannot revert each other's fold. The stored
// row is then read back and returned.
func SetNavState(database *db.DB, sidebar, settings *bool, browserPanel ...*bool) (NavState, error) {
	if database == nil {
		return NavState{}, nil
	}
	hasSidebar, sidebarVal := 0, 0
	if sidebar != nil {
		hasSidebar, sidebarVal = 1, boolColumn(*sidebar)
	}
	hasSettings, settingsVal := 0, 0
	if settings != nil {
		hasSettings, settingsVal = 1, boolColumn(*settings)
	}
	var bp *bool
	if len(browserPanel) > 0 {
		bp = browserPanel[0]
	}
	hasBrowser, browserVal := 0, 0
	if bp != nil {
		hasBrowser, browserVal = 1, boolColumn(*bp)
	}
	// Parameter order is load-bearing: VALUES binds ?1..?3 (the two values
	// for a fresh row, then its stamp), and the CASE flags are ?4/?5. Mixed
	// anonymous/?NNN numbering shares one parameter space in SQLite, so
	// interleaving them would silently bind flags as column values.
	_, err := database.Exec(`
		INSERT INTO project_ui_prefs (id, sidebar_collapsed, settings_nav_collapsed, browser_panel_collapsed, time_updated)
		VALUES (1, ?1, ?2, ?6, ?3)
		ON CONFLICT(id) DO UPDATE SET
			sidebar_collapsed      = CASE WHEN ?4 = 1 THEN ?1 ELSE project_ui_prefs.sidebar_collapsed END,
			settings_nav_collapsed = CASE WHEN ?5 = 1 THEN ?2 ELSE project_ui_prefs.settings_nav_collapsed END,
			browser_panel_collapsed = CASE WHEN ?7 = 1 THEN ?6 ELSE project_ui_prefs.browser_panel_collapsed END,
			time_updated           = excluded.time_updated
	`, sidebarVal, settingsVal, Now(), hasSidebar, hasSettings, browserVal, hasBrowser)
	if err != nil {
		return NavState{}, fmt.Errorf("set nav state: %w", err)
	}
	return GetNavState(database)
}

func boolColumn(v bool) int {
	if v {
		return 1
	}
	return 0
}
