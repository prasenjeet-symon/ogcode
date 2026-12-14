package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/prasenjeet-symon/ogcode/internal/agent"
	"github.com/prasenjeet-symon/ogcode/internal/board"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// resumableSessionTypes are the session kinds a resume is offered for.
//
// These are the interactive ones — a person is present, sees the turn fail, and
// decides whether picking it up is worth it. The headless kinds are deliberately
// out: a task runs in a worktree that is torn down on failure, and an index or
// note run is short and cheap to start over, so resuming either would need
// answers about lifecycle that the button does not have.
var resumableSessionTypes = map[string]bool{
	"":      true, // the default interactive build session
	"build": true,
}

// handleResumeSession restarts the agent loop on a session whose last turn was
// cut short, without asking the user to type anything.
//
// The work of deciding what that means lives in the agent package, because it
// is the same work whether the trigger is this endpoint or a crash recovered at
// startup. This handler is the door: it checks the session is one resume is
// offered for, checks a loop is not already running on it, and then starts the
// loop exactly the way a prompt would.
func (s *Server) handleResumeSession(w http.ResponseWriter, r *http.Request) {
	sessionID := session.SessionID(chi.URLParam(r, "sessionID"))

	sess, err := s.store.Get(sessionID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if sess == nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	if !resumableSessionTypes[sess.SessionType] {
		writeResumeResult(w, http.StatusBadRequest, resumeResponse{
			Resumed: false,
			Message: "This session type does not support resume.",
		})
		return
	}

	// A loop already running is not a session to resume — it is one to leave
	// alone. Resuming it would start a second loop on the same history and the
	// two would write over each other.
	s.mu.Lock()
	_, alreadyRunning := s.running[sessionID]
	s.mu.Unlock()
	if alreadyRunning {
		writeResumeResult(w, http.StatusConflict, resumeResponse{
			Resumed: false,
			Message: "This session is already running.",
		})
		return
	}

	// Teammate and task rows belong to a spawner, not to the resume button:
	// restarting one directly would run a second loop whose report lands in no
	// live turn. The spawner stops or re-spawns it instead.
	if s.board != nil {
		if h, berr := s.board.BySession(r.Context(), string(sessionID)); berr == nil && (h.Kind == board.KindTeammate || h.Kind == board.KindTask) {
			writeResumeResult(w, http.StatusBadRequest, resumeResponse{
				Resumed: false,
				Message: "This session is a teammate run — stop or re-spawn it from its spawner instead of resuming it directly.",
			})
			return
		}
	}

	resumable, err := s.loopRunner.PrepareResume(sessionID)
	if err != nil {
		slog.Error("prepare resume", "session", sessionID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !resumable {
		writeResumeResult(w, http.StatusOK, resumeResponse{
			Resumed: false,
			Message: "There is nothing to resume — the last turn finished normally.",
		})
		return
	}

	agentName := sess.SessionType
	if agentName == "" {
		agentName = "build"
	}
	s.startSessionLoop(sessionID, agentName, 0, 0, requestOrigin(r))

	writeResumeResult(w, http.StatusAccepted, resumeResponse{Resumed: true})
}

type resumeResponse struct {
	Resumed bool   `json:"resumed"`
	Message string `json:"message,omitempty"`
}

func writeResumeResult(w http.ResponseWriter, status int, body resumeResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// recoverInterruptedSessions reconciles every interactive session whose last
// turn was left unfinished by a process that is no longer running.
//
// It exists because a crash writes nothing. Every other failure path records
// why it stopped on the way out; a killed process does not get the chance, and
// what it leaves behind is a turn with no finish reason and possibly a tool
// call nothing answered — which makes the session's *next* request invalid,
// whether that request comes from a resume or from the user typing again.
//
// It only repairs. Restarting a loop is left to the person, which is the whole
// point of a manual resume: coming back to a server that quietly resumed a
// dozen conversations while nobody was watching is not a recovery, it is a
// surprise.
//
// It looks only at sessions that can have changed since the last recovery that
// ran to the end — the ones still marked running and the ones written to since
// (session.Store.SessionsToRecover) — so it has to run before the running
// markers are cleared. A session whose repair fails keeps the mark where it
// was, and comes up again on the next start.
func (s *Server) recoverInterruptedSessions() {
	started := session.Now()
	types := make([]string, 0, len(resumableSessionTypes))
	for t := range resumableSessionTypes {
		types = append(types, t)
	}
	ids, err := s.store.SessionsToRecover(types...)
	if err != nil {
		slog.Warn("resume recovery: list sessions", "err", err)
		return
	}
	recovered, failed := 0, 0
	for _, id := range ids {
		target, err := s.loopRunner.ReconcileSession(id)
		if err != nil {
			slog.Warn("resume recovery: reconcile", "session", id, "err", err)
			failed++
			continue
		}
		if target != nil {
			recovered++
		}
	}
	if failed == 0 {
		if err := s.store.MarkRecovered(started); err != nil {
			slog.Warn("resume recovery: record mark", "err", err)
		}
	}
	if recovered > 0 {
		slog.Info("recovered interrupted sessions; they can be resumed from the UI", "count", recovered)
	}
}

// requestOrigin reconstructs the scheme://host the client used to reach this
// server, from the Host header and (behind a TLS-terminating proxy) the
// X-Forwarded-Proto header. It is echoed into the agent's system prompt, so a
// Host carrying anything unexpected is dropped rather than passed through.
func requestOrigin(r *http.Request) string {
	host := r.Host
	if host == "" {
		return ""
	}
	for _, c := range host {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.', c == '-', c == '_', c == ':', c == '[', c == ']':
		default:
			return ""
		}
	}
	return requestScheme(r) + "://" + host
}

// startSessionLoop starts the agent loop for a session in the background with
// the same context, gating and bookkeeping a prompt would set up.
//
// It is shared by the prompt handler and the resume handler so a resumed loop
// is not a second, subtly different way of running one — a resume that skipped
// permission gating, or that failed to register its cancel func, would be a
// loop the user could neither approve tools in nor stop.
func (s *Server) startSessionLoop(sessionID session.SessionID, agentName string, viewportWidth, viewportHeight int, serverURL string) {
	// An empty name is the build agent: the web client sends no agent on a
	// prompt, and GetAgent falls back to BuildAgent for a blank. Resolve it here
	// so the board join and the mismatch check below see the agent this loop
	// will actually run, instead of the blank the caller happened to pass.
	if agentName == "" {
		agentName = "build"
	}

	ctx, cancel := context.WithCancel(context.Background())
	// A LoopControl lets the user inject mid-loop guidance and cancel in-flight
	// tools without killing the loop.
	lc := agent.NewLoopControl()
	ctx = agent.WithLoopControl(ctx, lc)
	// This is an interactive session with a UI that can answer permission
	// prompts, so mark it gated: mutating tools (bash/write/edit) will pause for
	// approval. Headless loops (task/note/search) never set this flag.
	// The one headless agent that runs through this path is the background task
	// child: a read-only sub-agent with nobody to answer it, so it is ungated —
	// the sync sub-agent's runner strips Questions directly for the same reason.
	if agentName != "subagent" {
		ctx = agent.WithPermissionGating(ctx)
	}
	// The origin the client reached this server by, so the agent can hand back
	// absolute /preview/ and /public/ URLs. Empty on the RPC-driven hosting path.
	if serverURL != "" {
		ctx = agent.WithServerURL(ctx, serverURL)
	}

	// Put the session on the board as running before the loop starts, so the first
	// tool call already sees this session on the roster and any post that arrived
	// while it was idle is folded into its first turn. Only the build agent joins
	// (the check lives in joinBoard); any other agent logs and carries on.
	joinCtx, joinCancel := context.WithTimeout(context.Background(), boardOpTimeout)
	if jerr := s.boardTurnStart(joinCtx, sessionID, agentName); jerr != nil {
		slog.Info("board: session did not join", "session", sessionID, "agent", agentName, "err", jerr)
	}
	joinCancel()

	done := make(chan struct{})

	s.mu.Lock()
	if old, ok := s.running[sessionID]; ok {
		old()
		slog.Info("cancelled previous running loop", "session", sessionID)
	}
	s.nextToken++
	token := s.nextToken
	s.running[sessionID] = cancel
	s.runningToken[sessionID] = token
	s.runningDone[sessionID] = done
	s.loopControls[sessionID] = lc
	s.mu.Unlock()

	go func() {
		var loopErr error
		defer func() {
			s.mu.Lock()
			current := s.runningToken[sessionID] == token
			if current {
				delete(s.running, sessionID)
				delete(s.runningToken, sessionID)
				delete(s.loopControls, sessionID)
				if s.runningDone[sessionID] == done {
					delete(s.runningDone, sessionID)
				}
			}
			s.mu.Unlock()
			// Only the loop that is still current marks the session idle: a
			// superseded loop exits after the newer one already took over, and
			// letting it write here would report the live session as idle.
			if current {
				s.leaveBoardWithErr(sessionID, loopErr)
			}
			// Closed unconditionally and outside the lock: a delete waiting on
			// this loop must be released even when a newer loop replaced it.
			close(done)
		}()
		loopErr = s.loopRunner.RunLoop(ctx, sessionID, agentName, viewportWidth, viewportHeight)
		if loopErr != nil {
			slog.Error("agent loop error", "session", sessionID, "err", loopErr)
		}
	}()
}
