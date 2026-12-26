package panebrowser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

const (
	// desktopAliveTTL is how long one /health answer is reused before Alive
	// probes the shell again.
	desktopAliveTTL = 2 * time.Second
	// desktopAliveTimeout bounds one /health probe so a wedged shell never
	// stalls a liveness check.
	desktopAliveTimeout = 500 * time.Millisecond
)

// Desktop is the agent-side client for the ogcode desktop shell's browser
// panel. The shell (desktop/main.js) owns one native WebContentsView per tab
// and exposes a loopback HTTP control bridge: /ensure and /tab manage the
// tab strip, /cdp runs one Chrome DevTools Protocol command against a
// session tab's WebContentsView through Electron's webContents.debugger,
// and GET /events streams that tab's unsolicited CDP events (dialogs,
// network, console, downloads) into this lane's capture rings.
// The agent therefore drives the exact view the user sees, with no separate
// headless browser and no DevTools target-id mapping.
type Desktop struct {
	controlURL string
	client     *http.Client
	// onURL, when set, persists the session's latest page URL (server ->
	// session UI prefs), matching the headless pane's behaviour.
	onURL func(sessionID, url string)

	// ids allocates stable negative agent tab ids per (session, shell tab
	// id), refreshed on every State read so ids expire with their tabs.
	mu     sync.Mutex
	ids    map[string]int64
	nextID int64
	// ops is the snapshot-family memory (refs + pointer) for the shared
	// paneops, keyed by session+shell tab.
	ops *paneOpState
	// capture holds the desktop lane's dialog/network/console/download
	// rings, keyed like ops (session+shell tab) and fed by the shell's
	// /events stream.
	capture *paneCapture

	// events lifecycle: one supervised /events stream at a time.
	evMu     sync.Mutex
	evCancel context.CancelFunc
	evDone   chan struct{}
	// alive caches the last /health probe so a liveness check costs at most
	// one loopback round trip per desktopAliveTTL.
	aliveMu sync.Mutex
	aliveAt time.Time
	aliveOK bool
}

// NewDesktop builds a client for the shell control bridge at controlURL.
func NewDesktop(controlURL string, onURL func(sessionID, url string)) *Desktop {
	return &Desktop{
		controlURL: strings.TrimRight(controlURL, "/"),
		client:     &http.Client{Timeout: 30 * time.Second},
		onURL:      onURL,
		ids:        map[string]int64{},
		nextID:     -2,
		ops:        newPaneOpState(),
		capture:    newPaneCapture(),
	}
}

// agentIDsForSession refreshes the id allocation for one session from its
// current tab strip and returns shell tab id -> agent id. Ids are stable
// while a tab lives; entries for closed tabs are dropped.
func (d *Desktop) agentIDsForSession(sessionID string, st PaneState) map[string]int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ids == nil {
		d.ids = map[string]int64{}
	}
	if d.nextID == 0 {
		d.nextID = -2
	}
	prefix := sessionID + "\x00"
	live := map[string]bool{}
	for _, t := range st.Tabs {
		live[prefix+t.ID] = true
	}
	for k := range d.ids {
		if strings.HasPrefix(k, prefix) && !live[k] {
			delete(d.ids, k)
		}
	}
	out := map[string]int64{}
	for _, t := range st.Tabs {
		key := prefix + t.ID
		id, ok := d.ids[key]
		if !ok {
			id = d.nextID
			d.nextID--
			d.ids[key] = id
		}
		out[t.ID] = id
	}
	return out
}

// shellTabForAgentID resolves an agent tab id to its shell tab id; -1 means
// the active tab. It reports the session's current agent ids for errors.
func (d *Desktop) shellTabForAgentID(sessionID string, agentID int64) (string, []int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := d.State(ctx, sessionID)
	if err != nil {
		return "", nil, err
	}
	ids := d.agentIDsForSession(sessionID, st)
	all := make([]int64, 0, len(ids))
	for _, id := range ids {
		all = append(all, id)
	}
	sort.Slice(all, func(i, j int) bool { return all[i] > all[j] })
	if agentID == PaneTabID {
		if st.Active != "" {
			return st.Active, all, nil
		}
		if len(st.Tabs) > 0 {
			return st.Tabs[0].ID, all, nil
		}
		return "", all, errors.New("panebrowser: no tab is open yet")
	}
	for shellID, id := range ids {
		if id == agentID {
			return shellID, all, nil
		}
	}
	return "", all, fmt.Errorf("panebrowser: tab %d not found (desktop tabs: %v; run browser_status)", agentID, all)
}

// capKey is the capture-ring / snapshot-memory key for one shell tab.
func capKey(sessionID, shellTabID string) string { return sessionID + "\x00" + shellTabID }

// ---- /events stream: shell CDP events into the capture rings ------------

type desktopEvent struct {
	SessionID string         `json:"sessionId"`
	TabID     string         `json:"tabId"`
	Method    string         `json:"method"`
	Params    map[string]any `json:"params"`
}

// startEventsLocked launches the supervised /events consumer. Caller holds
// evMu. A generation channel lets a stale consumer retire without touching
// its replacement (detach/close race).
func (d *Desktop) startEventsLocked() {
	if d.evCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	d.evCancel = cancel
	d.evDone = done
	go d.consumeEvents(ctx, done)
}

// stopEventsLocked cancels the current consumer and waits briefly for it
// to retire, so a re-attach never leaves two readers on one shell.
func (d *Desktop) stopEventsLocked() {
	if d.evCancel == nil {
		return
	}
	d.evCancel()
	done := d.evDone
	d.evCancel = nil
	d.evDone = nil
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

// Close retires the /events consumer (manager detach/close). It is
// idempotent and safe to call twice or concurrently; the alive cache is
// dropped so the next Alive() probes the shell again.
func (d *Desktop) Close() {
	d.evMu.Lock()
	defer d.evMu.Unlock()
	d.stopEventsLocked()
	d.aliveMu.Lock()
	d.aliveAt = time.Time{}
	d.aliveOK = false
	d.aliveMu.Unlock()
}

// Alive reports whether the shell's control bridge is answering: a GET
// /health probe cached for desktopAliveTTL, with a probe timeout of
// desktopAliveTimeout. False once the shell stops answering, so a stale
// attachment is detected without a round trip on every call.
func (d *Desktop) Alive() bool {
	d.aliveMu.Lock()
	if !d.aliveAt.IsZero() && time.Since(d.aliveAt) < desktopAliveTTL {
		ok := d.aliveOK
		d.aliveMu.Unlock()
		return ok
	}
	d.aliveMu.Unlock()
	ok := d.probeHealth()
	d.aliveMu.Lock()
	d.aliveAt = time.Now()
	d.aliveOK = ok
	d.aliveMu.Unlock()
	return ok
}

// probeHealth asks the shell's control bridge for /health within the
// bounded probe timeout.
func (d *Desktop) probeHealth() bool {
	ctx, cancel := context.WithTimeout(context.Background(), desktopAliveTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.controlURL+"/health", nil)
	if err != nil {
		return false
	}
	client := &http.Client{Timeout: desktopAliveTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode == http.StatusOK
}

const (
	// eventsBackoffBase and eventsBackoffMax bound the /events reconnect delay.
	eventsBackoffBase = 250 * time.Millisecond
	eventsBackoffMax  = 5 * time.Second
)

// eventsHealthyAfter is how long an /events connection must stay open before
// the reconnect backoff counts as recovered and resets to the base delay. A
// var so tests can shorten it.
var eventsHealthyAfter = 2 * time.Second

// ensureEvents makes sure the /events stream is running, starting it on
// first use. Best-effort: the stream itself retries in consumeEvents, and
// a shell that predates /events simply never delivers events.
func (d *Desktop) ensureEvents() {
	d.evMu.Lock()
	defer d.evMu.Unlock()
	d.startEventsLocked()
}

// consumeEvents holds one SSE connection to the shell, reconnecting with a
// capped backoff until ctx is done. Each event folds into the capture rings
// under its session+shell-tab key.
func (d *Desktop) consumeEvents(ctx context.Context, done chan struct{}) {
	defer close(done)
	backoff := eventsBackoffBase
	for {
		if ctx.Err() != nil {
			return
		}
		if d.streamEvents(ctx) {
			// The connection stayed open long enough to prove the shell is
			// healthy again: the next reconnect starts from the base delay
			// instead of the last grown one.
			backoff = eventsBackoffBase
		}
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < eventsBackoffMax {
			backoff *= 2
		}
	}
}

// streamEvents reads one /events connection to EOF (or ctx cancel) and
// reports whether that connection stayed open long enough to be called
// healthy, which is what resets the reconnect backoff.
func (d *Desktop) streamEvents(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.controlURL+"/events", nil)
	if err != nil {
		return false
	}
	client := d.client
	if client.Timeout > 0 {
		// The shared client has a total timeout; a stream needs none.
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return false
	}
	started := time.Now()
	_ = d.readEventStream(resp.Body)
	return time.Since(started) >= eventsHealthyAfter
}

// readEventStream parses SSE frames (data: <json> lines) until EOF.
func (d *Desktop) readEventStream(r io.Reader) error {
	sc := bufio.NewScanner(r)
	// CDP payloads (console args, network headers) can exceed the 64K
	// default line cap; allow up to 16 MiB per frame.
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var ev desktopEvent
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			continue
		}
		if ev.SessionID == "" || ev.TabID == "" || ev.Method == "" {
			continue
		}
		params := ev.Params
		if params == nil {
			params = map[string]any{}
		}
		d.capture.ingest(capKey(ev.SessionID, ev.TabID), ev.Method, params)
	}
	return sc.Err()
}

// captureCallerFor binds the capture ops to the shell /cdp bridge for one
// tab. The bridge targets the named shell tab directly (tabId), so no
// select-first dance is needed here.
func (d *Desktop) captureCallerFor(sessionID, shellTabID string) captureCaller {
	return captureCaller{
		call: func(ctx context.Context, _ string, method string, params map[string]any) (map[string]any, error) {
			return d.cdpTab(ctx, sessionID, shellTabID, method, params)
		},
		trigger: func(ctx context.Context, url, filename string) error {
			expr := "(function(){var a=document.createElement('a');a.href=" + jsStr(url) +
				";a.download=" + jsStr(filename) + ";document.body.appendChild(a);a.click();a.remove();return true;})()"
			_, err := d.cdpTab(ctx, sessionID, shellTabID, "Runtime.evaluate", map[string]any{
				"expression": expr, "returnByValue": true, "awaitPromise": true,
			})
			return err
		},
	}
}

// readTextDesktop implements the extension's read_text contract over the
// /cdp bridge: offset/maxChars slicing of the page's innerText.
func (d *Desktop) readTextDesktop(ctx context.Context, sessionID, shellTabID string, args map[string]any) (map[string]any, error) {
	data, err := d.evalJSONTab(ctx, sessionID, shellTabID, `(function(){var t=document.body?document.body.innerText:'';return {url:location.href,title:document.title,text:t};})()`)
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
		"truncated": truncated, "pane": true, "desktop": true,
	}
	if truncated {
		out["nextOffset"] = end
	}
	return out, nil
}

// NormalizeControlURL accepts only a loopback http:// control URL with a
// port, the shape `ogcode app` registers. Anything else is refused so a
// remote address can never become the agent's browser bridge.
func NormalizeControlURL(raw string) (string, error) {
	raw = strings.TrimSpace(strings.TrimRight(raw, "/"))
	if raw == "" {
		return "", errors.New("panebrowser: desktop control URL is empty")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Host == "" {
		return "", fmt.Errorf("panebrowser: desktop control URL %q must be an http:// loopback address", raw)
	}
	host := u.Hostname()
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return "", fmt.Errorf("panebrowser: desktop control URL %q is not a loopback address", raw)
	}
	if u.Port() == "" {
		return "", fmt.Errorf("panebrowser: desktop control URL %q has no port", raw)
	}
	return "http://" + u.Host, nil
}

// desktopState is the shell's BrowserState wire shape.
type desktopState struct {
	SessionID string     `json:"sessionId"`
	Tabs      []TabState `json:"tabs"`
	Active    string     `json:"activeTab"`
	URL       string     `json:"url"`
	Title     string     `json:"title"`
	Loading   bool       `json:"loading"`
	Error     string     `json:"error"`
}

func (st desktopState) paneState() PaneState {
	tabs := st.Tabs
	if tabs == nil {
		tabs = []TabState{}
	}
	return PaneState{Tabs: tabs, Active: st.Active, URL: st.URL, Title: st.Title}
}

func (d *Desktop) do(ctx context.Context, method, path string, in any, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.controlURL+path, body)
	if err != nil {
		return fmt.Errorf("panebrowser: desktop control request: %w", err)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("panebrowser: desktop control bridge unreachable: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("panebrowser: read desktop control reply: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = strings.TrimSpace(string(data))
		}
		if e.Error == "" {
			e.Error = resp.Status
		}
		return fmt.Errorf("panebrowser: desktop shell: %s", e.Error)
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("panebrowser: decode desktop control reply: %w", err)
		}
	}
	return nil
}

// stateFor reads the shell's tab strip for sessionID without creating tabs;
// an empty sessionID asks the shell for its active (or first) view and the
// reply names the session that view belongs to.
func (d *Desktop) stateFor(ctx context.Context, sessionID string) (desktopState, error) {
	var st desktopState
	path := "/state"
	if sessionID != "" {
		path += "?session=" + url.QueryEscape(sessionID)
	}
	if err := d.do(ctx, http.MethodGet, path, nil, &st); err != nil {
		return desktopState{}, err
	}
	if st.Error != "" && len(st.Tabs) == 0 {
		return st, errors.New("panebrowser: desktop shell: " + st.Error)
	}
	return st, nil
}

// State reads the shell's tab strip for sessionID without creating tabs.
func (d *Desktop) State(ctx context.Context, sessionID string) (PaneState, error) {
	st, err := d.stateFor(ctx, sessionID)
	if err != nil {
		return st.paneState(), err
	}
	return st.paneState(), nil
}

// Ensure makes sure sessionID has at least one tab in the shell and returns
// the resulting state.
func (d *Desktop) Ensure(ctx context.Context, sessionID string) (PaneState, error) {
	var st desktopState
	if err := d.do(ctx, http.MethodPost, "/ensure", map[string]any{"sessionId": sessionID}, &st); err != nil {
		return PaneState{}, err
	}
	return st.paneState(), nil
}

// tabAction posts one tab-strip operation to the shell.
func (d *Desktop) tabAction(ctx context.Context, sessionID, action, tabID, pageURL string) (PaneState, error) {
	in := map[string]any{"sessionId": sessionID, "action": action}
	if tabID != "" {
		in["tabId"] = tabID
	}
	if pageURL != "" {
		in["url"] = pageURL
	}
	var st desktopState
	if err := d.do(ctx, http.MethodPost, "/tab", in, &st); err != nil {
		return PaneState{}, err
	}
	return st.paneState(), nil
}

// Drop closes every view the shell holds for sessionID (session deletion)
// and forgets the session's capture rings.
func (d *Desktop) Drop(ctx context.Context, sessionID string) error {
	_, err := d.tabAction(ctx, sessionID, "drop", "", "")
	d.capture.dropSession(sessionID + "\x00")
	return err
}

// dropSession deletes every capture ring whose key starts with prefix (one
// session's tabs). It takes the capture mutex so it can run while the /events
// consumer is folding events in (ingest): ranging the maps unlocked was a
// concurrent map iteration + write crash.
func (c *paneCapture) dropSession(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.net {
		if strings.HasPrefix(k, prefix) {
			delete(c.net, k)
		}
	}
	for k := range c.console {
		if strings.HasPrefix(k, prefix) {
			delete(c.console, k)
		}
	}
	for k := range c.dialogs {
		if strings.HasPrefix(k, prefix) {
			delete(c.dialogs, k)
		}
	}
}

// cdpTab runs one CDP command against one shell tab: the shell tab id
// travels as tabId on the wire (an unknown id is a 404), so the command
// reaches the named view whatever the active tab is. An older shell that
// ignores tabId still answers for the active tab, which Dispatch selects
// first.
func (d *Desktop) cdpTab(ctx context.Context, sessionID, shellTabID, method string, params map[string]any) (map[string]any, error) {
	if params == nil {
		params = map[string]any{}
	}
	var out struct {
		Result map[string]any `json:"result"`
	}
	in := map[string]any{"sessionId": sessionID, "method": method, "params": params}
	if shellTabID != "" {
		in["tabId"] = shellTabID
	}
	if err := d.do(ctx, http.MethodPost, "/cdp", in, &out); err != nil {
		return nil, err
	}
	if out.Result == nil {
		return map[string]any{}, nil
	}
	return out.Result, nil
}

// evalJSONTab is evalJSON against one shell tab.
func (d *Desktop) evalJSONTab(ctx context.Context, sessionID, shellTabID, expr string) (map[string]any, error) {
	res, err := d.cdpTab(ctx, sessionID, shellTabID, "Runtime.evaluate", map[string]any{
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

func (d *Desktop) evaluate(ctx context.Context, sessionID, shellTabID, expr string, awaitP bool) (map[string]any, error) {
	res, err := d.cdpTab(ctx, sessionID, shellTabID, "Runtime.evaluate", map[string]any{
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
		} else if desc, _ := result["description"].(string); desc != "" {
			out["value"] = desc
		}
	}
	return out, nil
}

// desktopDriver binds the shared paneops to the shell bridge for one
// session+tab. Commands carry the shell tab id (tabId on the /cdp wire);
// Dispatch also selects the named tab first, so even an older shell that
// ignores tabId acts on the right view. dialogOpen reads the capture
// rings fed by the shell's /events stream.
type desktopDriver struct {
	d          *Desktop
	sessionID  string
	shellTabID string
}

func (drv *desktopDriver) evalJSON(ctx context.Context, expr string) (map[string]any, error) {
	return drv.d.evalJSONTab(ctx, drv.sessionID, drv.shellTabID, expr)
}

func (drv *desktopDriver) evalResult(ctx context.Context, expr string, returnByValue bool) (map[string]any, error) {
	return drv.d.cdpTab(ctx, drv.sessionID, drv.shellTabID, "Runtime.evaluate", map[string]any{
		"expression": expr, "returnByValue": returnByValue, "awaitPromise": true,
	})
}

func (drv *desktopDriver) call(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	return drv.d.cdpTab(ctx, drv.sessionID, drv.shellTabID, method, params)
}

func (drv *desktopDriver) scale() float64 { return paneHumanScale() }

func (drv *desktopDriver) tabIDs(ctx context.Context) []int64 {
	st, err := drv.d.State(ctx, drv.sessionID)
	if err != nil {
		return nil
	}
	ids := drv.d.agentIDsForSession(drv.sessionID, st)
	out := make([]int64, 0, len(st.Tabs))
	for _, t := range st.Tabs {
		if id, ok := ids[t.ID]; ok {
			out = append(out, id)
		}
	}
	return out
}

func (drv *desktopDriver) surface() map[string]any {
	return map[string]any{"pane": true, "desktop": true}
}

// driverFor binds the paneops driver for one session tab.
func (d *Desktop) driverFor(sessionID, shellTabID string) *desktopDriver {
	return &desktopDriver{d: d, sessionID: sessionID, shellTabID: shellTabID}
}

// dialogOpen reports a modal JS dialog from the capture rings, fed by
// the shell's /events stream (Page.javascriptDialogOpening).
func (drv *desktopDriver) dialogOpen(string) bool {
	return drv.d.capture.hasDialog(capKey(drv.sessionID, drv.shellTabID))
}

// keyParams turns a panel-style key event (from keyEventForTool) into the
// Input.dispatchKeyEvent parameters the headless pane's dispatchKey sends.
func keyParams(ev map[string]any) map[string]any {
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
		params["text"] = text
	}
	return params
}

// Status reports the desktop browser as one granted tab per shell tab
// while the shell's control bridge answers for sessionID. An empty sessionID
// answers from the shell's active (or first) view, and a shell that stops
// answering reports the disconnected state.
func (d *Desktop) Status(ctx context.Context, sessionID string) browser.Status {
	if !d.Alive() {
		return browser.Status{State: browser.StateNoExtension}
	}
	st, err := d.stateFor(ctx, sessionID)
	if err != nil && len(st.Tabs) == 0 {
		return browser.Status{State: browser.StateNoExtension}
	}
	sid := st.SessionID
	if sid == "" {
		sid = sessionID
	}
	ids := d.agentIDsForSession(sid, st.paneState())
	tabs := make([]browser.TabInfo, 0, len(st.Tabs))
	for _, t := range st.Tabs {
		tabs = append(tabs, browser.TabInfo{
			ID: ids[t.ID], URL: t.URL, Title: t.Title, Granted: true,
			Browser: "chromium", BrowserID: "desktop",
		})
	}
	if len(tabs) == 0 {
		tabs = []browser.TabInfo{{
			ID: PaneTabID, URL: st.URL, Title: st.Title, Granted: true,
			Browser: "chromium", BrowserID: "desktop",
		}}
	}
	return browser.Status{
		Connected: true,
		Greeted:   true,
		State:     browser.StateReady,
		Version:   "desktop app",
		Tabs:      tabs,
		Browsers: []browser.BrowserInfo{{
			Browser: "chromium", BrowserID: "desktop", Version: "ogcode desktop app",
			Tabs: len(tabs), Granted: len(tabs), Connected: true,
		}},
	}
}

// Dispatch implements browser.Dispatcher for one session's desktop browser.
// The op set and result shapes match the headless Pane.Dispatch; the commands
// travel through the shell's /cdp bridge instead of a local CDP socket.
func (d *Desktop) Dispatch(ctx context.Context, sessionID, op string, tab *int64, args map[string]any) (map[string]any, error) {
	if tab != nil && *tab >= 0 {
		return nil, fmt.Errorf("panebrowser: tab %d is not the built-in pane", *tab)
	}
	d.ensureEvents()
	if _, err := d.Ensure(ctx, sessionID); err != nil {
		return nil, err
	}
	wantID := PaneTabID
	if tab != nil {
		wantID = *tab
	}
	wantShell, _, err := d.shellTabForAgentID(sessionID, wantID)
	if err != nil {
		return nil, err
	}
	// A modal JS dialog blocks every op on that tab except the dialog op
	// that answers it: the rule the extension lane applies (see
	// browser-extension/background.js), so the gate is lane-independent.
	if op != browser.OpDialog {
		if err := d.capture.checkDialogGate(capKey(sessionID, wantShell)); err != nil {
			return nil, err
		}
	}
	// Every /cdp command below carries wantShell as its tabId, so the op
	// reaches the tab the caller named even if the user switches views in
	// between. The select first keeps an older shell that ignores tabId
	// acting on the right view.
	wantURL := ""
	if st, err := d.State(ctx, sessionID); err == nil {
		for _, t := range st.Tabs {
			if t.ID == wantShell {
				wantURL = t.URL
			}
		}
		if st.Active != wantShell {
			if _, err := d.tabAction(ctx, sessionID, "selectTab", wantShell, ""); err != nil {
				return nil, err
			}
		}
	}
	switch op {
	case browser.OpNavigate:
		pageURL, _ := args["url"].(string)
		if pageURL == "" {
			return nil, errors.New("panebrowser: navigate needs a url")
		}
		if nt, _ := args["newTab"].(bool); nt {
			if _, err := d.tabAction(ctx, sessionID, "newTab", "", pageURL); err != nil {
				return nil, err
			}
		} else {
			res, err := d.cdpTab(ctx, sessionID, wantShell, "Page.navigate", map[string]any{"url": pageURL})
			if err != nil {
				return nil, err
			}
			if e, _ := res["errorText"].(string); e != "" {
				return nil, fmt.Errorf("panebrowser: navigate %s: %s", pageURL, e)
			}
		}
		if d.onURL != nil {
			d.onURL(sessionID, pageURL)
		}
		st, _ := d.State(ctx, sessionID)
		ids := d.agentIDsForSession(sessionID, st)
		newTabID := int64(PaneTabID)
		if id, ok := ids[st.Active]; ok {
			newTabID = id
		}
		return map[string]any{"url": pageURL, "tab": newTabID, "pane": true, "desktop": true}, nil
	case browser.OpScreenshot:
		res, err := d.cdpTab(ctx, sessionID, wantShell, "Page.captureScreenshot", map[string]any{
			"format": "jpeg", "quality": 80, "captureBeyondViewport": false,
		})
		if err != nil {
			return nil, err
		}
		data64, _ := res["data"].(string)
		if data64 == "" {
			return nil, errors.New("panebrowser: captureScreenshot returned no data")
		}
		st, _ := d.State(ctx, sessionID)
		return map[string]any{
			"format": "image/jpeg", "base64": data64,
			"url": st.URL, "title": st.Title, "pane": true, "desktop": true,
		}, nil
	case browser.OpContent, browser.OpReadText:
		return d.readTextDesktop(ctx, sessionID, wantShell, args)
	case browser.OpEvaluate:
		expr, _ := args["expression"].(string)
		awaitP, _ := args["awaitPromise"].(bool)
		return d.evaluate(ctx, sessionID, wantShell, expr, awaitP)
	case browser.OpSnapshot:
		return paneSnapshotOp(ctx, d.driverFor(sessionID, wantShell), d.ops, capKey(sessionID, wantShell), wantID, args)
	case browser.OpClick:
		return paneClickOp(ctx, d.driverFor(sessionID, wantShell), d.ops, capKey(sessionID, wantShell), wantID, args)
	case browser.OpRect:
		return paneRectOp(ctx, d.driverFor(sessionID, wantShell), d.ops, capKey(sessionID, wantShell), wantID, args)
	case browser.OpHover:
		return paneHoverOp(ctx, d.driverFor(sessionID, wantShell), d.ops, capKey(sessionID, wantShell), wantID, args)
	case browser.OpDrag:
		return paneDragOp(ctx, d.driverFor(sessionID, wantShell), d.ops, capKey(sessionID, wantShell), wantID, args)
	case browser.OpType:
		return paneTypeOp(ctx, d.driverFor(sessionID, wantShell), d.ops, capKey(sessionID, wantShell), wantID, args)
	case browser.OpSelect:
		return paneSelectOp(ctx, d.driverFor(sessionID, wantShell), d.ops, capKey(sessionID, wantShell), wantID, args)
	case browser.OpUpload:
		return paneUploadOp(ctx, d.driverFor(sessionID, wantShell), d.ops, capKey(sessionID, wantShell), wantID, args)
	case browser.OpWait:
		return paneWaitOp(ctx, d.driverFor(sessionID, wantShell), wantID, args)
	case browser.OpKey:
		return paneKeyOp(ctx, d.driverFor(sessionID, wantShell), wantID, args)
	case browser.OpDialog:
		return d.capture.dialogOp(ctx, d.captureCallerFor(sessionID, wantShell), capKey(sessionID, wantShell), wantID, args)
	case browser.OpNetwork:
		return d.capture.networkOp(ctx, d.captureCallerFor(sessionID, wantShell), capKey(sessionID, wantShell), wantID, args)
	case browser.OpConsole:
		return d.capture.consoleOp(capKey(sessionID, wantShell), wantID, args)
	case browser.OpDownload:
		return d.capture.downloadOp(ctx, d.captureCallerFor(sessionID, wantShell), capKey(sessionID, wantShell), wantID, args)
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
		// Nudge the pointer first so the wheel lands on the page, matching
		// the headless pane's scroll behaviour.
		_, _ = d.cdpTab(ctx, sessionID, wantShell, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved", "x": 10.0, "y": 10.0,
		})
		if _, err := d.cdpTab(ctx, sessionID, wantShell, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseWheel", "x": 0.0, "y": 0.0, "deltaX": 0.0, "deltaY": dy,
		}); err != nil {
			return nil, err
		}
		return map[string]any{"scrolled": dir, "pane": true, "desktop": true}, nil
	case browser.OpTab:
		action, _ := args["action"].(string)
		switch action {
		case "reload":
			_, err := d.cdpTab(ctx, sessionID, wantShell, "Page.reload", map[string]any{"ignoreCache": false})
			return map[string]any{"reloaded": true, "pane": true, "desktop": true}, err
		case "back", "forward":
			delta := -1
			if action == "forward" {
				delta = 1
			}
			res, err := d.evalJSONTab(ctx, sessionID, wantShell, fmt.Sprintf(`(function(){history.go(%d);return {url:location.href};})()`, delta))
			if err != nil {
				return nil, err
			}
			return res, nil
		case "newTab":
			pageURL, _ := args["url"].(string)
			st, err := d.tabAction(ctx, sessionID, "newTab", "", pageURL)
			if err != nil {
				return nil, err
			}
			ids := d.agentIDsForSession(sessionID, st)
			newID := int64(PaneTabID)
			if id, ok := ids[st.Active]; ok {
				newID = id
			}
			return map[string]any{"tab": newID, "url": st.URL, "pane": true, "desktop": true}, nil
		case "close":
			if _, err := d.tabAction(ctx, sessionID, "closeTab", wantShell, ""); err != nil {
				return nil, err
			}
			return map[string]any{"closed": wantID, "pane": true, "desktop": true}, nil
		case "select":
			if _, err := d.tabAction(ctx, sessionID, "selectTab", wantShell, ""); err != nil {
				return nil, err
			}
			return map[string]any{"tab": wantID, "url": wantURL, "pane": true, "desktop": true}, nil
		default:
			return nil, fmt.Errorf("panebrowser: tab action %q is not supported (use close, reload, back, forward, newTab or select)", action)
		}
	default:
		return nil, fmt.Errorf("panebrowser: op %q is not supported on the desktop panel (supported: navigate, snapshot, content, evaluate, key, scroll, screenshot, click, type, hover, drag, select, upload, wait, dialog, network, console, download, tab close/reload/back/forward/newTab/select)", op)
	}
}
