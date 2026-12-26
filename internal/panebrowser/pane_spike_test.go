package panebrowser

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPaneSpike(t *testing.T) {
	if os.Getenv("OGCODE_PANE_SPIKE") == "" {
		t.Skip("set OGCODE_PANE_SPIKE=1")
	}
	p := New(t.TempDir())
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := p.Ensure(ctx); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	t.Logf("alive=%v url=%q", p.Alive(), p.URL())
	data, err := p.Dispatch(ctx, "navigate", nil, map[string]any{"url": "https://example.com/"})
	if err != nil {
		t.Fatalf("navigate: %v", err)
	}
	t.Logf("navigate -> %v", data)
	// give the screencast a moment, then take viewer frames
	frames, _, detach, err := p.AttachViewer(ctx)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	defer detach()
	time.Sleep(1500 * time.Millisecond)
	select {
	case fr := <-frames:
		t.Logf("frame %d bytes w=%d h=%d", len(fr.Data), fr.Width, fr.Height)
		if len(fr.Data) == 0 {
			t.Fatalf("empty frame")
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no screencast frame within 5s")
	}
	var text string
	for attempt := 0; attempt < 20; attempt++ {
		content, err := p.Dispatch(ctx, "content", nil, map[string]any{})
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
		t.Fatalf("content missing This domain is for use in documentation examples: %q", text[:min(200, len(text))])
	}
	shot, err := p.Dispatch(ctx, "screenshot", nil, map[string]any{"format": "png"})
	if err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	b64, _ := shot["base64"].(string)
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) < 1000 {
		t.Fatalf("screenshot bad: len=%d err=%v", len(raw), err)
	}
	t.Logf("screenshot %d bytes format=%v", len(raw), shot["format"])
	st := p.Status()
	if st.GrantedCount() != 1 || len(st.Tabs) != 1 || st.Tabs[0].URL == "" {
		t.Fatalf("status off: %+v", st)
	}

	// Multiple tabs: a second target opens, takes over, navigates, switches
	// back to the first tab and closes without disturbing it.
	first := p.State().Active
	second, err := p.NewTab(ctx)
	if err != nil {
		t.Fatalf("new tab: %v", err)
	}
	if state := p.State(); len(state.Tabs) != 2 || state.Active != second {
		t.Fatalf("after NewTab state = %+v", state)
	}
	if _, err := p.Navigate(ctx, "https://example.com/"); err != nil {
		t.Fatalf("navigate second tab: %v", err)
	}
	if err := p.SelectTab(ctx, first); err != nil {
		t.Fatalf("select first: %v", err)
	}
	if state := p.State(); state.Active != first || state.URL == "" {
		t.Fatalf("after SelectTab state = %+v", state)
	}
	if err := p.CloseTab(ctx, second); err != nil {
		t.Fatalf("close second: %v", err)
	}
	if state := p.State(); len(state.Tabs) != 1 || state.Active != first {
		t.Fatalf("after CloseTab state = %+v", state)
	}
}
