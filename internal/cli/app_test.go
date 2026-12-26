package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/desktop"
)

type fakeAppShell struct {
	mu       sync.Mutex
	signals  []os.Signal
	killed   bool
	waitErr  error
	waitDone chan struct{}
	waitOnce sync.Once
	waits    int
}

func (f *fakeAppShell) Signal(sig os.Signal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals = append(f.signals, sig)
	return nil
}

func (f *fakeAppShell) Kill() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.killed = true
	return nil
}

func (f *fakeAppShell) Wait() error {
	f.mu.Lock()
	f.waits++
	done := f.waitDone
	f.mu.Unlock()
	if done != nil {
		<-done
	}
	return f.waitErr
}

type fakeAppServer struct {
	signals []os.Signal
	killed  bool
	waited  bool
}

func (f *fakeAppServer) Signal(sig os.Signal) error {
	f.signals = append(f.signals, sig)
	return nil
}
func (f *fakeAppServer) Kill() error { f.killed = true; return nil }
func (f *fakeAppServer) Wait() error { f.waited = true; return nil }

type appTestCalls struct {
	mu sync.Mutex

	dir    string
	out    bytes.Buffer
	errOut bytes.Buffer

	startedServer  bool
	startDir       string
	startPort      int
	waitServerPort int
	stoppedServers []appServer
	events         []string

	ensured   bool
	shellOpts desktop.LaunchOptions
	shell     *fakeAppShell
	server    *fakeAppServer

	waitControlURL string
	attachPort     int
	attachURL      string
	detachPort     int
	detachCalled   bool
	waitedShell    bool
}

func (c *appTestCalls) event(e string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, e)
}

// baseAppDeps returns a happy-path appDeps set: server already running,
// runtime present, shell starts, control bridge healthy, attach/detach succeed.
func baseAppDeps(t *testing.T, calls *appTestCalls) appDeps {
	t.Helper()
	calls.dir = t.TempDir()
	calls.shell = &fakeAppShell{}
	calls.server = &fakeAppServer{}
	return appDeps{
		getwd: func() (string, error) { return calls.dir, nil },
		lookupPort: func(dir string) (int, bool) {
			return 0, false
		},
		serverResponds: func(port int) bool { return true },
		startServer: func(dir string, port int) (appServer, error) {
			calls.startedServer = true
			calls.startDir = dir
			calls.startPort = port
			calls.event("start-server")
			return calls.server, nil
		},
		waitServer: func(ctx context.Context, port int) error {
			calls.waitServerPort = port
			return nil
		},
		pickControlPort:  func() (int, error) { return 45678, nil },
		runtimeAvailable: func() bool { return true },
		ensure: func(ctx context.Context, progress func(string)) (string, error) {
			calls.ensured = true
			if progress != nil {
				progress("ensured runtime")
			}
			return "/fake/electron", nil
		},
		startShell: func(ctx context.Context, opts desktop.LaunchOptions) (appShell, error) {
			calls.event("start-shell")
			calls.shellOpts = opts
			return calls.shell, nil
		},
		projectAccent: func(dir string, port int) string { return "#3b82f6" },
		waitControl: func(ctx context.Context, u string) error {
			calls.waitControlURL = u
			return nil
		},
		attach: func(ctx context.Context, port int, controlURL string) error {
			calls.event("attach")
			calls.attachPort = port
			calls.attachURL = controlURL
			return nil
		},
		detach: func(ctx context.Context, port int) error {
			calls.event("detach")
			calls.detachCalled = true
			calls.detachPort = port
			return nil
		},
		waitShell: func(shell appShell) error {
			calls.event("wait-shell")
			calls.waitedShell = true
			return nil
		},
		stopServer: func(srv appServer) {
			calls.event("stop-server")
			calls.stoppedServers = append(calls.stoppedServers, srv)
		},
		out:    &calls.out,
		errOut: &calls.errOut,
	}
}

func TestAppCommandRegisteredOnRoot(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"app"})
	if err != nil {
		t.Fatalf("rootCmd.Find(app): %v", err)
	}
	if cmd == nil || cmd.Name() != "app" {
		t.Fatalf("rootCmd.Find(app) = %v, want app command", cmd)
	}
	if cmd.Short != "Open ogcode in the desktop window with the built-in browser" {
		t.Errorf("app Short = %q", cmd.Short)
	}
	found := false
	for _, c := range rootCmd.Commands() {
		if c.Name() == "app" {
			found = true
			break
		}
	}
	if !found {
		t.Error("app command is not listed under rootCmd")
	}
}

func TestAppPortFlag(t *testing.T) {
	f := appCmd.Flags().Lookup("port")
	if f == nil {
		t.Fatal("app command has no --port flag")
	}
	if f.DefValue != "9595" {
		t.Errorf("--port default = %q, want 9595", f.DefValue)
	}
	if f.Value.Type() != "int" {
		t.Errorf("--port type = %q, want int", f.Value.Type())
	}
}

func TestResolveAppPort(t *testing.T) {
	lookupHit := func(string) (int, bool) { return 9700, true }
	lookupMiss := func(string) (int, bool) { return 0, false }

	if got := resolveAppPort("/p", 9595, true, lookupHit); got != 9595 {
		t.Errorf("explicit --port = %d, want 9595 (must beat remembered port)", got)
	}
	if got := resolveAppPort("/p", 9595, false, lookupHit); got != 9700 {
		t.Errorf("remembered port = %d, want 9700", got)
	}
	if got := resolveAppPort("/p", 9595, false, lookupMiss); got != 9595 {
		t.Errorf("default port = %d, want 9595", got)
	}
	if got := resolveAppPort("/p", 0, false, lookupMiss); got != 9595 {
		t.Errorf("zero flag port = %d, want default 9595", got)
	}
}

func TestAttachDetachHTTPRequests(t *testing.T) {
	type recorded struct {
		method      string
		path        string
		contentType string
		body        string
	}
	var mu sync.Mutex
	var got []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, recorded{
			method:      r.Method,
			path:        r.URL.Path,
			contentType: r.Header.Get("Content-Type"),
			body:        string(body),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	controlURL := "http://127.0.0.1:43210"
	if err := attachDesktop(context.Background(), port, controlURL); err != nil {
		t.Fatalf("attachDesktop: %v", err)
	}
	if err := detachDesktop(context.Background(), port); err != nil {
		t.Fatalf("detachDesktop: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("recorded %d requests, want 2: %+v", len(got), got)
	}
	attach := got[0]
	if attach.method != http.MethodPost || attach.path != "/api/desktop/attach" {
		t.Errorf("attach request = %s %s", attach.method, attach.path)
	}
	if attach.contentType != "application/json" {
		t.Errorf("attach Content-Type = %q, want application/json", attach.contentType)
	}
	var payload map[string]string
	if err := json.Unmarshal([]byte(attach.body), &payload); err != nil {
		t.Fatalf("attach body %q is not JSON: %v", attach.body, err)
	}
	if payload["controlUrl"] != controlURL {
		t.Errorf("attach controlUrl = %q, want %q", payload["controlUrl"], controlURL)
	}
	if len(payload) != 1 {
		t.Errorf("attach payload has extra fields: %v", payload)
	}
	detach := got[1]
	if detach.method != http.MethodPost || detach.path != "/api/desktop/detach" {
		t.Errorf("detach request = %s %s", detach.method, detach.path)
	}
	if detach.body != "" {
		t.Errorf("detach body = %q, want empty", detach.body)
	}
}

func TestAttachDesktopReportsServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"control bridge unreachable"}`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	err := attachDesktop(context.Background(), port, "http://127.0.0.1:1")
	if err == nil || !strings.Contains(err.Error(), "control bridge unreachable") {
		t.Fatalf("attachDesktop error = %v, want server error text", err)
	}
}

func TestRunAppReusesRunningServer(t *testing.T) {
	var calls appTestCalls
	deps := baseAppDeps(t, &calls)
	if err := runAppWith(context.Background(), deps, 9595, false); err != nil {
		t.Fatalf("runAppWith: %v", err)
	}
	if calls.startedServer {
		t.Error("started a server child although one was already answering")
	}
	if len(calls.stoppedServers) != 0 {
		t.Errorf("stopped %d servers, want 0", len(calls.stoppedServers))
	}
	if !calls.ensured {
		t.Error("Ensure was not called")
	}
	if calls.shellOpts.URL != "http://127.0.0.1:9595" {
		t.Errorf("shell URL = %q, want http://127.0.0.1:9595", calls.shellOpts.URL)
	}
	if calls.shellOpts.ProjectDir != calls.dir {
		t.Errorf("shell ProjectDir = %q, want %q (keys the Electron profile)", calls.shellOpts.ProjectDir, calls.dir)
	}
	if calls.shellOpts.ControlPort != 45678 {
		t.Errorf("shell ControlPort = %d, want 45678", calls.shellOpts.ControlPort)
	}
	if calls.shellOpts.ProjectColor != "#3b82f6" {
		t.Errorf("shell ProjectColor = %q, want the project's accent #3b82f6 (tints the window identity)", calls.shellOpts.ProjectColor)
	}
	if calls.waitControlURL != "http://127.0.0.1:45678" {
		t.Errorf("waitControl URL = %q", calls.waitControlURL)
	}
	if calls.attachPort != 9595 || calls.attachURL != "http://127.0.0.1:45678" {
		t.Errorf("attach = port %d url %q", calls.attachPort, calls.attachURL)
	}
	if !calls.waitedShell {
		t.Error("did not wait for the shell")
	}
	if !calls.detachCalled || calls.detachPort != 9595 {
		t.Errorf("detach called=%v port=%d", calls.detachCalled, calls.detachPort)
	}
	if !strings.Contains(calls.out.String(), "ensured runtime") {
		t.Errorf("progress output missing: %q", calls.out.String())
	}
	if strings.Contains(calls.out.String(), "Downloading ogcode desktop runtime") {
		t.Errorf("printed download banner although runtime was available: %q", calls.out.String())
	}
	wantOrder := []string{"start-shell", "attach", "wait-shell", "detach"}
	if strings.Join(calls.events, ",") != strings.Join(wantOrder, ",") {
		t.Errorf("event order = %v, want %v", calls.events, wantOrder)
	}
}

func TestRunAppUsesRememberedPort(t *testing.T) {
	var calls appTestCalls
	deps := baseAppDeps(t, &calls)
	var probed int
	deps.lookupPort = func(dir string) (int, bool) {
		if dir != calls.dir {
			t.Errorf("lookupPort dir = %q, want %q", dir, calls.dir)
		}
		return 9700, true
	}
	deps.serverResponds = func(port int) bool { probed = port; return true }
	if err := runAppWith(context.Background(), deps, 9595, false); err != nil {
		t.Fatalf("runAppWith: %v", err)
	}
	if probed != 9700 {
		t.Errorf("probed port = %d, want remembered 9700", probed)
	}
	if calls.shellOpts.URL != "http://127.0.0.1:9700" || calls.attachPort != 9700 {
		t.Errorf("shell URL = %q, attach port = %d, want port 9700", calls.shellOpts.URL, calls.attachPort)
	}

	// An explicit --port beats the remembered port.
	var calls2 appTestCalls
	deps2 := baseAppDeps(t, &calls2)
	deps2.lookupPort = func(string) (int, bool) { return 9700, true }
	var probed2 int
	deps2.serverResponds = func(port int) bool { probed2 = port; return true }
	if err := runAppWith(context.Background(), deps2, 9800, true); err != nil {
		t.Fatalf("runAppWith explicit: %v", err)
	}
	if probed2 != 9800 || calls2.shellOpts.URL != "http://127.0.0.1:9800" {
		t.Errorf("explicit port: probed %d, shell URL %q; want 9800", probed2, calls2.shellOpts.URL)
	}
}

func TestRunAppStartsAndStopsServer(t *testing.T) {
	var calls appTestCalls
	deps := baseAppDeps(t, &calls)
	serverUp := false
	deps.serverResponds = func(port int) bool { return serverUp }
	deps.waitServer = func(ctx context.Context, port int) error {
		calls.waitServerPort = port
		serverUp = true
		return nil
	}
	if err := runAppWith(context.Background(), deps, 9595, false); err != nil {
		t.Fatalf("runAppWith: %v", err)
	}
	if !calls.startedServer {
		t.Fatal("did not start a server child")
	}
	if calls.startDir != calls.dir || calls.startPort != 9595 || calls.waitServerPort != 9595 {
		t.Errorf("start dir=%q port=%d, wait port=%d", calls.startDir, calls.startPort, calls.waitServerPort)
	}
	if len(calls.stoppedServers) != 1 || calls.stoppedServers[0] != calls.server {
		t.Fatalf("stopped servers = %v, want the started child once", calls.stoppedServers)
	}
	wantOrder := []string{"start-server", "start-shell", "attach", "wait-shell", "detach", "stop-server"}
	if strings.Join(calls.events, ",") != strings.Join(wantOrder, ",") {
		t.Errorf("event order = %v, want %v", calls.events, wantOrder)
	}
}

func TestRunAppServerNotReadyStopsChild(t *testing.T) {
	var calls appTestCalls
	deps := baseAppDeps(t, &calls)
	deps.serverResponds = func(int) bool { return false }
	deps.waitServer = func(ctx context.Context, port int) error { return errors.New("timed out") }
	err := runAppWith(context.Background(), deps, 9595, false)
	if err == nil || !strings.Contains(err.Error(), "did not become ready") {
		t.Fatalf("error = %v, want did not become ready", err)
	}
	if len(calls.stoppedServers) != 1 {
		t.Errorf("stopped %d servers, want the started child stopped on failure", len(calls.stoppedServers))
	}
	if calls.ensured || calls.waitedShell {
		t.Error("kept going after the server failed to become ready")
	}
}

func TestRunAppStartServerFailure(t *testing.T) {
	var calls appTestCalls
	deps := baseAppDeps(t, &calls)
	deps.serverResponds = func(int) bool { return false }
	deps.startServer = func(string, int) (appServer, error) { return nil, errors.New("no such executable") }
	err := runAppWith(context.Background(), deps, 9595, false)
	if err == nil || !strings.Contains(err.Error(), "no such executable") {
		t.Fatalf("error = %v, want start server failure", err)
	}
	if calls.ensured {
		t.Error("Ensure ran although no server is serving")
	}
}

func TestRunAppAttachFailureWarnsAndKeepsWindow(t *testing.T) {
	var calls appTestCalls
	deps := baseAppDeps(t, &calls)
	deps.runtimeAvailable = func() bool { return false }
	deps.ensure = func(ctx context.Context, progress func(string)) (string, error) {
		calls.ensured = true
		progress("Downloading electron…")
		return "/fake/electron", nil
	}
	deps.attach = func(ctx context.Context, port int, controlURL string) error {
		calls.attachPort = port
		calls.attachURL = controlURL
		return errors.New("server has no pane browser")
	}
	if err := runAppWith(context.Background(), deps, 9595, false); err != nil {
		t.Fatalf("runAppWith returned error after attach failed: %v", err)
	}
	if !calls.waitedShell {
		t.Error("did not keep the app open after attach failed")
	}
	if !calls.detachCalled {
		t.Error("did not detach after the shell exited")
	}
	if !strings.Contains(calls.errOut.String(), "warning:") || !strings.Contains(calls.errOut.String(), "server has no pane browser") {
		t.Errorf("stderr = %q, want attach warning", calls.errOut.String())
	}
	if !strings.Contains(calls.out.String(), "Downloading ogcode desktop runtime (Electron 45.8.2)…") {
		t.Errorf("stdout = %q, want downloading banner", calls.out.String())
	}
}

func TestRunAppEnsureFailure(t *testing.T) {
	var calls appTestCalls
	deps := baseAppDeps(t, &calls)
	deps.ensure = func(ctx context.Context, progress func(string)) (string, error) {
		return "", errors.New("sha256 mismatch")
	}
	err := runAppWith(context.Background(), deps, 9595, false)
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("error = %v, want runtime ensure failure", err)
	}
	if calls.waitedShell {
		t.Error("waitShell ran although the runtime failed to ensure")
	}
}

func TestRunAppControlNotReadyKillsShell(t *testing.T) {
	var calls appTestCalls
	deps := baseAppDeps(t, &calls)
	deps.serverResponds = func(int) bool { return false }
	deps.ensure = func(ctx context.Context, progress func(string)) (string, error) { return "/fake", nil }
	deps.waitControl = func(ctx context.Context, u string) error { return errors.New("timed out") }
	err := runAppWith(context.Background(), deps, 9595, false)
	if err == nil || !strings.Contains(err.Error(), "control bridge") {
		t.Fatalf("error = %v, want control bridge failure", err)
	}
	if !calls.shell.killed {
		t.Error("shell was not killed after control bridge failure")
	}
	if calls.waitedShell {
		t.Error("waitShell called after control bridge failure")
	}
	if calls.detachCalled {
		t.Error("detach called although the shell never attached")
	}
	if len(calls.stoppedServers) != 1 {
		t.Errorf("started server not stopped after shell failure: %v", calls.stoppedServers)
	}
}

func TestServeCommandBuilder(t *testing.T) {
	cmd := serveCommand("/opt/ogcode", "/tmp/project", 9595)
	if got := strings.Join(cmd.Args[1:], " "); got != "serve --port 9595" {
		t.Errorf("args = %q, want %q", got, "serve --port 9595")
	}
	if cmd.Dir != "/tmp/project" {
		t.Errorf("Dir = %q, want /tmp/project", cmd.Dir)
	}
	if cmd.Stdout != os.Stdout || cmd.Stderr != os.Stderr || cmd.Stdin != os.Stdin {
		t.Error("stdio is not inherited from the CLI process")
	}
	if len(cmd.Env) == 0 {
		t.Error("Env is empty; should inherit os.Environ")
	}
}

func TestFreeControlPort(t *testing.T) {
	p, err := freeControlPort()
	if err != nil {
		t.Fatalf("freeControlPort: %v", err)
	}
	if p <= 0 || p > 65535 {
		t.Fatalf("port = %d, out of range", p)
	}
	// The picked port should be bindable again promptly.
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
	if err != nil {
		t.Fatalf("picked port %d not bindable: %v", p, err)
	}
	_ = ln.Close()
}

func TestServerRespondsAndWaitServerReady(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/config" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer okSrv.Close()
	okURL, _ := url.Parse(okSrv.URL)
	okPort, _ := strconv.Atoi(okURL.Port())

	if !serverResponds(okPort) {
		t.Error("serverResponds = false for a live /api/config")
	}
	oldPoll := serverPollInterval
	serverPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { serverPollInterval = oldPoll })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := waitServerReady(ctx, okPort); err != nil {
		t.Errorf("waitServerReady on a live server: %v", err)
	}

	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "starting", http.StatusServiceUnavailable)
	}))
	defer badSrv.Close()
	badURL, _ := url.Parse(badSrv.URL)
	badPort, _ := strconv.Atoi(badURL.Port())
	if serverResponds(badPort) {
		t.Error("serverResponds = true for a 503 server")
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel2()
	if err := waitServerReady(ctx2, badPort); err == nil {
		t.Error("waitServerReady succeeded against a 503 server")
	}

	// A port that nothing listens on is not a server.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	if serverResponds(deadPort) {
		t.Error("serverResponds = true for a closed port")
	}
}

func TestWaitShellLoopForwardsSignals(t *testing.T) {
	shell := &fakeAppShell{waitDone: make(chan struct{})}
	sigCh := make(chan os.Signal, 2)
	done := make(chan error, 1)
	go func() { done <- waitShellLoop(shell, sigCh) }()

	sigCh <- os.Interrupt
	sigCh <- os.Interrupt
	// Wait until both signals are forwarded (the loop handles them in order).
	deadline := time.Now().Add(time.Second)
	for {
		shell.mu.Lock()
		n := len(shell.signals)
		shell.mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("signals were not forwarded to the shell")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(sigCh) // closed channel must not spin or stop the wait
	shell.mu.Lock()
	shell.waitErr = errors.New("exit status 1")
	close(shell.waitDone)
	shell.mu.Unlock()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "exit status 1") {
			t.Fatalf("waitShellLoop error = %v, want shell wait error", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waitShellLoop did not return after the shell exited")
	}
	shell.mu.Lock()
	defer shell.mu.Unlock()
	for _, sig := range shell.signals {
		if sig != os.Interrupt {
			t.Errorf("forwarded signal = %v, want os.Interrupt", sig)
		}
	}
}
