// Package cta models the CTAs the ogweb extension measures on a live Chrome
// tab. There is no fixture, no standalone boot and no cached coordinate: one
// measure-only `snapshot` op returns the page's interactive elements with
// their viewport-relative boxes at the live scroll, and the agent acts on the
// returned refs with the ordinary browser tools.
package cta

import "fmt"

// Role is the CTA kind. The extension reports a semantic tag name — "link"
// for an anchor, "button" for a button or role=button, and the real element
// for anything else — so unknown kinds pass through verbatim instead of being
// dropped.
type Role string

const (
	RoleLink            Role = "link"
	RoleButton          Role = "button"
	RoleInput           Role = "input"
	RoleSelect          Role = "select"
	RoleTextarea        Role = "textarea"
	RoleContentEditable Role = "contenteditable"
	RoleTab             Role = "tab"
	RoleCheckbox        Role = "checkbox"
	RoleRadio           Role = "radio"
)

// Viewport is the measured page size plus the live scroll offset at capture
// time. Element rects are viewport-relative, so they line up with the page
// only while the scroll offset is unchanged.
type Viewport struct {
	W       float64 `json:"w"`
	H       float64 `json:"h"`
	ScrollX float64 `json:"scrollX,omitempty"`
	ScrollY float64 `json:"scrollY,omitempty"`
}

// String renders the viewport for the model view: "1280x800", plus the scroll
// offset when the page was not at the top.
func (v Viewport) String() string {
	if v.W <= 0 && v.H <= 0 {
		return ""
	}
	s := fmt.Sprintf("%.0fx%.0f", v.W, v.H)
	if v.ScrollX != 0 || v.ScrollY != 0 {
		s += fmt.Sprintf(" scrolled +%.0f+%.0f", v.ScrollX, v.ScrollY)
	}
	return s
}

// Rect is a box in CSS px, viewport-relative at the page's live scroll — the
// same space browser_click dispatches in.
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// Center returns the aim point inside the box.
func (r Rect) Center() (float64, float64) {
	return r.X + r.Width/2, r.Y + r.Height/2
}

// String renders the box compactly for the model view.
func (r Rect) String() string {
	return fmt.Sprintf("%.0f,%.0f %.0fx%.0f", r.X, r.Y, r.Width, r.Height)
}

// CTA is one measured target on the live tab.
type CTA struct {
	// Ref is the snapshot ref browser_click/browser_type resolve. It belongs
	// to the enumeration that produced it.
	Ref         int    `json:"ref"`
	Role        Role   `json:"role"`
	Tag         string `json:"tag,omitempty"`
	Text        string `json:"text,omitempty"`
	Selector    string `json:"selector,omitempty"`
	Href        string `json:"href,omitempty"`
	Value       string `json:"value,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Checked     bool   `json:"checked,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
	Rect        Rect   `json:"rect"`
}

// Snapshot is one live measurement of a page.
type Snapshot struct {
	URL       string   `json:"url"`
	Title     string   `json:"title"`
	Viewport  Viewport `json:"viewport"`
	Elements  []CTA    `json:"elements"`
	Truncated bool     `json:"truncated,omitempty"`
}

// ParseSnapshot converts the extension's snapshot payload — the shape
// PROTOCOL.md documents for `snapshot` with `rects` enabled — into CTAs.
// A payload without rects means the paired extension predates measured
// snapshots, so it is refused with the update remedy instead of silently
// reporting every box as 0,0.
func ParseSnapshot(data map[string]any) (Snapshot, error) {
	snap := Snapshot{URL: str(data["url"]), Title: str(data["title"])}
	if vp, ok := data["viewport"].(map[string]any); ok {
		snap.Viewport = Viewport{
			W:       num(vp["w"]),
			H:       num(vp["h"]),
			ScrollX: num(vp["scrollX"]),
			ScrollY: num(vp["scrollY"]),
		}
	}
	snap.Truncated, _ = data["truncated"].(bool)

	raw, _ := data["elements"].([]any)
	snap.Elements = make([]CTA, 0, len(raw))
	for _, e := range raw {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		box, ok := em["rect"].(map[string]any)
		if !ok {
			return Snapshot{}, fmt.Errorf(
				"the paired ogweb extension returned no element rects — update it to 1.4.0 or later, then reload it in chrome://extensions")
		}
		c := CTA{
			Ref:         int(num(em["ref"])),
			Text:        str(em["text"]),
			Selector:    str(em["selector"]),
			Href:        str(em["href"]),
			Value:       str(em["value"]),
			Placeholder: str(em["placeholder"]),
			Rect: Rect{
				X:      num(box["x"]),
				Y:      num(box["y"]),
				Width:  num(box["w"]),
				Height: num(box["h"]),
			},
		}
		c.Checked, _ = em["checked"].(bool)
		c.Disabled, _ = em["disabled"].(bool)
		tag := str(em["tag"])
		if tag == "" {
			tag = str(em["tn"])
		}
		c.Tag = tag
		c.Role = roleFor(tag)
		snap.Elements = append(snap.Elements, c)
	}
	return snap, nil
}

// roleFor maps the extension's semantic tag to a Role. An anchor is a link;
// everything else keeps its own name, so a div[onclick] or a role=switch is
// still reported instead of being dropped for not matching a known kind.
func roleFor(tag string) Role {
	switch tag {
	case "a":
		return RoleLink
	default:
		return Role(tag)
	}
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	}
	return 0
}
