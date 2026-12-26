package panebrowser

import (
	"context"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

// fakePrimary is a minimal extension-side dispatcher: one granted tab 7.
type fakePrimary struct {
	connected bool
	granted   int
	calls     []string
}

func (f *fakePrimary) Status() browser.Status {
	st := browser.Status{Connected: f.connected, Greeted: f.connected, State: browser.StateNoExtension}
	if f.connected && f.granted > 0 {
		st.State = browser.StateReady
		st.Version = "9.9"
		st.Tabs = []browser.TabInfo{{ID: 7, Granted: true, Browser: "chrome", BrowserID: "abc"}}
		st.Browsers = []browser.BrowserInfo{{Browser: "chrome", BrowserID: "abc", Version: "9.9", Tabs: 1, Granted: 1, Connected: true}}
	}
	return st
}

func (f *fakePrimary) Dispatch(_ context.Context, op string, tab *int64, _ map[string]any) (map[string]any, error) {
	where := "nil"
	if tab != nil {
		where = "tab"
	}
	f.calls = append(f.calls, op+":"+where)
	return map[string]any{"surface": "extension"}, nil
}

func ptr(v int64) *int64 { return &v }

func TestORRoutesExplicitTabAndDefaults(t *testing.T) {
	t.Setenv("OGCODE_PANE_PROFILE", t.TempDir())
	ctx := context.Background()

	// Extension paired, no desktop: no-id ops go to the extension; an
	// explicit negative id goes to the pane; an explicit extension id wins.
	prim := &fakePrimary{connected: true, granted: 1}
	mgr := NewManager(t.TempDir(), nil)
	defer mgr.Close()
	or := OR{Primary: prim, Fallback: mgr}

	if _, err := or.Dispatch(ctx, browser.OpNavigate, nil, map[string]any{"url": "https://example.com/"}); err != nil {
		t.Fatalf("extension default dispatch: %v", err)
	}
	if len(prim.calls) != 1 {
		t.Fatalf("extension calls = %v, want the no-id op on the extension", prim.calls)
	}

	st := or.StatusForSession("ses_route")
	if !st.Connected || st.State != browser.StateReady {
		t.Fatalf("merged status = %+v", st)
	}
	// Pane tabs sort first, extension last (extension default) — the last
	// granted tab the tools pick is the extension's.
	if len(st.Tabs) == 0 || st.Tabs[len(st.Tabs)-1].ID != 7 {
		t.Fatalf("merged tabs = %+v, want extension tab last", st.Tabs)
	}

	// Explicit negative id bypasses a paired extension entirely.
	gone := ptr(int64(-99))
	if _, err := or.Dispatch(ctx, browser.OpNavigate, gone, map[string]any{"url": "https://example.com/"}); err == nil {
		t.Fatal("explicit unknown pane tab accepted")
	}
	if len(prim.calls) != 1 {
		t.Fatalf("explicit pane tab reached the extension: %v", prim.calls)
	}

	// A dead shell no longer hijacks the default: the stale attachment is
	// detached and the no-id op falls through to the extension instead of
	// erroring against a bridge that stopped answering (H1).
	if err := mgr.AttachDesktop("http://127.0.0.1:1"); err != nil {
		t.Fatalf("AttachDesktop: %v", err)
	}
	if _, err := or.Dispatch(ctx, browser.OpNavigate, nil, map[string]any{"url": "https://example.com/"}); err != nil {
		t.Fatalf("no-id op after a dead shell attached: %v", err)
	}
	if len(prim.calls) != 2 {
		t.Fatalf("dead shell did not fall through to the extension: calls=%v", prim.calls)
	}
	if mgr.DesktopAttached() {
		t.Fatal("dead shell still reads attached")
	}
	// The headless pane surface is ready again; the extension tab still
	// sorts last, so the tools' last-granted default is the extension's.
	st = or.StatusForSession("ses_route")
	if len(st.Tabs) != 2 || st.Tabs[0].ID >= 0 || st.Tabs[len(st.Tabs)-1].ID != 7 {
		t.Fatalf("post-detach merged tabs = %+v, want the extension tab last", st.Tabs)
	}
	mgr.DetachDesktop()

	// With a live fake shell the pane is the default: merged pane tabs sort
	// last, so the tools' last-granted default is the pane's active tab.
	fake, srv := newFakeDesktopControl(t)
	_ = fake
	if err := mgr.AttachDesktop(srv.URL); err != nil {
		t.Fatalf("AttachDesktop fake: %v", err)
	}
	ctxS := browser.WithSessionID(context.Background(), "ses_route")
	if _, err := or.Dispatch(ctxS, browser.OpNavigate, nil, map[string]any{"url": "https://example.com/"}); err != nil {
		t.Fatalf("fake-shell navigate: %v", err)
	}
	if len(prim.calls) != 2 {
		t.Fatalf("fake-shell default reached the extension: %v", prim.calls)
	}
	st = or.StatusForSession("ses_route")
	if len(st.Tabs) < 2 || st.Tabs[len(st.Tabs)-1].ID >= 0 {
		t.Fatalf("desktop merged tabs = %+v, want pane tab last (pane default)", st.Tabs)
	}
}

func TestManagerPanelHookAndEpisode(t *testing.T) {
	t.Setenv("OGCODE_PANE_PROFILE", t.TempDir())
	var got []bool
	m := NewManager(t.TempDir(), nil)
	defer m.Close()
	m.SetPanelHook(func(_ string, collapsed bool) { got = append(got, collapsed) })

	if _, known := m.PanelOpen("ses_p"); known {
		t.Fatal("fresh session reports a known panel state")
	}
	if err := m.SetPanelOpen("ses_p", true); err != nil {
		t.Fatalf("SetPanelOpen: %v", err)
	}
	if open, known := m.PanelOpen("ses_p"); !known || !open {
		t.Fatalf("PanelOpen = %v,%v, want true,true", open, known)
	}
	// Auto-open is a no-op while open; a close ends the episode so the next
	// pane op reopens once.
	m.autoOpenPanel("ses_p")
	if len(got) != 1 {
		t.Fatalf("auto-open while open fired the hook: %v", got)
	}
	if err := m.SetPanelOpen("ses_p", false); err != nil {
		t.Fatalf("close: %v", err)
	}
	m.autoOpenPanel("ses_p")
	m.autoOpenPanel("ses_p")
	if len(got) != 3 || got[0] != false || got[1] != true || got[2] != false {
		t.Fatalf("hook collapsed sequence = %v, want [false true false]", got)
	}
}
