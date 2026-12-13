package hub

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

// The short ids the hub derives from the two test origins: the first 8 chars
// of testOrigin's extension id and of firefoxOrigin's profile UUID.
const (
	chromeBrowserID  = "ogcodete"
	firefoxBrowserID = "6c1a2b3d"
)

// twoBrowsers is one project held by the hub as Chrome and as Firefox.
type twoBrowsers struct {
	project *project
	server  string
	port    int
	key     string
	chrome  *wsClient
	firefox *wsClient
}

// startTwoBrowserProject boots a hub with one linked project and holds it as
// Chrome and as Firefox. grace is installed as reconnectGrace for the test
// (the sweep already runs every 20ms) and restored when it ends.
func startTwoBrowserProject(t *testing.T, grace time.Duration) *twoBrowsers {
	t.Helper()
	oldGrace := reconnectGrace
	reconnectGrace = grace
	t.Cleanup(func() { reconnectGrace = oldGrace })

	dir := filepath.Join(t.TempDir(), "alpha")
	p := newProject(t, dir)
	port, key := startTestHub(t, func() map[string]int { return map[string]int{dir: p.port} })
	tb := &twoBrowsers{project: p, server: serverID(dir), port: port, key: key}
	tb.chrome = dialHubOrigin(t, port, key, testOrigin)
	tb.firefox = dialHubOrigin(t, port, key, firefoxOrigin)
	for name, c := range map[string]*wsClient{"chrome": tb.chrome, "firefox": tb.firefox} {
		if _, err := c.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") }); err != nil {
			t.Fatalf("%s never received hub_state: %v", name, err)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for !p.bridge.Status().Connected {
		if time.Now().After(deadline) {
			t.Fatal("the hub never linked the project")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return tb
}

// helloFrom announces one browser's tabs for a project.
func helloFrom(c *wsClient, server, version string, tabs ...map[string]any) {
	c.send(map[string]any{
		"type":     "hello",
		"server":   server,
		"version":  version,
		"protocol": 1,
		"ops":      []string{"content"},
		"tabs":     tabs,
	})
}

// tabSpec is one announced tab. It carries no owner: the hub stamps that.
func tabSpec(id int, granted bool, url string) map[string]any {
	return map[string]any{"id": id, "granted": granted, "url": url, "title": "T"}
}

// waitProjectTabs waits until the project's merged snapshot holds want tabs.
func waitProjectTabs(t *testing.T, p *project, want int) browser.Status {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		st := p.bridge.Status()
		if len(st.Tabs) == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("project tabs = %#v, want %d", st.Tabs, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitHeldTab waits until the project shows one tab held from a dropped
// browser and returns the merged snapshot.
func waitHeldTab(t *testing.T, p *project, id int64) browser.Status {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		st := p.bridge.Status()
		for _, tab := range st.Tabs {
			if tab.ID == id && tab.Available != nil && !*tab.Available {
				return st
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("project tabs = %#v, want tab %d held with available:false", st.Tabs, id)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestHubLabelsEveryTabWithItsBrowser pins identity rule 1: the merged hello
// names the owner of every tab, and reports one BrowserInfo per browser with
// that browser's version and its own tab/grant counts.
func TestHubLabelsEveryTabWithItsBrowser(t *testing.T) {
	tb := startTwoBrowserProject(t, 2*time.Minute)
	helloFrom(tb.chrome, tb.server, "2.1.0", tabSpec(11, true, "https://chrome.test/"))
	helloFrom(tb.firefox, tb.server, "2.0.5", tabSpec(22, true, "https://firefox.test/"))

	st := waitProjectTabs(t, tb.project, 2)
	byURL := map[string]browser.TabInfo{}
	for _, tab := range st.Tabs {
		byURL[tab.URL] = tab
	}
	chromeTab, firefoxTab := byURL["https://chrome.test/"], byURL["https://firefox.test/"]
	if chromeTab.ID != 11 || chromeTab.Browser != "chrome" || chromeTab.BrowserID != chromeBrowserID {
		t.Errorf("chrome's tab = %#v, want id 11 labelled chrome:%s", chromeTab, chromeBrowserID)
	}
	if firefoxTab.ID != 22 || firefoxTab.Browser != "firefox" || firefoxTab.BrowserID != firefoxBrowserID {
		t.Errorf("firefox's tab = %#v, want id 22 labelled firefox:%s", firefoxTab, firefoxBrowserID)
	}
	if chromeTab.Available != nil || firefoxTab.Available != nil {
		t.Errorf("connected tabs carry available %v/%v, want nil for both",
			chromeTab.Available, firefoxTab.Available)
	}

	// Connected origins sorted: chrome-extension://… before moz-extension://….
	want := []browser.BrowserInfo{
		{Browser: "chrome", BrowserID: chromeBrowserID, Version: "2.1.0", Protocol: 1, Tabs: 1, Granted: 1, Connected: true},
		{Browser: "firefox", BrowserID: firefoxBrowserID, Version: "2.0.5", Protocol: 1, Tabs: 1, Granted: 1, Connected: true},
	}
	if !reflect.DeepEqual(st.Browsers, want) {
		t.Errorf("browsers = %#v, want %#v", st.Browsers, want)
	}
}

// TestHubHoldsADroppedBrowsersInventory pins behaviour rule 3: a dropped
// browser's tabs and version survive for reconnectGrace, marked
// available:false and connected:false, an op on one answers the reconnecting
// message, and the connected browser is untouched.
func TestHubHoldsADroppedBrowsersInventory(t *testing.T) {
	tb := startTwoBrowserProject(t, 3*time.Second)
	helloFrom(tb.chrome, tb.server, "2.1.0", tabSpec(11, true, "https://chrome.test/"))
	helloFrom(tb.firefox, tb.server, "2.0.5", tabSpec(22, true, "https://firefox.test/"))
	waitProjectTabs(t, tb.project, 2)

	held := int64(22)
	_ = tb.firefox.conn.Close(1000, "worker restart")
	st := waitHeldTab(t, tb.project, held)

	var heldTab browser.TabInfo
	for _, tab := range st.Tabs {
		if tab.ID == held {
			heldTab = tab
		}
	}
	if heldTab.Browser != "firefox" || heldTab.BrowserID != firefoxBrowserID || !heldTab.Granted {
		t.Errorf("held tab = %#v, want firefox's granted tab under its own label", heldTab)
	}
	want := []browser.BrowserInfo{
		{Browser: "chrome", BrowserID: chromeBrowserID, Version: "2.1.0", Protocol: 1, Tabs: 1, Granted: 1, Connected: true},
		{Browser: "firefox", BrowserID: firefoxBrowserID, Version: "2.0.5", Protocol: 1, Tabs: 1, Granted: 1, Connected: false},
	}
	if !reflect.DeepEqual(st.Browsers, want) {
		t.Errorf("browsers = %#v, want %#v", st.Browsers, want)
	}

	// An op on the held tab names the browser and says to retry.
	_, err := tb.project.bridge.Dispatch(context.Background(), "content", &held, nil)
	if wantErr := "browser: " + fmt.Sprintf(errTabHeld, held, "firefox", firefoxBrowserID); err == nil || err.Error() != wantErr {
		t.Errorf("op on the held tab = %v, want %q", err, wantErr)
	}

	// An id the table never saw keeps the original answer.
	unknown := int64(424242)
	_, err = tb.project.bridge.Dispatch(context.Background(), "content", &unknown, nil)
	if wantErr := "browser: " + fmt.Sprintf(errNoTabOwner, unknown); err == nil || err.Error() != wantErr {
		t.Errorf("op on an unknown tab = %v, want %q", err, wantErr)
	}

	// The connected browser still runs its own tabs.
	chromeTab := int64(11)
	dispatched := make(chan error, 1)
	go func() {
		_, err := tb.project.bridge.Dispatch(context.Background(), "content", &chromeTab, nil)
		dispatched <- err
	}()
	op, err := tb.chrome.waitFor(3*time.Second, func(f map[string]any) bool { return isHubMessage(f, "op") })
	if err != nil {
		t.Fatalf("chrome never received the op for its tab: %v", err)
	}
	tb.chrome.send(map[string]any{
		"type": "result", "server": tb.server, "id": op["id"],
		"ok": true, "data": map[string]any{"text": "chrome"},
	})
	select {
	case err := <-dispatched:
		if err != nil {
			t.Fatalf("chrome's op failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("chrome's op never returned")
	}
}

// TestHubReconnectKeepsTabIDs pins behaviour rule 5: the same origin's fresh
// hello replaces the held inventory, the tab keeps its hub-wide id, and ops
// route to the new socket under the raw id the browser announced.
func TestHubReconnectKeepsTabIDs(t *testing.T) {
	tb := startTwoBrowserProject(t, 3*time.Second)
	helloFrom(tb.firefox, tb.server, "2.0.5", tabSpec(7, true, "https://firefox.test/"))
	first := waitProjectTabs(t, tb.project, 1).Tabs[0].ID

	_ = tb.firefox.conn.Close(1000, "worker restart")
	waitHeldTab(t, tb.project, first)

	back := dialHubOrigin(t, tb.port, tb.key, firefoxOrigin)
	if _, err := back.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") }); err != nil {
		t.Fatalf("the reconnected socket never received hub_state: %v", err)
	}
	helloFrom(back, tb.server, "2.0.5", tabSpec(7, true, "https://firefox.test/"))

	deadline := time.Now().Add(3 * time.Second)
	var st browser.Status
	for {
		st = tb.project.bridge.Status()
		if len(st.Tabs) == 1 && st.Tabs[0].ID == first && st.Tabs[0].Available == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("project tabs = %#v after the reconnect, want tab %d available again", st.Tabs, first)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(st.Browsers) != 1 || !st.Browsers[0].Connected {
		t.Errorf("browsers = %#v after the reconnect, want firefox connected", st.Browsers)
	}

	tab := first
	dispatched := make(chan error, 1)
	go func() {
		_, err := tb.project.bridge.Dispatch(context.Background(), "content", &tab, nil)
		dispatched <- err
	}()
	op, err := back.waitFor(3*time.Second, func(f map[string]any) bool { return isHubMessage(f, "op") })
	if err != nil {
		t.Fatalf("the reconnected browser never received the op: %v", err)
	}
	if got, _ := op["tab"].(float64); int64(got) != 7 {
		t.Errorf("op tab = %v, want firefox's raw 7", op["tab"])
	}
	back.send(map[string]any{
		"type": "result", "server": tb.server, "id": op["id"],
		"ok": true, "data": map[string]any{"text": "firefox"},
	})
	select {
	case err := <-dispatched:
		if err != nil {
			t.Fatalf("the op on the reconnected tab failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the op on the reconnected tab never returned")
	}
}

// TestHubDropsAHeldBrowserAfterGrace pins behaviour rule 4: once the grace
// runs out the held tab leaves the project's inventory and its hub-wide id
// stops answering, back to the "never announced" answer.
func TestHubDropsAHeldBrowserAfterGrace(t *testing.T) {
	tb := startTwoBrowserProject(t, 120*time.Millisecond)
	helloFrom(tb.chrome, tb.server, "2.1.0", tabSpec(11, true, "https://chrome.test/"))
	helloFrom(tb.firefox, tb.server, "2.0.5", tabSpec(22, true, "https://firefox.test/"))
	waitProjectTabs(t, tb.project, 2)

	_ = tb.firefox.conn.Close(1000, "worker restart")
	deadline := time.Now().Add(5 * time.Second)
	var st browser.Status
	for {
		st = tb.project.bridge.Status()
		if len(st.Tabs) == 1 && st.Tabs[0].ID == 11 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("project tabs = %#v, want only chrome's 11 after the grace", st.Tabs)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(st.Browsers) != 1 || st.Browsers[0].Browser != "chrome" {
		t.Errorf("browsers = %#v after the grace, want chrome alone", st.Browsers)
	}

	dropped := int64(22)
	_, err := tb.project.bridge.Dispatch(context.Background(), "content", &dropped, nil)
	if wantErr := "browser: " + fmt.Sprintf(errNoTabOwner, dropped); err == nil || err.Error() != wantErr {
		t.Errorf("op on the dropped tab = %v, want %q", err, wantErr)
	}
}

// TestHubGreetsAReconnectedProjectFromHeldInventory pins behaviour rule 6: a
// project that (re)connects while a browser is held still receives that
// browser's inventory, marked unavailable.
func TestHubGreetsAReconnectedProjectFromHeldInventory(t *testing.T) {
	tb := startTwoBrowserProject(t, 30*time.Second)
	helloFrom(tb.firefox, tb.server, "2.0.5", tabSpec(7, true, "https://firefox.test/"))
	first := waitProjectTabs(t, tb.project, 1).Tabs[0].ID

	_ = tb.firefox.conn.Close(1000, "worker restart")
	waitHeldTab(t, tb.project, first)

	// Restart the project on the same port: the hub re-links it and greets it
	// from the held inventory alone.
	dir, port := tb.project.dir, tb.project.port
	tb.project.kill()
	tb.project = newProjectOn(t, dir, port)
	deadline := time.Now().Add(5 * time.Second)
	var st browser.Status
	for {
		st = tb.project.bridge.Status()
		if len(st.Tabs) == 1 && st.Tabs[0].ID == first && st.Tabs[0].Available != nil && !*st.Tabs[0].Available {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restarted project tabs = %#v, want the held tab %d", st.Tabs, first)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(st.Browsers) != 1 || st.Browsers[0].Connected || st.Browsers[0].Browser != "firefox" {
		t.Errorf("browsers = %#v, want firefox alone and reconnecting", st.Browsers)
	}
}

// TestHubDropsAHeldBrowserAfterGrace pins behaviour rule 4: once the grace
// TestBrowserIdentity pins the identity rules: the kind and short id come from
// the WebSocket Origin alone.
func TestBrowserIdentity(t *testing.T) {
	cases := []struct {
		origin, kind, id string
	}{
		{"chrome-extension://lgecpjpabcdefghijklmnop", "chrome", "lgecpjpa"},
		{"moz-extension://c7056cb1-1111-2222-3333-444455556666", "firefox", "c7056cb1"},
		{"chrome-extension://abc", "chrome", "abc"},
		{"sandbox://peer", "browser", "peer"},
		{"", "browser", ""},
	}
	for _, c := range cases {
		kind, id := browserIdentity(c.origin)
		if kind != c.kind || id != c.id {
			t.Errorf("browserIdentity(%q) = %q, %q; want %q, %q", c.origin, kind, id, c.kind, c.id)
		}
		if want := c.kind + ":" + c.id; browserLabel(c.origin) != want {
			t.Errorf("browserLabel(%q) = %q, want %q", c.origin, browserLabel(c.origin), want)
		}
	}
}
