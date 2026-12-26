// Package hub is the machine-local daemon that multiplexes every ogcode
// project's browser bridge behind one loopback port and one permanent key.
//
// The hub is a server to the companion extension and a client to each project
// server: it speaks the existing v1 bridge protocol to them, so no server or
// bridge change is needed. Operations travel project -> hub -> extension and
// results extension -> hub -> project; every frame crossing the outer socket
// carries a "server" tag naming the project it belongs to.
package hub

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/prasenjeet-symon/ogcode/internal/browser"
	"github.com/prasenjeet-symon/ogcode/internal/version"
)

const (
	// DefaultPort is the loopback port the hub prefers. It sits below the
	// project range (9595+) and nothing else in the repo claims it.
	DefaultPort = 7800
	// Protocol is the outer (hub <-> extension) wire revision.
	Protocol = 2

	// portWalk is how many ports above DefaultPort the hub tries before giving
	// up, so a foreign listener on 7800 degrades to "hub on another port".
	portWalk = 10

	// maxFrameBytes bounds one outer frame. A screenshot result is a base64
	// image, several times coder/websocket's 32 KiB default.
	maxFrameBytes = 8 << 20

	// writeTimeout bounds one frame write on any socket, so a stalled peer
	// cannot hold a write lock forever.
	writeTimeout = 10 * time.Second
)

// errNoExtension is the result a project gets when it dispatches an op while
// no browser holds an outer socket. The wording points at the fix.
const errNoExtension = "browser extension is not connected to the ogcode hub: open Chrome or Firefox with ogweb"

// errNoTabOwner is the result an op gets when its tab id belongs to no
// connected browser: the tab closed, or the browser that announced it left.
const errNoTabOwner = "tab %d is not announced by any connected browser: run browser_status"

// errTabHeld is the result an op gets when its tab belongs to a browser the
// hub is still holding across a reconnect: the tab is real, its browser is
// just not answering yet, so the caller is told to retry rather than to look
// for another tab.
const errTabHeld = "tab %d belongs to %s (%s), which is disconnected right now; it reconnects on its own; retry in a moment or run browser_status"

// Options configures Run.
type Options struct {
	// Port is the preferred loopback port. Zero means DefaultPort.
	Port int
	// Quiet suppresses the human-facing banner; logs still go to slog.
	Quiet bool
}

// serverView is one project card: also the body of `hub_state.servers` and
// `GET /api/hub/status`.
type serverView struct {
	Server  string            `json:"server"`
	Project string            `json:"project"`
	Dir     string            `json:"dir"`
	Port    int               `json:"port"`
	Status  string            `json:"status"`
	Version string            `json:"version"`
	Tabs    []browser.TabInfo `json:"tabs"`
}

// hubState is what the extension receives on connect and on every change.
type hubState struct {
	Type     string       `json:"type"`
	Protocol int          `json:"protocol"`
	Version  string       `json:"version"`
	Port     int          `json:"port"`
	Servers  []serverView `json:"servers"`
}

// Hub is one running daemon: its identity, its project links and one
// extension socket per browser.
type Hub struct {
	port    int
	version string
	dir     string

	mu       sync.Mutex
	keyMu    sync.Mutex // serializes key rotation (handleKey)
	key      string
	reg      map[string]int // canonical dir -> port, refreshed by the sweep
	links    map[string]*link
	dialing  map[int]bool
	backoff  map[int]dialBackoff // port -> failure state, guarded by mu
	pending  map[string]*pendingOp
	exts     map[string]*extConn // extension origin -> live socket
	tabs     *tabTable           // every browser's tab ids in one namespace
	affinity map[string]string   // server -> origin of the browser last answering for it
	gone     map[string]*goneExt // origin -> last inventory, held across a reconnect
	stopped  bool

	stopOnce sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

// Run starts the hub in the foreground and returns when ctx ends or
// POST /api/hub/stop arrives. A second instance exits nil after saying
// "hub already running".
func Run(ctx context.Context, opts Options) error {
	dir := hubDir()
	if dir == "" {
		return errors.New("hub: cannot determine the home directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("hub: create %s: %w", dir, err)
	}
	tightenDir(dir)

	lock, locked, err := acquireLock(dir)
	if err != nil {
		return err
	}
	if !locked {
		if opts.Quiet {
			slog.Info("hub already running")
		} else {
			fmt.Println("hub already running")
		}
		return nil
	}
	defer releaseLock(lock)

	key, err := loadOrMintKey(dir)
	if err != nil {
		return err
	}
	ln, port, err := listenLoopback(opts.Port)
	if err != nil {
		return err
	}
	defer ln.Close()

	h := &Hub{
		port:     port,
		version:  version.Version,
		dir:      dir,
		key:      key,
		reg:      map[string]int{},
		links:    map[string]*link{},
		dialing:  map[int]bool{},
		backoff:  map[int]dialBackoff{},
		pending:  map[string]*pendingOp{},
		exts:     map[string]*extConn{},
		tabs:     newTabTable(),
		affinity: map[string]string{},
		gone:     map[string]*goneExt{},
		stopCh:   make(chan struct{}),
	}

	info := Info{Port: port, Key: key, PID: os.Getpid()}
	if err := saveInfo(dir, info); err != nil {
		return err
	}

	// Keep the terminal's one line useful and everything else in the log file.
	if !opts.Quiet {
		fmt.Printf("ogcode hub is listening on http://127.0.0.1:%d\n", port)
		fmt.Printf("Key: %s\n", KeyPath())
		fmt.Printf("Logs: %s\n", LogPath())
	}
	slog.Info("hub listening", "port", port, "version", h.version)

	srv := &http.Server{
		Handler:           h.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()

	h.wg.Add(1)
	go h.sweep(ctx)

	exitErr := error(nil)
	select {
	case <-ctx.Done():
	case <-h.stopCh:
	case err := <-serveErr:
		exitErr = err
	}

	h.shutdown()
	// A clean stop takes its hub.json with it — but only its own: a newer
	// hub that already replaced the file must not lose its record.
	removeInfoIfOurs(dir)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	h.wg.Wait()
	return exitErr
}

// shutdown closes every socket once: the extension learns the hub is going
// away and each project link is retired so its bridge fails in-flight ops now
// instead of at their own timeouts.
func (h *Hub) shutdown() {
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return
	}
	h.stopped = true
	exts := make([]*extConn, 0, len(h.exts))
	for origin, ec := range h.exts {
		exts = append(exts, ec)
		delete(h.exts, origin)
	}
	links := make([]*link, 0, len(h.links))
	for id, l := range h.links {
		links = append(links, l)
		delete(h.links, id)
	}
	// The projects' own dispatch timers see their socket die, so the hub does
	// not owe them an error frame here (the server is shutting down anyway).
	h.pending = map[string]*pendingOp{}
	h.mu.Unlock()

	for _, ec := range exts {
		_ = ec.close(websocket.StatusGoingAway, "hub stopping")
	}
	for _, l := range links {
		_ = l.conn.Close(websocket.StatusGoingAway, "hub stopping")
	}
}

// stop asks Run to shut down; POST /api/hub/stop uses it.
func (h *Hub) stop() {
	h.stopOnce.Do(func() { close(h.stopCh) })
}

// routes is the hub's whole HTTP surface: health, status, the extension
// websocket, key rotation and stop.
func (h *Hub) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/hub/health", h.handleHealth)
	mux.HandleFunc("/api/hub/status", h.handleStatus)
	mux.HandleFunc("/api/hub/key", h.handleKey)
	mux.HandleFunc("/api/hub/stop", h.handleStop)
	mux.HandleFunc("/api/hub", h.handleExtension)
	return mux
}

// handleHealth answers the autostart probe. It is unauthenticated but still
// loopback-only: the hub never answers a request that reached this machine
// from off-box, nor one a page on it sent under a foreign Host header (DNS
// rebinding reaches 127.0.0.1 by name and picks its own Host).
func (h *Hub) handleHealth(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackPeer(r) {
		refuseForeignPeer(w, "the hub health endpoint")
		return
	}
	if !isLoopbackHost(r.Host) {
		refuseForeignHost(w, "the hub health endpoint")
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	h.mu.Lock()
	servers := len(h.reg)
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"protocol": Protocol,
		"servers":  servers,
		"version":  h.version,
	})
}

// handleStatus reports one row per known project. It needs the key because it
// names project directories, but it is still loopback-gated first.
func (h *Hub) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !h.gate(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	h.mu.Lock()
	views := h.viewsLocked()
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "servers": views})
}

// handleKey rotates the permanent key: the new value is persisted first, then
// the live extension socket is closed with 1012 "key rotated" so it re-reads
// the key through the native host and pairs again.
func (h *Hub) handleKey(w http.ResponseWriter, r *http.Request) {
	if !h.gate(w, r) {
		return
	}
	if r.Method != http.MethodPost || r.URL.Query().Get("action") != "rotate" {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	// Serialize rotations: two concurrent rotates must never leave the live
	// key, hub-key and hub.json disagreeing about which key is current.
	h.keyMu.Lock()
	defer h.keyMu.Unlock()
	newKey, err := mintKey(h.dir)
	if err != nil {
		slog.Warn("hub: rotating the key failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	h.mu.Lock()
	h.key = newKey
	exts := make([]*extConn, 0, len(h.exts))
	held := map[string]bool{}
	var servers []string
	for origin, ec := range h.exts {
		exts = append(exts, ec)
		delete(h.exts, origin)
		// Every rotated origin goes through the detach path: its last
		// inventory and hub-wide tab ids are held across the reconnect (the
		// sweep drops both once reconnectGrace runs out) and its projects are
		// told with a merged hello, instead of keeping tabs from a socket
		// that can never answer.
		for _, server := range h.holdExtensionLocked(ec) {
			if !held[server] {
				held[server] = true
				servers = append(servers, server)
			}
		}
	}
	stale := h.takeAllPendingLocked()
	h.mu.Unlock()
	if err := saveInfo(h.dir, Info{Port: h.port, Key: newKey, PID: os.Getpid()}); err != nil {
		slog.Warn("hub: persisting the rotated key failed", "err", err)
	}
	for _, ec := range exts {
		_ = ec.close(websocket.StatusServiceRestart, "key rotated")
	}
	// The old sockets can never answer what they owed; the projects learn now.
	h.failPending(stale)
	for _, server := range servers {
		h.sendMergedHello(server)
	}
	h.broadcastState()
	slog.Info("hub: key rotated")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleStop replies first, then asks Run to shut down, so the caller sees a
// clean 200 rather than a dropped connection.
func (h *Hub) handleStop(w http.ResponseWriter, r *http.Request) {
	if !h.gate(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	go h.stop()
}

// gate is the shared admission check for keyed endpoints, in the order the
// spec fixes: peer first (403), then the key in constant time (401).
func (h *Hub) gate(w http.ResponseWriter, r *http.Request) bool {
	if !isLoopbackPeer(r) {
		refuseForeignPeer(w, "the hub")
		return false
	}
	if !h.keyMatches(presentedKey(r)) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"error": "hub key missing or wrong — run `ogcode hub key --show`",
		})
		return false
	}
	return true
}

// keySubprotocolPrefix is how the hub key rides a websocket handshake when
// the caller cannot set headers (a browser extension): the client offers
// "ogcode-key-<secret>" as a subprotocol and the hub selects it in Accept.
const keySubprotocolPrefix = "ogcode-key-"

// presentedKey extracts the hub key from a request in the fixed transport
// order: Authorization: Bearer, then the ogcode-key- subprotocol (how a
// browser extension presents it — a page cannot set headers on a WebSocket).
// The first transport that presents ANY value wins, so a wrong Bearer is not
// rescued by a right subprotocol. No query parameter is accepted: a key never
// rides a URL, where it would land in logs and history.
func presentedKey(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	for _, proto := range offeredSubprotocols(r) {
		if strings.HasPrefix(proto, keySubprotocolPrefix) {
			return strings.TrimPrefix(proto, keySubprotocolPrefix)
		}
	}
	return ""
}

// offeredSubprotocols splits the Sec-WebSocket-Protocol header the client
// offered. Accept negotiates from this list so the key protocol is selected
// and echoed back.
func offeredSubprotocols(r *http.Request) []string {
	var out []string
	for _, part := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// removeInfoIfOurs deletes hub.json only when it still names this process:
// a hub that took over the port after us has already written its own record
// and must not lose it to our exit.
func removeInfoIfOurs(dir string) {
	path := filepath.Join(dir, infoFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var info Info
	if err := json.Unmarshal(data, &info); err != nil || info.PID != os.Getpid() {
		return
	}
	if err := os.Remove(path); err != nil {
		slog.Warn("hub: removing hub.json on stop", "err", err)
	}
}

// keyMatches compares a presented key with the live one in constant time.
func (h *Hub) keyMatches(presented string) bool {
	h.mu.Lock()
	want := h.key
	h.mu.Unlock()
	return subtle.ConstantTimeCompare([]byte(want), []byte(presented)) == 1
}

// viewsLocked renders one card per registry entry, sorted by dir. A project
// whose link is down keeps its card as "stopped" — that is what lets the panel
// show a stopped project without losing its grants.
func (h *Hub) viewsLocked() []serverView {
	dirs := make([]string, 0, len(h.reg))
	for dir := range h.reg {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	views := make([]serverView, 0, len(dirs))
	for _, dir := range dirs {
		id := serverID(dir)
		view := serverView{
			Server:  id,
			Project: filepath.Base(dir),
			Dir:     dir,
			Port:    h.reg[dir],
			Status:  "stopped",
			Tabs:    []browser.TabInfo{},
		}
		if l := h.links[id]; l != nil {
			view.Status = "connected"
			view.Version = l.version
			if len(l.tabs) > 0 {
				view.Tabs = append([]browser.TabInfo(nil), l.tabs...)
			}
		}
		views = append(views, view)
	}
	return views
}

// broadcastState pushes hub_state to every connected browser. Each one gets
// the project cards with its OWN tabs, because a browser can only grant and
// drive the tabs it announced; another browser's tabs stay out of its panel.
func (h *Hub) broadcastState() {
	h.mu.Lock()
	type delivery struct {
		ec   *extConn
		data []byte
	}
	sends := make([]delivery, 0, len(h.exts))
	for _, origin := range h.extOriginsLocked() {
		ec := h.exts[origin]
		state := hubState{
			Type:     "hub_state",
			Protocol: Protocol,
			Version:  h.version,
			Port:     h.port,
			Servers:  h.viewsForLocked(ec),
		}
		data, err := json.Marshal(state)
		if err != nil {
			slog.Warn("hub: encoding hub_state", "origin", origin, "err", err)
			continue
		}
		sends = append(sends, delivery{ec: ec, data: data})
	}
	h.mu.Unlock()
	for _, s := range sends {
		if err := s.ec.write(s.data); err != nil {
			slog.Warn("hub: sending hub_state", "origin", s.ec.origin, "err", err)
		}
	}
}

// viewsForLocked renders the panel cards for one browser: the project list is
// shared, the tabs and the extension version are that browser's own.
func (h *Hub) viewsForLocked(ec *extConn) []serverView {
	views := h.viewsLocked()
	for i := range views {
		views[i].Tabs = []browser.TabInfo{}
		if tabs, ok := ec.tabs[views[i].Server]; ok {
			views[i].Tabs = append([]browser.TabInfo(nil), tabs...)
			views[i].Version = ec.version
		}
	}
	return views
}

// listenLoopback binds 127.0.0.1. The default port walks a few ports past a
// foreign listener, so an occupied 7800 degrades to "hub on another port". An
// explicit non-default port is taken as given, so the operator sees the
// conflict instead of a silent move.
func listenLoopback(want int) (net.Listener, int, error) {
	first, last := want, want
	if want <= 0 || want == DefaultPort {
		first, last = DefaultPort, DefaultPort+portWalk-1
	}
	var lastErr error
	for port := first; port <= last; port++ {
		ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			return ln, port, nil
		}
		lastErr = err
	}
	return nil, 0, fmt.Errorf("hub: listen on 127.0.0.1:%d: %w", first, lastErr)
}

// acquireLock takes the hub's single-instance lock. locked=false with a nil
// error means another hub already owns it.
func acquireLock(dir string) (*os.File, bool, error) {
	f, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("hub: open the lock file: %w", err)
	}
	if err := tryLockFile(f); err != nil {
		_ = f.Close()
		return nil, false, nil
	}
	return f, true, nil
}

func releaseLock(f *os.File) {
	if f == nil {
		return
	}
	_ = unlockFile(f)
	_ = f.Close()
}

// isLoopbackPeer reports whether the connection peer names this machine.
func isLoopbackPeer(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isLoopbackHost reports whether a request's Host header names this machine:
// localhost, or a loopback IP literal such as 127.0.0.1 or [::1], with or
// without a port. The peer check alone does not stop a page in a browser on
// this machine: it chooses the Host it sends.
func isLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func refuseForeignPeer(w http.ResponseWriter, surface string) {
	writeJSON(w, http.StatusForbidden, map[string]string{
		"error": surface + " answers this machine only",
	})
}

func refuseForeignHost(w http.ResponseWriter, surface string) {
	writeJSON(w, http.StatusForbidden, map[string]string{
		"error": surface + " answers only a loopback Host (localhost or 127.0.0.1)",
	})
}

func methodNotAllowed(w http.ResponseWriter, method string) {
	w.Header().Set("Allow", method)
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{
		"error": "use " + method,
	})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
