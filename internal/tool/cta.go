package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/browser"
	"github.com/prasenjeet-symon/ogcode/internal/cta"
)

// CTAEnumerateTool is the one CTA tool: it enumerates every CTA visible in
// the live tab the browser tools drive — a granted ogweb extension tab, this
// session's headless pane tab, or the desktop panel tab (the merged
// dispatcher picks the default surface). The main agent names
// the tab (or rides the last granted one); the tool runs one measure-only
// snapshot at the page's current scroll and returns every button, link,
// input, select, textarea, tab, checkbox, radio and contenteditable in the
// viewport, with the ref the ordinary browser tools act on. It never clicks
// or types — the agent decides what to click and how to navigate.
type CTAEnumerateTool struct{ Disp BrowserDispatcher }

func (CTAEnumerateTool) ID() string { return "cta_enumerate" }

func (CTAEnumerateTool) Description() string {
	return "Enumerate every CTA visible in the driving tab under focus (a granted ogweb extension tab, this session's built-in pane tab, or the desktop panel tab), with live coordinates. " +
		"Drive it at the tab the user is on. " +
		"One measure-only snapshot at the page's current scroll returns each button, link, input, select, textarea, tab, checkbox, radio and contenteditable in the viewport: " +
		"its ref (act on it with browser_click or browser_type once those tools are offered — a plan step or skill_mcp_tool_matcher that names the browser-takeover skill puts the whole browser family, including this tool, on your toolset), role, text, viewport-relative rect and center, and enabled/checked state. " +
		"It never clicks or types. Re-run it after the page changes — refs belong to the enumeration that produced them. " +
		"Reach for it when you need each element's role and viewport box, or the viewport-only cut; when the turn only needs refs to act on, browser_snapshot with limit or query is cheaper."
}

func (CTAEnumerateTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"tab": {"type": "integer", "description": "Optional tab id from browser_status; omit for the last granted tab (the built-in pane in the desktop app). Negative ids are pane tabs."}
		}
	}`)
}

func (t CTAEnumerateTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	base := browserBase{disp: t.Disp, sessionID: tctx.SessionID}
	var in struct {
		Tab *int64 `json:"tab"`
	}
	if err := DecodeArgs(args, &in); err != nil {
		return browserBase{}.malformed("cta_enumerate", err), nil
	}

	// Resolve the optional-tab default here as well as in run so the result
	// can name the tab it drove.
	tab := in.Tab
	if tab == nil {
		tab = lastGrantedTab(base.status())
	}

	var (
		payload  map[string]any
		snap     cta.Snapshot
		parseErr error
	)
	res, err := base.run(ctx, "CTA enumerate", browser.OpSnapshot,
		map[string]any{"rects": true, "viewportOnly": true}, tab,
		func(data map[string]any) (string, bool) {
			payload = data
			snap, parseErr = cta.ParseSnapshot(data)
			if parseErr != nil {
				if tab != nil && *tab < 0 {
					// The built-in pane always answers measured snapshots;
					// a rectless reply there means the snapshot op ran
					// without rects — name the pane path, not an
					// extension update.
					return "the built-in pane returned no element rects — retry with browser_snapshot rects:true (cta_enumerate already asks), or the page changed mid-measure; re-run cta_enumerate", true
				}
				return parseErr.Error(), true
			}
			return renderCTAEnumeration(snap), true
		})
	if err != nil {
		return res, err
	}
	if payload == nil {
		// run returned its own refusal (unpaired, or no granted tab) before
		// dispatching anything.
		return res, nil
	}
	if parseErr != nil {
		res.Metadata = map[string]any{"error": true}
		return res, nil
	}
	meta := map[string]any{
		"count": len(snap.Elements),
		"url":   snap.URL,
		"title": snap.Title,
	}
	if tab != nil {
		meta["tab"] = *tab
	}
	res.Metadata = meta
	return res, nil
}

// renderCTAEnumeration turns a measured snapshot into the compact model view:
// a header with the page identity and viewport, then one line per CTA as
// [<ref>] <role> "<text>" plus any state/extras and the box/center. Refs pass
// through untouched, so browser_click/browser_type resolve them exactly as
// the snapshot stored them.
func renderCTAEnumeration(snap cta.Snapshot) string {
	head := make([]string, 0, 4)
	if snap.URL != "" {
		head = append(head, "url "+snap.URL)
	}
	if snap.Title != "" {
		head = append(head, "title "+snap.Title)
	}
	if vp := snap.Viewport.String(); vp != "" {
		head = append(head, "viewport "+vp)
	}
	if n := len(snap.Elements); n == 1 {
		head = append(head, "1 CTA in view")
	} else {
		head = append(head, fmt.Sprintf("%d CTAs in view", n))
	}

	var b strings.Builder
	b.WriteString(strings.Join(head, " | ") + "\n")
	for _, c := range snap.Elements {
		cx, cy := c.Rect.Center()
		line := fmt.Sprintf("[%d] %s %q", c.Ref, c.Role, c.Text)
		if c.Disabled {
			line += " disabled"
		}
		if c.Checked {
			line += " checked"
		}
		if c.Href != "" {
			line += " href " + c.Href
		}
		if c.Value != "" {
			line += " value " + strconv.Quote(c.Value)
		}
		if c.Placeholder != "" {
			line += " placeholder " + strconv.Quote(c.Placeholder)
		}
		line += fmt.Sprintf(" rect %s center %.0f,%.0f", c.Rect.String(), cx, cy)
		b.WriteString(line + "\n")
	}
	if snap.Truncated {
		b.WriteString("(truncated — more CTAs in view than one snapshot carries; scroll to the rest)\n")
	}
	if len(snap.Elements) == 0 {
		b.WriteString("No CTA intersects the viewport at this scroll. Scroll the tab, then enumerate again.\n")
	}
	b.WriteString("\nAct on one with browser_click ref:<n> (or browser_type for an input) once those tools are offered. The boxes are viewport-relative at the scroll above; refs go stale when the page changes.")
	return b.String()
}
