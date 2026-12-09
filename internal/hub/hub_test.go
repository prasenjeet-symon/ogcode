package hub

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestKeyMintedOncePrivateAndStable(t *testing.T) {
	dir := useHubDir(t)

	first, err := loadOrMintKey(dir)
	if err != nil {
		t.Fatalf("mint a key: %v", err)
	}
	if !isKeyText(first) {
		t.Fatalf("key = %q, want 64 lowercase hex chars", first)
	}
	if _, err := hex.DecodeString(first); err != nil {
		t.Fatalf("key is not hex: %v", err)
	}

	info, err := os.Stat(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatalf("stat hub-key: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("hub-key mode = %o, want 600", got)
	}

	second, err := loadOrMintKey(dir)
	if err != nil {
		t.Fatalf("reload the key: %v", err)
	}
	if second != first {
		t.Errorf("a second boot minted a new key: %q != %q", second, first)
	}

	// A malformed file is replaced instead of trusted.
	if err := os.WriteFile(filepath.Join(dir, keyFile), []byte("not-a-key\n"), 0o600); err != nil {
		t.Fatalf("corrupt hub-key: %v", err)
	}
	repaired, err := loadOrMintKey(dir)
	if err != nil {
		t.Fatalf("repair the key: %v", err)
	}
	if repaired == first || !isKeyText(repaired) {
		t.Errorf("corrupt key not replaced with a valid one: %q", repaired)
	}

	rotated, err := mintKey(dir)
	if err != nil {
		t.Fatalf("mint after rotation: %v", err)
	}
	if rotated == repaired || !isKeyText(rotated) {
		t.Errorf("rotate key = %q, want a new valid key", rotated)
	}
}

func TestLoadInfoAbsentCorruptAndRoundTrip(t *testing.T) {
	dir := useHubDir(t)

	if _, ok := LoadInfo(); ok {
		t.Fatal("LoadInfo reported a hub.json that does not exist")
	}

	want := Info{Port: 7811, Key: strings.Repeat("ab", 32), Version: "v9.9.9", PID: 4242}
	if err := saveInfo(dir, want); err != nil {
		t.Fatalf("saveInfo: %v", err)
	}
	got, ok := LoadInfo()
	if !ok {
		t.Fatal("LoadInfo did not read the saved hub.json")
	}
	if got != want {
		t.Errorf("LoadInfo = %#v, want %#v", got, want)
	}
	st, err := os.Stat(filepath.Join(dir, infoFile))
	if err != nil {
		t.Fatalf("stat hub.json: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Errorf("hub.json mode = %o, want 600", perm)
	}

	if err := os.WriteFile(filepath.Join(dir, infoFile), []byte("{"), 0o600); err != nil {
		t.Fatalf("corrupt hub.json: %v", err)
	}
	if _, ok := LoadInfo(); ok {
		t.Error("LoadInfo accepted a corrupt hub.json")
	}
}

func TestServerIDIsStableAndDirectoryDerived(t *testing.T) {
	dir := t.TempDir()
	id := serverID(dir)
	if len(id) != 12 {
		t.Fatalf("server id = %q, want 12 hex chars", id)
	}
	if _, err := hex.DecodeString(id); err != nil {
		t.Fatalf("server id is not hex: %v", err)
	}
	if other := serverID(filepath.Join(dir, ".")); other != id {
		t.Errorf("serverID depends on path spelling: %q != %q", other, id)
	}
	if other := serverID(t.TempDir()); other == id {
		t.Error("two different directories produced the same server id")
	}

	if got := opPrefix(id); got != id[:8] {
		t.Errorf("opPrefix(%q) = %q, want its first 8 chars", id, got)
	}
	if got := opPrefix("short"); got != "short" {
		t.Errorf("opPrefix(short) = %q", got)
	}
}

func TestHubGatesForeignPeersBeforeAnythingElse(t *testing.T) {
	h := &Hub{
		port:    DefaultPort,
		version: "test",
		key:     strings.Repeat("cd", 32),
		reg:     map[string]int{},
		links:   map[string]*link{},
		dialing: map[int]bool{},
		pending: map[string]*pendingOp{},
		stopCh:  make(chan struct{}),
	}
	handler := h.routes()

	paths := []struct{ method, path string }{
		{http.MethodGet, "/api/hub/health"},
		{http.MethodGet, "/api/hub/status?key=" + h.key},
		{http.MethodGet, "/api/hub?key=" + h.key},
		{http.MethodPost, "/api/hub/key?action=rotate&key=" + h.key},
		{http.MethodPost, "/api/hub/stop?key=" + h.key},
	}
	for _, p := range paths {
		req := httptest.NewRequest(p.method, p.path, nil)
		req.RemoteAddr = "192.0.2.9:4242" // off-box, however the Host is spelled
		req.Host = "localhost"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s from a foreign peer = %d, want 403", p.method, p.path, rec.Code)
		}
	}

	// Loopback peers reach the key gate.
	for _, p := range paths[1:] {
		req := httptest.NewRequest(p.method, strings.Replace(p.path, h.key, "wrong", 1), nil)
		req.RemoteAddr = "127.0.0.1:4242"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with a wrong key = %d, want 401", p.method, p.path, rec.Code)
		}
	}
}

func TestRunLifecycle(t *testing.T) {
	port, key := startTestHub(t, func() map[string]int { return map[string]int{} })

	// Health is unauthenticated, loopback-only and names the wire revision.
	resp, err := http.Get("http://127.0.0.1:" + itoa(port) + "/api/hub/health")
	if err != nil {
		t.Fatalf("GET health: %v", err)
	}
	var health struct {
		Ok       bool   `json:"ok"`
		Protocol int    `json:"protocol"`
		Servers  int    `json:"servers"`
		Version  string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !health.Ok {
		t.Fatalf("health = %d %#v, want 200 ok", resp.StatusCode, health)
	}
	if health.Protocol != Protocol {
		t.Errorf("health protocol = %d, want %d", health.Protocol, Protocol)
	}
	if health.Servers != 0 {
		t.Errorf("health servers = %d, want 0", health.Servers)
	}
	if health.Version == "" {
		t.Error("health carries no hub version")
	}

	// A wrong key is 401 on every keyed surface.
	for _, path := range []string{
		"/api/hub/status?key=wrong",
		"/api/hub/key?action=rotate&key=wrong",
		"/api/hub/stop?key=wrong",
	} {
		method := http.MethodGet
		if strings.Contains(path, "key?") || strings.Contains(path, "stop") {
			method = http.MethodPost
		}
		req, err := http.NewRequest(method, "http://127.0.0.1:"+itoa(port)+path, nil)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s with a wrong key = %d, want 401", path, r.StatusCode)
		}
	}

	// A websocket handshake with a foreign origin is refused, and a wrong key
	// never upgrades.
	if conn, status, err := dialHubExpectFails(t, port, key, "https://evil.example"); err == nil {
		conn.Close(websocket.StatusNormalClosure, "test")
		t.Fatal("a web-page origin was accepted")
	} else if status == http.StatusSwitchingProtocols {
		t.Errorf("foreign origin switched protocols (%d)", status)
	}
	if conn, status, err := dialHubExpectFails(t, port, "wrong", testOrigin); err == nil {
		conn.Close(websocket.StatusNormalClosure, "test")
		t.Fatal("a wrong key was accepted")
	} else if status != http.StatusUnauthorized {
		t.Errorf("wrong key handshake status = %d, want 401", status)
	}

	// The extension's first frame is the full hub_state.
	client := dialHub(t, port, key)
	state, err := client.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") })
	if err != nil {
		t.Fatalf("wait for hub_state: %v", err)
	}
	if got := int(state["protocol"].(float64)); got != Protocol {
		t.Errorf("hub_state protocol = %d, want %d", got, Protocol)
	}
	if got := int(state["port"].(float64)); got != port {
		t.Errorf("hub_state port = %d, want %d", got, port)
	}
	if servers, _ := state["servers"].([]any); len(servers) != 0 {
		t.Errorf("hub_state servers = %#v, want none", servers)
	}

	// The hub answers the extension's probe.
	client.send(map[string]string{"type": "ping"})
	if _, err := client.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "pong") }); err != nil {
		t.Fatalf("wait for pong: %v", err)
	}

	// Rotation persists a new key, invalidates the old one and closes the live
	// socket with 1012 so the extension re-pairs.
	rotated := mustPost(t, port, "/api/hub/key?action=rotate&key="+key)
	if rotated.StatusCode != http.StatusOK {
		t.Fatalf("rotate = %d, want 200", rotated.StatusCode)
	}
	rotated.Body.Close()
	info, ok := LoadInfo()
	if !ok {
		t.Fatal("rotation did not leave a readable hub.json")
	}
	if info.Key == key || !isKeyText(info.Key) {
		t.Fatalf("hub.json key after rotation = %q, want a new valid key", info.Key)
	}
	if _, err := client.next(2 * time.Second); websocket.CloseStatus(err) != websocket.StatusServiceRestart {
		t.Errorf("rotation closed the extension with %v, want 1012", err)
	}
	if resp, err := http.Get("http://127.0.0.1:" + itoa(port) + "/api/hub/status?key=" + key); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("old key status = %d, want 401", resp.StatusCode)
		}
	}
	if resp := mustGet(t, port, "/api/hub/status?key="+info.Key); resp.StatusCode != http.StatusOK {
		t.Errorf("new key status = %d, want 200", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// Stop replies and then ends Run.
	stopped := mustPost(t, port, "/api/hub/stop?key="+info.Key)
	stopped.Body.Close()
	if stopped.StatusCode != http.StatusOK {
		t.Fatalf("stop = %d, want 200", stopped.StatusCode)
	}
	deadline := time.Now().Add(3 * time.Second)
	for Health(context.Background(), port) {
		if time.Now().After(deadline) {
			t.Fatal("hub still answers health after POST /api/hub/stop")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEnsureReusesAHealthyHub(t *testing.T) {
	port, key := startTestHub(t, func() map[string]int { return map[string]int{} })

	oldSpawn := spawnHub
	spawnHub = func() error {
		t.Error("Ensure spawned a hub while one was healthy")
		return errors.New("unexpected spawn")
	}
	t.Cleanup(func() { spawnHub = oldSpawn })

	info, err := Ensure(context.Background())
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if info.Port != port || info.Key != key {
		t.Errorf("Ensure = %#v, want the running hub on %d", info, port)
	}
}

func TestEnsureSpawnsAndWaitsForHealth(t *testing.T) {
	dir := useHubDir(t)
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"protocol":2,"servers":0,"version":"test"}`))
	}))
	defer healthy.Close()
	port := healthy.Listener.Addr().(*net.TCPAddr).Port
	key := strings.Repeat("ef", 32)

	oldSpawn := spawnHub
	spawnHub = func() error {
		// A real spawn races the hub's own boot; writing hub.json first is the
		// worst case and Ensure must still poll rather than assume.
		return saveInfo(dir, Info{Port: port, Key: key, Version: "test", PID: 7})
	}
	t.Cleanup(func() { spawnHub = oldSpawn })

	info, err := Ensure(context.Background())
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if info.Port != port || info.Key != key {
		t.Errorf("Ensure = %#v, want port %d key %q", info, port, key)
	}
}

func TestEnsureReportsSpawnFailure(t *testing.T) {
	useHubDir(t)
	oldSpawn := spawnHub
	spawnHub = func() error { return errors.New("no executable") }
	t.Cleanup(func() { spawnHub = oldSpawn })

	if _, err := Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "no executable") {
		t.Fatalf("Ensure error = %v, want the spawn failure", err)
	}
}

func mustGet(t *testing.T, port int, path string) *http.Response {
	t.Helper()
	resp, err := http.Get("http://127.0.0.1:" + itoa(port) + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return resp
}

func mustPost(t *testing.T, port int, path string) *http.Response {
	t.Helper()
	resp, err := http.Post("http://127.0.0.1:"+itoa(port)+path, "", nil)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	return resp
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestHubClosesAnUnresponsiveExtension(t *testing.T) {
	// Set the probe before the hub goroutine starts, so the interval write has
	// a happens-before edge (the race detector checks this).
	oldPing := extensionPingInterval
	extensionPingInterval = 25 * time.Millisecond
	t.Cleanup(func() { extensionPingInterval = oldPing })

	port, key := startTestHub(t, func() map[string]int { return map[string]int{} })
	client := dialHub(t, port, key)
	if _, err := client.waitFor(time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") }); err != nil {
		t.Fatalf("wait for hub_state: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	pings := 0
	for {
		if time.Now().After(deadline) {
			t.Fatalf("hub kept an extension that never answered %d pings open", pings)
		}
		f, err := client.next(time.Until(deadline))
		if err != nil {
			if websocket.CloseStatus(err) != websocket.StatusGoingAway {
				t.Errorf("unresponsive extension closed with %v, want 1001", err)
			}
			return
		}
		if isHubMessage(f, "ping") {
			pings++
		}
	}
}

// A pre-hub extension still pairs DIRECTLY with a project's v1 bridge, and the
// bridge keeps exactly one client. If the hub dials over that socket, the
// extension's reconnect evicts the hub and the hub's next sweep evicts the
// extension: a one-second loop that leaves the extension flapping between
// "connected" and "connection lost". The hub must yield instead, and take the
// project once the direct extension lets go.
func TestHubYieldsAProjectADirectExtensionHolds(t *testing.T) {
	p := newProject(t, filepath.Join(t.TempDir(), "proj"))
	direct := dialProjectDirect(t, p)
	port, key := startTestHub(t, func() map[string]int { return map[string]int{p.dir: p.port} })

	// Many sweeps pass while the direct extension holds the bridge; none of
	// them may replace its socket.
	deadline := time.Now().Add(400 * time.Millisecond)
	for {
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		_, _, err := direct.Read(ctx)
		cancel()
		if err == nil {
			continue // a bridge keepalive ping: the socket is still ours
		}
		if errors.Is(err, context.DeadlineExceeded) {
			break
		}
		t.Fatalf("the hub evicted the direct extension: %v", err)
	}
	if v := waitProjectStatus(t, port, key, serverID(p.dir), "stopped", 2*time.Second); v.Status != "stopped" {
		t.Fatalf("project status = %q with a direct extension connected, want stopped", v.Status)
	}

	// The extension leaves: the hub picks the project up on a later sweep.
	_ = direct.Close(websocket.StatusNormalClosure, "extension closed")
	waitProjectStatus(t, port, key, serverID(p.dir), "connected", 3*time.Second)
}

// A Firefox background page presents moz-extension://<uuid>, not a Chrome
// origin, so the handshake allowlist must carry that scheme too or a Firefox
// extension can never reach the hub.
func TestExtensionHandshakeAcceptsAFirefoxOrigin(t *testing.T) {
	port, key := startTestHub(t, func() map[string]int { return map[string]int{} })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, resp, err := websocket.Dial(ctx, "ws://127.0.0.1:"+itoa(port)+"/api/hub?key="+key,
		&websocket.DialOptions{HTTPHeader: http.Header{
			"Origin": []string{"moz-extension://6c1a2b3d-0f4e-4a5b-8c7d-9e0f1a2b3c4d"},
		}})
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("a Firefox extension origin was refused: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "test done")

	// Accepted means the hub treats the socket as its extension: the first
	// frame it sends is the full hub_state.
	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read the first frame: %v", err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("first frame type = %v, want text", typ)
	}
	var frame map[string]any
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("first frame is not JSON: %v", err)
	}
	if !isHubMessage(frame, "hub_state") {
		t.Fatalf("first frame = %#v, want hub_state", frame)
	}
}
