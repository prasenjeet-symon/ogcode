package hub

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

const firefoxOrigin = "moz-extension://6c1a2b3d-0f4e-4a5b-8c7d-9e0f1a2b3c4d"

// TestHubHoldsTwoBrowsersAtOnce is the reason the hub keeps a socket per
// browser origin: Chrome and Firefox both run ogweb, and the old single-socket
// hub had them evicting each other every few seconds. Both stay connected, each
// panel sees only its own tabs, the project sees one merged inventory with
// distinct ids, and every op runs in the browser that owns its tab.
func TestHubHoldsTwoBrowsersAtOnce(t *testing.T) {
	// The hub holds a dropped browser's last inventory for reconnectGrace;
	// shrink it so the test sees the held tab and then its expiry inside a
	// couple of seconds (startTestHub already sweeps every 20ms).
	oldGrace := reconnectGrace
	reconnectGrace = 250 * time.Millisecond
	t.Cleanup(func() { reconnectGrace = oldGrace })
	dir := filepath.Join(t.TempDir(), "alpha")
	p := newProject(t, dir)
	hubPort, key := startTestHub(t, func() map[string]int { return map[string]int{dir: p.port} })
	server := serverID(dir)

	chrome := dialHubOrigin(t, hubPort, key, testOrigin)
	firefox := dialHubOrigin(t, hubPort, key, firefoxOrigin)
	for name, c := range map[string]*wsClient{"chrome": chrome, "firefox": firefox} {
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

	hello := func(c *wsClient, tabID int, label string) {
		c.send(map[string]any{
			"type":     "hello",
			"server":   server,
			"version":  "2.0.0",
			"protocol": 1,
			"ops":      []string{"content"},
			"tabs": []map[string]any{
				{"id": tabID, "granted": true, "url": fmt.Sprintf("https://%s.test/", label), "title": "T"},
			},
		})
	}
	// The same raw id in both browsers is the interesting case: each Chrome and
	// Firefox numbering starts small, so 7 is almost always taken twice. Each
	// hello names its own URL, because WHICH browser keeps the raw 7 is decided
	// by greeting order (the first seen keeps it, the collision moves to the
	// high range) and the two sockets race — so the rest of the test finds its
	// owner by URL rather than assuming Chrome won.
	hello(chrome, 7, "chrome")
	hello(firefox, 7, "firefox")

	deadline = time.Now().Add(3 * time.Second)
	var merged []browser.TabInfo
	for {
		merged = p.bridge.Status().Tabs
		if len(merged) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("project tabs = %#v, want both browsers' tab 7", merged)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if merged[0].ID == merged[1].ID {
		t.Fatalf("both browsers' tab 7 kept the same id: %#v", merged)
	}
	var chromeTab, firefoxTab int64
	for _, tab := range merged {
		switch tab.URL {
		case "https://chrome.test/":
			chromeTab = tab.ID
		case "https://firefox.test/":
			firefoxTab = tab.ID
		}
	}
	if chromeTab == 0 || firefoxTab == 0 || chromeTab == firefoxTab {
		t.Fatalf("merged tabs = %#v, want one distinct id per browser", merged)
	}
	if !(chromeTab == 7 || firefoxTab == 7) {
		t.Fatalf("merged ids = %#v, want one browser's raw 7 kept", merged)
	}

	// Each panel gets only its own browser's tabs, under its own raw ids.
	state, err := chrome.waitFor(2*time.Second, func(f map[string]any) bool {
		if !isHubMessage(f, "hub_state") {
			return false
		}
		for _, raw := range f["servers"].([]any) {
			card, _ := raw.(map[string]any)
			if card["server"] == server {
				tabs, _ := card["tabs"].([]any)
				return len(tabs) == 1
			}
		}
		return false
	})
	if err != nil {
		t.Fatalf("chrome's hub_state never showed its own tab: %v", err)
	}
	chromeTabs := state["servers"].([]any)[0].(map[string]any)
	if got := len(chromeTabs["tabs"].([]any)); got != 1 {
		t.Errorf("chrome's panel lists %d tabs, want only its own", got)
	}

	// An op for the second browser's tab goes to that browser with its raw id,
	// and never appears on the other socket.
	opTab := firefoxTab
	var opID string
	dispatched := make(chan error, 1)
	go func() {
		_, err := p.bridge.Dispatch(context.Background(), "content", &opTab, nil)
		dispatched <- err
	}()
	op, err := firefox.waitFor(3*time.Second, func(f map[string]any) bool { return isHubMessage(f, "op") })
	if err != nil {
		t.Fatalf("firefox never received the op for its tab: %v", err)
	}
	if got, _ := op["tab"].(float64); int64(got) != 7 {
		t.Errorf("op tab = %v, want firefox's raw 7", op["tab"])
	}
	opID, _ = op["id"].(string)
	firefox.send(map[string]any{
		"type": "result", "server": server, "id": opID,
		"ok": true, "data": map[string]any{"text": "firefox", "tabId": 7},
	})
	select {
	case err := <-dispatched:
		if err != nil {
			t.Fatalf("firefox's op failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("firefox's op never returned")
	}

	// Chrome's own tab still routes to Chrome.
	chromeOp := chromeTab
	go func() {
		_, err := p.bridge.Dispatch(context.Background(), "content", &chromeOp, nil)
		dispatched <- err
	}()
	op, err = chrome.waitFor(3*time.Second, func(f map[string]any) bool { return isHubMessage(f, "op") })
	if err != nil {
		t.Fatalf("chrome never received the op for its tab: %v", err)
	}
	chrome.send(map[string]any{
		"type": "result", "server": server, "id": op["id"],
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

	// One browser leaving does not drop its tabs at once: the hub holds that
	// browser's inventory (the tab still there, marked available:false, still
	// owning its label) so a reconnect — a Firefox MV3 worker restart — finds
	// the same hub-wide id.
	_ = firefox.conn.Close(1000, "test done")
	var heldTab browser.TabInfo
	deadline = time.Now().Add(3 * time.Second)
	for {
		tabs := p.bridge.Status().Tabs
		heldTab = browser.TabInfo{}
		if len(tabs) == 2 {
			for _, tab := range tabs {
				if tab.URL == "https://firefox.test/" {
					heldTab = tab
				}
			}
		}
		if heldTab.ID == firefoxTab && heldTab.Available != nil && !*heldTab.Available {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("project tabs = %#v after firefox left, want its tab held with available:false", tabs)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if heldTab.Browser != "firefox" || heldTab.BrowserID != "6c1a2b3d" || !heldTab.Granted {
		t.Errorf("held tab = %#v, want firefox's granted tab under its own label", heldTab)
	}

	// Once the grace runs out the tab and its id are gone.
	deadline = time.Now().Add(5 * time.Second)
	for {
		tabs := p.bridge.Status().Tabs
		if len(tabs) == 1 && tabs[0].ID == chromeTab {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("project tabs = %#v after the grace ran out, want only chrome's 7", tabs)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestHubReplacesTheSameBrowsersSocket keeps the single-browser behaviour: one
// socket per origin, a reconnect replaces the old one instead of stacking.
func TestHubReplacesTheSameBrowsersSocket(t *testing.T) {
	port, key := startTestHub(t, func() map[string]int { return map[string]int{} })

	first := dialHubOrigin(t, port, key, testOrigin)
	if _, err := first.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") }); err != nil {
		t.Fatalf("wait for the first hub_state: %v", err)
	}
	second := dialHubOrigin(t, port, key, testOrigin)
	if _, err := second.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") }); err != nil {
		t.Fatalf("wait for the second hub_state: %v", err)
	}
	// The replaced socket is closed; reading it must fail.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := first.next(time.Until(deadline)); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the replaced socket was never closed")
		}
	}
}
