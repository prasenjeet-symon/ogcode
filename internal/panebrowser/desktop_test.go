package panebrowser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

// fakeDesktopControl is a minimal stand-in for the desktop shell's loopback
// control bridge (desktop/main.js): enough of /state, /ensure, /tab and /cdp
// to pin the Go client's wire contract without launching Electron.
type fakeDesktopControl struct {
	mu     sync.Mutex
	tabs   []TabState
	active string
	calls  []string
	// cdp records each /cdp method; cdpTabIDs records the tabId it carried.
	cdp       []string
	cdpTabIDs []string
	// mouseTypes records the type of each Input.dispatchMouseEvent.
	mouseTypes []string
	// tabActions records /tab actions in order.
	tabActions []string
	// stateQueries records the /state request URI (with or without ?session=).
	stateQueries []string
	// healthDown makes /health answer 503: a dead shell.
	healthDown bool
	// ignoreSelect makes selectTab a no-op, standing in for a shell whose
	// active view is not the tab the agent named (e.g. the user switched).
	ignoreSelect bool
	// activeSession is the session /state names when asked without ?session=.
	activeSession string
	// events, when set, is replayed on GET /events (SSE) so the Go client's
	// stream consumer can be pinned without Electron.
	events []desktopEvent
	// eventsHits counts /events connections (reconnect pin).
	eventsHits int
}

func newFakeDesktopControl(t *testing.T) (*fakeDesktopControl, *httptest.Server) {
	t.Helper()
	f := &fakeDesktopControl{}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeDesktopControl) stateLocked() desktopState {
	st := desktopState{Tabs: append([]TabState(nil), f.tabs...), Active: f.active}
	for _, t := range f.tabs {
		if t.ID == f.active {
			st.URL, st.Title = t.URL, t.Title
		}
	}
	return st
}

func (f *fakeDesktopControl) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/events" {
		f.mu.Lock()
		f.eventsHits++
		evts := append([]desktopEvent(nil), f.events...)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		for _, ev := range evts {
			data, _ := json.Marshal(ev)
			_, _ = w.Write(append([]byte("data: "), data...))
			_, _ = w.Write([]byte("\n\n"))
			if fl != nil {
				fl.Flush()
			}
		}
		// Hold the stream open until the client goes away.
		<-r.Context().Done()
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/health":
		if f.healthDown {
			http.Error(w, `{"error":"shell down"}`, http.StatusServiceUnavailable)
			return
		}
		write(map[string]any{"ok": true, "version": "45.8.2"})
	case r.Method == http.MethodGet && r.URL.Path == "/state":
		f.stateQueries = append(f.stateQueries, r.URL.RequestURI())
		st := f.stateLocked()
		if sid := r.URL.Query().Get("session"); sid != "" {
			st.SessionID = sid
		} else {
			st.SessionID = f.activeSession
		}
		write(st)
	case r.Method == http.MethodPost && r.URL.Path == "/ensure":
		if len(f.tabs) == 0 {
			f.tabs = []TabState{{ID: "tab-1", URL: "about:blank"}}
			f.active = "tab-1"
		}
		write(f.stateLocked())
	case r.Method == http.MethodPost && r.URL.Path == "/tab":
		var in struct {
			Action string `json:"action"`
			TabID  string `json:"tabId"`
			URL    string `json:"url"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.tabActions = append(f.tabActions, in.Action)
		switch in.Action {
		case "selectTab":
			if !f.ignoreSelect {
				for _, t := range f.tabs {
					if t.ID == in.TabID {
						f.active = t.ID
						break
					}
				}
			}
		case "newTab":
			id := "tab-2"
			if in.URL == "" {
				in.URL = "about:blank"
			}
			f.tabs = append(f.tabs, TabState{ID: id, URL: in.URL, Title: "New"})
			f.active = id
		case "closeTab":
			for i, t := range f.tabs {
				if t.ID == in.TabID {
					f.tabs = append(f.tabs[:i], f.tabs[i+1:]...)
					break
				}
			}
			if len(f.tabs) == 0 {
				f.tabs = []TabState{{ID: "tab-3", URL: "about:blank"}}
			}
			f.active = f.tabs[0].ID
		case "drop":
			f.tabs = nil
			f.active = ""
		}
		write(f.stateLocked())
	case r.Method == http.MethodPost && r.URL.Path == "/cdp":
		var in struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
			TabID  string         `json:"tabId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.cdp = append(f.cdp, in.Method)
		f.cdpTabIDs = append(f.cdpTabIDs, in.TabID)
		if in.Method == "Input.dispatchMouseEvent" {
			if typ, _ := in.Params["type"].(string); typ != "" {
				f.mouseTypes = append(f.mouseTypes, typ)
			}
		}
		// A current shell routes /cdp by tabId (404 on an unknown id); no
		// tabId acts on the active view.
		target := f.activeTabLocked()
		if in.TabID != "" {
			target = nil
			for i := range f.tabs {
				if f.tabs[i].ID == in.TabID {
					target = &f.tabs[i]
					break
				}
			}
			if target == nil {
				http.Error(w, `{"error":"tab not found"}`, http.StatusNotFound)
				return
			}
		}
		switch in.Method {
		case "Page.navigate":
			u, _ := in.Params["url"].(string)
			if target != nil {
				target.URL = u
				target.Title = "Navigated"
			}
			write(map[string]any{"result": map[string]any{"frameId": "f1"}})
		case "Runtime.evaluate":
			expr, _ := in.Params["expression"].(string)
			val := map[string]any{"value": "ok"}
			switch {
			case strings.Contains(expr, "document.body"):
				val = map[string]any{"url": "https://example.com/", "title": "Example", "text": "Hello page"}
			case strings.Contains(expr, "history.go"):
				val = map[string]any{"url": "https://example.com/back"}
			}
			write(map[string]any{"result": map[string]any{"result": map[string]any{"type": "object", "value": val}}})
		case "Page.captureScreenshot":
			write(map[string]any{"result": map[string]any{"data": "aGVsbG8="}})
		case "Network.getResponseBody":
			write(map[string]any{"result": map[string]any{"body": "proto-body", "base64Encoded": false}})
		case "Page.handleJavaScriptDialog":
			write(map[string]any{"result": map[string]any{}})
		default:
			write(map[string]any{"result": map[string]any{}})
		}
	default:
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
	}
}

func (f *fakeDesktopControl) activeTabLocked() *TabState {
	for i := range f.tabs {
		if f.tabs[i].ID == f.active {
			return &f.tabs[i]
		}
	}
	return nil
}

func (f *fakeDesktopControl) cdpCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cdp...)
}

func (f *fakeDesktopControl) sawCDPTabIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cdpTabIDs...)
}

func (f *fakeDesktopControl) sawMouseTypes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.mouseTypes...)
}

func (f *fakeDesktopControl) sawTabActions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.tabActions...)
}

func (f *fakeDesktopControl) sawStateQueries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.stateQueries...)
}

func TestNormalizeControlURL(t *testing.T) {
	good := map[string]string{
		"http://127.0.0.1:43111/": "http://127.0.0.1:43111",
		" http://localhost:8080":  "http://localhost:8080",
	}
	for in, want := range good {
		got, err := NormalizeControlURL(in)
		if err != nil || got != want {
			t.Errorf("NormalizeControlURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "http://example.com:80", "https://127.0.0.1:80", "http://127.0.0.1", "127.0.0.1:80"} {
		if _, err := NormalizeControlURL(in); err == nil {
			t.Errorf("NormalizeControlURL(%q) accepted a non-loopback or malformed URL", in)
		}
	}
}

func TestDesktopDispatchOverControlBridge(t *testing.T) {
	fake, srv := newFakeDesktopControl(t)
	d := NewDesktop(srv.URL, nil)
	ctx := context.Background()
	const sid = "ses_desktop"

	res, err := d.Dispatch(ctx, sid, browser.OpNavigate, nil, map[string]any{"url": "https://example.com/"})
	if err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if res["url"] != "https://example.com/" || res["desktop"] != true {
		t.Fatalf("navigate result = %v", res)
	}

	content, err := d.Dispatch(ctx, sid, browser.OpContent, nil, nil)
	if err != nil {
		t.Fatalf("content: %v", err)
	}
	if content["text"] != "Hello page" || content["title"] != "Example" {
		t.Fatalf("content = %v", content)
	}

	ev, err := d.Dispatch(ctx, sid, browser.OpEvaluate, nil, map[string]any{"expression": "1+1", "awaitPromise": true})
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if ev["value"] == nil || ev["pane"] != true {
		t.Fatalf("evaluate = %v", ev)
	}

	shot, err := d.Dispatch(ctx, sid, browser.OpScreenshot, nil, nil)
	if err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	if shot["base64"] != "aGVsbG8=" || shot["format"] != "image/jpeg" || shot["url"] != "https://example.com/" {
		t.Fatalf("screenshot = %v", shot)
	}

	if _, err := d.Dispatch(ctx, sid, browser.OpKey, nil, map[string]any{"key": "Enter"}); err != nil {
		t.Fatalf("key: %v", err)
	}
	if _, err := d.Dispatch(ctx, sid, browser.OpScroll, nil, map[string]any{"direction": "down", "amount": 400}); err != nil {
		t.Fatalf("scroll: %v", err)
	}
	if _, err := d.Dispatch(ctx, sid, browser.OpTab, nil, map[string]any{"action": "reload"}); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if back, err := d.Dispatch(ctx, sid, browser.OpTab, nil, map[string]any{"action": "back"}); err != nil || back["url"] != "https://example.com/back" {
		t.Fatalf("back = %v, %v", back, err)
	}
	nt, err := d.Dispatch(ctx, sid, browser.OpTab, nil, map[string]any{"action": "newTab"})
	if err != nil {
		t.Fatalf("newTab: %v", err)
	}
	newTabID, ok := nt["tab"].(int64)
	if !ok || newTabID >= 0 {
		t.Fatalf("newTab = %v, want a negative agent tab id", nt)
	}
	if cl, err := d.Dispatch(ctx, sid, browser.OpTab, ptrInt64(newTabID), map[string]any{"action": "close"}); err != nil || cl["closed"] != newTabID {
		t.Fatalf("close = %v, %v", cl, err)
	}

	calls := strings.Join(fake.cdpCalls(), ",")
	for _, want := range []string{"Page.navigate", "Runtime.evaluate", "Page.captureScreenshot", "Input.dispatchKeyEvent", "Input.dispatchMouseEvent", "Page.reload"} {
		if !strings.Contains(calls, want) {
			t.Errorf("CDP calls %q missing %s", calls, want)
		}
	}
	if len(fake.tabs) != 1 || fake.tabs[0].ID != "tab-1" {
		t.Fatalf("tabs after close = %+v, want the original tab-1", fake.tabs)
	}

	// A non-pane tab id is refused before touching the shell.
	if _, err := d.Dispatch(ctx, sid, browser.OpContent, ptrInt64(7), nil); err == nil {
		t.Fatal("Dispatch accepted a foreign tab id")
	}
	defer d.Close()
}

// TestDesktopCaptureOpsOverEvents pins the event-fed ops on the desktop
// lane: the shell streams CDP events over /events into the capture rings,
// and dialog/network/console/download read (and answer) them over /cdp.
func TestDesktopCaptureOpsOverEvents(t *testing.T) {
	fake, srv := newFakeDesktopControl(t)
	const sid = "ses_desktop_capture"
	// One scripted stream: a confirm dialog announcement, a network pair,
	// a console line. Events land after the first Dispatch starts the
	// stream; the polls below absorb the connect race.
	fake.events = []desktopEvent{
		{SessionID: sid, TabID: "tab-1", Method: "Page.javascriptDialogOpening", Params: map[string]any{"type": "confirm", "message": "OK?"}},
		{SessionID: sid, TabID: "tab-1", Method: "Network.requestWillBeSent", Params: map[string]any{"requestId": "r1", "type": "Fetch", "request": map[string]any{"url": "https://api.example/x", "method": "GET"}}},
		{SessionID: sid, TabID: "tab-1", Method: "Network.responseReceived", Params: map[string]any{"requestId": "r1", "response": map[string]any{"status": float64(200), "statusText": "OK", "mimeType": "application/json"}}},
		{SessionID: sid, TabID: "tab-1", Method: "Runtime.consoleAPICalled", Params: map[string]any{"type": "log", "args": []any{map[string]any{"type": "string", "value": "hello-desktop"}}}},
	}
	d := NewDesktop(srv.URL, nil)
	defer d.Close()
	ctx := context.Background()

	// The stream starts on its own: every op is refused once the dialog is
	// open, so no Dispatch can be used to open it.
	d.ensureEvents()
	key := capKey(sid, "tab-1")
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	waitFor("dialog event", func() bool { return d.capture.hasDialog(key) })
	waitFor("network event", func() bool {
		d.capture.mu.Lock()
		defer d.capture.mu.Unlock()
		return len(d.capture.net[key]) == 1
	})
	waitFor("console event", func() bool {
		d.capture.mu.Lock()
		defer d.capture.mu.Unlock()
		return len(d.capture.console[key]) == 1
	})

	// Every op on the tab waits while the dialog is open: the rule the
	// extension lane applies (only the dialog op may answer it).
	if _, err := d.Dispatch(ctx, sid, browser.OpClick, nil, map[string]any{"selector": "#x"}); err == nil || !strings.Contains(err.Error(), "confirm") {
		t.Fatalf("click during dialog = %v, want the dialog gate", err)
	}
	// Dialog op answers through /cdp and clears the gate.
	dl, err := d.Dispatch(ctx, sid, browser.OpDialog, nil, map[string]any{"accept": true})
	if err != nil {
		t.Fatalf("dialog: %v", err)
	}
	if dl["handled"] != true || d.capture.hasDialog(key) {
		t.Fatalf("dialog = %v, still open=%v", dl, d.capture.hasDialog(key))
	}
	// The gate clears with the dialog: content answers again (this also ensures
	// the session's tab in the fake shell).
	content, err := d.Dispatch(ctx, sid, browser.OpContent, nil, nil)
	if err != nil {
		t.Fatalf("content after the dialog: %v", err)
	}
	if content["text"] != "Hello page" {
		t.Fatalf("content = %v", content)
	}
	// Network list + response body through /cdp.
	nw, err := d.Dispatch(ctx, sid, browser.OpNetwork, nil, map[string]any{})
	if err != nil {
		t.Fatalf("network: %v", err)
	}
	entries, _ := nw["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("network entries = %v", nw)
	}
	body, err := d.Dispatch(ctx, sid, browser.OpNetwork, nil, map[string]any{"requestId": "r1"})
	if err != nil {
		t.Fatalf("network body: %v", err)
	}
	if body["body"] != "proto-body" {
		t.Fatalf("network body = %v", body)
	}
	// Console ring.
	co, err := d.Dispatch(ctx, sid, browser.OpConsole, nil, map[string]any{})
	if err != nil {
		t.Fatalf("console: %v", err)
	}
	centries, _ := co["entries"].([]any)
	if len(centries) != 1 || centries[0].(map[string]any)["text"] != "hello-desktop" {
		t.Fatalf("console = %v", co)
	}
	calls := strings.Join(fake.cdpCalls(), ",")
	for _, want := range []string{"Network.getResponseBody", "Page.handleJavaScriptDialog"} {
		if !strings.Contains(calls, want) {
			t.Errorf("CDP calls %q missing %s", calls, want)
		}
	}
	// Download clear needs no shell round-trip and never refuses on this lane.
	clr, err := d.Dispatch(ctx, sid, browser.OpDownload, nil, map[string]any{"clear": true})
	if err != nil || clr["cleared"] != true {
		t.Fatalf("download clear = %v, %v", clr, err)
	}
}

func ptrInt64(v int64) *int64 { return &v }

// TestDesktopAliveAndClose pins contract C1: Alive() is a cached /health
// probe that turns false once the shell stops answering, and Close() is
// idempotent even when called twice concurrently.
func TestDesktopAliveAndClose(t *testing.T) {
	fake, srv := newFakeDesktopControl(t)
	d := NewDesktop(srv.URL, nil)
	if !d.Alive() {
		t.Fatal("Alive false against a healthy shell")
	}
	// The healthy answer is cached: a shell that just died still reads alive
	// inside the TTL.
	fake.mu.Lock()
	fake.healthDown = true
	fake.mu.Unlock()
	if !d.Alive() {
		t.Fatal("Alive did not reuse the cached healthy answer inside the TTL")
	}
	// Past the TTL the probe runs again and reports the dead shell.
	d.aliveMu.Lock()
	d.aliveAt = d.aliveAt.Add(-desktopAliveTTL - time.Second)
	d.aliveMu.Unlock()
	if d.Alive() {
		t.Fatal("Alive true while the shell answers /health with 503")
	}
	// Close twice, concurrently: no panic, and the cached answer is dropped so
	// the next Alive() probes again.
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.Close()
		}()
	}
	wg.Wait()
	d.Close()
	// Close dropped the cached answer, so the next check probes the dead shell
	// itself rather than reusing a pre-close result.
	if d.Alive() {
		t.Fatal("Alive true after Close against a dead shell")
	}
}

// TestDesktopStatusEmptySession pins C1: Status with an empty session id
// answers from the shell's active/first view instead of erroring, and a shell
// that stops answering reports the disconnected state.
func TestDesktopStatusEmptySession(t *testing.T) {
	fake, srv := newFakeDesktopControl(t)
	fake.tabs = []TabState{{ID: "tab-1", URL: "https://example.com/", Title: "Example"}}
	fake.active = "tab-1"
	fake.activeSession = "ses_desktop"
	d := NewDesktop(srv.URL, nil)
	defer d.Close()

	st := d.Status(context.Background(), "")
	if !st.Connected || st.State != browser.StateReady {
		t.Fatalf("Status(\"\") = %+v, want a ready desktop browser", st)
	}
	if len(st.Tabs) != 1 || st.Tabs[0].URL != "https://example.com/" || !st.Tabs[0].Granted {
		t.Fatalf("Status(\"\") tabs = %+v", st.Tabs)
	}
	// The empty-session ask omits ?session=, so the shell picks its active view.
	queries := fake.sawStateQueries()
	if len(queries) == 0 || queries[len(queries)-1] != "/state" {
		t.Fatalf("Status(\"\") asked %v, want /state without a session parameter", queries)
	}

	// A shell that stops answering reports the disconnected state.
	fake.mu.Lock()
	fake.healthDown = true
	fake.mu.Unlock()
	d.aliveMu.Lock()
	d.aliveAt = time.Time{}
	d.aliveMu.Unlock()
	dead := d.Status(context.Background(), "ses_desktop")
	if dead.Connected || dead.State != browser.StateNoExtension {
		t.Fatalf("Status on a dead shell = %+v, want StateNoExtension", dead)
	}
}

// TestDesktopDispatchAddressesTheNamedTab pins M2: every /cdp command carries
// the resolved shell tab id, so an op reaches the tab the agent named even
// when the shell's active view is another one, and tab select really selects
// the tab in the shell.
func TestDesktopDispatchAddressesTheNamedTab(t *testing.T) {
	fake, srv := newFakeDesktopControl(t)
	fake.tabs = []TabState{
		{ID: "tab-1", URL: "https://one.example/", Title: "One"},
		{ID: "tab-2", URL: "https://two.example/", Title: "Two"},
	}
	fake.active = "tab-1"
	// The shell ignores selectTab: the active view stays tab-1 throughout, as
	// if the user switched back between the select and the command.
	fake.ignoreSelect = true
	d := NewDesktop(srv.URL, nil)
	defer d.Close()
	ctx := context.Background()
	const sid = "ses_desktop_tabs"

	st, err := d.State(ctx, sid)
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	ids := d.agentIDsForSession(sid, st)
	twoID, ok := ids["tab-2"]
	if !ok {
		t.Fatalf("no agent id for tab-2 in %v", ids)
	}

	if _, err := d.Dispatch(ctx, sid, browser.OpNavigate, &twoID, map[string]any{"url": "https://two.example/next"}); err != nil {
		t.Fatalf("navigate tab-2: %v", err)
	}
	if _, err := d.Dispatch(ctx, sid, browser.OpScreenshot, &twoID, nil); err != nil {
		t.Fatalf("screenshot tab-2: %v", err)
	}
	for i, id := range fake.sawCDPTabIDs() {
		if id != "tab-2" {
			t.Fatalf("/cdp call %d (%s) addressed tab %q, want tab-2", i, fake.cdpCalls()[i], id)
		}
	}
	fake.mu.Lock()
	one, two := fake.tabs[0].URL, fake.tabs[1].URL
	fake.mu.Unlock()
	if one != "https://one.example/" || two != "https://two.example/next" {
		t.Fatalf("tabs after navigate = %q, %q; want tab-2 navigated and tab-1 untouched", one, two)
	}

	// tab select posts selectTab to the shell even when that tab is already
	// the active view (where the generic pre-select does nothing).
	fake.mu.Lock()
	fake.ignoreSelect = false
	fake.active = "tab-2"
	fake.tabActions = nil
	fake.mu.Unlock()
	res, err := d.Dispatch(ctx, sid, browser.OpTab, &twoID, map[string]any{"action": "select"})
	if err != nil {
		t.Fatalf("tab select: %v", err)
	}
	if res["tab"] != twoID || res["url"] != "https://two.example/next" {
		t.Fatalf("tab select = %v", res)
	}
	actions := fake.sawTabActions()
	if len(actions) != 1 || actions[0] != "selectTab" {
		t.Fatalf("/tab actions = %v, want one selectTab from tab select", actions)
	}
	fake.mu.Lock()
	active := fake.active
	fake.mu.Unlock()
	if active != "tab-2" {
		t.Fatalf("active view after tab select = %q, want tab-2", active)
	}
}

// TestDesktopDropConcurrentWithEventIngest pins M3: Drop drops a session's
// capture rings while the /events consumer is folding events into them.
// Without the capture mutex this is a runtime fatal (concurrent map iteration
// and write); run it under -race as well.
func TestDesktopDropConcurrentWithEventIngest(t *testing.T) {
	d := NewDesktop("http://127.0.0.1:1", nil)
	const sid = "ses_drop_race"
	own := capKey(sid, "tab-1")
	other := capKey("ses_other", "tab-9")
	d.capture.ingest(other, "Network.requestWillBeSent", map[string]any{
		"requestId": "r9", "request": map[string]any{"url": "https://other.example/"},
	})

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for _, key := range []string{own, capKey(sid, "tab-2")} {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				d.capture.ingest(key, "Network.requestWillBeSent", map[string]any{
					"requestId": "r1", "request": map[string]any{"url": "https://api.example/x"},
				})
				d.capture.ingest(key, "Network.responseReceived", map[string]any{
					"requestId": "r1", "response": map[string]any{"status": float64(200)},
				})
				d.capture.ingest(key, "Runtime.consoleAPICalled", map[string]any{
					"type": "log", "args": []any{map[string]any{"type": "string", "value": "line"}},
				})
				d.capture.ingest(key, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "hi"})
				d.capture.ingest(key, "Page.javascriptDialogClosed", map[string]any{})
			}
		}(key)
	}
	for i := 0; i < 300; i++ {
		d.capture.dropSession(sid + "\x00")
	}
	close(stop)
	wg.Wait()

	// dropSession removes the session's rings and leaves another session alone.
	d.capture.dropSession(sid + "\x00")
	d.capture.mu.Lock()
	_, ownNet := d.capture.net[own]
	_, ownConsole := d.capture.console[own]
	_, ownDialog := d.capture.dialogs[own]
	otherRing := append([]*paneNetEntry(nil), d.capture.net[other]...)
	d.capture.mu.Unlock()
	if ownNet || ownConsole || ownDialog {
		t.Fatalf("dropSession left rings for %s: net=%v console=%v dialog=%v", own, ownNet, ownConsole, ownDialog)
	}
	if len(otherRing) == 0 {
		t.Fatal("dropSession removed another session's rings")
	}
}

// TestDesktopDropClearsSessionRings pins that Drop drops the shell's views and
// forgets every capture ring of that session, leaving other sessions' alone.
func TestDesktopDropClearsSessionRings(t *testing.T) {
	fake, srv := newFakeDesktopControl(t)
	fake.tabs = []TabState{{ID: "tab-1", URL: "about:blank"}}
	fake.active = "tab-1"
	d := NewDesktop(srv.URL, nil)
	defer d.Close()
	const sid = "ses_desktop_drop"
	key := capKey(sid, "tab-1")
	other := capKey("ses_keep", "tab-1")
	d.capture.ingest(key, "Network.requestWillBeSent", map[string]any{"requestId": "r1", "request": map[string]any{"url": "https://api.example/x"}})
	d.capture.ingest(key, "Runtime.consoleAPICalled", map[string]any{"type": "log", "args": []any{map[string]any{"type": "string", "value": "line"}}})
	d.capture.ingest(key, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "hi"})
	d.capture.ingest(other, "Network.requestWillBeSent", map[string]any{"requestId": "r2", "request": map[string]any{"url": "https://other.example/"}})

	if err := d.Drop(context.Background(), sid); err != nil {
		t.Fatalf("Drop: %v", err)
	}
	d.capture.mu.Lock()
	_, netGone := d.capture.net[key]
	_, consoleGone := d.capture.console[key]
	_, dialogGone := d.capture.dialogs[key]
	otherKept := len(d.capture.net[other]) > 0
	d.capture.mu.Unlock()
	if netGone || consoleGone || dialogGone {
		t.Fatalf("Drop left rings: net=%v console=%v dialog=%v", netGone, consoleGone, dialogGone)
	}
	if !otherKept {
		t.Fatal("Drop removed another session's rings")
	}
	if len(fake.tabs) != 0 {
		t.Fatalf("shell still holds tabs after Drop: %+v", fake.tabs)
	}
}

// TestDesktopEventsBackoffResetsAfterHealthyStream pins the /events reconnect
// backoff: after a stream that stayed open long enough to be healthy, the next
// reconnect starts from the base delay instead of the last grown one.
func TestDesktopEventsBackoffResetsAfterHealthyStream(t *testing.T) {
	old := eventsHealthyAfter
	eventsHealthyAfter = 50 * time.Millisecond
	t.Cleanup(func() { eventsHealthyAfter = old })

	const healthyFor = 200 * time.Millisecond
	var mu sync.Mutex
	var hits []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/events" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		hits = append(hits, time.Now())
		n := len(hits)
		mu.Unlock()
		if n != 4 {
			// Fail fast: the first three grow the backoff, the rest show how
			// soon the client comes back after the healthy stream.
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		// The healthy stream: open 200, held open past the healthy threshold.
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		select {
		case <-time.After(healthyFor):
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	d := NewDesktop(srv.URL, nil)
	d.ensureEvents()
	defer d.Close()

	deadline := time.Now().Add(6 * time.Second)
	for {
		mu.Lock()
		n := len(hits)
		var gap time.Duration
		if n >= 5 {
			gap = hits[4].Sub(hits[3])
		}
		mu.Unlock()
		if n >= 5 {
			// With the reset the reconnect lands ~250ms after the healthy
			// stream ended (≈450ms from its start). Without it the backoff
			// has grown to 2s and the gap is ≈2.2s.
			if gap > time.Second {
				t.Fatalf("reconnect after a healthy stream took %s, want the reset ~%s", gap, eventsBackoffBase)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for the reconnect after a healthy stream (%d hits)", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestDesktopScrollNudgesPointerFirst pins the scroll order: the pointer nudge
// lands before the wheel, and both address the resolved tab.
func TestDesktopScrollNudgesPointerFirst(t *testing.T) {
	fake, srv := newFakeDesktopControl(t)
	fake.tabs = []TabState{{ID: "tab-1", URL: "https://example.com/"}}
	fake.active = "tab-1"
	d := NewDesktop(srv.URL, nil)
	defer d.Close()
	if _, err := d.Dispatch(context.Background(), "ses_scroll", browser.OpScroll, nil, map[string]any{"direction": "down", "amount": 400}); err != nil {
		t.Fatalf("scroll: %v", err)
	}
	if kinds := fake.sawMouseTypes(); len(kinds) != 2 || kinds[0] != "mouseMoved" || kinds[1] != "mouseWheel" {
		t.Fatalf("scroll sent %v, want mouseMoved then mouseWheel", kinds)
	}
	for i, id := range fake.sawCDPTabIDs() {
		if id != "tab-1" {
			t.Fatalf("scroll /cdp call %d addressed tab %q, want tab-1", i, id)
		}
	}
}

// TestDesktopDialogGateCoversEveryOp pins that a modal JS dialog refuses every
// op on its tab — not only click — while the dialog op itself stays allowed.
func TestDesktopDialogGateCoversEveryOp(t *testing.T) {
	fake, srv := newFakeDesktopControl(t)
	const sid = "ses_desktop_gate"
	fake.tabs = []TabState{{ID: "tab-1", URL: "https://example.com/", Title: "Example"}}
	fake.active = "tab-1"
	fake.events = []desktopEvent{
		{SessionID: sid, TabID: "tab-1", Method: "Page.javascriptDialogOpening", Params: map[string]any{"type": "confirm", "message": "OK?"}},
	}
	d := NewDesktop(srv.URL, nil)
	defer d.Close()
	ctx := context.Background()
	// The /events stream announces the dialog (no Dispatch can: every op is
	// refused once it is open).
	d.ensureEvents()
	key := capKey(sid, "tab-1")
	deadline := time.Now().Add(3 * time.Second)
	for !d.capture.hasDialog(key) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the dialog event")
		}
		time.Sleep(10 * time.Millisecond)
	}
	gated := []struct {
		op   string
		args map[string]any
	}{
		{browser.OpContent, nil},
		{browser.OpEvaluate, map[string]any{"expression": "1+1"}},
		{browser.OpNavigate, map[string]any{"url": "https://example.com/x"}},
		{browser.OpType, map[string]any{"text": "x"}},
		{browser.OpKey, map[string]any{"key": "Enter"}},
		{browser.OpScroll, map[string]any{"direction": "down"}},
		{browser.OpScreenshot, nil},
		{browser.OpClick, map[string]any{"selector": "#x"}},
		{browser.OpTab, map[string]any{"action": "reload"}},
	}
	for _, g := range gated {
		if _, err := d.Dispatch(ctx, sid, g.op, nil, g.args); err == nil || !strings.Contains(err.Error(), "confirm") {
			t.Errorf("%s during dialog = %v, want the dialog gate", g.op, err)
		}
	}
	if res, err := d.Dispatch(ctx, sid, browser.OpDialog, nil, map[string]any{"accept": true}); err != nil || res["handled"] != true {
		t.Fatalf("dialog = %v, %v", res, err)
	}
	if d.capture.hasDialog(key) {
		t.Fatal("dialog still open after the dialog op")
	}
}

func TestManagerAttachesDesktopShell(t *testing.T) {
	t.Setenv("OGCODE_PANE_PROFILE", t.TempDir())
	fake, srv := newFakeDesktopControl(t)
	persisted := map[string]string{}
	m := NewManager(t.TempDir(), func(sessionID, pageURL string) { persisted[sessionID] = pageURL })
	defer m.Close()

	if m.DesktopAttached() {
		t.Fatal("fresh manager reports a desktop shell attached")
	}
	if err := m.AttachDesktop("http://example.com:9999"); err == nil {
		t.Fatal("AttachDesktop accepted a non-loopback URL")
	}
	if err := m.AttachDesktop(srv.URL); err != nil {
		t.Fatalf("AttachDesktop: %v", err)
	}
	if !m.DesktopAttached() {
		t.Fatal("DesktopAttached false after attach")
	}
	if p := m.Pane("ses_x"); p != nil {
		t.Fatal("Pane created a headless pane while the desktop shell is attached")
	}

	ctx := browser.WithSessionID(context.Background(), "ses_x")
	if _, err := m.Dispatch(ctx, browser.OpNavigate, nil, map[string]any{"url": "https://example.com/"}); err != nil {
		t.Fatalf("manager dispatch navigate: %v", err)
	}
	if persisted["ses_x"] != "https://example.com/" {
		t.Fatalf("onURL recorded %v", persisted)
	}
	st := m.StatusForSession("ses_x")
	if !st.Connected || st.State != browser.StateReady || len(st.Tabs) != 1 || st.Tabs[0].URL != "https://example.com/" {
		t.Fatalf("desktop status = %+v", st)
	}
	if len(fake.tabs) != 1 || fake.active != "tab-1" {
		t.Fatalf("fake shell tabs = %+v active=%q", fake.tabs, fake.active)
	}

	m.DetachDesktop()
	if m.DesktopAttached() {
		t.Fatal("DesktopAttached true after detach")
	}
	// After detach the headless pane path is available again (lazy, not launched).
	if p := m.Pane("ses_y"); p == nil {
		t.Fatal("Pane nil after detach")
	}
}
