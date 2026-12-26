// Shared snapshot-family ops for the two built-in pane lanes (headless Pane
// over its CDP socket, Desktop over the shell's /cdp bridge).
//
// The in-page JavaScript is the ogweb extension's proven expression set
// (snapshotExpression / aimExpression / prepareTypeExpression /
// selectExpression / uploadProbeExpression / waitExpression and their
// Q_SOURCE/LABEL_SOURCE/SIG_SOURCE helpers in browser-extension/background.js),
// regenerated verbatim by .ogcode/scripts/gen_paneops.py — regenerate there
// when the extension expressions change; do not hand-edit the templates.
//
// The Go side mirrors the extension's op implementations: ref resolution
// against the last snapshot (stale on navigation), drift/overlay-gated aim,
// human-shaped pointer/keyboard input, and the same result shapes and refusal
// wordings, so an agent cannot tell which surface drove a tab.
package panebrowser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// paneDriver is the small CDP surface both pane lanes already have: evaluate
// (by value, or raw for an objectId) and command dispatch. Pane binds it to
// one tab's flattened session; Desktop binds it to the shell bridge (which
// targets the session's active view — Desktop.Dispatch selects the named tab
// first).
type paneDriver interface {
	evalJSON(ctx context.Context, expr string) (map[string]any, error)
	evalResult(ctx context.Context, expr string, returnByValue bool) (map[string]any, error)
	call(ctx context.Context, method string, params map[string]any) (map[string]any, error)
	scale() float64
	tabIDs(ctx context.Context) []int64
	surface() map[string]any
	// dialogOpen reports whether a JS dialog is currently modal on this tab
	// (both lanes: headless pane socket / desktop /events stream).
	// A press that opens a dialog never answers its CDP reply until the
	// dialog is handled, so the dispatcher watches this instead of blocking
	// behind it — the extension's tab-lock deadlock, solved the same way it
	// solved it (the dialog op runs outside the click).
	dialogOpen(tabKey string) bool
}

// errPaneDialogOpen is returned by a press the moment a JS dialog goes
// modal; the click op converts it into a dialogOpen result rather than an
// error (the dialog is the page answering, not a failure).
var errPaneDialogOpen = errors.New("page dialog open")

// paneEmulationClearTimeout bounds the deferred Emulation.clearDeviceMetricsOverride
// a snapshot with a viewport sends after the snapshot reply is in.
const paneEmulationClearTimeout = 5 * time.Second

const paneStaleMsg = "snapshot stale: run snapshot again"

// jsStr is JSON.stringify for one string: a valid JS string literal.
// HTML escaping is off so selectors read as written (\u003e would still be
// valid JS, but the template stays greppable).
func jsStr(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return `""`
	}
	return strings.TrimRight(b.String(), "\n")
}

// evalResultValue unwraps a Runtime.evaluate reply ({result:{value/objectId}})
// to the inner RemoteObject map; a bare map passes through (fakes).
func evalResultValue(res map[string]any) map[string]any {
	if inner, ok := res["result"].(map[string]any); ok {
		if _, nested := inner["result"]; nested {
			return inner
		}
		if _, has := inner["value"]; has {
			return inner
		}
		if out, ok := res["result"].(map[string]any); ok {
			_ = out
		}
		return inner
	}
	return res
}

// fillTmpl substitutes __TOKEN__ slots in one pass over the template: a
// substituted value is never rescanned, so a value that itself contains a
// later placeholder (__LIM__, __RECTS__, ...) is not rewritten inside it.
func fillTmpl(tmpl string, pairs ...string) string {
	if len(pairs) < 2 {
		return tmpl
	}
	var b strings.Builder
	b.Grow(len(tmpl))
	for i := 0; i < len(tmpl); {
		matched := false
		for j := 0; j+1 < len(pairs); j += 2 {
			key := pairs[j]
			if key != "" && strings.HasPrefix(tmpl[i:], key) {
				b.WriteString(pairs[j+1])
				i += len(key)
				matched = true
				break
			}
		}
		if !matched {
			b.WriteByte(tmpl[i])
			i++
		}
	}
	return b.String()
}

func snapshotExpr(query string, limit int, rects, viewportOnly bool, scroll map[string]any) string {
	sx, sy := "null", "null"
	if scroll != nil {
		if v, ok := scroll["x"]; ok && v != nil {
			sx = fmt.Sprint(int(math.Round(numFloat(v, 0))))
		}
		if v, ok := scroll["y"]; ok && v != nil {
			sy = fmt.Sprint(int(math.Round(numFloat(v, 0))))
		}
	}
	lim := 0
	if limit > 0 {
		lim = limit
	}
	return fillTmpl(paneSnapshotTmpl,
		"__Q__", jsStr(strings.ToLower(query)),
		"__LIM__", strconv.Itoa(lim),
		"__RECTS__", strconv.FormatBool(rects),
		"__VONLY__", strconv.FormatBool(viewportOnly),
		"__SX__", sx, "__SY__", sy)
}

func aimExpr(sel, expectTag, expectText string, withSig bool) string {
	tmpl := paneAimTmpl
	if !withSig {
		tmpl = paneAimNoSigTmpl
	}
	return fillTmpl(tmpl, "__SEL__", jsStr(sel), "__TAG__", jsStr(expectTag), "__TEXT__", jsStr(expectText))
}

func waitExpr(selector, text string, timeoutMs, intervalMs int) string {
	return fillTmpl(paneWaitTmpl,
		"__SEL__", jsStr(selector), "__TEXT__", jsStr(text),
		"__LIMIT__", strconv.Itoa(timeoutMs), "__IV__", strconv.Itoa(intervalMs))
}

// ---- snapshot ref store ---------------------------------------------------

type paneRefMeta struct {
	selector string
	tag      string
	text     string
}

type paneSnap struct {
	refs map[int]paneRefMeta
	url  string
}

// paneOpState is one lane's snapshot/pointer memory. Pane owns one (keyed by
// targetID); Desktop owns one (keyed by session+shell tab).
type paneOpState struct {
	mu    sync.Mutex
	snaps map[string]*paneSnap
	ptr   map[string][2]float64
}

func newPaneOpState() *paneOpState {
	return &paneOpState{snaps: map[string]*paneSnap{}, ptr: map[string][2]float64{}}
}

func (s *paneOpState) setSnap(key string, snap *paneSnap) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snaps[key] = snap
}

func (s *paneOpState) snap(key string) *paneSnap {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snaps[key]
}

func (s *paneOpState) dropSnap(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.snaps, key)
}

func (s *paneOpState) ptrGet(key string) ([2]float64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.ptr[key]
	return p, ok
}

func (s *paneOpState) ptrSet(key string, x, y float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ptr[key] = [2]float64{x, y}
}

type paneResolution struct {
	selector string
	meta     *paneRefMeta
	fromRef  bool
}

// resolvePaneSel mirrors the extension's resolveSelector: a direct selector
// wins; otherwise the ref must exist in the tab's last snapshot.
func resolvePaneSel(st *paneOpState, tabKey string, args map[string]any, refKey, selKey string) (paneResolution, error) {
	if sel, _ := args[selKey].(string); sel != "" {
		return paneResolution{selector: sel}, nil
	}
	ref, err := refArg(args[refKey])
	if err != nil {
		return paneResolution{}, errors.New("op args must include ref or selector")
	}
	snap := st.snap(tabKey)
	if snap == nil {
		return paneResolution{}, errors.New(paneStaleMsg)
	}
	meta, ok := snap.refs[ref]
	if !ok {
		return paneResolution{}, errors.New(paneStaleMsg)
	}
	m := meta
	return paneResolution{selector: meta.selector, meta: &m, fromRef: true}, nil
}

func refArg(v any) (int, error) {
	switch n := v.(type) {
	case int:
		return n, nil
	case float64:
		if n == math.Trunc(n) {
			return int(n), nil
		}
	case string:
		if n != "" {
			if i, err := strconv.Atoi(n); err == nil {
				return i, nil
			}
		}
	}
	return 0, errors.New("bad ref")
}

func resolveMiss(res paneResolution) string {
	if res.fromRef {
		return paneStaleMsg
	}
	return "no element matched selector: " + res.selector
}

// assertPaneFresh mirrors assertSnapshotFresh: a ref op refuses when the page
// navigated since its snapshot.
func assertPaneFresh(ctx context.Context, drv paneDriver, st *paneOpState, tabKey string, res paneResolution) error {
	if !res.fromRef {
		return nil
	}
	snap := st.snap(tabKey)
	if snap == nil || snap.url == "" {
		return errors.New(paneStaleMsg)
	}
	cur, err := drv.evalJSON(ctx, `({url:String(location.href)})`)
	if err != nil {
		return err
	}
	if u, _ := cur["url"].(string); u != "" && u != snap.url {
		return errors.New(paneStaleMsg)
	}
	return nil
}

func aimPane(ctx context.Context, drv paneDriver, res paneResolution, withSig bool) (map[string]any, error) {
	expectTag, expectText := "", ""
	if res.meta != nil {
		expectTag, expectText = res.meta.tag, res.meta.text
	}
	aim, err := drv.evalJSON(ctx, aimExpr(res.selector, expectTag, expectText, withSig))
	if err != nil {
		return nil, err
	}
	if found, _ := aim["found"].(bool); !found {
		if truthy(aim["drift"]) {
			tag, _ := aim["tag"].(string)
			txt, _ := aim["text"].(string)
			if len([]rune(txt)) > 60 {
				txt = string([]rune(txt)[:60])
			}
			return nil, fmt.Errorf("%s (ref now points at %s %q)", paneStaleMsg, tag, txt)
		}
		if truthy(aim["offscreen"]) {
			return nil, fmt.Errorf("element is completely outside the viewport: %s", res.selector)
		}
		return nil, errors.New(resolveMiss(res))
	}
	if truthy(aim["blocked"]) {
		ht, _ := aim["hitTag"].(string)
		hx, _ := aim["hitText"].(string)
		return nil, fmt.Errorf("click point blocked by overlay: %s %q", ht, hx)
	}
	return aim, nil
}

func aimXY(aim map[string]any) (float64, float64) {
	return numFloat(aim["x"], 0), numFloat(aim["y"], 0)
}

func markPane(res map[string]any, drv paneDriver) map[string]any {
	for k, v := range drv.surface() {
		res[k] = v
	}
	return res
}

// ---- human-shaped input (the extension's HUMAN block, in Go)--------------

func humanRange(min, max float64) float64 { return min + rand.Float64()*(max-min) }

func humanSleep(ctx context.Context, scale, minMs, maxMs float64) error {
	ms := int64(math.Round(humanRange(minMs, maxMs) * scale))
	if ms <= 0 {
		return nil
	}
	t := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *paneOpState) humanStart(key string, toX, toY float64) (float64, float64) {
	if p, ok := s.ptrGet(key); ok {
		return p[0], p[1]
	}
	dx := humanRange(120, 320)
	if toX >= 260 {
		dx = -dx
	}
	return math.Max(1, math.Round(toX+dx)), math.Max(1, math.Round(toY+humanRange(-180, 180)))
}

func humanMove(ctx context.Context, drv paneDriver, st *paneOpState, tabKey string, toX, toY float64) error {
	scale := drv.scale()
	fromX, fromY := st.humanStart(tabKey, toX, toY)
	dx, dy := toX-fromX, toY-fromY
	dist := math.Sqrt(dx*dx + dy*dy)
	move := func(x, y float64) error {
		_, err := drv.call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved", "x": math.Max(1, math.Round(x)), "y": math.Max(1, math.Round(y)),
			"buttons": 0.0, "pointerType": "mouse",
		})
		return err
	}
	if dist < 2 {
		if err := move(toX, toY); err != nil {
			return err
		}
		st.ptrSet(tabKey, toX, toY)
		return nil
	}
	steps := int(math.Round(dist / 90))
	if steps < 3 {
		steps = 3
	}
	if steps > 9 {
		steps = 9
	}
	bendX := humanRange(-1, 1) * math.Min(90, math.Abs(dx)*0.3+24)
	bendY := humanRange(-1, 1) * math.Min(90, math.Abs(dy)*0.3+24)
	cx, cy := fromX+dx/2+bendX, fromY+dy/2+bendY
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		mt := 1 - t
		x := mt*mt*fromX + 2*mt*t*cx + t*t*toX
		y := mt*mt*fromY + 2*mt*t*cy + t*t*toY
		if i < steps {
			x += humanRange(-1.2, 1.2)
			y += humanRange(-1.2, 1.2)
		}
		if err := move(x, y); err != nil {
			return err
		}
		if err := humanSleep(ctx, scale, 4, 16); err != nil {
			return err
		}
	}
	st.ptrSet(tabKey, toX, toY)
	return nil
}

type paneClickOpts struct {
	button    string
	clicks    int
	modifiers int
	modList   []string
	rect      map[string]any
}

var paneButtonBits = map[string]int{"left": 1, "right": 2, "middle": 4}

func parseModifiersPane(raw any) ([]string, int, error) {
	var list []string
	mask := 0
	items, _ := raw.([]any)
	for _, item := range items {
		name := paneModifierName(fmt.Sprint(item))
		if name == "" {
			return nil, 0, fmt.Errorf("unsupported modifier: %v (Alt, Ctrl, Meta, Shift)", item)
		}
		seen := false
		for _, n := range list {
			if n == name {
				seen = true
			}
		}
		if seen {
			continue
		}
		list = append(list, name)
		mask |= paneModBits[name]
	}
	return list, mask, nil
}

func parseClickOptsPane(args map[string]any) (paneClickOpts, error) {
	button := "left"
	if raw, ok := args["button"]; ok && raw != nil {
		button = strings.ToLower(fmt.Sprint(raw))
	}
	if _, ok := paneButtonBits[button]; !ok {
		return paneClickOpts{}, fmt.Errorf("unsupported button: %v (left, right, middle)", args["button"])
	}
	clicks := 1
	if raw, ok := args["clicks"]; ok && raw != nil {
		clicks = int(numFloat(raw, 0))
		if f, isF := raw.(float64); isF && f != math.Trunc(f) {
			clicks = -1
		}
	}
	if clicks != 1 && clicks != 2 {
		return paneClickOpts{}, fmt.Errorf("unsupported clicks: %v (1 or 2)", args["clicks"])
	}
	list, mask, err := parseModifiersPane(args["modifiers"])
	if err != nil {
		return paneClickOpts{}, err
	}
	return paneClickOpts{button: button, clicks: clicks, modifiers: mask, modList: list}, nil
}

func mouseClickPane(ctx context.Context, drv paneDriver, st *paneOpState, tabKey string, x, y float64, opts paneClickOpts) (float64, float64, error) {
	scale := drv.scale()
	atX, atY := humanClickPoint(x, y, opts.rect)
	bits := paneButtonBits[opts.button]
	// callWatch sends one input command but stops waiting the moment a JS
	// dialog goes modal: Chrome does not answer the triggering command until
	// the dialog is handled, and the dialog op is the only way out.
	callWatch := func(method string, params map[string]any) error {
		done := make(chan error, 1)
		go func() {
			_, err := drv.call(ctx, method, params)
			done <- err
		}()
		tick := time.NewTicker(25 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case err := <-done:
				return err
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
				if drv.dialogOpen(tabKey) {
					return errPaneDialogOpen
				}
			}
		}
	}
	press := func(clickCount int) error {
		if err := callWatch("Input.dispatchMouseEvent", map[string]any{
			"type": "mousePressed", "x": atX, "y": atY, "button": opts.button,
			"buttons": float64(bits), "clickCount": float64(clickCount),
			"modifiers": float64(opts.modifiers), "pointerType": "mouse",
		}); err != nil {
			return err
		}
		if err := humanSleep(ctx, scale, 40, 110); err != nil {
			return err
		}
		// The click handler (and any dialog it opens) runs on release.
		return callWatch("Input.dispatchMouseEvent", map[string]any{
			"type": "mouseReleased", "x": atX, "y": atY, "button": opts.button,
			"buttons": 0.0, "clickCount": float64(clickCount),
			"modifiers": float64(opts.modifiers), "pointerType": "mouse",
		})
	}
	if err := humanSleep(ctx, scale, 30, 110); err != nil {
		return 0, 0, err
	}
	if err := humanMove(ctx, drv, st, tabKey, atX, atY); err != nil {
		return 0, 0, err
	}
	if err := humanSleep(ctx, scale, 40, 130); err != nil {
		return 0, 0, err
	}
	held := 0
	var heldNames []string
	for _, name := range []string{"alt", "ctrl", "meta", "shift"} {
		if opts.modifiers&paneModBits[name] == 0 {
			continue
		}
		held |= paneModBits[name]
		heldNames = append(heldNames, name)
		if err := modifierKeyEventPane(ctx, drv, name, "rawKeyDown", held); err != nil {
			return 0, 0, err
		}
		if err := humanSleep(ctx, scale, 10, 35); err != nil {
			return 0, 0, err
		}
	}
	if err := press(1); err != nil {
		return 0, 0, err
	}
	if opts.clicks == 2 {
		if err := humanSleep(ctx, scale, 60, 120); err != nil {
			return 0, 0, err
		}
		if err := press(2); err != nil {
			return 0, 0, err
		}
	}
	for i := len(heldNames) - 1; i >= 0; i-- {
		held &^= paneModBits[heldNames[i]]
		if err := humanSleep(ctx, scale, 10, 30); err != nil {
			return 0, 0, err
		}
		if err := modifierKeyEventPane(ctx, drv, heldNames[i], "keyUp", held); err != nil {
			return 0, 0, err
		}
	}
	return atX, atY, nil
}

func humanClickPoint(x, y float64, rect map[string]any) (float64, float64) {
	if rect == nil {
		return x, y
	}
	rx := numFloat(rect["x"], 0)
	ry := numFloat(rect["y"], 0)
	rw := numFloat(rect["w"], 0)
	rh := numFloat(rect["h"], 0)
	if rw < 8 || rh < 8 {
		return x, y
	}
	jx := math.Min(2, math.Max(0, math.Floor((rw-4)/2)))
	jy := math.Min(2, math.Max(0, math.Floor((rh-4)/2)))
	px := x + math.Round(humanRange(-jx, jx))
	py := y + math.Round(humanRange(-jy, jy))
	px = math.Min(math.Max(px, rx+1), rx+rw-1)
	py = math.Min(math.Max(py, ry+1), ry+rh-1)
	return px, py
}

var paneModBits = map[string]int{"alt": 1, "ctrl": 2, "meta": 4, "shift": 8}

func paneModifierName(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "alt", "option":
		return "alt"
	case "ctrl", "control":
		return "ctrl"
	case "meta", "cmd", "command", "win", "super":
		return "meta"
	case "shift":
		return "shift"
	}
	return ""
}

var paneModifierKeys = map[string]struct {
	key, code string
	vk        int
}{
	"alt":   {"Alt", "AltLeft", 18},
	"ctrl":  {"Control", "ControlLeft", 17},
	"meta":  {"Meta", "MetaLeft", 91},
	"shift": {"Shift", "ShiftLeft", 16},
}

func modifierKeyEventPane(ctx context.Context, drv paneDriver, name, typ string, mask int) error {
	m := paneModifierKeys[name]
	_, err := drv.call(ctx, "Input.dispatchKeyEvent", map[string]any{
		"type": typ, "key": m.key, "code": m.code, "modifiers": float64(mask),
		"windowsVirtualKeyCode": float64(m.vk), "nativeVirtualKeyCode": float64(m.vk),
	})
	return err
}

type paneKeyDef struct {
	key, code, text string
	vk              int
	hasText         bool
}

func paneKeyDefFor(name string) (paneKeyDef, bool) {
	switch name {
	case "Enter":
		return paneKeyDef{"Enter", "Enter", "\r", 13, true}, true
	case "Tab":
		return paneKeyDef{"Tab", "Tab", "", 9, false}, true
	case "Escape":
		return paneKeyDef{"Escape", "Escape", "", 27, false}, true
	case "Backspace":
		return paneKeyDef{"Backspace", "Backspace", "\b", 8, true}, true
	case "Delete":
		return paneKeyDef{"Delete", "Delete", "", 46, false}, true
	case "Space":
		return paneKeyDef{" ", "Space", " ", 32, true}, true
	case "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Home", "End", "PageUp", "PageDown", "Insert":
		return paneKeyDef{name, name, "", keyCodeFor(name), false}, true
	}
	if strings.HasPrefix(name, "F") {
		if n, err := strconv.Atoi(name[1:]); err == nil && n >= 1 && n <= 12 {
			return paneKeyDef{name, name, "", 111 + n, false}, true
		}
	}
	r := []rune(name)
	if len(r) == 1 {
		ch := string(r[0])
		up := strings.ToUpper(ch)
		vk := int([]rune(up)[0])
		return paneKeyDef{ch, codeForKey(ch), ch, vk, true}, true
	}
	return paneKeyDef{}, false
}

// pressKeyPane mirrors the extension's pressKey: modifier rawKeyDown/keyUp
// pairs around the key, text only without Ctrl/Meta.
func pressKeyPane(ctx context.Context, drv paneDriver, named string, args map[string]any) (string, []string, error) {
	parts := strings.Split(named, "+")
	var modList []string
	mask := 0
	addMod := func(n string) {
		for _, m := range modList {
			if m == n {
				return
			}
		}
		modList = append(modList, n)
		mask |= paneModBits[n]
	}
	last := len(parts) - 1
	for last > 0 && parts[last] == "" {
		last--
	}
	for i := 0; i < last; i++ {
		n := paneModifierName(parts[i])
		if n == "" {
			return "", nil, fmt.Errorf("unsupported modifier: %s (Alt, Ctrl, Meta, Shift)", parts[i])
		}
		addMod(n)
	}
	extra, _, err := parseModifiersPane(args["modifiers"])
	if err != nil {
		return "", nil, err
	}
	for _, n := range extra {
		addMod(n)
	}
	def, ok := paneKeyDefFor(strings.Join(parts[last:], "+"))
	if !ok {
		return "", nil, fmt.Errorf("unsupported key: %s (named keys, a single character, or a Ctrl/Cmd/Alt/Shift combo)", named)
	}
	scale := drv.scale()
	wantsText := def.hasText && (mask&(paneModBits["ctrl"]|paneModBits["meta"]) == 0)
	downType := "rawKeyDown"
	if wantsText {
		downType = "keyDown"
	}
	down := map[string]any{
		"type": downType, "key": def.key, "code": def.code, "modifiers": float64(mask),
		"windowsVirtualKeyCode": float64(def.vk), "nativeVirtualKeyCode": float64(def.vk),
	}
	if wantsText {
		down["text"] = def.text
	}
	if err := humanSleep(ctx, scale, 30, 110); err != nil {
		return "", nil, err
	}
	held := 0
	var downMods []string
	for _, name := range modList {
		held |= paneModBits[name]
		downMods = append(downMods, name)
		if err := modifierKeyEventPane(ctx, drv, name, "rawKeyDown", held); err != nil {
			return "", nil, err
		}
		if err := humanSleep(ctx, scale, 8, 30); err != nil {
			return "", nil, err
		}
	}
	if _, err := drv.call(ctx, "Input.dispatchKeyEvent", down); err != nil {
		return "", nil, err
	}
	if err := humanSleep(ctx, scale, 40, 110); err != nil {
		return "", nil, err
	}
	if _, err := drv.call(ctx, "Input.dispatchKeyEvent", map[string]any{
		"type": "keyUp", "key": def.key, "code": def.code, "modifiers": float64(mask),
		"windowsVirtualKeyCode": float64(def.vk), "nativeVirtualKeyCode": float64(def.vk),
	}); err != nil {
		return "", nil, err
	}
	for i := len(downMods) - 1; i >= 0; i-- {
		held &^= paneModBits[downMods[i]]
		if err := humanSleep(ctx, scale, 8, 25); err != nil {
			return "", nil, err
		}
		if err := modifierKeyEventPane(ctx, drv, downMods[i], "keyUp", held); err != nil {
			return "", nil, err
		}
	}
	return def.key, modList, nil
}

type paneCharKey struct {
	code  string
	vk    int
	shift bool
}

var paneCharKeys = map[string]paneCharKey{
	"`": {"Backquote", 192, false}, "~": {"Backquote", 192, true},
	"-": {"Minus", 189, false}, "_": {"Minus", 189, true},
	"=": {"Equal", 187, false}, "+": {"Equal", 187, true},
	"[": {"BracketLeft", 219, false}, "{": {"BracketLeft", 219, true},
	"]": {"BracketRight", 221, false}, "}": {"BracketRight", 221, true},
	"\\": {"Backslash", 220, false}, "|": {"Backslash", 220, true},
	";": {"Semicolon", 186, false}, ":": {"Semicolon", 186, true},
	"'": {"Quote", 222, false}, "\"": {"Quote", 222, true},
	",": {"Comma", 188, false}, "<": {"Comma", 188, true},
	".": {"Period", 190, false}, ">": {"Period", 190, true},
	"/": {"Slash", 191, false}, "?": {"Slash", 191, true},
	" ": {"Space", 32, false},
	"!": {"Digit1", 49, true}, "@": {"Digit2", 50, true}, "#": {"Digit3", 51, true},
	"$": {"Digit4", 52, true}, "%": {"Digit5", 53, true}, "^": {"Digit6", 54, true},
	"&": {"Digit7", 55, true}, "*": {"Digit8", 56, true}, "(": {"Digit9", 57, true},
	")": {"Digit0", 48, true},
}

func paneCharKeyFor(ch string) (paneCharKey, string, bool) {
	if len(ch) == 1 && ch >= "a" && ch <= "z" {
		return paneCharKey{"Key" + strings.ToUpper(ch), int(strings.ToUpper(ch)[0]), false}, ch, true
	}
	if len(ch) == 1 && ch >= "A" && ch <= "Z" {
		return paneCharKey{"Key" + ch, int(ch[0]), true}, ch, true
	}
	if len(ch) == 1 && ch >= "0" && ch <= "9" {
		return paneCharKey{"Digit" + ch, int(ch[0]), false}, ch, true
	}
	k, ok := paneCharKeys[ch]
	return k, ch, ok
}

// typeTextPane mirrors the extension's typeText: one keydown/keyup pair per
// character (Shift held for shifted chars), Input.insertText only for a
// character with no key mapping.
func typeTextPane(ctx context.Context, drv paneDriver, text string) error {
	if text == "" {
		return nil
	}
	scale := drv.scale()
	chars := []string{}
	for _, r := range text {
		chars = append(chars, string(r))
	}
	perChar := (35.0+140.0)/2 + 25
	pace := 1.0
	if float64(len(chars))*perChar > 12000 {
		pace = 12000 / (float64(len(chars)) * perChar)
	}
	if err := humanSleep(ctx, scale, 30, 110); err != nil {
		return err
	}
	shiftHeld := false
	setShift := func(want bool) error {
		if want == shiftHeld {
			return nil
		}
		shiftHeld = want
		typ, mask := "keyUp", 0.0
		if want {
			typ, mask = "rawKeyDown", float64(paneModBits["shift"])
		}
		if err := modifierKeyEventPane(ctx, drv, "shift", typ, int(mask)); err != nil {
			return err
		}
		return humanSleep(ctx, scale, 8, 30)
	}
	tap := func(key, code string, vk int, ch *string) error {
		mask := 0.0
		if shiftHeld {
			mask = float64(paneModBits["shift"])
		}
		down := map[string]any{
			"type": "keyDown", "key": key, "code": code, "modifiers": mask,
			"windowsVirtualKeyCode": float64(vk), "nativeVirtualKeyCode": float64(vk),
		}
		if ch != nil {
			down["text"] = *ch
		}
		if _, err := drv.call(ctx, "Input.dispatchKeyEvent", down); err != nil {
			return err
		}
		if err := humanSleep(ctx, scale, 10, 40); err != nil {
			return err
		}
		_, err := drv.call(ctx, "Input.dispatchKeyEvent", map[string]any{
			"type": "keyUp", "key": key, "code": code, "modifiers": mask,
			"windowsVirtualKeyCode": float64(vk), "nativeVirtualKeyCode": float64(vk),
		})
		return err
	}
	for _, ch := range chars {
		switch ch {
		case "\n", "\r":
			if err := setShift(false); err != nil {
				return err
			}
			cr := "\r"
			if err := tap("Enter", "Enter", 13, &cr); err != nil {
				return err
			}
		case "\t":
			if err := setShift(false); err != nil {
				return err
			}
			if err := tap("Tab", "Tab", 9, nil); err != nil {
				return err
			}
		default:
			k, _, ok := paneCharKeyFor(ch)
			if !ok {
				if err := setShift(false); err != nil {
					return err
				}
				if _, err := drv.call(ctx, "Input.insertText", map[string]any{"text": ch}); err != nil {
					return err
				}
			} else {
				if err := setShift(k.shift); err != nil {
					return err
				}
				c := ch
				if err := tap(ch, k.code, k.vk, &c); err != nil {
					return err
				}
			}
		}
		if err := humanSleep(ctx, scale*pace, 35, 140); err != nil {
			return err
		}
		if ch == " " {
			if err := humanSleep(ctx, scale*pace, 120, 320); err != nil {
				return err
			}
		} else if pace == 1 && rand.Float64() < 0.05 {
			if err := humanSleep(ctx, scale, 150, 400); err != nil {
				return err
			}
		}
	}
	return setShift(false)
}

// ---- the ops --------------------------------------------------------------

func paneSnapshotOp(ctx context.Context, drv paneDriver, st *paneOpState, tabKey string, tabID int64, args map[string]any) (map[string]any, error) {
	query, _ := args["query"].(string)
	limit := 0
	if v, ok := args["limit"]; ok {
		if n := int(numFloat(v, 0)); n > 0 {
			limit = n
		}
	}
	var scroll map[string]any
	var wantScrollX, wantScrollY *int
	if sc, ok := args["scroll"].(map[string]any); ok {
		scroll = map[string]any{}
		if x, ok := sc["x"]; ok && x != nil {
			n := int(math.Round(numFloat(x, 0)))
			scroll["x"] = n
			wantScrollX = &n
		}
		if y, ok := args["scroll"].(map[string]any)["y"]; ok && y != nil {
			n := int(math.Round(numFloat(y, 0)))
			scroll["y"] = n
			wantScrollY = &n
		}
		if len(scroll) == 0 {
			scroll = nil
			wantScrollX, wantScrollY = nil, nil
		}
	}
	type emuT struct {
		w, h int
		dpr  float64
	}
	var emu *emuT
	emuApplied := false
	if raw, present := args["viewport"]; present && raw != nil {
		vp, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("viewport requires numeric w and h")
		}
		w, wok := vp["w"]
		h, hok := vp["h"]
		if !wok || !hok || w == nil || h == nil {
			return nil, errors.New("viewport requires numeric w and h")
		}
		dpr := numFloat(vp["dpr"], 1)
		if dpr <= 0 {
			dpr = 1
		}
		emu = &emuT{
			w:   int(math.Min(3840, math.Max(320, math.Round(numFloat(w, 0))))),
			h:   int(math.Min(2160, math.Max(240, math.Round(numFloat(h, 0))))),
			dpr: math.Min(3, math.Max(1, dpr)),
		}
	}
	if emu != nil {
		res, err := drv.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
			"width": float64(emu.w), "height": float64(emu.h), "deviceScaleFactor": emu.dpr, "mobile": false,
		})
		emuApplied = err == nil && !truthy(res["unsupported"])
		defer func() {
			// Bounded: a live-but-unresponsive Chrome must not hang the op in
			// its deferred cleanup (the snapshot reply is already in hand).
			cctx, cancel := context.WithTimeout(context.Background(), paneEmulationClearTimeout)
			defer cancel()
			_, _ = drv.call(cctx, "Emulation.clearDeviceMetricsOverride", map[string]any{})
		}()
	}
	expr := snapshotExpr(query, limit, truthy(args["rects"]), truthy(args["viewportOnly"]), scroll)
	reply, err := drv.evalResult(ctx, expr, true)
	if err != nil {
		return nil, err
	}
	result := evalResultValue(reply)
	if ex, ok := reply["exceptionDetails"].(map[string]any); ok && ex != nil {
		if txt, _ := ex["text"].(string); txt != "" {
			return nil, fmt.Errorf("panebrowser: evaluate failed: %s", txt)
		}
		return nil, errors.New("panebrowser: evaluate failed")
	}
	var parsed map[string]any
	switch v := result["value"].(type) {
	case string:
		if v == "" {
			return nil, errors.New("snapshot script returned no data")
		}
		if err := json.Unmarshal([]byte(v), &parsed); err != nil {
			return nil, errors.New("snapshot script returned invalid JSON")
		}
	case map[string]any:
		parsed = v
	default:
		return nil, errors.New("snapshot script returned no data")
	}
	refs := map[int]paneRefMeta{}
	if els, ok := parsed["elements"].([]any); ok {
		for _, e := range els {
			em, ok := e.(map[string]any)
			if !ok {
				continue
			}
			refF, isF := em["ref"].(float64)
			sel, _ := em["selector"].(string)
			if !isF || sel == "" {
				continue
			}
			tag, _ := em["tn"].(string)
			txt, _ := em["text"].(string)
			if r := []rune(txt); len(r) > 80 {
				txt = string(r[:80])
			}
			refs[int(refF)] = paneRefMeta{selector: sel, tag: tag, text: txt}
		}
	}
	url, _ := parsed["url"].(string)
	st.setSnap(tabKey, &paneSnap{refs: refs, url: url})
	if vp, ok := parsed["viewport"].(map[string]any); ok {
		if _, isNum := vp["dpr"].(float64); !isNum {
			d := 1.0
			if emuApplied && emu != nil {
				d = emu.dpr
			}
			vp["dpr"] = d
		}
		vp["emulated"] = emuApplied
		if wantScrollX != nil {
			vp["wantScrollX"] = float64(*wantScrollX)
		}
		if wantScrollY != nil {
			vp["wantScrollY"] = float64(*wantScrollY)
		}
	}
	parsed["tabId"] = tabID
	return markPane(parsed, drv), nil
}

func paneClickOp(ctx context.Context, drv paneDriver, st *paneOpState, tabKey string, tabID int64, args map[string]any) (map[string]any, error) {
	opts, err := parseClickOptsPane(args)
	if err != nil {
		return nil, err
	}
	res, err := resolvePaneSel(st, tabKey, args, "ref", "selector")
	if err != nil {
		return nil, err
	}
	if err := assertPaneFresh(ctx, drv, st, tabKey, res); err != nil {
		return nil, err
	}
	aim, err := aimPane(ctx, drv, res, true)
	if err != nil {
		return nil, err
	}
	x, y := aimXY(aim)
	opts.rect, _ = aim["rect"].(map[string]any)
	before := map[int64]bool{}
	for _, id := range drv.tabIDs(ctx) {
		before[id] = true
	}
	px, py, err := mouseClickPane(ctx, drv, st, tabKey, x, y, opts)
	if errors.Is(err, errPaneDialogOpen) {
		return markPane(map[string]any{
			"tabId": tabID, "tab": tabID, "x": x, "y": y,
			"button": opts.button, "clicks": float64(opts.clicks),
			"url": mustStr(aim["url"]), "title": mustStr(aim["title"]),
			"changed": true, "openedTabs": []any{}, "dialogOpen": true,
		}, drv), nil
	}
	if err != nil {
		return nil, err
	}
	if err := humanSleep(ctx, drv.scale(), 120, 120); err != nil {
		return nil, err
	}
	post, perr := drv.evalJSON(ctx, panePostClickTmpl)
	var postM map[string]any
	if perr == nil {
		postM = post
	}
	opened := []int64{}
	for _, id := range drv.tabIDs(ctx) {
		if !before[id] && id != tabID {
			opened = append(opened, id)
		}
	}
	sortInt64s(opened)
	postURL, _ := aim["url"].(string)
	postTitle, _ := aim["title"].(string)
	changed := true
	if postM != nil {
		pu, _ := postM["url"].(string)
		pt, _ := postM["title"].(string)
		preSig, _ := aim["sig"].(string)
		postSig, _ := postM["sig"].(string)
		if pu != "" {
			postURL = pu
		}
		if pt != "" {
			postTitle = pt
		}
		changed = pu != mustStr(aim["url"]) || pt != mustStr(aim["title"]) ||
			(preSig != "" && postSig != "" && postSig != preSig)
	}
	if len(opened) > 0 {
		changed = true
	}
	openedAny := make([]any, 0, len(opened))
	for _, id := range opened {
		openedAny = append(openedAny, id)
	}
	return markPane(map[string]any{
		"tabId": tabID, "tab": tabID, "x": px, "y": py,
		"button": opts.button, "clicks": float64(opts.clicks),
		"url": postURL, "title": postTitle, "changed": changed, "openedTabs": openedAny,
	}, drv), nil
}

func mustStr(v any) string { s, _ := v.(string); return s }

func sortInt64s(v []int64) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j] < v[j-1]; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}

func paneRectOp(ctx context.Context, drv paneDriver, st *paneOpState, tabKey string, tabID int64, args map[string]any) (map[string]any, error) {
	res, err := resolvePaneSel(st, tabKey, args, "ref", "selector")
	if err != nil {
		return nil, err
	}
	if err := assertPaneFresh(ctx, drv, st, tabKey, res); err != nil {
		return nil, err
	}
	aim, err := aimPane(ctx, drv, res, false)
	if err != nil {
		return nil, err
	}
	x, y := aimXY(aim)
	return markPane(map[string]any{
		"tabId": tabID, "tab": tabID, "x": x, "y": y, "rect": aim["rect"],
		"url": mustStr(aim["url"]), "title": mustStr(aim["title"]),
		"tag": mustStr(aim["tag"]), "text": mustStr(aim["text"]),
	}, drv), nil
}

func paneHoverOp(ctx context.Context, drv paneDriver, st *paneOpState, tabKey string, tabID int64, args map[string]any) (map[string]any, error) {
	res, err := resolvePaneSel(st, tabKey, args, "ref", "selector")
	if err != nil {
		return nil, err
	}
	if err := assertPaneFresh(ctx, drv, st, tabKey, res); err != nil {
		return nil, err
	}
	aim, err := aimPane(ctx, drv, res, false)
	if err != nil {
		return nil, err
	}
	x, y := aimXY(aim)
	if err := humanMove(ctx, drv, st, tabKey, x, y); err != nil {
		return nil, err
	}
	if err := humanSleep(ctx, drv.scale(), 40, 130); err != nil {
		return nil, err
	}
	return markPane(map[string]any{
		"tabId": tabID, "tab": tabID, "x": x, "y": y,
		"tag": mustStr(aim["tag"]), "text": mustStr(aim["text"]),
	}, drv), nil
}

func paneDragOp(ctx context.Context, drv paneDriver, st *paneOpState, tabKey string, tabID int64, args map[string]any) (map[string]any, error) {
	from, err := resolvePaneSel(st, tabKey, args, "fromRef", "fromSelector")
	if err != nil {
		return nil, err
	}
	to, err := resolvePaneSel(st, tabKey, args, "toRef", "toSelector")
	if err != nil {
		return nil, err
	}
	if err := assertPaneFresh(ctx, drv, st, tabKey, from); err != nil {
		return nil, err
	}
	if err := assertPaneFresh(ctx, drv, st, tabKey, to); err != nil {
		return nil, err
	}
	steps := 12
	if v, ok := args["steps"]; ok && v != nil {
		if n := int(numFloat(v, 12)); n != 0 || v != nil {
			steps = n
		}
	}
	if steps < 2 {
		steps = 2
	}
	if steps > 60 {
		steps = 60
	}
	p1, err := aimPane(ctx, drv, from, false)
	if err != nil {
		return nil, err
	}
	p2, err := aimPane(ctx, drv, to, false)
	if err != nil {
		return nil, err
	}
	x1, y1 := aimXY(p1)
	x2, y2 := aimXY(p2)
	scale := drv.scale()
	if err := humanMove(ctx, drv, st, tabKey, x1, y1); err != nil {
		return nil, err
	}
	if err := humanSleep(ctx, scale, 40, 130); err != nil {
		return nil, err
	}
	if _, err := drv.call(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mousePressed", "x": x1, "y": y1, "button": "left", "buttons": 1.0, "clickCount": 1.0,
	}); err != nil {
		return nil, err
	}
	if err := humanSleep(ctx, scale, 40, 110); err != nil {
		return nil, err
	}
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps+1)
		x := math.Round(x1 + (x2-x1)*t)
		y := math.Round(y1 + (y2-y1)*t)
		if _, err := drv.call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved", "x": x, "y": y, "buttons": 1.0,
		}); err != nil {
			return nil, err
		}
		if err := humanSleep(ctx, scale, 8, 24); err != nil {
			return nil, err
		}
	}
	if _, err := drv.call(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseReleased", "x": x2, "y": y2, "button": "left", "buttons": 0.0, "clickCount": 1.0,
	}); err != nil {
		return nil, err
	}
	st.ptrSet(tabKey, x2, y2)
	return markPane(map[string]any{
		"tabId": tabID, "tab": tabID,
		"from":  map[string]any{"x": x1, "y": y1},
		"to":    map[string]any{"x": x2, "y": y2},
		"steps": float64(steps),
	}, drv), nil
}

func paneTypeOp(ctx context.Context, drv paneDriver, st *paneOpState, tabKey string, tabID int64, args map[string]any) (map[string]any, error) {
	text, _ := args["text"].(string)
	submit := truthy(args["submit"])
	res, err := resolvePaneSel(st, tabKey, args, "ref", "selector")
	if err != nil {
		return nil, err
	}
	if err := assertPaneFresh(ctx, drv, st, tabKey, res); err != nil {
		return nil, err
	}
	pre, err := drv.evalJSON(ctx, fillTmpl(panePrepareTypeTrueTmpl, "__SEL__", jsStr(res.selector)))
	if err != nil {
		return nil, err
	}
	if !truthy(pre["found"]) {
		if truthy(pre["disabled"]) {
			return nil, fmt.Errorf("element is disabled or read-only: %s", res.selector)
		}
		return nil, errors.New(resolveMiss(res))
	}
	if !truthy(pre["typeable"]) {
		return nil, fmt.Errorf("element does not accept typed text: %s", res.selector)
	}
	aim, err := aimPane(ctx, drv, res, false)
	if err != nil {
		return nil, err
	}
	x, y := aimXY(aim)
	if _, _, err := mouseClickPane(ctx, drv, st, tabKey, x, y, paneClickOpts{button: "left", clicks: 1}); err != nil {
		return nil, err
	}
	prep, err := drv.evalJSON(ctx, fillTmpl(panePrepareTypeFalseTmpl, "__SEL__", jsStr(res.selector)))
	if err != nil {
		return nil, err
	}
	if !truthy(prep["found"]) {
		if truthy(prep["disabled"]) {
			return nil, fmt.Errorf("element is disabled or read-only: %s", res.selector)
		}
		return nil, errors.New(resolveMiss(res))
	}
	if err := typeTextPane(ctx, drv, text); err != nil {
		return nil, err
	}
	rb, _ := drv.evalJSON(ctx, fillTmpl(paneReadBackTmpl, "__SEL__", jsStr(res.selector)))
	value := ""
	if rb != nil {
		value, _ = rb["value"].(string)
	}
	if submit {
		if _, _, err := pressKeyPane(ctx, drv, "Enter", map[string]any{}); err != nil {
			return nil, err
		}
	}
	return markPane(map[string]any{
		"tabId": tabID, "tab": tabID, "typed": float64(len([]rune(text))),
		"submit": submit, "cleared": truthy(prep["cleared"]), "value": value,
	}, drv), nil
}

func paneSelectOp(ctx context.Context, drv paneDriver, st *paneOpState, tabKey string, tabID int64, args map[string]any) (map[string]any, error) {
	kind, want, err := paneSelectPick(args)
	if err != nil {
		return nil, err
	}
	res, err := resolvePaneSel(st, tabKey, args, "ref", "selector")
	if err != nil {
		return nil, err
	}
	if err := assertPaneFresh(ctx, drv, st, tabKey, res); err != nil {
		return nil, err
	}
	expr := fillTmpl(paneSelectTmpl, "__SEL__", jsStr(res.selector), "__KIND__", jsStr(kind), "__VAL__", jsRaw(want))
	v, err := drv.evalJSON(ctx, expr)
	if err != nil {
		return nil, err
	}
	if !truthy(v["found"]) {
		if truthy(v["disabled"]) {
			return nil, fmt.Errorf("element is disabled or read-only: %s", res.selector)
		}
		return nil, errors.New(resolveMiss(res))
	}
	if truthy(v["notSelect"]) {
		return nil, fmt.Errorf("element is not a <select>: %s", res.selector)
	}
	if !truthy(v["matched"]) {
		return nil, fmt.Errorf("no option matches %s %s (<select> has %d options)", kind, jsStr(fmt.Sprint(want)), int(numFloat(v["options"], 0)))
	}
	return markPane(map[string]any{
		"tabId": tabID, "tab": tabID,
		"value": mustStr(v["value"]), "label": mustStr(v["label"]),
		"index": v["index"], "changed": truthy(v["changed"]),
	}, drv), nil
}

func jsRaw(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func paneSelectPick(args map[string]any) (string, any, error) {
	given := []string{}
	for _, k := range []string{"value", "label", "index"} {
		if v, ok := args[k]; ok && v != nil {
			given = append(given, k)
		}
	}
	if len(given) > 1 {
		return "", nil, errors.New("select takes exactly one of value, label or index")
	}
	if len(given) == 0 {
		return "index", 0, nil
	}
	kind := given[0]
	if kind == "index" {
		n := numFloat(args["index"], 0)
		if n != math.Trunc(n) || n < 0 {
			return "", nil, errors.New("select index must be a non-negative integer")
		}
		return kind, int(n), nil
	}
	s, ok := args[kind].(string)
	if !ok {
		return "", nil, fmt.Errorf("select %s must be a string", kind)
	}
	return kind, s, nil
}

func validUploadPath(p string) bool {
	if p == "" {
		return false
	}
	if p[0] == '/' {
		return true
	}
	return len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func uploadBasename(p string) string {
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return p
	}
	return parts[len(parts)-1]
}

func paneUploadOp(ctx context.Context, drv paneDriver, st *paneOpState, tabKey string, tabID int64, args map[string]any) (map[string]any, error) {
	rawFiles, _ := args["files"].([]any)
	var files []string
	valid := len(rawFiles) >= 1 && len(rawFiles) <= 10
	if valid {
		for _, f := range rawFiles {
			s, ok := f.(string)
			if !ok || !validUploadPath(s) {
				valid = false
				break
			}
			files = append(files, s)
		}
	}
	if !valid {
		return nil, errors.New("files must be 1..10 absolute paths")
	}
	res, err := resolvePaneSel(st, tabKey, args, "ref", "selector")
	if err != nil {
		return nil, err
	}
	if err := assertPaneFresh(ctx, drv, st, tabKey, res); err != nil {
		return nil, err
	}
	probe, err := drv.evalJSON(ctx, fillTmpl(paneUploadProbeTmpl, "__SEL__", jsStr(res.selector)))
	if err != nil {
		return nil, err
	}
	if !truthy(probe["found"]) {
		return nil, errors.New(resolveMiss(res))
	}
	if !truthy(probe["isFile"]) {
		return nil, fmt.Errorf("element is not a file input: %s", res.selector)
	}
	objExpr := fillTmpl("(() => {"+paneQSource+"return q(__SEL__); })()", "__SEL__", jsStr(res.selector))
	result, err := drv.evalResult(ctx, objExpr, false)
	if err != nil {
		return nil, err
	}
	objectID, _ := evalResultValue(result)["objectId"].(string)
	if objectID == "" {
		return nil, fmt.Errorf("could not resolve the file input: %s", res.selector)
	}
	if _, err := drv.call(ctx, "DOM.enable", map[string]any{}); err != nil {
		return nil, err
	}
	fileAny := make([]any, 0, len(files))
	names := make([]any, 0, len(files))
	for _, f := range files {
		fileAny = append(fileAny, f)
		names = append(names, uploadBasename(f))
	}
	if _, err := drv.call(ctx, "DOM.setFileInputFiles", map[string]any{"files": fileAny, "objectId": objectID}); err != nil {
		return nil, err
	}
	return markPane(map[string]any{
		"tabId": tabID, "tab": tabID, "count": float64(len(files)), "names": names,
	}, drv), nil
}

func paneWaitOp(ctx context.Context, drv paneDriver, tabID int64, args map[string]any) (map[string]any, error) {
	selector, _ := args["selector"].(string)
	text, _ := args["text"].(string)
	if selector == "" && text == "" {
		return nil, errors.New("wait requires selector or text")
	}
	timeoutMs := 5000
	if v, ok := args["timeoutMs"]; ok && v != nil {
		timeoutMs = int(math.Round(numFloat(v, 5000)))
	}
	timeoutMs = int(math.Min(30000, math.Max(100, float64(timeoutMs))))
	intervalMs := 100
	if v, ok := args["intervalMs"]; ok && v != nil {
		intervalMs = int(math.Round(numFloat(v, 100)))
	}
	intervalMs = int(math.Min(1000, math.Max(50, float64(intervalMs))))
	v, err := drv.evalJSON(ctx, waitExpr(selector, text, timeoutMs, intervalMs))
	if err != nil {
		return nil, err
	}
	elapsed := int64(numFloat(v["elapsedMs"], 0))
	if elapsed < 0 {
		elapsed = 0
	}
	return markPane(map[string]any{
		"tabId": tabID, "tab": tabID, "found": truthy(v["found"]),
		"elapsedMs": float64(elapsed), "url": mustStr(v["url"]), "title": mustStr(v["title"]),
	}, drv), nil
}

func paneKeyOp(ctx context.Context, drv paneDriver, tabID int64, args map[string]any) (map[string]any, error) {
	key, _ := args["key"].(string)
	if key == "" {
		return nil, errors.New("key requires args.key")
	}
	pressed, mods, err := pressKeyPane(ctx, drv, key, args)
	if err != nil {
		return nil, err
	}
	modAny := make([]any, 0, len(mods))
	for _, m := range mods {
		modAny = append(modAny, m)
	}
	return markPane(map[string]any{
		"tabId": tabID, "tab": tabID, "pressed": key, "key": pressed, "modifiers": modAny,
	}, drv), nil
}

// paneHumanScale is the input pacing scale for the pane lanes (same knob
// shape as the extension harness override): 1 in real use, 0 in tests that
// drive a fake driver directly (they set their own scale).
func paneHumanScale() float64 {
	if v := strings.TrimSpace(os.Getenv("OGCODE_PANE_HUMAN_SCALE")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
			return f
		}
	}
	return 1
}

// In-page expression templates regenerated from browser-extension/background.js
// by .ogcode/scripts/gen_paneops.py — do not hand-edit; __TOKEN__ slots are filled
// with JSON-stringified values by the builders above.

const paneQSource = `function qIn(root, sel) {  const segs = String(sel).split(' >> ');  let node = null;  try { node = root.querySelector(segs[0]); } catch (e) { node = null; }  for (let i = 1; node && i < segs.length; i++) {    const sr = node.shadowRoot;    if (!sr) return null;    try { node = sr.querySelector(segs[i]); } catch (e) { node = null; }  }  return node || null;}function q(sel) {  const parts = String(sel).split(' |> ');  let doc = document, node = null;  for (let i = 0; i < parts.length; i++) {    if (i > 0) {      let cd = null;      try { cd = node && node.contentDocument ? node.contentDocument : null; } catch (e) { cd = null; }      if (!cd) return null;      doc = cd;    }    node = qIn(doc, parts[i]);    if (!node) return null;  }  return node || null;}`
const paneSnapshotTmpl = `(() => {const MAXEL = 300, MAXTEXT = 120, SELCAP = 200, JSONCAP = 50000;const WANT_RECT = __RECTS__, VONLY = __VONLY__, MEASURE = true;const SX = __SX__, SY = __SY__;if ((SX !== null || SY !== null) && typeof window.scrollTo === 'function') {  try { window.scrollTo(SX === null ? (window.scrollX || 0) : SX, SY === null ? (window.scrollY || 0) : SY); } catch (e) {}}function inViewBox(b) { return !!b && b.w > 0 && b.h > 0 && b.x < window.innerWidth && b.y < window.innerHeight && b.x + b.w > 0 && b.y + b.h > 0; }const QN = __Q__;const LIM = __LIM__;function qIn(root, sel) {  const segs = String(sel).split(' >> ');  let node = null;  try { node = root.querySelector(segs[0]); } catch (e) { node = null; }  for (let i = 1; node && i < segs.length; i++) {    const sr = node.shadowRoot;    if (!sr) return null;    try { node = sr.querySelector(segs[i]); } catch (e) { node = null; }  }  return node || null;}function q(sel) {  const parts = String(sel).split(' |> ');  let doc = document, node = null;  for (let i = 0; i < parts.length; i++) {    if (i > 0) {      let cd = null;      try { cd = node && node.contentDocument ? node.contentDocument : null; } catch (e) { cd = null; }      if (!cd) return null;      doc = cd;    }    node = qIn(doc, parts[i]);    if (!node) return null;  }  return node || null;}function norm(s) { s = s === null || s === undefined ? '' : String(s);  return s.trim().replace(/\s+/g, ' '); }function labelOf(el) {  const tn = el.tagName.toLowerCase();  const aria = (el.getAttribute && el.getAttribute('aria-label')) || '';  let text = '';  if (tn === 'input') text = aria || ((el.labels && el.labels[0] && el.labels[0].innerText) || '');  else text = (el.innerText || aria || '');  text = norm(text);  if (!text) {    const lb = (el.getAttribute && el.getAttribute('aria-labelledby')) || '';    if (lb) {      let lab = '';      for (const idv of lb.split(/\s+/)) {        if (!idv) continue;        const lbl = (el.ownerDocument || document).getElementById(idv);        if (lbl) lab += (lab ? ' ' : '') + norm(lbl.textContent);      }      if (lab) text = lab;    }  }  return text;}const SNAP_Q = 'a[href],button,input,select,textarea,[onclick],[tabindex]:not([tabindex="-1"]),[aria-labelledby],[role="button"],[role="link"],[role="tab"],[role="checkbox"],[role="radio"],[role="switch"],[role="menuitem"],[role="menuitemcheckbox"],[role="menuitemradio"],[role="option"],[role="combobox"],[role="listbox"],[role="searchbox"],[aria-haspopup],summary,[contenteditable="true"],[contenteditable=""]';const OUT = { url: String(location.href), title: document.title || '',  viewport: { w: window.innerWidth, h: window.innerHeight, dpr: window.devicePixelRatio || 1, scrollX: Math.round(window.scrollX || 0), scrollY: Math.round(window.scrollY || 0) }, elements: [], truncated: false };if (QN) OUT.totalMatching = 0;let refN = 0, matched = 0, droppedByQuery = false, droppedByLimit = false;function matchesQuery(item) {  const fields = [item.tag, item.text, item.placeholder, item.href, item.value];  for (let i = 0; i < fields.length; i++) {    const f = fields[i];    if (f && String(f).toLowerCase().indexOf(QN) !== -1) return true;  }  return QN === (item.checked ? 'checked' : 'unchecked');}function cap(s, n) { if (s === null || s === undefined) return '';  s = String(s); return s.length > n ? s.slice(0, n) : s; }function chainIn(n) {  const segs = [];  let cur = n;  for (let i = 0; cur && cur.nodeType === 1 && i < 15; i++) {    if (cur.id) { try { const s = '#' + CSS.escape(cur.id);      if (qIn(cur.ownerDocument || document, s) === cur) { segs.unshift(s); return segs.join(' > '); } } catch (e) {} }    let name = cur.tagName.toLowerCase();    if (name === 'html' || name === 'body') { segs.unshift(name); return segs.join(' > '); }    const p = cur.parentElement;    if (p) {      let idx = 1, count = 0;      for (let j = 0; j < p.children.length; j++) {        if (p.children[j].tagName === cur.tagName) { count++; if (p.children[j] === cur) idx = count; }      }      if (count > 1) name += ':nth-of-type(' + idx + ')';    }    segs.unshift(name);    if (!p) return segs.join(' > ');    cur = p;  }  return segs.join(' > ');}function selOf(el) {  const sdoc = el.ownerDocument || document;  if (el.id) { try { const s = '#' + CSS.escape(el.id);    if (qIn(sdoc, s) === el) return s.slice(0, SELCAP); } catch (e) {} }  const segs = [];  let node = el;  while (node && node.nodeType === 1) {    segs.unshift(chainIn(node));    const root = node.getRootNode ? node.getRootNode() : null;    const host = root && root.host ? root.host : null;    if (!host) break;    node = host;  }  return segs.join(' >> ').slice(0, SELCAP);}function buildItem(el, prefix, off) {  let r = null; try { r = el.getBoundingClientRect(); } catch (e) { return null; }  if (!r || (r.width <= 0 && r.height <= 0)) return null;  const ox = off ? off.x : 0, oy = off ? off.y : 0;  const box = { x: Math.round(r.left + ox), y: Math.round(r.top + oy), w: Math.round(r.width), h: Math.round(r.height) };  let st = null; try { st = getComputedStyle(el); } catch (e) {}  if (st && (st.display === 'none' || st.visibility === 'hidden')) return null;  const tagName = el.tagName.toLowerCase();  const role = (el.getAttribute && el.getAttribute('role')) || '';  const editable = !!el.isContentEditable;  const baseTags = ['a', 'button', 'input', 'select', 'textarea'];  const tag = baseTags.indexOf(tagName) !== -1 ? tagName : (role || (editable ? 'contenteditable' : tagName));  const text = labelOf(el);  const item = { ref: 0, tag: tag, tn: tagName, text: cap(text, MAXTEXT), selector: ((prefix ? prefix + ' |> ' : '') + selOf(el)).slice(0, SELCAP), checked: false };  if (MEASURE) item.rect = box;  if (typeof el.checked === 'boolean') item.checked = el.checked;  else if (role === 'checkbox' || role === 'radio' || role === 'switch') item.checked = String(el.getAttribute('aria-checked')) === 'true';  if (tagName === 'a') item.href = cap(el.href, 300);  if (tagName === 'textarea' || editable) item.value = cap(editable ? (el.innerText || '') : el.value, 300);  else if (tagName === 'input' && el.type !== 'checkbox' && el.type !== 'radio') item.value = cap(el.value, 300);  if (tagName === 'select') { item.value = cap(el.value, 300); item.options = el.options ? el.options.length : 0; }  if (tagName === 'option' && el.selected) item.selected = true;  const ph = (el.getAttribute && el.getAttribute('placeholder')) || '';  if (ph) item.placeholder = cap(ph, 300);  if (el.disabled === true || (el.getAttribute && el.getAttribute('aria-disabled')) === 'true') item.disabled = true;  item._vis = inViewBox(box);  return item;}const visible = [], hidden = [];let visCount = 0;function collect(root, depth, prefix, off) {  let list;  try { list = root.querySelectorAll(SNAP_Q); } catch (e) { list = []; }  for (const el of list) {    const item = buildItem(el, prefix, off);    if (!item) continue;    item.ref = ++refN;    if (QN) {      if (!matchesQuery(item)) { droppedByQuery = true; continue; }      matched++;      OUT.totalMatching = matched;    }    if (VONLY && item._vis !== true) { if (depth < 6 && el.shadowRoot) collect(el.shadowRoot, depth + 1, prefix, off); continue; }    const isVis = item._vis === true;    delete item._vis;    if (!WANT_RECT) delete item.rect;    if (LIM) {      if (OUT.elements.length >= LIM) { droppedByLimit = true; continue; }      OUT.elements.push(item);    } else if (isVis) {      if (visCount >= MAXEL) { OUT.truncated = true; return; }      visCount++;      visible.push(item);    } else if (hidden.length < MAXEL) {      hidden.push(item);    } else { OUT.truncated = true; }    if (depth < 6 && el.shadowRoot) collect(el.shadowRoot, depth + 1, prefix, off);  }  if (depth >= 6) return;  let frames;  try { frames = root.querySelectorAll('iframe,frame'); } catch (e) { frames = []; }  for (const fe of frames) {    let cd = null; try { cd = fe.contentDocument || null; } catch (e) { cd = null; }    if (!cd) continue;    let fr = null; try { fr = fe.getBoundingClientRect(); } catch (e) { fr = null; }    if (!fr || (fr.width <= 0 && fr.height <= 0)) continue;    const foff = { x: (off ? off.x : 0) + fr.left + (fe.clientLeft || 0),      y: (off ? off.y : 0) + fr.top + (fe.clientTop || 0) };    const fsel = selOf(fe);    collect(cd, depth + 1, prefix ? prefix + ' |> ' + fsel : fsel, foff);  }}collect(document, 0, '', null);if (!LIM) {  OUT.elements = visible.concat(hidden);  if (OUT.elements.length > MAXEL) { OUT.elements.length = MAXEL; OUT.truncated = true; }}if (droppedByQuery || droppedByLimit) OUT.truncated = true;let s = JSON.stringify(OUT);if (s.length > JSONCAP && OUT.elements.length > 10) {  OUT.truncated = true;  let lo = 10, hi = OUT.elements.length;  while (hi - lo > 1) {    const mid = (lo + hi) >> 1;    const probe = Object.assign({}, OUT);    probe.elements = OUT.elements.slice(0, mid);    if (JSON.stringify(probe).length <= JSONCAP) { lo = mid; } else { hi = mid; }  }  OUT.elements.length = lo;  s = JSON.stringify(OUT);}return s;})()`
const paneAimTmpl = `(() => {function qIn(root, sel) {  const segs = String(sel).split(' >> ');  let node = null;  try { node = root.querySelector(segs[0]); } catch (e) { node = null; }  for (let i = 1; node && i < segs.length; i++) {    const sr = node.shadowRoot;    if (!sr) return null;    try { node = sr.querySelector(segs[i]); } catch (e) { node = null; }  }  return node || null;}function q(sel) {  const parts = String(sel).split(' |> ');  let doc = document, node = null;  for (let i = 0; i < parts.length; i++) {    if (i > 0) {      let cd = null;      try { cd = node && node.contentDocument ? node.contentDocument : null; } catch (e) { cd = null; }      if (!cd) return null;      doc = cd;    }    node = qIn(doc, parts[i]);    if (!node) return null;  }  return node || null;}function norm(s) { s = s === null || s === undefined ? '' : String(s);  return s.trim().replace(/\s+/g, ' '); }function labelOf(el) {  const tn = el.tagName.toLowerCase();  const aria = (el.getAttribute && el.getAttribute('aria-label')) || '';  let text = '';  if (tn === 'input') text = aria || ((el.labels && el.labels[0] && el.labels[0].innerText) || '');  else text = (el.innerText || aria || '');  text = norm(text);  if (!text) {    const lb = (el.getAttribute && el.getAttribute('aria-labelledby')) || '';    if (lb) {      let lab = '';      for (const idv of lb.split(/\s+/)) {        if (!idv) continue;        const lbl = (el.ownerDocument || document).getElementById(idv);        if (lbl) lab += (lab ? ' ' : '') + norm(lbl.textContent);      }      if (lab) text = lab;    }  }  return text;}function cap8(s) { return norm(s).slice(0, 80); }function hitAt(x, y) {  let doc = document, ox = 0, oy = 0, n = null;  for (let d = 0; d < 8; d++) {    const lx = x - ox, ly = y - oy;    try { n = doc.elementFromPoint(lx, ly); } catch (e) { n = null; }    if (!n) return null;    for (let i = 0; n && n.shadowRoot && i < 16; i++) {      let inner = null;      try { inner = n.shadowRoot.elementFromPoint(lx, ly); } catch (e) { inner = null; }      if (!inner || inner === n) break;      n = inner;    }    let child = null;    try { child = n.contentDocument || null; } catch (e) { child = null; }    if (!child) return n;    const fo = frameOffset(n);    let fr = null; try { fr = n.getBoundingClientRect(); } catch (e) { fr = null; }    if (!fr) return n;    ox = fo.x + fr.left + (n.clientLeft || 0);    oy = fo.y + fr.top + (n.clientTop || 0);    doc = child;  }  return n;}function inside(n, target) {  for (let i = 0; n && i < 64; i++) {    if (n === target) return true;    const doc = n.ownerDocument || document;    const root = n.getRootNode ? n.getRootNode() : null;    n = n.parentElement || (root && root.host) || (doc.defaultView && doc.defaultView.frameElement) || null;  }  return false;}function overlaps(hit, target) {  if (!hit || !target) return false;  return inside(hit, target) || inside(target, hit);}function frameOffset(el) {  let x = 0, y = 0;  let doc = el.ownerDocument || document;  for (let i = 0; doc && doc !== document && i < 6; i++) {    const fe = doc.defaultView && doc.defaultView.frameElement;    if (!fe) break;    let r = null; try { r = fe.getBoundingClientRect(); } catch (e) { r = null; }    if (!r) break;    x += r.left + (fe.clientLeft || 0);    y += r.top + (fe.clientTop || 0);    doc = fe.ownerDocument || document;  }  return { x: x, y: y };}function measure(el) {  const off = frameOffset(el);  const r = el.getBoundingClientRect();  return { x: Math.round(r.left + off.x), y: Math.round(r.top + off.y), w: Math.round(r.width), h: Math.round(r.height) };}function fullyInView(r) { return !!r && r.x >= 0 && r.y >= 0 && r.x + r.w <= window.innerWidth && r.y + r.h <= window.innerHeight; }function sig() {  try {    const b = document.body ? String(document.body.innerText || '') : '';    let h = 0;    for (let i = 0; i < b.length; i++) h = (h * 31 + b.charCodeAt(i)) | 0;    let n = 0;    const f = document.querySelectorAll ? document.querySelectorAll('input,textarea,select,[contenteditable="true"]') : [];    for (let i = 0; i < f.length && i < 200; i++) {      const el = f[i];      const v = String(el.value != null ? el.value : (el.innerText || '')) + (el.checked ? '1' : '0');      for (let j = 0; j < v.length; j++) h = (h * 31 + v.charCodeAt(j)) | 0;      n++;    }    return b.length + ':' + h + ':' + n;  } catch (e) { return ''; }}const el = q(__SEL__);if (!el) return { found: false };const etag = __TAG__;const etext = __TEXT__;const nowText = cap8(labelOf(el));const nowTag = el.tagName.toLowerCase();const gateText = etext && nowTag !== 'textarea' && !el.isContentEditable;if ((etag && nowTag !== etag) || (gateText && nowText !== etext)) return {  found: false, drift: true, tag: nowTag, text: nowText };let rect = null;try { rect = measure(el); } catch (e) { return { found: false }; }if (!fullyInView(rect)) {  try { el.scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' }); } catch (e) {}  const frames = [];  let fdoc = el.ownerDocument || document;  for (let i = 0; fdoc && fdoc !== document && i < 6; i++) {    const fe = fdoc.defaultView && fdoc.defaultView.frameElement;    if (!fe) break;    frames.push(fe);    fdoc = fe.ownerDocument || document;  }  for (let i = frames.length - 1; i >= 0; i--) {    try { frames[i].scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' }); } catch (e) {}  }  try { rect = measure(el); } catch (e) { return { found: false }; }}if (!rect || (rect.w <= 0 && rect.h <= 0)) return { found: false };if (rect.x + rect.w <= 0 || rect.y + rect.h <= 0 || rect.x >= window.innerWidth || rect.y >= window.innerHeight) return { found: false, offscreen: true, rect: rect };const left = rect.x, right = rect.x + rect.w, top = rect.y, bottom = rect.y + rect.h;let x = (left + right) / 2;let y = (top + bottom) / 2;x = Math.min(Math.max(x, left), right);y = Math.min(Math.max(y, top), bottom);x = Math.max(1, Math.min(window.innerWidth - 1, x));y = Math.max(1, Math.min(window.innerHeight - 1, y));x = Math.round(x);y = Math.round(y);const hit = hitAt(x, y);if (hit && !overlaps(hit, el)) return {  found: true, x: x, y: y, rect: rect, blocked: true,  hitTag: hit.tagName ? hit.tagName.toLowerCase() : '',  hitText: cap8(hit.innerText || '') };return { found: true, x: x, y: y, rect: rect,  url: String(location.href), title: document.title || '',  tag: nowTag, text: nowText, sig: sig() };})()`
const paneAimNoSigTmpl = `(() => {function qIn(root, sel) {  const segs = String(sel).split(' >> ');  let node = null;  try { node = root.querySelector(segs[0]); } catch (e) { node = null; }  for (let i = 1; node && i < segs.length; i++) {    const sr = node.shadowRoot;    if (!sr) return null;    try { node = sr.querySelector(segs[i]); } catch (e) { node = null; }  }  return node || null;}function q(sel) {  const parts = String(sel).split(' |> ');  let doc = document, node = null;  for (let i = 0; i < parts.length; i++) {    if (i > 0) {      let cd = null;      try { cd = node && node.contentDocument ? node.contentDocument : null; } catch (e) { cd = null; }      if (!cd) return null;      doc = cd;    }    node = qIn(doc, parts[i]);    if (!node) return null;  }  return node || null;}function norm(s) { s = s === null || s === undefined ? '' : String(s);  return s.trim().replace(/\s+/g, ' '); }function labelOf(el) {  const tn = el.tagName.toLowerCase();  const aria = (el.getAttribute && el.getAttribute('aria-label')) || '';  let text = '';  if (tn === 'input') text = aria || ((el.labels && el.labels[0] && el.labels[0].innerText) || '');  else text = (el.innerText || aria || '');  text = norm(text);  if (!text) {    const lb = (el.getAttribute && el.getAttribute('aria-labelledby')) || '';    if (lb) {      let lab = '';      for (const idv of lb.split(/\s+/)) {        if (!idv) continue;        const lbl = (el.ownerDocument || document).getElementById(idv);        if (lbl) lab += (lab ? ' ' : '') + norm(lbl.textContent);      }      if (lab) text = lab;    }  }  return text;}function cap8(s) { return norm(s).slice(0, 80); }function hitAt(x, y) {  let doc = document, ox = 0, oy = 0, n = null;  for (let d = 0; d < 8; d++) {    const lx = x - ox, ly = y - oy;    try { n = doc.elementFromPoint(lx, ly); } catch (e) { n = null; }    if (!n) return null;    for (let i = 0; n && n.shadowRoot && i < 16; i++) {      let inner = null;      try { inner = n.shadowRoot.elementFromPoint(lx, ly); } catch (e) { inner = null; }      if (!inner || inner === n) break;      n = inner;    }    let child = null;    try { child = n.contentDocument || null; } catch (e) { child = null; }    if (!child) return n;    const fo = frameOffset(n);    let fr = null; try { fr = n.getBoundingClientRect(); } catch (e) { fr = null; }    if (!fr) return n;    ox = fo.x + fr.left + (n.clientLeft || 0);    oy = fo.y + fr.top + (n.clientTop || 0);    doc = child;  }  return n;}function inside(n, target) {  for (let i = 0; n && i < 64; i++) {    if (n === target) return true;    const doc = n.ownerDocument || document;    const root = n.getRootNode ? n.getRootNode() : null;    n = n.parentElement || (root && root.host) || (doc.defaultView && doc.defaultView.frameElement) || null;  }  return false;}function overlaps(hit, target) {  if (!hit || !target) return false;  return inside(hit, target) || inside(target, hit);}function frameOffset(el) {  let x = 0, y = 0;  let doc = el.ownerDocument || document;  for (let i = 0; doc && doc !== document && i < 6; i++) {    const fe = doc.defaultView && doc.defaultView.frameElement;    if (!fe) break;    let r = null; try { r = fe.getBoundingClientRect(); } catch (e) { r = null; }    if (!r) break;    x += r.left + (fe.clientLeft || 0);    y += r.top + (fe.clientTop || 0);    doc = fe.ownerDocument || document;  }  return { x: x, y: y };}function measure(el) {  const off = frameOffset(el);  const r = el.getBoundingClientRect();  return { x: Math.round(r.left + off.x), y: Math.round(r.top + off.y), w: Math.round(r.width), h: Math.round(r.height) };}function fullyInView(r) { return !!r && r.x >= 0 && r.y >= 0 && r.x + r.w <= window.innerWidth && r.y + r.h <= window.innerHeight; }function sig() {  try {    const b = document.body ? String(document.body.innerText || '') : '';    let h = 0;    for (let i = 0; i < b.length; i++) h = (h * 31 + b.charCodeAt(i)) | 0;    let n = 0;    const f = document.querySelectorAll ? document.querySelectorAll('input,textarea,select,[contenteditable="true"]') : [];    for (let i = 0; i < f.length && i < 200; i++) {      const el = f[i];      const v = String(el.value != null ? el.value : (el.innerText || '')) + (el.checked ? '1' : '0');      for (let j = 0; j < v.length; j++) h = (h * 31 + v.charCodeAt(j)) | 0;      n++;    }    return b.length + ':' + h + ':' + n;  } catch (e) { return ''; }}const el = q(__SEL__);if (!el) return { found: false };const etag = __TAG__;const etext = __TEXT__;const nowText = cap8(labelOf(el));const nowTag = el.tagName.toLowerCase();const gateText = etext && nowTag !== 'textarea' && !el.isContentEditable;if ((etag && nowTag !== etag) || (gateText && nowText !== etext)) return {  found: false, drift: true, tag: nowTag, text: nowText };let rect = null;try { rect = measure(el); } catch (e) { return { found: false }; }if (!fullyInView(rect)) {  try { el.scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' }); } catch (e) {}  const frames = [];  let fdoc = el.ownerDocument || document;  for (let i = 0; fdoc && fdoc !== document && i < 6; i++) {    const fe = fdoc.defaultView && fdoc.defaultView.frameElement;    if (!fe) break;    frames.push(fe);    fdoc = fe.ownerDocument || document;  }  for (let i = frames.length - 1; i >= 0; i--) {    try { frames[i].scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' }); } catch (e) {}  }  try { rect = measure(el); } catch (e) { return { found: false }; }}if (!rect || (rect.w <= 0 && rect.h <= 0)) return { found: false };if (rect.x + rect.w <= 0 || rect.y + rect.h <= 0 || rect.x >= window.innerWidth || rect.y >= window.innerHeight) return { found: false, offscreen: true, rect: rect };const left = rect.x, right = rect.x + rect.w, top = rect.y, bottom = rect.y + rect.h;let x = (left + right) / 2;let y = (top + bottom) / 2;x = Math.min(Math.max(x, left), right);y = Math.min(Math.max(y, top), bottom);x = Math.max(1, Math.min(window.innerWidth - 1, x));y = Math.max(1, Math.min(window.innerHeight - 1, y));x = Math.round(x);y = Math.round(y);const hit = hitAt(x, y);if (hit && !overlaps(hit, el)) return {  found: true, x: x, y: y, rect: rect, blocked: true,  hitTag: hit.tagName ? hit.tagName.toLowerCase() : '',  hitText: cap8(hit.innerText || '') };return { found: true, x: x, y: y, rect: rect,  url: String(location.href), title: document.title || '',  tag: nowTag, text: nowText, sig: '' };})()`
const panePostClickTmpl = `(() => { try {function sig() {  try {    const b = document.body ? String(document.body.innerText || '') : '';    let h = 0;    for (let i = 0; i < b.length; i++) h = (h * 31 + b.charCodeAt(i)) | 0;    let n = 0;    const f = document.querySelectorAll ? document.querySelectorAll('input,textarea,select,[contenteditable="true"]') : [];    for (let i = 0; i < f.length && i < 200; i++) {      const el = f[i];      const v = String(el.value != null ? el.value : (el.innerText || '')) + (el.checked ? '1' : '0');      for (let j = 0; j < v.length; j++) h = (h * 31 + v.charCodeAt(j)) | 0;      n++;    }    return b.length + ':' + h + ':' + n;  } catch (e) { return ''; }}return { url: String(location.href), title: document.title || '', sig: sig() };} catch (e) { return null; } })()`
const paneReadBackTmpl = `(() => {function qIn(root, sel) {  const segs = String(sel).split(' >> ');  let node = null;  try { node = root.querySelector(segs[0]); } catch (e) { node = null; }  for (let i = 1; node && i < segs.length; i++) {    const sr = node.shadowRoot;    if (!sr) return null;    try { node = sr.querySelector(segs[i]); } catch (e) { node = null; }  }  return node || null;}function q(sel) {  const parts = String(sel).split(' |> ');  let doc = document, node = null;  for (let i = 0; i < parts.length; i++) {    if (i > 0) {      let cd = null;      try { cd = node && node.contentDocument ? node.contentDocument : null; } catch (e) { cd = null; }      if (!cd) return null;      doc = cd;    }    node = qIn(doc, parts[i]);    if (!node) return null;  }  return node || null;}const el = q(__SEL__);if (!el) return { value: '' };let v = '';try {  if (el.isContentEditable) v = el.innerText || '';  else if (el.tagName === 'TEXTAREA' || el.tagName === 'INPUT') v = el.value || '';  else v = el.innerText || '';} catch (e) {}v = String(v);return { value: v.length > 300 ? v.slice(0, 300) : v };})()`
const panePrepareTypeTrueTmpl = `(() => {function qIn(root, sel) {  const segs = String(sel).split(' >> ');  let node = null;  try { node = root.querySelector(segs[0]); } catch (e) { node = null; }  for (let i = 1; node && i < segs.length; i++) {    const sr = node.shadowRoot;    if (!sr) return null;    try { node = sr.querySelector(segs[i]); } catch (e) { node = null; }  }  return node || null;}function q(sel) {  const parts = String(sel).split(' |> ');  let doc = document, node = null;  for (let i = 0; i < parts.length; i++) {    if (i > 0) {      let cd = null;      try { cd = node && node.contentDocument ? node.contentDocument : null; } catch (e) { cd = null; }      if (!cd) return null;      doc = cd;    }    node = qIn(doc, parts[i]);    if (!node) return null;  }  return node || null;}const el = q(__SEL__);if (!el) return { found: false };const editable = !!el.isContentEditable;const tagName = el.tagName.toLowerCase();const isTextarea = el.tagName === 'TEXTAREA';const isInput = el.tagName === 'INPUT';const NON_TEXT = ['checkbox','radio','button','submit','reset','file','image','range','color','hidden'];const inputType = isInput ? String(el.type || 'text').toLowerCase() : '';const typeable = editable || isTextarea || (isInput && NON_TEXT.indexOf(inputType) === -1);if (!typeable) return { found: true, typeable: false, tag: tagName, inputType: inputType };if (!editable && (el.disabled || el.readOnly)) return { found: false, disabled: true };if (true) return { found: true, typeable: true };let cleared = false;if ((isInput || isTextarea) && !editable && !el.disabled && !el.readOnly && el.value) {  const view = (el.ownerDocument && el.ownerDocument.defaultView) || window;  const ctor = isTextarea ? view.HTMLTextAreaElement : view.HTMLInputElement;  const d = ctor && ctor.prototype ? Object.getOwnPropertyDescriptor(ctor.prototype, 'value') : null;  if (d && d.set) d.set.call(el, ''); else el.value = '';  el.dispatchEvent(new Event('input', { bubbles: true }));  cleared = true;}el.focus();return { found: true, typeable: true, tag: tagName, editable: editable, cleared: cleared };})()`
const panePrepareTypeFalseTmpl = `(() => {function qIn(root, sel) {  const segs = String(sel).split(' >> ');  let node = null;  try { node = root.querySelector(segs[0]); } catch (e) { node = null; }  for (let i = 1; node && i < segs.length; i++) {    const sr = node.shadowRoot;    if (!sr) return null;    try { node = sr.querySelector(segs[i]); } catch (e) { node = null; }  }  return node || null;}function q(sel) {  const parts = String(sel).split(' |> ');  let doc = document, node = null;  for (let i = 0; i < parts.length; i++) {    if (i > 0) {      let cd = null;      try { cd = node && node.contentDocument ? node.contentDocument : null; } catch (e) { cd = null; }      if (!cd) return null;      doc = cd;    }    node = qIn(doc, parts[i]);    if (!node) return null;  }  return node || null;}const el = q(__SEL__);if (!el) return { found: false };const editable = !!el.isContentEditable;const tagName = el.tagName.toLowerCase();const isTextarea = el.tagName === 'TEXTAREA';const isInput = el.tagName === 'INPUT';const NON_TEXT = ['checkbox','radio','button','submit','reset','file','image','range','color','hidden'];const inputType = isInput ? String(el.type || 'text').toLowerCase() : '';const typeable = editable || isTextarea || (isInput && NON_TEXT.indexOf(inputType) === -1);if (!typeable) return { found: true, typeable: false, tag: tagName, inputType: inputType };if (!editable && (el.disabled || el.readOnly)) return { found: false, disabled: true };if (false) return { found: true, typeable: true };let cleared = false;if ((isInput || isTextarea) && !editable && !el.disabled && !el.readOnly && el.value) {  const view = (el.ownerDocument && el.ownerDocument.defaultView) || window;  const ctor = isTextarea ? view.HTMLTextAreaElement : view.HTMLInputElement;  const d = ctor && ctor.prototype ? Object.getOwnPropertyDescriptor(ctor.prototype, 'value') : null;  if (d && d.set) d.set.call(el, ''); else el.value = '';  el.dispatchEvent(new Event('input', { bubbles: true }));  cleared = true;}el.focus();return { found: true, typeable: true, tag: tagName, editable: editable, cleared: cleared };})()`
const paneSelectTmpl = `(() => {function qIn(root, sel) {  const segs = String(sel).split(' >> ');  let node = null;  try { node = root.querySelector(segs[0]); } catch (e) { node = null; }  for (let i = 1; node && i < segs.length; i++) {    const sr = node.shadowRoot;    if (!sr) return null;    try { node = sr.querySelector(segs[i]); } catch (e) { node = null; }  }  return node || null;}function q(sel) {  const parts = String(sel).split(' |> ');  let doc = document, node = null;  for (let i = 0; i < parts.length; i++) {    if (i > 0) {      let cd = null;      try { cd = node && node.contentDocument ? node.contentDocument : null; } catch (e) { cd = null; }      if (!cd) return null;      doc = cd;    }    node = qIn(doc, parts[i]);    if (!node) return null;  }  return node || null;}const el = q(__SEL__);if (!el) return { found: false };const tn = el.tagName ? el.tagName.toLowerCase() : '';if (tn !== 'select') return { found: true, notSelect: true, tag: tn };if (el.disabled === true) return { found: false, disabled: true };const opts = el.options ? Array.prototype.slice.call(el.options) : [];const kind = __KIND__, want = __VAL__;const optText = (o) => String(o.text !== undefined && o.text !== null ? o.text : (o.textContent || '')).trim();let idx = -1;for (let i = 0; i < opts.length; i++) {  const o = opts[i];  const oval = o.value !== undefined && o.value !== null ? String(o.value) : '';  if (kind === 'value' && oval === want) { idx = i; break; }  if (kind === 'label' && optText(o) === want) { idx = i; break; }  if (kind === 'index' && i === want) { idx = i; break; }}const before = typeof el.selectedIndex === 'number' ? el.selectedIndex : -1;if (idx < 0) return { found: true, matched: false, options: opts.length, index: -1 };try { el.selectedIndex = idx; } catch (e) {}try {  el.dispatchEvent(new Event('input', { bubbles: true }));  el.dispatchEvent(new Event('change', { bubbles: true }));} catch (e) {}const chosen = opts[idx];return { found: true, matched: true, options: opts.length, index: idx, changed: before !== idx,  value: chosen ? String(chosen.value) : String(el.value || ''),  label: chosen ? optText(chosen) : '' };})()`
const paneUploadProbeTmpl = `(() => {function qIn(root, sel) {  const segs = String(sel).split(' >> ');  let node = null;  try { node = root.querySelector(segs[0]); } catch (e) { node = null; }  for (let i = 1; node && i < segs.length; i++) {    const sr = node.shadowRoot;    if (!sr) return null;    try { node = sr.querySelector(segs[i]); } catch (e) { node = null; }  }  return node || null;}function q(sel) {  const parts = String(sel).split(' |> ');  let doc = document, node = null;  for (let i = 0; i < parts.length; i++) {    if (i > 0) {      let cd = null;      try { cd = node && node.contentDocument ? node.contentDocument : null; } catch (e) { cd = null; }      if (!cd) return null;      doc = cd;    }    node = qIn(doc, parts[i]);    if (!node) return null;  }  return node || null;}const el = q(__SEL__);if (!el) return { found: false };const tn = el.tagName ? el.tagName.toLowerCase() : '';const type = tn === 'input' ? String(el.type || 'text').toLowerCase() : '';return { found: true, tag: tn, type: type, isFile: tn === 'input' && type === 'file' };})()`
const paneWaitTmpl = `(() => new Promise((resolve) => {function qIn(root, sel) {  const segs = String(sel).split(' >> ');  let node = null;  try { node = root.querySelector(segs[0]); } catch (e) { node = null; }  for (let i = 1; node && i < segs.length; i++) {    const sr = node.shadowRoot;    if (!sr) return null;    try { node = sr.querySelector(segs[i]); } catch (e) { node = null; }  }  return node || null;}function q(sel) {  const parts = String(sel).split(' |> ');  let doc = document, node = null;  for (let i = 0; i < parts.length; i++) {    if (i > 0) {      let cd = null;      try { cd = node && node.contentDocument ? node.contentDocument : null; } catch (e) { cd = null; }      if (!cd) return null;      doc = cd;    }    node = qIn(doc, parts[i]);    if (!node) return null;  }  return node || null;}const SEL = __SEL__, TEXT = __TEXT__;const LIMIT = __LIMIT__, IV = __IV__;const t0 = Date.now();const hit = () => {  let ok = true;  if (SEL) { let node = null; try { node = q(SEL); } catch (e) { node = null; } ok = !!node; }  if (ok && TEXT) { const body = document.body ? String(document.body.innerText || '') : ''; ok = body.indexOf(TEXT) !== -1; }  return ok;};const done = (found) => resolve({ found: found, elapsedMs: Math.max(0, Date.now() - t0),  url: String(location.href), title: document.title || '' });if (hit()) { done(true); return; }const iv = setInterval(() => { if (hit()) { clearInterval(iv); done(true); } }, IV);setTimeout(() => { clearInterval(iv); done(false); }, LIMIT);}))()`
const paneViewportCenterTmpl = `(() => ({ x: Math.round(window.innerWidth / 2), y: Math.round(window.innerHeight / 2) }))()`
