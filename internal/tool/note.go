package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// NoteFunc starts the NoteAgent for one topic ASYNCHRONOUSLY and returns
// at once with the started note's title, id and on-disk markdown path
// (status "generating"). Implemented by agent.LoopRunner.StartNoteSession
// and wired in from server.go/cli to avoid the tool→agent import cycle —
// the same seam as TaskFunc and DeepSearchFunc. There is deliberately no
// synchronous twin on this contract: the main agent must never block its
// turn on a note, so the tool cannot offer it a way to.
type NoteFunc func(ctx context.Context, query, dir, model, providerID string) (NoteResult, error)

// NoteResult is what starting a note hands back: where it will live. The
// page is still being written when this returns (Status "generating"); the
// loop's finalizer flips the row to done/error and publishes note.updated.
type NoteResult struct {
	NoteID  string
	Title   string
	Path    string
	Content string
	Status  string
}

// The wall-clock bound on a delegated note (600s, so a misbehaving
// NoteAgent can't burn tokens forever) rides the detached note loop's own
// context inside agent.StartNoteSession, not this tool call's: the call
// returns as soon as the note is started, so there is no caller context
// left to propagate — which is precisely what makes the delegation
// asynchronous.

// CreateNoteTool lets the main (build) agent delegate a topic to the
// NoteAgent — the dedicated note-taking agent — ASYNCHRONOUSLY: the call
// starts the note and returns its title, id and path at once, and the
// NoteAgent keeps researching and writing in the background, saving the
// finished page under .ogcode/notes/ where it appears in the workspace's
// Wiki. The delegating turn is never parked behind a note; there is no
// synchronous mode to opt into, by design — like a teammate spawn, a note
// is background work whose deliverable the user reads later, not an answer
// the caller is waiting on.
//
// Callers never write into .ogcode/notes/ themselves (the project-notes
// prompt forbids every other agent from creating notes there); this tool is
// the one sanctioned door, exactly as `task` is the door to a sub-agent and
// deep_search is the door to the research pipeline.
type CreateNoteTool struct {
	Run NoteFunc
}

// NoteRecord reads the marker create_note stamps on every result that
// started (or named) a note (metadata keys noteID/noteTitle/notePath), so
// the loop and the UI can surface the wiki page without parsing the
// prose. The marker means "started", not "finished": the note is still
// generating when the call returns.
func NoteRecord(res Result) (noteID, title, path string, ok bool) {
	noteID, _ = res.Metadata["noteID"].(string)
	if noteID == "" {
		return "", "", "", false
	}
	title, _ = res.Metadata["noteTitle"].(string)
	path, _ = res.Metadata["notePath"].(string)
	return noteID, title, path, true
}

func (CreateNoteTool) ID() string { return "create_note" }

func (CreateNoteTool) Description() string {
	return "Delegate a topic to the NoteAgent — the dedicated note-taking agent — ASYNCHRONOUSLY: this call starts the note and returns at once with its title, id and file path while the NoteAgent keeps working in the background. " +
		"The NoteAgent researches the query against the project codebase (and the web when needed) from a clean context, then writes a single comprehensive, well-structured markdown document with concrete file paths and verified references. " +
		"The note is saved under .ogcode/notes/ and shows up in the workspace's Wiki menu with a generating status until it lands; the tool result names the title, note id and file path without echoing any partial document into your context. " +
		"Use it when the user asks you to document, explain or summarize a topic as a durable reference (\"write a wiki page on X\", \"document how Y works\") — and whenever a topic deserves a page future sessions can read instead of re-deriving. " +
		"Give it a complete, standalone topic: it does NOT see your conversation, so spell out what the page must cover. " +
		"The call NEVER blocks your turn and there is no synchronous mode: start the note, tell the user it is being written and will appear in the Wiki, and keep working — do not wait for it, poll for it, or re-call to check on it. Its content is never delivered back to you; if the user wants the page itself, point them at the Wiki. " +
		"It produces a document only — it never edits code, and you must never write into .ogcode/notes/ yourself; this tool is the one way a note gets created."
}

func (CreateNoteTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {
				"type": "string",
				"description": "The topic or question the note should cover, stated completely and standalone — the NoteAgent does not see this conversation. Include what to document (e.g. \"How the agent loop dispatches tools, with the key files and functions\") rather than a fragment like \"write this up\"."
			},
			"context": {
				"type": "string",
				"description": "Optional: extra context to focus the note (constraints, audience, sections that must be covered, existing notes to build on)."
			}
		},
		"required": ["query"]
	}`)
}

func (t CreateNoteTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var input struct {
		Query   string `json:"query"`
		Context string `json:"context"`
	}
	if err := DecodeArgs(args, &input); err != nil {
		return Result{}, fmt.Errorf("parse args: %w", err)
	}
	if strings.TrimSpace(input.Query) == "" {
		return Result{Output: "query is required — state the topic the note should cover, completely and standalone (the NoteAgent does not see your conversation)"}, nil
	}
	if t.Run == nil {
		return Result{Output: "the NoteAgent is not available in this environment"}, nil
	}

	fullQuery := input.Query
	if input.Context != "" {
		fullQuery = input.Query + "\n\nAdditional context: " + input.Context
	}

	// Asynchronous by construction: Run starts the detached loop and
	// returns the generating note at once. The caller's ctx is passed only
	// for the synchronous row setup it still does (model resolution, effort
	// carry); the loop itself runs on its own bounded context inside
	// StartNoteSession, so this call never waits on the note's content.
	res, err := t.Run(ctx, fullQuery, tctx.SessionDir, tctx.Model, tctx.Provider)
	if err != nil {
		// Starting failed. A note row may still exist (rows are created
		// before the loop launches); name it when we have it so the caller
		// can point the user at the Wiki entry.
		if res.NoteID != "" {
			return Result{
				Title:  input.Query,
				Output: fmt.Sprintf("The note could not be started: %s\n\nA note entry was left at %s (id %s) in the Wiki.", err, res.Path, res.NoteID),
				Metadata: map[string]any{
					"noteID":    res.NoteID,
					"noteTitle": res.Title,
					"notePath":  res.Path,
					"noteError": err.Error(),
				},
			}, nil
		}
		return Result{Title: input.Query, Output: fmt.Sprintf("NoteAgent error: %s", err)}, nil
	}

	confirmation := fmt.Sprintf("Note started (still being written): %q\n\n%s (id %s), listed in the workspace Wiki as generating. The NoteAgent is researching and writing it in the background — you will not be handed its contents, so do not wait or poll for it; tell the user the page is on its way to the Wiki and keep working.", res.Title, res.Path, res.NoteID)
	return Result{
		Title:  input.Query,
		Output: confirmation,
		Metadata: map[string]any{
			"noteID":    res.NoteID,
			"noteTitle": res.Title,
			"notePath":  res.Path,
		},
	}, nil
}
