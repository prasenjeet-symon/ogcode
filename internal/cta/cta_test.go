package cta

import (
	"strings"
	"testing"
)

func element(ref float64, tag, text string, x, y, w, h float64) map[string]any {
	return map[string]any{
		"ref": ref, "tag": tag, "tn": tag, "text": text,
		"selector": "#" + text,
		"rect":     map[string]any{"x": x, "y": y, "w": w, "h": h},
	}
}

func TestParseSnapshotMapsMeasuredElements(t *testing.T) {
	snap, err := ParseSnapshot(map[string]any{
		"url":   "https://shop.example/cart",
		"title": "Cart",
		"viewport": map[string]any{
			"w": 1280.0, "h": 800.0, "scrollX": 0.0, "scrollY": 420.0,
		},
		"elements": []any{
			element(3, "a", "Size guide", 1010, 196, 70, 18),
			element(4, "button", "Checkout", 1010, 240, 140, 44),
		},
	})
	if err != nil {
		t.Fatalf("ParseSnapshot: %v", err)
	}
	if snap.URL != "https://shop.example/cart" || snap.Title != "Cart" {
		t.Errorf("page identity = %q %q", snap.URL, snap.Title)
	}
	if got := snap.Viewport.String(); got != "1280x800 scrolled +0+420" {
		t.Errorf("viewport = %q", got)
	}
	if len(snap.Elements) != 2 {
		t.Fatalf("elements = %d, want 2", len(snap.Elements))
	}
	link := snap.Elements[0]
	if link.Ref != 3 || link.Role != RoleLink || link.Tag != "a" {
		t.Errorf("link = %+v, want ref 3 / link role / a tag", link)
	}
	if link.Rect != (Rect{X: 1010, Y: 196, Width: 70, Height: 18}) {
		t.Errorf("link rect = %+v", link.Rect)
	}
	if cx, cy := link.Rect.Center(); cx != 1045 || cy != 205 {
		t.Errorf("center = %v,%v, want 1045,205", cx, cy)
	}
	if snap.Elements[1].Role != RoleButton {
		t.Errorf("checkout role = %q, want button", snap.Elements[1].Role)
	}
}

func TestParseSnapshotKeepsStateAndUnknownRoles(t *testing.T) {
	el := element(2, "div", "Toggle", 10, 10, 20, 20)
	el["disabled"] = true
	el["checked"] = true
	snap, err := ParseSnapshot(map[string]any{"elements": []any{el}})
	if err != nil {
		t.Fatalf("ParseSnapshot: %v", err)
	}
	got := snap.Elements[0]
	if got.Role != Role("div") {
		t.Errorf("role = %q, want the element's own name for an unknown kind", got.Role)
	}
	if !got.Disabled || !got.Checked {
		t.Errorf("state = disabled:%v checked:%v, want both true", got.Disabled, got.Checked)
	}
}

// A paired extension older than the measured-snapshot build answers without
// rects. Enumerating would then report every box as 0,0, so it must fail with
// the update remedy instead.
func TestParseSnapshotRefusesARectlessPayload(t *testing.T) {
	_, err := ParseSnapshot(map[string]any{
		"elements": []any{
			map[string]any{"ref": 1.0, "tag": "button", "text": "Buy"},
		},
	})
	if err == nil {
		t.Fatal("ParseSnapshot accepted a payload with no rects")
	}
	if !strings.Contains(err.Error(), "1.4.0") || !strings.Contains(err.Error(), "chrome://extensions") {
		t.Errorf("error = %q, want the extension update remedy", err)
	}
}
