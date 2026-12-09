package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/prasenjeet-symon/ogcode/internal/browser"
	"github.com/prasenjeet-symon/ogcode/internal/portmap"
)

// Every effect the sweep has outside this process is a package variable, so a
// test can answer pair requests from httptest servers, point the registry at
// fixtures and run the loop faster than production.
var (
	registryFor   = portmap.All
	projectClient = &http.Client{}
	sweepInterval = 2 * time.Second
	pairBudget    = 750 * time.Millisecond
	dialBudget    = 5 * time.Second
)

// link is the hub's client connection to one project bridge. Its extension
// facing state (version, tabs) is read and written under Hub.mu; writes to the
// socket are serialized by writeMu.
type link struct {
	hub     *Hub
	id      string
	dir     string
	port    int
	conn    *websocket.Conn
	writeMu sync.Mutex

	version string
	tabs    []browser.TabInfo
}

// write sends one text frame to the project, bounded by writeTimeout.
func (l *link) write(data []byte) error {
	return writeFrame(l.conn, &l.writeMu, data)
}

// pendingOp remembers which project and which browser an op id the hub
// rewrote belongs to, so the result can be restored and routed home.
type pendingOp struct {
	link     *link
	ext      *extConn
	original string
}

// pairPayload is what a project's GET /api/browser/pair hands the hub.
type pairPayload struct {
	Token string `json:"token"`
	URL   string `json:"url"`
}

// sweep is the discovery loop: every sweepInterval it re-reads the project
// registry, retires links whose project disappeared or moved, and dials the
// projects that have no link yet.
func (h *Hub) sweep(ctx context.Context) {
	defer h.wg.Done()
	ticker := time.NewTicker(sweepInterval)
	defer ticker.Stop()
	h.sweepOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.stopCh:
			return
		case <-ticker.C:
			h.sweepOnce(ctx)
		}
	}
}

// sweepOnce is one pass of the discovery loop.
func (h *Hub) sweepOnce(ctx context.Context) {
	reg := map[string]int{}
	for dir, port := range registryFor() {
		if port > 0 {
			reg[canonicalDir(dir)] = port
		}
	}

	type candidate struct {
		dir  string
		port int
	}
	var (
		retired    []*link
		candidates []candidate
	)

	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return
	}
	setChanged := !sameRegistry(h.reg, reg)
	h.reg = reg
	// A project that left the registry, or moved to another port, loses its
	// link; the bridge fails its in-flight ops as soon as the socket closes.
	for id, l := range h.links {
		port, ok := reg[l.dir]
		if !ok || port != l.port {
			delete(h.links, id)
			h.dropPendingForLocked(id)
			retired = append(retired, l)
		}
	}
	// Dial a port once even when two registry entries share it, and never
	// start a second dial for a project already being dialled — or for a port
	// another project's live link already owns.
	linkedPorts := map[int]bool{}
	for _, l := range h.links {
		linkedPorts[l.port] = true
	}
	dialed := map[int]bool{}
	for dir, port := range reg {
		id := serverID(dir)
		if h.links[id] != nil || linkedPorts[port] || h.dialing[port] || dialed[port] {
			continue
		}
		dialed[port] = true
		candidates = append(candidates, candidate{dir: dir, port: port})
	}
	for _, c := range candidates {
		h.dialing[c.port] = true
	}
	h.mu.Unlock()

	for _, l := range retired {
		slog.Info("hub: project left the registry", "dir", l.dir, "port", l.port)
		_ = l.conn.Close(websocket.StatusGoingAway, "project stopped")
	}
	if len(retired) > 0 || setChanged {
		h.broadcastState()
	}

	for _, c := range candidates {
		h.wg.Add(1)
		go func(dir string, port int) {
			defer h.wg.Done()
			h.connect(ctx, dir, port)
		}(c.dir, c.port)
	}
}

// sameRegistry reports whether two registry snapshots list the same projects
// on the same ports.
func sameRegistry(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for dir, port := range a {
		if b[dir] != port {
			return false
		}
	}
	return true
}

// connect pairs with one project and serves its link until it drops. On 401
// it re-fetches the pair payload and retries once, which covers a token the
// project rotated between the sweep and the dial.
func (h *Hub) connect(ctx context.Context, dir string, port int) {
	defer func() {
		h.mu.Lock()
		delete(h.dialing, port)
		h.mu.Unlock()
	}()

	id := serverID(dir)
	// An extension that still pairs directly (the v1 path a pre-hub build uses)
	// holds this bridge. The bridge keeps exactly one client, so dialling over
	// it would evict the extension, whose own reconnect evicts the hub right
	// back — a loop neither side wins. Yield; a later sweep takes the project
	// once the direct extension lets go.
	if extensionHoldsBridge(ctx, port) {
		slog.Debug("hub: a direct extension holds this project; not dialling", "dir", dir, "port", port)
		return
	}
	payload, err := fetchPair(ctx, port)
	if err != nil {
		slog.Debug("hub: project has no pair payload", "dir", dir, "port", port, "err", err)
		return
	}
	conn, status, err := dialProject(ctx, port, payload.Token)
	if err != nil && status == http.StatusUnauthorized {
		slog.Debug("hub: pair token was stale; retrying once", "dir", dir, "port", port)
		if payload, err = fetchPair(ctx, port); err != nil {
			return
		}
		conn, status, err = dialProject(ctx, port, payload.Token)
	}
	if err != nil {
		slog.Debug("hub: project bridge not reachable", "dir", dir, "port", port, "status", status, "err", err)
		return
	}

	l := &link{hub: h, id: id, dir: dir, port: port, conn: conn}
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		_ = conn.Close(websocket.StatusGoingAway, "hub stopping")
		return
	}
	if h.links[id] != nil {
		h.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "already linked")
		return
	}
	if want, ok := h.reg[dir]; ok && want != port {
		h.mu.Unlock()
		_ = conn.Close(websocket.StatusGoingAway, "project moved")
		return
	}
	h.links[id] = l
	h.mu.Unlock()

	slog.Info("hub: connected to project", "dir", dir, "port", port, "server", id)
	h.broadcastState()
	// A project that (re)connects gets the browsers' already-announced tabs
	// without waiting for the next hello.
	if h.hasGreeted(id) {
		h.sendMergedHello(id)
	}
	h.readLink(ctx, l)
}

// readLink reads the project's frames until the socket ends. The link's
// reader owns liveness: no sweep, timer or probe decides a project is gone.
func (h *Hub) readLink(ctx context.Context, l *link) {
	l.conn.SetReadLimit(maxFrameBytes)
	for {
		typ, data, err := l.conn.Read(ctx)
		if err != nil {
			if ctx.Err() == nil && !isNormalClose(err) {
				slog.Warn("hub: project link ended", "dir", l.dir, "err", err)
			}
			break
		}
		if typ != websocket.MessageText {
			continue
		}
		if err := h.handleProjectFrame(l, data); err != nil {
			slog.Warn("hub: dropping a project frame", "dir", l.dir, "err", err)
		}
	}
	h.retire(l)
}

// retire removes a dead link and every op it still owed, then tells the panel.
func (h *Hub) retire(l *link) {
	h.mu.Lock()
	if h.links[l.id] != l {
		h.mu.Unlock()
		return
	}
	delete(h.links, l.id)
	delete(h.affinity, l.id)
	h.dropPendingForLocked(l.id)
	h.mu.Unlock()

	slog.Info("hub: project link down", "dir", l.dir, "port", l.port)
	h.broadcastState()
}

// handleProjectFrame answers a project's liveness ping itself and forwards
// everything else to the extension under the project's server tag.
func (h *Hub) handleProjectFrame(l *link, data []byte) error {
	f, typ, err := decodeFrame(data)
	if err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	if typ == "" {
		return errors.New("frame has no type")
	}
	switch typ {
	case "ping":
		// The project's probe never reaches the extension; the hub is its
		// extension now.
		return l.write([]byte(`{"type":"pong"}`))
	case "pong":
		return nil
	}

	if typ == "op" {
		id := f.text("id")
		if id == "" {
			return errors.New("op frame has no id")
		}
		tab, hasTab := f.number("tab")

		h.mu.Lock()
		if h.stopped {
			h.mu.Unlock()
			h.answerOpError(l, id, errNoExtension)
			return nil
		}
		ext, raw, ok := h.routeOpLocked(l.id, tab, hasTab)
		if !ok {
			h.mu.Unlock()
			// No browser holds this op's tab (or no browser is connected): answer
			// at once so the caller does not wait out the bridge's op budget.
			if hasTab {
				h.answerOpError(l, id, fmt.Sprintf(errNoTabOwner, tab))
			} else {
				h.answerOpError(l, id, errNoExtension)
			}
			return nil
		}
		prefixed := opPrefix(l.id) + "/" + id
		h.pending[prefixed] = &pendingOp{link: l, ext: ext, original: id}
		h.mu.Unlock()

		f.set("id", prefixed)
		f.set("server", l.id)
		if hasTab {
			f.setNumber("tab", raw)
		}
		out, err := f.encode()
		if err != nil {
			h.dropPending(prefixed)
			return fmt.Errorf("encode op: %w", err)
		}
		if err := ext.write(out); err != nil {
			h.dropPending(prefixed)
			// The browser vanished between the check and the write; the project
			// still deserves an answer.
			h.answerOpError(l, id, errNoExtension)
			return nil
		}
		return nil
	}

	// Anything else a bridge chooses to send: verbatim plus the tag, to every
	// browser, so each panel sees the same project state.
	f.set("server", l.id)
	out, err := f.encode()
	if err != nil {
		return fmt.Errorf("encode %s: %w", typ, err)
	}
	h.broadcastToExtensions(out)
	return nil
}

// answerOpError answers a project op that never reached an extension.
func (h *Hub) answerOpError(l *link, id, msg string) {
	data, err := json.Marshal(struct {
		Type  string `json:"type"`
		ID    string `json:"id"`
		Ok    bool   `json:"ok"`
		Error string `json:"error"`
	}{Type: "result", ID: id, Ok: false, Error: msg})
	if err != nil {
		return
	}
	if err := l.write(data); err != nil {
		slog.Debug("hub: could not answer a project op", "dir", l.dir, "err", err)
	}
}

// dropPending forgets one op id.
func (h *Hub) dropPending(id string) {
	h.mu.Lock()
	delete(h.pending, id)
	h.mu.Unlock()
}

// dropPendingForLocked forgets every op a retiring link still owed.
func (h *Hub) dropPendingForLocked(server string) {
	for id, p := range h.pending {
		if p.link.id == server {
			delete(h.pending, id)
		}
	}
}

// extensionHoldsBridge reports whether a browser extension is connected to
// the project's v1 bridge directly, rather than through this hub. A project
// without the status route, or one that cannot answer, reads as free so a
// failed probe never blocks a project forever.
func extensionHoldsBridge(ctx context.Context, port int) bool {
	ctx, cancel := context.WithTimeout(ctx, pairBudget)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, projectURL(port, "/api/browser/status"), nil)
	if err != nil {
		return false
	}
	resp, err := projectClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var st struct {
		Connected bool `json:"connected"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&st); err != nil {
		return false
	}
	return st.Connected
}

// fetchPair asks a project for its pairing material over loopback.
func fetchPair(ctx context.Context, port int) (pairPayload, error) {
	ctx, cancel := context.WithTimeout(ctx, pairBudget)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		projectURL(port, "/api/browser/pair"), nil)
	if err != nil {
		return pairPayload{}, err
	}
	resp, err := projectClient.Do(req)
	if err != nil {
		return pairPayload{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return pairPayload{}, fmt.Errorf("pair: HTTP %d: %s", resp.StatusCode, body)
	}
	var payload pairPayload
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return pairPayload{}, fmt.Errorf("pair: %w", err)
	}
	if payload.Token == "" {
		return pairPayload{}, errors.New("pair: payload has no token")
	}
	return payload, nil
}

// dialProject connects to a project bridge. The URL is rebuilt against the
// loopback IP and the recorded port rather than trusted from the pair payload:
// a project may have answered a tunneled request with a host the hub cannot
// (and should not) reach. No Origin header is sent, which the bridge accepts.
func dialProject(ctx context.Context, port int, token string) (*websocket.Conn, int, error) {
	ctx, cancel := context.WithTimeout(ctx, dialBudget)
	defer cancel()
	target := "ws://127.0.0.1:" + strconv.Itoa(port) + "/api/browser/bridge?token=" + url.QueryEscape(token)
	conn, resp, err := websocket.Dial(ctx, target, nil)
	status := 0
	if resp != nil {
		status = resp.StatusCode
		if err != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}
	return conn, status, err
}

// projectURL is the loopback HTTP URL of one project surface.
func projectURL(port int, path string) string {
	return "http://127.0.0.1:" + strconv.Itoa(port) + path
}

// writeFrame sends one text frame with a bounded write; a Conn allows exactly
// one concurrent writer, so every caller serializes on mu.
func writeFrame(conn *websocket.Conn, mu *sync.Mutex, data []byte) error {
	if conn == nil {
		return errors.New("no connection")
	}
	mu.Lock()
	defer mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, data)
}

// isNormalClose reports a socket that ended without a fault worth logging.
func isNormalClose(err error) bool {
	return errors.Is(err, context.Canceled) ||
		websocket.CloseStatus(err) == websocket.StatusNormalClosure ||
		websocket.CloseStatus(err) == websocket.StatusGoingAway
}
