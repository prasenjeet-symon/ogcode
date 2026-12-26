// Package panebrowser is ogcode's built-in browser pane: a headless system
// Chrome (or Edge/Chromium/Brave) ogcode launches itself, driven over the
// DevTools protocol, whose pixels stream to the web UI's right-hand Browser
// panel and whose input comes back the same way. It is the "agent browses
// visibly / user browses in the panel" half of the inbuilt browser; the
// companion extension (ogweb) remains the logged-in real-Chrome tier.
//
// One pane per session (Manager), launched lazily on first use (panel opened
// or an agent op routed here) and kept warm for the process's life. Each
// session's profile is its own isolated directory under the user's cache dir
// — never the user's real Chrome profile — so cookies, logins, storage and the
// live page belong to that conversation and restore when switching back to it.
package panebrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/shirou/gopsutil/v4/process"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

// PaneTabID is the synthetic tab id the pane announces in its Status, so the
// existing browser_* tools target it with the same tab convention. Negative
// (and below any real tab id the hub hands out) so it can never collide with
// an extension tab.
const PaneTabID int64 = -1

const (
	launchTimeout   = 20 * time.Second
	launchPollEvery = 100 * time.Millisecond
	cdpReadLimit    = 32 << 20
	writeTimeout    = 10 * time.Second
	// screencastJPEGQuality and everyNthFrame trade smoothness for bandwidth:
	// the pane is a side panel, not a video surface.
	screencastJPEGQuality = 70
	// everyNthFrame must stay 1: at 2 Chrome emits only every second
	// *produced* frame, and a settled page produces none after the first
	// load — the panel then shows a black canvas (bisected live against
	// Chrome 159, 2026-12-19, with 1600x1200/q70 vs nth1 the only delta).
	screencastEveryNth = 1
	// maxInputFrameBytes bounds one inbound panel frame.
	maxInputFrameBytes = 1 << 20
)

// ErrNoBrowser reports that no Chromium-family browser was found to drive.
var ErrNoBrowser = errors.New("panebrowser: no Chrome, Chromium, Brave or Edge found on this machine")

// Frame is one screencast frame handed to a panel viewer, already decoded
// from base64 into JPEG bytes.
type Frame struct {
	Data              []byte
	Width             int
	Height            int
	DeviceScaleFactor float64
	SessionID         string
	Metadata          string
}

// paneTab is one open tab of the pane: a live CDP page target and the
// flattened session every page command for it rides on.
type paneTab struct {
	targetID string
	session  string
	url      string
	title    string
	// id is the stable negative agent-facing tab id (see PaneTabID). Zero on
	// tabs built by hand in tests, where agentTabID falls back to PaneTabID.
	id int64
}

// TabState is one tab as the panel renders it in the tab strip.
type TabState struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

// PaneState is the pane's open tabs and the active one, pushed to panel
// viewers whenever a tab opens, closes, switches, navigates or changes title.
type PaneState struct {
	Tabs   []TabState `json:"tabs"`
	Active string     `json:"activeTab"`
	URL    string     `json:"url"`
	Title  string     `json:"title"`
}

// Pane owns the headless browser process and its CDP sessions (one per tab).
type Pane struct {
	dir      string
	profileD string
	// sessionKey scopes the browser profile to one session (see NewForSession);
	// empty keeps the shared profile New() has always used.
	sessionKey string
	// onURL, when set, is called (outside mu) whenever the active tab's
	// top-level URL changes — the server persists it as the session's restore URL.
	onURL func(string)

	mu       sync.Mutex // guards the fields below; never held across a launch
	launchMu sync.Mutex // serializes launch and tab attach/switch/close operations
	browser  *browserProc
	cdp      *cdpClient
	// tabs are the open page targets in strip order; active is the targetID of
	// the tab the panel shows and that input and agent ops target.
	tabs   []*paneTab
	active string
	// nextAgentTab allocates negative agent tab ids from -2 downward;
	// -1 stays the legacy "pane / active tab" alias.
	nextAgentTab int64
	// attaching marks targetIDs with an auto-attach in flight (Target.targetCreated).
	attaching map[string]bool
	// ready flips once the initial launch has attached its first tab, gating
	// Target.targetCreated auto-attach so startup targets are not taken over.
	ready bool
	// pageURL/pageTitle mirror the active tab for Status.
	pageURL   string
	pageTitle string
	// viewport is the last size the panel reported, re-applied to each new tab.
	viewportW     int
	viewportH     int
	viewportScale float64
	started       bool
	closed        bool
	// ops is the snapshot-family memory (refs + pointer) shared by the
	// paneops drivers; capture holds the event rings for network/console/
	// dialog/download (headless lane only — see paneevents.go).
	ops     *paneOpState
	capture *paneCapture

	// viewers are the live panel sockets; frames and tab state fan out to all.
	viewersMu sync.Mutex
	viewers   map[*viewer]struct{}

	done chan struct{}
}

type browserProc struct {
	cmd     *exec.Cmd
	httpURL string // http://127.0.0.1:<debugPort>
	wsURL   string // browser-level ws endpoint
}

type viewer struct {
	conn   *websocket.Conn
	frames chan Frame
	states chan PaneState
}

// New builds a pane for a project dir (kept for profile scoping/diagnostics).
// Nothing launches until Ensure is called.
func New(dir string) *Pane {
	return &Pane{
		dir:     dir,
		viewers: map[*viewer]struct{}{},
		done:    make(chan struct{}),
		ops:     newPaneOpState(),
		capture: newPaneCapture(),
	}
}

// NewForSession builds a pane whose Chrome profile is isolated to sessionID:
// cookies, localStorage, logins and the live page belong to that conversation,
// not to the project as a whole. Nothing launches until Ensure is called.
func NewForSession(dir, sessionID string) *Pane {
	p := New(dir)
	p.sessionKey = safeProfileName(sessionID)
	return p
}

// ProfileDir returns the Chrome profile directory this pane uses.
func (p *Pane) ProfileDir() string { return p.profileDir() }

// profileRoot is the cache directory all pane profiles live under.
func profileRoot() string {
	base := os.Getenv("OGCODE_PANE_PROFILE")
	if base != "" {
		return base
	}
	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		return filepath.Join(cache, "ogcode-pane-profile")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".ogcode", "pane-profile")
	}
	return filepath.Join(os.TempDir(), "ogcode-pane-profile")
}

// safeProfileName folds a session id into a single path component, injectively:
// [A-Za-z0-9_-] pass through (session ids are ses_<ulid>, so the common case is
// unchanged and existing session profiles keep their directory) and every
// other byte is percent-encoded. '%' is never a literal in the output — an
// input '%' encodes to %25 — so two distinct session ids can never share a
// profile directory. Empty maps to "default".
func safeProfileName(sessionID string) string {
	if sessionID == "" {
		return "default"
	}
	var b strings.Builder
	for i := 0; i < len(sessionID); i++ {
		c := sessionID[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

// Available reports whether a Chromium-family binary exists to launch. It is
// cheap (filesystem + PATH probes) and is what /api/pane-browser/status
// answers before anything has launched.
func Available() bool { return FindBrowser() != "" }

// BrowserPath returns the executable the pane would launch.
func BrowserPath() string { return FindBrowser() }

// FindBrowser locates a Chromium executable, preferring Chrome over Chromium,
// Brave and Edge — the same ordered candidate list the search backend's
// headless driver uses (internal/search/chromium.go), duplicated here because
// that helper is package-private and a pane profile differs from a dump one.
func FindBrowser() string {
	if p := os.Getenv("OGCODE_PANE_BROWSER"); p != "" {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	for _, p := range candidates() {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	for _, name := range lookPathNames(runtime.GOOS) {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

func candidates() []string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		roots := []string{"/Applications"}
		if home != "" {
			roots = append(roots, filepath.Join(home, "Applications"))
		}
		relatives := []string{
			filepath.Join("Google Chrome.app", "Contents", "MacOS", "Google Chrome"),
			filepath.Join("Chromium.app", "Contents", "MacOS", "Chromium"),
			filepath.Join("Brave Browser.app", "Contents", "MacOS", "Brave Browser"),
			filepath.Join("Microsoft Edge.app", "Contents", "MacOS", "Microsoft Edge"),
		}
		var out []string
		for _, rel := range relatives {
			for _, root := range roots {
				out = append(out, filepath.Join(root, rel))
			}
		}
		return out
	}
	if runtime.GOOS == "linux" {
		return nil // PATH lookup below is the linux story
	}
	// Windows (and anything else): Program Files roots.
	roots := []string{
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
		os.Getenv("ProgramW6432"),
		os.Getenv("LocalAppData"),
	}
	relatives := []string{
		filepath.Join("Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join("Chromium", "Application", "chrome.exe"),
		filepath.Join("BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
		filepath.Join("Microsoft", "Edge", "Application", "msedge.exe"),
	}
	var out []string
	for _, rel := range relatives {
		for _, root := range roots {
			if root == "" {
				continue
			}
			out = append(out, filepath.Join(root, rel))
		}
	}
	return out
}

func lookPathNames(goos string) []string {
	switch goos {
	case "darwin":
		return []string{"google-chrome", "chromium", "brave-browser", "microsoft-edge", "chrome"}
	case "linux":
		return []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "brave-browser", "microsoft-edge", "chrome"}
	default:
		return []string{"chrome.exe", "msedge.exe", "brave.exe"}
	}
}

// profileDir returns the Chrome profile dir to launch with. The default is
// one shared cache dir (or a per-session subdirectory when the pane belongs
// to a session), but Chrome aborts at startup when another live process holds
// that profile's SingletonLock (two ogcode servers on one machine, or a pane
// browser left running by an old server). When the default is locked by a
// live browser, fall back to a per-process dir so launches never collide.
func (p *Pane) profileDir() string {
	if p.profileD != "" {
		return p.profileD
	}
	base := profileRoot()
	if p.sessionKey != "" {
		base = filepath.Join(base, "sessions", p.sessionKey)
	}
	if profileLocked(base) {
		base = base + "-" + strconv.Itoa(os.Getpid())
	}
	p.profileD = base
	return base
}

// profileLocked reports whether a live browser holds dir's SingletonLock.
// Chrome's lock is a symlink whose target is "<host>-<pid>" of the owning
// browser process; a dead owner (a crashed browser) does not block a launch.
func profileLocked(dir string) bool {
	target, err := os.Readlink(filepath.Join(dir, "SingletonLock"))
	if err != nil {
		return false
	}
	i := strings.LastIndex(target, "-")
	if i < 0 || i == len(target)-1 {
		return true // owner unreadable: assume it is live
	}
	pid, err := strconv.Atoi(target[i+1:])
	if err != nil || pid <= 0 {
		return true
	}
	alive, err := process.PidExists(int32(pid))
	return err != nil || alive
}

// freePort reserves an ephemeral loopback port for the debug socket.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Ensure launches the browser if it is not running, attaches CDP, creates a
// page target and enables the domains the pane needs. Safe for concurrent
// callers; a failed launch is retried on the next call (the panel reconnect
// must be able to recover once the cause — a locked profile, say — clears).
func (p *Pane) Ensure(ctx context.Context) error {
	p.launchMu.Lock()
	defer p.launchMu.Unlock()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return errors.New("panebrowser: pane is closed")
	}
	if p.cdp != nil && p.cdp.alive() {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()
	// launchLocked must not run with p.mu held: it reads sessionID()
	// (which locks mu) mid-launch.
	return p.launchLocked(ctx)
}

// launchArgs is the Chromium argument list for one pane browser launch:
// profile is the session's own user-data-dir, port its loopback debug port.
func launchArgs(profile string, port int) []string {
	args := []string{
		"--headless=new",
		"--disable-gpu",
		"--no-sandbox",
		"--disable-extensions",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-default-apps",
		"--no-first-run",
		"--no-default-browser-check",
		"--mute-audio",
		"--hide-scrollbars",
		"--disable-blink-features=AutomationControlled",
		"--window-size=1280,800",
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-debugging-address=127.0.0.1",
		"--user-data-dir=" + profile,
	}
	if runtime.GOOS == "darwin" {
		// macOS Chrome encrypts cookies with a Keychain key ("Chrome Safe
		// Storage"); a headless launch with no unlocked login keychain pops
		// "Keychain Not Found — A keychain cannot be found to store 'Chrome.'"
		// at the user. The profile is ogcode's own session dir, not the user's
		// Chrome profile, so a mock keychain loses nothing.
		args = append(args, "--use-mock-keychain")
	}
	return append(args, "about:blank")
}

func (p *Pane) launchLocked(ctx context.Context) error {
	exe := FindBrowser()
	if exe == "" {
		return ErrNoBrowser
	}
	profile := p.profileDir()
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return fmt.Errorf("panebrowser: profile dir: %w", err)
	}
	port, err := freePort()
	if err != nil {
		return fmt.Errorf("panebrowser: debug port: %w", err)
	}
	args := launchArgs(profile, port)
	cmd := exec.Command(exe, args...)
	// Chrome writes pages of startup noise to stderr; keep only a short tail
	// so a failed launch reports Chrome's own reason (e.g. a locked profile)
	// instead of polling blindly for 20s.
	stderr := &tailBuffer{}
	cmd.Stdout = nil
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("panebrowser: launch %s: %w", exe, err)
	}
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait() // reap; state observed via exited/cdp.alive()
		close(exited)
	}()
	stop := func() {
		_ = cmd.Process.Kill()
		select {
		case <-exited:
		case <-time.After(3 * time.Second):
		}
	}
	httpURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	slog.Info("panebrowser: launched headless browser", "exe", exe, "debugPort", port, "pid", cmd.Process.Pid)

	// Poll /json/version until the debug socket answers, bounded.
	wsURL := ""
	deadline := time.Now().Add(launchTimeout)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			stop()
			return ctx.Err()
		}
		wsURL = pollVersionWS(ctx, httpURL)
		if wsURL != "" {
			break
		}
		select {
		case <-exited:
			return fmt.Errorf("panebrowser: browser exited before opening its debugging socket: %v%s", waitErr, stderr.suffix())
		case <-time.After(launchPollEvery):
		}
	}
	if wsURL == "" {
		stop()
		return fmt.Errorf("panebrowser: browser did not open its debugging socket in time%s", stderr.suffix())
	}

	cdp, err := dialCDP(ctx, wsURL)
	if err != nil {
		stop()
		return fmt.Errorf("panebrowser: connect CDP: %w", err)
	}
	p.mu.Lock()
	p.browser = &browserProc{cmd: cmd, httpURL: httpURL, wsURL: wsURL}
	p.cdp = cdp
	// A relaunch starts a fresh browser: no tabs carry over from the old one.
	p.tabs = nil
	p.active = ""
	p.ready = false
	p.started = true
	p.mu.Unlock()
	go p.readLoop(cdp)

	// abort is the failure path once p.cdp is published: tear the client and
	// the process down and clear p.cdp/p.browser so the next Ensure relaunches
	// instead of finding a live socket with no tabs (which wedged every op on
	// "no tab is open yet").
	abort := func(err error) error {
		p.abortLaunch(cdp, stop)
		return err
	}
	// Target domain first: without Target.enable the browser-level socket
	// gets no Target.receivedMessageFromTarget/attachedToTarget events and
	// (verified live against Chrome 159) Page.screencastFrame never fires
	// on the flattened session.
	if _, err := cdp.call(ctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}); err != nil {
		slog.Warn("panebrowser: setDiscoverTargets", "err", err)
	}
	// A page target to drive. createTarget's reply names it; flatten-mode
	// attach then returns the sessionId all page commands ride on.
	created, err := cdp.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"})
	if err != nil {
		return abort(fmt.Errorf("panebrowser: create target: %w", err))
	}
	targetID, _ := created["targetId"].(string)
	if targetID == "" {
		res, err := cdp.call(ctx, "", "Target.getTargets", nil)
		if err != nil {
			return abort(fmt.Errorf("panebrowser: list targets: %w", err))
		}
		targetID = pickPageTarget(res)
	}
	if targetID == "" {
		return abort(errors.New("panebrowser: no page target after createTarget"))
	}
	t, err := p.attachTarget(ctx, cdp, targetID, "about:blank")
	if err != nil {
		return abort(err)
	}
	p.mu.Lock()
	p.active = t.targetID
	p.pageURL = t.url
	p.pageTitle = t.title
	// From here Target.targetCreated may auto-attach popups as new tabs.
	p.ready = true
	p.mu.Unlock()
	slog.Info("panebrowser: attached", "target", targetID, "session", t.session)
	return nil
}

// abortLaunch tears down a launch that failed after p.cdp was published: the
// CDP client is closed, the browser process stopped and p.cdp/p.browser (with
// the half-built tab strip) cleared, so the next Ensure launches afresh
// instead of returning nil against a live socket with no tabs. It never sets
// p.closed — a failed launch is retried, not a dead pane.
func (p *Pane) abortLaunch(cdp *cdpClient, stop func()) {
	p.mu.Lock()
	p.cdp = nil
	p.browser = nil
	p.tabs = nil
	p.active = ""
	p.ready = false
	p.started = false
	p.mu.Unlock()
	if cdp != nil && cdp.conn != nil {
		_ = cdp.conn.Close(websocket.StatusGoingAway, "launch failed")
	}
	if stop != nil {
		stop()
	}
}

// launchLogTail bounds how much of Chrome's stderr is kept for a failed
// launch's error message.
const launchLogTail = 2048

// tailBuffer keeps the last launchLogTail bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if len(t.buf) > launchLogTail {
		t.buf = t.buf[len(t.buf)-launchLogTail:]
	}
	return len(b), nil
}

// suffix returns ": <last stderr line>" for appending to an error, or ""
// when Chrome wrote nothing — its last line is the one naming the cause.
func (t *tailBuffer) suffix() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.buf)), "\n")
	if s := strings.TrimSpace(lines[len(lines)-1]); s != "" {
		return ": " + s
	}
	return ""
}

func pollVersionWS(ctx context.Context, httpURL string) string {
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, httpURL+"/json/version", nil)
	if err != nil {
		return ""
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var v struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return ""
	}
	return v.WebSocketDebuggerURL
}

func pickPageTarget(res map[string]any) string {
	targets, _ := res["targetInfos"].([]any)
	for _, t := range targets {
		m, _ := t.(map[string]any)
		if m == nil {
			continue
		}
		if typ, _ := m["type"].(string); typ == "page" {
			if id, _ := m["targetId"].(string); id != "" {
				return id
			}
		}
	}
	return ""
}

func (p *Pane) sessionID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if at := p.tabByIDLocked(p.active); at != nil {
		if at.session != "" {
			return at.session
		}
		if p.cdp != nil {
			return p.cdp.sessionFor(at.targetID)
		}
	}
	return ""
}

// Alive reports whether the browser is launched and its CDP socket is up.
func (p *Pane) Alive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cdp != nil && p.cdp.alive()
}

// Running reports whether a launch has been attempted and succeeded.
func (p *Pane) Running() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.started && p.cdp != nil && p.cdp.alive()
}

// Close kills the browser and stops frame fan-out. Idempotent.
func (p *Pane) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	cdp := p.cdp
	proc := p.browser
	p.cdp = nil
	p.browser = nil
	p.mu.Unlock()

	select {
	case <-p.done:
	default:
		close(p.done)
	}
	if cdp != nil {
		_ = cdp.conn.Close(websocket.StatusGoingAway, "pane closed")
	}
	if proc != nil && proc.cmd != nil && proc.cmd.Process != nil {
		_ = proc.cmd.Process.Kill()
	}
	p.viewersMu.Lock()
	for v := range p.viewers {
		close(v.frames)
		close(v.states)
	}
	p.viewers = map[*viewer]struct{}{}
	p.viewersMu.Unlock()
}

// ---- CDP client (flatten mode, browser-level socket) ----

type cdpClient struct {
	conn *websocket.Conn

	mu       sync.Mutex
	nextID   int64
	pending  map[int64]chan cdpResult
	sessions map[string]string // targetId -> sessionId
	dead     bool
	// onEvent receives unsolicited events (method, params, sessionId).
	onEvent func(method string, params map[string]any, sessionID string)
}

type cdpResult struct {
	result map[string]any
	err    error
}

type cdpError struct {
	Message string `json:"message"`
	Code    int    `json:"code"`
}

func dialCDP(ctx context.Context, wsURL string) (*cdpClient, error) {
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(cdpReadLimit)
	return &cdpClient{
		conn:     conn,
		pending:  map[int64]chan cdpResult{},
		sessions: map[string]string{},
	}, nil
}

func (c *cdpClient) alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.dead
}

func (c *cdpClient) sessionFor(targetID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessions[targetID]
}

// call sends one CDP command and waits for its reply (or ctx). sessionID ""
// targets the browser session.
func (c *cdpClient) call(ctx context.Context, sessionID, method string, params any) (map[string]any, error) {
	c.mu.Lock()
	if c.dead {
		c.mu.Unlock()
		return nil, errors.New("panebrowser: CDP connection is closed")
	}
	c.nextID++
	id := c.nextID
	ch := make(chan cdpResult, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	frame := map[string]any{"id": id, "method": method}
	if params != nil {
		frame["params"] = params
	}
	if sessionID != "" {
		frame["sessionId"] = sessionID
	}
	data, _ := json.Marshal(frame)
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	err := c.conn.Write(wctx, websocket.MessageText, data)
	cancel()
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	select {
	case r := <-ch:
		return r.result, r.err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *cdpClient) notify(sessionID, method string, params any) error {
	c.mu.Lock()
	// A CDP command needs an id even when nobody awaits its reply: a
	// frame without one is an event shape and Chrome drops it (the
	// screencast ack vanished this way, stalling the stream after one
	// frame — verified against Chrome 159).
	c.nextID++
	id := c.nextID
	dead := c.dead
	c.mu.Unlock()
	if dead {
		return errors.New("panebrowser: CDP connection is closed")
	}
	frame := map[string]any{"id": id, "method": method}
	if params != nil {
		frame["params"] = params
	}
	if sessionID != "" {
		frame["sessionId"] = sessionID
	}
	data, _ := json.Marshal(frame)
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return c.conn.Write(ctx, websocket.MessageText, data)
}

// readLoop is the single CDP reader: replies resolve pending calls, events
// route to onEvent / pending screencast subscribers registered by Pane.
func (p *Pane) readLoop(c *cdpClient) {
	for {
		_, data, err := c.conn.Read(context.Background())
		if err != nil {
			c.mu.Lock()
			c.dead = true
			pending := c.pending
			c.pending = map[int64]chan cdpResult{}
			c.mu.Unlock()
			for _, ch := range pending {
				ch <- cdpResult{err: errors.New("panebrowser: CDP connection closed")}
			}
			return
		}
		var msg struct {
			ID        *int64          `json:"id"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			Result    json.RawMessage `json:"result"`
			Error     *cdpError       `json:"error"`
			SessionID string          `json:"sessionId"`
			TargetID  string          `json:"targetId"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID != nil && msg.Method == "" {
			c.mu.Lock()
			ch, ok := c.pending[*msg.ID]
			if ok {
				delete(c.pending, *msg.ID)
			}
			c.mu.Unlock()
			if !ok {
				continue
			}
			if msg.Error != nil {
				ch <- cdpResult{err: fmt.Errorf("panebrowser: CDP error %d: %s", msg.Error.Code, msg.Error.Message)}
				continue
			}
			var result map[string]any
			if len(msg.Result) > 0 {
				_ = json.Unmarshal(msg.Result, &result)
			}
			if result == nil {
				result = map[string]any{}
			}
			ch <- cdpResult{result: result}
			continue
		}
		if msg.Method != "" {
			var params map[string]any
			if len(msg.Params) > 0 {
				_ = json.Unmarshal(msg.Params, &params)
			}
			if params == nil {
				params = map[string]any{}
			}
			// Target.attachedToTarget: record targetId -> sessionId.
			if msg.Method == "Target.attachedToTarget" {
				if tid, _ := params["targetId"].(string); tid != "" {
					if sidRaw, _ := params["sessionId"].(string); sidRaw != "" {
						c.mu.Lock()
						c.sessions[tid] = sidRaw
						c.mu.Unlock()
					}
				}
			}
			if c.onEvent != nil {
				c.onEvent(msg.Method, params, msg.SessionID)
			}
			p.handleEvent(msg.Method, params, msg.SessionID)
		}
	}
}

func (p *Pane) handleEvent(method string, params map[string]any, sessionID string) {
	switch method {
	case "Page.screencastFrame":
		data64, _ := params["data"].(string)
		// Only the active tab's frames reach the panel: frames still in flight
		// from a tab we just switched away from are acked and dropped.
		activeSid := p.sessionID()
		if data64 == "" || (sessionID != "" && activeSid != "" && sessionID != activeSid) || (len(p.viewersList()) == 0 && !p.screencastWanted()) {
			// Still ack so Chrome does not stall waiting on us.
			p.ackFrame(sessionID, params)
			if data64 == "" {
				return
			}
			if sessionID != "" && activeSid != "" && sessionID != activeSid {
				return
			}
		}
		raw, err := decodeBase64(data64)
		if err != nil {
			p.ackFrame(sessionID, params)
			return
		}
		meta := ""
		if m, ok := params["metadata"].(map[string]any); ok {
			b, _ := json.Marshal(m)
			meta = string(b)
		}
		fr := Frame{Data: raw, SessionID: sessionID, Metadata: meta}
		if m, ok := params["metadata"].(map[string]any); ok {
			fr.DeviceScaleFactor = numFloat(m["deviceScaleFactor"], 1)
			fr.Width = int(numFloat(m["deviceWidth"], 0))
			fr.Height = int(numFloat(m["deviceHeight"], 0))
		}
		p.fanout(fr)
		p.ackFrame(sessionID, params)
	case "Page.frameNavigated":
		if fr, ok := params["frame"].(map[string]any); ok {
			if u, _ := fr["url"].(string); u != "" && !truthy(fr["parentId"]) {
				p.tabURLChanged(sessionID, u)
			}
		}
	case "Target.targetCreated":
		if info, ok := params["targetInfo"].(map[string]any); ok {
			if typ, _ := info["type"].(string); typ == "page" {
				if tid, _ := info["targetId"].(string); tid != "" {
					p.maybeAutoAttach(tid)
				}
			}
		}
	case "Target.targetDestroyed":
		if tid, _ := params["targetId"].(string); tid != "" {
			p.targetGone(tid)
		}
	case "Target.targetInfoChanged":
		if info, ok := params["targetInfo"].(map[string]any); ok {
			if typ, _ := info["type"].(string); typ == "page" {
				tid, _ := info["targetId"].(string)
				u, _ := info["url"].(string)
				title, _ := info["title"].(string)
				if tid != "" {
					p.targetInfoChanged(tid, u, title)
				}
			}
		}
	case "Page.loadEventFired":
		_ = sessionID
	default:
		// Capture events (Network/Runtime/Log rings, JS dialogs) and download
		// progress ride the same socket; paneevents.go owns them.
		p.captureEvent(method, params, sessionID)
	}
}

func (p *Pane) ackFrame(sessionID string, params map[string]any) {
	// Page.screencastFrameAck's params.sessionId is the frame's own session
	// id string, and the ack itself rides that same session.
	frameSID := sessionID
	if v, ok := params["sessionId"].(string); ok && v != "" {
		frameSID = v
	}
	p.mu.Lock()
	cdp := p.cdp
	p.mu.Unlock()
	if cdp == nil {
		return
	}
	sid := sessionID
	if sid == "" {
		sid = p.sessionID()
	}
	_ = cdp.notify(sid, "Page.screencastFrameAck", map[string]any{"sessionId": frameSID})
}

func (p *Pane) screencastWanted() bool {
	p.viewersMu.Lock()
	defer p.viewersMu.Unlock()
	return len(p.viewers) > 0
}

func (p *Pane) viewersList() []*viewer {
	p.viewersMu.Lock()
	defer p.viewersMu.Unlock()
	out := make([]*viewer, 0, len(p.viewers))
	for v := range p.viewers {
		out = append(out, v)
	}
	return out
}

func (p *Pane) fanout(fr Frame) {
	// Send under viewersMu, the lock Close holds while it closes every
	// viewer's channels: a frame dispatched by the reader mid-Close either
	// lands before the close or finds the viewer already gone — a send on a
	// closed channel is impossible.
	p.viewersMu.Lock()
	defer p.viewersMu.Unlock()
	for v := range p.viewers {
		select {
		case v.frames <- fr:
		default:
			// Slow viewer: drop this frame rather than stall the reader.
		}
	}
}

// ---- viewer (panel socket) plumbing ----

// AttachViewer registers a panel socket and returns a channel of frames, a
// channel of tab-state updates and a detach func. Frames only flow while at
// least one viewer is attached; the screencast starts on first attach and
// stops on last detach.
func (p *Pane) AttachViewer(ctx context.Context) (<-chan Frame, <-chan PaneState, func(), error) {
	if err := p.Ensure(ctx); err != nil {
		return nil, nil, nil, err
	}
	v := &viewer{frames: make(chan Frame, 4), states: make(chan PaneState, 8)}
	p.viewersMu.Lock()
	p.viewers[v] = struct{}{}
	first := len(p.viewers) == 1
	p.viewersMu.Unlock()
	if first {
		_ = p.StartScreencast(ctx)
	}
	detach := func() {
		p.viewersMu.Lock()
		_, had := p.viewers[v]
		delete(p.viewers, v)
		last := len(p.viewers) == 0
		p.viewersMu.Unlock()
		if had && last {
			_ = p.StopScreencast(context.Background())
		}
	}
	return v.frames, v.states, detach, nil
}

// StartScreencast begins Page.startScreencast on the active tab.
func (p *Pane) StartScreencast(ctx context.Context) error {
	if err := p.Ensure(ctx); err != nil {
		return err
	}
	p.launchMu.Lock()
	defer p.launchMu.Unlock()
	cdp, sid, err := p.activeCDP()
	if err != nil {
		return err
	}
	return p.startScreencastOn(ctx, cdp, sid)
}

// startScreencastOn begins the screencast on one tab session. Chrome answers
// "Not attached to an active page" until the target's first navigation has run
// to a load (verified live: a fresh about:blank target refuses, the same
// session after Page.navigate accepts), so it retries briefly.
func (p *Pane) startScreencastOn(ctx context.Context, cdp *cdpClient, sid string) error {
	if sid == "" {
		return errors.New("panebrowser: no CDP session attached")
	}
	var err error
	for attempt := 0; attempt < 20; attempt++ {
		_, err = cdp.call(ctx, sid, "Page.startScreencast", map[string]any{
			"format":        "jpeg",
			"quality":       screencastJPEGQuality,
			"maxWidth":      1600,
			"maxHeight":     1200,
			"everyNthFrame": screencastEveryNth,
		})
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		time.Sleep(250 * time.Millisecond)
	}
	slog.Warn("panebrowser: startScreencast", "err", err)
	return err
}

// StopScreencast ends the screencast on the active tab.
func (p *Pane) StopScreencast(ctx context.Context) error {
	p.mu.Lock()
	cdp := p.cdp
	sid := ""
	if at := p.tabByIDLocked(p.active); at != nil {
		sid = at.session
	}
	p.mu.Unlock()
	if cdp == nil || sid == "" {
		return nil
	}
	_, err := cdp.call(ctx, sid, "Page.stopScreencast", nil)
	return err
}

// activeCDP returns the CDP client and the active tab's session.
func (p *Pane) activeCDP() (*cdpClient, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cdp == nil {
		return nil, "", errors.New("panebrowser: CDP is closed")
	}
	if at := p.tabByIDLocked(p.active); at != nil && at.session != "" {
		return p.cdp, at.session, nil
	}
	return p.cdp, "", errors.New("panebrowser: no CDP session attached")
}

// SetViewport applies Emulation.setDeviceMetricsOverride to the active tab
// and remembers the size so the next tab opened gets it too.
func (p *Pane) SetViewport(ctx context.Context, width, height int, scale float64) error {
	if width <= 0 || height <= 0 {
		return nil
	}
	if scale <= 0 {
		scale = 1
	}
	p.mu.Lock()
	p.viewportW, p.viewportH, p.viewportScale = width, height, scale
	cdp := p.cdp
	sid := ""
	if at := p.tabByIDLocked(p.active); at != nil {
		sid = at.session
	}
	p.mu.Unlock()
	if cdp == nil {
		return errors.New("panebrowser: CDP is closed")
	}
	if sid == "" {
		return nil
	}
	return p.applyViewportOn(ctx, cdp, sid, width, height, scale)
}

func (p *Pane) applyViewportOn(ctx context.Context, cdp *cdpClient, sid string, width, height int, scale float64) error {
	_, err := cdp.call(ctx, sid, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width": width, "height": height, "deviceScaleFactor": scale, "mobile": false,
	})
	return err
}

// Navigate moves the pane page to url and waits briefly for load.
func (p *Pane) Navigate(ctx context.Context, url string) (map[string]any, error) {
	if err := p.Ensure(ctx); err != nil {
		return nil, err
	}
	sid := p.sessionID()
	p.mu.Lock()
	cdp := p.cdp
	p.mu.Unlock()
	if cdp == nil {
		return nil, errors.New("panebrowser: CDP is closed")
	}
	res, err := cdp.call(ctx, sid, "Page.navigate", map[string]any{"url": url})
	if err != nil {
		return nil, err
	}
	p.setPageURL(url)
	return res, nil
}

// setPageURL records the active tab's top-level URL and notifies onURL when it
// changed. The callback runs outside mu so it may touch the session store.
func (p *Pane) setPageURL(u string) {
	p.mu.Lock()
	changed := p.pageURL != u
	p.pageURL = u
	hasActive := false
	if at := p.tabByIDLocked(p.active); at != nil {
		at.url = u
		hasActive = true
	}
	cb := p.onURL
	p.mu.Unlock()
	if changed && cb != nil {
		cb(u)
	}
	if hasActive {
		p.broadcastState()
	}
}

// URL returns the active tab's URL as last navigated/observed.
func (p *Pane) URL() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if at := p.tabByIDLocked(p.active); at != nil {
		return at.url
	}
	return p.pageURL
}

// Title returns the active tab's title as last observed.
func (p *Pane) Title() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if at := p.tabByIDLocked(p.active); at != nil && at.title != "" {
		return at.title
	}
	return p.pageTitle
}

// Input forwards one panel input event (already-decoded JSON object) to CDP.
func (p *Pane) Input(ctx context.Context, ev map[string]any) error {
	sid := p.sessionID()
	p.mu.Lock()
	cdp := p.cdp
	p.mu.Unlock()
	if cdp == nil {
		return errors.New("panebrowser: CDP is closed")
	}
	switch ev["type"] {
	case "navigate":
		url, _ := ev["url"].(string)
		if url == "" {
			return errors.New("panebrowser: navigate needs a url")
		}
		_, err := p.Navigate(ctx, url)
		return err
	case "newTab":
		_, err := p.NewTab(ctx)
		return err
	case "selectTab":
		tab, _ := ev["tab"].(string)
		return p.SelectTab(ctx, tab)
	case "closeTab":
		tab, _ := ev["tab"].(string)
		if tab == "" {
			p.mu.Lock()
			tab = p.active
			p.mu.Unlock()
		}
		return p.CloseTab(ctx, tab)
	case "mouse":
		return p.dispatchMouse(ctx, sid, cdp, ev)
	case "wheel":
		x, y := numFloat(ev["x"], 0), numFloat(ev["y"], 0)
		_, err := cdp.call(ctx, sid, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseWheel", "x": x, "y": y,
			"deltaX": numFloat(ev["deltaX"], 0), "deltaY": numFloat(ev["deltaY"], 0),
		})
		return err
	case "key":
		return p.dispatchKey(ctx, sid, cdp, ev)
	case "resize":
		w := int(numFloat(ev["width"], 0))
		h := int(numFloat(ev["height"], 0))
		s := numFloat(ev["scale"], 1)
		return p.SetViewport(ctx, w, h, s)
	default:
		return fmt.Errorf("panebrowser: unknown input type %q", fmt.Sprint(ev["type"]))
	}
}

func (p *Pane) dispatchMouse(ctx context.Context, sid string, cdp *cdpClient, ev map[string]any) error {
	phase, _ := ev["phase"].(string)
	button, _ := ev["button"].(string)
	x, y := numFloat(ev["x"], 0), numFloat(ev["y"], 0)
	clicks := int(numFloat(ev["clickCount"], 1))
	params := map[string]any{
		"type": phase, "x": x, "y": y,
		"button": button, "clickCount": clicks,
		"modifiers": int(numFloat(ev["modifiers"], 0)),
	}
	_, err := cdp.call(ctx, sid, "Input.dispatchMouseEvent", params)
	return err
}

func (p *Pane) dispatchKey(ctx context.Context, sid string, cdp *cdpClient, ev map[string]any) error {
	phase, _ := ev["phase"].(string)
	if phase == "" {
		phase = "keyDown"
	}
	key, _ := ev["key"].(string)
	code, _ := ev["code"].(string)
	text, _ := ev["text"].(string)
	keyCode := int(numFloat(ev["keyCode"], 0))
	params := map[string]any{
		"type": phase, "key": key, "code": code,
		"windowsVirtualKeyCode": keyCode, "nativeVirtualKeyCode": keyCode,
		"modifiers": int(numFloat(ev["modifiers"], 0)),
	}
	if text != "" && phase == "char" {
		params["text"] = text
	}
	if len(text) == 1 && phase == "keyDown" {
		// Let Chrome generate char input for printable keys by also sending
		// the character; dispatchKeyDown with text does both in CDP.
		params["text"] = text
	}
	_, err := cdp.call(ctx, sid, "Input.dispatchKeyEvent", params)
	return err
}

// ---- tabs (multiple CDP page targets in one pane) ----

// tabByIDLocked returns the tab with targetID; caller holds mu.
func (p *Pane) tabByIDLocked(id string) *paneTab {
	if id == "" {
		return nil
	}
	for _, t := range p.tabs {
		if t.targetID == id {
			return t
		}
	}
	return nil
}

// tabBySessionLocked returns the tab whose CDP session is sid; caller holds mu.
func (p *Pane) tabBySessionLocked(sid string) *paneTab {
	if sid == "" {
		return nil
	}
	for _, t := range p.tabs {
		if t.session == sid {
			return t
		}
	}
	return nil
}

// removeTabLocked drops the tab with targetID from the strip; caller holds mu.
func (p *Pane) removeTabLocked(id string) {
	for i, t := range p.tabs {
		if t.targetID == id {
			p.tabs = append(p.tabs[:i], p.tabs[i+1:]...)
			return
		}
	}
}

// stateLocked builds the panel-facing tab state; caller holds mu.
func (p *Pane) stateLocked() PaneState {
	st := PaneState{Tabs: make([]TabState, 0, len(p.tabs)), Active: p.active}
	for _, t := range p.tabs {
		st.Tabs = append(st.Tabs, TabState{ID: t.targetID, URL: t.url, Title: t.title})
	}
	if at := p.tabByIDLocked(p.active); at != nil {
		st.URL, st.Title = at.url, at.title
	} else {
		st.URL, st.Title = p.pageURL, p.pageTitle
	}
	return st
}

// State returns the pane's open tabs and the active one.
func (p *Pane) State() PaneState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stateLocked()
}

// broadcastState pushes the current tab state to every attached viewer. A slow
// viewer drops the update rather than stalling the caller.
func (p *Pane) broadcastState() {
	st := p.State()
	p.viewersMu.Lock()
	defer p.viewersMu.Unlock()
	for v := range p.viewers {
		select {
		case v.states <- st:
		default:
		}
	}
}

// attachTarget attaches a page target (flatten mode), enables the domains the
// pane needs and registers it as a tab. It leaves the active tab alone; the
// caller activates it (and broadcasts state). The caller must hold launchMu.
func (p *Pane) attachTarget(ctx context.Context, cdp *cdpClient, targetID, url string) (*paneTab, error) {
	attached, err := cdp.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true})
	if err != nil {
		return nil, fmt.Errorf("panebrowser: attach: %w", err)
	}
	sid, _ := attached["sessionId"].(string)
	if sid == "" {
		return nil, errors.New("panebrowser: attach returned no sessionId")
	}
	cdp.mu.Lock()
	cdp.sessions[targetID] = sid
	cdp.mu.Unlock()
	for _, dom := range []string{"Page.enable", "Runtime.enable", "Network.enable", "Log.enable"} {
		if _, err := cdp.call(ctx, sid, dom, nil); err != nil {
			slog.Warn("panebrowser: enable failed", "domain", dom, "tab", targetID, "err", err)
		}
	}
	if url == "" {
		url = "about:blank"
	}
	p.mu.Lock()
	if existing := p.tabByIDLocked(targetID); existing != nil {
		p.mu.Unlock()
		return existing, nil
	}
	if p.nextAgentTab == 0 {
		p.nextAgentTab = -2
	}
	t := &paneTab{targetID: targetID, session: sid, url: url, id: p.nextAgentTab}
	p.nextAgentTab--
	defer p.mu.Unlock()
	p.tabs = append(p.tabs, t)
	return t, nil
}

// createTabLocked opens a fresh page target and registers it as a tab. Caller
// holds launchMu.
func (p *Pane) createTabLocked(ctx context.Context, cdp *cdpClient, url string) (*paneTab, error) {
	if url == "" {
		url = "about:blank"
	}
	created, err := cdp.call(ctx, "", "Target.createTarget", map[string]any{"url": url})
	if err != nil {
		return nil, fmt.Errorf("panebrowser: create target: %w", err)
	}
	targetID, _ := created["targetId"].(string)
	if targetID == "" {
		return nil, errors.New("panebrowser: createTarget returned no targetId")
	}
	return p.attachTarget(ctx, cdp, targetID, url)
}

// activateTabLocked makes t the active tab: it stops the previous tab's
// screencast, applies the last panel viewport to the new tab and starts the
// screencast on it when a panel is watching. Caller holds launchMu and
// broadcasts state afterwards.
func (p *Pane) activateTabLocked(ctx context.Context, cdp *cdpClient, t *paneTab) {
	p.mu.Lock()
	oldSid := ""
	if old := p.tabByIDLocked(p.active); old != nil && old != t {
		oldSid = old.session
	}
	p.active = t.targetID
	p.pageURL = t.url
	p.pageTitle = t.title
	w, h, sc := p.viewportW, p.viewportH, p.viewportScale
	p.mu.Unlock()
	if sc <= 0 {
		sc = 1
	}
	if oldSid != "" && oldSid != t.session {
		_, _ = cdp.call(ctx, oldSid, "Page.stopScreencast", nil)
	}
	if w > 0 && h > 0 {
		_ = p.applyViewportOn(ctx, cdp, t.session, w, h, sc)
	}
	if p.screencastWanted() {
		_ = p.startScreencastOn(ctx, cdp, t.session)
	}
}

// NewTab opens a new page target, makes it the active tab and returns its id.
func (p *Pane) NewTab(ctx context.Context) (string, error) {
	if err := p.Ensure(ctx); err != nil {
		return "", err
	}
	p.launchMu.Lock()
	defer p.launchMu.Unlock()
	p.mu.Lock()
	cdp := p.cdp
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return "", errors.New("panebrowser: pane is closed")
	}
	if cdp == nil {
		return "", errors.New("panebrowser: CDP is closed")
	}
	t, err := p.createTabLocked(ctx, cdp, "about:blank")
	if err != nil {
		return "", err
	}
	p.activateTabLocked(ctx, cdp, t)
	p.broadcastState()
	return t.targetID, nil
}

// SelectTab makes the tab with targetID the active one.
func (p *Pane) SelectTab(ctx context.Context, targetID string) error {
	if err := p.Ensure(ctx); err != nil {
		return err
	}
	p.launchMu.Lock()
	defer p.launchMu.Unlock()
	p.mu.Lock()
	cdp := p.cdp
	t := p.tabByIDLocked(targetID)
	already := p.active == targetID
	p.mu.Unlock()
	if cdp == nil {
		return errors.New("panebrowser: CDP is closed")
	}
	if t == nil {
		return fmt.Errorf("panebrowser: no tab %q", targetID)
	}
	if already {
		return nil
	}
	p.activateTabLocked(ctx, cdp, t)
	p.broadcastState()
	return nil
}

// CloseTab closes the tab with targetID. Closing the active tab moves to its
// neighbour; closing the last tab opens a fresh blank one so the pane always
// has a page. The closed tab is removed from the strip before Target.closeTarget
// so its targetDestroyed event finds nothing left to clean up.
func (p *Pane) CloseTab(ctx context.Context, targetID string) error {
	if err := p.Ensure(ctx); err != nil {
		return err
	}
	p.launchMu.Lock()
	defer p.launchMu.Unlock()
	p.mu.Lock()
	cdp := p.cdp
	idx := -1
	for i, t := range p.tabs {
		if t.targetID == targetID {
			idx = i
			break
		}
	}
	if idx < 0 || cdp == nil {
		p.mu.Unlock()
		if cdp == nil {
			return errors.New("panebrowser: CDP is closed")
		}
		return fmt.Errorf("panebrowser: no tab %q", targetID)
	}
	wasActive := p.active == targetID
	var next *paneTab
	replace := false
	if wasActive {
		if len(p.tabs) > 1 {
			if idx+1 < len(p.tabs) {
				next = p.tabs[idx+1]
			} else {
				next = p.tabs[idx-1]
			}
		} else {
			replace = true
		}
	}
	p.removeTabLocked(targetID)
	p.mu.Unlock()
	if p.capture != nil {
		p.capture.dropTab(targetID)
	}
	if p.ops != nil {
		p.ops.dropSnap(targetID)
	}
	_, _ = cdp.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": targetID})
	if wasActive {
		if replace {
			if nt, err := p.createTabLocked(ctx, cdp, "about:blank"); err == nil {
				p.activateTabLocked(ctx, cdp, nt)
			}
		} else if next != nil {
			p.mu.Lock()
			still := p.tabByIDLocked(next.targetID)
			p.mu.Unlock()
			if still != nil {
				p.activateTabLocked(ctx, cdp, still)
			}
		}
	}
	p.broadcastState()
	return nil
}

// maybeAutoAttach opens a tab for a page target Chrome created on its own — a
// popup from target=_blank, Cmd/Ctrl-click, window.open or a script — and
// switches to it, as a browser does. It is gated on ready so the targets
// present at launch are not taken over.
func (p *Pane) maybeAutoAttach(targetID string) {
	p.mu.Lock()
	if !p.ready || p.closed || p.cdp == nil || p.tabByIDLocked(targetID) != nil || p.attaching[targetID] {
		p.mu.Unlock()
		return
	}
	if p.attaching == nil {
		p.attaching = map[string]bool{}
	}
	p.attaching[targetID] = true
	p.mu.Unlock()
	go func() {
		defer func() {
			p.mu.Lock()
			delete(p.attaching, targetID)
			p.mu.Unlock()
		}()
		p.launchMu.Lock()
		defer p.launchMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		p.mu.Lock()
		cdp := p.cdp
		closed := p.closed
		exists := p.tabByIDLocked(targetID) != nil
		p.mu.Unlock()
		if cdp == nil || closed || exists {
			return
		}
		t, err := p.attachTarget(ctx, cdp, targetID, "")
		if err != nil {
			slog.Debug("panebrowser: auto-attach", "target", targetID, "err", err)
			return
		}
		p.activateTabLocked(ctx, cdp, t)
		p.broadcastState()
	}()
}

// targetGone removes a tab whose target Chrome destroyed (the page closed
// itself, or it crashed). If it was the active tab, the next tab takes over,
// or a fresh blank tab is opened when it was the last one.
func (p *Pane) targetGone(targetID string) {
	p.mu.Lock()
	t := p.tabByIDLocked(targetID)
	if t == nil {
		p.mu.Unlock()
		return
	}
	wasActive := p.active == targetID
	idx := 0
	for i, tab := range p.tabs {
		if tab.targetID == targetID {
			idx = i
			break
		}
	}
	var next *paneTab
	if wasActive && len(p.tabs) > 1 {
		if idx+1 < len(p.tabs) {
			next = p.tabs[idx+1]
		} else {
			next = p.tabs[idx-1]
		}
	}
	p.removeTabLocked(targetID)
	p.mu.Unlock()
	if !wasActive {
		p.broadcastState()
		return
	}
	go func() {
		p.launchMu.Lock()
		defer p.launchMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		p.mu.Lock()
		cdp := p.cdp
		closed := p.closed
		p.mu.Unlock()
		if cdp != nil && !closed {
			if next != nil {
				p.mu.Lock()
				still := p.tabByIDLocked(next.targetID)
				p.mu.Unlock()
				if still != nil {
					p.activateTabLocked(ctx, cdp, still)
				}
			} else if nt, err := p.createTabLocked(ctx, cdp, "about:blank"); err == nil {
				p.activateTabLocked(ctx, cdp, nt)
			}
		}
		p.broadcastState()
	}()
}

// tabURLChanged records a navigation on the tab whose CDP session is sid.
// When that tab is active it also persists the URL through onURL.
func (p *Pane) tabURLChanged(sid, u string) {
	if u == "" {
		return
	}
	p.mu.Lock()
	t := p.tabBySessionLocked(sid)
	if t == nil {
		p.mu.Unlock()
		return
	}
	changed := t.url != u
	t.url = u
	active := t.targetID == p.active
	pageChanged := false
	cb := p.onURL
	if active && p.pageURL != u {
		p.pageURL = u
		pageChanged = true
	}
	p.mu.Unlock()
	if active && pageChanged && cb != nil {
		cb(u)
	}
	if changed {
		p.broadcastState()
	}
}

// targetInfoChanged updates a tab's URL and title from a
// Target.targetInfoChanged event (Chrome pushes these as a page loads).
func (p *Pane) targetInfoChanged(targetID, u, title string) {
	p.mu.Lock()
	t := p.tabByIDLocked(targetID)
	if t == nil {
		p.mu.Unlock()
		return
	}
	changed := false
	if u != "" && t.url != u {
		t.url = u
		changed = true
	}
	if title != "" && t.title != title {
		t.title = title
		changed = true
	}
	active := t.targetID == p.active
	pageChanged := false
	cb := p.onURL
	if active {
		if u != "" && p.pageURL != u {
			p.pageURL = u
			pageChanged = true
		}
		p.pageTitle = t.title
	}
	p.mu.Unlock()
	if active && pageChanged && cb != nil {
		cb(u)
	}
	if changed {
		p.broadcastState()
	}
}

// ---- browser.Dispatcher (agent lane) ----

// agentTabID is a tab's agent-facing id; hand-built test tabs with no id
// allocated read as the -1 alias.
func agentTabID(t *paneTab) int64 {
	if t == nil || t.id == 0 {
		return PaneTabID
	}
	return t.id
}

// tabByAgentIDLocked resolves an agent tab id: -1 is the active tab, any
// other negative id is that tab's own id. Caller holds mu.
func (p *Pane) tabByAgentIDLocked(id int64) *paneTab {
	if id == PaneTabID {
		if at := p.tabByIDLocked(p.active); at != nil {
			return at
		}
		if len(p.tabs) > 0 {
			return p.tabs[0]
		}
		return nil
	}
	for _, t := range p.tabs {
		if t.id == id {
			return t
		}
	}
	return nil
}

// agentTabIDsLocked lists the announced agent ids for error messages.
func (p *Pane) agentTabIDsLocked() string {
	ids := make([]string, 0, len(p.tabs))
	for _, t := range p.tabs {
		ids = append(ids, fmt.Sprint(agentTabID(t)))
	}
	return strings.Join(ids, ", ")
}

// resolveAgentTab maps a Dispatch tab argument to a pane tab: nil or -1 is
// the active tab, another negative id selects that tab, and a non-negative
// id belongs to the extension lane (OR owns that routing).
func (p *Pane) resolveAgentTab(tab *int64) (*paneTab, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	want := PaneTabID
	if tab != nil {
		want = *tab
	}
	if want >= 0 {
		return nil, fmt.Errorf("panebrowser: tab %d is not the built-in pane", want)
	}
	if t := p.tabByAgentIDLocked(want); t != nil {
		return t, nil
	}
	if want == PaneTabID {
		return nil, errors.New("panebrowser: no tab is open yet")
	}
	return nil, fmt.Errorf("panebrowser: tab %d not found (pane tabs: %s; run browser_status)", want, p.agentTabIDsLocked())
}

// sessionForTab is a tab's CDP session id, falling back to the client's
// session map when the tab was registered without one.
func (p *Pane) sessionForTab(t *paneTab) string {
	if t == nil {
		return ""
	}
	if t.session != "" {
		return t.session
	}
	p.mu.Lock()
	cdp := p.cdp
	p.mu.Unlock()
	if cdp != nil {
		return cdp.sessionFor(t.targetID)
	}
	return ""
}

// Status implements browser.Dispatcher for the pane: one granted tab per
// real tab while the browser is up. A pane that has not launched yet still
// reports ready when a Chromium binary exists — Ensure launches lazily on
// the first Dispatch, so ready-to-launch is the truthful state and the
// launching navigate is never refused upstream as "not connected".
func (p *Pane) Status() browser.Status {
	p.mu.Lock()
	closed := p.closed
	tabs := make([]browser.TabInfo, 0, len(p.tabs))
	for _, t := range p.tabs {
		tabs = append(tabs, browser.TabInfo{ID: agentTabID(t), URL: t.url, Title: t.title, Granted: true, Browser: "chromium", BrowserID: "pane"})
	}
	p.mu.Unlock()
	alive := p.Alive()
	ready := alive || (!closed && Available())
	st := browser.Status{
		Connected: ready,
		Greeted:   ready,
		Version:   "built-in pane",
	}
	if !ready {
		st.State = browser.StateNoExtension
		return st
	}
	st.State = browser.StateReady
	if len(tabs) == 0 {
		tabs = []browser.TabInfo{{ID: PaneTabID, URL: p.URL(), Title: p.Title(), Granted: true, Browser: "chromium", BrowserID: "pane"}}
	}
	st.Tabs = tabs
	st.Browsers = []browser.BrowserInfo{{
		Browser: "chromium", BrowserID: "pane", Version: "built-in pane",
		Tabs: len(tabs), Granted: len(tabs), Connected: true,
	}}
	return st
}

// openTabAt opens a fresh page target at url, makes it active and returns
// its agent tab id.
func (p *Pane) openTabAt(ctx context.Context, url string) (int64, string, error) {
	if err := p.Ensure(ctx); err != nil {
		return 0, "", err
	}
	p.launchMu.Lock()
	defer p.launchMu.Unlock()
	p.mu.Lock()
	cdp := p.cdp
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return 0, "", errors.New("panebrowser: pane is closed")
	}
	if cdp == nil {
		return 0, "", errors.New("panebrowser: CDP is closed")
	}
	if url == "" {
		url = "about:blank"
	}
	t, err := p.createTabLocked(ctx, cdp, url)
	if err != nil {
		return 0, "", err
	}
	p.activateTabLocked(ctx, cdp, t)
	p.broadcastState()
	return agentTabID(t), t.targetID, nil
}

// readTextAt implements the extension's read_text contract over CDP:
// offset/maxChars slicing of the page's innerText with truncation fields.
func (p *Pane) readTextAt(ctx context.Context, sid string, cdp *cdpClient, args map[string]any) (map[string]any, error) {
	data, err := p.evalJSON(ctx, sid, cdp, `(function(){var t=document.body?document.body.innerText:'';return {url:location.href,title:document.title,text:t};})()`)
	if err != nil {
		return nil, err
	}
	full, _ := data["text"].(string)
	runes := []rune(full)
	offset := int(numFloat(args["offset"], 0))
	if offset < 0 {
		offset = 0
	}
	if offset > len(runes) {
		offset = len(runes)
	}
	maxChars := int(numFloat(args["maxChars"], 20000))
	if maxChars <= 0 {
		maxChars = 20000
	}
	if maxChars > 200000 {
		maxChars = 200000
	}
	end := offset + maxChars
	truncated := end < len(runes)
	if end > len(runes) {
		end = len(runes)
	}
	out := map[string]any{
		"url": data["url"], "title": data["title"],
		"text":   string(runes[offset:end]),
		"offset": offset, "totalChars": len(runes),
		"truncated": truncated, "pane": true,
	}
	if truncated {
		out["nextOffset"] = end
	}
	return out, nil
}

// paneDriverFor binds the paneops driver to one tab's flattened session.
func (p *Pane) paneDriverFor(cdp *cdpClient, sid string) paneDriver {
	return &paneCDPDriver{p: p, cdp: cdp, sid: sid}
}

type paneCDPDriver struct {
	p   *Pane
	cdp *cdpClient
	sid string
}

func (d *paneCDPDriver) evalJSON(ctx context.Context, expr string) (map[string]any, error) {
	return d.p.evalJSON(ctx, d.sid, d.cdp, expr)
}

func (d *paneCDPDriver) evalResult(ctx context.Context, expr string, returnByValue bool) (map[string]any, error) {
	return d.cdp.call(ctx, d.sid, "Runtime.evaluate", map[string]any{
		"expression": expr, "returnByValue": returnByValue, "awaitPromise": true,
	})
}

func (d *paneCDPDriver) call(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	return d.cdp.call(ctx, d.sid, method, params)
}

func (d *paneCDPDriver) scale() float64 { return paneHumanScale() }

func (d *paneCDPDriver) tabIDs(ctx context.Context) []int64 {
	d.p.mu.Lock()
	defer d.p.mu.Unlock()
	out := make([]int64, 0, len(d.p.tabs))
	for _, t := range d.p.tabs {
		out = append(out, agentTabID(t))
	}
	return out
}

func (d *paneCDPDriver) surface() map[string]any { return map[string]any{"pane": true} }

// captureCallerFor binds the capture ops to this tab's flattened session.
func (p *Pane) captureCallerFor(cdp *cdpClient, sid string) captureCaller {
	return captureCaller{
		call: func(ctx context.Context, _ string, method string, params map[string]any) (map[string]any, error) {
			return cdp.call(ctx, sid, method, params)
		},
		trigger: func(ctx context.Context, url, filename string) error {
			return cdpTriggerDownload(ctx, cdp, sid, url, filename)
		},
	}
}

func (d *paneCDPDriver) dialogOpen(tabKey string) bool {
	if d.p.capture == nil {
		return false
	}
	return d.p.capture.hasDialog(tabKey)
}

// dialogGate refuses any op that acts on the page while a JS dialog is modal
// on targetID — the extension lane's rule: the click that opened the dialog is
// still waiting on its CDP reply, so every other op is refused up front rather
// than left to queue behind the dialog. The dialog op itself stays allowed;
// it is the only one that can answer the dialog.
func (p *Pane) dialogGate(op, targetID string) error {
	if op == browser.OpDialog {
		return nil
	}
	return p.capture.checkDialogGate(targetID)
}

// Dispatch implements browser.Dispatcher for the pane's native CDP op set:
// the snapshot family (shared paneops over this tab's session), dialog/
// network/console/download over the capture rings fed by handleEvent, and
// the core navigate/content/evaluate/key/scroll/screenshot/tab ops. A
// negative tab id selects that pane tab (activating it first); -1 / nil
// means the active tab.
func (p *Pane) Dispatch(ctx context.Context, op string, tab *int64, args map[string]any) (map[string]any, error) {
	if tab != nil && *tab >= 0 {
		return nil, fmt.Errorf("panebrowser: tab %d is not the built-in pane", *tab)
	}
	if err := p.Ensure(ctx); err != nil {
		return nil, err
	}
	// navigate{newTab} and browser_tab newTab open their own tab; there is
	// no tab to resolve for them.
	if op == browser.OpNavigate {
		if nt, _ := args["newTab"].(bool); nt {
			url, _ := args["url"].(string)
			if url == "" {
				return nil, errors.New("panebrowser: navigate needs a url")
			}
			id, _, err := p.openTabAt(ctx, url)
			if err != nil {
				return nil, err
			}
			return map[string]any{"url": url, "tab": id, "pane": true}, nil
		}
	}
	if op == browser.OpTab {
		if action, _ := args["action"].(string); action == "newTab" {
			url, _ := args["url"].(string)
			id, _, err := p.openTabAt(ctx, url)
			if err != nil {
				return nil, err
			}
			return map[string]any{"tab": id, "url": url, "pane": true}, nil
		}
	}
	target, err := p.resolveAgentTab(tab)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	activeID := p.active
	p.mu.Unlock()
	if target.targetID != activeID {
		if err := p.SelectTab(ctx, target.targetID); err != nil {
			return nil, err
		}
		target, err = p.resolveAgentTab(tab)
		if err != nil {
			return nil, err
		}
	}
	sid := p.sessionForTab(target)
	if sid == "" {
		sid = p.sessionID()
	}
	p.mu.Lock()
	cdp := p.cdp
	p.mu.Unlock()
	if cdp == nil {
		return nil, errors.New("panebrowser: CDP is closed")
	}
	// A modal JS dialog blocks every op on the tab; only the dialog op may
	// proceed (the extension lane's rule — see dialogGate).
	if err := p.dialogGate(op, target.targetID); err != nil {
		return nil, err
	}
	switch op {
	case browser.OpNavigate:
		url, _ := args["url"].(string)
		if url == "" {
			return nil, errors.New("panebrowser: navigate needs a url")
		}
		res, err := p.Navigate(ctx, url)
		if err != nil {
			return nil, err
		}
		if e, _ := res["errorText"].(string); e != "" {
			return nil, fmt.Errorf("panebrowser: navigate %s: %s", url, e)
		}
		return map[string]any{"url": url, "tab": agentTabID(target), "pane": true}, nil
	case browser.OpScreenshot:
		return p.screenshot(ctx, sid, cdp)
	case browser.OpContent, browser.OpReadText:
		return p.readTextAt(ctx, sid, cdp, args)
	case browser.OpEvaluate:
		expr, _ := args["expression"].(string)
		awaitP, _ := args["awaitPromise"].(bool)
		return p.evaluate(ctx, sid, cdp, expr, awaitP)
	case browser.OpSnapshot:
		return paneSnapshotOp(ctx, p.paneDriverFor(cdp, sid), p.ops, target.targetID, agentTabID(target), args)
	case browser.OpClick:
		return paneClickOp(ctx, p.paneDriverFor(cdp, sid), p.ops, target.targetID, agentTabID(target), args)
	case browser.OpRect:
		return paneRectOp(ctx, p.paneDriverFor(cdp, sid), p.ops, target.targetID, agentTabID(target), args)
	case browser.OpHover:
		return paneHoverOp(ctx, p.paneDriverFor(cdp, sid), p.ops, target.targetID, agentTabID(target), args)
	case browser.OpDrag:
		return paneDragOp(ctx, p.paneDriverFor(cdp, sid), p.ops, target.targetID, agentTabID(target), args)
	case browser.OpType:
		return paneTypeOp(ctx, p.paneDriverFor(cdp, sid), p.ops, target.targetID, agentTabID(target), args)
	case browser.OpSelect:
		return paneSelectOp(ctx, p.paneDriverFor(cdp, sid), p.ops, target.targetID, agentTabID(target), args)
	case browser.OpUpload:
		return paneUploadOp(ctx, p.paneDriverFor(cdp, sid), p.ops, target.targetID, agentTabID(target), args)
	case browser.OpWait:
		return paneWaitOp(ctx, p.paneDriverFor(cdp, sid), agentTabID(target), args)
	case browser.OpKey:
		return paneKeyOp(ctx, p.paneDriverFor(cdp, sid), agentTabID(target), args)
	case browser.OpDialog:
		return p.capture.dialogOp(ctx, p.captureCallerFor(cdp, sid), target.targetID, agentTabID(target), args)
	case browser.OpNetwork:
		return p.capture.networkOp(ctx, p.captureCallerFor(cdp, sid), target.targetID, agentTabID(target), args)
	case browser.OpConsole:
		return p.capture.consoleOp(target.targetID, agentTabID(target), args)
	case browser.OpDownload:
		return p.capture.downloadOp(ctx, p.captureCallerFor(cdp, sid), target.targetID, agentTabID(target), args)
	case browser.OpScroll:
		dir, _ := args["direction"].(string)
		amount := numFloat(args["amount"], 600)
		if amount <= 0 {
			amount = 600
		}
		if dir == "" {
			dir = "down"
		}
		dy := amount
		if dir == "up" {
			dy = -amount
		}
		_, err := cdp.call(ctx, sid, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseWheel", "x": 0.0, "y": 0.0, "deltaX": 0.0, "deltaY": dy,
		})
		if err != nil {
			return nil, err
		}
		// Nudge the pointer to centre first so the wheel lands on the page.
		_, _ = cdp.call(ctx, sid, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved", "x": 10.0, "y": 10.0,
		})
		return map[string]any{"scrolled": dir, "pane": true}, nil
	case browser.OpTab:
		action, _ := args["action"].(string)
		switch action {
		case "reload":
			_, err := cdp.call(ctx, sid, "Page.reload", map[string]any{"ignoreCache": false})
			return map[string]any{"reloaded": true, "pane": true}, err
		case "back", "forward":
			delta := -1
			if action == "forward" {
				delta = 1
			}
			res, err := p.evalJSON(ctx, sid, cdp, fmt.Sprintf(`(function(){history.go(%d);return {url:location.href};})()`, delta))
			if err != nil {
				return nil, err
			}
			return res, nil
		case "close":
			closedID := target.targetID
			if err := p.CloseTab(ctx, closedID); err != nil {
				return nil, err
			}
			return map[string]any{"closed": agentTabID(target), "pane": true}, nil
		case "select":
			return map[string]any{"tab": agentTabID(target), "url": target.url, "title": target.title, "pane": true}, nil
		default:
			return nil, fmt.Errorf("panebrowser: tab action %q is not supported in the pane (use close, reload, back, forward, newTab or select)", action)
		}
	default:
		return nil, fmt.Errorf("panebrowser: op %q is not supported on the built-in pane (supported: navigate, snapshot, content, evaluate, key, scroll, screenshot, click, type, hover, drag, select, upload, wait, dialog, network, console, download, tab close/reload/back/forward/newTab/select)", op)
	}
}

func (p *Pane) screenshot(ctx context.Context, sid string, cdp *cdpClient) (map[string]any, error) {
	res, err := cdp.call(ctx, sid, "Page.captureScreenshot", map[string]any{
		"format": "jpeg", "quality": 80, "captureBeyondViewport": false,
	})
	if err != nil {
		return nil, err
	}
	data64, _ := res["data"].(string)
	if data64 == "" {
		return nil, errors.New("panebrowser: captureScreenshot returned no data")
	}
	return map[string]any{
		"format": "image/jpeg",
		"base64": data64,
		"url":    p.URL(),
		"title":  p.Title(),
		"pane":   true,
	}, nil
}

func (p *Pane) evalJSON(ctx context.Context, sid string, cdp *cdpClient, expr string) (map[string]any, error) {
	res, err := cdp.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"expression": expr, "returnByValue": true, "awaitPromise": true,
	})
	if err != nil {
		return nil, err
	}
	if ex, ok := res["exceptionDetails"].(map[string]any); ok && ex != nil {
		if txt, _ := ex["text"].(string); txt != "" {
			return nil, fmt.Errorf("panebrowser: evaluate failed: %s", txt)
		}
		return nil, errors.New("panebrowser: evaluate failed")
	}
	result, _ := res["result"].(map[string]any)
	if result == nil {
		return map[string]any{}, nil
	}
	if v, ok := result["value"].(map[string]any); ok && v != nil {
		return v, nil
	}
	return map[string]any{"value": result["value"]}, nil
}

func (p *Pane) evaluate(ctx context.Context, sid string, cdp *cdpClient, expr string, awaitP bool) (map[string]any, error) {
	res, err := cdp.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"expression": expr, "returnByValue": true, "awaitPromise": awaitP,
	})
	if err != nil {
		return nil, err
	}
	if ex, ok := res["exceptionDetails"].(map[string]any); ok && ex != nil {
		if txt, _ := ex["text"].(string); txt != "" {
			return nil, fmt.Errorf("evaluate failed: %s", txt)
		}
		return nil, errors.New("evaluate failed")
	}
	result, _ := res["result"].(map[string]any)
	out := map[string]any{"type": "object", "pane": true}
	if result != nil {
		if t, _ := result["type"].(string); t != "" {
			out["type"] = t
		}
		if v, has := result["value"]; has {
			out["value"] = v
		} else if d, _ := result["description"].(string); d != "" {
			out["value"] = d
		}
	}
	return out, nil
}

// keyEventForTool maps a browser_key tool arg (named key / char / combo) to a
// panel-style key event for dispatchKey.
func keyEventForTool(key string, args map[string]any) map[string]any {
	ev := map[string]any{"phase": "keyDown", "type": "key"}
	// Modifiers: explicit list, else parse an inline "Ctrl+Shift+T" combo.
	mods := 0
	if list, ok := args["modifiers"].([]any); ok {
		for _, m := range list {
			mods |= modifierBit(fmt.Sprint(m))
		}
	}
	name := key
	if strings.Contains(key, "+") {
		parts := strings.Split(key, "+")
		name = strings.TrimSpace(parts[len(parts)-1])
		for _, part := range parts[:len(parts)-1] {
			mods |= modifierBit(strings.TrimSpace(part))
		}
	}
	ev["modifiers"] = float64(mods)
	ev["key"] = name
	ev["code"] = codeForKey(name)
	ev["keyCode"] = float64(keyCodeFor(name))
	if len(name) == 1 {
		ev["text"] = name
		ev["phase"] = "char"
		if mods != 0 {
			ev["phase"] = "keyDown"
		}
	}
	return ev
}

func modifierBit(name string) int {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "alt", "option":
		return 1
	case "ctrl", "control":
		return 2
	case "meta", "cmd", "command", "win", "super":
		return 4
	case "shift":
		return 8
	}
	return 0
}

func codeForKey(name string) string {
	if len(name) == 1 {
		u := strings.ToUpper(name)
		if u >= "A" && u <= "Z" {
			return "Key" + u
		}
		if u >= "0" && u <= "9" {
			return "Digit" + u
		}
		switch name {
		case " ":
			return "Space"
		case "-":
			return "Minus"
		case "=":
			return "Equal"
		case "[":
			return "BracketLeft"
		case "]":
			return "BracketRight"
		case "\\":
			return "Backslash"
		case ";":
			return "Semicolon"
		case "'":
			return "Quote"
		case ",":
			return "Comma"
		case ".":
			return "Period"
		case "/":
			return "Slash"
		case "`":
			return "Backquote"
		}
		return ""
	}
	return name
}

func keyCodeFor(name string) int {
	if len(name) == 1 {
		u := strings.ToUpper(name)
		if u >= "A" && u <= "Z" {
			return int(u[0])
		}
		if u >= "0" && u <= "9" {
			return int(u[0])
		}
	}
	switch name {
	case "Enter":
		return 13
	case "Tab":
		return 9
	case "Escape":
		return 27
	case "Backspace":
		return 8
	case "Delete":
		return 46
	case "Space", " ":
		return 32
	case "ArrowUp":
		return 38
	case "ArrowDown":
		return 40
	case "ArrowLeft":
		return 37
	case "ArrowRight":
		return 39
	case "Home":
		return 36
	case "End":
		return 35
	case "PageUp":
		return 33
	case "PageDown":
		return 34
	case "Insert":
		return 45
	}
	if strings.HasPrefix(name, "F") {
		if n, err := strconv.Atoi(name[1:]); err == nil && n >= 1 && n <= 12 {
			return 111 + n
		}
	}
	return 0
}

func numFloat(v any, def float64) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	default:
		return def
	}
}

func truthy(v any) bool {
	b, _ := v.(bool)
	return b
}

func decodeBase64(s string) ([]byte, error) {
	// stdlib encoding/base64 via a tiny wrapper to keep imports local to the
	// frame path; screencast data is standard base64 without newlines.
	return base64Decode(s)
}
