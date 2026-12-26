package panebrowser

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
)

// TestDesktopLive drives a REAL running desktop shell's control bridge with the
// agent-side Desktop client: set OGCODE_DESKTOP_CONTROL_URL=http://127.0.0.1:<port>
// (the control port `ogcode app` picks) and run
//
//	OGCODE_DESKTOP_CONTROL_URL=... go test ./internal/panebrowser/ -run TestDesktopLive -v
//
// It is the live counterpart to TestDesktopDispatchOverControlBridge, which
// uses a fake bridge. Gated so ordinary test runs never require Electron.
func TestDesktopLive(t *testing.T) {
	control := os.Getenv("OGCODE_DESKTOP_CONTROL_URL")
	if control == "" {
		t.Skip("set OGCODE_DESKTOP_CONTROL_URL=http://127.0.0.1:<control-port>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	const sid = "ses_desktop_live"
	d := NewDesktop(control, nil)

	if _, err := d.Ensure(ctx, sid); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if _, err := d.Dispatch(ctx, sid, browser.OpNavigate, nil, map[string]any{"url": "https://example.com/"}); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	var text string
	for attempt := 0; attempt < 30; attempt++ {
		content, err := d.Dispatch(ctx, sid, browser.OpContent, nil, nil)
		if err != nil {
			t.Fatalf("content: %v", err)
		}
		text, _ = content["text"].(string)
		if strings.Contains(text, "This domain is for use in documentation examples") {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !strings.Contains(text, "This domain is for use in documentation examples") {
		t.Fatalf("content missing example.com text: %q", text[:min(200, len(text))])
	}
	shot, err := d.Dispatch(ctx, sid, browser.OpScreenshot, nil, nil)
	if err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	b64, _ := shot["base64"].(string)
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) < 1000 {
		t.Fatalf("screenshot bad: len=%d err=%v", len(raw), err)
	}
	ev, err := d.Dispatch(ctx, sid, browser.OpEvaluate, nil, map[string]any{"expression": "document.title", "awaitPromise": false})
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	t.Logf("desktop live: title=%v screenshot=%d bytes", ev["value"], len(raw))

	first, err := d.State(ctx, sid)
	if err != nil || len(first.Tabs) == 0 {
		t.Fatalf("state: %+v err=%v", first, err)
	}
	nt, err := d.Dispatch(ctx, sid, browser.OpTab, nil, map[string]any{"action": "newTab"})
	if err != nil {
		t.Fatalf("newTab: %v", err)
	}
	if st, _ := d.State(ctx, sid); len(st.Tabs) < 2 || st.Active == first.Active {
		t.Fatalf("after newTab state = %+v (new tab result %v)", st, nt)
	}
	if _, err := d.Dispatch(ctx, sid, browser.OpTab, nil, map[string]any{"action": "close"}); err != nil {
		t.Fatalf("close: %v", err)
	}
	if st, _ := d.State(ctx, sid); len(st.Tabs) != len(first.Tabs) {
		t.Fatalf("after close state = %+v, want %d tabs", st, len(first.Tabs))
	}
}
