package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// dreamingPrompt is the prepared user prompt an accepted dreaming card posts
// as the next turn in the same session. It carries the whole dreaming
// contract — per-file file_map suitability in place, no content moves for
// point 3, snapshot-first + span/token diff, the HOWTO
// verify-by-execution ban, and teammate parallelism for speed — so acceptance
// is a single click into a normal, visible, steerable turn. The server owns
// this text: the client never posts it, so the prompt cannot drift or be
// tampered with in transit.
const dreamingPrompt = `Dreaming pass: defragment this project's memory/instruction markdown so every file is file_map-suitable in place — one claim-carrying ## heading per topic, the outline alone answering "should I read this section?", no buried facts in preamble prose.

Rules (do not relitigate):
- AGENTS.md / AGENT.md: in-place only. NO content moves in or out; make each file file_map-suitable as it stands.
- MEMORY.md: declarative facts only, ## <claim> per fact, short bullets, under ~20 KB. Split grab-bag sections; move dated history to HISTORY.md and procedures to HOWTO.md only where the file's own contract already puts them there.
- HOWTO.md: ## <task> + Verified/Touches/steps/Done-when, one entry per task, no duplicates, in place. NEVER run or execute a HOWTO procedure to verify it still works — running one blindly can itself be the disruptive action (deploy, release, delete, publish). Textual snapshot + span/token diff only.
- HISTORY.md: ## <date> — <finding>, one entry per finding, newest last.
- Other project markdown (README, DESIGN, CONTRIBUTING, docs…): audit headings only, in place.
- Parallelism: you may use teammates to complete this pass in parallel and faster where it helps — one teammate per file (or per disjoint set of files), each snapshotting and span/token-diffing its own files; never two agents rewriting the same file. Integrate centrally and re-check every teammate's diff yourself before claiming done.

Safety: snapshot every file you rewrite before touching it (these files are gitignored — there is no undo), then prove with a span/token diff that no fact, rule, or entry was dropped. Report what changed per file and the diff result; do not claim success on an unproven rewrite.`

// dreamingDisabled reports whether OGCODE_DREAMING explicitly disables the
// prompt process-wide (any recognised falsey spelling). Unset, empty, or
// unrecognised leaves it on — opting out must be explicit.
func dreamingDisabled() bool {
	v, ok := session.ParseEnvBool(os.Getenv("OGCODE_DREAMING"))
	return ok && !v
}

// dreamingPayload is the wire shape for the dreaming prompt surface.
type dreamingPayload struct {
	Due     bool   `json:"due"`
	Prompt  string `json:"prompt,omitempty"`
	Enabled bool   `json:"enabled"`
}

// handleGetDreaming reports whether dreaming is due in this project right
// now. The client calls this only at a turn's end (on loop.done for the
// session on screen) — it never polls. A due=true answer here does NOT stamp
// shown: a background tab or a second window could read due and never render
// it, which would snooze a prompt nobody saw. The stamp lands when the card
// actually renders (POST /dreaming/shown), is dismissed, or is accepted.
func (s *Server) handleGetDreaming(w http.ResponseWriter, r *http.Request) {
	if dreamingDisabled() {
		writeJSON(w, http.StatusOK, dreamingPayload{Due: false, Enabled: false})
		return
	}
	due, err := session.DreamingDueNow(s.db, time.Now())
	if err != nil {
		slog.WarnContext(r.Context(), "dreaming due check", "err", err)
		writeJSON(w, http.StatusOK, dreamingPayload{Due: false, Enabled: true})
		return
	}
	payload := dreamingPayload{Due: due, Enabled: true}
	if due {
		payload.Prompt = dreamingPrompt
	}
	writeJSON(w, http.StatusOK, payload)
}

// handleDreamingShown stamps last-shown; handleDreamingDismissed stamps
// last-dismissed. Both snooze for a full DreamingInterval from the stamp, so
// an ignored or deferred prompt never re-asks on the next turn.
func (s *Server) handleDreamingShown(w http.ResponseWriter, r *http.Request) {
	s.stampDreaming(w, session.StampDreamingShown)
}

func (s *Server) handleDreamingDismissed(w http.ResponseWriter, r *http.Request) {
	s.stampDreaming(w, session.StampDreamingDismissed)
}

func (s *Server) stampDreaming(w http.ResponseWriter, stamp func(*db.DB, time.Time) error) {
	if err := stamp(s.db, time.Now()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to record dreaming state"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

var (
	errDreamingNoStore   = errors.New("dreaming: session store unavailable")
	errDreamingNoSession = errors.New("dreaming: session not found")
)

// startDreamingTurn posts the prepared prompt into `sessionID` and starts its
// loop, reusing the exact writes handlePrompt makes (user message + text
// part, orphan sweep, startSessionLoop) so the dreaming turn is
// indistinguishable from a typed one: visible in the transcript and
// steerable/stoppable like any turn. No new session is created.
func (s *Server) startDreamingTurn(sessionID session.SessionID) error {
	if s.store == nil {
		return errDreamingNoStore
	}
	sess, err := s.store.Get(sessionID)
	if err != nil || sess == nil {
		return errDreamingNoSession
	}
	userMsg := &session.MessageInfo{
		ID:        session.NewMessageID(),
		SessionID: sessionID,
		Role:      session.RoleUser,
		CreatedAt: session.Now(),
	}
	if err := s.store.CreateMessage(userMsg); err != nil {
		return err
	}
	textData, _ := json.Marshal(session.TextPartData{Text: dreamingPrompt})
	userPart := &session.Part{
		ID:        session.NewPartID(),
		MessageID: userMsg.ID,
		SessionID: sessionID,
		Type:      session.PartText,
		Data:      textData,
		CreatedAt: session.Now(),
		UpdatedAt: session.Now(),
	}
	if err := s.store.CreatePart(userPart); err != nil {
		return err
	}
	s.bus.Publish("message.updated", userMsg)
	if orphans, err := s.store.GetMessages(sessionID, "", 100); err == nil {
		abortedReason := "aborted"
		for _, m := range orphans {
			if m.Info.Role == session.RoleAssistant && m.Info.Finish == nil && m.Info.Error == nil {
				m.Info.Finish = &abortedReason
				if updateErr := s.store.UpdateMessage(&m.Info); updateErr == nil {
					s.bus.Publish("message.updated", &m.Info)
				}
			}
		}
	}
	s.startSessionLoop(sessionID, "", 0, 0, "")
	return nil
}

// handleDreamingStart is the accept path: it stamps last-completed, then
// starts the dreaming turn in the session named in the body. The stamp
// happens first so even a failed turn-start snoozes instead of
// re-prompting next turn.
func (s *Server) handleDreamingStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.SessionID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sessionId is required"})
		return
	}
	if err := session.StampDreamingCompleted(s.db, time.Now()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to record dreaming completion"})
		return
	}
	if err := s.startDreamingTurn(session.SessionID(req.SessionID)); err != nil {
		slog.ErrorContext(r.Context(), "start dreaming turn", "session", req.SessionID, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to start dreaming turn"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
