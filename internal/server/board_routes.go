package server

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/prasenjeet-symon/ogcode/internal/board"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// boardRosterRow is one roster row on the wire: the board handle flattened to
// the top level plus the title, model and delegation hints of the session it
// belongs to. The drawer labels an agent by what it is doing, and the board row
// carries no title — only the session table does — so the handler joins the
// columns in. Complexity and workload ride along for the hover tooltip: they
// are the spawner's prediction, set on a delegated session and empty on one
// nobody delegated. Embedding keeps the existing wire fields at the top level,
// so a client decoding board.Handle alone is unaffected.
type boardRosterRow struct {
	board.Handle
	Title string `json:"title,omitempty"`
	Model string `json:"model,omitempty"`
	// Complexity is easy, medium or hard — the spawner's difficulty prediction.
	Complexity string `json:"complexity,omitempty"`
	// Workload is read-heavy or write-heavy — what the delegated task mostly
	// does.
	Workload string `json:"workload,omitempty"`
	// Waiting marks the agents whose loop is blocked on the human — an
	// unanswered permission request or ask_user batch. The board blinks those,
	// so the page needs the flag in the roster rather than one read per agent.
	Waiting bool `json:"waiting,omitempty"`
}

// awaitingUser reports whether the agent behind sessionID is blocked on the
// human. Only the session's own queues count: a teammate's request is mirrored
// up to its parent for display, but the blink belongs on the agent that is
// actually stuck.
func (s *Server) awaitingUser(sessionID string) bool {
	if s.permissions != nil && len(s.permissions.PendingForSession(sessionID)) > 0 {
		return true
	}
	if s.questions != nil && len(s.questions.PendingForSession(sessionID)) > 0 {
		return true
	}
	return false
}

// handleBoardRoster returns the agent tree the UI drawer shows: every handle on
// the board, with the spawned_by edges that nest them.
func (s *Server) handleBoardRoster(w http.ResponseWriter, r *http.Request) {
	if s.board == nil {
		http.Error(w, "the board is not available", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), boardOpTimeout)
	defer cancel()

	agents, err := s.board.Roster(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The join never fails the roster: a deleted session row must not cost the
	// drawer its other agents, so a missing row just shows without a title.
	rows := make([]boardRosterRow, 0, len(agents))
	for _, h := range agents {
		row := boardRosterRow{Handle: h}
		if h.SessionID != "" {
			row.Waiting = s.awaitingUser(h.SessionID)
		}
		if s.store != nil && h.SessionID != "" {
			if sess, err := s.store.Get(session.SessionID(h.SessionID)); err == nil && sess != nil {
				row.Title = sess.Title
				row.Model = sess.Model
				row.Complexity = sess.Complexity
				row.Workload = sess.Workload
			}
		}
		rows = append(rows, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": rows})
}

// handleBoardStopTeammate stops one teammate from the board drawer.
func (s *Server) handleBoardStopTeammate(w http.ResponseWriter, r *http.Request) {
	if s.board == nil {
		http.Error(w, "the board is not available", http.StatusServiceUnavailable)
		return
	}
	handle := chi.URLParam(r, "handle")
	ctx, cancel := context.WithTimeout(r.Context(), boardOpTimeout)
	defer cancel()

	h, err := s.board.Get(ctx, handle)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if h.Handle == "" {
		http.Error(w, "no such handle: "+handle, http.StatusNotFound)
		return
	}
	if h.Kind != board.KindTeammate && h.Kind != board.KindTask {
		http.Error(w, handle+" is a session, not a teammate", http.StatusBadRequest)
		return
	}
	res, err := s.stopTeammate(ctx, board.Handle{}, handle)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// boardPostsDefaultLimit is how many posts the panel gets when it names no
// limit: the board's own default (20) is tuned for a model's context, and the
// panel is a list a person scrolls.
const boardPostsDefaultLimit = 100

// handleBoardPosts returns the board's posts for the UI panel: every post, no
// visibility filter, oldest first. It reads only — the delivery cursors are
// untouched.
func (s *Server) handleBoardPosts(w http.ResponseWriter, r *http.Request) {
	if s.board == nil {
		http.Error(w, "the board is not available", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), boardOpTimeout)
	defer cancel()

	q := r.URL.Query()
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = boardPostsDefaultLimit
	}
	posts, err := s.board.Read(ctx, board.PostQuery{
		All:      true,
		Topic:    q.Get("topic"),
		AfterSeq: after,
		Limit:    limit,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"posts": posts})
}

// handleBoardPost lets the user post from the UI. It is the one door through
// which a post is authored as "user": it takes the same path an agent's post
// does (store, SSE, fan-out), so the cache-safe delivery is the same too.
func (s *Server) handleBoardPost(w http.ResponseWriter, r *http.Request) {
	if s.board == nil {
		http.Error(w, "the board is not available", http.StatusServiceUnavailable)
		return
	}
	// This route is the one door through which text is authored as the user, so
	// a page on another origin must not be able to drive it with a form post or
	// a no-cors fetch: it needs a JSON content type (which rules out the simple
	// form and text/plain posts that skip a preflight) and, when the browser
	// names an Origin, one that is this machine or this host. The Origin check is
	// the real cross-origin guard: the CORS middleware answers a preflight for
	// any origin, so a JSON content type alone does not keep another page out.
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		http.Error(w, "content type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	if !boardPostOriginAllowed(r) {
		http.Error(w, "cross-origin board posts are not allowed", http.StatusForbidden)
		return
	}
	var body struct {
		To    string `json:"to"`
		Topic string `json:"topic"`
		Text  string `json:"text"`
	}
	// A post is at most board.MaxPostBytes of text; the rest of the cap is JSON
	// escaping and the other two fields.
	r.Body = http.MaxBytesReader(w, r.Body, 4*board.MaxPostBytes)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), boardOpTimeout)
	defer cancel()

	p, delivery, err := s.postToBoard(ctx, board.Post{
		From:  board.UserHandle,
		To:    boardPostAddressee(body.To),
		Topic: body.Topic,
		Text:  body.Text,
	})
	switch {
	case err == nil:
	case errors.Is(err, board.ErrEmptyPost), errors.Is(err, board.ErrNoSuchHandle):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case errors.Is(err, board.ErrPostTooLarge):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"post": p, "delivery": delivery})
}

// isJSONContentType reports whether a Content-Type header names application/json
// (parameters such as charset are fine).
func isJSONContentType(header string) bool {
	mt, _, err := mime.ParseMediaType(header)
	return err == nil && mt == "application/json"
}

// boardPostOriginAllowed is the Origin check for the user-post route. A request
// with no Origin (curl, a same-origin form-less fetch in some browsers, tests)
// passes; one that names an Origin must come from localhost, 127.0.0.1, ::1 or
// the very host the request was sent to.
func boardPostOriginAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := u.Hostname()
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	reqHost := r.Host
	if h, _, err := net.SplitHostPort(reqHost); err == nil {
		reqHost = h
	}
	reqHost = trimBrackets(reqHost)
	return reqHost != "" && host == reqHost
}

func trimBrackets(h string) string {
	if len(h) > 1 && h[0] == '[' && h[len(h)-1] == ']' {
		return h[1 : len(h)-1]
	}
	return h
}
