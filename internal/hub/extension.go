package hub

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

var (
	// extensionPingInterval is the hub's own liveness probe on the outer
	// socket. The extension also pings, but a socket that died silently (a
	// laptop that slept) sends nothing, so both sides probe.
	extensionPingInterval = 15 * time.Second
)

// errExtensionGone answers ops whose extension socket disappeared before the
// result arrived, so the project's caller fails now rather than at its timer.
const errExtensionGone = "browser extension disconnected from the ogcode hub"

// extConn is one browser's extension socket. The hub keeps at most one socket
// per browser origin, so Chrome and Firefox can hold it at the same time; each
// carries its own tabs, ops and version, and the hub merges what the projects
// see.
type extConn struct {
	conn     *websocket.Conn
	origin   string
	writeM   sync.Mutex
	missed   atomic.Int32
	done     chan struct{}
	once     sync.Once
	closeErr error

	// Guarded by Hub.mu: the last hello this browser sent, per project.
	// greeted records that this socket sent at least one hello: a socket that
	// never did holds no inventory of its own, so its departure must leave
	// whatever the hub is holding for its origin alone.
	version  string
	protocol int
	ops      []string
	tabs     map[string][]browser.TabInfo
	greeted  bool
}

// goneExt is one browser's last inventory, held while it reconnects: its
// version and protocol, its last hello per project, and when its socket
// dropped. A Firefox MV3 worker restarts every ~30s, so holding the inventory
// keeps a project's tabs (marked available:false) and their hub-wide ids
// stable across it; the sweep drops the entry once reconnectGrace runs out.
type goneExt struct {
	version  string
	protocol int
	tabs     map[string][]browser.TabInfo
	lostAt   time.Time
}

// copyTabInventory clones one browser's per-project tab lists, so a held
// inventory outlives the extConn that announced it.
func copyTabInventory(tabs map[string][]browser.TabInfo) map[string][]browser.TabInfo {
	out := make(map[string][]browser.TabInfo, len(tabs))
	for server, list := range tabs {
		out[server] = append([]browser.TabInfo(nil), list...)
	}
	return out
}
func (e *extConn) write(data []byte) error {
	return writeFrame(e.conn, &e.writeM, data)
}

func (e *extConn) close(status websocket.StatusCode, reason string) error {
	e.once.Do(func() {
		close(e.done)
		e.closeErr = e.conn.Close(status, reason)
	})
	return e.closeErr
}

// handleExtension upgrades the outer socket after the peer and key gates.
func (h *Hub) handleExtension(w http.ResponseWriter, r *http.Request) {
	if !h.gate(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// A Chrome background page presents chrome-extension://<id>, a
		// Firefox one moz-extension://<uuid>; nothing else may upgrade.
		OriginPatterns: []string{"chrome-extension://*", "moz-extension://*"},
		// Let the key-in-subprotocol transport negotiate: whichever of the
		// client's offered protocols we accept is echoed back, and gate()
		// has already validated the key it carries (see presentedKey).
		Subprotocols: offeredSubprotocols(r),
	})
	if err != nil {
		// Accept already wrote the rejection (not a websocket, hostile origin).
		return
	}
	defer conn.Close(websocket.StatusInternalError, "hub extension handler returned")
	h.mu.Lock()
	stopped := h.stopped
	h.mu.Unlock()
	if stopped {
		_ = conn.Close(websocket.StatusGoingAway, "hub stopping")
		return
	}
	// The origin is the browser's identity: it survives a reconnect, so the
	// same browser keeps its tab ids and a second browser is a separate client.
	h.serveExtension(r.Context(), conn, r.Header.Get("Origin"))
}

// serveExtension holds one browser's outer socket: it reads extension frames
// until the connection ends, answers pings, and probes for pongs in the
// background.
func (h *Hub) serveExtension(ctx context.Context, conn *websocket.Conn, origin string) {
	conn.SetReadLimit(maxFrameBytes)

	ec := &extConn{conn: conn, origin: origin, done: make(chan struct{}), tabs: map[string][]browser.TabInfo{}}
	h.failPending(h.attachExtension(ec))
	h.broadcastState()

	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		ec.heartbeat()
	}()

	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			if ctx.Err() == nil && !isNormalClose(err) {
				slog.Warn("hub: extension link ended", "origin", origin, "err", err)
			}
			break
		}
		if typ != websocket.MessageText {
			continue
		}
		h.handleExtensionFrame(ec, data)
	}
	h.detachExtension(ec)
	_ = ec.close(websocket.StatusNormalClosure, "extension link closed")
}

// attachExtension installs ec as its browser's live socket and returns the
// ops the socket it replaced still owed — which the new one can never answer.
func (h *Hub) attachExtension(ec *extConn) []*pendingOp {
	h.mu.Lock()
	old := h.exts[ec.origin]
	h.exts[ec.origin] = ec
	if old != nil && old.greeted && h.gone[ec.origin] == nil {
		// The socket being replaced was the browser's live inventory: hold it
		// until the new socket greets. A replacement that drops before its
		// hello must not cost the projects the tabs they still hold; the
		// first hello deletes the held entry again.
		h.gone[ec.origin] = &goneExt{
			version:  old.version,
			protocol: old.protocol,
			tabs:     copyTabInventory(old.tabs),
			lostAt:   time.Now(),
		}
	}
	stale := h.takePendingForLocked(old)
	h.mu.Unlock()
	if old != nil {
		_ = old.close(websocket.StatusNormalClosure, "replaced by a new socket from the same browser")
		slog.Info("hub: extension reconnected", "origin", ec.origin)
	} else {
		slog.Info("hub: extension connected", "origin", ec.origin)
	}
	return stale
}

// detachExtension clears the browser's socket when it is still the live one,
// fails the ops it owed, and holds its last inventory so a reconnect finds the
// same tabs under the same hub-wide ids.
func (h *Hub) detachExtension(ec *extConn) {
	h.mu.Lock()
	if h.exts[ec.origin] != ec {
		h.mu.Unlock()
		return
	}
	delete(h.exts, ec.origin)
	servers := h.holdExtensionLocked(ec)
	stale := h.takePendingForLocked(ec)
	h.mu.Unlock()

	h.failPending(stale)
	for _, server := range servers {
		h.sendMergedHello(server)
	}
	h.broadcastState()
	slog.Info("hub: extension disconnected", "origin", ec.origin)
}

// holdExtensionLocked records ec's last inventory in h.gone, so the browser's
// reconnect and every project that already knew its tabs survive (the sweep
// drops both the held inventory and the hub-wide tab mappings once
// reconnectGrace runs out), and clears the affinity ec held. It returns the
// servers ec had greeted, whose projects must be told their tabs are held now
// rather than live. A socket that never greeted leaves any inventory already
// held for its origin untouched and has no servers to tell: a hello-less
// reconnect must not overwrite what the projects still hold.
func (h *Hub) holdExtensionLocked(ec *extConn) []string {
	for server, origin := range h.affinity {
		if origin == ec.origin {
			delete(h.affinity, server)
		}
	}
	if !ec.greeted {
		return nil
	}
	h.gone[ec.origin] = &goneExt{
		version:  ec.version,
		protocol: ec.protocol,
		tabs:     copyTabInventory(ec.tabs),
		lostAt:   time.Now(),
	}
	servers := make([]string, 0, len(ec.tabs))
	for server := range ec.tabs {
		servers = append(servers, server)
	}
	return servers
}

// takePendingForLocked drains the pending map of every op one browser owed.
func (h *Hub) takePendingForLocked(ec *extConn) []*pendingOp {
	if ec == nil || len(h.pending) == 0 {
		return nil
	}
	var out []*pendingOp
	for id, p := range h.pending {
		if p.ext == ec {
			out = append(out, p)
			delete(h.pending, id)
		}
	}
	return out
}

// takeAllPendingLocked drains the pending map so the caller can fail those
// ops outside the lock (key rotation closes every socket at once).
func (h *Hub) takeAllPendingLocked() []*pendingOp {
	if len(h.pending) == 0 {
		return nil
	}
	out := make([]*pendingOp, 0, len(h.pending))
	for id, p := range h.pending {
		out = append(out, p)
		delete(h.pending, id)
	}
	return out
}

// failPending answers every op whose extension vanished.
func (h *Hub) failPending(ops []*pendingOp) {
	for _, p := range ops {
		h.answerOpError(p.link, p.original, errExtensionGone)
	}
}

// heartbeat pings the extension and closes the socket after two unanswered
// pings, so a half-open link is replaced instead of silently swallowing ops.
func (e *extConn) heartbeat() {
	ticker := time.NewTicker(extensionPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-e.done:
			return
		case <-ticker.C:
			if e.missed.Load() >= 2 {
				slog.Warn("hub: extension missed two pongs; closing the link", "origin", e.origin)
				_ = e.close(websocket.StatusGoingAway, "heartbeat timeout")
				return
			}
			e.missed.Add(1)
			if err := e.write([]byte(`{"type":"ping"}`)); err != nil {
				return
			}
		}
	}
}

// handleExtensionFrame routes one frame from a browser to the project its
// "server" tag names.
func (h *Hub) handleExtensionFrame(ec *extConn, data []byte) {
	f, typ, parseErr := decodeFrame(data)
	if parseErr != nil {
		slog.Warn("hub: dropped an unframed extension message", "err", parseErr)
		return
	}
	switch typ {
	case "ping":
		// The extension's own probe; answer without forwarding.
		if err := ec.write([]byte(`{"type":"pong"}`)); err != nil {
			slog.Debug("hub: could not answer the extension ping", "err", err)
		}
		return
	case "pong":
		ec.missed.Store(0)
		return
	case "":
		slog.Warn("hub: dropped an extension frame with no type")
		return
	}

	server := f.text("server")
	if server == "" {
		slog.Warn("hub: dropped an extension frame with no server", "type", typ)
		return
	}
	// A hello is remembered even for a project whose link is down: when the
	// link comes back the browser's tabs are already known and the merged
	// inventory goes out at once.
	if typ == "hello" {
		h.forwardHello(f, server, ec)
		return
	}

	h.mu.Lock()
	l := h.links[server]
	h.mu.Unlock()
	if l == nil {
		slog.Warn("hub: dropped an extension frame for an unknown server",
			"type", typ, "server", server)
		return
	}

	switch typ {
	case "result":
		h.routeResult(f, server, l, ec)
	default:
		// Only ping/pong/hello/result are legitimate from a browser (the
		// first three are handled above). Anything else — a forged op
		// aimed at a project, a hub_state echo — is dropped, not relayed.
		slog.Warn("hub: dropped an unknown extension frame type", "type", typ, "server", server)
	}
}

// forwardHello records one browser's view of a project and hands the project a
// merged hello: every connected browser's tabs for it, deduplicated ids, and
// the union of the ops they accept.
func (h *Hub) forwardHello(f frame, server string, ec *extConn) {
	version := versionText(f["version"])
	protocol := protocolNumber(f["protocol"])
	var ops []string
	if raw, ok := f["ops"]; ok {
		_ = json.Unmarshal(raw, &ops) // a malformed op list just means no capabilities
	}
	var tabs []browser.TabInfo
	if raw, ok := f["tabs"]; ok {
		if err := json.Unmarshal(raw, &tabs); err != nil {
			slog.Warn("hub: dropping a malformed hello", "server", server, "origin", ec.origin, "err", err)
			return
		}
	}

	h.mu.Lock()
	if h.exts[ec.origin] == ec {
		ec.version = version
		ec.protocol = protocol
		ec.ops = append([]string(nil), ops...)
		ec.tabs[server] = append([]browser.TabInfo(nil), tabs...)
		ec.greeted = true
		// A fresh hello replaces a held inventory at once: this browser is
		// live again and its tabs are available.
		delete(h.gone, ec.origin)
	}
	h.mu.Unlock()

	h.sendMergedHello(server)
	h.broadcastState()
}

// sendMergedHello gives one project the merged inventory of every browser.
// A project no browser has greeted is left alone; a disconnect still sends a
// hello so the tabs that browser owned leave the project's list. The merge and
// the write are serialized per project, so two browsers announcing at the same
// moment cannot leave the project holding the older of the two snapshots.
func (h *Hub) sendMergedHello(server string) {
	h.mu.Lock()
	l := h.links[server]
	h.mu.Unlock()
	if l == nil {
		return
	}
	l.helloMu.Lock()
	defer l.helloMu.Unlock()

	h.mu.Lock()
	if h.links[server] != l {
		h.mu.Unlock()
		return
	}
	version, protocol, ops, tabs, browsers := h.mergedHelloLocked(server)
	l.version = version
	l.tabs = tabs
	h.mu.Unlock()

	if protocol == 0 {
		protocol = 1
	}
	out, err := json.Marshal(map[string]any{
		"type":     "hello",
		"version":  version,
		"protocol": protocol,
		"ops":      ops,
		"tabs":     tabs,
		"browsers": browsers,
	})
	if err != nil {
		slog.Warn("hub: encoding a hello", "server", server, "err", err)
		return
	}
	if err := l.write(out); err != nil {
		slog.Warn("hub: forwarding a hello failed", "dir", l.dir, "err", err)
	}
}

// mergedHelloLocked builds one project's hello from every browser the hub
// knows: the connected ones first, then the ones whose inventory it is holding
// across a reconnect, each list in sorted origin order so neither the tabs nor
// the browsers array depends on map iteration. Every tab names its owner, and
// a held browser's tabs carry available:false. The affinity browser (the one
// that last answered for this project) supplies the reported version while it
// is connected.
func (h *Hub) mergedHelloLocked(server string) (string, int, []string, []browser.TabInfo, []browser.BrowserInfo) {
	version, protocol := "", 0
	ops := []string{}
	seen := map[string]bool{}
	browsers := []browser.BrowserInfo{}

	if origin := h.affinity[server]; origin != "" {
		if ec := h.exts[origin]; ec != nil {
			version, protocol = ec.version, ec.protocol
		}
	}
	origins := h.extOriginsLocked()
	for _, origin := range origins {
		ec := h.exts[origin]
		if version == "" {
			version, protocol = ec.version, ec.protocol
		}
		for _, op := range ec.ops {
			if !seen[op] {
				seen[op] = true
				ops = append(ops, op)
			}
		}
	}

	tabs := []browser.TabInfo{}
	for _, origin := range origins {
		ec := h.exts[origin]
		announced, greeted := ec.tabs[server]
		if !greeted {
			continue
		}
		kind, id := browserIdentity(origin)
		info := browser.BrowserInfo{
			Browser:   kind,
			BrowserID: id,
			Version:   ec.version,
			Protocol:  ec.protocol,
			Tabs:      len(announced),
			Connected: true,
		}
		for _, tab := range announced {
			if tab.Granted {
				info.Granted++
			}
			tab.ID = h.tabs.synthetic(origin, tab.ID)
			tab.Browser, tab.BrowserID = kind, id
			tab.Available = nil
			tabs = append(tabs, tab)
		}
		browsers = append(browsers, info)
	}
	for _, origin := range h.goneOriginsLocked() {
		g := h.gone[origin]
		held, greeted := g.tabs[server]
		if !greeted {
			continue
		}
		kind, id := browserIdentity(origin)
		info := browser.BrowserInfo{
			Browser:   kind,
			BrowserID: id,
			Version:   g.version,
			Protocol:  g.protocol,
			Tabs:      len(held),
			Connected: false,
		}
		for _, tab := range held {
			if tab.Granted {
				info.Granted++
			}
			tab.ID = h.tabs.synthetic(origin, tab.ID)
			tab.Browser, tab.BrowserID = kind, id
			available := false
			tab.Available = &available
			tabs = append(tabs, tab)
		}
		browsers = append(browsers, info)
	}
	return version, protocol, ops, tabs, browsers
}

// extOriginsLocked lists connected browsers in a stable order, so a merged
// hello and the high-range tab ids never depend on map iteration.
func (h *Hub) extOriginsLocked() []string {
	origins := make([]string, 0, len(h.exts))
	for origin := range h.exts {
		origins = append(origins, origin)
	}
	sort.Strings(origins)
	return origins
}

// routeOpLocked picks the browser that must run one op. A tab id names its
// owner outright; an op with no tab (a new-tab navigate) follows the browser
// that last answered for the project, else any browser that greeted it with a
// granted tab. It returns the raw tab id the browser announced.
func (h *Hub) routeOpLocked(server string, tab int64, hasTab bool) (*extConn, int64, bool) {
	if hasTab {
		owner, ok := h.tabs.owner(tab)
		if !ok {
			return nil, 0, false
		}
		ec := h.exts[owner.origin]
		if ec == nil {
			return nil, 0, false
		}
		return ec, owner.raw, true
	}
	if origin := h.affinity[server]; origin != "" {
		if ec := h.exts[origin]; ec != nil {
			return ec, 0, true
		}
	}
	var fallback *extConn
	for _, origin := range h.extOriginsLocked() {
		ec := h.exts[origin]
		tabs, greeted := ec.tabs[server]
		if !greeted {
			continue
		}
		for _, t := range tabs {
			if t.Granted {
				return ec, 0, true
			}
		}
		if fallback == nil {
			fallback = ec
		}
	}
	if fallback != nil {
		return fallback, 0, true
	}
	// Nothing greeted this project yet (a hello is still in flight): a
	// connected browser may try rather than refusing the op outright.
	if origins := h.extOriginsLocked(); len(origins) > 0 {
		return h.exts[origins[0]], 0, true
	}
	return nil, 0, false
}

// heldTabOwnerLocked reports the browser behind a hub-wide tab id when the hub
// is holding that browser's inventory across a reconnect. A false result
// means the id belongs to no browser the table knows, or one the sweep has
// already dropped.
func (h *Hub) heldTabOwnerLocked(tab int64) (kind, id string, ok bool) {
	owner, found := h.tabs.owner(tab)
	if !found || h.gone[owner.origin] == nil {
		return "", "", false
	}
	kind, id = browserIdentity(owner.origin)
	return kind, id, true
}

// hasGreeted reports whether any browser — connected, or held across a
// reconnect — has announced this project, which is when a reconnected project
// can be greeted right away.
func (h *Hub) hasGreeted(server string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ec := range h.exts {
		if _, ok := ec.tabs[server]; ok {
			return true
		}
	}
	for _, g := range h.gone {
		if _, ok := g.tabs[server]; ok {
			return true
		}
	}
	return false
}

// routeResult restores an op id and delivers one result to the project that
// dispatched it. The server tag, the op id prefix and the socket that answered
// must all name the same op; anything else is dropped and the op stays
// pending, so a mis-tagged result can neither answer nor orphan another
// project's op — nor can one browser answer for another.
func (h *Hub) routeResult(f frame, server string, l *link, ec *extConn) {
	prefixed := f.text("id")
	if prefixed == "" {
		slog.Warn("hub: dropped a result with no id", "server", server)
		return
	}
	h.mu.Lock()
	p := h.pending[prefixed]
	owner := p != nil && p.link.id == server && p.ext == ec && strings.HasPrefix(prefixed, opPrefix(server)+"/")
	if owner {
		delete(h.pending, prefixed)
		h.affinity[server] = ec.origin // the next tab-less op follows this browser
		f["data"] = h.restoreResultTabIDsLocked(f["data"], ec.origin)
	}
	h.mu.Unlock()
	if !owner {
		slog.Warn("hub: dropped a result whose server tag disagrees with its op id",
			"server", server, "id", prefixed)
		return
	}

	f.del("server")
	f.set("id", p.original)
	out, err := f.encode()
	if err != nil {
		slog.Warn("hub: encoding a result", "server", server, "err", err)
		return
	}
	if err := l.write(out); err != nil {
		slog.Warn("hub: delivering a result failed", "dir", l.dir, "err", err)
	}
}

// restoreResultTabIDsLocked maps the tab ids in one result back into the
// hub-wide namespace. Only the fields that carry a tab id are rewritten, and
// only when one is actually present, so every other value keeps its exact
// bytes.
func (h *Hub) restoreResultTabIDsLocked(raw json.RawMessage, origin string) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(raw, &data); err != nil {
		return raw
	}
	changed := false
	if v, ok := data["tabId"]; ok {
		// 0 is the extension's "none" sentinel, not a tab: never mint a
		// mapping for it (or for a negative, which is equally no tab).
		if n, ok := numberValue(v); ok && n > 0 {
			data["tabId"] = json.RawMessage(strconv.FormatInt(h.tabs.synthetic(origin, n), 10))
			changed = true
		}
	}
	if v, ok := data["openedTabs"]; ok {
		var ids []json.RawMessage
		if err := json.Unmarshal(v, &ids); err == nil {
			rewritten := false
			for i := range ids {
				if n, ok := numberValue(ids[i]); ok && n > 0 {
					ids[i] = json.RawMessage(strconv.FormatInt(h.tabs.synthetic(origin, n), 10))
					rewritten = true
				}
			}
			if rewritten {
				if out, err := json.Marshal(ids); err == nil {
					data["openedTabs"] = out
					changed = true
				}
			}
		}
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(data)
	if err != nil {
		return raw
	}
	return out
}
