package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

// testOrigin is what a Chrome service worker presents; the hub's handshake
// allowlists exactly this scheme.
const testOrigin = "chrome-extension://ogcodetestextension"

// useHubDir points the package at a temp home and restores the real location
// when the test ends, so no test ever reads or writes ~/.ogcode.
func useHubDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := hubDir
	hubDir = func() string { return dir }
	t.Cleanup(func() { hubDir = old })
	return dir
}

// freePort reserves and releases a loopback port, so a test hub never binds
// 7800.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// startTestHub boots a hub on its own port with the injected registry and
// waits until it answers health. It returns the port and key from hub.json.
func startTestHub(t *testing.T, registry func() map[string]int) (int, string) {
	t.Helper()
	useHubDir(t)
	oldRegistry, oldSweep := registryFor, sweepInterval
	registryFor = registry
	sweepInterval = 20 * time.Millisecond
	t.Cleanup(func() {
		registryFor = oldRegistry
		sweepInterval = oldSweep
	})

	port := freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{Port: port, Quiet: true}) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			t.Error("hub did not stop after its context ended")
		}
	})

	deadline := time.Now().Add(3 * time.Second)
	for !Health(context.Background(), port) {
		if time.Now().After(deadline) {
			t.Fatalf("hub on %d never became healthy", port)
		}
		time.Sleep(10 * time.Millisecond)
	}
	info, ok := LoadInfo()
	if !ok {
		t.Fatal("hub did not write hub.json")
	}
	return port, info.Key
}

// wsClient is the scripted companion extension: it reads the outer socket into
// a channel and lets the test wait for the frame it is interested in.
type wsClient struct {
	t      *testing.T
	conn   *websocket.Conn
	frames chan map[string]any
	errs   chan error
}

func dialHub(t *testing.T, port int, key string) *wsClient {
	t.Helper()
	return dialHubOrigin(t, port, key, testOrigin)
}

// dialHubOrigin is dialHub for a specific browser origin, so a test can hold
// the hub as Chrome and as Firefox at the same time.
func dialHubOrigin(t *testing.T, port int, key, origin string) *wsClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	target := fmt.Sprintf("ws://127.0.0.1:%d/api/hub", port)
	conn, resp, err := websocket.Dial(ctx, target, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Origin": []string{origin}},
		Subprotocols: []string{keySubprotocolPrefix + key},
	})
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		t.Fatalf("dial the hub: %v", err)
	}
	c := &wsClient{
		t:      t,
		conn:   conn,
		frames: make(chan map[string]any, 64),
		errs:   make(chan error, 1),
	}
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })
	go c.readLoop()
	return c
}

func (c *wsClient) readLoop() {
	for {
		_, data, err := c.conn.Read(context.Background())
		if err != nil {
			// Keep frames open: next must see the socket error rather than a
			// zero frame, so a close status (1012 on rotation) stays readable.
			c.errs <- err
			return
		}
		var f map[string]any
		if err := json.Unmarshal(data, &f); err != nil {
			continue
		}
		c.frames <- f
	}
}

// next returns the next frame, or the socket error, or a timeout.
func (c *wsClient) next(timeout time.Duration) (map[string]any, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case f := <-c.frames:
		return f, nil
	case err := <-c.errs:
		return nil, err
	case <-timer.C:
		return nil, errors.New("timed out waiting for an extension frame")
	}
}

// waitFor drops frames until pred holds, so a test can ignore the hub_state
// broadcasts that race its action.
func (c *wsClient) waitFor(timeout time.Duration, pred func(map[string]any) bool) (map[string]any, error) {
	deadline := time.Now().Add(timeout)
	for {
		f, err := c.next(time.Until(deadline))
		if err != nil {
			return nil, err
		}
		if pred(f) {
			return f, nil
		}
	}
}

func (c *wsClient) send(v any) {
	c.t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		c.t.Fatalf("marshal a frame: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.conn.Write(ctx, websocket.MessageText, data); err != nil {
		c.t.Fatalf("write a frame: %v", err)
	}
}

// hubStatus asks the live hub for its project list, presenting the key as a
// Bearer token the way the CLI does.
func hubStatus(t *testing.T, port int, key string) []serverView {
	t.Helper()
	resp, err := getBearer(fmt.Sprintf("http://127.0.0.1:%d/api/hub/status", port), key)
	if err != nil {
		t.Fatalf("GET hub status: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET hub status = %d, want 200", resp.StatusCode)
	}
	var body struct {
		Ok      bool         `json:"ok"`
		Servers []serverView `json:"servers"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode hub status: %v", err)
	}
	return body.Servers
}

// waitStatus polls until pred accepts the server list.
func waitStatus(t *testing.T, port int, key string, timeout time.Duration, pred func([]serverView) bool) []serverView {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last []serverView
	for {
		last = hubStatus(t, port, key)
		if pred(last) {
			return last
		}
		if time.Now().After(deadline) {
			t.Fatalf("hub status never satisfied the condition; last = %#v", last)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// viewOf finds one project card by server id.
func viewOf(views []serverView, server string) (serverView, bool) {
	for _, v := range views {
		if v.Server == server {
			return v, true
		}
	}
	return serverView{}, false
}

func isHubMessage(f map[string]any, typ string) bool {
	s, _ := f["type"].(string)
	return s == typ
}

// waitProjectStatus waits until one project reports want.
func waitProjectStatus(t *testing.T, port int, key, server, want string, timeout time.Duration) serverView {
	t.Helper()
	views := waitStatus(t, port, key, timeout, func(views []serverView) bool {
		v, ok := viewOf(views, server)
		return ok && v.Status == want
	})
	v, _ := viewOf(views, server)
	return v
}

// dialHubExpectFails returns the HTTP status of a refused outer-socket
// handshake (0 when the connection failed before a response).
func dialHubExpectFails(t *testing.T, port int, key, origin string) (*websocket.Conn, int, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	conn, resp, err := websocket.Dial(ctx, fmt.Sprintf("ws://127.0.0.1:%d/api/hub", port),
		&websocket.DialOptions{HTTPHeader: header, Subprotocols: []string{keySubprotocolPrefix + key}})
	status := 0
	if resp != nil {
		status = resp.StatusCode
		if err != nil && resp.Body != nil {
			resp.Body.Close()
		}
	}
	return conn, status, err
}

// newProject serves the v1 pair and bridge endpoints exactly like
// internal/server does: loopback gate, token gate, chrome-extension origin,
// then browser.Bridge.Serve.
func newProject(t *testing.T, dir string) *project {
	t.Helper()
	return newProjectOn(t, dir, 0)
}

func newProjectOn(t *testing.T, dir string, port int) *project {
	t.Helper()
	bridge := browser.New()
	p := &project{dir: dir, bridge: bridge}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/browser/pair", func(w http.ResponseWriter, r *http.Request) {
		if !testLoopbackPeer(r) {
			http.Error(w, "the pair endpoint answers this machine only", http.StatusForbidden)
			return
		}
		token := bridge.Token()
		_ = json.NewEncoder(w).Encode(map[string]string{
			"token": token,
			"url":   "ws://" + r.Host + "/api/browser/bridge?token=" + token,
		})
	})
	mux.HandleFunc("/api/browser/status", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(bridge.Status())
	})
	mux.HandleFunc("/api/browser/bridge", func(w http.ResponseWriter, r *http.Request) {
		if !testLoopbackPeer(r) {
			http.Error(w, "the browser bridge answers this machine only", http.StatusForbidden)
			return
		}
		// The hub presents the pair token as a Bearer header; a legacy
		// direct extension still uses ?token=. Header wins.
		token := r.URL.Query().Get("token")
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
		if !bridge.MatchesToken(token) {
			http.Error(w, "pairing token missing or wrong", http.StatusUnauthorized)
			return
		}
		conn, err := websocket.Accept(w, r, browser.AcceptOptions())
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusInternalError, "bridge handler returned")
		p.track(conn)
		defer p.untrack(conn)
		bridge.Serve(r.Context(), conn)
	})

	if port == 0 {
		p.srv = httptest.NewServer(mux)
	} else {
		ln, err := listenRetry(port, 2*time.Second)
		if err != nil {
			t.Fatalf("rebind project on port %d: %v", port, err)
		}
		p.srv = httptest.NewUnstartedServer(mux)
		p.srv.Listener.Close()
		p.srv.Listener = ln
		p.srv.Start()
	}
	p.port = p.srv.Listener.Addr().(*net.TCPAddr).Port
	t.Cleanup(p.srv.Close)
	return p
}

// dialProjectDirect connects to a project's v1 bridge the way an extension
// built before the hub does: /api/browser/bridge with the pair token and a
// chrome-extension origin.
func dialProjectDirect(t *testing.T, p *project) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	target := fmt.Sprintf("ws://127.0.0.1:%d/api/browser/bridge?token=%s", p.port, p.bridge.Token())
	conn, resp, err := websocket.Dial(ctx, target, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{testOrigin}},
	})
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		t.Fatalf("dial the project bridge directly: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })
	// A hello is what makes the bridge report Connected; the hub reads status.
	data, err := json.Marshal(map[string]any{
		"type": "hello", "protocol": 1, "version": "1.4.0",
		"ops": []string{}, "tabs": []any{},
	})
	if err != nil {
		t.Fatalf("marshal a direct hello: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatalf("write a direct hello: %v", err)
	}
	return conn
}

// project is one fake ogcode project server plus the bridge inside it.
type project struct {
	dir    string
	port   int
	bridge *browser.Bridge
	srv    *httptest.Server

	mu    sync.Mutex
	conns []*websocket.Conn
}

// track records the hub's bridge connection, so kill can drop it the way a
// killed process would. httptest.Server.Close does not close hijacked
// websockets on its own.
func (p *project) track(conn *websocket.Conn) {
	p.mu.Lock()
	p.conns = append(p.conns, conn)
	p.mu.Unlock()
}

func (p *project) untrack(conn *websocket.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, c := range p.conns {
		if c == conn {
			p.conns = append(p.conns[:i], p.conns[i+1:]...)
			return
		}
	}
}

// kill stops the project and every bridge connection it served.
func (p *project) kill() {
	p.mu.Lock()
	conns := append([]*websocket.Conn(nil), p.conns...)
	p.conns = nil
	p.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close(websocket.StatusGoingAway, "project stopped")
	}
	p.srv.Close()
}

// testLoopbackPeer mirrors internal/server's peer gate: the connection's
// address decides, never the Host header.
func testLoopbackPeer(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func listenRetry(port int, budget time.Duration) (net.Listener, error) {
	deadline := time.Now().Add(budget)
	for {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			return ln, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(20 * time.Millisecond)
	}
}
