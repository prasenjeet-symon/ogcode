package hub

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestHubMultiplexesTwoRealBridges is the acceptance test from the spec: two
// real browser.Bridge servers behind httptest, a hub with an injected registry
// on an ephemeral port, and a scripted extension that holds the key.
func TestHubMultiplexesTwoRealBridges(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "alpha")
	dirB := filepath.Join(t.TempDir(), "beta")
	for _, dir := range []string{dirA, dirB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}
	projectA := newProject(t, dirA)
	projectB := newProject(t, dirB)

	registry := map[string]int{dirA: projectA.port, dirB: projectB.port}
	hubPort, key := startTestHub(t, func() map[string]int {
		snapshot := make(map[string]int, len(registry))
		for dir, port := range registry {
			snapshot[dir] = port
		}
		return snapshot
	})
	client := dialHub(t, hubPort, key)

	idA, idB := serverID(dirA), serverID(dirB)

	// Both projects appear, with no extension hello sent yet.
	views := waitStatus(t, hubPort, key, 3*time.Second, func(views []serverView) bool {
		a, okA := viewOf(views, idA)
		b, okB := viewOf(views, idB)
		return okA && okB && a.Status == "connected" && b.Status == "connected"
	})
	if len(views) != 2 {
		t.Fatalf("status lists %d projects, want 2: %#v", len(views), views)
	}
	if views[0].Dir > views[1].Dir {
		t.Errorf("status is not sorted by dir: %q then %q", views[0].Dir, views[1].Dir)
	}

	// A per-server hello reaches only its project.
	client.send(map[string]any{
		"type":     "hello",
		"server":   idA,
		"version":  "2.0.0",
		"protocol": 1,
		"ops":      []string{"content"},
		"tabs": []map[string]any{
			{"id": 7, "granted": true, "url": "https://alpha.test/", "title": "Alpha"},
		},
	})
	deadline := time.Now().Add(2 * time.Second)
	for projectA.bridge.Status().Version != "2.0.0" {
		if time.Now().After(deadline) {
			t.Fatalf("project A never received the hello: %#v", projectA.bridge.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
	statusA := projectA.bridge.Status()
	if len(statusA.Tabs) != 1 || statusA.Tabs[0].ID != 7 {
		t.Errorf("project A tabs = %#v, want exactly tab 7", statusA.Tabs)
	}
	if statusB := projectB.bridge.Status(); statusB.Version != "" || len(statusB.Tabs) != 0 {
		t.Errorf("project B received project A's hello: %#v", statusB)
	}

	// The second project gets its own hello, with only its own tabs.
	client.send(map[string]any{
		"type":     "hello",
		"server":   idB,
		"version":  "2.0.0",
		"protocol": 1,
		"ops":      []string{"content"},
		"tabs": []map[string]any{
			{"id": 12, "granted": true, "url": "https://beta.test/", "title": "Beta"},
		},
	})
	deadline = time.Now().Add(2 * time.Second)
	for projectB.bridge.Status().Version != "2.0.0" {
		if time.Now().After(deadline) {
			t.Fatalf("project B never received the hello: %#v", projectB.bridge.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if tabs := projectB.bridge.Status().Tabs; len(tabs) != 1 || tabs[0].ID != 12 {
		t.Errorf("project B tabs = %#v, want only tab 12", tabs)
	}
	if tabs := projectA.bridge.Status().Tabs; len(tabs) != 1 || tabs[0].ID != 7 {
		t.Errorf("project A tabs changed when B was greeted: %#v", tabs)
	}

	// hub_state carries the same per-project view.
	state, err := client.waitFor(2*time.Second, func(f map[string]any) bool {
		if !isHubMessage(f, "hub_state") {
			return false
		}
		servers, _ := f["servers"].([]any)
		for _, raw := range servers {
			card, _ := raw.(map[string]any)
			if card["server"] == idA && card["version"] == "2.0.0" {
				return true
			}
		}
		return false
	})
	if err != nil {
		t.Fatalf("wait for hub_state with project A's hello: %v", err)
	}
	if len(state["servers"].([]any)) != 2 {
		t.Errorf("hub_state lists %d servers, want 2", len(state["servers"].([]any)))
	}

	// An op dispatched by project A reaches the extension under A's namespace
	// and its result comes home with the original id.
	type dispatchResult struct {
		data map[string]any
		err  error
	}
	dispatchA := func() chan dispatchResult {
		out := make(chan dispatchResult, 1)
		go func() {
			data, err := projectA.bridge.Dispatch(context.Background(), "content", nil, nil)
			out <- dispatchResult{data: data, err: err}
		}()
		return out
	}

	resultA := dispatchA()
	op, err := client.waitFor(3*time.Second, func(f map[string]any) bool { return isHubMessage(f, "op") })
	if err != nil {
		t.Fatalf("wait for project A's op: %v", err)
	}
	if op["server"] != idA {
		t.Fatalf("op server = %v, want %q", op["server"], idA)
	}
	opID, _ := op["id"].(string)
	if !strings.HasPrefix(opID, idA[:8]+"/") {
		t.Errorf("op id = %q, want the %q prefix", opID, idA[:8]+"/")
	}
	if op["op"] != "content" {
		t.Errorf("op name = %v, want content", op["op"])
	}

	// A result carrying another project's tag must not answer A's op, and must
	// not steal the pending id.
	client.send(map[string]any{
		"type": "result", "server": idB, "id": opID,
		"ok": true, "data": map[string]any{"text": "spoofed"},
	})
	select {
	case got := <-resultA:
		t.Fatalf("a result tagged %q answered project A's op: %#v", idB, got)
	case <-time.After(150 * time.Millisecond):
	}

	client.send(map[string]any{
		"type": "result", "server": idA, "id": opID,
		"ok": true, "data": map[string]any{"text": "real"},
	})
	select {
	case got := <-resultA:
		if got.err != nil {
			t.Fatalf("project A's op failed: %v", got.err)
		}
		if got.data["text"] != "real" {
			t.Errorf("project A got %#v, want the real result", got.data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("project A's op never returned")
	}

	// Killing project B leaves A connected and working, and B keeps a stopped
	// card because its registry entry survives.
	projectB.kill()
	waitProjectStatus(t, hubPort, key, idB, "stopped", 3*time.Second)
	if view := waitProjectStatus(t, hubPort, key, idA, "connected", time.Second); view.Port != projectA.port {
		t.Errorf("project A card = %#v, want port %d", view, projectA.port)
	}

	resultA = dispatchA()
	op, err = client.waitFor(3*time.Second, func(f map[string]any) bool { return isHubMessage(f, "op") })
	if err != nil {
		t.Fatalf("project A stopped working after B died: %v", err)
	}
	client.send(map[string]any{
		"type": "result", "server": idA, "id": op["id"],
		"ok": true, "data": map[string]any{"text": "still here"},
	})
	select {
	case got := <-resultA:
		if got.err != nil || got.data["text"] != "still here" {
			t.Fatalf("project A after B died = %#v, %v", got.data, got.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("project A's second op never returned")
	}

	// Bringing the same project back on the same port reconnects within ~3 s
	// without restarting the hub or the extension.
	projectB2 := newProjectOn(t, dirB, projectB.port)
	waitProjectStatus(t, hubPort, key, idB, "connected", 3*time.Second)

	// The reconnected project gets its own hello and its own ops, restored to
	// its own id space.
	client.send(map[string]any{
		"type":     "hello",
		"server":   idB,
		"version":  "2.0.1",
		"protocol": 1,
		"ops":      []string{"content"},
		"tabs": []map[string]any{
			{"id": 9, "granted": true, "url": "https://beta.test/", "title": "Beta"},
		},
	})
	deadline = time.Now().Add(2 * time.Second)
	for projectB2.bridge.Status().Version != "2.0.1" {
		if time.Now().After(deadline) {
			t.Fatalf("reconnected project B never received its hello: %#v", projectB2.bridge.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if tabs := projectB2.bridge.Status().Tabs; len(tabs) != 1 || tabs[0].ID != 9 || tabs[0].ID == 7 {
		t.Errorf("project B tabs = %#v, want only its own tab 9", tabs)
	}

	resultB := make(chan dispatchResult, 1)
	go func() {
		data, err := projectB2.bridge.Dispatch(context.Background(), "content", nil, nil)
		resultB <- dispatchResult{data: data, err: err}
	}()
	opB, err := client.waitFor(3*time.Second, func(f map[string]any) bool {
		return isHubMessage(f, "op") && f["server"] == idB
	})
	if err != nil {
		t.Fatalf("wait for project B's op: %v", err)
	}
	opBID, _ := opB["id"].(string)
	if !strings.HasPrefix(opBID, idB[:8]+"/") {
		t.Errorf("project B op id = %q, want the %q prefix", opBID, idB[:8]+"/")
	}
	if strings.HasPrefix(opBID, idA[:8]+"/") {
		t.Errorf("project B's op id uses project A's namespace: %q", opBID)
	}
	client.send(map[string]any{
		"type": "result", "server": idB, "id": opBID,
		"ok": true, "data": map[string]any{"text": "beta"},
	})
	select {
	case got := <-resultB:
		if got.err != nil || got.data["text"] != "beta" {
			t.Fatalf("project B result = %#v, %v", got.data, got.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("project B's op never returned")
	}
}

// TestHubAnswersOpsWithNoExtension proves an op dispatched while no extension
// holds the outer socket fails immediately, with the wording the spec fixes —
// not after the bridge's 30 s op budget.
func TestHubAnswersOpsWithNoExtension(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gamma")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create %s: %v", dir, err)
	}
	project := newProject(t, dir)
	_, _ = startTestHub(t, func() map[string]int { return map[string]int{dir: project.port} })

	deadline := time.Now().Add(3 * time.Second)
	for !project.bridge.Status().Connected {
		if time.Now().After(deadline) {
			t.Fatal("the hub never linked the project")
		}
		time.Sleep(10 * time.Millisecond)
	}

	started := time.Now()
	_, err := project.bridge.Dispatch(context.Background(), "content", nil, nil)
	if err == nil {
		t.Fatal("an op with no extension connected succeeded")
	}
	if !strings.Contains(err.Error(), "not connected to the ogcode hub") {
		t.Errorf("op error = %v, want the hub's not-connected wording", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Errorf("op with no extension took %s, want an immediate error", elapsed)
	}
}
