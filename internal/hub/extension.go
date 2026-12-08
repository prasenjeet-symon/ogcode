package hub

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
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

// extConn is the single extension socket. missed counts the hub pings sent
// without a pong; two in a row close the link so the extension reconnects.
type extConn struct {
	conn     *websocket.Conn
	writeM   sync.Mutex
	missed   atomic.Int32
	done     chan struct{}
	once     sync.Once
	closeErr error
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
		OriginPatterns: []string{"chrome-extension://*"},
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
	h.serveExtension(r.Context(), conn)
}

// serveExtension holds the outer socket: it reads extension frames until the
// connection ends, answers pings, and probes for pongs in the background.
func (h *Hub) serveExtension(ctx context.Context, conn *websocket.Conn) {
	conn.SetReadLimit(maxFrameBytes)

	ec, stale := h.attachExtension(conn)
	h.failPending(stale)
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
				slog.Warn("hub: extension link ended", "err", err)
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

// attachExtension installs ec as the live extension and returns the socket it
// replaced together with that socket's in-flight ops, which the new extension
// can never answer.
func (h *Hub) attachExtension(conn *websocket.Conn) (*extConn, []*pendingOp) {
	ec := &extConn{conn: conn, done: make(chan struct{})}
	h.mu.Lock()
	old := h.ext
	h.ext = ec
	stale := h.takeAllPendingLocked()
	h.mu.Unlock()
	if old != nil {
		_ = old.close(websocket.StatusNormalClosure, "replaced by a new pairing")
	}
	if old != nil {
		slog.Info("hub: extension reconnected")
	} else {
		slog.Info("hub: extension connected")
	}
	return ec, stale
}

// detachExtension clears the live socket when it is still ec and fails the ops
// it owed: a result can no longer arrive for them.
func (h *Hub) detachExtension(ec *extConn) {
	h.mu.Lock()
	if h.ext != ec {
		h.mu.Unlock()
		return
	}
	h.ext = nil
	stale := h.takeAllPendingLocked()
	h.mu.Unlock()
	h.failPending(stale)
	slog.Info("hub: extension disconnected")
}

// takeAllPendingLocked drains the pending map so the caller can fail those
// ops outside the lock.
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
				slog.Warn("hub: extension missed two pongs; closing the link")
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

// handleExtensionFrame routes one frame from the extension to the project its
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
	h.mu.Lock()
	l := h.links[server]
	h.mu.Unlock()
	if server == "" || l == nil {
		slog.Warn("hub: dropped an extension frame for an unknown server",
			"type", typ, "server", server)
		return
	}

	switch typ {
	case "result":
		h.routeResult(f, server, l)
	case "hello":
		h.forwardHello(f, server, l)
	default:
		f.del("server")
		out, err := f.encode()
		if err != nil {
			slog.Warn("hub: encoding an extension frame", "type", typ, "err", err)
			return
		}
		if err := l.write(out); err != nil {
			slog.Warn("hub: forwarding to the project failed", "dir", l.dir, "type", typ, "err", err)
		}
	}
}

// forwardHello hands one project its own hello — never another project's tabs
// — and records the version and tabs for the panel.
func (h *Hub) forwardHello(f frame, server string, l *link) {
	version := versionText(f["version"])
	var tabs []browser.TabInfo
	if raw, ok := f["tabs"]; ok {
		if err := json.Unmarshal(raw, &tabs); err != nil {
			slog.Warn("hub: dropping a malformed hello", "server", server, "err", err)
			return
		}
	}
	f.del("server")
	out, err := f.encode()
	if err != nil {
		slog.Warn("hub: encoding a hello", "server", server, "err", err)
		return
	}
	if err := l.write(out); err != nil {
		slog.Warn("hub: forwarding a hello failed", "dir", l.dir, "err", err)
		return
	}

	h.mu.Lock()
	if h.links[l.id] == l {
		l.version = version
		l.tabs = append([]browser.TabInfo(nil), tabs...)
	}
	h.mu.Unlock()
	h.broadcastState()
}

// routeResult restores an op id and delivers one result to the project that
// dispatched it. The server tag and the id prefix must name the same project
// as the pending op; anything else is dropped and the op stays pending, so a
// mis-tagged result can neither answer nor orphan another project's op.
func (h *Hub) routeResult(f frame, server string, l *link) {
	prefixed := f.text("id")
	if prefixed == "" {
		slog.Warn("hub: dropped a result with no id", "server", server)
		return
	}
	h.mu.Lock()
	p := h.pending[prefixed]
	owner := p != nil && p.link.id == server && strings.HasPrefix(prefixed, opPrefix(server)+"/")
	if owner {
		delete(h.pending, prefixed)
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
