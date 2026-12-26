package tool

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// fakeDispatcher records Dispatch calls and answers them from one canned
// payload.
type fakeDispatcher struct {
	status browser.Status
	calls  []browserCall
	data   map[string]any
	err    error
}

type browserCall struct {
	op   string
	tab  *int64
	args map[string]any
}

func (f *fakeDispatcher) Status() browser.Status { return f.status }

func (f *fakeDispatcher) Dispatch(_ context.Context, op string, tab *int64, args map[string]any) (map[string]any, error) {
	f.calls = append(f.calls, browserCall{op: op, tab: tab, args: args})
	if f.err != nil {
		return nil, f.err
	}
	return f.data, nil
}

// fakePanelDispatcher is a dispatcher that also offers the panel surface,
// standing in for panebrowser.OR over the pane Manager.
type fakePanelDispatcher struct {
	fakeDispatcher
	open   bool
	known  bool
	desk   bool
	setErr error
}

func (f *fakePanelDispatcher) SetPanelOpen(_ context.Context, open bool) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.open, f.known = open, true
	return nil
}

func (f *fakePanelDispatcher) PanelOpen(_ context.Context) (bool, bool, bool) {
	return f.open, f.known, f.desk
}

func browserTctx() Context {
	return Context{SessionID: session.SessionID("ses_browser_test")}
}

func execBrowser(t *testing.T, tl ToolDef, args map[string]any) (Result, error) {
	t.Helper()
	if len(args) == 0 {
		args = map[string]any{}
	}
	buf, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	return tl.Execute(context.Background(), buf, browserTctx())
}

func assertUnpaired(t *testing.T, res Result, err error, where string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: err = %v, want a Result-shaped refusal", where, err)
	}
	if !strings.Contains(res.Output, "not connected") {
		t.Errorf("%s: output = %q, want the pairing refusal", where, res.Output)
	}
	if res.Metadata["connected"] != false {
		t.Errorf("%s: metadata connected = %v, want false", where, res.Metadata["connected"])
	}
}

func TestBrowserStatusWithoutADispatcher(t *testing.T) {
	res, err := BrowserStatusTool{Disp: nil}.Execute(context.Background(), json.RawMessage(`{}`), browserTctx())
	assertUnpaired(t, res, err, "nil dispatcher")
}

func TestBrowserNavigateRefusesWhenUnpaired(t *testing.T) {
	fake := &fakeDispatcher{}
	res, err := execBrowser(t, BrowserNavigateTool{Disp: fake}, map[string]any{"url": "https://example.test/"})
	assertUnpaired(t, res, err, "unpaired navigate")
	if len(fake.calls) != 0 {
		t.Errorf("unpaired navigate still dispatched: %#v", fake.calls)
	}
}

func TestBrowserNavigateTreatsADroppedBridgeAsUnpaired(t *testing.T) {
	// Status says paired; Dispatch fails with the sentinel — the bridge dropped
	// between the status check and the op. That must yield the pairing refusal
	// (not a raw error) AND one recorded dispatch.
	fake := &fakeDispatcher{status: browser.Status{Connected: true}, err: browser.ErrNotConnected}
	res, err := execBrowser(t, BrowserNavigateTool{Disp: fake}, map[string]any{"url": "https://example.test/"})
	assertUnpaired(t, res, err, "dropped bridge")
	if len(fake.calls) != 1 {
		t.Errorf("calls = %d, want 1", len(fake.calls))
	}
}

func TestBrowserStatusReportsTabsWhenPaired(t *testing.T) {
	fake := &fakeDispatcher{
		status: browser.Status{
			Connected: true,
			Greeted:   true,
			State:     browser.StateReady,
			Version:   "1.2",
			Tabs:      []browser.TabInfo{{ID: 5, URL: "https://example.test/", Title: "Example", Granted: true}},
		},
	}
	res, err := execBrowser(t, BrowserStatusTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("paired status: %v", err)
	}
	if res.Metadata["connected"] != true {
		t.Errorf("metadata connected = %v, want true", res.Metadata["connected"])
	}
	if res.Metadata["state"] != browser.StateReady {
		t.Errorf("metadata state = %v, want %q", res.Metadata["state"], browser.StateReady)
	}
	if n, ok := res.Metadata["tabs"].(int); !ok || n != 1 {
		t.Errorf("metadata tabs = %#v, want 1", res.Metadata["tabs"])
	}
	if !strings.Contains(res.Output, "example.test") {
		t.Errorf("output = %q, want the granted tab's URL", res.Output)
	}
	// The summary line rides above the JSON: state + next action, always.
	if !strings.Contains(res.Output, "ready") || !strings.Contains(res.Output, "drive them now") {
		t.Errorf("output = %q, want the ready summary with its next action", res.Output)
	}
}

// TestBrowserStatusRendersEveryState pins the always-on summary: whatever
// the bridge state, browser_status answers the status JSON plus the state
// and the user's next move — including not connected at all, where the
// hint must describe automatic native-host pairing (no manual paste).
func TestBrowserStatusRendersEveryState(t *testing.T) {
	cases := []struct {
		name    string
		status  browser.Status
		state   string
		wantSub []string
	}{
		{
			name:   "no extension",
			status: browser.Status{State: browser.StateNoExtension},
			state:  browser.StateNoExtension,
			wantSub: []string{
				"is not connected to this server",
				"ogcode hub status",
				"tick **allow**",
				`"state": "no-extension"`,
			},
		},
		{
			name:   "awaiting hello",
			status: browser.Status{Connected: true, State: browser.StateAwaitingHello},
			state:  browser.StateAwaitingHello,
			wantSub: []string{
				"has not said hello yet",
				"browser_status again",
				`"state": "awaiting-hello"`,
			},
		},
		{
			name:   "greeted, no grants",
			status: browser.Status{Connected: true, Greeted: true, State: browser.StateGreetedNoGrant, Version: "1.2", Tabs: []browser.TabInfo{{ID: 7, URL: "https://x.test/"}}},
			state:  browser.StateGreetedNoGrant,
			wantSub: []string{
				"no tab is granted yet",
				"tick **allow**",
				`"state": "greeted-no-grants"`,
			},
		},
	}
	for _, c := range cases {
		fake := &fakeDispatcher{status: c.status}
		res, err := execBrowser(t, BrowserStatusTool{Disp: fake}, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if res.Metadata["state"] != c.state {
			t.Errorf("%s: metadata state = %v, want %q", c.name, res.Metadata["state"], c.state)
		}
		for _, sub := range c.wantSub {
			if !strings.Contains(res.Output, sub) {
				t.Errorf("%s: output missing %q\noutput:\n%s", c.name, sub, res.Output)
			}
		}
		if strings.Contains(res.Output, "paste the origin") {
			t.Errorf("%s: output still carries the manual-pairing instruction:\n%s", c.name, res.Output)
		}
	}
}

// TestBrowserPairHintDescribesAutomaticPairing pins the rewritten hint: the
// extension pairs via the native host, so the refusal names `ogcode hub
// status` and ticking allow — never a token to paste.
func TestBrowserPairHintDescribesAutomaticPairing(t *testing.T) {
	for _, sub := range []string{"ogcode hub status", "tick **allow**", "pairs with this server automatically"} {
		if !strings.Contains(browserPairHint, sub) {
			t.Errorf("browserPairHint missing %q: %q", sub, browserPairHint)
		}
	}
	if strings.Contains(browserPairHint, "paste the origin") || strings.Contains(browserPairHint, "/api/browser/pair") {
		t.Errorf("browserPairHint still describes manual pairing: %q", browserPairHint)
	}
}

func TestBrowserNavigateRoundTrip(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}, data: map[string]any{"ok": true}}
	res, err := execBrowser(t, BrowserNavigateTool{Disp: fake}, map[string]any{"url": "https://example.test/", "newTab": true, "tab": 7})
	if err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	c := fake.calls[0]
	if c.op != browser.OpNavigate {
		t.Errorf("op = %q, want %q", c.op, browser.OpNavigate)
	}
	if c.tab == nil || *c.tab != 7 {
		t.Errorf("tab = %v, want 7", c.tab)
	}
	if c.args["url"] != "https://example.test/" || c.args["newTab"] != true {
		t.Errorf("args = %#v, want url + newTab", c.args)
	}
	if _, present := c.args["tab"]; present {
		t.Errorf("args carried the tab selector: %#v", c.args)
	}
	if res.Title != "Browser navigate" {
		t.Errorf("title = %q", res.Title)
	}
	if !strings.Contains(res.Output, "ok") {
		t.Errorf("output = %q, want the extension payload", res.Output)
	}
}

func TestBrowserNavigateWithoutATabDrivesTheLastGrantedTab(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Tabs: []browser.TabInfo{
			{ID: 3, Granted: false},
			{ID: 1, Granted: true},
			{ID: 4, Granted: true, URL: "https://after.test/"},
		},
	}, data: map[string]any{"tabId": 4}}
	res, err := execBrowser(t, BrowserNavigateTool{Disp: fake}, map[string]any{"url": "https://after.test/"})
	if err != nil {
		t.Fatalf("navigate without tab: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if c := fake.calls[0]; c.tab == nil || *c.tab != 4 {
		t.Errorf("tab = %v, want the last granted tab 4", c.tab)
	}
	if res.Title != "Browser navigate" {
		t.Errorf("title = %q", res.Title)
	}
}

func TestBrowserNavigateNewTabNeedsNoTabAtAll(t *testing.T) {
	// Even where a tab is granted, an open must not silently steer it.
	fake := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Tabs:      []browser.TabInfo{{ID: 7, Granted: true}},
	}, data: map[string]any{"tabId": 99}}
	if _, err := execBrowser(t, BrowserNavigateTool{Disp: fake}, map[string]any{"url": "https://fresh.test/", "newTab": true}); err != nil {
		t.Fatalf("newTab navigate: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	c := fake.calls[0]
	if c.tab != nil {
		t.Errorf("tab = %v, want nil (the extension opens its own tab)", c.tab)
	}
	if c.args["newTab"] != true {
		t.Errorf("args = %#v, want newTab", c.args)
	}
}

func TestBrowserOpsWithoutAGrantedTabRefuseWithTheRemedy(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Tabs: []browser.TabInfo{
			{ID: 1, Granted: false},
			{ID: 2, Granted: false},
		},
	}}
	for _, call := range []struct {
		tool ToolDef
		args map[string]any
	}{
		{BrowserNavigateTool{Disp: fake}, map[string]any{"url": "https://example.test/"}},
		{BrowserSnapshotTool{Disp: fake}, nil},
		{BrowserClickTool{Disp: fake}, map[string]any{"ref": 1}},
	} {
		res, err := execBrowser(t, call.tool, call.args)
		if err != nil {
			t.Fatalf("refusal: %v", err)
		}
		if len(fake.calls) != 0 {
			t.Fatalf("an op dispatched without a granted tab: %#v", fake.calls)
		}
		if !strings.Contains(res.Output, "allow") || !strings.Contains(res.Output, "granted") {
			t.Errorf("output = %q, want the grant remedy", res.Output)
		}
	}
}

// browserBool is the pointer a Status needs to mark a reconnecting tab's
// available:false (nil means available).
func browserBool(v bool) *bool { return &v }

// TestBrowserStatusRendersBrowsersAndTabs pins the owner-carrying block
// browser_status prints between the summary and the JSON: one segment per
// browser (reconnecting when disconnected, version omitted when empty) and one
// line per tab with its grant state, reconnecting marker and URL.
func TestBrowserStatusRendersBrowsersAndTabs(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Greeted:   true,
		State:     browser.StateReady,
		Version:   "2.1.0",
		Browsers: []browser.BrowserInfo{
			{Browser: "chrome", BrowserID: "lgecpjp", Version: "2.1.0", Protocol: 2, Tabs: 2, Granted: 2, Connected: true},
			{Browser: "firefox", BrowserID: "c7056cb", Version: "2.1.0", Protocol: 2, Tabs: 1, Granted: 1, Connected: false},
		},
		Tabs: []browser.TabInfo{
			{ID: 7, Browser: "chrome", BrowserID: "lgecpjp", URL: "https://example.com/", Title: "Example Domain", Granted: true},
			{ID: 8, Browser: "chrome", BrowserID: "lgecpjp", URL: "https://second.test/", Title: "Second", Granted: true},
			{ID: 2, Browser: "firefox", BrowserID: "c7056cb", URL: "https://ff.test/", Title: "FF", Granted: true, Available: browserBool(false)},
		},
	}}
	res, err := execBrowser(t, BrowserStatusTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("paired status: %v", err)
	}
	want := "Connected and ready: extension 2.1.0, 3 tab(s) granted — browser tools can drive them now.\n" +
		"firefox:c7056cb is reconnecting — its worker restarts on its own; retry in a moment\n\n" +
		"Browsers: chrome:lgecpjp (2.1.0) — 2 tabs, 2 granted; firefox:c7056cb (2.1.0) reconnecting — 1 tab, 1 granted\n" +
		"  #7 chrome:lgecpjp granted — Example Domain — https://example.com/\n" +
		"  #8 chrome:lgecpjp granted — Second — https://second.test/\n" +
		"  #2 firefox:c7056cb granted reconnecting — FF — https://ff.test/\n\n"
	if !strings.HasPrefix(res.Output, want) {
		t.Errorf("output =\n%s\nwant prefix:\n%s", res.Output, want)
	}
	// The block sits between the summary and the JSON, so the JSON stays last.
	if !strings.HasSuffix(strings.TrimSpace(res.Output), "}") || !strings.Contains(res.Output, `"browsers": [`) {
		t.Errorf("output = %q, want the status JSON last", res.Output)
	}
}

// TestBrowserStatusOmitsBrowsersBlockWhenAbsent pins the legacy shape: a
// status with no per-browser list (a direct pairing) prints no Browsers block
// and no reconnecting note.
func TestBrowserStatusOmitsBrowsersBlockWhenAbsent(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Greeted:   true,
		State:     browser.StateReady,
		Version:   "1.2",
		Tabs:      []browser.TabInfo{{ID: 5, URL: "https://example.test/", Title: "Example", Granted: true}},
	}}
	res, err := execBrowser(t, BrowserStatusTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("paired status: %v", err)
	}
	if strings.Contains(res.Output, "Browsers:") || strings.Contains(res.Output, "is reconnecting") {
		t.Errorf("output = %q, want no browsers block for a legacy status", res.Output)
	}
	if !strings.Contains(res.Output, "https://example.test/") {
		t.Errorf("output = %q, want the tab URL still in the JSON", res.Output)
	}
}

// TestBrowserStatusOmitsEmptyBrowserVersion pins the version omission: a
// browser that announced no version shows just its label.
func TestBrowserStatusOmitsEmptyBrowserVersion(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Browsers:  []browser.BrowserInfo{{Browser: "chrome", BrowserID: "lgecpjp", Tabs: 0, Connected: true}},
	}}
	res, err := execBrowser(t, BrowserStatusTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(res.Output, "Browsers: chrome:lgecpjp — 0 tabs, 0 granted") {
		t.Errorf("output = %q, want the label with no version", res.Output)
	}
}

// TestBrowserStatusDoesNotClaimAReconnectingOnlyInventoryIsReady pins the
// summary when every granted tab is held from a reconnecting browser: it must
// not say the tools can drive them now.
func TestBrowserStatusDoesNotClaimAReconnectingOnlyInventoryIsReady(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Greeted:   true,
		State:     browser.StateReady,
		Version:   "2.1.0",
		Browsers:  []browser.BrowserInfo{{Browser: "firefox", BrowserID: "c7056cb", Version: "2.1.0", Tabs: 1, Granted: 1, Connected: false}},
		Tabs:      []browser.TabInfo{{ID: 2, Browser: "firefox", BrowserID: "c7056cb", Granted: true, Available: browserBool(false)}},
	}}
	res, err := execBrowser(t, BrowserStatusTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(res.Output, "only granted tab(s) belong to a browser that is reconnecting") {
		t.Errorf("output = %q, want the reconnecting-only summary", res.Output)
	}
	if strings.Contains(res.Output, "drive them now") {
		t.Errorf("output = %q, must not claim the held tabs can be driven", res.Output)
	}
	if !strings.Contains(res.Output, "firefox:c7056cb is reconnecting") {
		t.Errorf("output = %q, want the reconnecting browser named", res.Output)
	}
}

// TestBrowserNavigateSkipsAReconnectingTab pins the default-tab pick: a
// granted tab held from a reconnecting browser is never targeted, so the
// optional default lands on the last grantable tab of a connected browser.
func TestBrowserNavigateSkipsAReconnectingTab(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Tabs: []browser.TabInfo{
			{ID: 7, Browser: "chrome", BrowserID: "lgecpjp", Granted: true, Available: browserBool(false)},
			{ID: 9, Browser: "chrome", BrowserID: "lgecpjp", Granted: true},
		},
	}, data: map[string]any{"tabId": 9}}
	if _, err := execBrowser(t, BrowserNavigateTool{Disp: fake}, map[string]any{"url": "https://example.test/"}); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if c := fake.calls[0]; c.tab == nil || *c.tab != 9 {
		t.Errorf("tab = %v, want the available granted tab 9", c.tab)
	}
}

// TestBrowserOpsRefuseNamingAReconnectingBrowser pins the refusal when the
// only granted tab belongs to a browser the hub is holding: the message names
// that browser and says to retry, never that no tab was granted.
func TestBrowserOpsRefuseNamingAReconnectingBrowser(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Browsers: []browser.BrowserInfo{
			{Browser: "firefox", BrowserID: "c7056cb", Tabs: 1, Granted: 1, Connected: false},
		},
		Tabs: []browser.TabInfo{
			{ID: 2, Browser: "firefox", BrowserID: "c7056cb", Granted: true, Available: browserBool(false)},
		},
	}}
	for _, call := range []struct {
		tool ToolDef
		args map[string]any
	}{
		{BrowserSnapshotTool{Disp: fake}, nil},
		{BrowserClickTool{Disp: fake}, map[string]any{"ref": 1}},
	} {
		res, err := execBrowser(t, call.tool, call.args)
		if err != nil {
			t.Fatalf("refusal: %v", err)
		}
		if len(fake.calls) != 0 {
			t.Fatalf("an op dispatched to a held tab: %#v", fake.calls)
		}
		for _, want := range []string{"firefox:c7056cb", "reconnecting", "retry"} {
			if !strings.Contains(res.Output, want) {
				t.Errorf("output = %q, want it to name %q", res.Output, want)
			}
		}
		if strings.Contains(res.Output, "No tab was granted") {
			t.Errorf("output = %q, want the reconnecting refusal, not the no-grant one", res.Output)
		}
		if res.Metadata["reconnecting"] != true {
			t.Errorf("metadata = %#v, want reconnecting:true", res.Metadata)
		}
	}
}

func TestBrowserOpsDispatchWhenTheInventoryHasNotArrived(t *testing.T) {
	// No hello yet — Tabs empty. The op passes through with no tab so the
	// extension answers with its own tab error, as it always has.
	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserKeyTool{Disp: fake}, map[string]any{"key": "Enter"}); err != nil {
		t.Fatalf("key: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want the dispatch kept when no inventory has arrived", len(fake.calls))
	}
}

func TestBrowserClickRoundTrip(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}, data: map[string]any{}}
	if _, err := execBrowser(t, BrowserClickTool{Disp: fake}, map[string]any{"ref": 3, "tab": 2}); err != nil {
		t.Fatalf("ref click: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpClick {
		t.Fatalf("calls = %#v, want one click", fake.calls)
	}
	c := fake.calls[0]
	if c.tab == nil || *c.tab != 2 {
		t.Errorf("tab = %v, want 2", c.tab)
	}
	if got, ok := c.args["ref"].(float64); !ok || got != 3 {
		t.Errorf("ref arg = %#v, want 3", c.args["ref"])
	}

	selFake := &fakeDispatcher{
		status: browser.Status{
			Connected: true,
			Tabs:      []browser.TabInfo{{ID: 2, Granted: true}},
		},
	}
	if _, err := execBrowser(t, BrowserClickTool{Disp: selFake}, map[string]any{"selector": "#buy-now"}); err != nil {
		t.Fatalf("selector click: %v", err)
	}
	if len(selFake.calls) != 1 || selFake.calls[0].args["selector"] != "#buy-now" {
		t.Errorf("selector click args = %#v", selFake.calls)
	}
	if c := selFake.calls[0]; c.tab == nil || *c.tab != 2 {
		t.Errorf("tab = %v, want the last granted tab 2 by default", c.tab)
	}
}

func TestBrowserTypeRoundTrip(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserTypeTool{Disp: fake}, map[string]any{"ref": 2, "text": "hi there", "submit": true}); err != nil {
		t.Fatalf("type: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpType {
		t.Fatalf("calls = %#v, want one type", fake.calls)
	}
	args := fake.calls[0].args
	if args["text"] != "hi there" || args["submit"] != true {
		t.Errorf("type args = %#v", args)
	}
	if _, present := args["clear"]; present {
		t.Errorf("unset clear must not be sent: %#v", args)
	}
}

func TestBrowserKeyRoundTrip(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserKeyTool{Disp: fake}, map[string]any{"key": "Enter"}); err != nil {
		t.Fatalf("key: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpKey || fake.calls[0].args["key"] != "Enter" {
		t.Fatalf("calls = %#v", fake.calls)
	}
}

func TestBrowserScrollRoundTrip(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserScrollTool{Disp: fake}, map[string]any{"direction": "Down", "amount": 400, "tab": 9}); err != nil {
		t.Fatalf("scroll: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpScroll {
		t.Fatalf("calls = %#v", fake.calls)
	}
	c := fake.calls[0]
	if c.args["direction"] != "down" {
		t.Errorf("direction = %#v, want lowercase down", c.args["direction"])
	}
	if c.args["amount"] != float64(400) {
		t.Errorf("amount = %#v, want 400", c.args["amount"])
	}
	if c.tab == nil || *c.tab != 9 {
		t.Errorf("tab = %v, want 9", c.tab)
	}
}

func TestBrowserNetworkRefusesWhenUnpaired(t *testing.T) {
	fake := &fakeDispatcher{}
	res, err := execBrowser(t, BrowserNetworkTool{Disp: fake}, map[string]any{"url": "example.test"})
	assertUnpaired(t, res, err, "unpaired network")
	if len(fake.calls) != 0 {
		t.Errorf("unpaired network still dispatched: %#v", fake.calls)
	}
}

func TestBrowserConsoleRefusesWhenUnpaired(t *testing.T) {
	fake := &fakeDispatcher{}
	res, err := execBrowser(t, BrowserConsoleTool{Disp: fake}, map[string]any{"level": "error"})
	assertUnpaired(t, res, err, "unpaired console")
	if len(fake.calls) != 0 {
		t.Errorf("unpaired console still dispatched: %#v", fake.calls)
	}
}

func TestBrowserNetworkRoundTrip(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}, data: map[string]any{"watching": true}}
	if _, err := execBrowser(t, BrowserNetworkTool{Disp: fake}, map[string]any{"url": "api.example", "max": 50, "tab": 4}); err != nil {
		t.Fatalf("network: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpNetwork {
		t.Fatalf("calls = %#v, want one network op", fake.calls)
	}
	c := fake.calls[0]
	if c.tab == nil || *c.tab != 4 {
		t.Errorf("tab = %v, want the selected tab 4", c.tab)
	}
	if c.args["url"] != "api.example" {
		t.Errorf("url arg = %#v, want api.example", c.args["url"])
	}
	if c.args["max"] != float64(50) {
		t.Errorf("max arg = %#v, want 50", c.args["max"])
	}
	if _, present := c.args["requestId"]; present {
		t.Errorf("unset requestId must not be sent: %#v", c.args)
	}
}

func TestBrowserNetworkFetchesABodyByRequestID(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}, data: map[string]any{
		"watching": true, "entry": map[string]any{"id": "req.42"}, "body": "%PDF",
	}}
	if _, err := execBrowser(t, BrowserNetworkTool{Disp: fake}, map[string]any{"requestId": "req.42"}); err != nil {
		t.Fatalf("network body: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpNetwork {
		t.Fatalf("calls = %#v, want one network op", fake.calls)
	}
	c := fake.calls[0]
	if c.args["requestId"] != "req.42" {
		t.Errorf("requestId arg = %#v, want req.42", c.args["requestId"])
	}
	if _, present := c.args["url"]; present {
		t.Errorf("a body fetch must not carry the url filter: %#v", c.args)
	}
}

func TestBrowserConsoleRoundTrip(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}, data: map[string]any{"watching": true}}
	if _, err := execBrowser(t, BrowserConsoleTool{Disp: fake}, map[string]any{"level": "error", "source": "exception", "max": 25}); err != nil {
		t.Fatalf("console: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpConsole {
		t.Fatalf("calls = %#v, want one console op", fake.calls)
	}
	args := fake.calls[0].args
	if args["level"] != "error" || args["source"] != "exception" {
		t.Errorf("console args = %#v, want level and source", args)
	}
	if args["max"] != float64(25) {
		t.Errorf("max arg = %#v, want 25", args["max"])
	}
}

func TestBrowserReadToolsShapeMalformedArgs(t *testing.T) {
	// Wrong-typed args fail the decode and come back in the same Result
	// shape the other browser tools use — not as a Go error.
	for _, call := range []struct {
		tool  ToolDef
		title string
		args  string
	}{
		{BrowserNetworkTool{Disp: &fakeDispatcher{}}, "Browser network", `{"max":"lots"}`},
		{BrowserConsoleTool{Disp: &fakeDispatcher{}}, "Browser console", `{"level":42}`},
	} {
		res, err := call.tool.Execute(context.Background(), json.RawMessage(call.args), browserTctx())
		if err != nil {
			t.Fatalf("%s: err = %v, want a Result-shaped decode failure", call.title, err)
		}
		if res.Title != call.title {
			t.Errorf("%s: title = %q", call.title, res.Title)
		}
		if !strings.Contains(res.Output, ": bad arguments:") {
			t.Errorf("%s: output = %q, want the bad-arguments shape", call.title, res.Output)
		}
	}
}

func TestBrowserScreenshotNeedsVision(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	tctx := browserTctx()
	tctx.ModelSupportsImages = false
	res, err := BrowserScreenshotTool{Disp: fake}.Execute(context.Background(), json.RawMessage(`{}`), tctx)
	if err != nil {
		t.Fatalf("no-vision screenshot: %v", err)
	}
	if !strings.Contains(res.Output, "cannot view images") {
		t.Errorf("output = %q, want the vision refusal", res.Output)
	}
	if res.Image != nil {
		t.Error("no-vision screenshot attached an image")
	}
	if len(fake.calls) != 0 {
		t.Errorf("no-vision screenshot dispatched: %#v", fake.calls)
	}
}

func TestBrowserScreenshotAttachesImage(t *testing.T) {
	fake := &fakeDispatcher{
		status: browser.Status{Connected: true},
		data:   map[string]any{"base64": "AAAA", "url": "https://example.test/"},
	}
	tctx := browserTctx()
	tctx.ModelSupportsImages = true
	res, err := BrowserScreenshotTool{Disp: fake}.Execute(context.Background(), json.RawMessage(`{}`), tctx)
	if err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	want := "Screenshot captured of https://example.test/; the image is attached."
	if res.Output != want {
		t.Errorf("output = %q, want %q", res.Output, want)
	}
	if res.Image == nil {
		t.Fatal("screenshot attached no image")
	}
	if res.Image.MediaType != "image/png" || res.Image.Data != "AAAA" {
		t.Errorf("image = %#v, want png AAAA", res.Image)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpScreenshot {
		t.Fatalf("calls = %#v, want one screenshot", fake.calls)
	}
	if fake.calls[0].args["format"] != "png" {
		t.Errorf("screenshot args = %#v, want format png", fake.calls[0].args)
	}
}

// Newer extensions re-encode the capture to JPEG and name the media type in
// the response; the tool must label the attached image with what came back.
func TestBrowserScreenshotHonorsReturnedImageFormat(t *testing.T) {
	fake := &fakeDispatcher{
		status: browser.Status{Connected: true},
		data:   map[string]any{"base64": "BBBB", "url": "https://example.test/", "format": "image/jpeg"},
	}
	tctx := browserTctx()
	tctx.ModelSupportsImages = true
	res, err := BrowserScreenshotTool{Disp: fake}.Execute(context.Background(), json.RawMessage(`{}`), tctx)
	if err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	if res.Image == nil || res.Image.MediaType != "image/jpeg" || res.Image.Data != "BBBB" {
		t.Errorf("image = %#v, want jpeg BBBB", res.Image)
	}
}

// Every browser tool answers a dispatcher it does not have with the pairing
// refusal, exactly the way browser_status already did — none of them panics
// on the missing bridge. Each case sends args that clear the tool's own
// validator, so the nil-dispatcher guard is the only thing standing between
// the call and the bridge.
func TestBrowserToolsRefuseWithoutADispatcher(t *testing.T) {
	visionTctx := browserTctx()
	visionTctx.ModelSupportsImages = true
	cases := []struct {
		name string
		tl   ToolDef
		args map[string]any
		tctx Context
	}{
		{"browser_status", BrowserStatusTool{}, nil, browserTctx()},
		{"browser_navigate", BrowserNavigateTool{}, map[string]any{"url": "https://example.test/"}, browserTctx()},
		{"browser_snapshot", BrowserSnapshotTool{}, nil, browserTctx()},
		{"browser_content", BrowserContentTool{}, nil, browserTctx()},
		{"browser_click", BrowserClickTool{}, map[string]any{"ref": 3}, browserTctx()},
		{"browser_type", BrowserTypeTool{}, map[string]any{"ref": 2, "text": "hello"}, browserTctx()},
		{"browser_key", BrowserKeyTool{}, map[string]any{"key": "Enter"}, browserTctx()},
		{"browser_hover", BrowserHoverTool{}, map[string]any{"ref": 1}, browserTctx()},
		{"browser_drag", BrowserDragTool{}, map[string]any{"fromRef": 1, "toRef": 2}, browserTctx()},
		{"browser_select", BrowserSelectTool{}, map[string]any{"ref": 1, "index": 0}, browserTctx()},
		{"browser_upload", BrowserUploadTool{}, map[string]any{"ref": 1, "files": []string{"/tmp/a.txt"}}, browserTctx()},
		{"browser_evaluate", BrowserEvaluateTool{}, map[string]any{"expression": "1"}, browserTctx()},
		{"browser_wait", BrowserWaitTool{}, map[string]any{"text": "ready"}, browserTctx()},
		{"browser_dialog", BrowserDialogTool{}, map[string]any{}, browserTctx()},
		{"browser_scroll", BrowserScrollTool{}, map[string]any{"direction": "down"}, browserTctx()},
		{"browser_screenshot", BrowserScreenshotTool{}, map[string]any{}, visionTctx},
		{"browser_network", BrowserNetworkTool{}, nil, browserTctx()},
		{"browser_tab", BrowserTabTool{}, map[string]any{"action": "close"}, browserTctx()},
		{"browser_console", BrowserConsoleTool{}, nil, browserTctx()},
		{"browser_download", BrowserDownloadTool{}, map[string]any{"url": "https://example.test/file.zip"}, browserTctx()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buf, err := json.Marshal(tc.args)
			if err != nil {
				t.Fatalf("marshal args: %v", err)
			}
			res, err := tc.tl.Execute(context.Background(), buf, tc.tctx)
			assertUnpaired(t, res, err, tc.name)
		})
	}
}

// A dispatch that fails outright (a bounced op, a timeout) rides through
// untouched: the error text is the output, no image is attached, and the
// result carries the error tag run stamps on the failed dispatch. The tool
// must decide this from the tag, not by sniffing its own output for a
// reworded "timed out".
func TestBrowserScreenshotPassesThroughADispatchError(t *testing.T) {
	fake := &fakeDispatcher{
		status: browser.Status{Connected: true},
		err:    errors.New("take screenshot: op timed out after 30s"),
	}
	tctx := browserTctx()
	tctx.ModelSupportsImages = true
	res, err := BrowserScreenshotTool{Disp: fake}.Execute(context.Background(), json.RawMessage(`{}`), tctx)
	if err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	if !strings.Contains(res.Output, "timed out") {
		t.Errorf("output = %q, want the dispatch error verbatim", res.Output)
	}
	if res.Image != nil {
		t.Error("a failed screenshot attached an image")
	}
	if _, ok := res.Metadata["error"]; !ok {
		t.Errorf("metadata = %#v, want the error tag run sets on a failed dispatch", res.Metadata)
	}
	if len(fake.calls) != 1 {
		t.Errorf("calls = %#v, want one screenshot", fake.calls)
	}
}

// A bridge that drops mid-flight turns the already-running op into the
// pairing refusal — the same shape an unpaired start answers — rather than a
// bare error, and the tool passes it on without rewrapping it.
func TestBrowserScreenshotTreatsADroppedBridgeAsUnpaired(t *testing.T) {
	fake := &fakeDispatcher{
		status: browser.Status{Connected: true},
		err:    browser.ErrNotConnected,
	}
	tctx := browserTctx()
	tctx.ModelSupportsImages = true
	res, err := BrowserScreenshotTool{Disp: fake}.Execute(context.Background(), json.RawMessage(`{}`), tctx)
	assertUnpaired(t, res, err, "dropped bridge")
}

func TestNewBrowserToolsTwentyOneUniqueIDs(t *testing.T) {
	tools := NewBrowserTools(nil)
	want := map[string]bool{
		"browser_status":     true,
		"browser_navigate":   true,
		"browser_tab":        true,
		"browser_snapshot":   true,
		"browser_content":    true,
		"browser_click":      true,
		"browser_type":       true,
		"browser_key":        true,
		"browser_hover":      true,
		"browser_drag":       true,
		"browser_select":     true,
		"browser_upload":     true,
		"browser_evaluate":   true,
		"browser_wait":       true,
		"browser_dialog":     true,
		"browser_scroll":     true,
		"browser_screenshot": true,
		"browser_network":    true,
		"browser_console":    true,
		"browser_download":   true,
		"browser_panel":      true,
	}
	if len(tools) != len(want) {
		t.Fatalf("got %d tools, want %d", len(tools), len(want))
	}
	for _, tl := range tools {
		if !want[tl.ID()] {
			t.Errorf("unexpected browser tool id %q", tl.ID())
			continue
		}
		delete(want, tl.ID())
	}
	if len(want) != 0 {
		t.Errorf("missing tool ids: %v", want)
	}
}

// TestBrowserToolSchemasAreValidJSON guards every hand-built Parameters
// schema: an unparseable one would reach the model as a broken tool definition,
// which no compile step catches.
func TestBrowserToolSchemasAreValidJSON(t *testing.T) {
	for _, tl := range NewBrowserTools(nil) {
		var schema map[string]any
		if err := json.Unmarshal(tl.Parameters(), &schema); err != nil {
			t.Errorf("%s: parameters are not valid JSON: %v", tl.ID(), err)
		}
		if strings.TrimSpace(tl.Description()) == "" {
			t.Errorf("%s: empty description", tl.ID())
		}
	}
}

// TestBrowserToolIDsMatchesRegistration pins BrowserToolIDs against the list
// NewBrowserTools actually builds: the lazy turn toolset offers these ids by
// name, so a registration order that drifts from the reported ids would put
// the wrong family on the wire.
func TestBrowserToolIDsMatchesRegistration(t *testing.T) {
	want := make([]string, 0, 21)
	for _, tl := range NewBrowserTools(nil) {
		want = append(want, tl.ID())
	}
	got := BrowserToolIDs()
	if !slices.Equal(got, want) {
		t.Errorf("BrowserToolIDs() = %v, want registration order %v", got, want)
	}
	seen := map[string]bool{}
	for _, id := range got {
		if seen[id] {
			t.Errorf("BrowserToolIDs() repeats %q", id)
		}
		seen[id] = true
	}
	if len(got) != 21 {
		t.Errorf("got %d ids, want 21", len(got))
	}
}

func TestBrowserPanelTool(t *testing.T) {
	desk := &fakePanelDispatcher{desk: true}
	desk.status = browser.Status{Connected: true, Version: "desktop app", Tabs: []browser.TabInfo{{ID: -2, Granted: true, Browser: "chromium", BrowserID: "desktop", Title: "Example"}}}

	res, err := execBrowser(t, BrowserPanelTool{Disp: desk}, map[string]any{"action": "open"})
	if err != nil || !desk.open {
		t.Fatalf("open: res=%+v err=%v fake=%+v", res, err, desk)
	}
	if !strings.Contains(res.Output, "applies live in the desktop app") || !strings.Contains(res.Output, "tab -2") {
		t.Errorf("open output = %q, want live-apply wording and the pane tab", res.Output)
	}

	res, err = execBrowser(t, BrowserPanelTool{Disp: desk}, map[string]any{"action": "status"})
	if err != nil || !strings.Contains(res.Output, "Browser panel: open") {
		t.Fatalf("status: res=%+v err=%v", res, err)
	}

	plain := &fakePanelDispatcher{}
	res, err = execBrowser(t, BrowserPanelTool{Disp: plain}, map[string]any{"action": "open"})
	if err != nil || !strings.Contains(res.Output, "plain-web session") {
		t.Fatalf("plain-web open: res=%+v err=%v", res, err)
	}

	bare := &fakeDispatcher{}
	res, err = execBrowser(t, BrowserPanelTool{Disp: bare}, map[string]any{"action": "open"})
	if err != nil || !strings.Contains(res.Output, "No built-in Browser panel is wired") {
		t.Fatalf("unwired panel: res=%+v err=%v", res, err)
	}
	if len(bare.calls) != 0 {
		t.Errorf("unwired panel dispatched ops: %#v", bare.calls)
	}
}

func TestBrowserTabNewTabAndSelectRefuseExtensionTabs(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true, Tabs: []browser.TabInfo{{ID: 5, Granted: true}}}}
	for _, action := range []string{"newTab", "select"} {
		res, err := execBrowser(t, BrowserTabTool{Disp: fake}, map[string]any{"action": action, "tab": 5})
		if err != nil || !strings.Contains(res.Output, "pane action") {
			t.Errorf("%s on extension tab: res=%+v err=%v", action, res, err)
		}
	}
	if len(fake.calls) != 0 {
		t.Errorf("refused tab actions dispatched: %#v", fake.calls)
	}
	// With no tab given, an extension-only merged status (a granted extension
	// tab, no pane surface) gets the same refusal instead of a dispatch that
	// fails inside the extension.
	fakeNoTab := &fakeDispatcher{status: browser.Status{Connected: true, Tabs: []browser.TabInfo{{ID: 5, Granted: true}}}}
	for _, action := range []string{"newTab", "select"} {
		res, err := execBrowser(t, BrowserTabTool{Disp: fakeNoTab}, map[string]any{"action": action})
		if err != nil || !strings.Contains(res.Output, "pane action") {
			t.Errorf("%s without a tab on extension: res=%+v err=%v", action, res, err)
		}
	}
	if len(fakeNoTab.calls) != 0 {
		t.Errorf("refused tab actions dispatched: %#v", fakeNoTab.calls)
	}

	// A cold pane (version "built-in pane", negative tab) keeps dispatching:
	// newTab/select are pane actions there.
	coldPane := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Version:   "built-in pane",
		Tabs:      []browser.TabInfo{{ID: -1, Granted: true}},
	}}
	for _, action := range []string{"newTab", "select"} {
		if _, err := execBrowser(t, BrowserTabTool{Disp: coldPane}, map[string]any{"action": action}); err != nil {
			t.Fatalf("cold pane %s: %v", action, err)
		}
	}
	if len(coldPane.calls) != 2 || coldPane.calls[0].args["action"] != "newTab" || coldPane.calls[1].args["action"] != "select" {
		t.Fatalf("cold pane calls = %#v", coldPane.calls)
	}
	if coldPane.calls[0].tab == nil || *coldPane.calls[0].tab != -1 {
		t.Errorf("cold pane newTab tab = %v, want the pane tab -1", coldPane.calls[0].tab)
	}

	// A granted extension tab merged beside a desktop-app surface stays on the
	// pane, so it still dispatches.
	desk := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Version:   "desktop app",
		Tabs: []browser.TabInfo{
			{ID: 9, Granted: true},
			{ID: -2, Granted: true},
		},
	}}
	if _, err := execBrowser(t, BrowserTabTool{Disp: desk}, map[string]any{"action": "newTab"}); err != nil {
		t.Fatalf("desktop newTab: %v", err)
	}
	if len(desk.calls) != 1 || desk.calls[0].tab == nil || *desk.calls[0].tab != -2 {
		t.Fatalf("desktop newTab calls = %#v, want tab -2", desk.calls)
	}

	// A granted extension tab merged beside a cold pane: the merged default
	// surface is the extension (its version wins), so a tab-less pane-only
	// action is refused rather than sent to the extension.
	both := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Version:   "2.1.0",
		Tabs: []browser.TabInfo{
			{ID: -1, Granted: true},
			{ID: 5, Granted: true},
		},
	}}
	res, err := execBrowser(t, BrowserTabTool{Disp: both}, map[string]any{"action": "newTab"})
	if err != nil || !strings.Contains(res.Output, "pane action") {
		t.Errorf("newTab with extension+panes merged: res=%+v err=%v", res, err)
	}
	if len(both.calls) != 0 {
		t.Errorf("refused tab action dispatched: %#v", both.calls)
	}

	// A pane tab id forwards newTab with its optional url.
	fake2 := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserTabTool{Disp: fake2}, map[string]any{"action": "newTab", "url": "https://example.test/", "tab": -1}); err != nil {
		t.Fatalf("pane newTab: %v", err)
	}
	if len(fake2.calls) != 1 || fake2.calls[0].args["action"] != "newTab" || fake2.calls[0].args["url"] != "https://example.test/" {
		t.Fatalf("pane newTab calls = %#v", fake2.calls)
	}
}

// TestBrowserSnapshotRendersCompactLines pins the compact one-line-per-element
// snapshot view: a header line carrying url/title/viewport, then
// `[ref] tag "text"` plus non-empty extras. The selector plumbing, the raw
// tag name, empty optional fields and an unchecked flag never render; the
// truncation flag gets its own short line.
// TestBrowserSnapshotViewportScrollSuffix pins the scroll echo: a snapshot on
// a scrolled page renders `viewport WxH scrolled +X+Y`; a top-of-page
// snapshot keeps the bare WxH form.
func TestBrowserSnapshotViewportScrollSuffix(t *testing.T) {
	if got := snapshotViewport(map[string]any{"w": 1280.0, "h": 800.0, "scrollX": 0.0, "scrollY": 640.0}); got != "1280x800 scrolled +0+640" {
		t.Errorf("scrolled viewport = %q, want the scroll suffix", got)
	}
	if got := snapshotViewport(map[string]any{"w": 1280.0, "h": 800.0}); got != "1280x800" {
		t.Errorf("top viewport = %q, want the bare WxH", got)
	}
	// An emulated device renders its dpr factor and the emulated marker;
	// dpr 1 is the default and adds nothing.
	if got := snapshotViewport(map[string]any{"w": 390.0, "h": 844.0, "dpr": 3.0, "emulated": true}); got != "390x844 @3x (emulated)" {
		t.Errorf("emulated viewport = %q, want the dpr and emulated markers", got)
	}
	if got := snapshotViewport(map[string]any{"w": 390.0, "h": 844.0, "dpr": 1.0, "emulated": true}); got != "390x844 (emulated)" {
		t.Errorf("dpr 1 viewport = %q, want no dpr suffix", got)
	}
	if got := snapshotViewport("1280x800"); got != "1280x800" {
		t.Errorf("plain string viewport = %q, want it passed through", got)
	}
}

// TestBrowserSnapshotForwardsScrollAndViewport pins the optional page-offset
// and device-emulation args: forwarded verbatim when supplied, absent from
// the wire entirely when not.
func TestBrowserSnapshotForwardsScrollAndViewport(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	args := map[string]any{
		"scroll":   map[string]any{"x": 0, "y": 640},
		"viewport": map[string]any{"w": 390, "h": 844, "dpr": 3},
	}
	if _, err := execBrowser(t, BrowserSnapshotTool{Disp: fake}, args); err != nil {
		t.Fatalf("viewport snapshot: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpSnapshot {
		t.Fatalf("calls = %#v, want one snapshot", fake.calls)
	}
	scroll, ok := fake.calls[0].args["scroll"].(map[string]any)
	if !ok || scroll["x"] != float64(0) || scroll["y"] != float64(640) {
		t.Errorf("scroll arg = %#v, want {x:0,y:640}", fake.calls[0].args["scroll"])
	}
	vp, ok := fake.calls[0].args["viewport"].(map[string]any)
	if !ok || vp["w"] != float64(390) || vp["h"] != float64(844) || vp["dpr"] != 3.0 {
		t.Errorf("viewport arg = %#v, want {w:390,h:844,dpr:3}", fake.calls[0].args["viewport"])
	}

	plain := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserSnapshotTool{Disp: plain}, nil); err != nil {
		t.Fatalf("plain snapshot: %v", err)
	}
	for _, key := range []string{"scroll", "viewport"} {
		if _, present := plain.calls[0].args[key]; present {
			t.Errorf("unset %s must not be sent: %#v", key, plain.calls[0].args)
		}
	}
}

// TestBrowserTabForwardsAction pins browser_tab: each supported action rides
// the tab op in the shared tab selector, and an unknown one is refused before
// anything reaches the extension.
func TestBrowserTabForwardsAction(t *testing.T) {
	for _, action := range []string{"close", "reload", "back", "forward"} {
		fake := &fakeDispatcher{status: browser.Status{Connected: true}}
		tab := int64(7)
		res, err := execBrowser(t, BrowserTabTool{Disp: fake}, map[string]any{"action": action, "tab": tab})
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if len(fake.calls) != 1 || fake.calls[0].op != browser.OpTab {
			t.Fatalf("%s calls = %#v, want one tab op", action, fake.calls)
		}
		if got := fake.calls[0].args["action"]; got != action {
			t.Errorf("%s action arg = %#v, want it forwarded verbatim", action, got)
		}
		if fake.calls[0].tab == nil || *fake.calls[0].tab != tab {
			t.Errorf("%s tab = %v, want %d", action, fake.calls[0].tab, tab)
		}
		if res.Output == "" {
			t.Errorf("%s produced no output", action)
		}
	}

	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	res, err := execBrowser(t, BrowserTabTool{Disp: fake}, map[string]any{"action": "detach"})
	if err != nil {
		t.Fatalf("malformed action: %v", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("malformed action dispatched %#v", fake.calls)
	}
	if !strings.Contains(res.Output, "action must be close, reload, back, forward, newTab, or select") {
		t.Errorf("malformed action output = %q, want the action refusal", res.Output)
	}
}

// TestBrowserDownloadForwardsArgs pins browser_download: url, filename,
// waitMs, waitFor and interceptPageDownloads ride the download op verbatim
// (unset optionals stay out so the extension's defaults hold), an explicit
// tab wins, and a call without one drives the last granted tab like every
// other browser tool — the op itself is browser-global but still arrives
// on a granted tab. A call with neither url nor clear refuses before
// anything is dispatched.
func TestBrowserDownloadForwardsArgs(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	tab := int64(7)
	if _, err := execBrowser(t, BrowserDownloadTool{Disp: fake}, map[string]any{
		"url": "https://example.test/file.zip", "filename": "file.zip", "waitMs": 60000,
		"waitFor": "started", "interceptPageDownloads": true, "tab": tab,
	}); err != nil {
		t.Fatalf("download: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpDownload {
		t.Fatalf("calls = %#v, want one download op", fake.calls)
	}
	args := fake.calls[0].args
	want := map[string]any{
		"url": "https://example.test/file.zip", "filename": "file.zip", "waitMs": float64(60000),
		"waitFor": "started", "interceptPageDownloads": true,
	}
	for k, v := range want {
		if !reflect.DeepEqual(args[k], v) {
			t.Errorf("arg %q = %#v, want %#v", k, args[k], v)
		}
	}
	if _, ok := args["tab"]; ok {
		t.Errorf("tab leaked into the op args: %#v", args)
	}
	if fake.calls[0].tab == nil || *fake.calls[0].tab != tab {
		t.Errorf("tab = %v, want %d", fake.calls[0].tab, tab)
	}

	plain := &fakeDispatcher{status: browser.Status{
		Connected: true,
		Tabs: []browser.TabInfo{
			{ID: 3, Granted: false},
			{ID: 1, Granted: true},
			{ID: 4, Granted: true},
		},
	}}
	if _, err := execBrowser(t, BrowserDownloadTool{Disp: plain}, map[string]any{"url": "https://example.test/a.txt"}); err != nil {
		t.Fatalf("plain download: %v", err)
	}
	if plain.calls[0].tab == nil || *plain.calls[0].tab != 4 {
		t.Errorf("tab = %v, want the last granted tab 4", plain.calls[0].tab)
	}
	for _, key := range []string{"filename", "waitMs", "waitFor", "interceptPageDownloads", "clear"} {
		if _, ok := plain.calls[0].args[key]; ok {
			t.Errorf("args = %#v, want no %s key on a plain download", plain.calls[0].args, key)
		}
	}

	refused := &fakeDispatcher{status: browser.Status{Connected: true}}
	res, err := execBrowser(t, BrowserDownloadTool{Disp: refused}, nil)
	if err != nil {
		t.Fatalf("missing url: %v", err)
	}
	if len(refused.calls) != 0 {
		t.Errorf("a call without url dispatched anyway: %#v", refused.calls)
	}
	if !strings.Contains(res.Output, "url is required") {
		t.Errorf("missing-url output = %q, want the url refusal", res.Output)
	}
}

func TestBrowserSnapshotRendersCompactLines(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}, data: map[string]any{
		"url":       "https://shop.example.test/",
		"title":     "Checkout",
		"viewport":  map[string]any{"w": 1280.0, "h": 800.0},
		"truncated": true,
		"elements": []any{
			map[string]any{"ref": 1.0, "tag": "a", "tn": "a", "text": "Sign in", "selector": "#login", "href": "https://accounts.example.test/login?next=/cart"},
			map[string]any{"ref": 2.0, "tag": "textbox", "tn": "input", "text": "Email address", "selector": "input#email", "placeholder": "you@example.test"},
			map[string]any{"ref": 3.0, "tag": "input", "tn": "input", "text": "", "selector": "input#q", "value": "hello"},
			map[string]any{"ref": 4.0, "tag": "checkbox", "tn": "input", "text": "Remember me", "checked": false},
			map[string]any{"ref": 5.0, "tag": "checkbox", "tn": "input", "text": "Remember me", "checked": true},
			map[string]any{"ref": 6.0, "tag": "button", "tn": "button", "text": "Continue"},
		},
	}}
	res, err := execBrowser(t, BrowserSnapshotTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("compact snapshot: %v", err)
	}
	for _, wantLine := range []string{
		"url https://shop.example.test/ | title Checkout | viewport 1280x800",
		`[1] a "Sign in" https://accounts.example.test/login?next=/cart`,
		`[2] textbox "Email address" placeholder "you@example.test"`,
		`[3] input "" value "hello"`,
		`[5] checkbox "Remember me" checked`,
		`[6] button "Continue"`,
		"(truncated)",
	} {
		if !strings.Contains(res.Output, wantLine) {
			t.Errorf("output does not carry %q:\n%s", wantLine, res.Output)
		}
	}
	// The unchecked box renders bare: the false flag is an empty extra.
	if got := strings.Contains(res.Output, "[4]") && strings.Contains(res.Output, "false"); got {
		t.Errorf("output carries the unchecked flag:\n%s", res.Output)
	}
	// Plumbing the model never needs: selector values and the raw tag name.
	for _, absent := range []string{"#login", "input#email", "tn"} {
		if strings.Contains(res.Output, absent) {
			t.Errorf("output leaks %q:\n%s", absent, res.Output)
		}
	}
}

// TestBrowserSnapshotForwardsQueryAndLimit pins the optional snapshot filters
// they hit the wire verbatim when given and are absent entirely when not —
// the filtering itself stays on the extension side.
func TestBrowserSnapshotForwardsQueryAndLimit(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserSnapshotTool{Disp: fake}, map[string]any{"query": "sign in", "limit": 20}); err != nil {
		t.Fatalf("filtered snapshot: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpSnapshot {
		t.Fatalf("calls = %#v, want one snapshot", fake.calls)
	}
	args := fake.calls[0].args
	if args["query"] != "sign in" {
		t.Errorf("query arg = %#v, want it forwarded verbatim", args["query"])
	}
	if args["limit"] != float64(20) {
		t.Errorf("limit arg = %#v, want it forwarded verbatim", args["limit"])
	}

	plain := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserSnapshotTool{Disp: plain}, nil); err != nil {
		t.Fatalf("plain snapshot: %v", err)
	}
	if len(plain.calls) != 1 {
		t.Fatalf("plain snapshot calls = %d, want 1", len(plain.calls))
	}
	for _, key := range []string{"query", "limit"} {
		if _, present := plain.calls[0].args[key]; present {
			t.Errorf("unset %s must not be sent: %#v", key, plain.calls[0].args)
		}
	}
}

// TestBrowserSnapshotHeaderShowsTotalMatchingWhenPresent pins the optional
// totalMatching passthrough: the header reports `showing N of M` when the
// extension actually filtered (M > N) and renders as today when the field
// is absent.
func TestBrowserSnapshotHeaderShowsTotalMatchingWhenPresent(t *testing.T) {
	elements := []any{
		map[string]any{"ref": 1.0, "tag": "a", "tn": "a", "text": "One"},
		map[string]any{"ref": 2.0, "tag": "button", "tn": "button", "text": "Two"},
	}
	filtered := &fakeDispatcher{status: browser.Status{Connected: true}, data: map[string]any{
		"url": "https://example.test/", "title": "Find", "viewport": map[string]any{"w": 1024.0, "h": 768.0},
		"totalMatching": 137.0, "elements": elements,
	}}
	res, err := execBrowser(t, BrowserSnapshotTool{Disp: filtered}, map[string]any{"query": "e"})
	if err != nil {
		t.Fatalf("filtered snapshot: %v", err)
	}
	if !strings.Contains(res.Output, "showing 2 of 137") {
		t.Errorf("output = %q, want the matching count in the header", res.Output)
	}

	unfiltered := &fakeDispatcher{status: browser.Status{Connected: true}, data: map[string]any{
		"url": "https://example.test/", "title": "Find", "viewport": map[string]any{"w": 1024.0, "h": 768.0},
		"elements": elements,
	}}
	res, err = execBrowser(t, BrowserSnapshotTool{Disp: unfiltered}, nil)
	if err != nil {
		t.Fatalf("unfiltered snapshot: %v", err)
	}
	if strings.Contains(res.Output, "showing") {
		t.Errorf("output = %q, want no showing clause when totalMatching is absent", res.Output)
	}
	if !strings.Contains(res.Output, "viewport 1024x768") {
		t.Errorf("output = %q, want the header as today when totalMatching is absent", res.Output)
	}
}

// TestBrowserSnapshotFallsBackToJSONWhenPayloadIsNotASnapshot pins the guard
// beside the new rendering: a payload without an elements array — an error
// body, an older extension — still comes through as the raw JSON it always
// rendered.
func TestBrowserSnapshotFallsBackToJSONWhenPayloadIsNotASnapshot(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}, data: map[string]any{
		"ok": true, "detail": "extension error",
	}}
	res, err := execBrowser(t, BrowserSnapshotTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("non-snapshot payload: %v", err)
	}
	if !strings.Contains(res.Output, "extension error") || !strings.Contains(res.Output, "{\n") {
		t.Errorf("output = %q, want the plain JSON fallback", res.Output)
	}
}

// TestBrowserContentRendersTextAndTruncationFooter pins the content renderer:
// the model gets the prose with a header and, when the extension cut it, an
// explicit continuation offset instead of a JSON object it has to interpret.
func TestBrowserContentRendersTextAndTruncationFooter(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}, data: map[string]any{
		"url":        "https://docs.example.test/guide",
		"title":      "Guide",
		"text":       "first part of the page",
		"offset":     0.0,
		"totalChars": 120.0,
		"truncated":  true,
		"nextOffset": 20.0,
	}}
	res, err := execBrowser(t, BrowserContentTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("content: %v", err)
	}
	for _, want := range []string{
		"url https://docs.example.test/guide | title Guide",
		"first part of the page",
		"chars 0-20 of 120; call browser_content with offset 20 to continue",
	} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("output does not carry %q:\n%s", want, res.Output)
		}
	}
	if strings.Contains(res.Output, `"text"`) || strings.Contains(res.Output, "{\n") {
		t.Errorf("output = %q, want the rendered text, not JSON", res.Output)
	}

	whole := &fakeDispatcher{status: browser.Status{Connected: true}, data: map[string]any{
		"url": "https://docs.example.test/", "title": "Docs", "text": "all of it",
		"offset": 0.0, "totalChars": 9.0, "truncated": false, "nextOffset": nil,
	}}
	res, err = execBrowser(t, BrowserContentTool{Disp: whole}, nil)
	if err != nil {
		t.Fatalf("content (whole): %v", err)
	}
	if strings.Contains(res.Output, "truncated") {
		t.Errorf("output = %q, want no truncation footer on a complete read", res.Output)
	}
}

// TestBrowserContentForwardsOffsetAndMaxChars pins that the pagination args
// reach the extension verbatim, and that a plain call sends neither (the
// extension then applies its own default).
func TestBrowserContentForwardsOffsetAndMaxChars(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserContentTool{Disp: fake}, map[string]any{"offset": 20000, "maxChars": 5000}); err != nil {
		t.Fatalf("content args: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].op != browser.OpReadText {
		t.Fatalf("calls = %#v, want one read_text", fake.calls)
	}
	args := fake.calls[0].args
	if args["offset"] != float64(20000) || args["maxChars"] != float64(5000) {
		t.Errorf("args = %#v, want offset/maxChars forwarded", args)
	}

	plain := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserContentTool{Disp: plain}, nil); err != nil {
		t.Fatalf("content plain: %v", err)
	}
	if _, ok := plain.calls[0].args["offset"]; ok {
		t.Errorf("args = %#v, want no offset key on a plain call", plain.calls[0].args)
	}
	if _, ok := plain.calls[0].args["maxChars"]; ok {
		t.Errorf("args = %#v, want no maxChars key on a plain call", plain.calls[0].args)
	}
}

// TestBrowserNewToolsForwardArgs pins the M5-M11 tool mirror: each new tool
// decodes its own args and forwards exactly the keys the extension contract
// names, leaving unset optionals out so the extension's defaults apply.
func TestBrowserNewToolsForwardArgs(t *testing.T) {
	cases := []struct {
		name string
		make func(BrowserDispatcher) ToolDef
		args map[string]any
		op   string
		want map[string]any
	}{
		{"hover by ref", func(d BrowserDispatcher) ToolDef { return BrowserHoverTool{Disp: d} }, map[string]any{"ref": 4, "tab": 2}, browser.OpHover, map[string]any{"ref": float64(4)}},
		{"hover by selector", func(d BrowserDispatcher) ToolDef { return BrowserHoverTool{Disp: d} }, map[string]any{"selector": "#menu"}, browser.OpHover, map[string]any{"selector": "#menu"}},
		{"drag both sides", func(d BrowserDispatcher) ToolDef { return BrowserDragTool{Disp: d} }, map[string]any{"fromRef": 1, "toSelector": "#drop", "steps": 30}, browser.OpDrag, map[string]any{"fromRef": float64(1), "toSelector": "#drop", "steps": float64(30)}},
		{"select by value", func(d BrowserDispatcher) ToolDef { return BrowserSelectTool{Disp: d} }, map[string]any{"selector": "#size", "value": "L"}, browser.OpSelect, map[string]any{"selector": "#size", "value": "L"}},
		{"select by label", func(d BrowserDispatcher) ToolDef { return BrowserSelectTool{Disp: d} }, map[string]any{"ref": 2, "label": "Large"}, browser.OpSelect, map[string]any{"ref": float64(2), "label": "Large"}},
		{"select index zero", func(d BrowserDispatcher) ToolDef { return BrowserSelectTool{Disp: d} }, map[string]any{"ref": 2, "index": 0}, browser.OpSelect, map[string]any{"index": float64(0)}},
		{"upload files", func(d BrowserDispatcher) ToolDef { return BrowserUploadTool{Disp: d} }, map[string]any{"ref": 9, "files": []string{"/tmp/a.txt", "/tmp/b.txt"}}, browser.OpUpload, map[string]any{"files": []any{"/tmp/a.txt", "/tmp/b.txt"}}},
		{"evaluate", func(d BrowserDispatcher) ToolDef { return BrowserEvaluateTool{Disp: d} }, map[string]any{"expression": "document.title", "awaitPromise": true, "timeoutMs": 5000}, browser.OpEvaluate, map[string]any{"expression": "document.title", "awaitPromise": true, "timeoutMs": float64(5000)}},
		{"wait", func(d BrowserDispatcher) ToolDef { return BrowserWaitTool{Disp: d} }, map[string]any{"text": "Ready", "timeoutMs": 9000, "intervalMs": 250}, browser.OpWait, map[string]any{"text": "Ready", "timeoutMs": float64(9000), "intervalMs": float64(250)}},
		{"dialog", func(d BrowserDispatcher) ToolDef { return BrowserDialogTool{Disp: d} }, map[string]any{"accept": false, "promptText": "ok"}, browser.OpDialog, map[string]any{"accept": false, "promptText": "ok"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeDispatcher{status: browser.Status{Connected: true}}
			if _, err := execBrowser(t, tc.make(fake), tc.args); err != nil {
				t.Fatalf("execute: %v", err)
			}
			if len(fake.calls) != 1 || fake.calls[0].op != tc.op {
				t.Fatalf("calls = %#v, want one %s", fake.calls, tc.op)
			}
			got := fake.calls[0].args
			for k, v := range tc.want {
				if !reflect.DeepEqual(got[k], v) {
					t.Errorf("arg %q = %#v, want %#v", k, got[k], v)
				}
			}
			if _, ok := got["tab"]; ok {
				t.Errorf("tab leaked into the op args: %#v", got)
			}
		})
	}
}

// TestBrowserClickForwardsPointerOptions pins the M5 click extras and the
// reverse: a plain click sends none of them, so the extension's own defaults
// (left, single, no modifiers) stay in charge.
func TestBrowserClickForwardsPointerOptions(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserClickTool{Disp: fake}, map[string]any{
		"ref": 3, "button": "right", "clicks": 2, "modifiers": []string{"ctrl", "shift"},
	}); err != nil {
		t.Fatalf("click extras: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %#v, want one click", fake.calls)
	}
	args := fake.calls[0].args
	if args["button"] != "right" || args["clicks"] != float64(2) {
		t.Errorf("args = %#v, want button right and clicks 2", args)
	}
	if !reflect.DeepEqual(args["modifiers"], []any{"ctrl", "shift"}) {
		t.Errorf("modifiers = %#v, want [ctrl shift]", args["modifiers"])
	}

	plain := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserClickTool{Disp: plain}, map[string]any{"ref": 3}); err != nil {
		t.Fatalf("plain click: %v", err)
	}
	for _, key := range []string{"button", "clicks", "modifiers"} {
		if _, ok := plain.calls[0].args[key]; ok {
			t.Errorf("args = %#v, want no %s key on a plain click", plain.calls[0].args, key)
		}
	}
}

// TestBrowserKeyForwardsModifiersAndCombo pins M6: a combo stays in key and an
// explicit modifiers list rides beside it; neither is rewritten in Go.
func TestBrowserKeyForwardsModifiersAndCombo(t *testing.T) {
	fake := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserKeyTool{Disp: fake}, map[string]any{
		"key": "Ctrl+Shift+T", "modifiers": []string{"alt"},
	}); err != nil {
		t.Fatalf("key combo: %v", err)
	}
	args := fake.calls[0].args
	if args["key"] != "Ctrl+Shift+T" {
		t.Errorf("key = %#v, want the combo untouched", args["key"])
	}
	if !reflect.DeepEqual(args["modifiers"], []any{"alt"}) {
		t.Errorf("modifiers = %#v, want [alt]", args["modifiers"])
	}

	plain := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserKeyTool{Disp: plain}, map[string]any{"key": "Enter"}); err != nil {
		t.Fatalf("plain key: %v", err)
	}
	if _, ok := plain.calls[0].args["modifiers"]; ok {
		t.Errorf("args = %#v, want no modifiers key on a plain key", plain.calls[0].args)
	}
}

// TestBrowserCaptureClearForwardsAndDefaults pins M8's clear flag on both
// capture readers: set means clear:true reaches the extension, and a plain read
// says nothing so the extension lists its ring as before.
func TestBrowserCaptureClearForwardsAndDefaults(t *testing.T) {
	netFake := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserNetworkTool{Disp: netFake}, map[string]any{"clear": true}); err != nil {
		t.Fatalf("network clear: %v", err)
	}
	if netFake.calls[0].args["clear"] != true {
		t.Errorf("network args = %#v, want clear:true", netFake.calls[0].args)
	}
	netPlain := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserNetworkTool{Disp: netPlain}, nil); err != nil {
		t.Fatalf("network plain: %v", err)
	}
	if _, ok := netPlain.calls[0].args["clear"]; ok {
		t.Errorf("network args = %#v, want no clear key on a plain read", netPlain.calls[0].args)
	}

	consoleFake := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserConsoleTool{Disp: consoleFake}, map[string]any{"clear": true}); err != nil {
		t.Fatalf("console clear: %v", err)
	}
	if consoleFake.calls[0].args["clear"] != true {
		t.Errorf("console args = %#v, want clear:true", consoleFake.calls[0].args)
	}
	consolePlain := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserConsoleTool{Disp: consolePlain}, nil); err != nil {
		t.Fatalf("console plain: %v", err)
	}
	if _, ok := consolePlain.calls[0].args["clear"]; ok {
		t.Errorf("console args = %#v, want no clear key on a plain read", consolePlain.calls[0].args)
	}
}

// TestBrowserNewToolsDefaultsAndRefusals pins the tool-side guards: dialog
// sends neither key so the extension's accept:true default holds, while wait
// without selector or text, select with two selectors, and drag with a missing
// side refuse before anything is dispatched.
func TestBrowserNewToolsDefaultsAndRefusals(t *testing.T) {
	dialog := &fakeDispatcher{status: browser.Status{Connected: true}}
	if _, err := execBrowser(t, BrowserDialogTool{Disp: dialog}, nil); err != nil {
		t.Fatalf("dialog default: %v", err)
	}
	if got := dialog.calls[0].args; len(got) != 0 {
		t.Errorf("dialog args = %#v, want none so the extension defaults to accept", got)
	}

	for _, tc := range []struct {
		name string
		make func(BrowserDispatcher) ToolDef
		args map[string]any
		want string
	}{
		{"wait without a target", func(d BrowserDispatcher) ToolDef { return BrowserWaitTool{Disp: d} }, nil, "wait requires selector or text"},
		{"select picks two", func(d BrowserDispatcher) ToolDef { return BrowserSelectTool{Disp: d} }, map[string]any{"ref": 1, "value": "a", "label": "b"}, "only one of value, label or index"},
		{"drag without a target", func(d BrowserDispatcher) ToolDef { return BrowserDragTool{Disp: d} }, map[string]any{"fromRef": 1}, "toRef or toSelector"},
		{"upload without files", func(d BrowserDispatcher) ToolDef { return BrowserUploadTool{Disp: d} }, map[string]any{"ref": 1}, "files must list"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeDispatcher{status: browser.Status{Connected: true}}
			res, err := execBrowser(t, tc.make(fake), tc.args)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if !strings.Contains(res.Output, tc.want) {
				t.Errorf("output = %q, want %q", res.Output, tc.want)
			}
			if len(fake.calls) != 0 {
				t.Errorf("a refused call dispatched anyway: %#v", fake.calls)
			}
		})
	}
}
