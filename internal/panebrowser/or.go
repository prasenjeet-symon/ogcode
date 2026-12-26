package panebrowser

import (
	"context"
	"errors"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

// ErrNoPanelSurface reports that no built-in pane manager is wired, so the
// Browser panel cannot be opened or closed.
var ErrNoPanelSurface = errors.New("panebrowser: no built-in browser panel is wired into this server")

var errNoPanelSurface = ErrNoPanelSurface

// errNoExtensionBridge reports that no extension bridge is wired, so an op
// naming an extension tab id has nowhere to go.
var errNoExtensionBridge = errors.New("panebrowser: no browser extension bridge is wired into this server")

// SessionFallback is a fallback dispatcher that owns one pane per session
// (*Manager). StatusForSession lets a tool report the pane belonging to the
// session it runs in, not just whichever session was last touched.
// DesktopAttached and SetPanelOpen let OR apply the panel-first routing
// default and serve the browser_panel tool.
type SessionFallback interface {
	browser.Dispatcher
	StatusForSession(sessionID string) browser.Status
	DesktopAttached() bool
	SetPanelOpen(sessionID string, open bool) error
	PanelOpen(sessionID string) (bool, bool)
}

// OR combines two Dispatchers so the browser_* tools work against whichever
// browser is actually there. Routing:
//
//   - An explicit tab id always wins: negative is the built-in pane (the
//     "use my Chrome" override passes an explicit extension id instead),
//     >= 0 is the extension.
//   - With no tab id, an attached desktop shell makes the pane the default
//     (the app is the enforcement context); otherwise a granted extension
//     tab wins, else the pane.
//
// Status is merged (extension tabs + pane tabs) so browser_status, the
// steer and the tools' last-granted default see both surfaces. The default
// surface's tabs come last, so lastGrantedTab picks it.
type OR struct {
	Primary  browser.Dispatcher // ogweb extension bridge (may be nil-safe via Bridge zero state)
	Fallback SessionFallback    // session-scoped built-in pane manager
}

// desktopAttached reports whether the fallback's desktop shell is attached.
func (o OR) desktopAttached() bool {
	return o.Fallback != nil && o.Fallback.DesktopAttached()
}

// extensionReady reports whether the primary has a granted, available tab.
func (o OR) extensionReady() bool {
	if o.Primary == nil {
		return false
	}
	st := o.Primary.Status()
	if st.Connected && st.GrantedCount() > 0 {
		return true
	}
	return false
}

// mergeStatus combines the extension and pane statuses into one inventory.
// The pane/default surface's tabs sort last; when neither surface can drive
// anything, the extension status (richer pairing diagnostics) wins.
func mergeStatus(primary, pane browser.Status, paneDefault bool) browser.Status {
	extTabs := primaryTabs(primary)
	paneTabs := nonNilTabs(pane)
	out := browser.Status{
		Connected: primary.Connected || pane.Connected,
		Greeted:   primary.Greeted || pane.Greeted,
	}
	out.Browsers = append(out.Browsers, primary.Browsers...)
	out.Browsers = append(out.Browsers, pane.Browsers...)
	if paneDefault {
		out.Tabs = append(append([]browser.TabInfo{}, extTabs...), paneTabs...)
	} else {
		out.Tabs = append(append([]browser.TabInfo{}, paneTabs...), extTabs...)
	}
	switch {
	case paneDefault && len(paneTabs) > 0:
		out.State = browser.StateReady
		out.Version = pane.Version
	case len(extTabs) > 0 && primary.GrantedCount() > 0:
		out.State = browser.StateReady
		out.Version = primary.Version
	case len(paneTabs) > 0:
		out.State = browser.StateReady
		out.Version = pane.Version
	default:
		out.State = primary.State
		out.Version = primary.Version
		out.Tabs = primary.Tabs
		out.Browsers = primary.Browsers
		if !out.Connected && pane.State != "" {
			out.State = pane.State
		}
		if out.State == "" {
			out.State = browser.StateNoExtension
		}
	}
	out.Protocol = primary.Protocol
	out.Ops = primary.Ops
	return out
}

func primaryTabs(st browser.Status) []browser.TabInfo {
	if st.Connected && st.GrantedCount() > 0 {
		return st.Tabs
	}
	return nil
}

func nonNilTabs(st browser.Status) []browser.TabInfo {
	if st.Tabs == nil {
		return nil
	}
	if st.Connected {
		return st.Tabs
	}
	return nil
}

func (o OR) Status() browser.Status {
	var primary, pane browser.Status
	if o.Primary != nil {
		primary = o.Primary.Status()
	}
	if o.Fallback != nil {
		pane = o.Fallback.Status()
	}
	return mergeStatus(primary, pane, o.desktopAttached())
}

// StatusForSession merges the extension inventory with the pane of the
// session the tool call belongs to.
func (o OR) StatusForSession(sessionID string) browser.Status {
	var primary, pane browser.Status
	if o.Primary != nil {
		primary = o.Primary.Status()
	}
	if o.Fallback != nil {
		pane = o.Fallback.StatusForSession(sessionID)
	}
	return mergeStatus(primary, pane, o.desktopAttached())
}

func (o OR) Dispatch(ctx context.Context, op string, tab *int64, args map[string]any) (map[string]any, error) {
	// Explicit tab id always wins (negative = pane, >= 0 = extension).
	if tab != nil {
		if *tab < 0 {
			if o.Fallback == nil {
				return nil, errNoPanelSurface
			}
			return o.Fallback.Dispatch(ctx, op, tab, args)
		}
		if o.Primary == nil {
			return nil, errNoExtensionBridge
		}
		return o.Primary.Dispatch(ctx, op, tab, args)
	}
	// No tab id: the desktop app defaults to its built-in panel.
	if o.desktopAttached() && o.Fallback != nil {
		return o.Fallback.Dispatch(ctx, op, nil, args)
	}
	if o.extensionReady() {
		return o.Primary.Dispatch(ctx, op, tab, args)
	}
	if o.Fallback != nil {
		return o.Fallback.Dispatch(ctx, op, nil, args)
	}
	if o.Primary != nil {
		return o.Primary.Dispatch(ctx, op, tab, args)
	}
	return nil, errNoPanelSurface
}

// SetPanelOpen implements the browser_panel tool's panel verb for the
// session carried on ctx (or the manager's active session).
func (o OR) SetPanelOpen(ctx context.Context, open bool) error {
	if o.Fallback == nil {
		return errNoPanelSurface
	}
	sessionID := browser.SessionIDFromContext(ctx)
	return o.Fallback.SetPanelOpen(sessionID, open)
}

// PanelOpen reports the session's panel episode state and whether the
// desktop shell is attached, so browser_panel can answer honestly about
// where the panel lives.
func (o OR) PanelOpen(ctx context.Context) (open bool, known bool, desktop bool) {
	desktop = o.desktopAttached()
	if o.Fallback == nil {
		return false, false, desktop
	}
	open, known = o.Fallback.PanelOpen(browser.SessionIDFromContext(ctx))
	return open, known, desktop
}
