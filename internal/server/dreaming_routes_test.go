package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/agent"
	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

func dreamingOf(t *testing.T, srv *Server) dreamingPayload {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.handleGetDreaming(rec, httptest.NewRequest(http.MethodGet, "/api/dreaming", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/dreaming = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var got dreamingPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode dreaming: %v", err)
	}
	return got
}

// TestDreamingDueThenSnoozedByShown pins the throttle at the HTTP layer: a
// fresh project is due (with the prepared prompt), stamping shown makes the
// next read not-due, and dismissing snoozes the same way.
func TestDreamingDueThenSnoozedByShown(t *testing.T) {
	srv := newTestServer(t)

	got := dreamingOf(t, srv)
	if !got.Due || !got.Enabled || got.Prompt == "" {
		t.Fatalf("fresh project = %+v, want due+enabled with a prompt", got)
	}
	if !strings.Contains(got.Prompt, "Dreaming pass") || !strings.Contains(got.Prompt, "HOWTO.md") || !strings.Contains(got.Prompt, "teammates") || !strings.Contains(got.Prompt, "in parallel") {
		t.Fatalf("prompt does not carry the dreaming contract: %.80q…", got.Prompt)
	}

	rec := httptest.NewRecorder()
	srv.handleDreamingShown(rec, httptest.NewRequest(http.MethodPost, "/api/dreaming/shown", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST shown = %d (body: %s)", rec.Code, rec.Body.String())
	}
	if got := dreamingOf(t, srv); got.Due {
		t.Fatal("after shown stamp: due, want not due (2-day throttle)")
	}

	rec = httptest.NewRecorder()
	srv.handleDreamingDismissed(rec, httptest.NewRequest(http.MethodPost, "/api/dreaming/dismissed", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST dismissed = %d (body: %s)", rec.Code, rec.Body.String())
	}
	if got := dreamingOf(t, srv); got.Due {
		t.Fatal("after dismissed stamp: due, want not due")
	}
}

// TestDreamingDisabledByEnv pins the opt-out: OGCODE_DREAMING=off answers
// enabled=false and never due.
func TestDreamingDisabledByEnv(t *testing.T) {
	t.Setenv("OGCODE_DREAMING", "off")
	srv := newTestServer(t)
	got := dreamingOf(t, srv)
	if got.Enabled || got.Due {
		t.Fatalf("OGCODE_DREAMING=off = %+v, want enabled=false due=false", got)
	}
}

// TestDreamingStartPostsSameSessionTurn pins the accept path: starting
// dreaming writes the prepared prompt as a user turn in the SAME session
// (no new session) and stamps completed, so the next read is not due.
func TestDreamingStartPostsSameSessionTurn(t *testing.T) {
	srv := newTestServer(t)
	srv.store = session.NewStore(srv.db)
	srv.bus = bus.New(64)
	srv.mu.Lock()
	srv.running = map[session.SessionID]context.CancelFunc{}
	srv.runningToken = map[session.SessionID]uint64{}
	srv.runningDone = map[session.SessionID]chan struct{}{}
	srv.loopControls = map[session.SessionID]*agent.LoopControl{}
	srv.mu.Unlock()
	// No provider registered: the loop exits at once. The turn-start writes
	// (user message + prompt text) are what this test watches.
	srv.loopRunner = &agent.LoopRunner{Store: srv.store, Bus: srv.bus}

	sid := session.NewSessionID()
	sess := &session.Session{
		ID: sid, Directory: srv.dir, Title: "dreaming test",
		SessionType: "build", Permission: "ask",
		CreatedAt: session.Now(), UpdatedAt: session.Now(),
	}
	if err := srv.store.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}

	body := `{"sessionId":"` + string(sid) + `"}`
	rec := httptest.NewRecorder()
	srv.handleDreamingStart(rec, httptest.NewRequest(http.MethodPost, "/api/dreaming/start", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST start = %d (body: %s)", rec.Code, rec.Body.String())
	}

	msgs, err := srv.store.GetMessages(sid, "", 10)
	if err != nil {
		t.Fatalf("get messages: %v", err)
	}
	found := false
	for _, m := range msgs {
		if m.Info.Role != session.RoleUser {
			continue
		}
		for _, p := range m.Parts {
			if p.Type == session.PartText && strings.Contains(string(p.Data), "Dreaming pass") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("dreaming prompt was not posted as a user turn in session %s (messages: %d)", sid, len(msgs))
	}

	// Completed stamp snoozes: the next due-check is not due.
	if got := dreamingOf(t, srv); got.Due {
		t.Fatal("after start/completed stamp: due, want not due")
	}

	// Let the loop goroutine finish before the temp DBs close under it.
	deadline := time.Now().Add(5 * time.Second)
	for srv.sessionRunning(sid) {
		if time.Now().After(deadline) {
			t.Fatal("the dreaming loop did not exit")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestDreamingStartRequiresSessionID pins the accept contract's validation.
func TestDreamingStartRequiresSessionID(t *testing.T) {
	srv := newTestServer(t)
	rec := httptest.NewRecorder()
	srv.handleDreamingStart(rec, httptest.NewRequest(http.MethodPost, "/api/dreaming/start", strings.NewReader(`{}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST start without sessionId = %d, want 400", rec.Code)
	}
}
