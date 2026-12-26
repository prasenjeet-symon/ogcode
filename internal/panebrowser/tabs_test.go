package panebrowser

import "testing"

// PaneState reports the tab strip and active tab; URL/title follow the active
// tab, not the last tab that navigated.
func TestPaneStateMultiTab(t *testing.T) {
	p := New(t.TempDir())
	p.tabs = []*paneTab{
		{targetID: "t1", session: "s1", url: "https://a.example/", title: "A"},
		{targetID: "t2", session: "s2", url: "about:blank", title: ""},
	}
	p.active = "t2"
	st := p.State()
	if len(st.Tabs) != 2 || st.Active != "t2" || st.Tabs[0].ID != "t1" || st.Tabs[1].ID != "t2" {
		t.Fatalf("state = %+v", st)
	}
	if st.URL != "about:blank" || p.URL() != "about:blank" {
		t.Fatalf("active url = %q / %q", st.URL, p.URL())
	}
}

// A navigation updates the tab of the session it came from; only the active
// tab's navigation reaches onURL (the persisted restore URL).
func TestPaneTabNavigationAndTitle(t *testing.T) {
	p := New(t.TempDir())
	var got []string
	p.onURL = func(u string) { got = append(got, u) }
	p.tabs = []*paneTab{
		{targetID: "t1", session: "s1", url: "https://a.example/"},
		{targetID: "t2", session: "s2", url: "about:blank"},
	}
	p.active = "t2"

	p.tabURLChanged("s1", "https://a.example/next")
	if len(got) != 0 {
		t.Fatalf("background tab navigation reached onURL: %v", got)
	}
	if p.tabByIDLocked("t1").url != "https://a.example/next" {
		t.Fatalf("background tab url = %q", p.tabByIDLocked("t1").url)
	}

	p.tabURLChanged("s2", "https://b.example/")
	if len(got) != 1 || got[0] != "https://b.example/" {
		t.Fatalf("active tab onURL = %v", got)
	}
	if p.URL() != "https://b.example/" {
		t.Fatalf("active url = %q", p.URL())
	}

	p.targetInfoChanged("t2", "", "B title")
	if p.Title() != "B title" || p.State().Tabs[1].Title != "B title" {
		t.Fatalf("title = %q / %+v", p.Title(), p.State().Tabs)
	}
	p.targetInfoChanged("t1", "", "A title")
	if p.Title() != "B title" {
		t.Fatalf("inactive tab title leaked into active: %q", p.Title())
	}
}

// State updates fan out to attached viewers, and removing a tab drops it from
// the strip.
func TestPaneBroadcastStateToViewers(t *testing.T) {
	p := New(t.TempDir())
	v := &viewer{frames: make(chan Frame, 1), states: make(chan PaneState, 1)}
	p.viewers[v] = struct{}{}
	p.tabs = []*paneTab{
		{targetID: "t1", session: "s1", url: "https://a.example/", title: "A"},
		{targetID: "t2", session: "s2", url: "about:blank"},
	}
	p.active = "t1"
	p.broadcastState()
	st := <-v.states
	if len(st.Tabs) != 2 || st.Active != "t1" {
		t.Fatalf("broadcast state = %+v", st)
	}
	p.removeTabLocked("t1")
	if len(p.tabs) != 1 || p.tabs[0].targetID != "t2" {
		t.Fatalf("tabs after remove = %+v", p.tabs)
	}
}
