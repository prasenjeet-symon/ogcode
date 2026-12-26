package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const testBridgePath = "/api/browser/bridge"

const testOrigin = "chrome-extension://ogcode-test"

var tokenShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

// bridgeHandler mounts the bridge exactly the server route does.
func bridgeHandler(b *Bridge) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, AcceptOptions())
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusInternalError, "handler done")
		b.Serve(r.Context(), conn)
	}
}

// extClient plays the extension: it dials, forwards op frames to the test and
// answers any op the replies map has a canned payload for.
type extClient struct {
	conn *websocket.Conn
	ops  chan opFrame
}

func dialExt(t *testing.T, serverURL string, b *Bridge, replies map[string]map[string]any) *extClient {
	t.Helper()
	dialCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, "ws"+strings.TrimPrefix(serverURL, "http")+testBridgePath+"?token="+b.Token(), &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{testOrigin}},
	})
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		t.Fatalf("dial bridge: %v", err)
	}
	c := &extClient{conn: conn, ops: make(chan opFrame, 16)}
	go c.readLoop(replies)
	return c
}

func (c *extClient) readLoop(replies map[string]map[string]any) {
	ctx := context.Background()
	for {
		typ, data, err := c.conn.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var f opFrame
		if json.Unmarshal(data, &f) != nil || f.Type != "op" {
			continue
		}
		select {
		case c.ops <- f:
		default:
		}
		if reply, ok := replies[f.Op]; ok {
			buf, err := json.Marshal(resultFrame{Type: "result", ID: f.ID, Ok: true, Data: reply})
			if err != nil {
				continue
			}
			_ = c.conn.Write(ctx, websocket.MessageText, buf)
		}
	}
}

func (c *extClient) hello(t *testing.T, version string, tabs []TabInfo) {
	t.Helper()
	buf, err := json.Marshal(helloFrame{Type: "hello", Version: version, Tabs: tabs})
	if err != nil {
		t.Fatalf("marshal hello: %v", err)
	}
	if err := c.conn.Write(context.Background(), websocket.MessageText, buf); err != nil {
		t.Fatalf("write hello: %v", err)
	}
}

func waitConnState(t *testing.T, b *Bridge, want bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b.Status().Connected == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("bridge connected never became %v (status: %#v)", want, b.Status())
}

func TestDispatchWithoutAConnectionFailsFast(t *testing.T) {
	b := New()
	if b.Status().Connected {
		t.Fatal("a fresh bridge reports connected")
	}
	_, err := b.Dispatch(context.Background(), OpSnapshot, nil, nil)
	if !errors.Is(err, ErrNotConnected) {
		t.Fatalf("err = %v, want ErrNotConnected", err)
	}
}

func TestBridgeDispatchServesOpAndResult(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	c := dialExt(t, srv.URL, b, map[string]map[string]any{
		OpSnapshot: {"text": "hello from the page"},
		OpNavigate: {"ok": true},
	})
	c.hello(t, "1.2.3", []TabInfo{{ID: 11, URL: "https://example.test/", Title: "Example", Granted: true}})
	// The hello frame is processed asynchronously; Connected may flip before
	// the version and tabs have landed. Poll the full hello payload, not the
	// connected bit.
	deadline := time.Now().Add(2 * time.Second)
	for {
		st := b.Status()
		if st.Version == "1.2.3" && len(st.Tabs) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("bridge status never carried the hello payload (status: %#v)", st)
		}
		time.Sleep(5 * time.Millisecond)
	}

	st := b.Status()
	if st.Version != "1.2.3" {
		t.Errorf("version = %q, want 1.2.3", st.Version)
	}
	if len(st.Tabs) != 1 || st.Tabs[0].ID != 11 || st.Tabs[0].URL != "https://example.test/" {
		t.Errorf("tabs = %#v, want one tab 11 https://example.test/", st.Tabs)
	}

	res, err := b.Dispatch(context.Background(), OpSnapshot, nil, nil)
	if err != nil {
		t.Fatalf("dispatch snapshot: %v", err)
	}
	if res["text"] != "hello from the page" {
		t.Errorf("res = %#v, want text hello from the page", res)
	}
	select {
	case f := <-c.ops:
		if f.Type != "op" || f.Op != OpSnapshot {
			t.Errorf("op frame = %#v, want op snapshot", f)
		}
		if !strings.HasPrefix(f.ID, "op_") {
			t.Errorf("op id = %q, want an op_ prefix", f.ID)
		}
		if f.Tab != nil {
			t.Errorf("tab = %v on a whole-window op, want nil", *f.Tab)
		}
	default:
		t.Fatal("extension never saw the snapshot op")
	}

	n := int64(7)
	if _, err := b.Dispatch(context.Background(), OpNavigate, &n, map[string]any{"url": "https://two.test/"}); err != nil {
		t.Fatalf("dispatch navigate: %v", err)
	}
	f := <-c.ops
	if f.Op != OpNavigate || f.Tab == nil || *f.Tab != 7 {
		t.Errorf("navigate frame = %#v, want op navigate tab 7", f)
	}
	if f.Args["url"] != "https://two.test/" {
		t.Errorf("args = %#v, want url https://two.test/", f.Args)
	}
}

// TestBridgeAcceptsAResultFarPastTheOldDefaultLimit pins the read limit Serve
// raises on every new link: a screenshot reply is a base64 PNG the 32 KiB
// default refused with "message too big: read limited at 32769 bytes", and
// that failure killed the whole link. A result frame well past it must be
// delivered whole.
func TestBridgeAcceptsAResultFarPastTheOldDefaultLimit(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	big := strings.Repeat("iVBORw0KGgo", 10_000) // ~110 KB of base64-ish payload
	c := dialExt(t, srv.URL, b, map[string]map[string]any{
		OpSnapshot: {
			"format":  "png",
			"base64":  big,
			"payload": strings.Repeat("x", 64_000), // two oversized JSON strings per frame
		},
	})
	c.hello(t, "1.0.0", nil)
	waitConnState(t, b, true)

	res, err := b.Dispatch(context.Background(), OpSnapshot, nil, nil)
	if err != nil {
		t.Fatalf("dispatch snapshot: %v", err)
	}
	if got, _ := res["base64"].(string); got != big {
		t.Errorf("base64 payload length = %d, want the full %d bytes", len(got), len(big))
	}
	waitConnState(t, b, true)
}

func TestBridgeHelloAcceptsANumericVersion(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	c := dialExt(t, srv.URL, b, nil)
	// Older background.js builds sent version as the bare protocol number; the
	// bridge must still land it in Status.Version, not drop the hello as
	// malformed, and leave protocol/ops unknown.
	raw := []byte(`{"type":"hello","version":1,"tabs":[{"id":3,"url":"https://n.test/","title":"Numeric","granted":true}]}`)
	if err := c.conn.Write(context.Background(), websocket.MessageText, raw); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		st := b.Status()
		if st.Version == "1" && len(st.Tabs) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status never carried the numeric hello (status: %#v)", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
	st := b.Status()
	if st.Protocol != 0 || len(st.Ops) != 0 {
		t.Errorf("legacy hello: protocol = %d, ops = %v; want unknown (0, none)", st.Protocol, st.Ops)
	}
}

// TestBridgeHelloCarriesExtensionVersionProtocolAndOps pins the current hello
// shape: `version` is the extension semver, `protocol` is the wire revision,
// and `ops` is the capability list the extension will actually dispatch.
func TestBridgeHelloCarriesExtensionVersionProtocolAndOps(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	c := dialExt(t, srv.URL, b, nil)
	raw := []byte(`{"type":"hello","version":"1.4.0","protocol":1,"ops":["snapshot","click"],"tabs":[]}`)
	if err := c.conn.Write(context.Background(), websocket.MessageText, raw); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		st := b.Status()
		if st.Version == "1.4.0" && st.Protocol == 1 && len(st.Ops) == 2 {
			if st.Ops[0] != "snapshot" || st.Ops[1] != "click" {
				t.Fatalf("ops = %v, want [snapshot click]", st.Ops)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("status never carried version/protocol/ops (status: %#v)", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestBridgeHelloCarriesPerBrowserInventory pins the merged hello's
// `browsers` list landing in Status.Browsers, so a project can name the owner
// of every tab and say which browser the hub is holding across a reconnect.
func TestBridgeHelloCarriesPerBrowserInventory(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	c := dialExt(t, srv.URL, b, nil)
	raw := []byte(`{"type":"hello","version":"2.1.0","protocol":2,"tabs":[` +
		`{"id":7,"browser":"chrome","browserId":"lgecpjp","url":"https://example.com/","title":"Example","granted":true},` +
		`{"id":2,"browser":"firefox","browserId":"c7056cb","url":"https://ff.test/","title":"FF","granted":true,"available":false}],` +
		`"browsers":[` +
		`{"browser":"chrome","browserId":"lgecpjp","version":"2.1.0","protocol":2,"tabs":1,"granted":1,"connected":true},` +
		`{"browser":"firefox","browserId":"c7056cb","version":"2.1.0","protocol":2,"tabs":1,"granted":1,"connected":false}]}`)
	if err := c.conn.Write(context.Background(), websocket.MessageText, raw); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	st := waitForStatus(t, b, "the per-browser inventory", func(st Status) bool {
		return len(st.Browsers) == 2 && len(st.Tabs) == 2
	})
	if got := st.Browsers[0]; got.Browser != "chrome" || got.BrowserID != "lgecpjp" || !got.Connected {
		t.Errorf("browsers[0] = %#v, want the connected chrome:lgecpjp", got)
	}
	if got := st.Browsers[1]; got.Browser != "firefox" || got.BrowserID != "c7056cb" || got.Connected || got.Tabs != 1 || got.Granted != 1 {
		t.Errorf("browsers[1] = %#v, want the held firefox:c7056cb", got)
	}
	if st.Tabs[1].Available == nil || *st.Tabs[1].Available {
		t.Errorf("tabs[1].Available = %v, want false for a held tab", st.Tabs[1].Available)
	}

	// Status hands out a copy, like Tabs: a caller mutating it must not
	// rewrite the bridge's inventory.
	st.Browsers[0].Browser = "tampered"
	if again := b.Status(); again.Browsers[0].Browser != "chrome" {
		t.Errorf("after mutation the bridge reports %q, want the stored chrome", again.Browsers[0].Browser)
	}
}

// TestBridgeLegacyHelloLeavesBrowsersNil pins that a direct (pre-hub) pairing
// or an older hub that announces no `browsers` list leaves Status.Browsers
// nil, so browser_status renders its legacy shape instead of an empty block.
func TestBridgeLegacyHelloLeavesBrowsersNil(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	c := dialExt(t, srv.URL, b, nil)
	c.hello(t, "1.2.0", []TabInfo{{ID: 5, URL: "https://legacy.test/", Title: "Legacy", Granted: true}})
	st := waitForStatus(t, b, "the legacy hello", func(st Status) bool {
		return len(st.Tabs) == 1
	})
	if st.Browsers != nil {
		t.Errorf("browsers = %#v, want nil for a hello without a browsers list", st.Browsers)
	}
}

// TestBridgeDisconnectAndRePairClearBrowsers pins M10/C5: the per-browser
// inventory belongs to the link that announced it — a dropped link and a
// replacement link both report no Browsers, and Status never reports
// Browsers while it is not connected.
func TestBridgeDisconnectAndRePairClearBrowsers(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	hello := []byte(`{"type":"hello","version":"2.1.0","protocol":2,"tabs":[` +
		`{"id":7,"browser":"chrome","browserId":"lgecpjp","url":"https://example.com/","title":"Example","granted":true}],` +
		`"browsers":[` +
		`{"browser":"chrome","browserId":"lgecpjp","version":"2.1.0","protocol":2,"tabs":1,"granted":1,"connected":true}]}`)

	c := dialExt(t, srv.URL, b, nil)
	if err := c.conn.Write(context.Background(), websocket.MessageText, hello); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	waitForStatus(t, b, "the per-browser inventory", func(st Status) bool {
		return len(st.Browsers) == 1 && len(st.Tabs) == 1
	})

	// A disconnect drops the inventory: connected false, Browsers empty.
	if err := c.conn.Close(websocket.StatusNormalClosure, "extension vanished"); err != nil {
		t.Logf("close: %v", err)
	}
	st := waitForStatus(t, b, "the disconnect", func(st Status) bool { return !st.Connected })
	if st.State != StateNoExtension {
		t.Errorf("state after disconnect = %q, want %q", st.State, StateNoExtension)
	}
	if len(st.Browsers) != 0 {
		t.Errorf("browsers after disconnect = %#v, want empty", st.Browsers)
	}

	// A hello with browsers, then a replacement link: the new link must not
	// inherit the old inventory before its own hello lands.
	cA := dialExt(t, srv.URL, b, nil)
	if err := cA.conn.Write(context.Background(), websocket.MessageText, hello); err != nil {
		t.Fatalf("write hello A: %v", err)
	}
	waitForStatus(t, b, "the re-paired inventory", func(st Status) bool {
		return st.Connected && len(st.Browsers) == 1
	})
	cB := dialExt(t, srv.URL, b, nil)
	defer cB.conn.Close(websocket.StatusNormalClosure, "done")
	st = waitForStatus(t, b, "the replacement link", func(st Status) bool {
		return st.Connected && !st.Greeted
	})
	if len(st.Browsers) != 0 || len(st.Tabs) != 0 {
		t.Errorf("replacement link inherited inventory: browsers=%#v tabs=%#v", st.Browsers, st.Tabs)
	}
}

func TestBridgeAnswersPing(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	dialCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, "ws"+strings.TrimPrefix(srv.URL, "http")+testBridgePath+"?token="+b.Token(), &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{testOrigin}},
	})
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	ctx := context.Background()
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"ping"}`)); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var m map[string]string
	if json.Unmarshal(data, &m) != nil || m["type"] != "pong" {
		t.Fatalf("reply = %s, want a pong frame", data)
	}
}

func TestBridgeRePairFailsPendingOps(t *testing.T) {
	b := New()
	srvA := httptest.NewServer(bridgeHandler(b))
	defer srvA.Close()

	cA := dialExt(t, srvA.URL, b, nil) // no canned replies: the op stays pending
	cA.hello(t, "1.0", nil)
	waitConnState(t, b, true)

	result := make(chan error, 1)
	go func() {
		_, err := b.Dispatch(context.Background(), OpReadText, nil, map[string]any{"maxChars": 200})
		result <- err
	}()

	select {
	case f := <-cA.ops:
		if f.Op != OpReadText {
			t.Errorf("op = %q, want %q", f.Op, OpReadText)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("extension A never saw the pending op")
	}

	srvB := httptest.NewServer(bridgeHandler(b))
	defer srvB.Close()
	cB := dialExt(t, srvB.URL, b, nil)
	cB.hello(t, "2.0", nil)

	deadline := time.Now().Add(2 * time.Second)
	for b.Status().Version != "2.0" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := b.Status().Version; got != "2.0" {
		t.Fatalf("version = %q, want 2.0 after the re-pair", got)
	}

	select {
	case err := <-result:
		if !errors.Is(err, ErrNotConnected) {
			t.Fatalf("pending dispatch err = %v, want ErrNotConnected", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the pending dispatch was not failed by the re-pair")
	}
}

// Same contract as a re-pair, with nothing that succeeds it: when the socket
// dies (a closed browser), every in-flight Dispatch must fail with
// ErrNotConnected at once instead of waiting out its op timer on a link that
// cannot answer.
func TestBridgeDisconnectFailsPendingOpsImmediately(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	c := dialExt(t, srv.URL, b, nil) // no canned replies: the op stays pending
	c.hello(t, "1.0", nil)
	waitConnState(t, b, true)

	result := make(chan error, 1)
	go func() {
		_, err := b.Dispatch(context.Background(), OpReadText, nil, map[string]any{"maxChars": 200})
		result <- err
	}()

	select {
	case f := <-c.ops:
		if f.Op != OpReadText {
			t.Errorf("op = %q, want %q", f.Op, OpReadText)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("extension never saw the pending op")
	}

	// The extension's side goes away with the op still owed — no re-pair
	// comes to hand the pending set off to.
	if err := c.conn.Close(websocket.StatusNormalClosure, "extension vanished"); err != nil {
		t.Logf("close: %v", err)
	}
	waitConnState(t, b, false)

	start := time.Now()
	select {
	case err := <-result:
		if !errors.Is(err, ErrNotConnected) {
			t.Fatalf("pending dispatch err = %v, want ErrNotConnected", err)
		}
		if waited := time.Since(start); waited > 5*time.Second {
			t.Fatalf("the pending dispatch was failed %s after the disconnect, want immediately — it waited out its op timer", waited)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the pending dispatch was not failed by the disconnect")
	}
}

func TestDispatchHonoursACancelledContext(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	c := dialExt(t, srv.URL, b, nil)
	c.hello(t, "1.0", nil)
	waitConnState(t, b, true)

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := b.Dispatch(ctx, OpSnapshot, nil, nil)
	if err == nil {
		t.Fatal("dispatch succeeded although the extension never answered")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("dispatch took %s — the caller's context was ignored", elapsed)
	}
}

func TestNewWithTokenPinsThePersistedToken(t *testing.T) {
	b := New()
	// Reusing a real token's shape keeps the pin honest: 32 bytes, hex.
	pinned := NewWithToken(b.Token())
	if pinned.Token() != b.Token() {
		t.Fatalf("NewWithToken served %q, want the token it was given %q", pinned.Token(), b.Token())
	}
	if !pinned.MatchesToken(b.Token()) {
		t.Error("a bridge pinned to a token refuses the handshake that presents it")
	}
}

func TestNewWithTokenFallsBackToFreshOnBadInput(t *testing.T) {
	for _, bad := range []string{"", "not-hex", strings.Repeat("ab", 31)} {
		b := NewWithToken(bad)
		if !tokenShape.MatchString(b.Token()) {
			t.Errorf("NewWithToken(%q) served %q, want a fresh 64-hex token", bad, b.Token())
		}
		if b.MatchesToken(bad) {
			t.Errorf("NewWithToken(%q) accepted the bad input as a pairing token", bad)
		}
	}
}

func TestBridgeTokenMatchesAndRotates(t *testing.T) {
	b := New()
	token := b.Token()
	if !tokenShape.MatchString(token) {
		t.Fatalf("token = %q, want 64 lowercase hex chars", token)
	}

	if !b.MatchesToken(token) {
		t.Error("the bridge does not match its own token")
	}
	if b.MatchesToken("") || b.MatchesToken(strings.Repeat("0", 63)) || b.MatchesToken(strings.ToUpper(token)) {
		t.Error("the bridge accepted a wrong token")
	}

	rotated := b.RotateToken()
	if rotated == token {
		t.Error("RotateToken returned the same token")
	}
	if !tokenShape.MatchString(rotated) {
		t.Errorf("rotated token = %q, want 64 lowercase hex chars", rotated)
	}
	if b.MatchesToken(token) {
		t.Error("the old token still matches after rotation")
	}
	if !b.MatchesToken(rotated) {
		t.Error("the rotated token does not match")
	}
}

// waitForStatus polls the bridge until ok accepts its status, so a test waits
// for the asynchronous hello to land rather than for the connected bit alone.
func waitForStatus(t *testing.T, b *Bridge, what string, ok func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := b.Status(); ok(st) {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("bridge status never carried %s (status: %#v)", what, b.Status())
	return Status{}
}

// TestBridgeRefusesAMismatchedProtocol pins the revision gate: a paired
// extension that announces a known, different wire revision is refused before
// any op frame is written, with the update remedy in the message.
func TestBridgeRefusesAMismatchedProtocol(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	c := dialExt(t, srv.URL, b, map[string]map[string]any{OpSnapshot: {"text": "should not run"}})
	raw := []byte(`{"type":"hello","version":"9.0.0","protocol":2,"ops":["snapshot"],"tabs":[]}`)
	if err := c.conn.Write(context.Background(), websocket.MessageText, raw); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	waitForStatus(t, b, "protocol 2", func(st Status) bool { return st.Protocol == 2 })

	_, err := b.Dispatch(context.Background(), OpSnapshot, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "speaks bridge protocol 2; this server requires 1; update the extension") {
		t.Fatalf("err = %v, want the protocol mismatch refusal", err)
	}
	select {
	case f := <-c.ops:
		t.Fatalf("an op reached an incompatible extension: %#v", f)
	case <-time.After(50 * time.Millisecond):
	}
}

// TestBridgeRefusesAnOpTheHelloDoesNotList pins the capability gate: hello.ops
// is the set the extension will actually dispatch, so an op missing from it is
// refused here with the version and the remedy rather than sent to bounce.
func TestBridgeRefusesAnOpTheHelloDoesNotList(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	c := dialExt(t, srv.URL, b, map[string]map[string]any{OpSnapshot: {"text": "hello from the page"}})
	raw := []byte(`{"type":"hello","version":"1.4.0","protocol":1,"ops":["snapshot","click"],"tabs":[]}`)
	if err := c.conn.Write(context.Background(), websocket.MessageText, raw); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	waitForStatus(t, b, "the capability list", func(st Status) bool { return len(st.Ops) == 2 })

	_, err := b.Dispatch(context.Background(), OpHover, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `browser extension 1.4.0 does not support op "hover"; update the extension`) {
		t.Fatalf("err = %v, want the missing-capability refusal", err)
	}

	// A listed op still goes through: the gate refuses only what the hello
	// left out.
	res, err := b.Dispatch(context.Background(), OpSnapshot, nil, nil)
	if err != nil {
		t.Fatalf("dispatch a listed op: %v", err)
	}
	if res["text"] != "hello from the page" {
		t.Errorf("res = %#v, want the canned snapshot", res)
	}
}

// TestProtocolNumberRejectsNonWholeFloats pins the normalisation: 1.9 must
// read as unknown (0), not truncate into a revision the extension never
// claimed — while whole floats, ints in string form and absent values keep
// their meanings.
func TestProtocolNumberRejectsNonWholeFloats(t *testing.T) {
	cases := []struct {
		in   any
		want int
	}{
		{1.0, 1},
		{2.0, 2},
		{1.9, 0},
		{0.5, 0},
		{"1", 1},
		{"bogus", 0},
		{nil, 0},
	}
	for _, c := range cases {
		if got := protocolNumber(c.in); got != c.want {
			t.Errorf("protocolNumber(%#v) = %d, want %d", c.in, got, c.want)
		}
	}
}

// TestBridgeStatusStatesAndSwapClear pins the state machine and the re-pair
// hygiene: a fresh bridge is no-extension; a link that has not greeted is
// awaiting-hello; a hello with a granted tab is ready and one without is
// greeted-no-grants; and a replacement link starts clean — it never reports
// the previous extension's version, tabs or greeted bit before its own
// hello.
func TestBridgeStatusStatesAndSwapClear(t *testing.T) {
	b := New()
	if st := b.Status(); st.State != StateNoExtension || st.Connected || st.Greeted {
		t.Fatalf("fresh bridge status = %#v, want no-extension", st)
	}

	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	cA := dialExt(t, srv.URL, b, nil)
	waitConnState(t, b, true)
	if st := b.Status(); st.State != StateAwaitingHello || st.Greeted {
		t.Fatalf("linked, no hello: status = %#v, want awaiting-hello", st)
	}

	granted := []TabInfo{{ID: 3, URL: "https://a.test/", Title: "A", Granted: true}}
	cA.hello(t, "1.0", granted)
	waitForStatus(t, b, "a greeted hello", func(st Status) bool { return st.Greeted })
	if st := b.Status(); st.State != StateReady {
		t.Fatalf("hello with a granted tab: state = %q, want %q", st.State, StateReady)
	}

	ungranted := []TabInfo{{ID: 4, URL: "https://b.test/", Title: "B"}}
	cA.hello(t, "1.0", ungranted)
	st := waitForStatus(t, b, "an all-unticked hello", func(st Status) bool {
		return st.GrantedCount() == 0 && len(st.Tabs) == 1
	})
	if st.State != StateGreetedNoGrant {
		t.Fatalf("hello with no grants: state = %q, want %q", st.State, StateGreetedNoGrant)
	}

	// A second link replaces the first: inventory clears the moment the new
	// link swaps in, before the new extension has said anything.
	cB := dialExt(t, srv.URL, b, nil)
	_ = cB
	st = waitForStatus(t, b, "the replacement link", func(st Status) bool {
		return st.Connected && !st.Greeted
	})
	if st.Version != "" || len(st.Tabs) != 0 || len(st.Ops) != 0 || st.Protocol != 0 {
		t.Fatalf("replacement link inherited the old inventory: %#v", st)
	}
	if st.State != StateAwaitingHello {
		t.Fatalf("replacement link state = %q, want %q", st.State, StateAwaitingHello)
	}
}

// TestDispatchSkipsAnOpIDAlreadyInFlight pins the collision guard: when the
// next minted op id is already pending, Dispatch must mint another rather
// than overwrite the live waiter's channel and strand it. randSuffix is
// forced to a constant so the first candidate is predictable; a second
// value then lets the retry land.
func TestDispatchSkipsAnOpIDAlreadyInFlight(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	c := dialExt(t, srv.URL, b, map[string]map[string]any{OpSnapshot: {"text": "collision survived"}})
	c.hello(t, "1.0", nil)
	waitConnState(t, b, true)

	orig := randSuffix
	defer func() { randSuffix = orig }()
	calls := 0
	randSuffix = func() string {
		calls++
		if calls == 1 {
			return "deadbeef"
		}
		return "cafef00d"
	}

	// Plant a live waiter under the id Dispatch will mint first.
	b.mu.Lock()
	firstID := fmt.Sprintf("op_%d_%s", b.opSeq+1, "deadbeef")
	blocker := make(chan resultFrame, 1)
	b.pending[firstID] = blocker
	b.mu.Unlock()

	res, err := b.Dispatch(context.Background(), OpSnapshot, nil, nil)
	if err != nil {
		t.Fatalf("dispatch past the collision: %v", err)
	}
	if res["text"] != "collision survived" {
		t.Fatalf("data = %#v, want the canned reply", res)
	}

	select {
	case f := <-c.ops:
		if f.ID == firstID {
			t.Fatalf("dispatch reused the in-flight id %q", firstID)
		}
	default:
		t.Fatal("extension never saw the op frame")
	}

	// The planted waiter was not overwritten or resolved by the dispatch.
	select {
	case r := <-blocker:
		t.Fatalf("planted waiter received %#v, want it untouched", r)
	default:
	}
	b.mu.Lock()
	delete(b.pending, firstID)
	b.mu.Unlock()
}

// TestBridgeLegacyHelloWithoutProtocolOrOpsStillDispatches pins the backward
// compatibility the gates must not break: an older hello that names neither a
// protocol revision nor a capability list stays fully usable.
func TestBridgeLegacyHelloWithoutProtocolOrOpsStillDispatches(t *testing.T) {
	b := New()
	srv := httptest.NewServer(bridgeHandler(b))
	defer srv.Close()

	c := dialExt(t, srv.URL, b, map[string]map[string]any{OpSnapshot: {"text": "legacy page"}})
	raw := []byte(`{"type":"hello","version":1,"tabs":[{"id":3,"url":"https://n.test/","title":"Numeric","granted":true}]}`)
	if err := c.conn.Write(context.Background(), websocket.MessageText, raw); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	st := waitForStatus(t, b, "the legacy hello", func(st Status) bool {
		return st.Version == "1" && len(st.Tabs) == 1
	})
	if st.Protocol != 0 || len(st.Ops) != 0 {
		t.Fatalf("legacy hello: protocol = %d, ops = %v; want unknown (0, none)", st.Protocol, st.Ops)
	}

	res, err := b.Dispatch(context.Background(), OpSnapshot, nil, nil)
	if err != nil {
		t.Fatalf("dispatch after a legacy hello: %v", err)
	}
	if res["text"] != "legacy page" {
		t.Errorf("res = %#v, want the canned snapshot", res)
	}
}
