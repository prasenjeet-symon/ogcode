package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/prasenjeet-symon/ogcode/internal/browser"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

type ctaOpRecord struct {
	op   string
	tab  *int64
	args map[string]any
}

// serveCTAOps answers the bridge the way the paired extension does: it records
// each op and replies with one measured snapshot.
func serveCTAOps(t *testing.T, conn *websocket.Conn, seen chan<- ctaOpRecord, payload map[string]any) {
	t.Helper()
	ctx := context.Background()
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var f struct {
			Type string         `json:"type"`
			ID   string         `json:"id"`
			Op   string         `json:"op"`
			Tab  *int64         `json:"tab"`
			Args map[string]any `json:"args"`
		}
		if json.Unmarshal(data, &f) != nil || f.Type != "op" {
			continue
		}
		seen <- ctaOpRecord{op: f.Op, tab: f.Tab, args: f.Args}
		buf, _ := json.Marshal(map[string]any{"type": "result", "id": f.ID, "ok": true, "data": payload})
		if err := conn.Write(ctx, websocket.MessageText, buf); err != nil {
			return
		}
	}
}

// TestCTAEnumerateDrivesThePairedLiveTab pins the wiring end to end: the tool
// reaches the real bridge, sends exactly one snapshot op with rects and
// viewportOnly to the granted tab, and renders the measured CTAs.
func TestCTAEnumerateDrivesThePairedLiveTab(t *testing.T) {
	srv := newTestServer(t)
	srv.browserBridge = browser.New()
	live := httptest.NewServer(srv.routes())
	defer live.Close()

	dialCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, "ws"+strings.TrimPrefix(live.URL, "http")+"/api/browser/bridge?token="+srv.browserBridge.Token(), &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{browserTestOrigin}},
	})
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		t.Fatalf("dial bridge: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "bye")

	payload := map[string]any{
		"url":   "https://shop.example/cart",
		"title": "Your cart",
		"viewport": map[string]any{
			"w": 1280.0, "h": 800.0, "scrollX": 0.0, "scrollY": 420.0,
		},
		"elements": []any{
			map[string]any{
				"ref": 9.0, "tag": "button", "tn": "button", "text": "Checkout",
				"selector": "#checkout",
				"rect":     map[string]any{"x": 1010.0, "y": 240.0, "w": 140.0, "h": 44.0},
			},
		},
	}
	seen := make(chan ctaOpRecord, 8)
	go serveCTAOps(t, conn, seen, payload)

	hello := `{"type":"hello","version":1,"tabs":[{"id":7,"url":"https://shop.example/cart","title":"Cart","granted":true}]}`
	if err := conn.Write(context.Background(), websocket.MessageText, []byte(hello)); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	browserWaitStatus(t, live.URL, true)

	res, err := (tool.CTAEnumerateTool{Disp: srv.browserBridge}).Execute(context.Background(), json.RawMessage(`{}`), tool.Context{})
	if err != nil {
		t.Fatalf("cta_enumerate: %v", err)
	}
	var got ctaOpRecord
	select {
	case got = <-seen:
	case <-time.After(3 * time.Second):
		t.Fatal("the extension never received an op")
	}
	if got.op != browser.OpSnapshot {
		t.Errorf("op = %q, want %q", got.op, browser.OpSnapshot)
	}
	if got.tab == nil || *got.tab != 7 {
		t.Errorf("tab = %v, want the granted tab 7", got.tab)
	}
	if got.args["rects"] != true || got.args["viewportOnly"] != true {
		t.Errorf("args = %v, want rects+viewportOnly", got.args)
	}
	if !strings.Contains(res.Output, `[9] button "Checkout"`) || !strings.Contains(res.Output, "1 CTA in view") {
		t.Errorf("output = %q, want the measured CTA", res.Output)
	}
	if res.Metadata["tab"] != int64(7) {
		t.Errorf("metadata = %v, want tab 7", res.Metadata)
	}
	// Exactly one op: enumeration is one batched measurement, never a rect per
	// element and never a click.
	select {
	case extra := <-seen:
		t.Errorf("unexpected extra op %q — enumeration must be one snapshot", extra.op)
	case <-time.After(100 * time.Millisecond):
	}
}
