package panebrowser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

func TestTailBufferSuffix(t *testing.T) {
	tb := &tailBuffer{}
	if got := tb.suffix(); got != "" {
		t.Fatalf("empty tail suffix = %q", got)
	}
	_, _ = tb.Write([]byte("first line\nsecond line\n"))
	if got := tb.suffix(); got != ": second line" {
		t.Fatalf("suffix = %q", got)
	}
}

// A SingletonLock left by a dead owner (a crashed browser) must not send the
// pane to a fallback profile; one held by a live process must.
func TestProfileLocked(t *testing.T) {
	dir := t.TempDir()
	if profileLocked(dir) {
		t.Fatal("no lock file reported as locked")
	}
	link := filepath.Join(dir, "SingletonLock")
	if err := os.Symlink("testhost-"+strconv.Itoa(os.Getpid()), link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if !profileLocked(dir) {
		t.Fatal("lock held by live pid not reported as locked")
	}
	// A child that has exited leaves a dead pid behind.
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Skipf("spawn failed: %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("testhost-"+strconv.Itoa(cmd.Process.Pid), link); err != nil {
		t.Fatal(err)
	}
	if profileLocked(dir) {
		t.Fatal("lock held by dead pid reported as locked")
	}
}

// A macOS pane launch must never reach the user's login Keychain — Chrome pops
// a "Keychain Not Found" dialog asking to store "Chrome" — so the darwin args
// carry --use-mock-keychain.
func TestLaunchArgsMockKeychain(t *testing.T) {
	args := launchArgs("/tmp/profile", 9222)
	got := false
	for _, a := range args {
		if a == "--use-mock-keychain" {
			got = true
		}
	}
	if runtime.GOOS == "darwin" && !got {
		t.Fatalf("darwin launch args missing --use-mock-keychain: %v", args)
	}
	if runtime.GOOS != "darwin" && got {
		t.Fatalf("non-darwin launch args should not carry --use-mock-keychain: %v", args)
	}
}

// H4: a screencast frame fanned out concurrently with Pane.Close must never
// send on a closed viewer channel. Before fanout held viewersMu (the lock
// Close closes under) this panicked with "send on closed channel".
func TestPaneFanoutConcurrentWithClose(t *testing.T) {
	for iter := 0; iter < 100; iter++ {
		p := New(t.TempDir())
		v := &viewer{frames: make(chan Frame, 4), states: make(chan PaneState, 4)}
		p.viewers[v] = struct{}{}
		stop := make(chan struct{})
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					p.fanout(Frame{SessionID: "s1", Data: []byte{1}})
				}
			}()
		}
		// Let the fan-out goroutines get going, then close under them: a frame
		// in flight between the viewer snapshot and the channel send is the
		// window the fix closes.
		for i := 0; i < 2000; i++ {
			runtime.Gosched()
		}
		p.broadcastState()
		p.Close()
		close(stop)
		wg.Wait()
		p.viewersMu.Lock()
		n := len(p.viewers)
		p.viewersMu.Unlock()
		if n != 0 {
			t.Fatalf("iter %d: %d viewers left after Close", iter, n)
		}
		closed := false
		for i := 0; i < 8; i++ {
			if _, ok := <-v.frames; !ok {
				closed = true
				break
			}
		}
		if !closed {
			t.Fatalf("iter %d: Close did not close the viewer frames channel", iter)
		}
	}
}

// M5: a launch that fails after the CDP dial must not leave p.cdp pointing at
// a live socket with no tabs. abortLaunch clears client/process/tabs without
// marking the pane closed, so the next Ensure launches again instead of
// returning nil and failing every op with "no tab is open yet".
func TestPaneAbortLaunchClearsStateForRetry(t *testing.T) {
	p := New(t.TempDir())
	live := &cdpClient{pending: map[int64]chan cdpResult{}, sessions: map[string]string{}}
	p.mu.Lock()
	p.cdp = live
	p.browser = &browserProc{httpURL: "http://127.0.0.1:1"}
	p.tabs = []*paneTab{{targetID: "t1", session: "s1"}}
	p.active = "t1"
	p.started = true
	p.mu.Unlock()
	killed := false
	p.abortLaunch(live, func() { killed = true })
	if !killed {
		t.Fatal("abortLaunch did not stop the browser process")
	}
	if p.Alive() {
		t.Fatal("aborted launch still reports alive")
	}
	p.mu.Lock()
	gotCdp, gotBrowser, gotTabs, started, closed := p.cdp, p.browser, p.tabs, p.started, p.closed
	p.mu.Unlock()
	if gotCdp != nil || gotBrowser != nil || gotTabs != nil || started || closed {
		t.Fatalf("after abort: cdp=%v browser=%v tabs=%v started=%v closed=%v", gotCdp, gotBrowser, gotTabs, started, closed)
	}
	// The next Ensure must take the launch path again (not short-circuit on a
	// live client). Point it at a binary that exits at once so the retry fails
	// fast and cleanly instead of launching a real browser.
	t.Setenv("OGCODE_PANE_PROFILE", t.TempDir())
	script := filepath.Join(t.TempDir(), "fakebrowser.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Skipf("cannot write fake browser: %v", err)
	}
	t.Setenv("OGCODE_PANE_BROWSER", script)
	if err := p.Ensure(context.Background()); err == nil {
		t.Fatal("Ensure after abort returned nil; the pane is still wedged")
	}
	if p.Alive() {
		t.Fatal("failed retry left the pane alive")
	}
}

// fakeCDP is a minimal CDP socket: it records every command and answers it
// with an empty result, enough to drive Pane.Dispatch without Chrome.
type fakeCDP struct {
	mu      sync.Mutex
	methods []string
}

func (f *fakeCDP) called(method string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.methods {
		if m == method {
			return true
		}
	}
	return false
}

func newFakeCDP(t *testing.T, p *Pane) (*cdpClient, *fakeCDP) {
	t.Helper()
	f := &fakeCDP{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusInternalError, "fake CDP done")
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var msg struct {
				ID     int64  `json:"id"`
				Method string `json:"method"`
			}
			if err := json.Unmarshal(data, &msg); err != nil {
				continue
			}
			f.mu.Lock()
			f.methods = append(f.methods, msg.Method)
			f.mu.Unlock()
			reply, _ := json.Marshal(map[string]any{"id": msg.ID, "result": map[string]any{}})
			_ = conn.Write(r.Context(), websocket.MessageText, reply)
		}
	}))
	t.Cleanup(srv.Close)
	cdp, err := dialCDP(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"))
	if err != nil {
		t.Fatalf("dial fake CDP: %v", err)
	}
	go p.readLoop(cdp)
	t.Cleanup(func() { _ = cdp.conn.Close(websocket.StatusNormalClosure, "test done") })
	return cdp, f
}

// Low (dialog gate): a modal JS dialog refuses every op on the tab, matching
// the extension lane's rule — only the dialog op may proceed. The pane gate
// used to cover OpClick alone.
func TestPaneDialogGateOnDispatch(t *testing.T) {
	p := New(t.TempDir())
	cdp, f := newFakeCDP(t, p)
	p.mu.Lock()
	p.cdp = cdp
	p.started = true
	p.tabs = []*paneTab{{targetID: "t1", session: "s1", url: "https://x/", id: -2}}
	p.active = "t1"
	p.mu.Unlock()
	defer p.Close()

	ctx := context.Background()
	p.capture.ingest("t1", "Page.javascriptDialogOpening", map[string]any{"type": "confirm", "message": "Sure?"})

	args := map[string]any{"text": "x", "selector": "#a", "expression": "1", "url": "https://y/"}
	for _, op := range []string{
		browser.OpType, browser.OpClick, browser.OpEvaluate, browser.OpNavigate,
		browser.OpSnapshot, browser.OpNetwork, browser.OpKey, browser.OpScroll, browser.OpScreenshot,
	} {
		if _, err := p.Dispatch(ctx, op, nil, args); err == nil || !strings.Contains(err.Error(), "page dialog open (confirm): Sure?") {
			t.Errorf("%s while dialog open: err = %v, want dialog gate refusal", op, err)
		}
	}
	// Nothing reached the page while the dialog was up.
	if f.called("Runtime.evaluate") || f.called("Page.navigate") || f.called("Input.dispatchMouseEvent") || f.called("Input.dispatchKeyEvent") || f.called("Page.captureScreenshot") {
		t.Error("a page op reached CDP while a dialog was modal")
	}

	// The dialog op itself stays allowed and answers the dialog.
	res, err := p.Dispatch(ctx, browser.OpDialog, nil, map[string]any{"accept": true})
	if err != nil {
		t.Fatalf("dialog op while dialog open: %v", err)
	}
	if !truthy(res["handled"]) || !f.called("Page.handleJavaScriptDialog") {
		t.Fatalf("dialog op result = %v (handle called=%v)", res, f.called("Page.handleJavaScriptDialog"))
	}

	// Once handled, page ops pass the gate again.
	if _, err := p.Dispatch(ctx, browser.OpEvaluate, nil, map[string]any{"expression": "1"}); err != nil && strings.Contains(err.Error(), "page dialog open") {
		t.Errorf("evaluate after the dialog was handled: %v", err)
	}
}
