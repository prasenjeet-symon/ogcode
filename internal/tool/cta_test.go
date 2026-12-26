package tool

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

// The pane lanes resolve to negative tab ids; cta_enumerate rides the same
// merged dispatcher as browser_*, so a pane tab is a first-class target.
func TestCTAEnumerateDrivesAPaneTab(t *testing.T) {
	paneTab := int64(-2)
	fake := &fakeDispatcher{
		status: browser.Status{
			Connected: true,
			Tabs: []browser.TabInfo{
				{ID: 5, URL: "https://other.example", Granted: false},
				{ID: paneTab, URL: "https://shop.example/cart", Granted: true, Browser: "chromium", BrowserID: "pane"},
			},
		},
		data: measuredPayload(),
	}
	res, err := execBrowser(t, CTAEnumerateTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("cta_enumerate on pane tab: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].tab == nil || *fake.calls[0].tab != paneTab {
		t.Fatalf("dispatched to %+v, want the pane tab %d", fake.calls, paneTab)
	}
	if !strings.Contains(res.Output, "2 CTAs in view") {
		t.Errorf("output = %q, want the measured enumeration", res.Output)
	}
}

// A rectless reply from a pane tab is not an old extension: the remedy
// names the browser_snapshot/rects path instead of chrome://extensions.
func TestCTAEnumeratePaneRectlessNamesPaneRemedy(t *testing.T) {
	paneTab := int64(-2)
	fake := &fakeDispatcher{
		status: browser.Status{Connected: true, Tabs: []browser.TabInfo{{ID: paneTab, Granted: true, Browser: "chromium", BrowserID: "pane"}}},
		data: map[string]any{
			"url":      "https://shop.example/cart",
			"elements": []any{map[string]any{"ref": 1.0, "tag": "button", "text": "Checkout", "selector": "#checkout"}},
		},
	}
	res, err := execBrowser(t, CTAEnumerateTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("cta_enumerate: %v", err)
	}
	if !strings.Contains(res.Output, "built-in pane") || strings.Contains(res.Output, "chrome://extensions") {
		t.Errorf("output = %q, want the pane remedy without the extension update text", res.Output)
	}
	if res.Metadata["error"] != true {
		t.Errorf("metadata = %v, want the error flag", res.Metadata)
	}
}

func measuredPayload() map[string]any {
	return map[string]any{
		"url":   "https://shop.example/cart",
		"title": "Your cart",
		"viewport": map[string]any{
			"w": 1280.0, "h": 800.0, "scrollX": 0.0, "scrollY": 420.0,
		},
		"elements": []any{
			map[string]any{
				"ref": 3.0, "tag": "a", "tn": "a", "text": "Size guide",
				"selector": "#size-guide", "href": "/size-guide",
				"rect": map[string]any{"x": 1010.0, "y": 196.0, "w": 70.0, "h": 18.0},
			},
			map[string]any{
				"ref": 4.0, "tag": "button", "tn": "button", "text": "Checkout",
				"selector": "#checkout", "disabled": true,
				"rect": map[string]any{"x": 1010.0, "y": 240.0, "w": 140.0, "h": 44.0},
			},
		},
	}
}

func TestCTAEnumerateSchemaNamesTheTabOnly(t *testing.T) {
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(CTAEnumerateTool{}.Parameters(), &schema); err != nil {
		t.Fatalf("cta_enumerate parameters are not valid JSON: %v", err)
	}
	if _, ok := schema.Properties["tab"]; !ok {
		t.Error("cta_enumerate schema has no tab — the agent cannot name the active tab")
	}
	for _, gone := range []string{"sourcePath", "viewportW", "viewportH", "mockProps", "platform", "screenId"} {
		if _, ok := schema.Properties[gone]; ok {
			t.Errorf("cta_enumerate schema still carries %q from the discarded standalone-boot contract", gone)
		}
	}
}

func TestCTAEnumerateReadsTheLiveTabInOneMeasuredSnapshot(t *testing.T) {
	granted := int64(7)
	fake := &fakeDispatcher{
		status: browser.Status{
			Connected: true,
			Tabs: []browser.TabInfo{
				{ID: 5, URL: "https://other.example", Granted: false},
				{ID: granted, URL: "https://shop.example/cart", Granted: true},
			},
		},
		data: measuredPayload(),
	}
	res, err := execBrowser(t, CTAEnumerateTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("cta_enumerate: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("dispatched %d ops, want exactly one batched snapshot: %+v", len(fake.calls), fake.calls)
	}
	call := fake.calls[0]
	if call.op != browser.OpSnapshot {
		t.Errorf("op = %q, want %q", call.op, browser.OpSnapshot)
	}
	if call.tab == nil || *call.tab != granted {
		t.Errorf("tab = %v, want the last granted tab %d", call.tab, granted)
	}
	if call.args["rects"] != true || call.args["viewportOnly"] != true {
		t.Errorf("args = %v, want rects+viewportOnly", call.args)
	}

	for _, want := range []string{
		"url https://shop.example/cart",
		"title Your cart",
		"viewport 1280x800 scrolled +0+420",
		"2 CTAs in view",
		`[3] link "Size guide"`,
		"center 1045,205",
		`[4] button "Checkout" disabled`,
		"center 1080,262",
		"browser_click ref:<n>",
	} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("output missing %q:\n%s", want, res.Output)
		}
	}
	if res.Metadata["count"] != 2 || res.Metadata["tab"] != granted {
		t.Errorf("metadata = %v, want count 2 on tab %d", res.Metadata, granted)
	}
}

func TestCTAEnumerateUsesAnExplicitTab(t *testing.T) {
	tab := int64(11)
	fake := &fakeDispatcher{
		status: browser.Status{Connected: true, Tabs: []browser.TabInfo{{ID: 7, Granted: true}, {ID: tab, Granted: true}}},
		data:   measuredPayload(),
	}
	if _, err := execBrowser(t, CTAEnumerateTool{Disp: fake}, map[string]any{"tab": tab}); err != nil {
		t.Fatalf("cta_enumerate: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].tab == nil || *fake.calls[0].tab != tab {
		t.Fatalf("dispatched to %+v, want the explicit tab %d", fake.calls, tab)
	}
}

func TestCTAEnumerateRefusesWhenUnpaired(t *testing.T) {
	fake := &fakeDispatcher{}
	res, err := execBrowser(t, CTAEnumerateTool{Disp: fake}, nil)
	assertUnpaired(t, res, err, "cta_enumerate")
	if len(fake.calls) != 0 {
		t.Errorf("dispatched %d ops while unpaired, want none", len(fake.calls))
	}
}

// A measured snapshot is the whole contract: an older paired build answers
// with selectors but no rects, and the tool must name the update instead of
// reporting every CTA at 0,0.
func TestCTAEnumerateNamesTheExtensionUpdateRemedy(t *testing.T) {
	fake := &fakeDispatcher{
		status: browser.Status{Connected: true, Tabs: []browser.TabInfo{{ID: 7, Granted: true}}},
		data: map[string]any{
			"url":   "https://shop.example/cart",
			"title": "Your cart",
			"elements": []any{
				map[string]any{"ref": 1.0, "tag": "button", "text": "Checkout", "selector": "#checkout"},
			},
		},
	}
	res, err := execBrowser(t, CTAEnumerateTool{Disp: fake}, nil)
	if err != nil {
		t.Fatalf("cta_enumerate: %v", err)
	}
	if !strings.Contains(res.Output, "1.4.0") || !strings.Contains(res.Output, "chrome://extensions") {
		t.Errorf("output = %q, want the extension update remedy", res.Output)
	}
	if res.Metadata["error"] != true {
		t.Errorf("metadata = %v, want the error flag", res.Metadata)
	}
}
