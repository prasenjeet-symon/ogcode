package session

import (
	"testing"
)

// A session with no stored row reports the resting defaults: closed, the
// example page.
func TestSessionUIStateDefaults(t *testing.T) {
	database := newDreamingTestDB(t)
	got, err := GetSessionUIState(database, SessionID("ses_never"))
	if err != nil {
		t.Fatalf("GetSessionUIState: %v", err)
	}
	if !got.BrowserPanelCollapsed || !got.ChangesPanelCollapsed || got.BrowserPanelURL != "https://example.com/" {
		t.Fatalf("defaults = %+v", got)
	}
}

// One session's fold/url never leaks into another's, partial writes keep the
// fields they leave out, and a URL event only touches the URL.
func TestSessionUIStateIsPerSessionAndPartial(t *testing.T) {
	database := newDreamingTestDB(t)
	a, b := SessionID("ses_a"), SessionID("ses_b")

	open, urlA := false, "https://example.com/a"
	if _, err := SetSessionUIState(database, a, &open, &urlA, nil); err != nil {
		t.Fatalf("set a: %v", err)
	}
	urlB := "https://example.com/b"
	if _, err := SetSessionUIState(database, b, nil, &urlB, nil); err != nil {
		t.Fatalf("set b: %v", err)
	}
	gotA, _ := GetSessionUIState(database, a)
	if gotA.BrowserPanelCollapsed || gotA.BrowserPanelURL != "https://example.com/a" {
		t.Fatalf("session a = %+v", gotA)
	}
	gotB, _ := GetSessionUIState(database, b)
	if !gotB.BrowserPanelCollapsed || gotB.BrowserPanelURL != "https://example.com/b" {
		t.Fatalf("session b = %+v", gotB)
	}

	// Folding b must not disturb its url, nor a's values.
	closed := true
	if _, err := SetSessionUIState(database, b, &closed, nil, nil); err != nil {
		t.Fatalf("fold b: %v", err)
	}
	gotB, _ = GetSessionUIState(database, b)
	if !gotB.BrowserPanelCollapsed || gotB.BrowserPanelURL != "https://example.com/b" {
		t.Fatalf("partial fold changed other fields: %+v", gotB)
	}
	gotA, _ = GetSessionUIState(database, a)
	if gotA.BrowserPanelCollapsed || gotA.BrowserPanelURL != "https://example.com/a" {
		t.Fatalf("folding b changed a: %+v", gotA)
	}

	// A navigation event persists only the URL and seeds defaults otherwise.
	if err := SetSessionBrowserURL(database, SessionID("ses_c"), "https://example.com/c"); err != nil {
		t.Fatalf("set url: %v", err)
	}
	gotC, _ := GetSessionUIState(database, SessionID("ses_c"))
	if !gotC.BrowserPanelCollapsed || gotC.BrowserPanelURL != "https://example.com/c" {
		t.Fatalf("url-only write = %+v", gotC)
	}
	if err := SetSessionBrowserURL(database, a, "https://example.com/a2"); err != nil {
		t.Fatalf("set url a: %v", err)
	}
	gotA, _ = GetSessionUIState(database, a)
	if gotA.BrowserPanelCollapsed || gotA.BrowserPanelURL != "https://example.com/a2" {
		t.Fatalf("url write clobbered a's state: %+v", gotA)
	}
}

// The Changes panel fold rides the same partial-CASE pattern: it persists per
// session, defaults collapsed, and a browser-only write never moves it.
func TestSessionUIChangesPanelCollapsed(t *testing.T) {
	database := newDreamingTestDB(t)
	a := SessionID("ses_ch")
	open := false
	if _, err := SetSessionUIState(database, a, nil, nil, &open); err != nil {
		t.Fatalf("open changes: %v", err)
	}
	got, _ := GetSessionUIState(database, a)
	if got.ChangesPanelCollapsed {
		t.Fatalf("after open changes = %+v, want expanded", got)
	}
	if !got.BrowserPanelCollapsed {
		t.Fatalf("browser default disturbed: %+v", got)
	}
	// A browser-only partial write leaves the changes fold alone.
	browserOpen := false
	if _, err := SetSessionUIState(database, a, &browserOpen, nil, nil); err != nil {
		t.Fatalf("open browser: %v", err)
	}
	got, _ = GetSessionUIState(database, a)
	if got.ChangesPanelCollapsed || got.BrowserPanelCollapsed {
		t.Fatalf("after browser partial = %+v, want changes still expanded", got)
	}
	// Collapsing changes on another session does not leak.
	closed := true
	if _, err := SetSessionUIState(database, SessionID("ses_other"), nil, nil, &closed); err != nil {
		t.Fatalf("set other: %v", err)
	}
	got, _ = GetSessionUIState(database, a)
	if got.ChangesPanelCollapsed {
		t.Fatalf("other session leaked: %+v", got)
	}
}
