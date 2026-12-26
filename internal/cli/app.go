package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/desktop"
	"github.com/prasenjeet-symon/ogcode/internal/portmap"
	"github.com/spf13/cobra"
)

const (
	// appDefaultPort is used when neither --port nor a remembered project port
	// names the ogcode server.
	appDefaultPort = 9595
	// serverReadyTimeout bounds waiting for a server child we just started.
	serverReadyTimeout = 30 * time.Second
	// controlReadyTimeout bounds waiting for the shell control bridge /health.
	controlReadyTimeout = 30 * time.Second
	// serverStopGrace is how long a server child gets after SIGINT before Kill.
	serverStopGrace = 3 * time.Second
	// detachTimeout bounds the best-effort detach call after the shell exits.
	detachTimeout = 3 * time.Second
	// serverProbeTimeout bounds the quick "is ogcode already serving?" probe.
	serverProbeTimeout = 800 * time.Millisecond
)

var appPort int

var appCmd = &cobra.Command{
	Use:   "app",
	Short: "Open ogcode in the desktop window with the built-in browser",
	Long: `Open the current project's ogcode UI in the desktop window.

The desktop shell is Electron and runs the built-in browser panel natively.
The runtime is downloaded once into the universal ~/.ogcode/electron store.
If no ogcode server is already answering for this project, one is started
for the lifetime of the window and stopped when the window closes.`,
	RunE: runApp,
}

func init() {
	appCmd.Flags().IntVar(&appPort, "port", appDefaultPort, "Port the ogcode server listens on")
	rootCmd.AddCommand(appCmd)
}

// appServer is a server child started by `ogcode app`.
type appServer interface {
	Signal(os.Signal) error
	Kill() error
	Wait() error
}

// appShell is the running desktop shell process.
type appShell interface {
	Signal(os.Signal) error
	Kill() error
	Wait() error
}

// execServer adapts an exec.Cmd server child to appServer.
type execServer struct{ cmd *exec.Cmd }

func (s *execServer) Signal(sig os.Signal) error { return s.cmd.Process.Signal(sig) }
func (s *execServer) Kill() error                { return s.cmd.Process.Kill() }
func (s *execServer) Wait() error                { return s.cmd.Wait() }

// appDeps are the seams `ogcode app` runs through; tests replace them to avoid
// launching a server, Electron, or hitting real HTTP endpoints.
type appDeps struct {
	getwd          func() (string, error)
	lookupPort     func(dir string) (int, bool)
	serverResponds func(port int) bool
	// probeServer, when set, replaces serverResponds with a directory-aware
	// check so `ogcode app` never attaches to a different project's server
	// that happens to sit on the same port.
	probeServer      func(dir string, port int) bool
	suggestPort      func(dir string, base int) int
	startServer      func(dir string, port int) (appServer, error)
	waitServer       func(ctx context.Context, port int) error
	pickControlPort  func() (int, error)
	runtimeAvailable func() bool
	ensure           func(ctx context.Context, progress func(string)) (string, error)
	startShell       func(ctx context.Context, opts desktop.LaunchOptions) (appShell, error)
	projectAccent    func(dir string, port int) string
	waitControl      func(ctx context.Context, url string) error
	attach           func(ctx context.Context, port int, controlURL string) error
	detach           func(ctx context.Context, port int) error
	waitShell        func(shell appShell) error
	stopServer       func(srv appServer)
	out              io.Writer
	errOut           io.Writer
}

func defaultAppDeps() appDeps {
	return appDeps{
		getwd:            os.Getwd,
		lookupPort:       portmap.Lookup,
		serverResponds:   serverResponds,
		probeServer:      probeAppServer,
		suggestPort:      portmap.SuggestStart,
		startServer:      startServerProcess,
		waitServer:       waitServerReady,
		pickControlPort:  freeControlPort,
		runtimeAvailable: desktop.Available,
		ensure:           desktop.Ensure,
		startShell: func(ctx context.Context, opts desktop.LaunchOptions) (appShell, error) {
			return desktop.Start(ctx, opts)
		},
		projectAccent: fetchProjectAccent,
		waitControl:   desktop.WaitControl,
		attach:        attachDesktop,
		detach:        detachDesktop,
		waitShell:     waitShellWithSignals,
		stopServer:    stopServerProcess,
	}
}

// appRuntime is the seam set the command uses; tests may swap it.
var appRuntime = defaultAppDeps()

func runApp(cmd *cobra.Command, args []string) error {
	portExplicit := false
	if f := cmd.Flags().Lookup("port"); f != nil {
		portExplicit = f.Changed
	}
	return runAppWith(cmd.Context(), appRuntime, appPort, portExplicit)
}

// runAppWith is the whole `ogcode app` flow against injectable deps.
func runAppWith(ctx context.Context, deps appDeps, flagPort int, portExplicit bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	out := deps.out
	if out == nil {
		out = os.Stdout
	}
	errOut := deps.errOut
	if errOut == nil {
		errOut = os.Stderr
	}

	dir, err := deps.getwd()
	if err != nil {
		return fmt.Errorf("get working directory: %w", err)
	}
	serverPort := resolveAppPort(dir, flagPort, portExplicit, deps.lookupPort)
	// A brand-new project gets a port no other project has claimed, matching
	// `ogcode serve`'s placement; an explicit or remembered port is kept.
	if !portExplicit {
		if _, remembered := deps.lookupPort(dir); !remembered && deps.suggestPort != nil {
			serverPort = deps.suggestPort(dir, serverPort)
		}
	}
	serverUp := deps.serverResponds(serverPort)
	if deps.probeServer != nil {
		serverUp = deps.probeServer(dir, serverPort)
	}

	var serverProc appServer
	if !serverUp {
		proc, err := deps.startServer(dir, serverPort)
		if err != nil {
			return fmt.Errorf("start ogcode server on port %d: %w", serverPort, err)
		}
		readyCtx, cancel := context.WithTimeout(ctx, serverReadyTimeout)
		err = deps.waitServer(readyCtx, serverPort)
		cancel()
		if err != nil {
			deps.stopServer(proc)
			return fmt.Errorf("ogcode server on port %d did not become ready: %w", serverPort, err)
		}
		serverProc = proc
	}
	defer func() {
		if serverProc != nil {
			deps.stopServer(serverProc)
			serverProc = nil
		}
	}()

	controlPort, err := deps.pickControlPort()
	if err != nil {
		return fmt.Errorf("pick a desktop control port: %w", err)
	}

	if !deps.runtimeAvailable() {
		fmt.Fprintf(out, "Downloading ogcode desktop runtime (Electron %s)…\n", desktop.Version)
	}
	if _, err := deps.ensure(ctx, func(line string) { fmt.Fprintln(out, line) }); err != nil {
		return fmt.Errorf("prepare ogcode desktop runtime: %w", err)
	}

	projectColor := ""
	if deps.projectAccent != nil {
		projectColor = deps.projectAccent(dir, serverPort)
	}
	shell, err := deps.startShell(ctx, desktop.LaunchOptions{
		URL:          fmt.Sprintf("http://127.0.0.1:%d", serverPort),
		ControlPort:  controlPort,
		ProjectDir:   dir,
		ProjectColor: projectColor,
	})
	if err != nil {
		return fmt.Errorf("start ogcode desktop app: %w", err)
	}

	controlURL := fmt.Sprintf("http://127.0.0.1:%d", controlPort)
	waitCtx, cancelWait := context.WithTimeout(ctx, controlReadyTimeout)
	err = deps.waitControl(waitCtx, controlURL)
	cancelWait()
	if err != nil {
		_ = shell.Kill()
		_ = shell.Wait()
		return fmt.Errorf("desktop app control bridge did not become ready: %w", err)
	}

	if err := deps.attach(ctx, serverPort, controlURL); err != nil {
		fmt.Fprintf(errOut, "warning: could not attach the desktop shell to the ogcode server: %v\n", err)
	}

	if err := deps.waitShell(shell); err != nil {
		// The window closing (or a forwarded signal) is a normal end; the
		// cleanup below still detaches and stops a server we started.
		_ = err
	}

	detachCtx, cancelDetach := context.WithTimeout(context.Background(), detachTimeout)
	_ = deps.detach(detachCtx, serverPort)
	cancelDetach()

	if serverProc != nil {
		deps.stopServer(serverProc)
		serverProc = nil
	}
	return nil
}

// resolveAppPort picks the server port: an explicit --port wins, otherwise a
// port remembered for this project, otherwise the flag default.
func resolveAppPort(dir string, flagPort int, explicit bool, lookup func(string) (int, bool)) int {
	if flagPort <= 0 {
		flagPort = appDefaultPort
	}
	if explicit {
		return flagPort
	}
	if lookup != nil {
		if p, ok := lookup(dir); ok && p > 0 {
			return p
		}
	}
	return flagPort
}

func localServerURL(port int) string { return fmt.Sprintf("http://127.0.0.1:%d", port) }

// probeAppServer reports whether the ogcode server answering on port is
// serving THIS project: /api/config carries the project directory, so an
// unrelated project (or another service) on the same port is not reused.
func probeAppServer(dir string, port int) bool {
	client := &http.Client{Timeout: serverProbeTimeout}
	resp, err := client.Get(localServerURL(port) + "/api/config")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var cfg struct {
		Directory string `json:"directory"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&cfg); err != nil {
		return false
	}
	return sameProjectDir(cfg.Directory, dir)
}

// sameProjectDir compares two project directories after resolving symlinks
// where possible (macOS /tmp vs /private/tmp, for example).
func sameProjectDir(a, b string) bool {
	canon := func(p string) string {
		if p == "" {
			return ""
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = resolved
		}
		return filepath.Clean(p)
	}
	return canon(a) != "" && canon(a) == canon(b)
}

// serverResponds reports whether an ogcode server already answers on port.
func serverResponds(port int) bool {
	client := &http.Client{Timeout: serverProbeTimeout}
	resp, err := client.Get(localServerURL(port) + "/api/config")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	return resp.StatusCode == http.StatusOK
}

// serverPollInterval is how often waitServerReady probes the server.
var serverPollInterval = 250 * time.Millisecond

// waitServerReady polls until the ogcode server answers or ctx ends.
func waitServerReady(ctx context.Context, port int) error {
	var lastProbe string
	for {
		if serverResponds(port) {
			return nil
		}
		lastProbe = "no response from " + localServerURL(port) + "/api/config"
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (%s)", ctx.Err(), lastProbe)
		case <-time.After(serverPollInterval):
		}
	}
}

// serveCommand builds the `ogcode serve --port N` child with cwd and stdio
// inherited from this process.
func serveCommand(exe, dir string, port int) *exec.Cmd {
	cmd := exec.Command(exe, "serve", "--port", strconv.Itoa(port))
	cmd.Dir = dir
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()
	return cmd
}

// startServerProcess starts this ogcode binary as a server child for dir.
func startServerProcess(dir string, port int) (appServer, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate ogcode executable: %w", err)
	}
	cmd := serveCommand(exe, dir, port)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s serve --port %d: %w", exe, port, err)
	}
	return &execServer{cmd: cmd}, nil
}

// freeControlPort asks the OS for a free loopback TCP port.
func freeControlPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("unexpected control listener address %s", ln.Addr())
	}
	return addr.Port, nil
}

// desktopHTTPClient performs the attach/detach calls to the ogcode server.
var desktopHTTPClient = &http.Client{Timeout: 5 * time.Second}

// attachDesktop registers the shell control bridge with the ogcode server.
func attachDesktop(ctx context.Context, port int, controlURL string) error {
	body, err := json.Marshal(map[string]string{"controlUrl": controlURL})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, localServerURL(port)+"/api/desktop/attach", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return doDesktopCall(req)
}

// detachDesktop tells the ogcode server the desktop shell is gone.
func detachDesktop(ctx context.Context, port int) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, localServerURL(port)+"/api/desktop/detach", nil)
	if err != nil {
		return err
	}
	return doDesktopCall(req)
}

func doDesktopCall(req *http.Request) error {
	resp, err := desktopHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		text := strings.TrimSpace(string(msg))
		if text == "" {
			text = resp.Status
		}
		return fmt.Errorf("POST %s: %s", req.URL.Path, text)
	}
	return nil
}

// fetchProjectAccent reads the project's accent colour (Settings → Accent
// colour) from the ogcode server so the desktop shell can tint the window
// identity with it. An empty result means the theme's default black, for
// which the shell derives a colour from the project path.
func fetchProjectAccent(dir string, port int) string {
	u := fmt.Sprintf("http://127.0.0.1:%d/api/theme?directory=%s", port, url.QueryEscape(dir))
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return ""
	}
	resp, err := desktopHTTPClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var theme struct {
		PrimaryColor string `json:"primaryColor"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&theme); err != nil {
		return ""
	}
	return theme.PrimaryColor
}

// waitShellWithSignals waits for the shell to exit while forwarding SIGINT and
// SIGTERM to it, so Ctrl+C closes the window cleanly.
func waitShellWithSignals(shell appShell) error {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	return waitShellLoop(shell, sigCh)
}

// waitShellLoop waits for the shell while forwarding every signal on sigCh.
func waitShellLoop(shell appShell, sigCh <-chan os.Signal) error {
	done := make(chan error, 1)
	go func() { done <- shell.Wait() }()
	for {
		select {
		case err := <-done:
			return err
		case sig, ok := <-sigCh:
			if !ok {
				sigCh = nil
				continue
			}
			_ = shell.Signal(sig)
		}
	}
}

// stopServerProcess asks the child server to stop, escalating to Kill after
// serverStopGrace.
func stopServerProcess(srv appServer) {
	if srv == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_ = srv.Wait()
		close(done)
	}()
	if err := srv.Signal(os.Interrupt); err != nil {
		_ = srv.Kill()
		<-done
		return
	}
	select {
	case <-done:
	case <-time.After(serverStopGrace):
		_ = srv.Kill()
		<-done
	}
}
