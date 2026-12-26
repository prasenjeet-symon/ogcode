package hub

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/prasenjeet-symon/ogcode/internal/version"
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

	want := Info{Port: 7811, Key: strings.Repeat("ab", 32), PID: 4242}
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
		{http.MethodGet, "/api/hub/status"},
		{http.MethodGet, "/api/hub"},
		{http.MethodPost, "/api/hub/key?action=rotate"},
		{http.MethodPost, "/api/hub/stop"},
	}
	for _, p := range paths {
		req := httptest.NewRequest(p.method, p.path, nil)
		req.RemoteAddr = "192.0.2.9:4242" // off-box, however the Host is spelled
		req.Host = "localhost"
		req.Header.Set("Authorization", "Bearer "+h.key)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s from a foreign peer = %d, want 403", p.method, p.path, rec.Code)
		}
	}

	// Loopback peers reach the key gate.
	for _, p := range paths[1:] {
		req := httptest.NewRequest(p.method, p.path, nil)
		req.RemoteAddr = "127.0.0.1:4242"
		req.Host = "localhost"
		req.Header.Set("Authorization", "Bearer wrong")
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
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/hub/status"},
		{http.MethodPost, "/api/hub/key?action=rotate"},
		{http.MethodPost, "/api/hub/stop"},
	} {
		req, err := http.NewRequest(tc.method, "http://127.0.0.1:"+itoa(port)+tc.path, nil)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer wrong")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", tc.path, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s with a wrong key = %d, want 401", tc.method, tc.path, r.StatusCode)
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
	rotated, err := postBearer("http://127.0.0.1:"+itoa(port)+"/api/hub/key?action=rotate", key)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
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
	if resp, err := getBearer("http://127.0.0.1:"+itoa(port)+"/api/hub/status", key); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("old key status = %d, want 401", resp.StatusCode)
		}
	}
	newStatus, err := getBearer("http://127.0.0.1:"+itoa(port)+"/api/hub/status", info.Key)
	if err != nil {
		t.Fatalf("status with the new key: %v", err)
	}
	newStatus.Body.Close()
	if newStatus.StatusCode != http.StatusOK {
		t.Errorf("new key status = %d, want 200", newStatus.StatusCode)
	}

	// Stop replies and then ends Run.
	stopped, err := postBearer("http://127.0.0.1:"+itoa(port)+"/api/hub/stop", info.Key)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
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
		return saveInfo(dir, Info{Port: port, Key: key, PID: 7})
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

	conn, resp, err := websocket.Dial(ctx, "ws://127.0.0.1:"+itoa(port)+"/api/hub",
		&websocket.DialOptions{
			HTTPHeader:   http.Header{"Origin": []string{"moz-extension://6c1a2b3d-0f4e-4a5b-8c7d-9e0f1a2b3c4d"}},
			Subprotocols: []string{keySubprotocolPrefix + key},
		})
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

// An oversized frame on the extension leg must end that socket (the read
// limit), never reach a project — and the hub must keep serving everyone
// else. The fake project here is a raw websocket the test drives itself.
func TestHubDropsOversizedExtensionFrames(t *testing.T) {
	p := newProject(t, filepath.Join(t.TempDir(), "big"))
	port, key := startTestHub(t, func() map[string]int { return map[string]int{p.dir: p.port} })
	waitProjectStatus(t, port, key, serverID(p.dir), "connected", 3*time.Second)

	client := dialHub(t, port, key)
	if _, err := client.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") }); err != nil {
		t.Fatalf("wait for hub_state: %v", err)
	}
	big := strings.Repeat("x", (8<<20)+1024)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.conn.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","server":"`+serverID(p.dir)+`","tabs":[],"junk":"`+big+`"}`)); err != nil {
		t.Fatalf("write the oversized frame: %v", err)
	}
	if _, err := client.next(3 * time.Second); err == nil {
		t.Fatal("an oversized extension frame did not end the socket")
	}
	// The hub survives a fresh socket.
	client2 := dialHub(t, port, key)
	if _, err := client2.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") }); err != nil {
		t.Fatalf("hub did not serve a new extension after the oversized frame: %v", err)
	}
}

// The project leg is capped too: a bridge that sends more than maxFrameBytes
// loses its link, and the hub redials it on a later sweep.
func TestHubDropsOversizedProjectFrames(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bigproj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create project dir: %v", err)
	}
	p := newProject(t, dir)
	port, key := startTestHub(t, func() map[string]int { return map[string]int{dir: p.port} })
	waitProjectStatus(t, port, key, serverID(dir), "connected", 3*time.Second)

	client := dialHub(t, port, key)
	if _, err := client.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") }); err != nil {
		t.Fatalf("wait for hub_state: %v", err)
	}
	// Grab the hub's own bridge socket from the project side and flood it.
	p.mu.Lock()
	if len(p.conns) == 0 {
		p.mu.Unlock()
		t.Fatal("the hub never dialled the project bridge")
	}
	hubSide := p.conns[len(p.conns)-1]
	connsBefore := len(p.conns)
	p.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	payload := []byte(`{"type":"op","id":"big","op":"content","pad":"` + strings.Repeat("y", (8<<20)+1024) + `"}`)
	if err := hubSide.Write(ctx, websocket.MessageText, payload); err != nil {
		t.Fatalf("write the oversized project frame: %v", err)
	}
	// The hub's read limit kills the link; the project card drops to stopped
	// and the sweep redials — which may be too fast to ever observe the
	// stopped instant, so assert on the replacement socket instead: a new
	// bridge connection appears and the card reports connected again.
	deadline := time.Now().Add(6 * time.Second)
	for {
		p.mu.Lock()
		n := len(p.conns)
		current := n > 0 && p.conns[n-1] != hubSide
		p.mu.Unlock()
		if current && len(p.conns) >= connsBefore {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the hub never replaced the oversized-frame link")
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitProjectStatus(t, port, key, serverID(dir), "connected", 3*time.Second)
}

// An idle hub↔project link must survive the watchdog: the ping probe proves
// the socket alive, it does not end it. The old bounded-Read watchdog killed
// every idle link at its first timeout — coder/websocket closes the socket
// when the read context expires, so the rescue Ping always failed — and the
// sweep redialled, flapping every ~46 s in production. With the interval
// shrunk, several cycles pass here and the SAME bridge connection must still
// be the hub's link.
func TestHubIdleProjectLinkSurvivesWatchdogPings(t *testing.T) {
	oldInterval := linkPingInterval
	linkPingInterval = 40 * time.Millisecond
	t.Cleanup(func() { linkPingInterval = oldInterval })

	p := newProject(t, filepath.Join(t.TempDir(), "idleproj"))
	port, key := startTestHub(t, func() map[string]int { return map[string]int{p.dir: p.port} })
	waitProjectStatus(t, port, key, serverID(p.dir), "connected", 3*time.Second)

	p.mu.Lock()
	if len(p.conns) == 0 {
		p.mu.Unlock()
		t.Fatal("the hub never dialled the project bridge")
	}
	first := p.conns[len(p.conns)-1]
	p.mu.Unlock()

	// Several watchdog cycles with no application traffic at all.
	time.Sleep(400 * time.Millisecond)

	p.mu.Lock()
	n := len(p.conns)
	stillFirst := n > 0 && p.conns[n-1] == first
	p.mu.Unlock()
	if !stillFirst {
		t.Fatalf("idle link was replaced after %d connection(s); the watchdog killed a live socket", n)
	}
	waitProjectStatus(t, port, key, serverID(p.dir), "connected", 3*time.Second)
}

// Concurrent key rotations serialize: whatever the final key ends up being,
// the live hub, hub-key and hub.json must all agree on it afterwards.
func TestHubConcurrentKeyRotationsAgree(t *testing.T) {
	port, key := startTestHub(t, func() map[string]int { return map[string]int{} })
	const rotators = 6
	var wg sync.WaitGroup
	errs := make(chan error, rotators)
	statuses := make(chan int, rotators)
	for i := 0; i < rotators; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := postBearer("http://127.0.0.1:"+itoa(port)+"/api/hub/key?action=rotate", key)
			if err != nil {
				errs <- err
				return
			}
			resp.Body.Close()
			statuses <- resp.StatusCode
		}()
	}
	wg.Wait()
	close(errs)
	close(statuses)
	for err := range errs {
		t.Error(err)
	}
	// Every racer presented the ORIGINAL key, so a request whose gate ran
	// after the first completed rotation is legitimately 401; the invariant
	// is that rotations serialized without corrupting the agreed final key.
	succeeded := 0
	for code := range statuses {
		if code == http.StatusOK {
			succeeded++
		} else if code != http.StatusUnauthorized {
			t.Errorf("a concurrent rotate answered %d, want 200 or 401", code)
		}
	}
	if succeeded == 0 {
		t.Error("no concurrent rotate succeeded")
	}
	info, ok := LoadInfo()
	if !ok {
		t.Fatal("no hub.json after concurrent rotations")
	}
	fileKey, err := readKey()
	if err != nil {
		t.Fatalf("read hub-key: %v", err)
	}
	if info.Key != fileKey {
		t.Errorf("hub.json key %q != hub-key %q", info.Key, fileKey)
	}
	resp, err := getBearer("http://127.0.0.1:"+itoa(port)+"/api/hub/status", info.Key)
	if err != nil {
		t.Fatalf("status with the agreed key: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("the agreed key does not authenticate (status %d)", resp.StatusCode)
	}
}

// Rotating the key with an op in flight fails that op promptly with the
// extension-gone wording instead of leaving the caller to its timer.
func TestHubRotateFailsInFlightOpsPromptly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rotateproj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create project dir: %v", err)
	}
	p := newProject(t, dir)
	port, key := startTestHub(t, func() map[string]int { return map[string]int{dir: p.port} })
	waitProjectStatus(t, port, key, serverID(dir), "connected", 3*time.Second)
	client := dialHub(t, port, key)
	if _, err := client.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") }); err != nil {
		t.Fatalf("wait for hub_state: %v", err)
	}

	type dispatchResult struct{ err error }
	done := make(chan dispatchResult, 1)
	go func() {
		_, err := p.bridge.Dispatch(context.Background(), "content", nil, nil)
		done <- dispatchResult{err: err}
	}()
	if _, err := client.waitFor(3*time.Second, func(f map[string]any) bool { return isHubMessage(f, "op") }); err != nil {
		t.Fatalf("wait for the in-flight op: %v", err)
	}
	resp, err := postBearer("http://127.0.0.1:"+itoa(port)+"/api/hub/key?action=rotate", key)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotate = %d, want 200", resp.StatusCode)
	}
	select {
	case got := <-done:
		if got.err == nil || !strings.Contains(got.err.Error(), "disconnected from the ogcode hub") {
			t.Errorf("in-flight op after rotate = %v, want the extension-gone error", got.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the in-flight op was not failed promptly by rotation")
	}
}

func TestListenLoopbackWalksPastOccupiedDefault(t *testing.T) {
	// Occupy DefaultPort..DefaultPort+2 (a port that refuses to bind is
	// already occupied, which blocks the walk just as well). If the whole
	// walk range is taken before we start — a real hub family on this
	// machine can hold it — there is nothing to walk to: skip rather than
	// fight the environment.
	if ln, err := net.Listen("tcp", "127.0.0.1:"+itoa(DefaultPort+portWalk-1)); err == nil {
		ln.Close()
	} else {
		t.Skipf("the port-walk range is already fully occupied on this machine: %v", err)
	}
	var blockers []net.Listener
	for offset := 0; offset < 3; offset++ {
		if holder, err := net.Listen("tcp", "127.0.0.1:"+itoa(DefaultPort+offset)); err == nil {
			blockers = append(blockers, holder)
		}
	}
	defer func() {
		for _, l := range blockers {
			l.Close()
		}
	}()
	ln, port, err := listenLoopback(0)
	if err != nil {
		t.Fatalf("listenLoopback with the default port occupied: %v", err)
	}
	defer ln.Close()
	if port <= DefaultPort+2 {
		t.Errorf("walk landed on %d, want past the occupied %d..%d", port, DefaultPort, DefaultPort+2)
	}
	// An explicit non-default port is taken as given: occupied means error,
	// never a silent move to the next port.
	custom := freePort(t)
	holder, err := net.Listen("tcp", "127.0.0.1:"+itoa(custom))
	if err != nil {
		t.Fatalf("occupy the explicit port: %v", err)
	}
	defer holder.Close()
	if ln2, _, err := listenLoopback(custom); err == nil {
		ln2.Close()
		t.Errorf("explicit port %d was occupied yet listenLoopback succeeded", custom)
	}
}

// A hello whose tabs do not decode is dropped whole: the project never
// greets, and the hub survives to serve the next, well-formed hello.
func TestHubDropsMalformedHello(t *testing.T) {
	p := newProject(t, filepath.Join(t.TempDir(), "helloproj"))
	port, key := startTestHub(t, func() map[string]int { return map[string]int{p.dir: p.port} })
	waitProjectStatus(t, port, key, serverID(p.dir), "connected", 3*time.Second)
	client := dialHub(t, port, key)
	if _, err := client.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") }); err != nil {
		t.Fatalf("wait for hub_state: %v", err)
	}
	client.send(map[string]any{
		"type": "hello", "server": serverID(p.dir), "version": "9.9.9", "protocol": 1,
		"ops": []string{"content"}, "tabs": "not-an-array",
	})
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if p.bridge.Status().Version == "9.9.9" {
			t.Fatal("a malformed hello reached the project")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The hub is alive: a well-formed hello still lands.
	client.send(map[string]any{
		"type": "hello", "server": serverID(p.dir), "version": "2.0.0", "protocol": 1,
		"ops": []string{"content"}, "tabs": []map[string]any{{"id": 7, "granted": true}},
	})
	deadline = time.Now().Add(2 * time.Second)
	for p.bridge.Status().Version != "2.0.0" {
		if time.Now().After(deadline) {
			t.Fatalf("hub did not survive the malformed hello: %#v", p.bridge.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Health requires the wire protocol: ok alone (an old hub, or something
// else entirely on the port) is not a hub this build can use.
func TestHealthRequiresProtocol(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"current protocol", `{"ok":true,"protocol":2}`, true},
		{"future protocol", `{"ok":true,"protocol":99}`, false},
		{"no protocol field", `{"ok":true}`, false},
		{"not ok", `{"ok":false,"protocol":2}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			port := srv.Listener.Addr().(*net.TCPAddr).Port
			if got := Health(context.Background(), port); got != tc.want {
				t.Errorf("Health = %v, want %v", got, tc.want)
			}
		})
	}
}

// The extension may present the key purely as the ogcode-key- subprotocol:
// the hub selects it, echoes it back, and the socket works.
func TestHubAcceptsKeyViaSubprotocol(t *testing.T) {
	port, key := startTestHub(t, func() map[string]int { return map[string]int{} })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, "ws://127.0.0.1:"+itoa(port)+"/api/hub", &websocket.DialOptions{
		HTTPHeader:   http.Header{"Origin": []string{testOrigin}},
		Subprotocols: []string{"ogcode-key-" + key},
	})
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("a subprotocol-only dial was refused: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "test done")
	if got := conn.Subprotocol(); got != "ogcode-key-"+key {
		t.Errorf("negotiated subprotocol = %q, want the key protocol echoed", got)
	}
	typ, data, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageText {
		t.Fatalf("first frame: typ=%v err=%v", typ, err)
	}
	var frame map[string]any
	if err := json.Unmarshal(data, &frame); err != nil || !isHubMessage(frame, "hub_state") {
		t.Fatalf("first frame = %#v (%v), want hub_state", frame, err)
	}
}

// Ensure bounces a live hub running a different build version: it stops it
// with the Bearer key, spawns a fresh one, and returns the new hub.
func TestEnsureBouncesStaleVersionHub(t *testing.T) {
	if version.Version == "" {
		t.Skip("version bounce is disabled in a version-less build")
	}
	dir := useHubDir(t)
	key := strings.Repeat("ab", 32)
	var mu sync.Mutex
	stopped := false
	stale := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/hub/health":
			mu.Lock()
			gone := stopped
			mu.Unlock()
			if gone {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"protocol":2,"version":"v0.0.0-stale"}`))
		case "/api/hub/stop":
			if r.Header.Get("Authorization") != "Bearer "+key {
				http.Error(w, "no key", http.StatusUnauthorized)
				return
			}
			mu.Lock()
			stopped = true
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer stale.Close()
	stalePort := stale.Listener.Addr().(*net.TCPAddr).Port
	if err := saveInfo(dir, Info{Port: stalePort, Key: key, PID: 4242}); err != nil {
		t.Fatalf("seed hub.json: %v", err)
	}
	// The "fresh spawn" is another fake hub at the current version.
	fresh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"protocol":2,"version":` + strconv.Quote(version.Version) + `}`))
	}))
	defer fresh.Close()
	freshPort := fresh.Listener.Addr().(*net.TCPAddr).Port

	oldSpawn, oldStop := spawnHub, stopHub
	spawnHub = func() error { return saveInfo(dir, Info{Port: freshPort, Key: key, PID: 5151}) }
	t.Cleanup(func() { spawnHub, stopHub = oldSpawn, oldStop })

	info, err := Ensure(context.Background())
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if info.Port != freshPort {
		t.Errorf("Ensure returned port %d, want the fresh hub on %d (stale hub not bounced?)", info.Port, freshPort)
	}
	mu.Lock()
	if !stopped {
		t.Error("the stale hub was never asked to stop")
	}
	mu.Unlock()
}

// Concurrent Ensure calls all converge on the one live hub.
func TestEnsureConcurrent(t *testing.T) {
	port, key := startTestHub(t, func() map[string]int { return map[string]int{} })
	const callers = 8
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			info, err := Ensure(context.Background())
			if err == nil && (info.Port != port || info.Key != key) {
				err = fmt.Errorf("Ensure = %#v, want port %d", info, port)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

// getBearer GETs with the hub key as a Bearer token.
func getBearer(url, key string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	return http.DefaultClient.Do(req)
}

// postBearer POSTs with the hub key as a Bearer token.
func postBearer(url, key string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodPost, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	return http.DefaultClient.Do(req)
}

// The hub accepts the key only from a header — Authorization: Bearer, or the
// ogcode-key- subprotocol the extension offers on its handshake. A key in the
// query string is refused on every keyed surface and never upgrades the
// extension socket: a key in a URL lands in logs and history.
func TestHubRefusesAQueryKey(t *testing.T) {
	port, key := startTestHub(t, func() map[string]int { return map[string]int{} })

	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/hub/status?key=" + key},
		{http.MethodGet, "/api/hub/status?token=" + key},
		{http.MethodPost, "/api/hub/key?action=rotate&key=" + key},
		{http.MethodPost, "/api/hub/stop?key=" + key},
	} {
		req, err := http.NewRequest(tc.method, "http://127.0.0.1:"+itoa(port)+tc.path, nil)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401 for a key in the query", tc.method, tc.path, resp.StatusCode)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, "ws://127.0.0.1:"+itoa(port)+"/api/hub?key="+key,
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": []string{testOrigin}}})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err == nil {
		_ = conn.Close(websocket.StatusNormalClosure, "test")
		t.Fatal("the extension handshake accepted a key in the query string")
	}
	if resp != nil && resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("query-key handshake status = %d, want 401", resp.StatusCode)
	}
}

// /api/hub/health is unauthenticated, so its Host header is a gate too: a web
// page on this machine (a DNS-rebinding page resolving a foreign name to
// 127.0.0.1) sends its own Host and must be refused, while the loopback names
// the CLI and the autostart probe use are answered.
func TestHubHealthRequiresALoopbackHost(t *testing.T) {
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
	for _, tc := range []struct {
		host string
		want int
	}{
		{"localhost", http.StatusOK},
		{"localhost:7800", http.StatusOK},
		{"127.0.0.1", http.StatusOK},
		{"127.0.0.1:7800", http.StatusOK},
		{"[::1]:7800", http.StatusOK},
		{"evil.example", http.StatusForbidden},
		{"127.0.0.1.evil.example", http.StatusForbidden},
		{"192.168.1.5:7800", http.StatusForbidden},
		{"", http.StatusForbidden},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/hub/health", nil)
		req.RemoteAddr = "127.0.0.1:4242" // on-box peer, whatever the Host says
		req.Host = tc.host
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("health with Host %q = %d, want %d", tc.host, rec.Code, tc.want)
		}
	}
}

// Rotating the key closes every extension socket. Each rotated origin must go
// through the detach path: its last inventory and hub-wide tab ids are held so
// the project sees the tabs as unavailable and an op answers the retry
// message, the project is told with a merged hello, and the sweep drops the
// inventory and its tab mappings once reconnectGrace runs out instead of
// leaking ids for a browser that never comes back.
func TestHubRotateHoldsTheRotatedBrowsersInventory(t *testing.T) {
	oldGrace := reconnectGrace
	reconnectGrace = 1 * time.Second
	t.Cleanup(func() { reconnectGrace = oldGrace })

	dir := filepath.Join(t.TempDir(), "rotateheld")
	p := newProject(t, dir)
	port, key := startTestHub(t, func() map[string]int { return map[string]int{dir: p.port} })
	server := serverID(dir)
	waitProjectStatus(t, port, key, server, "connected", 3*time.Second)

	client := dialHub(t, port, key)
	if _, err := client.waitFor(2*time.Second, func(f map[string]any) bool { return isHubMessage(f, "hub_state") }); err != nil {
		t.Fatalf("wait for hub_state: %v", err)
	}
	helloFrom(client, server, "2.1.0", tabSpec(7, true, "https://chrome.test/"))
	held := waitProjectTabs(t, p, 1).Tabs[0].ID

	resp, err := postBearer("http://127.0.0.1:"+itoa(port)+"/api/hub/key?action=rotate", key)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotate = %d, want 200", resp.StatusCode)
	}
	// The rotated socket is closed with 1012 so the extension re-pairs; drop
	// any hub_state still queued ahead of the close.
	deadline := time.Now().Add(2 * time.Second)
	closedWith := websocket.StatusCode(-1)
	for time.Now().Before(deadline) {
		_, err := client.next(time.Until(deadline))
		if err == nil {
			continue
		}
		closedWith = websocket.CloseStatus(err)
		break
	}
	if closedWith != websocket.StatusServiceRestart {
		t.Errorf("rotation closed the extension with status %v, want 1012", closedWith)
	}

	// The project was told: the tab is held, not live, under the same id.
	st := waitHeldTab(t, p, held)
	kind, id := browserIdentity(testOrigin)
	if len(st.Browsers) != 1 || st.Browsers[0].Connected || st.Browsers[0].Browser != kind || st.Browsers[0].BrowserID != id {
		t.Errorf("browsers = %#v after rotation, want %s:%s held as disconnected", st.Browsers, kind, id)
	}
	tab := held
	_, err = p.bridge.Dispatch(context.Background(), "content", &tab, nil)
	if wantErr := "browser: " + fmt.Sprintf(errTabHeld, held, kind, id); err == nil || err.Error() != wantErr {
		t.Errorf("op on the held tab after rotation = %v, want %q", err, wantErr)
	}

	// Once the grace runs out the held inventory and its id are gone: the
	// mapping was dropped with it and the project was told again.
	waitProjectTabs(t, p, 0)
	_, err = p.bridge.Dispatch(context.Background(), "content", &tab, nil)
	if wantErr := "browser: " + fmt.Sprintf(errNoTabOwner, held); err == nil || err.Error() != wantErr {
		t.Errorf("op on the expired tab = %v, want %q", err, wantErr)
	}
}
