package panebrowser

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

// Manager owns one Pane per session. Each session's browser gets its own
// Chrome profile (cookies, localStorage, logins) and stays alive until the
// session is deleted or the server shuts down, so switching back to a session
// restores its page and its login state instead of a fresh blank browser.
//
// It implements browser.Dispatcher for the agent lane: Dispatch selects the
// pane named by the session id carried on the context (set by the browser_*
// tools), falling back to the last session a panel or op touched.
type Manager struct {
	dir string
	// onURL, when set, persists a session's latest page URL (server -> session
	// UI prefs) so a restart can reopen where the session left off.
	onURL func(sessionID, url string)
	// onPanelChange, when set, persists a session's Browser panel open/closed
	// state and broadcasts it (server -> session UI prefs + SSE), mirroring
	// onURL: only the server owns the DB and the event bus.
	onPanelChange func(sessionID string, collapsed bool)
	// panelOpen is the auto-open episode flag per session: true while the
	// panel is open (by user, agent or auto-open). The first pane op after a
	// close reopens it once; further ops no-op until the next close.
	panelOpen map[string]bool

	mu       sync.Mutex
	panes    map[string]*Pane
	active   string
	activeID string // raw session id of the active session
	// desktop is the attached ogcode desktop shell's control bridge. While it
	// is set, the agent lane drives the shell's native WebContentsViews
	// instead of launching headless Chrome; the shell owns the browser
	// process and the user sees the same view.
	desktop *Desktop
	closed  bool
}

// NewManager builds a per-session pane manager for a project directory. onURL
// may be nil.
func NewManager(dir string, onURL func(sessionID, url string)) *Manager {
	return &Manager{
		dir:       dir,
		onURL:     onURL,
		panes:     map[string]*Pane{},
		panelOpen: map[string]bool{},
	}
}

// SetPanelHook wires the panel open/close callback (see onPanelChange).
// It may be called any time before the first agent panel op; the server
// wires it like onURL.
func (m *Manager) SetPanelHook(hook func(sessionID string, collapsed bool)) {
	m.mu.Lock()
	m.onPanelChange = hook
	m.mu.Unlock()
}

// PanelOpen reports this session's panel episode state: the second result
// is false when the Manager has never seen an open/close for the session
// (it has not read the persisted UI prefs), so callers fall back to the
// stored state.
func (m *Manager) PanelOpen(sessionID string) (bool, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	open, ok := m.panelOpen[sessionKey(sessionID)]
	return open, ok
}

// SetPanelOpen records one session's Browser panel open/closed state and
// notifies the server hook, which persists it and broadcasts it so an open
// web UI applies it live. A close ends the auto-open episode: the next
// pane op reopens the panel once.
func (m *Manager) SetPanelOpen(sessionID string, open bool) error {
	if sessionID == "" {
		return errors.New("panebrowser: SetPanelOpen needs a session id")
	}
	m.mu.Lock()
	if m.panelOpen == nil {
		m.panelOpen = map[string]bool{}
	}
	m.panelOpen[sessionKey(sessionID)] = open
	hook := m.onPanelChange
	m.mu.Unlock()
	if hook != nil {
		hook(sessionID, !open)
	}
	return nil
}

// SetPanelOpenState records a session's Browser panel open/closed state
// WITHOUT firing the onPanelChange hook. The server calls it whenever the
// persisted session UI prefs change or are read (the user's header toggle, a
// browser_panel op that already persisted), so the Manager's episode flag
// stays the one source of truth and a user close ends the episode: the next
// pane op reopens the panel once. A no-op when the recorded state matches.
func (m *Manager) SetPanelOpenState(sessionID string, open bool) error {
	if sessionID == "" {
		return errors.New("panebrowser: SetPanelOpenState needs a session id")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.panelOpen == nil {
		m.panelOpen = map[string]bool{}
	}
	key := sessionKey(sessionID)
	if cur, ok := m.panelOpen[key]; ok && cur == open {
		return nil
	}
	m.panelOpen[key] = open
	return nil
}

// autoOpenPanel opens a session's panel on the first pane op of an episode.
// No-op when the panel is already open (or was opened by anyone) since the
// last close. The check-and-set happens under one lock, so two concurrent
// pane ops fire the hook once.
func (m *Manager) autoOpenPanel(sessionID string) {
	if sessionID == "" {
		return
	}
	key := sessionKey(sessionID)
	m.mu.Lock()
	if m.panelOpen == nil {
		m.panelOpen = map[string]bool{}
	}
	if m.panelOpen[key] {
		m.mu.Unlock()
		return
	}
	m.panelOpen[key] = true
	hook := m.onPanelChange
	m.mu.Unlock()
	if hook != nil {
		hook(sessionID, false)
	}
}

// sessionKey names the map entry and profile subdirectory for a session id.
func sessionKey(sessionID string) string { return safeProfileName(sessionID) }

// Pane returns the pane for sessionID, creating (but not launching) it on
// first use. It returns nil once the manager is closed.
func (m *Manager) Pane(sessionID string) *Pane {
	// A shell that stopped answering is detached here, so the headless pane
	// can launch again; a live shell still owns the browser (nil below).
	m.liveDesktop()
	key := sessionKey(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	if p := m.panes[key]; p != nil {
		if sessionID != "" {
			m.active = key
			m.activeID = sessionID
		}
		return p
	}
	if m.desktop != nil {
		// The desktop shell owns the browser while it is attached: never
		// launch a second, headless browser for the same session.
		return nil
	}
	p := NewForSession(m.dir, sessionID)
	if m.onURL != nil && sessionID != "" {
		p.onURL = func(u string) {
			if u == "" || u == "about:blank" {
				return
			}
			m.onURL(sessionID, u)
		}
	}
	m.panes[key] = p
	if sessionID != "" {
		m.active = key
		m.activeID = sessionID
	}
	return p
}

// Get returns the existing pane for sessionID without creating one.
func (m *Manager) Get(sessionID string) *Pane {
	key := sessionKey(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.panes[key]
}

// ActivePane returns the pane of the last session a panel or op touched.
func (m *Manager) ActivePane() *Pane {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == "" {
		return nil
	}
	return m.panes[m.active]
}

// SetActive records which session the panel is currently showing, so
// status/agent calls without a session id resolve to it.
func (m *Manager) SetActive(sessionID string) {
	if sessionID == "" {
		return
	}
	key := sessionKey(sessionID)
	m.mu.Lock()
	m.active = key
	m.activeID = sessionID
	m.mu.Unlock()
}

// CloseSession stops one session's browser and forgets its pane, leaving the
// session's profile (cookies/logins) on disk for when the session is reopened.
// The pane relaunches lazily on next use.
func (m *Manager) CloseSession(sessionID string) {
	key := sessionKey(sessionID)
	m.mu.Lock()
	p := m.panes[key]
	delete(m.panes, key)
	if m.active == key {
		m.active = ""
		m.activeID = ""
	}
	m.mu.Unlock()
	if p != nil {
		p.Close()
	}
}

// Drop closes the session's pane and removes its browser profile directory —
// called when a session is deleted so its cookies and logins do not linger.
func (m *Manager) Drop(sessionID string) {
	key := sessionKey(sessionID)
	desktop := m.liveDesktop()
	m.mu.Lock()
	p := m.panes[key]
	delete(m.panes, key)
	if m.active == key {
		m.active = ""
		m.activeID = ""
	}
	m.mu.Unlock()
	if desktop != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := desktop.Drop(ctx, sessionID); err != nil {
			slog.Debug("panebrowser: desktop drop", "session", sessionID, "err", err)
		}
		cancel()
	}
	var dir string
	if p != nil {
		dir = p.ProfileDir()
		p.Close()
	}
	if dir == "" {
		dir = sessionProfileDir(key)
	}
	if err := os.RemoveAll(dir); err != nil {
		slog.Warn("panebrowser: remove session profile", "session", sessionID, "err", err)
	}
}

// Close stops every session's browser and prevents new panes from starting.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	panes := m.panes
	m.panes = map[string]*Pane{}
	m.active = ""
	m.activeID = ""
	desk := m.desktop
	m.desktop = nil
	m.mu.Unlock()
	if desk != nil {
		desk.Close()
	}
	for _, p := range panes {
		p.Close()
	}
}

// sessionProfileDir is the profile directory a session's pane uses when no
// pane was ever created for it — it mirrors Pane.profileDir, including the
// -<pid> suffix a profile another live browser holds takes.
func sessionProfileDir(key string) string {
	dir := filepath.Join(profileRoot(), "sessions", key)
	if profileLocked(dir) {
		dir += "-" + strconv.Itoa(os.Getpid())
	}
	return dir
}

// AttachDesktop wires the agent lane to an ogcode desktop shell's control
// bridge. Any headless panes already running are closed: from now on the
// shell's native WebContentsViews are the built-in browser. Attaching again
// replaces the previous bridge, which is closed too so its event consumer and
// capture rings do not leak.
func (m *Manager) AttachDesktop(controlURL string) error {
	u, err := NormalizeControlURL(controlURL)
	if err != nil {
		return err
	}
	d := NewDesktop(u, m.onURL)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("panebrowser: pane manager is closed")
	}
	old := m.panes
	oldDesk := m.desktop
	m.panes = map[string]*Pane{}
	m.active = ""
	m.activeID = ""
	m.desktop = d
	m.mu.Unlock()
	for _, p := range old {
		p.Close()
	}
	if oldDesk != nil && oldDesk != d {
		oldDesk.Close()
	}
	slog.Info("panebrowser: desktop shell attached", "control", u)
	return nil
}

// DetachDesktop forgets the desktop shell bridge. The shell keeps its own
// windows and tabs; the next agent op or panel socket launches the headless
// pane again.
func (m *Manager) DetachDesktop() {
	m.mu.Lock()
	d := m.desktop
	m.desktop = nil
	m.mu.Unlock()
	if d != nil {
		d.Close()
		slog.Info("panebrowser: desktop shell detached", "control", d.controlURL)
	}
}

// liveDesktop returns the attached desktop shell while its control bridge is
// still answering. A shell that stopped answering (killed launcher, crashed
// window) is detached here — closed and cleared — so the next op falls back
// to the extension or the headless pane instead of failing against a dead
// bridge. Concurrent callers are safe: Close is idempotent and only the one
// that finds m.desktop still equal to d closes it.
func (m *Manager) liveDesktop() *Desktop {
	m.mu.Lock()
	d := m.desktop
	m.mu.Unlock()
	if d == nil {
		return nil
	}
	if d.Alive() {
		return d
	}
	m.mu.Lock()
	still := m.desktop == d
	if still {
		m.desktop = nil
	}
	m.mu.Unlock()
	if still {
		d.Close()
		slog.Warn("panebrowser: desktop shell stopped answering; detached", "control", d.controlURL)
	}
	return nil
}

// DesktopAttached reports whether a live desktop shell currently owns the
// built-in browser for this server. A stale attachment (the shell is gone)
// answers false and is detached, so default ops fall through to the
// extension or the headless pane.
func (m *Manager) DesktopAttached() bool {
	return m.liveDesktop() != nil
}

// DesktopState reads the attached desktop shell's tab strip for sessionID.
// It returns ok=false when no desktop shell is attached.
func (m *Manager) DesktopState(ctx context.Context, sessionID string) (PaneState, bool) {
	d := m.liveDesktop()
	if d == nil {
		return PaneState{}, false
	}
	st, err := d.State(ctx, sessionID)
	if err != nil {
		return PaneState{Tabs: []TabState{}}, true
	}
	return st, true
}

// coldPaneStatus is the status a session whose pane has not launched yet
// reports while a Chromium binary exists: Dispatch launches it lazily, so the
// launching op (and the first turn's browser steer) must not read "not
// connected".
func coldPaneStatus() browser.Status {
	return browser.Status{
		Connected: true,
		Greeted:   true,
		State:     browser.StateReady,
		Version:   "built-in pane",
		Tabs: []browser.TabInfo{{
			ID: PaneTabID, Granted: true, Browser: "chromium", BrowserID: "pane",
		}},
		Browsers: []browser.BrowserInfo{{
			Browser: "chromium", BrowserID: "pane", Version: "built-in pane",
			Tabs: 1, Granted: 1, Connected: true,
		}},
	}
}

// StatusForSession reports the pane status for one session. A session
// whose pane was never created still reports ready when a Chromium binary
// exists: Dispatch launches it lazily, so the launching op must not be
// refused upstream as "not connected".
func (m *Manager) StatusForSession(sessionID string) browser.Status {
	desktop := m.liveDesktop()
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if desktop != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return desktop.Status(ctx, sessionID)
	}
	if p := m.Get(sessionID); p != nil {
		return p.Status()
	}
	if !closed && sessionID != "" && Available() {
		return coldPaneStatus()
	}
	return browser.Status{State: browser.StateNoExtension}
}

// Status implements browser.Dispatcher using the active session's pane. With
// no pane created yet it reports the cold-pane ready status StatusForSession
// does, so the first turn's browser steer (which reads this through
// OR.Status) sees the pane surface before any op has ever run.
func (m *Manager) Status() browser.Status {
	desktop := m.liveDesktop()
	m.mu.Lock()
	activeID, closed := m.activeID, m.closed
	m.mu.Unlock()
	if desktop != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return desktop.Status(ctx, activeID)
	}
	if p := m.ActivePane(); p != nil {
		return p.Status()
	}
	if !closed && Available() {
		return coldPaneStatus()
	}
	return browser.Status{State: browser.StateNoExtension}
}

// Dispatch implements browser.Dispatcher for the session carried on ctx, or
// the active session when the context names none. The pane is created (and its
// browser launched) lazily by the call itself. A successful op that landed
// on the pane auto-opens the session's Browser panel (once per episode).
func (m *Manager) Dispatch(ctx context.Context, op string, tab *int64, args map[string]any) (map[string]any, error) {
	sessionID := browser.SessionIDFromContext(ctx)
	// A dead shell is detached here, so the op falls through to the pane
	// instead of failing against a bridge that no longer answers.
	desktop := m.liveDesktop()
	m.mu.Lock()
	if sessionID == "" {
		if m.activeID != "" {
			sessionID = m.activeID
		} else {
			sessionID = m.active
		}
	}
	if desktop != nil {
		if sessionID != "" {
			m.active = sessionKey(sessionID)
			m.activeID = sessionID
		}
		m.mu.Unlock()
		res, err := desktop.Dispatch(ctx, sessionID, op, tab, args)
		if err == nil {
			m.autoOpenPanel(sessionID)
		}
		return res, err
	}
	m.mu.Unlock()
	p := m.Pane(sessionID)
	if p == nil {
		return nil, errors.New("panebrowser: pane manager is closed")
	}
	res, err := p.Dispatch(ctx, op, tab, args)
	if err == nil {
		m.autoOpenPanel(sessionID)
	}
	return res, err
}
