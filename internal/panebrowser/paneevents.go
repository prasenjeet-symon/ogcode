// Pane capture: the dialog / network / console / download ops, shared by
// the headless pane and the desktop panel lane.
//
// The headless Pane rides a live flatten-mode CDP socket, so unsolicited
// events reach handleEvent and feed bounded rings here — the same shapes the
// ogweb extension's captureEvent produces (params.request.url, millisecond
// Runtime/Log timestamps, wall-clock startedAt). The pane enables
// Page/Runtime/Network/Log on every tab attach (attachTarget), so capture is
// simply on; there is no side-panel toggle to refuse on. The desktop lane
// gets the same events forwarded by the shell over GET /events
// (desktop/main.js) into the same rings, keyed by session+shell tab
// (see desktop.go). Ops run over captureCaller, bound per lane.
//
// Downloads use the browser-level session this socket already is:
// Browser.setDownloadBehavior + Page.downloadProgress events give the landed
// path without a picker. The dangerous-file interstitial is reported, never
// auto-accepted (the extension's rule, kept).
package panebrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const paneCaptureMax = 300

type paneNetEntry struct {
	ID         string
	URL        string
	Method     string
	Type       string
	StartedAt  string
	Status     float64
	StatusText string
	MimeType   string
	ResourceSz float64
	EncodedSz  float64
	DurationMs float64
	FromCache  bool
	Failed     string
	t0         float64
	hasT0      bool
	hasStatus  bool
	hasResSz   bool
	hasEncSz   bool
	hasDur     bool
	hasFromC   bool
}

func (e *paneNetEntry) out() map[string]any {
	m := map[string]any{"id": e.ID}
	if e.URL != "" {
		m["url"] = e.URL
	}
	if e.Method != "" {
		m["method"] = e.Method
	}
	if e.Type != "" {
		m["type"] = e.Type
	}
	if e.StartedAt != "" {
		m["startedAt"] = e.StartedAt
	}
	if e.hasStatus {
		m["status"] = e.Status
	}
	if e.StatusText != "" {
		m["statusText"] = e.StatusText
	}
	if e.MimeType != "" {
		m["mimeType"] = e.MimeType
	}
	if e.hasResSz {
		m["resourceSize"] = e.ResourceSz
	}
	if e.hasEncSz {
		m["encodedSize"] = e.EncodedSz
	}
	if e.hasDur {
		m["durationMs"] = e.DurationMs
	}
	if e.hasFromC {
		m["fromCache"] = e.FromCache
	}
	if e.Failed != "" {
		m["failed"] = e.Failed
	}
	return m
}

type paneConsoleEntry struct {
	At     string
	Level  string
	Source string
	Text   string
	URL    string
	Line   float64
}

func (e paneConsoleEntry) out() map[string]any {
	m := map[string]any{"at": e.At, "level": e.Level, "source": e.Source, "text": e.Text}
	if e.URL != "" {
		m["url"] = e.URL
	}
	m["line"] = e.Line
	return m
}

type paneDialog struct {
	Type    string
	Message string
}

type paneDownload struct {
	GUID          string
	URL           string
	Suggested     string
	TotalBytes    float64
	ReceivedBytes float64
	State         string // inProgress | completed | canceled
}

type paneCapture struct {
	mu        sync.Mutex
	net       map[string][]*paneNetEntry // targetID -> ring
	console   map[string][]paneConsoleEntry
	dialogs   map[string]*paneDialog
	downloads map[string]*paneDownload // guid -> download
	dlOrder   []string
	dlArmed   bool // one download op in flight (its wait polls its own guid)
	dlMu      sync.Mutex
	dlWaiters map[string]chan struct{} // guid -> signalled on progress
}

func newPaneCapture() *paneCapture {
	return &paneCapture{
		net:       map[string][]*paneNetEntry{},
		console:   map[string][]paneConsoleEntry{},
		dialogs:   map[string]*paneDialog{},
		downloads: map[string]*paneDownload{},
		dlWaiters: map[string]chan struct{}{},
	}
}

func (c *paneCapture) dropTab(targetID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.net, targetID)
	delete(c.console, targetID)
	delete(c.dialogs, targetID)
}

// ---- event ingestion (called from Pane.handleEvent) -----------------------

// captureCaller is the small CDP surface the capture ops need, bound per
// lane: the headless pane wraps its flattened-session socket, the desktop
// lane wraps the shell /cdp bridge (session argument ignored there).
// trigger fires the synthetic-anchor download in the page; the desktop
// lane's shell auto-saves via will-download instead of a browser-level
// Browser.setDownloadBehavior, which a page debugger session refuses.
type captureCaller struct {
	call    func(ctx context.Context, sessionID, method string, params map[string]any) (map[string]any, error)
	trigger func(ctx context.Context, url, filename string) error
}

// captureEvent resolves the flattened session to its tab and folds the event
// into that tab's rings.
func (p *Pane) captureEvent(method string, params map[string]any, sessionID string) {
	if p.capture == nil {
		return
	}
	p.mu.Lock()
	t := p.tabBySessionLocked(sessionID)
	targetID := ""
	if t != nil {
		targetID = t.targetID
	}
	p.mu.Unlock()
	if targetID == "" {
		return
	}
	p.capture.ingest(targetID, method, params)
}

// ingest folds one unsolicited CDP event into targetID's rings. The desktop
// lane calls it directly with its session+shell-tab key.
func (c *paneCapture) ingest(targetID, method string, params map[string]any) {
	switch method {
	case "Page.javascriptDialogOpening":
		typ, _ := params["type"].(string)
		msg, _ := params["message"].(string)
		c.mu.Lock()
		c.dialogs[targetID] = &paneDialog{Type: typ, Message: msg}
		c.mu.Unlock()
	case "Page.javascriptDialogClosed":
		c.mu.Lock()
		delete(c.dialogs, targetID)
		c.mu.Unlock()
	case "Network.requestWillBeSent", "Network.responseReceived", "Network.loadingFinished", "Network.loadingFailed":
		c.netEvent(targetID, method, params)
	case "Runtime.consoleAPICalled", "Runtime.exceptionThrown", "Log.entryAdded":
		if e, ok := paneConsoleFromEvent(method, params); ok {
			c.pushConsole(targetID, e)
		}
	case "Page.downloadWillBegin":
		guid, _ := params["guid"].(string)
		url, _ := params["url"].(string)
		name, _ := params["suggestedFilename"].(string)
		c.mu.Lock()
		c.downloads[guid] = &paneDownload{GUID: guid, URL: url, Suggested: name, State: "inProgress"}
		c.dlOrder = append(c.dlOrder, guid)
		for len(c.dlOrder) > 50 {
			old := c.dlOrder[0]
			c.dlOrder = c.dlOrder[1:]
			delete(c.downloads, old)
		}
		if ch := c.dlWaiters["*"]; ch != nil {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
		c.mu.Unlock()
	case "Page.downloadProgress":
		guid, _ := params["guid"].(string)
		state, _ := params["state"].(string)
		c.mu.Lock()
		if d := c.downloads[guid]; d != nil {
			d.State = state
			d.TotalBytes = numFloat(params["totalBytes"], d.TotalBytes)
			d.ReceivedBytes = numFloat(params["receivedBytes"], d.ReceivedBytes)
		}
		if ch := c.dlWaiters[guid]; ch != nil {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
		if ch := c.dlWaiters["*"]; ch != nil {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
		c.mu.Unlock()
	}
}

func (c *paneCapture) netEntry(targetID, requestID string) *paneNetEntry {
	for i := len(c.net[targetID]) - 1; i >= 0; i-- {
		if c.net[targetID][i].ID == requestID {
			return c.net[targetID][i]
		}
	}
	return nil
}

func (c *paneCapture) netEvent(targetID, method string, params map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	requestID, _ := params["requestId"].(string)
	if method == "Network.requestWillBeSent" {
		entry := c.netEntry(targetID, requestID)
		if entry == nil {
			entry = &paneNetEntry{ID: requestID}
			ring := append(c.net[targetID], entry)
			for len(ring) > paneCaptureMax {
				ring = ring[1:]
			}
			c.net[targetID] = ring
		}
		if rr, ok := params["redirectResponse"].(map[string]any); ok {
			if v, ok := rr["status"]; ok {
				entry.Status = numFloat(v, 0)
				entry.hasStatus = true
			}
			if s, ok := rr["statusText"].(string); ok {
				entry.StatusText = s
			}
			if s, ok := rr["mimeType"].(string); ok {
				entry.MimeType = s
			}
		}
		req, _ := params["request"].(map[string]any)
		url := ""
		if req != nil {
			url, _ = req["url"].(string)
		}
		if url == "" {
			url, _ = params["url"].(string)
		}
		if len(url) > 500 {
			url = url[:500]
		}
		entry.URL = url
		if req != nil {
			entry.Method, _ = req["method"].(string)
		}
		entry.Type, _ = params["type"].(string)
		entry.StartedAt = time.Now().UTC().Format(time.RFC3339)
		entry.t0 = numFloat(params["timestamp"], 0)
		entry.hasT0 = params["timestamp"] != nil
		return
	}
	entry := c.netEntry(targetID, requestID)
	if entry == nil {
		return
	}
	if method == "Network.responseReceived" {
		r, _ := params["response"].(map[string]any)
		if r != nil {
			if v, ok := r["status"]; ok {
				entry.Status = numFloat(v, 0)
				entry.hasStatus = true
			}
			if s, ok := r["statusText"].(string); ok {
				entry.StatusText = s
			}
			if s, ok := r["mimeType"].(string); ok {
				entry.MimeType = s
			}
			if v, ok := r["encodedDataLength"]; ok {
				entry.ResourceSz = numFloat(v, 0)
				entry.hasResSz = true
			}
			if v, ok := r["fromDiskCache"]; ok {
				entry.FromCache = truthy(v)
				entry.hasFromC = true
			}
		}
		return
	}
	if entry.hasT0 {
		entry.DurationMs = math.Max(0, math.Round((numFloat(params["timestamp"], 0)-entry.t0)*1000))
		entry.hasDur = true
	}
	if method == "Network.loadingFinished" {
		if v, ok := params["encodedDataLength"]; ok {
			entry.EncodedSz = numFloat(v, 0)
			entry.hasEncSz = true
		}
		return
	}
	errText, _ := params["errorText"].(string)
	entry.Failed = errText
	if truthy(params["canceled"]) {
		entry.Failed += " (canceled)"
	}
}

func (c *paneCapture) pushConsole(targetID string, e paneConsoleEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ring := append(c.console[targetID], e)
	for len(ring) > paneCaptureMax {
		ring = ring[1:]
	}
	c.console[targetID] = ring
}

func paneCDPIso(ts float64, present bool) string {
	var ms int64
	if present {
		ms = int64(math.Round(ts))
	} else {
		ms = time.Now().UnixMilli()
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

func capRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func dbgValueText(v any) string {
	switch t := v.(type) {
	case nil:
		return "<nil>"
	case string:
		return t
	case float64:
		return fmt.Sprint(t)
	case bool:
		if t {
			return "true"
		}
		return "false"
	case map[string]any:
		if s, ok := t["value"]; ok {
			switch s.(type) {
			case string, float64, bool:
				return fmt.Sprint(s)
			}
		}
		if s, ok := t["description"].(string); ok && s != "" {
			return s
		}
		if prev, ok := t["preview"].(map[string]any); ok {
			if props, ok := prev["objectProperties"].([]any); ok {
				parts := []string{}
				for _, p := range props {
					pm, _ := p.(map[string]any)
					name, _ := pm["name"].(string)
					val := fmt.Sprint(pm["value"])
					parts = append(parts, name+": "+val)
				}
				return strings.Join(parts, ", ")
			}
		}
		b, _ := json.Marshal(t)
		return string(b)
	default:
		return fmt.Sprint(t)
	}
}

func dbgArgsText(args any) string {
	list, _ := args.([]any)
	parts := make([]string, 0, len(list))
	for _, a := range list {
		parts = append(parts, dbgValueText(a))
	}
	return strings.Join(parts, " ")
}

func paneConsoleFromEvent(method string, params map[string]any) (paneConsoleEntry, bool) {
	switch method {
	case "Runtime.consoleAPICalled":
		_, hasTS := params["timestamp"]
		e := paneConsoleEntry{
			At:     paneCDPIso(numFloat(params["timestamp"], 0), hasTS),
			Level:  mustStr(params["type"]),
			Source: "console",
			Text:   capRunes(dbgArgsText(params["args"]), 2000),
		}
		if st, ok := params["stackTrace"].(map[string]any); ok {
			if frames, ok := st["callFrames"].([]any); ok && len(frames) > 0 {
				if cf, ok := frames[0].(map[string]any); ok {
					e.URL, _ = cf["url"].(string)
					e.Line = numFloat(cf["lineNumber"], 0)
				}
			}
		}
		return e, true
	case "Runtime.exceptionThrown":
		d, _ := params["exceptionDetails"].(map[string]any)
		text := ""
		if ex, ok := d["exception"].(map[string]any); ok {
			text, _ = ex["description"].(string)
		}
		if text == "" {
			text, _ = d["text"].(string)
		}
		e := paneConsoleEntry{
			At:     paneCDPIso(numFloat(params["timestamp"], 0), params["timestamp"] != nil),
			Level:  "error",
			Source: "exception",
			Text:   capRunes(text, 2000),
		}
		if u, ok := d["url"].(string); ok {
			e.URL = u
		}
		e.Line = numFloat(d["lineNumber"], 0)
		if st, ok := d["stackTrace"].(map[string]any); ok && e.URL == "" {
			if frames, ok := st["callFrames"].([]any); ok && len(frames) > 0 {
				if cf, ok := frames[0].(map[string]any); ok {
					e.URL, _ = cf["url"].(string)
					if e.Line == 0 {
						e.Line = numFloat(cf["lineNumber"], 0)
					}
				}
			}
		}
		return e, true
	case "Log.entryAdded":
		le, _ := params["entry"].(map[string]any)
		src, _ := le["source"].(string)
		txt, _ := le["text"].(string)
		e := paneConsoleEntry{
			At:     time.Now().UTC().Format(time.RFC3339),
			Level:  mustStr(le["level"]),
			Source: "browser-log",
			Text:   capRunes(src+": "+txt, 2000),
		}
		e.URL, _ = le["url"].(string)
		e.Line = numFloat(le["lineNumber"], 0)
		return e, true
	}
	return paneConsoleEntry{}, false
}

// ---- ops ------------------------------------------------------------------

func (c *paneCapture) hasDialog(targetID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.dialogs[targetID]
	return ok
}

func (c *paneCapture) checkDialogGate(targetID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := c.dialogs[targetID]; d != nil {
		return fmt.Errorf("page dialog open (%s): %s; call the dialog op to accept or dismiss it", d.Type, d.Message)
	}
	return nil
}

func (c *paneCapture) dialogOp(ctx context.Context, caller captureCaller, targetID string, tabID int64, args map[string]any) (map[string]any, error) {
	accept := true
	if v, ok := args["accept"]; ok && v != nil {
		accept = truthy(v)
	}
	params := map[string]any{"accept": accept}
	if accept {
		if pt, ok := args["promptText"].(string); ok {
			params["promptText"] = pt
		}
	}
	if _, err := caller.call(ctx, "", "Page.handleJavaScriptDialog", params); err != nil {
		return nil, err
	}
	c.mu.Lock()
	delete(c.dialogs, targetID)
	c.mu.Unlock()
	return map[string]any{"tabId": tabID, "tab": tabID, "handled": true, "accepted": accept, "pane": true}, nil
}

func boundedMaxPane(raw any) int {
	n := 100
	if raw != nil {
		n = int(math.Round(numFloat(raw, 100)))
	}
	if n < 1 {
		n = 1
	}
	if n > 300 {
		n = 300
	}
	return n
}

func (c *paneCapture) networkOp(ctx context.Context, caller captureCaller, targetID string, tabID int64, args map[string]any) (map[string]any, error) {
	c.mu.Lock()
	core := targetID
	if truthy(args["clear"]) {
		c.net[core] = nil
		c.mu.Unlock()
		return map[string]any{"tabId": tabID, "tab": tabID, "cleared": true, "pane": true}, nil
	}
	max := boundedMaxPane(args["max"])
	filter := ""
	if u, ok := args["url"].(string); ok {
		filter = strings.ToLower(u)
	}
	// ingest mutates entries in place on the CDP reader goroutine, so every
	// field read — including the requestId entry — is turned into its panel
	// map while c.mu is held; no entry pointer escapes the lock.
	rid, _ := args["requestId"].(string)
	var entryOut map[string]any
	entryID := ""
	var ringOut []map[string]any
	if rid != "" {
		if e := c.netEntry(core, rid); e != nil {
			entryID = e.ID
			entryOut = e.out()
		}
	} else {
		for _, e := range c.net[core] {
			if filter != "" && !strings.Contains(strings.ToLower(e.URL), filter) {
				continue
			}
			ringOut = append(ringOut, e.out())
		}
	}
	c.mu.Unlock()
	if entryOut != nil {
		res, err := caller.call(ctx, "", "Network.getResponseBody", map[string]any{"requestId": entryID})
		if err != nil {
			return nil, err
		}
		body, _ := res["body"].(string)
		trunc := len([]rune(body)) > 65536
		if trunc {
			body = capRunes(body, 65536)
		}
		return map[string]any{
			"tabId": tabID, "tab": tabID, "watching": true, "entry": entryOut,
			"body": body, "base64Encoded": truthy(res["base64Encoded"]),
			"bodyTruncated": trunc, "pane": true,
		}, nil
	}
	if rid != "" {
		return nil, fmt.Errorf("no captured request %s in tab %d — capture may not have been running", rid, tabID)
	}
	entries := make([]any, 0, len(ringOut))
	for _, m := range ringOut {
		entries = append(entries, m)
	}
	if len(entries) > max {
		entries = entries[len(entries)-max:]
	}
	return map[string]any{"tabId": tabID, "tab": tabID, "watching": true, "entries": entries, "pane": true}, nil
}

func (c *paneCapture) consoleOp(targetID string, tabID int64, args map[string]any) (map[string]any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if truthy(args["clear"]) {
		c.console[targetID] = nil
		return map[string]any{"tabId": tabID, "tab": tabID, "cleared": true, "pane": true}, nil
	}
	max := boundedMaxPane(args["max"])
	level, _ := args["level"].(string)
	source, _ := args["source"].(string)
	entries := []any{}
	for _, e := range c.console[targetID] {
		if level != "" && e.Level != level {
			continue
		}
		if source != "" && e.Source != source {
			continue
		}
		entries = append(entries, e.out())
	}
	if len(entries) > max {
		entries = entries[len(entries)-max:]
	}
	return map[string]any{"tabId": tabID, "tab": tabID, "watching": true, "entries": entries, "pane": true}, nil
}

var errPaneDownloadBusy = errors.New("panebrowser: another download is already in flight on this pane")

func validDownloadFilename(p string) bool {
	if p == "" {
		return false
	}
	if p[0] == '/' || p[0] == '\\' {
		return false
	}
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) {
		return false
	}
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return false
		}
	}
	return true
}

func (c *paneCapture) downloadOp(ctx context.Context, caller captureCaller, targetID string, tabID int64, args map[string]any) (map[string]any, error) {
	if truthy(args["clear"]) {
		c.mu.Lock()
		c.downloads = map[string]*paneDownload{}
		c.dlOrder = nil
		c.mu.Unlock()
		return map[string]any{"cleared": true, "pane": true}, nil
	}
	url, _ := args["url"].(string)
	url = strings.TrimSpace(url)
	if url == "" || !(strings.HasPrefix(strings.ToLower(url), "https:") || strings.HasPrefix(strings.ToLower(url), "http:") || strings.HasPrefix(strings.ToLower(url), "data:")) {
		return nil, errors.New("download requires url (http(s) or data:)")
	}
	filename, _ := args["filename"].(string)
	if filename != "" && !validDownloadFilename(filename) {
		return nil, fmt.Errorf("download filename must be relative to the Downloads directory (no leading /, drive letter, or .. segment): %s", jsStr(filename))
	}
	waitMs := 30000
	if v, ok := args["waitMs"]; ok && v != nil {
		waitMs = int(math.Round(numFloat(v, 30000)))
	}
	if waitMs < 0 {
		waitMs = 0
	}
	if waitMs > 120000 {
		waitMs = 120000
	}
	waitFor, _ := args["waitFor"].(string)
	if waitFor != "started" {
		waitFor = "complete"
	}
	c.dlMu.Lock()
	if c.dlArmed {
		c.dlMu.Unlock()
		return nil, errPaneDownloadBusy
	}
	c.dlArmed = true
	c.dlMu.Unlock()
	defer func() {
		c.dlMu.Lock()
		c.dlArmed = false
		c.dlMu.Unlock()
	}()

	home, _ := os.UserHomeDir()
	dlDir := filepath.Join(home, "Downloads")
	_ = os.MkdirAll(dlDir, 0o755)
	// Browser-level behavior is the headless pane's picker-free path. A
	// page debugger session (desktop lane) refuses it; there the shell's
	// will-download handler auto-saves into the same directory, so a
	// refusal here is noted, not fatal.
	behaviorNote := ""
	if _, err := caller.call(ctx, "", "Browser.setDownloadBehavior", map[string]any{
		"behavior": "allow", "downloadPath": dlDir,
	}); err != nil {
		behaviorNote = " (Browser.setDownloadBehavior refused on this lane; the shell auto-saves downloads into ~/Downloads)"
	}
	// Snapshot the guids already in the ring before the trigger: the download
	// this op starts is a guid that is new, or one whose URL is the requested
	// one. An unrelated earlier download (often already completed) must never
	// be reported as this op's result.
	c.mu.Lock()
	prior := make(map[string]bool, len(c.dlOrder))
	for _, g := range c.dlOrder {
		prior[g] = true
	}
	c.mu.Unlock()
	guidCh := make(chan struct{}, 1)
	c.mu.Lock()
	c.dlWaiters["*"] = guidCh
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.dlWaiters, "*")
		c.mu.Unlock()
	}()
	// Trigger through a synthetic anchor click in the page (Page.navigate
	// would steal the tab): headless Chrome fires downloadWillBegin and the
	// file lands in dlDir with no picker.
	if err := caller.trigger(ctx, url, filename); err != nil {
		return nil, err
	}
	start := time.Now()
	var dl *paneDownload
	deadline := start.Add(time.Duration(waitMs) * time.Millisecond)
	for {
		c.mu.Lock()
		// Newest first: accept only a download this trigger started (a guid
		// not in the pre-trigger snapshot) or one whose URL is the requested
		// one. The fields are copied out under the lock — ingest keeps
		// mutating the live entry as progress events arrive.
		for i := len(c.dlOrder) - 1; i >= 0; i-- {
			g := c.dlOrder[i]
			d := c.downloads[g]
			if d == nil {
				continue
			}
			if prior[g] && d.URL != url {
				continue
			}
			snap := *d
			dl = &snap
			break
		}
		c.mu.Unlock()
		if dl != nil {
			if waitFor == "started" && dl.State == "inProgress" {
				break
			}
			if dl.State == "completed" || dl.State == "canceled" {
				break
			}
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-guidCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	waited := time.Since(start).Milliseconds()
	notes := []string{"downloaded through the built-in pane browser into ~/Downloads (picker-free)" + behaviorNote}
	if truthy(args["interceptPageDownloads"]) {
		notes = append(notes, "interceptPageDownloads has no pane equivalent: the pane download is picker-free by construction, and a page-initiated download uses the same behavior path")
	}
	out := map[string]any{
		"tabId": tabID, "tab": tabID, "pane": true, "waitedMs": float64(waited),
		"notes": notes,
	}
	if dl == nil {
		out["state"] = "unknown"
		out["filename"] = ""
		out["url"] = url
		out["guid"] = ""
		return out, nil
	}
	name := dl.Suggested
	if filename != "" {
		name = filename
	}
	landed := filepath.Join(dlDir, name)
	// Chrome uniquifies on clash; if the suggested name itself was uniquified
	// the file on disk may carry a suffix — report the canonical landed path
	// when it exists, else the requested one.
	if _, err := os.Stat(landed); err != nil && dl.Suggested != "" {
		alt := filepath.Join(dlDir, dl.Suggested)
		if _, err2 := os.Stat(alt); err2 == nil {
			landed = alt
		}
	}
	state := dl.State
	if state == "inProgress" {
		state = "in_progress"
	}
	out["id"] = dl.GUID
	out["guid"] = dl.GUID
	out["filename"] = landed
	out["url"] = dl.URL
	out["state"] = state
	out["bytesReceived"] = dl.ReceivedBytes
	out["fileSize"] = dl.TotalBytes
	return out, nil
}

func cdpTriggerDownload(ctx context.Context, cdp *cdpClient, sid, url, filename string) error {
	// An empty download attribute lets Chrome suggest the name from
	// Content-Disposition / the URL tail; a named one pins it.
	expr := "(function(){var a=document.createElement('a');a.href=" + jsStr(url) +
		";a.download=" + jsStr(filename) + ";document.body.appendChild(a);a.click();a.remove();return true;})()"
	_, err := cdp.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"expression": expr, "returnByValue": true, "awaitPromise": true,
	})
	return err
}
