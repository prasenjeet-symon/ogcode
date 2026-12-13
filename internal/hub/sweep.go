package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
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
	// dialBackoffBase/Max bound the per-port failure backoff in the sweep:
	// a project that is down or unpair-able is retried no oftener than the
	// current backoff. Package vars like sweepInterval so a test can shrink
	// them.
	dialBackoffBase = 2 * time.Second
	dialBackoffMax  = 5 * time.Minute
	// linkPingInterval is how often readLink's watchdog probes the project
	// with a websocket-level Ping. The bridge answers pings itself,
	// invisibly to Read, but a successful Ping also proves the socket is
	// alive, so an idle-but-live link is never closed; a failed Ping ends
	// it. The probe runs from its own goroutine because coder/websocket
	// closes the underlying socket when a Read's context times out
	// (setupReadTimeout's AfterFunc calls close) — a bounded Read can
	// never be rescued by a Ping sent after it fires.
	linkPingInterval = 45 * time.Second
	// linkPingBudget bounds one watchdog Ping.
	linkPingBudget = 10 * time.Second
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
	// helloMu serializes this project's merge-and-write, so two browsers
	// announcing at once cannot deliver their hellos out of order.
	helloMu sync.Mutex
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
	// expires is when the hub stops believing an answer can still arrive:
	// once past it the sweep prunes the op silently (the project's own op
	// timer has already fired by then, and a late result must not resurrect
	// it). Zero means the default TTL.
	expires time.Time
}

// pairPayload is what a project's GET /api/browser/pair hands the hub. Only
// the token is consumed: the dial URL is rebuilt against the recorded
// loopback port rather than trusting what the payload claims.
type pairPayload struct {
	Token string `json:"token"`
}

// pendingTTL is how long the hub waits for an extension result before
// forgetting the op, mirroring the bridge's own budgets: 30s by default,
// 60s for the slow ops, and for a download its waitMs (clamped 0..120s by
// the tool) plus 15s of headroom. An expiry the extension beats or misses
// by a hair changes nothing for the project, whose timer is the same.
func pendingTTL(op string, args json.RawMessage) time.Duration {
	const (
		defaultTTL = 30 * time.Second
		slowTTL    = 60 * time.Second
	)
	switch op {
	case "navigate", "screenshot", "wait", "evaluate":
		return slowTTL
	case "download":
		waitMs := 30000.0
		var a struct {
			WaitMs float64 `json:"waitMs"`
		}
		if len(args) > 0 && json.Unmarshal(args, &a) == nil {
			waitMs = a.WaitMs
		}
		if waitMs < 0 {
			waitMs = 0
		}
		if waitMs > 120000 {
			waitMs = 120000
		}
		return time.Duration(waitMs)*time.Millisecond + 15*time.Second
	default:
		return defaultTTL
	}
}

// dialBackoff is one port's consecutive-failure state: how long to wait
// before trying again, and whether the next failure is still news worth an
// Info line (the first) rather than Debug noise (the repeats).
type dialBackoff struct {
	next     time.Time
	failures int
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
	// Forget ops whose answer can no longer arrive in time; the project's
	// own budget has fired, so this is silent apart from a Debug line. A
	// late result for one of these ids then matches nothing and is dropped.
	now := time.Now()
	for id, p := range h.pending {
		if !p.expires.IsZero() && now.After(p.expires) {
			delete(h.pending, id)
			slog.Debug("hub: expired pending op", "id", p.original, "server", p.link.id)
		}
	}
	// A browser whose socket dropped longer ago than reconnectGrace is done
	// holding: its last inventory and its tab ids go, and every project it
	// greeted is told below, outside the lock.
	var dropped []string
	for origin, g := range h.gone {
		if now.Sub(g.lostAt) < reconnectGrace {
			continue
		}
		delete(h.gone, origin)
		h.tabs.removeOrigin(origin)
		for server := range g.tabs {
			dropped = append(dropped, server)
		}
		slog.Info("hub: dropped a reconnecting browser's inventory", "origin", origin)
	}
	// Backoff state for ports that left the registry is dead weight.
	{
		live := map[int]bool{}
		for _, port := range reg {
			live[port] = true
		}
		for port := range h.backoff {
			if !live[port] {
				delete(h.backoff, port)
			}
		}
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
		if b, ok := h.backoff[port]; ok && now.Before(b.next) {
			continue // this port failed recently; wait out its backoff
		}
		dialed[port] = true
		candidates = append(candidates, candidate{dir: dir, port: port})
	}
	for _, c := range candidates {
		h.dialing[c.port] = true
	}
	h.mu.Unlock()
	// A project whose held browser expired loses those tabs now.
	for _, server := range dropped {
		h.sendMergedHello(server)
	}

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
		h.noteDialFailure(port, dir, "pair", err)
		return
	}
	conn, status, err := dialProject(ctx, port, payload.Token)
	if err != nil && status == http.StatusUnauthorized {
		slog.Debug("hub: pair token was stale; retrying once", "dir", dir, "port", port)
		if payload, err = fetchPair(ctx, port); err != nil {
			h.noteDialFailure(port, dir, "pair", err)
			return
		}
		conn, status, err = dialProject(ctx, port, payload.Token)
	}
	if err != nil {
		h.noteDialFailure(port, dir, "dial", err)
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
	delete(h.backoff, port)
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

// noteDialFailure records one failed pair/dial against a port and schedules
// the next attempt after an exponentially backed-off wait (base doubling to
// the cap). The first failure in a run is news worth an Info line; repeats
// are Debug, so a dead project cannot spam the log every sweep. The yield
// path (a direct extension holds the bridge) is NOT a failure and never
// lands here.
func (h *Hub) noteDialFailure(port int, dir, stage string, err error) {
	h.mu.Lock()
	b := h.backoff[port]
	b.failures++
	wait := dialBackoffBase << (b.failures - 1)
	if wait > dialBackoffMax || wait <= 0 {
		wait = dialBackoffMax
	}
	b.next = time.Now().Add(wait)
	h.backoff[port] = b
	h.mu.Unlock()
	if b.failures == 1 {
		slog.Info("hub: project not reachable; backing off", "dir", dir, "port", port, "stage", stage, "retryAfter", wait, "err", err)
	} else {
		slog.Debug("hub: project still not reachable", "dir", dir, "port", port, "stage", stage, "failures", b.failures, "retryAfter", wait, "err", err)
	}
}

// readLink reads the project's frames until the socket ends. The link's
// reader owns liveness: no sweep or registry state decides a project is
// gone — only this read loop, and its ping watchdog, end a link.
func (h *Hub) readLink(ctx context.Context, l *link) {
	l.conn.SetReadLimit(maxFrameBytes)
	// The watchdog probes on its own goroutine and closes the socket when a
	// ping goes unanswered; closing the conn is what ends the Read below,
	// exactly like Bridge.keepAlive on the project side. A per-Read timeout
	// cannot do this job: coder/websocket closes the underlying socket
	// when the read context expires, so the Ping sent afterwards always
	// fails with "use of closed network connection" and every idle link
	// dies at the first timeout. Ping needs a concurrent reader to see the
	// pong; this loop is that reader.
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	go func() {
		t := time.NewTicker(linkPingInterval)
		defer t.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-t.C:
			}
			pingCtx, cancel := context.WithTimeout(ctx, linkPingBudget)
			err := l.conn.Ping(pingCtx)
			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				slog.Warn("hub: project link unresponsive", "dir", l.dir, "err", err)
				_ = l.conn.Close(websocket.StatusGoingAway, "ping timeout")
				return
			}
		}
	}()
	for {
		typ, data, err := l.conn.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			if !isNormalClose(err) {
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
		prefixed := opPrefix(l.id) + "/" + id
		if ok {
			// A project reusing an in-flight op id must not steal the first
			// op's slot: answer this one at once and leave the original
			// pending entry (and its routing) untouched.
			if _, dup := h.pending[prefixed]; dup {
				h.mu.Unlock()
				h.answerOpError(l, id, "duplicate op id in flight")
				return nil
			}
		}
		if !ok {
			// No browser holds this op's tab (or no browser is connected):
			// answer at once so the caller does not wait out the bridge's op
			// budget. A tab the hub remembers from a browser it is holding
			// across a reconnect is real, though, so it gets its own answer.
			kind, extID := "", ""
			held := false
			if hasTab {
				kind, extID, held = h.heldTabOwnerLocked(tab)
			}
			h.mu.Unlock()
			switch {
			case held:
				h.answerOpError(l, id, fmt.Sprintf(errTabHeld, tab, kind, extID))
			case hasTab:
				h.answerOpError(l, id, fmt.Sprintf(errNoTabOwner, tab))
			default:
				h.answerOpError(l, id, errNoExtension)
			}
			return nil
		}
		p := &pendingOp{link: l, ext: ext, original: id, expires: time.Now().Add(pendingTTL(f.text("op"), f["args"]))}
		h.pending[prefixed] = p
		h.mu.Unlock()

		f.set("id", prefixed)
		f.set("server", l.id)
		if hasTab {
			f.setNumber("tab", raw)
		}
		out, err := f.encode()
		if err != nil {
			h.dropPending(prefixed, p)
			return fmt.Errorf("encode op: %w", err)
		}
		if err := ext.write(out); err != nil {
			h.dropPending(prefixed, p)
			// The browser vanished between the check and the write; the project
			// still deserves an answer.
			h.answerOpError(l, id, errNoExtension)
			return nil
		}
		return nil
	}

	// The bridge protocol has no other legitimate frame types (ping/pong/op
	// are handled above; hello/result travel the other way). Broadcasting an
	// unknown type verbatim would let a project forge hub_state — the
	// extension trusts that type — so anything else is dropped, not relayed.
	slog.Warn("hub: dropped an unknown project frame type", "type", typ, "dir", l.dir)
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

// dropPending forgets one op id, but only the exact pendingOp it was handed:
// a cleanup racing a redispatch of the same id must not forget the new op.
func (h *Hub) dropPending(id string, p *pendingOp) {
	h.mu.Lock()
	if h.pending[id] == p {
		delete(h.pending, id)
	}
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
// the project's v1 bridge directly, rather than through this hub. The
// bridge keeps exactly one client, so when in doubt the hub must yield:
// a transport error, a timeout or an unexpected status all read as HELD.
// The one case that reads free without a 200 is 404 — a legacy project
// with no status route has no direct extension to evict, so link it.
func extensionHoldsBridge(ctx context.Context, port int) bool {
	ctx, cancel := context.WithTimeout(ctx, pairBudget)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, projectURL(port, "/api/browser/status"), nil)
	if err != nil {
		return true
	}
	resp, err := projectClient.Do(req)
	if err != nil {
		return true
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return false
	}
	if resp.StatusCode != http.StatusOK {
		return true
	}
	var st struct {
		Connected bool `json:"connected"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&st); err != nil {
		return true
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&payload); err != nil {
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
// (and should not) reach. The pair token rides the Authorization header, not
// the URL, so it never lands in a proxy or server log line. No Origin header
// is sent, which the bridge accepts.
func dialProject(ctx context.Context, port int, token string) (*websocket.Conn, int, error) {
	ctx, cancel := context.WithTimeout(ctx, dialBudget)
	defer cancel()
	target := "ws://127.0.0.1:" + strconv.Itoa(port) + "/api/browser/bridge"
	conn, resp, err := websocket.Dial(ctx, target, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + token}},
	})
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
