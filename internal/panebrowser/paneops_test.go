package panebrowser

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePaneDriver is a scripted paneDriver: evalJSON answers are keyed by a
// substring of the expression, calls are recorded. It pins the Go side of the
// extension contract (ref resolution, stale/drift refusals, click option
// parsing, select/upload arg validation) without a live browser; the JS
// itself is verified by panel_probe.go against real headless Chrome and by
// the extension's own pipeline harness for the shared expressions.
type fakePaneDriver struct {
	evals    map[string]map[string]any // substring -> canned evalJSON reply
	evalErr  error
	results  map[string]map[string]any // substring -> canned evalResult reply
	calls    []string
	callCtx  []context.Context // context each call was made with (deadline pins)
	callErr  map[string]error
	scaleV   float64
	tabs     []int64
	snapJSON string
	dialog   bool
}

func (f *fakePaneDriver) evalJSON(_ context.Context, expr string) (map[string]any, error) {
	if f.evalErr != nil {
		return nil, f.evalErr
	}
	for sub, reply := range f.evals {
		if strings.Contains(expr, sub) {
			return reply, nil
		}
	}
	return map[string]any{}, nil
}

func (f *fakePaneDriver) evalResult(_ context.Context, expr string, _ bool) (map[string]any, error) {
	for sub, reply := range f.results {
		if strings.Contains(expr, sub) {
			return reply, nil
		}
	}
	if f.snapJSON != "" {
		return map[string]any{"result": map[string]any{"value": f.snapJSON}}, nil
	}
	return map[string]any{}, nil
}

func (f *fakePaneDriver) call(ctx context.Context, method string, _ map[string]any) (map[string]any, error) {
	f.calls = append(f.calls, method)
	f.callCtx = append(f.callCtx, ctx)
	if err, ok := f.callErr[method]; ok {
		return nil, err
	}
	return map[string]any{}, nil
}

func (f *fakePaneDriver) scale() float64 {
	if f.scaleV == 0 {
		return 0
	}
	return f.scaleV
}

func (f *fakePaneDriver) tabIDs(context.Context) []int64 { return f.tabs }

func (f *fakePaneDriver) surface() map[string]any { return map[string]any{"pane": true} }

func (f *fakePaneDriver) dialogOpen(string) bool { return f.dialog }

func TestPaneSnapshotStoresRefsAndStaleRefusals(t *testing.T) {
	drv := &fakePaneDriver{}
	drv.snapJSON = `{"url":"http://x/","title":"T","viewport":{"w":1280,"h":800},"elements":[` +
		`{"ref":1,"tag":"button","tn":"button","text":"Go","selector":"#go"},` +
		`{"ref":2,"tag":"input","tn":"input","text":"Email","selector":"#email"}],"truncated":false}`
	st := newPaneOpState()
	res, err := paneSnapshotOp(context.Background(), drv, st, "tab1", -2, map[string]any{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if res["url"] != "http://x/" || res["tabId"] != int64(-2) {
		t.Errorf("snapshot header = %v", res["url"])
	}
	snap := st.snap("tab1")
	if snap == nil || len(snap.refs) != 2 || snap.refs[1].selector != "#go" || snap.refs[2].tag != "input" {
		t.Fatalf("stored refs = %+v", snap)
	}
	// Unknown ref: stale, like the extension.
	if _, err := resolvePaneSel(st, "tab1", map[string]any{"ref": float64(9)}, "ref", "selector"); err == nil || !strings.Contains(err.Error(), paneStaleMsg) {
		t.Errorf("unknown ref err = %v, want stale", err)
	}
	// Direct selector wins over ref (extension precedence).
	r, err := resolvePaneSel(st, "tab1", map[string]any{"ref": float64(9), "selector": "#direct"}, "ref", "selector")
	if err != nil || r.selector != "#direct" || r.fromRef {
		t.Errorf("direct selector = %+v, %v", r, err)
	}
	// No snapshot at all: stale.
	if _, err := resolvePaneSel(st, "nope", map[string]any{"ref": float64(1)}, "ref", "selector"); err == nil {
		t.Error("ref with no snapshot must refuse")
	}
	// Neither ref nor selector.
	if _, err := resolvePaneSel(st, "tab1", map[string]any{}, "ref", "selector"); err == nil || !strings.Contains(err.Error(), "ref or selector") {
		t.Errorf("missing target err = %v", err)
	}
}

func TestPaneClickOptionParsing(t *testing.T) {
	if _, err := parseClickOptsPane(map[string]any{"button": "banana"}); err == nil || !strings.Contains(err.Error(), "unsupported button: banana (left, right, middle)") {
		t.Errorf("bad button err = %v", err)
	}
	if _, err := parseClickOptsPane(map[string]any{"clicks": float64(3)}); err == nil || !strings.Contains(err.Error(), "unsupported clicks") {
		t.Errorf("bad clicks err = %v", err)
	}
	if _, err := parseClickOptsPane(map[string]any{"clicks": float64(1.5)}); err == nil {
		t.Error("fractional clicks must refuse")
	}
	if _, err := parseClickOptsPane(map[string]any{"modifiers": []any{"banana"}}); err == nil || !strings.Contains(err.Error(), "unsupported modifier") {
		t.Errorf("bad modifier err = %v", err)
	}
	opts, err := parseClickOptsPane(map[string]any{"button": "RIGHT", "clicks": float64(2), "modifiers": []any{"cmd", "shift"}})
	if err != nil || opts.button != "right" || opts.clicks != 2 || opts.modifiers != paneModBits["meta"]|paneModBits["shift"] {
		t.Errorf("parsed opts = %+v, %v", opts, err)
	}
}

func TestPaneAimRefusals(t *testing.T) {
	res := paneResolution{selector: "#go"}
	cases := []struct {
		name string
		aim  map[string]any
		want string
	}{
		{"drift", map[string]any{"found": false, "drift": true, "tag": "a", "text": "Other"}, paneStaleMsg},
		{"offscreen", map[string]any{"found": false, "offscreen": true}, "completely outside the viewport"},
		{"miss", map[string]any{"found": false}, "no element matched selector: #go"},
		{"blocked", map[string]any{"found": true, "x": 1.0, "y": 2.0, "blocked": true, "hitTag": "div", "hitText": "盖"}, "blocked by overlay: div"},
	}
	for _, tc := range cases {
		drv := &fakePaneDriver{evals: map[string]map[string]any{"elementFromPoint": tc.aim}}
		_, err := aimPane(context.Background(), drv, res, false)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want containing %q", tc.name, err, tc.want)
		}
	}
	// A ref miss names stale, not the selector.
	drv := &fakePaneDriver{evals: map[string]map[string]any{"elementFromPoint": {"found": false}}}
	_, err := aimPane(context.Background(), drv, paneResolution{selector: "#go", fromRef: true}, false)
	if err == nil || !strings.Contains(err.Error(), paneStaleMsg) {
		t.Errorf("ref miss err = %v, want stale", err)
	}
}

func TestPaneSelectPickValidation(t *testing.T) {
	if _, _, err := paneSelectPick(map[string]any{"value": "a", "label": "b"}); err == nil {
		t.Error("two picks must refuse")
	}
	if _, _, err := paneSelectPick(map[string]any{"index": float64(-1)}); err == nil {
		t.Error("negative index must refuse")
	}
	kind, want, err := paneSelectPick(map[string]any{})
	if err != nil || kind != "index" || want != 0 {
		t.Errorf("default pick = %s %v %v", kind, want, err)
	}
	kind, want, err = paneSelectPick(map[string]any{"value": "x"})
	if err != nil || kind != "value" || want != "x" {
		t.Errorf("value pick = %s %v %v", kind, want, err)
	}
}

func TestPaneUploadValidation(t *testing.T) {
	drv := &fakePaneDriver{evals: map[string]map[string]any{"isFile": {"found": true, "isFile": true}}}
	st := newPaneOpState()
	// One absolute path + a direct selector: reaches setFileInputFiles.
	drv.results = map[string]map[string]any{"return q(": {"result": map[string]any{"objectId": "obj-1"}}}
	res, err := paneUploadOp(context.Background(), drv, st, "t", -2, map[string]any{
		"selector": "#f", "files": []any{"/tmp/a.txt"},
	})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if res["count"] != float64(1) {
		t.Errorf("upload count = %v", res["count"])
	}
	for _, bad := range []map[string]any{
		{"selector": "#f"},
		{"selector": "#f", "files": []any{}},
		{"selector": "#f", "files": []any{"relative.txt"}},
	} {
		if _, err := paneUploadOp(context.Background(), drv, st, "t", -2, bad); err == nil || !strings.Contains(err.Error(), "1..10 absolute paths") {
			t.Errorf("bad files %v err = %v", bad, err)
		}
	}
	// Not a file input.
	drv2 := &fakePaneDriver{evals: map[string]map[string]any{"isFile": {"found": true, "isFile": false}}}
	if _, err := paneUploadOp(context.Background(), drv2, st, "t", -2, map[string]any{"selector": "#f", "files": []any{"/tmp/a.txt"}}); err == nil || !strings.Contains(err.Error(), "not a file input") {
		t.Errorf("non-file err = %v", err)
	}
}

func TestPaneWaitValidationAndClamps(t *testing.T) {
	drv := &fakePaneDriver{evals: map[string]map[string]any{"LIMIT": {"found": true, "elapsedMs": 42.0, "url": "http://x/", "title": "T"}}}
	res, err := paneWaitOp(context.Background(), drv, -2, map[string]any{"text": "hi"})
	if err != nil || res["found"] != true || res["elapsedMs"] != float64(42) {
		t.Errorf("wait = %v, %v", res, err)
	}
	if _, err := paneWaitOp(context.Background(), drv, -2, map[string]any{}); err == nil || !strings.Contains(err.Error(), "wait requires selector or text") {
		t.Errorf("empty wait err = %v", err)
	}
}

func TestPaneTemplatesCarryExtensionContract(t *testing.T) {
	// The generated templates must be the extension's expressions: the same
	// resolver/label/signature helpers and sentinel slots, filled by JSON.
	snap := snapshotExpr("Go", 5, true, false, map[string]any{"x": float64(3)})
	for _, want := range []string{"const QN = \"go\"", "const LIM = 5", "WANT_RECT = true", "VONLY = false", "const SX = 3", "function qIn", "function selOf", "SNAP_Q"} {
		if !strings.Contains(snap, want) {
			t.Errorf("snapshot expr missing %q", want)
		}
	}
	aim := aimExpr("#a>b", "button", "Go", true)
	for _, want := range []string{`q("#a>b")`, `"button"`, `"Go"`, "sig()", "elementFromPoint"} {
		if !strings.Contains(aim, want) {
			t.Errorf("aim expr missing %q", want)
		}
	}
	if strings.Contains(aim, "__SEL__") || strings.Contains(aim, "__TAG__") {
		t.Error("aim expr still carries sentinels")
	}
	if got := aimExpr("#x", "", "", false); strings.Contains(got, "sig: sig()") {
		t.Error("no-sig aim must not read the signature")
	}
	// Every template parses as JS syntax-wise enough for our purposes: the
	// builders never leave a __TOKEN__ behind.
	for name, tmpl := range map[string]string{
		"readBack":  fillTmpl(paneReadBackTmpl, "__SEL__", jsStr("#i")),
		"prepareT":  fillTmpl(panePrepareTypeTrueTmpl, "__SEL__", jsStr("#i")),
		"prepareF":  fillTmpl(panePrepareTypeFalseTmpl, "__SEL__", jsStr("#i")),
		"select":    fillTmpl(paneSelectTmpl, "__SEL__", jsStr("#s"), "__KIND__", jsStr("value"), "__VAL__", jsRaw("v")),
		"upload":    fillTmpl(paneUploadProbeTmpl, "__SEL__", jsStr("#f")),
		"wait":      waitExpr("#x", "y", 100, 50),
		"postClick": panePostClickTmpl,
		"center":    paneViewportCenterTmpl,
	} {
		if strings.Contains(tmpl, "__SEL__") || strings.Contains(tmpl, "__KIND__") {
			t.Errorf("%s template still carries a sentinel", name)
		}
	}
	// Templates are valid JSON-stringifiable Go strings (they compiled); the
	// snapshot template round-trips through Go string equality with a fresh
	// generation is exercised by gen_paneops.py, not here.
	if !strings.Contains(paneQSource, "function qIn") || !strings.Contains(paneQSource, "function q(") {
		t.Error("Q_SOURCE template lost its resolver")
	}
}

func TestPaneCharKeyFor(t *testing.T) {
	for ch, wantShift := range map[string]bool{"a": false, "A": true, "5": false, "!": true, " ": false, "?": true} {
		k, _, ok := paneCharKeyFor(ch)
		if !ok || k.shift != wantShift {
			t.Errorf("charKeyFor(%q) = %+v ok=%v shift=%v", ch, k, ok, wantShift)
		}
	}
	if _, _, ok := paneCharKeyFor("é"); ok {
		t.Error("unmapped char must fall back to insertText")
	}
}

func TestPaneCaptureRingsAndGate(t *testing.T) {
	c := newPaneCapture()
	// Network: requestWillBeSent url rides params.request.url (the extension
	// trap), responseReceived fills status, loadingFinished sets duration.
	c.netEvent("t1", "Network.requestWillBeSent", map[string]any{"requestId": "r1", "type": "Document", "timestamp": 1.0, "request": map[string]any{"url": "http://x/a", "method": "GET"}})
	c.netEvent("t1", "Network.responseReceived", map[string]any{"requestId": "r1", "response": map[string]any{"status": float64(200), "statusText": "OK", "mimeType": "text/html"}})
	c.netEvent("t1", "Network.loadingFinished", map[string]any{"requestId": "r1", "timestamp": 1.25, "encodedDataLength": float64(99)})
	out, err := c.networkOp(context.Background(), captureCaller{}, "t1", -2, map[string]any{})
	if err != nil {
		t.Fatalf("networkOp: %v", err)
	}
	entries, _ := out["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("entries = %v", out)
	}
	e := entries[0].(map[string]any)
	if e["url"] != "http://x/a" || e["status"] != float64(200) || e["durationMs"] != float64(250) {
		t.Errorf("net entry = %v", e)
	}
	// Console: millisecond timestamp (not ×1000 — the 58890 trap).
	ts, _ := json.Marshal(map[string]any{"timestamp": float64(1700000000000)})
	_ = ts
	e2, ok := paneConsoleFromEvent("Runtime.consoleAPICalled", map[string]any{
		"timestamp": float64(1700000000000), "type": "log",
		"args": []any{map[string]any{"type": "string", "value": "hello"}},
	})
	if !ok || e2.Text != "hello" || !strings.Contains(e2.At, "2023-11-14T22:13:20") {
		t.Errorf("console entry = %+v", e2)
	}
	// Dialog gate refuses other ops with the dialog named.
	c.dialogs["t1"] = &paneDialog{Type: "confirm", Message: "Sure?"}
	if err := c.checkDialogGate("t1"); err == nil || !strings.Contains(err.Error(), "confirm") {
		t.Errorf("dialog gate err = %v", err)
	}
	if err := c.checkDialogGate("other"); err != nil {
		t.Errorf("other tab gated: %v", err)
	}
	// Bounded rings: 305 pushes keep the newest 300.
	for i := 0; i < 305; i++ {
		c.pushConsole("t2", paneConsoleEntry{Text: "x"})
	}
	if n := len(c.console["t2"]); n != paneCaptureMax {
		t.Errorf("console ring len = %d, want %d", n, paneCaptureMax)
	}
}

// Low: fillTmpl substitutes in one pass — a value that itself contains a later
// placeholder (__LIM__, __RECTS__, ...) is kept verbatim, not rewritten inside
// the substituted text.
func TestFillTmplSinglePass(t *testing.T) {
	got := fillTmpl("q=__Q__ lim=__LIM__ rects=__RECTS__",
		"__Q__", "search __LIM__ __RECTS__",
		"__LIM__", "5",
		"__RECTS__", "true")
	want := "q=search __LIM__ __RECTS__ lim=5 rects=true"
	if got != want {
		t.Errorf("fillTmpl = %q, want %q", got, want)
	}
	// Real builder: a selector naming a later placeholder survives jsStr into
	// the aim expression (previously __TEXT__ inside the selector became "Go").
	aim := aimExpr(`a[data-x="__TEXT__"]`, "button", "Go", true)
	if !strings.Contains(aim, "__TEXT__") {
		t.Error("aimExpr rewrote a later placeholder inside the substituted selector")
	}
	if !strings.Contains(aim, `"Go"`) {
		t.Error("aimExpr lost the expectText substitution")
	}
	if got := fillTmpl("no slots", "__SEL__", "x"); got != "no slots" {
		t.Errorf("untouched template = %q", got)
	}
}

// Low: the deferred Emulation.clearDeviceMetricsOverride after a viewport
// snapshot must carry a bounded context, not context.Background().
func TestPaneSnapshotViewportClearBounded(t *testing.T) {
	drv := &fakePaneDriver{snapJSON: `{"url":"http://x/","title":"T","viewport":{"w":800,"h":600},"elements":[]}`}
	st := newPaneOpState()
	if _, err := paneSnapshotOp(context.Background(), drv, st, "tab1", -2, map[string]any{
		"viewport": map[string]any{"w": float64(800), "h": float64(600)},
	}); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	found := false
	for i, m := range drv.calls {
		if m != "Emulation.clearDeviceMetricsOverride" {
			continue
		}
		found = true
		if i >= len(drv.callCtx) || drv.callCtx[i] == nil {
			t.Fatalf("no context recorded for %s", m)
		}
		deadline, ok := drv.callCtx[i].Deadline()
		if !ok {
			t.Error("emulation clear call has no deadline (unbounded context)")
		}
		if ok && time.Until(deadline) > 10*time.Second {
			t.Errorf("emulation clear deadline is %v away, want a short bound", time.Until(deadline))
		}
	}
	if !found {
		t.Fatalf("calls = %v, want Emulation.clearDeviceMetricsOverride", drv.calls)
	}
}

func completedDownload(c *paneCapture, guid, url, name string) {
	c.ingest("t1", "Page.downloadWillBegin", map[string]any{"guid": guid, "url": url, "suggestedFilename": name})
	c.ingest("t1", "Page.downloadProgress", map[string]any{"guid": guid, "state": "completed", "totalBytes": float64(10), "receivedBytes": float64(10)})
}

// M4: downloadOp reports the download its trigger started, never an unrelated
// earlier entry that is already in the ring (and already completed).
func TestPaneDownloadOpPicksTriggeredDownload(t *testing.T) {
	c := newPaneCapture()
	completedDownload(c, "old", "https://x/old.bin", "old.bin")
	caller := captureCaller{
		call: func(context.Context, string, string, map[string]any) (map[string]any, error) {
			return map[string]any{}, nil
		},
		trigger: func(_ context.Context, url, filename string) error {
			c.ingest("t1", "Page.downloadWillBegin", map[string]any{"guid": "new", "url": url, "suggestedFilename": "new.bin"})
			c.ingest("t1", "Page.downloadProgress", map[string]any{"guid": "new", "state": "completed", "totalBytes": float64(100), "receivedBytes": float64(100)})
			return nil
		},
	}
	out, err := c.downloadOp(context.Background(), caller, "t1", -2, map[string]any{"url": "https://x/new.bin", "waitMs": float64(500)})
	if err != nil {
		t.Fatalf("downloadOp: %v", err)
	}
	if out["guid"] != "new" || out["state"] != "completed" || out["fileSize"] != float64(100) {
		t.Fatalf("picked %v (guid=%v state=%v), want the new download", out, out["guid"], out["state"])
	}
	if out["url"] != "https://x/new.bin" {
		t.Errorf("url = %v", out["url"])
	}
}

// M4: when the trigger starts nothing, an earlier completed download must not
// be reported as the result — the op answers state "unknown".
func TestPaneDownloadOpIgnoresPriorDownloadWhenNoneStarts(t *testing.T) {
	c := newPaneCapture()
	completedDownload(c, "old", "https://x/old.bin", "old.bin")
	caller := captureCaller{
		call: func(context.Context, string, string, map[string]any) (map[string]any, error) {
			return map[string]any{}, nil
		},
		trigger: func(context.Context, string, string) error { return nil },
	}
	out, err := c.downloadOp(context.Background(), caller, "t1", -2, map[string]any{"url": "https://x/never.bin", "waitMs": float64(50)})
	if err != nil {
		t.Fatalf("downloadOp: %v", err)
	}
	if out["state"] != "unknown" || out["guid"] != "" {
		t.Fatalf("picked a prior download: %v", out)
	}
}

// M4: a download of the requested URL that was already in the ring is still
// accepted (guid matches by url), and its progress is followed to completion.
func TestPaneDownloadOpAcceptsSameURLProgress(t *testing.T) {
	c := newPaneCapture()
	c.ingest("t1", "Page.downloadWillBegin", map[string]any{"guid": "same", "url": "https://x/same.bin", "suggestedFilename": "same.bin"})
	caller := captureCaller{
		call: func(context.Context, string, string, map[string]any) (map[string]any, error) {
			return map[string]any{}, nil
		},
		trigger: func(context.Context, string, string) error {
			c.ingest("t1", "Page.downloadProgress", map[string]any{"guid": "same", "state": "completed", "totalBytes": float64(42), "receivedBytes": float64(42)})
			return nil
		},
	}
	out, err := c.downloadOp(context.Background(), caller, "t1", -2, map[string]any{"url": "https://x/same.bin", "waitMs": float64(500)})
	if err != nil {
		t.Fatalf("downloadOp: %v", err)
	}
	if out["guid"] != "same" || out["state"] != "completed" || out["fileSize"] != float64(42) {
		t.Fatalf("same-url download = %v", out)
	}
}

// Low (race): net/console/download out() reads run on entries that ingest keeps
// mutating on the CDP reader goroutine. Pin every read under c.mu: run the
// readers concurrently with a writer and let -race judge.
func TestPaneCaptureConcurrentReadAndIngest(t *testing.T) {
	c := newPaneCapture()
	caller := captureCaller{
		call: func(context.Context, string, string, map[string]any) (map[string]any, error) {
			return map[string]any{"body": "ok"}, nil
		},
		trigger: func(_ context.Context, url, filename string) error {
			c.ingest("t1", "Page.downloadWillBegin", map[string]any{"guid": "g1", "url": url, "suggestedFilename": "a.bin"})
			c.ingest("t1", "Page.downloadProgress", map[string]any{"guid": "g1", "state": "inProgress", "totalBytes": float64(100), "receivedBytes": float64(1)})
			return nil
		},
	}
	c.ingest("t1", "Network.requestWillBeSent", map[string]any{"requestId": "r1", "type": "Document", "timestamp": float64(1), "request": map[string]any{"url": "https://x/a", "method": "GET"}})
	c.ingest("t1", "Runtime.consoleAPICalled", map[string]any{"timestamp": float64(1700000000000), "type": "log", "args": []any{map[string]any{"type": "string", "value": "hi"}}})
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			c.ingest("t1", "Network.responseReceived", map[string]any{"requestId": "r1", "response": map[string]any{"status": float64(200), "statusText": "OK", "mimeType": "text/html", "encodedDataLength": float64(i)}})
			c.ingest("t1", "Network.loadingFinished", map[string]any{"requestId": "r1", "timestamp": float64(2), "encodedDataLength": float64(i)})
			c.ingest("t1", "Page.downloadProgress", map[string]any{"guid": "g1", "state": "inProgress", "totalBytes": float64(100), "receivedBytes": float64(i % 50)})
			c.ingest("t1", "Runtime.consoleAPICalled", map[string]any{"timestamp": float64(1700000000000 + i), "type": "log", "args": []any{map[string]any{"type": "string", "value": "hi"}}})
			runtime.Gosched()
		}
	}()
	ctx := context.Background()
	for i := 0; i < 30; i++ {
		if _, err := c.networkOp(ctx, caller, "t1", -2, map[string]any{}); err != nil {
			t.Fatalf("network list: %v", err)
		}
		if _, err := c.networkOp(ctx, caller, "t1", -2, map[string]any{"requestId": "r1"}); err != nil {
			t.Fatalf("network entry: %v", err)
		}
		if _, err := c.consoleOp("t1", -2, map[string]any{}); err != nil {
			t.Fatalf("console: %v", err)
		}
		out, err := c.downloadOp(ctx, caller, "t1", -2, map[string]any{"url": "https://x/a.bin", "waitFor": "started", "waitMs": float64(100)})
		if err != nil {
			t.Fatalf("download: %v", err)
		}
		if out["guid"] != "g1" {
			t.Fatalf("download guid = %v, want g1", out["guid"])
		}
	}
	close(stop)
	wg.Wait()
}

var _ = errors.New
