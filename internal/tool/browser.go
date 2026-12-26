package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// BrowserDispatcher is the live bridge behind every browser_* tool. A nil
// dispatcher or an unpaired bridge turns each call into a paired-up refusal
// rather than an error.
type BrowserDispatcher = browser.Dispatcher

// browserPairHint is the tail every unpaired browser call carries. Pairing
// is automatic now — the extension picks this server up through the native
// host — so there is no origin or token to paste anywhere; the user's move
// is only to tick allow on the tab they want driven.
const browserPairHint = "To connect it: run `ogcode hub status` to see whether the hub is up, open the ogweb side panel in Chrome, and tick **allow** on the tab you want driven — the extension pairs with this server automatically through the native host, no token to paste."

// unpaired is the refusal shape every browser tool answers when no extension
// is connected. It is a Result, not an error, so the transcript keeps a
// readable instruction instead of a stack trace.
func unpaired(status browser.Status) Result {
	return Result{
		Title: "Browser",
		Output: "The ogcode browser extension is not connected to this server, so the browser cannot be driven yet. " +
			browserPairHint,
		Metadata: map[string]any{"connected": false, "state": statusState(status)},
	}
}

// statusState is the status's own State when the bridge computed one; a
// test double (or a status built by hand) that left it empty computes the
// same value from the fields, so the label never renders blank.
func statusState(st browser.Status) string {
	if st.State != "" {
		return st.State
	}
	switch {
	case !st.Connected:
		return browser.StateNoExtension
	case !st.Greeted:
		return browser.StateAwaitingHello
	case st.GrantedCount() > 0:
		return browser.StateReady
	default:
		return browser.StateGreetedNoGrant
	}
}

// browserLabel is the human name of one browser: "chrome:lgecpjp". A tab a
// direct (pre-hub) pairing announced carries no owner, so the label is empty
// and the renderers drop it rather than print a bare colon.
func browserLabel(kind, id string) string {
	switch {
	case kind == "" && id == "":
		return ""
	case id == "":
		return kind
	case kind == "":
		return id
	default:
		return kind + ":" + id
	}
}

// browserNotes lists the reconnecting browsers, one summary note each: the hub
// holds a browser's last inventory across its reconnect (a Firefox MV3 worker
// restarts every ~30s), so browser_status says so instead of leaving the agent
// to guess why an op just bounced.
func browserNotes(st browser.Status) string {
	var lines []string
	for _, b := range st.Browsers {
		if b.Connected {
			continue
		}
		label := browserLabel(b.Browser, b.BrowserID)
		if label == "" {
			continue
		}
		lines = append(lines, label+" is reconnecting — its worker restarts on its own; retry in a moment")
	}
	return strings.Join(lines, "\n")
}

// browsersBlock is the owner-carrying inventory browser_status prints between
// the summary and the JSON: one segment per browser, then one line per tab.
// Empty when the hello carried no per-browser list (a direct pre-hub pairing).
func browsersBlock(st browser.Status) string {
	if len(st.Browsers) == 0 {
		return ""
	}
	segments := make([]string, 0, len(st.Browsers))
	for _, b := range st.Browsers {
		label := browserLabel(b.Browser, b.BrowserID)
		if label == "" {
			continue
		}
		if b.Version != "" {
			label += " (" + b.Version + ")"
		}
		if !b.Connected {
			label += " reconnecting"
		}
		label += fmt.Sprintf(" — %d %s, %d granted", b.Tabs, tabWord(b.Tabs), b.Granted)
		segments = append(segments, label)
	}
	if len(segments) == 0 {
		return ""
	}
	lines := []string{"Browsers: " + strings.Join(segments, "; ")}
	for i := range st.Tabs {
		lines = append(lines, tabLine(st.Tabs[i]))
	}
	return strings.Join(lines, "\n")
}

// tabLine is one inventory row: the owner-labelled id, its grant state, the
// reconnecting marker when the hub is holding it, and where it points.
func tabLine(t browser.TabInfo) string {
	b := strings.Builder{}
	fmt.Fprintf(&b, "  #%d", t.ID)
	if label := browserLabel(t.Browser, t.BrowserID); label != "" {
		b.WriteString(" " + label)
	}
	if t.Granted {
		b.WriteString(" granted")
	} else {
		b.WriteString(" not granted")
	}
	if t.Available != nil && !*t.Available {
		b.WriteString(" reconnecting")
	}
	switch {
	case t.Title != "" && t.URL != "":
		b.WriteString(" — " + t.Title + " — " + t.URL)
	case t.Title != "":
		b.WriteString(" — " + t.Title)
	case t.URL != "":
		b.WriteString(" — " + t.URL)
	default:
		b.WriteString(" — (url withheld)")
	}
	return b.String()
}

// tabWord pluralises the tab count in the per-browser segment.
func tabWord(n int) string {
	if n == 1 {
		return "tab"
	}
	return "tabs"
}

// availableGrantedCount counts granted tabs a connected browser announced,
// skipping the ones the hub is holding from a browser that is reconnecting.
func availableGrantedCount(st browser.Status) int {
	n := 0
	for i := range st.Tabs {
		t := st.Tabs[i]
		if t.Granted && (t.Available == nil || *t.Available) {
			n++
		}
	}
	return n
}

// statusSummary is the one-line state summary plus the user's next action
// that browser_status always carries, whatever the bridge's state:
// ready to drive, waiting on the hello, waiting on a grant, or not
// connected at all.
func statusSummary(st browser.Status) string {
	// A merged inventory whose default surface is the built-in pane (its
	// Version says so) reads honestly instead of in extension wording.
	if isPaneSurface(st) {
		n := availableGrantedCount(st)
		if n == 0 {
			return "The built-in Browser panel is not ready yet — no Chromium could be launched here, and the extension is not connected. " + browserPairHint
		}
		return fmt.Sprintf("Built-in Browser panel ready (%s): %d pane tab(s) drive with the browser_* tools now. An extension tab is used only when its id is passed explicitly as tab.", orUnknownVersion(st), n)
	}
	switch statusState(st) {
	case browser.StateReady:
		if availableGrantedCount(st) == 0 {
			// Every granted tab belongs to a browser the hub is holding across
			// a reconnect: nothing can be driven yet, so do not claim otherwise.
			return fmt.Sprintf("Extension %s is connected, but its only granted tab(s) belong to a browser that is reconnecting — retry in a moment.", orUnknownVersion(st))
		}
		return fmt.Sprintf("Connected and ready: extension %s, %d tab(s) granted — browser tools can drive them now.", orUnknownVersion(st), st.GrantedCount())
	case browser.StateAwaitingHello:
		return "Connected, but the extension has not said hello yet — its tab inventory is unknown. Wait a moment and call browser_status again; if it stays here, reload the extension in Chrome."
	case browser.StateGreetedNoGrant:
		return fmt.Sprintf("Extension %s is connected, but no tab is granted yet. Open the ogweb side panel and tick **allow** on a tab, then call browser_status again.", orUnknownVersion(st))
	default:
		return "The ogcode browser extension is not connected to this server, so the browser cannot be driven yet. " + browserPairHint
	}
}

// isPaneSurface reports a merged status whose default surface is the
// built-in pane: its Version names the pane/desktop app and it carries
// pane tabs (negative ids).
func isPaneSurface(st browser.Status) bool {
	if st.Version != "built-in pane" && st.Version != "desktop app" {
		return false
	}
	for i := range st.Tabs {
		if st.Tabs[i].ID < 0 {
			return true
		}
	}
	return false
}

// refusesPaneOnlyTabAction reports whether browser_tab's pane-only action
// (newTab, select) would reach the extension surface: either the model named
// an extension tab explicitly, or it named none and the merged status' default
// surface is the extension (a granted extension tab and no pane surface).
// IsPaneSurface covers a cold or running pane and the desktop app — each
// reports a negative pane tab — so their cold-start path keeps dispatching.
func refusesPaneOnlyTabAction(st browser.Status, tab *int64) bool {
	if tab != nil {
		return *tab >= 0
	}
	if !st.Connected || isPaneSurface(st) {
		return false
	}
	for i := range st.Tabs {
		if st.Tabs[i].ID >= 0 && st.Tabs[i].Granted {
			return true
		}
	}
	return false
}

func orUnknownVersion(st browser.Status) string {
	if st.Version == "" {
		return "(unknown version)"
	}
	return st.Version
}

// browserBase carries what the twenty tools share: the dispatcher, the
// session the call belongs to and the args decode.
type browserBase struct {
	disp      BrowserDispatcher
	sessionID session.SessionID
}

// status reads the bridge's state. A nil dispatcher reads as an unpaired
// bridge — zero state, nothing connected — so every tool that talks to it
// refuses through the shared not-connected check instead of panicking on the
// missing bridge. A session-scoped dispatcher (the pane manager) is asked for
// this session's own status.
func (b browserBase) status() browser.Status {
	if b.disp == nil {
		return browser.Status{}
	}
	if b.sessionID != "" {
		if ss, ok := b.disp.(interface {
			StatusForSession(string) browser.Status
		}); ok {
			return ss.StatusForSession(string(b.sessionID))
		}
	}
	return b.disp.Status()
}

// run decodes args, calls the bridge and returns its payload. A call that
// omitted tab drives the last granted tab; a navigate with newTab
// deliberately keeps tab nil — the extension opens its own tab and grants
// it. An optional render func turns the extension payload into a friendlier
// model view; when it declines (ok=false) the payload falls back to pretty
// JSON, so unexpected shapes still come through verbatim.
func (b browserBase) run(ctx context.Context, title, op string, in any, tab *int64, render ...func(map[string]any) (string, bool)) (Result, error) {
	st := b.status()
	if !st.Connected {
		return unpaired(st), nil
	}

	args := map[string]any{}
	if data, err := json.Marshal(in); err == nil && len(data) > 0 {
		var m map[string]any
		if err := json.Unmarshal(data, &m); err == nil {
			args = m
		}
	}
	delete(args, "tab")

	if tab == nil {
		newTab := false
		if on, ok := args["newTab"].(bool); ok {
			newTab = on
		}
		if !(op == browser.OpNavigate && newTab) {
			// Fill the optional-tab default the schemas document: the last
			// granted tab in the extension's announced inventory.
			tab = lastGrantedTab(st)
			if tab == nil && len(st.Tabs) > 0 {
				// A granted tab whose browser is reconnecting is not a reason to
				// claim nothing was granted: name the browser and say to retry.
				if id, label, ok := heldGrantedTab(st); ok {
					where := "its browser"
					if label != "" {
						where = label
					}
					return Result{
						Title:    title,
						Output:   fmt.Sprintf("Tab %d is granted to ogcode, but %s is reconnecting — it reconnects on its own; retry in a moment or run browser_status to confirm it is back. Pass tab:<id> to target a tab on a connected browser.", id, where),
						Metadata: map[string]any{"connected": true, "tabs": len(st.Tabs), "granted": st.GrantedCount(), "reconnecting": true},
					}, nil
				}
				// The inventory is known and nothing on it is granted — refuse
				// with the remedy rather than dispatch an op the extension
				// will bounce.
				return Result{
					Title:    title,
					Output:   "No tab was granted to ogcode in the extension side panel, so this op has no tab to act on. Tick allow on a tab there, pass tab:<id> from browser_status, or use browser_navigate with newTab to open a tab that is granted automatically.",
					Metadata: map[string]any{"connected": true, "tabs": len(st.Tabs), "granted": 0},
				}, nil
			}
		}
	}

	if b.sessionID != "" {
		if ctx == nil {
			ctx = context.Background()
		}
		ctx = browser.WithSessionID(ctx, string(b.sessionID))
	}
	data, err := b.disp.Dispatch(ctx, op, tab, args)
	if err != nil {
		if err == browser.ErrNotConnected {
			return unpaired(st), nil
		}
		// Tag a failed dispatch so a caller can tell it from a success it
		// cannot use — the screenshot tool reads this key rather than sniffing
		// its own output for one.
		return Result{Title: title, Output: err.Error(), Metadata: map[string]any{"error": true}}, nil
	}
	result := Result{Title: title, Metadata: args}
	if len(render) > 0 && render[0] != nil {
		if out, ok := render[0](data); ok {
			result.Output = out
			return result, nil
		}
	}
	out, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		out = []byte(fmt.Sprintf("%v", data))
	}
	result.Output = string(out)
	return result, nil
}

// lastGrantedTab implements the optional-tab default the tool schemas
// document: the last grantable tab in the extension's hello inventory. It
// skips a tab the hub is holding from a reconnecting browser
// (available:false), so the default never targets a browser that is down,
// and returns nil when nothing is granted (all tabs unticked, or no hello
// yet) — the caller refuses or passes the nil through untouched.
func lastGrantedTab(st browser.Status) *int64 {
	var last *int64
	for i := range st.Tabs {
		t := st.Tabs[i]
		if !t.Granted || (t.Available != nil && !*t.Available) {
			continue
		}
		id := t.ID
		last = &id
	}
	return last
}

// heldGrantedTab reports the first granted tab whose browser is reconnecting,
// with that browser's label. The caller uses it to name the browser instead of
// claiming nothing was granted.
func heldGrantedTab(st browser.Status) (int64, string, bool) {
	for i := range st.Tabs {
		t := st.Tabs[i]
		if !t.Granted || t.Available == nil || *t.Available {
			continue
		}
		return t.ID, browserLabel(t.Browser, t.BrowserID), true
	}
	return 0, "", false
}

// tabSchema is the optional tab selector shared by every op's schema; the
// family-wide tab conventions live in browser_status's Description.
const tabSchema = `"tab":{"type":"integer","description":"Optional tab id from browser_status; omit for the last granted tab (the built-in pane in the desktop app). Negative ids are pane tabs (-1 = the active pane tab); a non-negative id is an extension tab."}`

// browserParams builds a Parameters schema around the given properties. The
// variadic extras ride at the top level after properties: a required array for
// the fields a handler refuses without, and an anyOf where the requirement is
// either-or.
func browserParams(props string, extra ...string) json.RawMessage {
	if len(extra) == 0 {
		return json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{%s}}`, props))
	}
	return json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{%s},%s}`, props, strings.Join(extra, ",")))
}

// BrowserStatusTool reports the takeover connection. It answers even when the
// extension is not paired — that is exactly when it is useful.
type BrowserStatusTool struct{ Disp BrowserDispatcher }

func (BrowserStatusTool) ID() string { return "browser_status" }

func (BrowserStatusTool) Description() string {
	return "Report the browser takeover connection: whether the ogcode companion extension is paired to this server, which browsers (Chrome/Firefox) are connected, and every tab's id, owning browser, URL, title and grant state. A tab marked reconnecting belongs to a browser whose worker is restarting — retry in a moment. Always available, even before pairing — call it first to check the state of the bridge. Two surfaces drive the browser_* tools: a granted ogweb extension tab (tick allow in its side panel), and the built-in Browser panel (this session's pane; negative tab ids, -1 = its active tab). In the desktop app the panel is the default when no tab is passed; elsewhere the extension wins, else the pane. Pass an explicit tab id to enforce a surface: a non-negative id drives that extension tab, a negative id drives the pane. A tool's optional tab is an id from this tool (a snapshot carries no tab id); omit tab to drive the default surface's last granted tab; browser_navigate with newTab set needs no tab. Unknown or misspelled parameters are silently dropped by this Go layer, not refused."
}

func (BrowserStatusTool) Parameters() json.RawMessage {
	return browserParams("")
}

func (t BrowserStatusTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	// Always the full status JSON first plus a one-line state summary and
	// next action — including when nothing is connected, which is exactly
	// when the summary earns its keep.
	st := browserBase{disp: t.Disp, sessionID: tctx.SessionID}.status()
	if st.State == "" {
		st.State = statusState(st)
	}
	data, _ := json.MarshalIndent(st, "", "  ")
	out := statusSummary(st)
	if notes := browserNotes(st); notes != "" {
		out += "\n" + notes
	}
	if block := browsersBlock(st); block != "" {
		out += "\n\n" + block
	}
	return Result{
		Title:    "Browser status",
		Output:   out + "\n\n" + string(data),
		Metadata: map[string]any{"connected": st.Connected, "state": st.State, "tabs": len(st.Tabs), "granted": st.GrantedCount()},
	}, nil
}

// BrowserNavigateTool moves a granted tab to a URL.
type BrowserNavigateTool struct{ Disp BrowserDispatcher }

func (BrowserNavigateTool) ID() string { return "browser_navigate" }

func (BrowserNavigateTool) Description() string {
	return "Navigate the driving tab to a URL and wait for the load, or set newTab to open a brand-new tab instead — snapshot the returned tab id next and act there. Re-snapshot after navigating: element refs from the previous page are stale. Prefer a URL that lands on the target itself — a search with the query in it, a product or article page — since landing there saves the click and the snapshot a browse would cost."
}

func (BrowserNavigateTool) Parameters() json.RawMessage {
	return browserParams(`"url":{"type":"string","description":"The URL to open."},"newTab":{"type":"boolean","description":"Open a brand-new tab for this URL instead of steering the granted one; the extension grants it automatically and its id rides the result."},`+tabSchema, `"required":["url"]`)
}

func (t BrowserNavigateTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		URL    string `json:"url"`
		NewTab bool   `json:"newTab"`
		Tab    *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_navigate", err), nil
	}
	if strings.TrimSpace(in.URL) == "" {
		return Result{Title: "Browser navigate", Output: "url is required."}, nil
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser navigate", browser.OpNavigate, map[string]any{"url": in.URL, "newTab": in.NewTab}, in.Tab)
}

// BrowserTabTool closes, reloads, or moves a granted tab through its history.
type BrowserTabTool struct{ Disp BrowserDispatcher }

func (BrowserTabTool) ID() string { return "browser_tab" }

func (BrowserTabTool) Description() string {
	return "Close, reload, or go back/forward through a tab's history, open a new tab (newTab, optional url), or make a pane tab active (select). A click that opens a new tab reports it in browser_click's openedTabs — on the extension, grant that tab in the side panel to drive it (on the pane it is already a pane tab); close it with browser_tab. newTab and select are pane-only: on an extension tab use browser_navigate with newTab to open a granted tab instead."
}

func (BrowserTabTool) Parameters() json.RawMessage {
	return browserParams(`"action":{"type":"string","enum":["close","reload","back","forward","newTab","select"],"description":"close the tab, reload it, go back/forward in its history, open a new pane tab (newTab), or make a pane tab active (select)."},"url":{"type":"string","description":"Optional URL for newTab."},`+tabSchema, `"required":["action"]`)
}

func (t BrowserTabTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Action string `json:"action"`
		URL    string `json:"url"`
		Tab    *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_tab", err), nil
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "close", "reload", "back", "forward", "newtab", "select":
	default:
		return Result{Title: "Browser tab", Output: "action must be close, reload, back, forward, newTab, or select."}, nil
	}
	if action == "newtab" {
		action = "newTab"
	}
	// Extension tabs have no newTab/select op: newTab goes through
	// browser_navigate (which auto-grants), select is refused honestly.
	if action == "newTab" || action == "select" {
		st := browserBase{disp: t.Disp, sessionID: tctx.SessionID}.status()
		if refusesPaneOnlyTabAction(st, in.Tab) {
			if action == "newTab" {
				return Result{Title: "Browser tab", Output: "browser_tab newTab is a pane action; on an extension tab use browser_navigate with newTab:true to open a tab that is granted automatically."}, nil
			}
			return Result{Title: "Browser tab", Output: "browser_tab select is a pane action; on an extension surface, pass the tab id explicitly on each op instead."}, nil
		}
	}
	callArgs := map[string]any{"action": action}
	if strings.TrimSpace(in.URL) != "" {
		callArgs["url"] = in.URL
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser tab", browser.OpTab, callArgs, in.Tab)
}

// BrowserSnapshotTool returns the compact numbered interactive-element view.
type BrowserSnapshotTool struct{ Disp BrowserDispatcher }

func (BrowserSnapshotTool) ID() string { return "browser_snapshot" }

func (BrowserSnapshotTool) Description() string {
	return "Read the driving tab (a granted extension tab, this session's pane tab, or the desktop panel tab) as a compact list of numbered interactive elements (links, buttons, inputs, selects, textareas) with refs you act on. Always snapshot before clicking or typing: refs belong to this snapshot and go stale the moment the page changes. Element text is capped, so the whole snapshot stays small. It is the default first call when the turn ends in a click — limit around 60 keeps it viewport-first — and when the turn ends in reading the page instead, browser_content carries the text without refs."
}

func (BrowserSnapshotTool) Parameters() json.RawMessage {
	return browserParams(tabSchema + `,` +
		`"query":{"type":"string","description":"Filter the snapshot applies: only elements whose text or value contains this string are reported."},` +
		`"limit":{"type":"integer","description":"Positive cap on how many elements the snapshot reports; absent keeps the snapshot's normal cap (300 elements). A non-positive value is ignored."},` +
		`"scroll":{"type":"object","description":"{x,y} pixel offset applied with window.scrollTo before anything is measured, so every rect belongs to that offset.","properties":{"x":{"type":"integer"},"y":{"type":"integer"}}},` +
		`"viewport":{"type":"object","description":"{w,h,dpr} device size emulated around the measurement; w is clamped 320..3840, h 240..2160 and dpr 1..3, and the tab is restored afterwards.","properties":{"w":{"type":"integer"},"h":{"type":"integer"},"dpr":{"type":"number"}}}`)
}

// snapshotScroll is the snapshot tool's optional page offset: applied by the
// extension before anything is measured and forwarded only when supplied.
type snapshotScroll struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// snapshotViewportArg is the snapshot tool's optional device emulation. dpr
// stays a pointer so an absent value is not sent as an explicit 1.
type snapshotViewportArg struct {
	W   int      `json:"w"`
	H   int      `json:"h"`
	DPR *float64 `json:"dpr"`
}

func (t BrowserSnapshotTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Tab      *int64               `json:"tab"`
		Query    string               `json:"query"`
		Limit    *int                 `json:"limit"`
		Scroll   *snapshotScroll      `json:"scroll"`
		Viewport *snapshotViewportArg `json:"viewport"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_snapshot", err), nil
	}
	callArgs := map[string]any{}
	if in.Query != "" {
		callArgs["query"] = in.Query
	}
	if in.Limit != nil {
		callArgs["limit"] = *in.Limit
	}
	if in.Scroll != nil {
		callArgs["scroll"] = map[string]any{"x": in.Scroll.X, "y": in.Scroll.Y}
	}
	if in.Viewport != nil {
		vp := map[string]any{"w": in.Viewport.W, "h": in.Viewport.H}
		if in.Viewport.DPR != nil {
			vp["dpr"] = *in.Viewport.DPR
		}
		callArgs["viewport"] = vp
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser snapshot", browser.OpSnapshot, callArgs, in.Tab, renderSnapshotResult)
}

// renderSnapshotResult turns the extension's snapshot payload into the
// compact model view: a header line carrying url/title/viewport, then one
// line per element as [<ref>] <tag> "<text>" followed by its non-empty
// extras (the href bare, value and placeholder quoted, checked when set).
// The selector plumbing, the raw tag name and empty/optional fields never
// render. The refs themselves are passed through untouched, so click/type
// resolve them exactly as before, and any ref bookkeeping stays on the
// extension side where it already lives. An optional totalMatching rides
// the header as "showing N of M" only when the extension actually filtered
// (M > N); a truncated flag gets its own short line. Returns ok=false when
// the payload is not a recognizable snapshot, so run falls back to pretty
// JSON verbatim.
func renderSnapshotResult(data map[string]any) (string, bool) {
	els, ok := data["elements"].([]any)
	if !ok {
		return "", false
	}
	var header []string
	if u := mapStr(data, "url"); u != "" {
		header = append(header, "url "+u)
	}
	if title := mapStr(data, "title"); title != "" {
		header = append(header, "title "+title)
	}
	if vp := snapshotViewport(data["viewport"]); vp != "" {
		header = append(header, "viewport "+vp)
	}
	if total := snapshotInt(data["totalMatching"]); total > len(els) {
		header = append(header, fmt.Sprintf("showing %d of %d", len(els), total))
	}
	var b strings.Builder
	b.WriteString(strings.Join(header, " | ") + "\n")
	for _, e := range els {
		em, ok := e.(map[string]any)
		if !ok {
			return "", false
		}
		line := fmt.Sprintf("[%v] %v \"%v\"", em["ref"], em["tag"], em["text"])
		if href := mapStr(em, "href"); href != "" {
			line += " " + href
		}
		if v := mapStr(em, "value"); v != "" {
			line += " value \"" + v + "\""
		}
		if p := mapStr(em, "placeholder"); p != "" {
			line += " placeholder \"" + p + "\""
		}
		if on, ok := em["checked"].(bool); ok && on {
			line += " checked"
		}
		if dim, ok := em["disabled"].(bool); ok && dim {
			line += " disabled"
		}
		b.WriteString(line + "\n")
	}
	if trunc, ok := data["truncated"].(bool); ok && trunc {
		b.WriteString("(truncated)\n")
	}
	return b.String(), true
}

// mapStr reads a string payload field: anything else (nil, number, object)
// reads as empty and is omitted from the rendering.
func mapStr(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// snapshotInt reads a JSON number as an int; anything else reads as 0.
func snapshotInt(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return 0
}

// snapshotViewport renders the snapshot's viewport, which the extension
// sends as {w,h} plus the live {scrollX,scrollY} page offset and, when the op
// emulated a device size, its {dpr,emulated} markers (rendered WxH scrolled
// +X+Y, then @<dpr>x when dpr is present and not 1, then (emulated)); a plain
// string passes through verbatim.
func snapshotViewport(v any) string {
	switch t := v.(type) {
	case map[string]any:
		w, h := snapshotInt(t["w"]), snapshotInt(t["h"])
		if w > 0 || h > 0 {
			s := fmt.Sprintf("%dx%d", w, h)
			sx, sy := snapshotInt(t["scrollX"]), snapshotInt(t["scrollY"])
			if sx != 0 || sy != 0 {
				s += fmt.Sprintf(" scrolled +%d+%d", sx, sy)
			}
			if dpr, ok := t["dpr"].(float64); ok && dpr != 1 {
				s += fmt.Sprintf(" @%gx", dpr)
			}
			if emulated, ok := t["emulated"].(bool); ok && emulated {
				s += " (emulated)"
			}
			return s
		}
		return ""
	case string:
		return t
	}
	return ""
}

// BrowserContentTool reads the page's visible text.
type BrowserContentTool struct{ Disp BrowserDispatcher }

func (BrowserContentTool) ID() string { return "browser_content" }

func (BrowserContentTool) Description() string {
	return "Read the driving tab's visible text (body innerText) — a granted extension tab, this session's pane tab, or the desktop panel tab; when truncated it reports totalChars and nextOffset, so continue through a long page with offset. Use it to read prose the snapshot's element texts do not carry; use browser_snapshot when you need to interact instead. When the turn ends in an answer, one read at maxChars around 4000 is the cheapest path and a second slice is worth it only when nextOffset says the text was cut; when the turn ends in a click, go straight to browser_snapshot."
}

func (BrowserContentTool) Parameters() json.RawMessage {
	return browserParams(tabSchema + `,` +
		`"offset":{"type":"integer","description":"Character offset into the page text to start at (default 0). Pass the previous result's nextOffset to continue past a truncation."},` +
		`"maxChars":{"type":"integer","description":"Maximum characters to return in this call (default 20000, capped at 200000)."}`)
}

func (t BrowserContentTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Tab      *int64 `json:"tab"`
		Offset   *int   `json:"offset"`
		MaxChars *int   `json:"maxChars"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_content", err), nil
	}
	callArgs := map[string]any{}
	if in.Offset != nil {
		callArgs["offset"] = *in.Offset
	}
	if in.MaxChars != nil {
		callArgs["maxChars"] = *in.MaxChars
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser content", browser.OpReadText, callArgs, in.Tab, renderContentResult)
}

// renderContentResult renders browser_content's payload as the text itself,
// with a header line and a footer naming the next offset when the extension
// had to truncate — the pretty-JSON output buried that inside the object.
func renderContentResult(data map[string]any) (string, bool) {
	text, ok := data["text"].(string)
	if !ok {
		return "", false
	}
	var b strings.Builder
	if u := mapStr(data, "url"); u != "" {
		b.WriteString("url " + u)
	}
	if title := mapStr(data, "title"); title != "" {
		if b.Len() > 0 {
			b.WriteString(" | ")
		}
		b.WriteString("title " + title)
	}
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	b.WriteString(text)
	trunc, _ := data["truncated"].(bool)
	if trunc {
		offset, total := snapshotInt(data["offset"]), snapshotInt(data["totalChars"])
		next := snapshotInt(data["nextOffset"])
		if next <= 0 {
			next = offset + len([]rune(text))
		}
		b.WriteString(fmt.Sprintf("\n(truncated — chars %d-%d of %d; call browser_content with offset %d to continue)\n", offset, next, total, next))
	} else if !strings.HasSuffix(text, "\n") {
		b.WriteString("\n")
	}
	return b.String(), true
}

// BrowserClickTool clicks a snapshot ref or a CSS selector.
type BrowserClickTool struct{ Disp BrowserDispatcher }

func (BrowserClickTool) ID() string { return "browser_click" }

func (BrowserClickTool) Description() string {
	return "Click an element in the driving tab by its ref from the latest browser_snapshot (or a CSS selector). The click is delivered as real mouse input (mousePressed + mouseReleased), so focus and click handlers work; for hover-only menus use browser_hover, then click the item. button, clicks and modifiers change the gesture; the extension refuses an unknown button (unsupported button: X (left, right, middle)) or count (unsupported clicks: N (1 or 2)). A click that opens a new tab reports it in openedTabs: on the extension, grant that tab in the side panel to drive it (on the pane it is already a pane tab); close it with browser_tab. Before a submit, checkout, delete, or anything that sends data — ask the user first."
}

func (BrowserClickTool) Parameters() json.RawMessage {
	return browserParams(`"ref":{"type":"integer","description":"The element's ref number from the latest browser_snapshot."},"selector":{"type":"string","description":"CSS selector to click; takes precedence over ref when both are given."},"button":{"type":"string","enum":["left","right","middle"],"description":"Mouse button to click: left, right or middle (default left)."},"clicks":{"type":"integer","enum":[1,2],"description":"1 for a single click, 2 for a double-click (default 1)."},"modifiers":{"type":"array","items":{"type":"string"},"description":"Keys held during the click: alt, ctrl, meta, shift (aliases control, cmd/command/win, option accepted)."},`+tabSchema, `"anyOf":[{"required":["ref"]},{"required":["selector"]}]`)
}

func (t BrowserClickTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Ref       *int     `json:"ref"`
		Selector  string   `json:"selector"`
		Button    string   `json:"button"`
		Clicks    int      `json:"clicks"`
		Modifiers []string `json:"modifiers"`
		Tab       *int64   `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_click", err), nil
	}
	if in.Ref == nil && strings.TrimSpace(in.Selector) == "" {
		return Result{Title: "Browser click", Output: "Give ref (from the latest browser_snapshot) or selector."}, nil
	}
	callArgs := map[string]any{}
	if in.Ref != nil {
		callArgs["ref"] = *in.Ref
	}
	if in.Selector != "" {
		callArgs["selector"] = in.Selector
	}
	if in.Button != "" {
		callArgs["button"] = in.Button
	}
	if in.Clicks != 0 {
		callArgs["clicks"] = in.Clicks
	}
	if len(in.Modifiers) > 0 {
		callArgs["modifiers"] = in.Modifiers
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser click", browser.OpClick, callArgs, in.Tab)
}

// BrowserTypeTool fills an input and optionally submits.
type BrowserTypeTool struct{ Disp BrowserDispatcher }

func (BrowserTypeTool) ID() string { return "browser_type" }

func (BrowserTypeTool) Description() string {
	return "Type text into an input, textarea or contenteditable in the driving tab, by ref from the latest browser_snapshot. A <select> has no type path — snapshot and click it instead. Other non-text controls (button, checkbox, radio, file/range inputs) are refused before any click."
}

func (BrowserTypeTool) Parameters() json.RawMessage {
	return browserParams(`"ref":{"type":"integer","description":"The element's ref number from the latest browser_snapshot."},"text":{"type":"string","description":"The text to type."},"submit":{"type":"boolean","description":"Press Enter after typing (submits most forms)."},"clear":{"type":"boolean","description":"Forwarded to the driving surface; accepted for compatibility and behaviourally ignored — typing always replaces the field's value (an input/textarea is cleared before typing)."},`+tabSchema, `"required":["ref"]`)
}

func (t BrowserTypeTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Ref    *int   `json:"ref"`
		Text   string `json:"text"`
		Submit bool   `json:"submit"`
		Clear  *bool  `json:"clear"`
		Tab    *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_type", err), nil
	}
	if in.Ref == nil {
		return Result{Title: "Browser type", Output: "ref (from the latest browser_snapshot) is required."}, nil
	}
	callArgs := map[string]any{"ref": *in.Ref, "text": in.Text, "submit": in.Submit}
	if in.Clear != nil {
		callArgs["clear"] = *in.Clear
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser type", browser.OpType, callArgs, in.Tab)
}

// BrowserKeyTool presses a named key.
type BrowserKeyTool struct{ Disp BrowserDispatcher }

func (BrowserKeyTool) ID() string { return "browser_key" }

func (BrowserKeyTool) Description() string {
	return "Press a key in the driving tab: a named key (Enter, Tab, Escape, Backspace, Delete, Space, arrows, Home, End, PageUp, PageDown, Insert, F1-F12), a single printable character, or an inline combo such as Ctrl+Shift+T, Cmd+A or Meta+Enter; modifiers holds alt/ctrl/meta/shift for the same key. The extension refuses a name it does not know with unsupported key: X (named keys, a single character, or a Ctrl/Cmd/Alt/Shift combo) or an unknown modifier with unsupported modifier: X (Alt, Ctrl, Meta, Shift). For typing text into a field use browser_type instead; keys are for navigation, dismissal and shortcuts."
}

func (BrowserKeyTool) Parameters() json.RawMessage {
	return browserParams(`"key":{"type":"string","description":"The key to press: a name such as Enter, Tab, Escape, a single character, or an inline combo such as Ctrl+Shift+T."},"modifiers":{"type":"array","items":{"type":"string"},"description":"Modifiers held with the key: alt, ctrl, meta, shift (aliases control, cmd/command/win, option accepted)."},`+tabSchema, `"required":["key"]`)
}

func (t BrowserKeyTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Key       string   `json:"key"`
		Modifiers []string `json:"modifiers"`
		Tab       *int64   `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_key", err), nil
	}
	if strings.TrimSpace(in.Key) == "" {
		return Result{Title: "Browser key", Output: "key is required."}, nil
	}
	callArgs := map[string]any{"key": in.Key}
	if len(in.Modifiers) > 0 {
		callArgs["modifiers"] = in.Modifiers
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser key", browser.OpKey, callArgs, in.Tab)
}

// BrowserHoverTool moves the pointer over an element without clicking.
type BrowserHoverTool struct{ Disp BrowserDispatcher }

func (BrowserHoverTool) ID() string { return "browser_hover" }

func (BrowserHoverTool) Description() string {
	return "Move the mouse over an element in the driving tab. It dispatches one real mouseMoved and no click, after the same snapshot drift gate and overlay hit test browser_click uses, so hover menus, tooltips and hover styles open the way a user opens them — re-snapshot before acting on what appeared. The extension refuses a stale ref (snapshot stale — run snapshot again), an offscreen element, or a point covered by an overlay."
}

func (BrowserHoverTool) Parameters() json.RawMessage {
	return browserParams(`"ref":{"type":"integer","description":"The element's ref number from the latest browser_snapshot."},"selector":{"type":"string","description":"CSS selector to hover; takes precedence over ref when both are given."},`+tabSchema, `"anyOf":[{"required":["ref"]},{"required":["selector"]}]`)
}

func (t BrowserHoverTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Ref      *int   `json:"ref"`
		Selector string `json:"selector"`
		Tab      *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_hover", err), nil
	}
	if in.Ref == nil && strings.TrimSpace(in.Selector) == "" {
		return Result{Title: "Browser hover", Output: "Give ref (from the latest browser_snapshot) or selector."}, nil
	}
	callArgs := map[string]any{}
	if in.Ref != nil {
		callArgs["ref"] = *in.Ref
	}
	if in.Selector != "" {
		callArgs["selector"] = in.Selector
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser hover", browser.OpHover, callArgs, in.Tab)
}

// BrowserDragTool drags one element onto another with real pointer input.
type BrowserDragTool struct{ Disp BrowserDispatcher }

func (BrowserDragTool) ID() string { return "browser_drag" }

func (BrowserDragTool) Description() string {
	return "Drag from one element to another in the driving tab with real pointer input: mouse down on the from side, interpolated moves with the button held, release on the to side. Name each side by ref from the latest browser_snapshot or a CSS selector; steps sets how many move events are sent, which matters for sliders and drop zones that need continuous movement. A side that no longer matches the snapshot is refused with snapshot stale — run snapshot again."
}

func (BrowserDragTool) Parameters() json.RawMessage {
	return browserParams(`"fromRef":{"type":"integer","description":"Source element's ref from the latest browser_snapshot."},"fromSelector":{"type":"string","description":"Source element's CSS selector; takes precedence over fromRef."},"toRef":{"type":"integer","description":"Target element's ref from the latest browser_snapshot."},"toSelector":{"type":"string","description":"Target element's CSS selector; takes precedence over toRef."},"steps":{"type":"integer","description":"Interpolated move events between press and release (2..60, default 12)."},`+tabSchema,
		`"anyOf":[{"required":["fromRef","toRef"]},{"required":["fromRef","toSelector"]},{"required":["fromSelector","toRef"]},{"required":["fromSelector","toSelector"]}]`)
}

func (t BrowserDragTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		FromRef      *int   `json:"fromRef"`
		FromSelector string `json:"fromSelector"`
		ToRef        *int   `json:"toRef"`
		ToSelector   string `json:"toSelector"`
		Steps        int    `json:"steps"`
		Tab          *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_drag", err), nil
	}
	if in.FromRef == nil && strings.TrimSpace(in.FromSelector) == "" {
		return Result{Title: "Browser drag", Output: "Give fromRef or fromSelector for the element to drag."}, nil
	}
	if in.ToRef == nil && strings.TrimSpace(in.ToSelector) == "" {
		return Result{Title: "Browser drag", Output: "Give toRef or toSelector for the drop target."}, nil
	}
	callArgs := map[string]any{}
	if in.FromRef != nil {
		callArgs["fromRef"] = *in.FromRef
	}
	if in.FromSelector != "" {
		callArgs["fromSelector"] = in.FromSelector
	}
	if in.ToRef != nil {
		callArgs["toRef"] = *in.ToRef
	}
	if in.ToSelector != "" {
		callArgs["toSelector"] = in.ToSelector
	}
	if in.Steps != 0 {
		callArgs["steps"] = in.Steps
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser drag", browser.OpDrag, callArgs, in.Tab)
}

// BrowserSelectTool chooses an option in a <select> element.
type BrowserSelectTool struct{ Disp BrowserDispatcher }

func (BrowserSelectTool) ID() string { return "browser_select" }

func (BrowserSelectTool) Description() string {
	return "Choose an option in a <select> element in the driving tab, by ref from the latest browser_snapshot or a CSS selector. Give at most one of value, label or index (details on each field); giving more than one is refused by this tool. The driving surface sets selectedIndex and fires bubbling input then change events, so framework-bound forms update. A non-select element is refused with element is not a <select>: <selector>; no matching option is no option matches value \"X\" (<select> has N options)."
}

func (BrowserSelectTool) Parameters() json.RawMessage {
	return browserParams(`"ref":{"type":"integer","description":"The select element's ref from the latest browser_snapshot."},"selector":{"type":"string","description":"CSS selector for the select element; takes precedence over ref."},"value":{"type":"string","description":"Option value to choose (exact match)."},"label":{"type":"string","description":"Option text to choose (exact match on trimmed text)."},"index":{"type":"integer","description":"Zero-based option index (default 0 when value and label are absent)."},`+tabSchema, `"anyOf":[{"required":["ref"]},{"required":["selector"]}]`)
}

func (t BrowserSelectTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Ref      *int    `json:"ref"`
		Selector string  `json:"selector"`
		Value    *string `json:"value"`
		Label    *string `json:"label"`
		Index    *int    `json:"index"`
		Tab      *int64  `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_select", err), nil
	}
	if in.Ref == nil && strings.TrimSpace(in.Selector) == "" {
		return Result{Title: "Browser select", Output: "Give ref (from the latest browser_snapshot) or selector for the <select>."}, nil
	}
	chosen := 0
	for _, set := range []bool{in.Value != nil, in.Label != nil, in.Index != nil} {
		if set {
			chosen++
		}
	}
	if chosen > 1 {
		return Result{Title: "Browser select", Output: "Give only one of value, label or index."}, nil
	}
	callArgs := map[string]any{}
	if in.Ref != nil {
		callArgs["ref"] = *in.Ref
	}
	if in.Selector != "" {
		callArgs["selector"] = in.Selector
	}
	if in.Value != nil {
		callArgs["value"] = *in.Value
	}
	if in.Label != nil {
		callArgs["label"] = *in.Label
	}
	if in.Index != nil {
		callArgs["index"] = *in.Index
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser select", browser.OpSelect, callArgs, in.Tab)
}

// BrowserUploadTool sets files on a file input.
type BrowserUploadTool struct{ Disp BrowserDispatcher }

func (BrowserUploadTool) ID() string { return "browser_upload" }

func (BrowserUploadTool) Description() string {
	return "Attach local files to an <input type=file> in the driving tab, by ref from the latest browser_snapshot or a CSS selector, bypassing the user's file picker; the reply names the uploaded basenames and count. A target that is not a file input is refused with element is not a file input: <selector>, and a bad list with files must be 1..10 absolute paths."
}

func (BrowserUploadTool) Parameters() json.RawMessage {
	return browserParams(`"ref":{"type":"integer","description":"The file input's ref from the latest browser_snapshot."},"selector":{"type":"string","description":"CSS selector for the file input; takes precedence over ref."},"files":{"type":"array","items":{"type":"string"},"description":"Absolute paths on the machine running ogcode, 1..10 files, as a native array."},`+tabSchema, `"required":["files"],"anyOf":[{"required":["ref"]},{"required":["selector"]}]`)
}

func (t BrowserUploadTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Ref      *int     `json:"ref"`
		Selector string   `json:"selector"`
		Files    []string `json:"files"`
		Tab      *int64   `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_upload", err), nil
	}
	if in.Ref == nil && strings.TrimSpace(in.Selector) == "" {
		return Result{Title: "Browser upload", Output: "Give ref (from the latest browser_snapshot) or selector for the file input."}, nil
	}
	if len(in.Files) == 0 {
		return Result{Title: "Browser upload", Output: "files must list 1..10 absolute paths."}, nil
	}
	callArgs := map[string]any{"files": in.Files}
	if in.Ref != nil {
		callArgs["ref"] = *in.Ref
	}
	if in.Selector != "" {
		callArgs["selector"] = in.Selector
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser upload", browser.OpUpload, callArgs, in.Tab)
}

// BrowserEvaluateTool runs JavaScript in the page.
type BrowserEvaluateTool struct{ Disp BrowserDispatcher }

func (BrowserEvaluateTool) ID() string { return "browser_evaluate" }

func (BrowserEvaluateTool) Description() string {
	return "Run a JavaScript expression in the driving tab and return its value. The result is {type, value}, truncated at 100000 characters; a page exception fails with evaluate failed: <exception text>. This is direct page scripting — read page data with it, and ask the user before an expression that changes data or spends their standing."
}

func (BrowserEvaluateTool) Parameters() json.RawMessage {
	return browserParams(`"expression":{"type":"string","description":"JavaScript expression to evaluate in the page (max 20000 chars)."},"awaitPromise":{"type":"boolean","description":"Wait for a returned promise to settle (default false)."},"timeoutMs":{"type":"integer","description":"Evaluation timeout in milliseconds (100..30000)."},`+tabSchema, `"required":["expression"]`)
}

func (t BrowserEvaluateTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Expression   string `json:"expression"`
		AwaitPromise *bool  `json:"awaitPromise"`
		TimeoutMs    *int   `json:"timeoutMs"`
		Tab          *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_evaluate", err), nil
	}
	if strings.TrimSpace(in.Expression) == "" {
		return Result{Title: "Browser evaluate", Output: "expression is required (max 20000 chars)."}, nil
	}
	callArgs := map[string]any{"expression": in.Expression}
	if in.AwaitPromise != nil {
		callArgs["awaitPromise"] = *in.AwaitPromise
	}
	if in.TimeoutMs != nil {
		callArgs["timeoutMs"] = *in.TimeoutMs
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser evaluate", browser.OpEvaluate, callArgs, in.Tab)
}

// BrowserWaitTool polls the page until a selector or text appears.
type BrowserWaitTool struct{ Disp BrowserDispatcher }

func (BrowserWaitTool) ID() string { return "browser_wait" }

func (BrowserWaitTool) Description() string {
	return "Wait until a selector resolves or a text substring appears in the page's visible text (document.body.innerText), then report found, elapsedMs, url and title. Give selector, text, or both (either one is enough; the driving surface refuses with wait requires selector or text when neither is given). A timeout is found:false, not an error — snapshot or read the page next to see what actually rendered."
}

func (BrowserWaitTool) Parameters() json.RawMessage {
	return browserParams(`"selector":{"type":"string","description":"CSS selector to wait for (uses the same frame/shadow-aware resolver as snapshot)."},"text":{"type":"string","description":"Substring to wait for in the page's visible text."},"timeoutMs":{"type":"integer","description":"How long to wait in milliseconds (default 5000, clamped 100..30000)."},"intervalMs":{"type":"integer","description":"Poll interval in milliseconds (default 100, clamped 50..1000)."},`+tabSchema, `"anyOf":[{"required":["selector"]},{"required":["text"]}]`)
}

func (t BrowserWaitTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Selector   string `json:"selector"`
		Text       string `json:"text"`
		TimeoutMs  *int   `json:"timeoutMs"`
		IntervalMs *int   `json:"intervalMs"`
		Tab        *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_wait", err), nil
	}
	if strings.TrimSpace(in.Selector) == "" && strings.TrimSpace(in.Text) == "" {
		return Result{Title: "Browser wait", Output: "wait requires selector or text."}, nil
	}
	callArgs := map[string]any{}
	if in.Selector != "" {
		callArgs["selector"] = in.Selector
	}
	if in.Text != "" {
		callArgs["text"] = in.Text
	}
	if in.TimeoutMs != nil {
		callArgs["timeoutMs"] = *in.TimeoutMs
	}
	if in.IntervalMs != nil {
		callArgs["intervalMs"] = *in.IntervalMs
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser wait", browser.OpWait, callArgs, in.Tab)
}

// BrowserDialogTool accepts or dismisses an open JavaScript dialog.
type BrowserDialogTool struct{ Disp BrowserDispatcher }

func (BrowserDialogTool) ID() string { return "browser_dialog" }

func (BrowserDialogTool) Description() string {
	return "Accept or dismiss the JavaScript dialog (alert, confirm or prompt) open on the driving tab. While a dialog is open the extension and the headless pane refuse every other op on that tab with page dialog open (<type>): <message> — call the dialog op to accept or dismiss it, so handle it here before continuing. On the desktop panel the dialog is reported the same way (the shell forwards the page's dialog events). Read the dialog's own text before accepting anything that confirms a destructive or spending action."
}

func (BrowserDialogTool) Parameters() json.RawMessage {
	return browserParams(`"accept":{"type":"boolean","description":"Accept the dialog (true, default) or dismiss it (false)."},"promptText":{"type":"string","description":"Text to enter when the dialog is a prompt."},` + tabSchema)
}

func (t BrowserDialogTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Accept     *bool  `json:"accept"`
		PromptText string `json:"promptText"`
		Tab        *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_dialog", err), nil
	}
	callArgs := map[string]any{}
	if in.Accept != nil {
		callArgs["accept"] = *in.Accept
	}
	if in.PromptText != "" {
		callArgs["promptText"] = in.PromptText
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser dialog", browser.OpDialog, callArgs, in.Tab)
}

// BrowserScrollTool scrolls a granted tab.
type BrowserScrollTool struct{ Disp BrowserDispatcher }

func (BrowserScrollTool) ID() string { return "browser_scroll" }

func (BrowserScrollTool) Description() string {
	return "Scroll the driving tab up or down with a real wheel event, so lazy-loaded content loads."
}

func (BrowserScrollTool) Parameters() json.RawMessage {
	return browserParams(`"direction":{"type":"string","description":"up or down."},"amount":{"type":"integer","description":"Pixels to scroll; defaults to 600 px, so an omitted or non-positive amount is the extension's 600 px default."},`+tabSchema, `"required":["direction"]`)
}

func (t BrowserScrollTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Direction string `json:"direction"`
		Amount    int    `json:"amount"`
		Tab       *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_scroll", err), nil
	}
	dir := strings.ToLower(in.Direction)
	if dir != "up" && dir != "down" {
		return Result{Title: "Browser scroll", Output: "direction must be up or down."}, nil
	}
	callArgs := map[string]any{"direction": dir}
	if in.Amount > 0 {
		callArgs["amount"] = in.Amount
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser scroll", browser.OpScroll, callArgs, in.Tab)
}

// BrowserScreenshotTool captures the page and hands it to the model as an
// image (the extension re-encodes the capture to JPEG; Go honors the format
// the response reports, defaulting to PNG for older extensions).
type BrowserScreenshotTool struct{ Disp BrowserDispatcher }

func (BrowserScreenshotTool) ID() string { return "browser_screenshot" }

func (BrowserScreenshotTool) Description() string {
	return "Screenshot the driving tab and attach the capture as an image for you to look at. The format requested is png; the Chrome extension re-encodes it to JPEG with the long edge capped at 1024 px, while the Firefox extension returns PNG uncapped — the delivered format is extension-dependent. Needs a vision-capable model. Use it to verify rendered output — layouts, canvas contents, pixel colors — that text snapshots cannot carry."
}

func (BrowserScreenshotTool) Parameters() json.RawMessage {
	return browserParams(tabSchema)
}

func (t BrowserScreenshotTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Tab *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_screenshot", err), nil
	}
	st := browserBase{disp: t.Disp, sessionID: tctx.SessionID}.status()
	if !st.Connected {
		return unpaired(st), nil
	}
	if !tctx.ModelSupportsImages {
		return Result{
			Title:  "Browser screenshot",
			Output: "The session's model cannot view images, so the screenshot was not taken. Verify what you need with browser_snapshot or browser_content instead.",
		}, nil
	}

	res, err := browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser screenshot", browser.OpScreenshot, map[string]any{"format": "png"}, in.Tab)
	// A capture that never came back is passed through as it stands: the
	// pairing refusal and a failed dispatch already carry everything the
	// caller needs, and this tool must not rewrap either. run itself sets both
	// keys — connected:false from the refusal path, error from a failed
	// dispatch — so read the keys, never run's wording.
	if err != nil || res.Output == "" {
		return res, err
	}
	if v, ok := res.Metadata["connected"].(bool); ok && !v {
		return res, nil
	}
	if _, ok := res.Metadata["error"]; ok {
		return res, nil
	}
	var shot struct {
		Base64 string `json:"base64"`
		URL    string `json:"url"`
		Format string `json:"format"` // media type of the delivered image; older extensions omit it (PNG)
	}
	if err := json.Unmarshal([]byte(res.Output), &shot); err != nil || shot.Base64 == "" {
		return Result{Title: "Browser screenshot", Output: "The extension returned no image data."}, nil
	}
	media := shot.Format
	if media == "" {
		media = "image/png"
	}
	return Result{
		Title:  "Browser screenshot",
		Output: "Screenshot captured" + screenshotWhere(shot.URL) + "; the image is attached.",
		Image:  &ResultImage{MediaType: media, Data: shot.Base64},
	}, nil
}

func screenshotWhere(url string) string {
	if url == "" {
		return ""
	}
	return " of " + url
}

// BrowserNetworkTool reads the network traffic a driven tab captured.
type BrowserNetworkTool struct{ Disp BrowserDispatcher }

func (BrowserNetworkTool) ID() string { return "browser_network" }

func (BrowserNetworkTool) Description() string {
	return "Read captured network requests from the driving tab: URL, method, status, type, sizes and timings, plus one captured response body by requestId. On the extension, capture is off by default; once enabled in the side panel it starts with the first browser op on the tab (the debugger then stays attached while you drive it) and covers page loads and fetches since that moment — while capture is off it is refused with capture is off — enable it in the side panel. On the built-in pane (plain web) capture is always on: the pane's own CDP socket feeds the ring from the first op. On the desktop panel capture is likewise always on (the shell streams the view's CDP events to the server). Use it to debug the API calls, redirects and failed requests a page makes."
}

func (BrowserNetworkTool) Parameters() json.RawMessage {
	return browserParams(`"url":{"type":"string","description":"Return only requests whose URL contains this substring."},"requestId":{"type":"string","description":"Fetch this request's response body instead of listing entries (id taken from a previous browser_network call)."},"max":{"type":"integer","description":"How many entries to return, oldest first, newest last (default 100, hard max 300)."},"clear":{"type":"boolean","description":"Empty the captured request ring instead of listing it."},` + tabSchema)
}

func (t BrowserNetworkTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		URL       string `json:"url"`
		RequestID string `json:"requestId"`
		Max       int    `json:"max"`
		Clear     bool   `json:"clear"`
		Tab       *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_network", err), nil
	}
	callArgs := map[string]any{}
	if in.URL != "" {
		callArgs["url"] = in.URL
	}
	if in.RequestID != "" {
		callArgs["requestId"] = in.RequestID
	}
	if in.Max > 0 {
		callArgs["max"] = in.Max
	}
	if in.Clear {
		callArgs["clear"] = true
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser network", browser.OpNetwork, callArgs, in.Tab)
}

// BrowserConsoleTool reads the console output a driven tab captured.
type BrowserConsoleTool struct{ Disp BrowserDispatcher }

func (BrowserConsoleTool) ID() string { return "browser_console" }

func (BrowserConsoleTool) Description() string {
	return "Read captured console output from the driving tab: console.log/warning/error calls, uncaught page exceptions, and browser log entries (CSP, network and security notices). On the extension, capture is off by default; once enabled in the side panel it starts with the first browser op on the tab — while capture is off it is refused with capture is off — enable it in the side panel. On the built-in pane (plain web) capture is always on. On the desktop panel capture is likewise always on (the shell streams the view's CDP events to the server). Use it to see the JavaScript errors a page hits while you drive it."
}

func (BrowserConsoleTool) Parameters() json.RawMessage {
	return browserParams(`"level":{"type":"string","description":"Return only entries at this level (log, info, warning, error, debug)."},"source":{"type":"string","description":"Return only entries from this source (console, exception, or browser-log)."},"max":{"type":"integer","description":"How many entries to return, oldest first, newest last (default 100, hard max 300)."},"clear":{"type":"boolean","description":"Empty the captured console ring instead of listing it."},` + tabSchema)
}

func (t BrowserConsoleTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Level  string `json:"level"`
		Source string `json:"source"`
		Max    int    `json:"max"`
		Clear  bool   `json:"clear"`
		Tab    *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_console", err), nil
	}
	callArgs := map[string]any{}
	if in.Level != "" {
		callArgs["level"] = in.Level
	}
	if in.Source != "" {
		callArgs["source"] = in.Source
	}
	if in.Max > 0 {
		callArgs["max"] = in.Max
	}
	if in.Clear {
		callArgs["clear"] = true
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser console", browser.OpConsole, callArgs, in.Tab)
}

// BrowserDownloadTool downloads a URL through the browser's own download
// manager into the user's Downloads folder.
type BrowserDownloadTool struct{ Disp BrowserDispatcher }

func (BrowserDownloadTool) ID() string { return "browser_download" }

func (BrowserDownloadTool) Description() string {
	return "Download a URL into the driving browser's Downloads folder and report where it landed: the reply carries the download id, the absolute filename it landed at, its state, its danger class when Chrome flags one, and notes with the honest caveats. A danger state is reported, never silently accepted. On the extension that is the user's Chrome (Firefox has no interceptor and no UI hiding; the filename is still relative there). On the built-in pane the download runs through Browser.setDownloadBehavior into ~/Downloads with no picker. On the desktop panel the shell auto-saves page downloads into ~/Downloads and reports the same progress, so this op works there too."
}

func (BrowserDownloadTool) Parameters() json.RawMessage {
	return browserParams(`"url":{"type":"string","description":"The http(s) or data: URL to download. Required unless clear is set."},"filename":{"type":"string","description":"Relative filename (no leading / or drive letter, no .. segment) under the browser's Downloads folder; the file lands in Downloads, uniquified on a clash. Absolute paths and .. segments are refused."},"waitMs":{"type":"integer","description":"How long to wait for the download to complete, in milliseconds (0..120000, default 30000)."},"waitFor":{"type":"string","enum":["complete","started"],"description":"complete (default) waits for the download to finish; started returns as soon as it begins."},"interceptPageDownloads":{"type":"boolean","description":"Arm the page-download interceptor so a page-initiated download of this URL is cancelled and re-downloaded to filename with no picker. Only helps when armed before the page download starts; Chrome's own Ask where to save dialog for a page-initiated download cannot be suppressed otherwise, and the dangerous-file interstitial cannot be auto-accepted."},"clear":{"type":"boolean","description":"Empty the tracked-download list and report {cleared:true} instead of downloading."},`+tabSchema, `"anyOf":[{"required":["url"]},{"required":["clear"]}]`)
}

func (t BrowserDownloadTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		URL                    string `json:"url"`
		Filename               string `json:"filename"`
		WaitMs                 *int   `json:"waitMs"`
		WaitFor                string `json:"waitFor"`
		InterceptPageDownloads bool   `json:"interceptPageDownloads"`
		Clear                  bool   `json:"clear"`
		Tab                    *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_download", err), nil
	}
	if strings.TrimSpace(in.URL) == "" && !in.Clear {
		return Result{Title: "Browser download", Output: "url is required."}, nil
	}
	callArgs := map[string]any{}
	if in.URL != "" {
		callArgs["url"] = in.URL
	}
	if in.Filename != "" {
		callArgs["filename"] = in.Filename
	}
	if in.WaitMs != nil {
		callArgs["waitMs"] = *in.WaitMs
	}
	if in.WaitFor != "" {
		callArgs["waitFor"] = in.WaitFor
	}
	if in.InterceptPageDownloads {
		callArgs["interceptPageDownloads"] = true
	}
	if in.Clear {
		callArgs["clear"] = true
	}
	return browserBase{disp: t.Disp, sessionID: tctx.SessionID}.run(ctx, "Browser download", browser.OpDownload, callArgs, in.Tab)
}

// PanelController is the optional capability behind browser_panel: a
// dispatcher that can open/close this session's built-in Browser panel
// (panebrowser.OR over the pane Manager). The tool answers honestly when
// the wired dispatcher offers no panel surface.
type PanelController interface {
	SetPanelOpen(ctx context.Context, open bool) error
	PanelOpen(ctx context.Context) (open bool, known bool, desktop bool)
}

// BrowserPanelTool opens, closes or reports this session's built-in
// Browser panel. It talks to the dispatcher, not the bridge wire: the
// panel state lives server-side (session UI prefs) and broadcasts over SSE.
type BrowserPanelTool struct{ Disp BrowserDispatcher }

func (BrowserPanelTool) ID() string { return "browser_panel" }

func (BrowserPanelTool) Description() string {
	return "Open, close, or report this session's built-in Browser panel — the in-app panel beside the transcript. open/close persist per session and apply live in every open web UI. The panel itself renders in the ogcode desktop app; in a plain browser session the pane still drives invisibly through the browser_* tools and this tool says so rather than claiming a panel appeared. status reports the panel state, whether the desktop app owns the browser, and the pane's tabs."
}

func (BrowserPanelTool) Parameters() json.RawMessage {
	return browserParams(`"action":{"type":"string","enum":["open","close","status"],"description":"open or close the Browser panel, or report its state."}`, `"required":["action"]`)
}

func (t BrowserPanelTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var in struct {
		Action string `json:"action"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("browser_panel", err), nil
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "open", "close", "status":
	default:
		return Result{Title: "Browser panel", Output: "action must be open, close, or status."}, nil
	}
	pc, ok := t.Disp.(PanelController)
	if t.Disp == nil || !ok {
		return Result{Title: "Browser panel", Output: "No built-in Browser panel is wired into this server, so there is no panel to open or close here. The headless pane still drives through the browser_* tools when a Chromium binary exists."}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if tctx.SessionID != "" {
		ctx = browser.WithSessionID(ctx, string(tctx.SessionID))
	}
	status := browserBase{disp: t.Disp, sessionID: tctx.SessionID}.status()
	open, known, desktop := pc.PanelOpen(ctx)
	if action == "status" {
		state := "unknown (no panel state recorded for this session yet)"
		if known && open {
			state = "open"
		} else if known {
			state = "closed"
		}
		where := "the pane runs invisibly in this plain-web session and drives through the browser_* tools"
		if desktop {
			where = "the panel is the desktop app's native browser view for this session"
		}
		out := fmt.Sprintf("Browser panel: %s. %s. Pane tabs: %s.", state, where, paneTabSummary(status))
		return Result{Title: "Browser panel", Output: out, Metadata: map[string]any{"action": "status", "open": known && open, "known": known, "desktop": desktop}}, nil
	}
	wantOpen := action == "open"
	if err := pc.SetPanelOpen(ctx, wantOpen); err != nil {
		return Result{Title: "Browser panel", Output: err.Error(), Metadata: map[string]any{"error": true}}, nil
	}
	verb := "closed"
	if wantOpen {
		verb = "opened"
	}
	if desktop {
		return Result{Title: "Browser panel", Output: fmt.Sprintf("Browser panel %s for this session — it applies live in the desktop app. Pane tabs: %s.", verb, paneTabSummary(status)), Metadata: map[string]any{"action": action, "open": wantOpen, "desktop": true}}, nil
	}
	return Result{Title: "Browser panel", Output: fmt.Sprintf("Browser panel %s for this session (persisted; it will show open/closed when the desktop app is next launched). The panel itself lives in the ogcode desktop app — in this plain-web session the pane runs invisibly and drives through the browser_* tools. Pane tabs: %s.", verb, paneTabSummary(status)), Metadata: map[string]any{"action": action, "open": wantOpen, "desktop": false}}, nil
}

func paneTabSummary(st browser.Status) string {
	var parts []string
	for i := range st.Tabs {
		t := st.Tabs[i]
		if t.ID >= 0 {
			continue
		}
		label := fmt.Sprintf("tab %d", t.ID)
		if t.Title != "" {
			label += " (" + t.Title + ")"
		} else if t.URL != "" {
			label += " (" + t.URL + ")"
		}
		parts = append(parts, label)
	}
	if len(parts) == 0 {
		return "none open yet (the first pane op launches the browser)"
	}
	return strings.Join(parts, ", ")
}

// malformed shapes one arg-decode failure the way run shapes op failures.
func (browserBase) malformed(name string, err error) Result {
	return Result{Title: "Browser " + strings.TrimPrefix(name, "browser_"), Output: fmt.Sprintf("%s: bad arguments: %v", name, err)}
}

// NewBrowserTools returns the takeover tool set for registration.
func NewBrowserTools(disp BrowserDispatcher) []ToolDef {
	return []ToolDef{
		BrowserStatusTool{Disp: disp},
		BrowserNavigateTool{Disp: disp},
		BrowserTabTool{Disp: disp},
		BrowserSnapshotTool{Disp: disp},
		BrowserContentTool{Disp: disp},
		BrowserClickTool{Disp: disp},
		BrowserTypeTool{Disp: disp},
		BrowserKeyTool{Disp: disp},
		BrowserHoverTool{Disp: disp},
		BrowserDragTool{Disp: disp},
		BrowserSelectTool{Disp: disp},
		BrowserUploadTool{Disp: disp},
		BrowserEvaluateTool{Disp: disp},
		BrowserWaitTool{Disp: disp},
		BrowserDialogTool{Disp: disp},
		BrowserScrollTool{Disp: disp},
		BrowserScreenshotTool{Disp: disp},
		BrowserNetworkTool{Disp: disp},
		BrowserConsoleTool{Disp: disp},
		BrowserDownloadTool{Disp: disp},
		BrowserPanelTool{Disp: disp},
	}
}

// BrowserToolIDs lists the takeover tool IDs in NewBrowserTools registration
// order. It exists so the agent loop can offer the whole family on the wire at
// once — when the intent matcher names the browser-takeover skill for a plan
// step, or the agent loads that skill — instead of the globs expanding it
// turn after turn.
func BrowserToolIDs() []string {
	return []string{
		"browser_status",
		"browser_navigate",
		"browser_tab",
		"browser_snapshot",
		"browser_content",
		"browser_click",
		"browser_type",
		"browser_key",
		"browser_hover",
		"browser_drag",
		"browser_select",
		"browser_upload",
		"browser_evaluate",
		"browser_wait",
		"browser_dialog",
		"browser_scroll",
		"browser_screenshot",
		"browser_network",
		"browser_console",
		"browser_download",
		"browser_panel",
	}
}
