package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/agent"
	"github.com/prasenjeet-symon/ogcode/internal/board"
	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// Board posts: short notes agents and the user leave for each other.
//
// THE CACHE INVARIANT (specs/board-posts.md §0): a post reaches a model only as
// an ephemeral agent.Notice — pushed into the running turn (or queued at the
// next turn's start), taken at the top of a step, rendered at the very tail of
// that step's request. This file never writes a post into a model-visible
// message, never touches the system prompt or the tools, and never calls
// CancelStream or CancelTool: a post is delivered at the next step boundary and
// interrupts nothing. The transcript receipt it writes is DisplayOnly, which
// convertMessages skips. The delivery cursor moves only when the request that
// carried the post was actually dispatched (TrackBoardReport → Mark), so a post
// is at-least-once and never lost; a duplicate across turns costs a tail block,
// never a cache break.

const (
	// boardReadDefault and boardReadMax bound one `board read`.
	boardReadDefault = 20
	boardReadMax     = 50

	// maxPostsPerPush is how many unread posts one push hands a loop in full —
	// the live fan-out and the turn-start catch-up share it; the rest are
	// summarised by one line pointing at `board read`.
	maxPostsPerPush = 10
)

// postCauseFor is the Notice.Cause a post carries: the user's own posts are the
// user speaking and get their own section in the loop's tail block; a peer's
// post never does. Both values are the agent package's, so a push and the
// loop's grouping read one constant.
func postCauseFor(p board.Post) string {
	if p.From == board.UserHandle {
		return agent.UserPostCause
	}
	return agent.PostCause
}

// boardPostAddressee normalises the model's `to`: a leading "@" and the words
// for "everyone" are forgiven, so a post meant for the room is not refused as
// addressed to a handle called "all".
func boardPostAddressee(to string) string {
	to = strings.ToLower(strings.TrimSpace(to))
	to = strings.TrimPrefix(to, "@")
	switch to {
	case "everyone", "all", "*", "everybody":
		return ""
	}
	return to
}

// boardPostTool is the `post` op: the caller's own handle is the author — never
// anything the model supplied — so a peer cannot speak as another agent or as
// the user.
//
// A refusal comes back as an error, not a notice: the tool prefixes a notice
// with "Posted #<seq> ...", which would claim a post that was never stored.
// The tool prints errors as "Board error: ...", and the store's messages say
// what to change.
func (s *Server) boardPostTool(ctx context.Context, caller board.Handle, req tool.BoardRequest) (tool.BoardResult, error) {
	if board.ReservedHandles[caller.Handle] {
		return tool.BoardResult{}, errors.New("this session's handle is reserved and cannot post")
	}
	to := boardPostAddressee(req.To)
	if to == caller.Handle {
		return tool.BoardResult{}, errors.New("you cannot post to yourself — leave `to` out to post to your team")
	}
	p, delivery, err := s.postToBoard(ctx, board.Post{
		From:  caller.Handle,
		To:    to,
		Topic: req.Topic,
		Text:  req.Text,
	})
	if err != nil {
		return tool.BoardResult{}, err
	}
	// Notice is the delivery note alone: the tool writes "Posted #<seq> to <who>
	// on #<topic>." itself from the stored post.
	return tool.BoardResult{Seq: p.Seq, Posts: []board.Post{p}, Notice: delivery}, nil
}

// boardReadTool is the `read` op. It is a pure read: the delivery cursor is not
// touched, so reading the board neither re-delivers nor swallows a post.
func (s *Server) boardReadTool(ctx context.Context, caller board.Handle, req tool.BoardRequest) (tool.BoardResult, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = boardReadDefault
	}
	if limit > boardReadMax {
		limit = boardReadMax
	}
	posts, err := s.board.Read(ctx, board.PostQuery{
		Viewer:   caller.Handle,
		Topic:    req.Topic,
		AfterSeq: req.After,
		Limit:    limit,
	})
	if err != nil {
		return tool.BoardResult{}, err
	}
	return tool.BoardResult{Posts: posts}, nil
}

// postToBoard stores one post, tells the UI and fans it out to the agents it is
// for. It is the one path both the tool and the UI route take. It returns the
// stored post and a one-line delivery note.
func (s *Server) postToBoard(ctx context.Context, p board.Post) (board.Post, string, error) {
	stored, err := s.board.Post(ctx, p)
	if err != nil {
		return board.Post{}, "", err
	}
	// Published before the fan-out so the panel sees the post before any
	// receipt a recipient's drain writes for it.
	s.bus.Publish("board.post", stored)
	return stored, s.fanOutPost(ctx, stored), nil
}

// fanOutPost hands a post to every recipient that has a turn running, as an
// ephemeral notice, and returns a delivery summary for the author.
//
// An idle recipient gets nothing here: its cursor stays behind and its next
// turn start catches up (catchUpPosts). Nothing is cancelled and nobody is
// woken — a post lands at the recipient's next step boundary.
func (s *Server) fanOutPost(ctx context.Context, p board.Post) string {
	recipients, err := s.board.Recipients(ctx, p)
	if err != nil {
		slog.Warn("board: could not resolve a post's recipients", "post", p.Seq, "err", err)
		return "Delivery could not be confirmed; recipients will see it when their next turn starts."
	}
	var queued, waiting []string
	for _, h := range recipients {
		// A background task child has no board tool and no mid-task channel: it
		// reports by finishing, so a post is not for it.
		if h.Kind == board.KindTask || h.SessionID == "" {
			continue
		}
		id := session.SessionID(h.SessionID)
		lc := s.loopControl(id)
		if lc == nil {
			waiting = append(waiting, h.Handle)
			continue
		}
		// The shared helper pushes every unread post for the handle, oldest
		// first — not the lone post — so a live post can never overtake an older
		// one the handle was owed. false means the loop could no longer take a
		// notice (it ended between the lookup and the push): nothing was queued
		// or tracked, and the post waits for the handle's next turn start.
		accepted, perr := s.pushUnreadPosts(ctx, id, lc, h.Handle)
		if perr != nil {
			slog.Warn("board: could not queue a post", "post", p.Seq, "handle", h.Handle, "err", perr)
		}
		if !accepted {
			waiting = append(waiting, h.Handle)
			continue
		}
		queued = append(queued, h.Handle)
	}
	slog.Info("board: post fanned out", "post", p.Seq, "from", p.From, "to", p.To, "queued", len(queued), "idle", len(waiting))
	return postDeliveryNote(p, queued, waiting)
}

// postDeliveryNote words the delivery summary the author reads.
func postDeliveryNote(p board.Post, queued, waiting []string) string {
	if p.To == board.UserHandle {
		return "It is shown to the user in the board panel."
	}
	var parts []string
	if len(queued) > 0 {
		parts = append(parts, "queued for "+strings.Join(queued, ", ")+" (delivered at their next step)")
	}
	if len(waiting) > 0 {
		parts = append(parts, fmt.Sprintf("%d idle (%s) will see it when their next turn starts", len(waiting), strings.Join(waiting, ", ")))
	}
	if len(parts) > 0 {
		return strings.Join(parts, "; ") + "."
	}
	if p.To != "" {
		return p.To + " has finished, so nobody will read it."
	}
	return "Nobody else in your team is on the board right now."
}

// pushUnreadPosts queues, as ephemeral notices, every post the handle has not
// been delivered, oldest first — at most maxPostsPerPush in full — and tracks
// each so the handle's cursor moves only when a dispatched request carried it.
// Both the live fan-out and the turn-start catch-up call it, which is what keeps
// delivery ordered: whichever path runs, the queue is ascending by seq, a live
// post can never overtake an older unread one, and a post pushed by both paths
// is dropped by the loop's dedupe-by-text (PushNotice) rather than doubled.
//
// Each notice is pushed first and tracked second — the ordering
// reportTeammateDone uses: between the two the worst outcome is a post
// delivered twice, while tracking first and missing the push could only lose
// it. A push the loop refuses (it is closed) is NOT tracked — nothing would ever
// carry it — and ends the helper: accepted is false and the post stays unread
// for the next turn start.
//
// When more posts wait than maxPostsPerPush, ONE summary notice follows. Its
// text names only the last post shown, never a count, so a second push of the
// same backlog produces identical text and is absorbed by the dedupe; its mark
// moves the cursor to the newest post this handle can see, so the overflow is
// not handed over again at every turn start (a teammate wait, which wakes on
// unread posts, does not spin on it). The summary is ordered after every post
// it follows, so its mark cannot move the cursor past a post still queued
// ahead of it.
func (s *Server) pushUnreadPosts(ctx context.Context, sessionID session.SessionID, lc *agent.LoopControl, handle string) (accepted bool, err error) {
	if lc == nil || handle == "" || s.board == nil {
		return false, nil
	}
	posts, more, err := s.board.Unread(ctx, handle, maxPostsPerPush)
	if err != nil {
		return false, err
	}
	for _, p := range posts {
		p := p
		text, brief := p.Notice()
		// Key is the post's stable identity (its seq): dedupes re-pushes of the
		// same post (Text may change if the post is re-rendered).
		if !lc.PushNotice(agent.Notice{Text: text, Brief: brief, Cause: postCauseFor(p), Key: fmt.Sprintf("post:%d", p.Seq)}) {
			return false, nil
		}
		s.trackPost(lc, sessionID, text, func() error {
			return s.markPostDelivered(handle, string(sessionID), p)
		})
	}
	if more > 0 && len(posts) > 0 {
		last := posts[len(posts)-1].Seq
		// The newest post this handle can see past the batch: Read returns the
		// last matching posts, so its final row is the newest. A post that lands
		// after this read has its own push.
		skipTo := last
		if later, rerr := s.board.Read(ctx, board.PostQuery{Viewer: handle, AfterSeq: last, Limit: 100}); rerr == nil && len(later) > 0 {
			skipTo = later[len(later)-1].Seq
		}
		text := fmt.Sprintf("[Board: more unread posts after #%d are not shown — call board read]", last)
		if !lc.PushNotice(agent.Notice{Text: text, Cause: agent.PostCause}) {
			return false, nil
		}
		s.trackPost(lc, sessionID, text, func() error {
			mctx, mcancel := context.WithTimeout(context.Background(), boardOpTimeout)
			defer mcancel()
			_, aerr := s.board.AdvanceCursor(mctx, handle, skipTo)
			return aerr
		})
	}
	return true, nil
}

// trackPost registers a mark for a pushed notice, or — with no runner to keep a
// tracker, which only a test server has — runs it straight away, the same
// defensive fallback the completion reports use.
func (s *Server) trackPost(lc *agent.LoopControl, sessionID session.SessionID, text string, mark func() error) {
	if s.loopRunner == nil {
		if err := mark(); err != nil {
			slog.Warn("board: could not mark a post delivered", "session", sessionID, "err", err)
		}
		return
	}
	s.loopRunner.TrackBoardReport(lc, sessionID, agent.BoardReport{Text: text, Mark: mark})
}

// markPostDelivered concludes a post: the request carrying it was dispatched,
// so the handle's cursor moves to it. Only when the cursor actually moved is
// the transcript receipt written, so a post delivered twice (a live push and a
// catch-up) leaves one receipt. A receipt failure is logged and never fatal;
// the cursor error is returned so the tracker logs it.
func (s *Server) markPostDelivered(handle, sessionID string, p board.Post) error {
	// Its own context: the push's timeout expired long ago when a running
	// turn's step drains the notice.
	ctx, cancel := context.WithTimeout(context.Background(), boardOpTimeout)
	defer cancel()

	moved, err := s.board.AdvanceCursor(ctx, handle, p.Seq)
	if err != nil {
		return err
	}
	if !moved {
		return nil
	}
	fromSession := ""
	if p.From != board.UserHandle {
		if from, gerr := s.board.Get(ctx, p.From); gerr == nil {
			fromSession = from.SessionID
		}
	}
	s.recordPostReceipt(session.SessionID(sessionID), p, fromSession)
	return nil
}

// recordPostReceipt writes the transcript row that shows a delivered post: a
// DisplayOnly user message with one agent part. It is display only — the loop's
// convertMessages skips DisplayOnly messages, so nothing here reaches a model
// and no earlier byte of any request changes.
func (s *Server) recordPostReceipt(sessionID session.SessionID, p board.Post, fromSession string) {
	if s.store == nil {
		return
	}
	data, err := json.Marshal(session.AgentPartData{
		Handle:    p.From,
		Direction: "in",
		Seq:       p.Seq,
		Kind:      "note",
		Topic:     p.Topic,
		Text:      p.Text,
		To:        p.To,
		SessionID: fromSession,
	})
	if err != nil {
		slog.Warn("board: could not encode a post receipt", "session", sessionID, "err", err)
		return
	}
	msg := &session.MessageInfo{
		ID:          session.NewMessageID(),
		SessionID:   sessionID,
		Role:        session.RoleUser,
		DisplayOnly: true,
		CreatedAt:   session.Now(),
	}
	if err := s.store.CreateMessage(msg); err != nil {
		slog.Warn("board: could not record a post receipt", "session", sessionID, "err", err)
		return
	}
	part := &session.Part{
		ID:        session.NewPartID(),
		MessageID: msg.ID,
		SessionID: sessionID,
		Type:      session.PartAgent,
		Data:      data,
		CreatedAt: session.Now(),
		UpdatedAt: session.Now(),
	}
	if err := s.store.CreatePart(part); err != nil {
		slog.Warn("board: could not record a post receipt", "session", sessionID, "err", err)
		return
	}
	s.bus.Publish("message.updated", msg)
}

// catchUpPosts hands a starting turn the posts it has not been delivered, as
// pending notices — the same queue-at-turn-start, inject-at-the-tail path the
// teammate completions take (catchUpTeammates calls this; there is no second
// loop hook). It is pushUnreadPosts, the helper the live fan-out uses, so the
// two paths share one order and one dedupe: the cursor moves only when a request
// carrying a post is dispatched, and a turn that dies before its first step
// leaves the posts unread for the next turn start.
func (s *Server) catchUpPosts(ctx context.Context, sessionID session.SessionID, handle string) error {
	lc := s.loopControl(sessionID)
	if lc == nil || handle == "" {
		return nil
	}
	if _, err := s.pushUnreadPosts(ctx, sessionID, lc, handle); err != nil {
		return err
	}
	return nil
}

// hasUnreadPost reports whether a post is waiting for the handle. A read error
// counts as none: a wait must not be cut short by a flaky query.
func (s *Server) hasUnreadPost(handle string) bool {
	if handle == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), boardOpTimeout)
	defer cancel()
	posts, _, err := s.board.Unread(ctx, handle, 1)
	return err == nil && len(posts) > 0
}
