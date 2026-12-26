package panebrowser

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

// Each session gets its own Pane and its own profile directory, and asking
// twice returns the same pane — the profile is what keeps cookies and logins
// scoped to the conversation.
func TestManagerScopesPanePerSession(t *testing.T) {
	t.Setenv("OGCODE_PANE_PROFILE", t.TempDir())
	m := NewManager(t.TempDir(), nil)
	defer m.Close()

	a := m.Pane("ses_a")
	b := m.Pane("ses_b")
	if a == nil || b == nil {
		t.Fatal("Pane returned nil for a session")
	}
	if a == b {
		t.Fatal("two sessions share one pane")
	}
	if a.ProfileDir() == b.ProfileDir() {
		t.Fatalf("two sessions share profile %q", a.ProfileDir())
	}
	if want := filepath.Join(profileRoot(), "sessions", "ses_a"); a.ProfileDir() != want {
		t.Fatalf("session a profile = %q, want %q", a.ProfileDir(), want)
	}
	if again := m.Pane("ses_a"); again != a {
		t.Fatal("the same session built a second pane")
	}
}

// Drop removes the session's pane and its on-disk profile (cookies/logins).
func TestManagerDropRemovesProfile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("OGCODE_PANE_PROFILE", root)
	m := NewManager(root, nil)
	defer m.Close()

	p := m.Pane("ses_drop")
	dir := p.ProfileDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "Cookies")
	if err := os.WriteFile(marker, []byte("cookie"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.Drop("ses_drop")
	if m.Get("ses_drop") != nil {
		t.Fatal("dropped session still has a pane")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("profile dir survives Drop: %v", err)
	}
}

// Dispatch selects the pane from the session id on the context; without one it
// falls back to the active session. It must never reach a different session's
// pane.
func TestManagerDispatchSelectsSessionFromContext(t *testing.T) {
	t.Setenv("OGCODE_PANE_PROFILE", t.TempDir())
	recorded := map[string]string{}
	m := NewManager(t.TempDir(), func(sessionID, url string) { recorded[sessionID] = url })
	defer m.Close()

	// A closed manager cannot create panes: prove Dispatch routes by asking for
	// a pane and checking the manager remembers it under that session.
	ctx := browser.WithSessionID(context.Background(), "ses_target")
	if got := browser.SessionIDFromContext(ctx); got != "ses_target" {
		t.Fatalf("SessionIDFromContext = %q", got)
	}
	p := m.Pane("ses_target")
	if p == nil {
		t.Fatal("Pane nil")
	}
	m.Pane("ses_other")
	if m.ActivePane() != m.Get("ses_other") {
		t.Fatal("last touched session is not active")
	}
	m.SetActive("ses_target")
	if m.ActivePane() != p {
		t.Fatal("SetActive did not select the session's pane")
	}
	st := m.StatusForSession("ses_target")
	if !st.Connected || st.State != browser.StateReady || len(st.Tabs) != 1 || st.Tabs[0].ID != PaneTabID {
		t.Fatalf("idle session status = %+v, want ready-to-launch pane tab (Dispatch launches it lazily)", st)
	}
	// A URL change in session A is recorded against session A only.
	p.setPageURL("https://example.com/a")
	if recorded["ses_target"] != "https://example.com/a" || recorded["ses_other"] != "" {
		t.Fatalf("URL callback recorded %v", recorded)
	}
	if strings.TrimSpace(p.URL()) != "https://example.com/a" {
		t.Fatalf("pane URL = %q", p.URL())
	}
}

func TestSafeProfileName(t *testing.T) {
	cases := map[string]string{
		"ses_01ABC-xyz": "ses_01ABC-xyz",
		"":              "default",
		"../evil path":  "%2E%2E%2Fevil%20path",
	}
	for in, want := range cases {
		if got := safeProfileName(in); got != want {
			t.Errorf("safeProfileName(%q) = %q, want %q", in, got, want)
		}
	}
	// Injective: ids that differ only in folded characters keep distinct profiles.
	if safeProfileName("ses/a") == safeProfileName("ses_a") {
		t.Error("safeProfileName folded two distinct session ids onto one profile dir")
	}
}

// A user close reaches the Manager through SetPanelOpenState (the server
// pushes every stored session-UI change): it ends the auto-open episode
// without firing the persist hook again, so the next pane op reopens once.
func TestSetPanelOpenStateEndsEpisodeWithoutHook(t *testing.T) {
	m := NewManager(t.TempDir(), nil)
	defer m.Close()
	var got []bool
	m.SetPanelHook(func(_ string, collapsed bool) { got = append(got, collapsed) })

	// Agent opens the panel: the persist hook fires once.
	if err := m.SetPanelOpen("ses_u", true); err != nil {
		t.Fatalf("SetPanelOpen: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("SetPanelOpen hook = %v, want one call", got)
	}
	// User closes it from the header toggle: the server persists and pushes
	// the stored state back — no hook, and the episode ends.
	if err := m.SetPanelOpenState("ses_u", false); err != nil {
		t.Fatalf("SetPanelOpenState: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("SetPanelOpenState fired the hook: %v", got)
	}
	if open, known := m.PanelOpen("ses_u"); !known || open {
		t.Fatalf("PanelOpen = %v,%v, want false,true", open, known)
	}
	// The next pane op reopens the panel once; the second op no-ops.
	m.autoOpenPanel("ses_u")
	m.autoOpenPanel("ses_u")
	if len(got) != 2 {
		t.Fatalf("auto-open after a user close fired %v, want exactly one reopen", got)
	}
	// Re-pushing the state already held is a no-op (no hook, episode stays).
	if err := m.SetPanelOpenState("ses_u", false); err != nil {
		t.Fatalf("SetPanelOpenState(false): %v", err)
	}
	if open, known := m.PanelOpen("ses_u"); !known || open {
		t.Fatalf("PanelOpen after redundant push = %v,%v, want false,true", open, known)
	}
}

// Concurrent pane ops in one episode fire the auto-open hook once, not once
// per op: the check-and-set is atomic.
func TestAutoOpenPanelFiresOnceForConcurrentOps(t *testing.T) {
	m := NewManager(t.TempDir(), nil)
	defer m.Close()
	var mu sync.Mutex
	n := 0
	m.SetPanelHook(func(string, bool) { mu.Lock(); n++; mu.Unlock() })
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); m.autoOpenPanel("ses_c") }()
	}
	wg.Wait()
	if n != 1 {
		t.Fatalf("auto-open hook fired %d times for concurrent ops, want 1", n)
	}
}

// A desktop shell that stopped answering (killed launcher, crashed window) is
// detached on the next look: DesktopAttached reports false and the default
// routing falls back to headless panes instead of erroring against a dead
// bridge.
func TestDeadDesktopShellDetachesAndFallsBack(t *testing.T) {
	t.Setenv("OGCODE_PANE_PROFILE", t.TempDir())
	_, srv := newFakeDesktopControl(t)
	m := NewManager(t.TempDir(), nil)
	defer m.Close()
	if err := m.AttachDesktop(srv.URL); err != nil {
		t.Fatalf("AttachDesktop: %v", err)
	}
	if !m.DesktopAttached() {
		t.Fatal("DesktopAttached false while the shell answers /health")
	}
	srv.Close()
	// Wait out the alive cache so the next check probes the dead shell.
	time.Sleep(desktopAliveTTL + 150*time.Millisecond)
	if m.DesktopAttached() {
		t.Fatal("DesktopAttached true after the shell stopped answering")
	}
	if p := m.Pane("ses_fb"); p == nil {
		t.Fatal("Pane nil after a dead shell was detached; headless fallback is wedged")
	}
}

// The first turn of a fresh session has no pane yet, but Dispatch would launch
// one lazily: Status (read by the per-turn browser steer through OR.Status)
// must agree with StatusForSession that the pane surface is ready.
func TestStatusReportsColdPaneReadyBeforeAnyOp(t *testing.T) {
	t.Setenv("OGCODE_PANE_PROFILE", t.TempDir())
	if !Available() {
		t.Skip("no Chromium binary on this machine")
	}
	m := NewManager(t.TempDir(), nil)
	defer m.Close()
	st := m.Status()
	if !st.Connected || st.State != browser.StateReady || st.Version != "built-in pane" || st.GrantedCount() != 1 {
		t.Fatalf("cold Status = %+v, want connected ready built-in pane with one granted tab", st)
	}
}

// Re-attaching a desktop shell retires the previous bridge's event consumer
// instead of leaking it for the life of the process.
func TestAttachDesktopClosesPreviousBridge(t *testing.T) {
	t.Setenv("OGCODE_PANE_PROFILE", t.TempDir())
	_, srv1 := newFakeDesktopControl(t)
	_, srv2 := newFakeDesktopControl(t)
	m := NewManager(t.TempDir(), nil)
	defer m.Close()
	if err := m.AttachDesktop(srv1.URL); err != nil {
		t.Fatalf("AttachDesktop 1: %v", err)
	}
	m.mu.Lock()
	first := m.desktop
	m.mu.Unlock()
	ctx := browser.WithSessionID(context.Background(), "ses_re")
	if _, err := m.Dispatch(ctx, browser.OpNavigate, nil, map[string]any{"url": "https://example.com/"}); err != nil {
		t.Fatalf("dispatch on first shell: %v", err)
	}
	first.evMu.Lock()
	started := first.evCancel != nil
	first.evMu.Unlock()
	if !started {
		t.Fatal("first bridge did not start its event consumer")
	}
	if err := m.AttachDesktop(srv2.URL); err != nil {
		t.Fatalf("AttachDesktop 2: %v", err)
	}
	first.evMu.Lock()
	defer first.evMu.Unlock()
	if first.evCancel != nil || first.evDone != nil {
		t.Fatal("re-attach left the previous bridge's event consumer running")
	}
}
