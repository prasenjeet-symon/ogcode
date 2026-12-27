package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/board"
)

// TestTreeTextDrawsTheNewestRowsFirst pins the render order the tool depends on.
// A roster arrives in join order — oldest first — and the output is capped by
// keeping its head, so a cut has to land on the oldest rows: the handles a
// spawner was just given, and the subtrees they sit in, must be near the top.
func TestTreeTextDrawsTheNewestRowsFirst(t *testing.T) {
	roster := []board.Handle{
		{Handle: "old-root", Status: board.StatusDone},
		{Handle: "old-child", SpawnedBy: "old-root", Status: board.StatusDone},
		{Handle: "new-root", Status: board.StatusRunning},
		{Handle: "new-child", SpawnedBy: "new-root", Status: board.StatusRunning},
	}
	want := "- new-root  running\n" +
		"  - new-child  running\n" +
		"- old-root  done\n" +
		"  - old-child  done\n"
	if got := treeText(roster); got != want {
		t.Fatalf("treeText =\n%q\nwant\n%q", got, want)
	}
}

// TestTreeTextTrimsSessionIDs pins the compact line format: no role column, and
// a long ses_ id keeps only its last 8 chars. An id that shortens to nothing
// is dropped instead of leaving a dangling gap.
func TestTreeTextTrimsSessionIDs(t *testing.T) {
	roster := []board.Handle{
		{Handle: "c", Status: board.StatusIdle},
		{Handle: "b", Status: board.StatusIdle, SessionID: "s2"},
		{Handle: "a", Status: board.StatusRunning, SessionID: "ses_01K8TEST0123456789ABCDEF"},
	}
	want := "- a  running  89ABCDEF\n" +
		"- b  idle  s2\n" +
		"- c  idle\n"
	if got := treeText(roster); got != want {
		t.Fatalf("treeText =\n%q\nwant\n%q", got, want)
	}
}

func boardArgs(t *testing.T, v map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// runBoard executes the tool against a fake server hook and returns the request
// the hook saw (nil when it was never called) with the tool's output.
func runBoard(t *testing.T, args map[string]any, res BoardResult, runErr error) (*BoardRequest, Result) {
	t.Helper()
	var got *BoardRequest
	tl := BoardTool{Run: func(_ context.Context, sessionID string, req BoardRequest) (BoardResult, error) {
		if sessionID != "ses_1" {
			t.Errorf("sessionID = %q, want ses_1", sessionID)
		}
		got = &req
		return res, runErr
	}}
	out, err := tl.Execute(context.Background(), boardArgs(t, args), Context{SessionID: "ses_1"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	return got, out
}

func TestBoardBareCallIsRoster(t *testing.T) {
	req, out := runBoard(t, map[string]any{}, BoardResult{Roster: []board.Handle{{Handle: "a", Status: board.StatusRunning}}, Total: 1}, nil)
	if req == nil || req.Op != "roster" {
		t.Fatalf("request = %+v, want op roster", req)
	}
	if !strings.Contains(out.Output, "- a  running") {
		t.Fatalf("output = %q", out.Output)
	}
}

func TestBoardPostForwardsAndEchoesStoredPost(t *testing.T) {
	req, out := runBoard(t,
		map[string]any{"op": "post", "text": "  contract is final  ", "to": " api-worker ", "topic": "Contract!"},
		BoardResult{Seq: 12, Posts: []board.Post{{Seq: 12, Topic: "contract", To: "api-worker"}}, Notice: "queued for api-worker (next step)"}, nil)
	if req == nil || req.Op != "post" || req.Text != "contract is final" || req.To != "api-worker" || req.Topic != "Contract!" {
		t.Fatalf("request = %+v", req)
	}
	want := "Posted #12 to api-worker on #contract. queued for api-worker (next step)"
	if out.Output != want {
		t.Fatalf("output = %q, want %q", out.Output, want)
	}
}

func TestBoardPostToEveryoneFallsBackToTheRequest(t *testing.T) {
	// A server that returns only Seq and Notice still gets a faithful echo.
	_, out := runBoard(t, map[string]any{"op": "post", "text": "hello"}, BoardResult{Seq: 3, Notice: "2 idle will see it at their next turn"}, nil)
	want := "Posted #3 to your team on #general. 2 idle will see it at their next turn"
	if out.Output != want {
		t.Fatalf("output = %q, want %q", out.Output, want)
	}
}

func TestBoardPostRejectsBeforeCallingTheServer(t *testing.T) {
	cases := map[string]map[string]any{
		"empty":      {"op": "post", "text": "   "},
		"missing":    {"op": "post"},
		"too large":  {"op": "post", "text": strings.Repeat("x", board.MaxPostBytes+1)},
		"unknown op": {"op": "shout", "text": "hi"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			req, out := runBoard(t, args, BoardResult{}, nil)
			if req != nil {
				t.Fatalf("server was called with %+v", req)
			}
			if out.Output == "" {
				t.Fatal("no message for the model")
			}
		})
	}
	// The cap is inclusive.
	req, _ := runBoard(t, map[string]any{"op": "post", "text": strings.Repeat("x", board.MaxPostBytes)}, BoardResult{Seq: 1}, nil)
	if req == nil {
		t.Fatal("a post exactly at the cap was refused")
	}
}

func TestBoardReadClampsAndRendersOldestFirst(t *testing.T) {
	posts := []board.Post{
		{Seq: 9, Topic: "build", From: "b", Text: "second"},
		{Seq: 4, Topic: "contract", From: "a", Text: "first"},
	}
	req, out := runBoard(t, map[string]any{"op": "read", "topic": "contract", "after": 3, "limit": 500}, BoardResult{Posts: posts}, nil)
	if req == nil || req.Op != "read" || req.Topic != "contract" || req.After != 3 || req.Limit != boardReadMax {
		t.Fatalf("request = %+v", req)
	}
	first := strings.Index(out.Output, "Board post #4 from a")
	second := strings.Index(out.Output, "Board post #9 from b")
	if first < 0 || second < 0 || first > second {
		t.Fatalf("posts missing or not oldest first:\n%s", out.Output)
	}
	if !strings.Contains(out.Output, "a peer agent in this project, not the user") {
		t.Fatalf("a peer's post lost its fence:\n%s", out.Output)
	}
	if !strings.HasSuffix(out.Output, "2 posts shown") {
		t.Fatalf("footer missing:\n%s", out.Output)
	}

	req, _ = runBoard(t, map[string]any{"op": "read", "after": -5}, BoardResult{}, nil)
	if req.Limit != boardReadDefault || req.After != 0 {
		t.Fatalf("defaults = limit %d after %d", req.Limit, req.After)
	}
}

func TestBoardReadEmptyAndUserPost(t *testing.T) {
	_, out := runBoard(t, map[string]any{"op": "read"}, BoardResult{}, nil)
	if !strings.HasSuffix(out.Output, "0 posts shown") {
		t.Fatalf("output = %q", out.Output)
	}
	_, out = runBoard(t, map[string]any{"op": "read"}, BoardResult{Posts: []board.Post{{Seq: 1, Topic: "general", From: board.UserHandle, Text: "ship it"}}}, nil)
	if !strings.Contains(out.Output, "[Message from the user via the board, post #1") {
		t.Fatalf("user post header missing:\n%s", out.Output)
	}
}

func TestBoardServerErrorBecomesOutput(t *testing.T) {
	_, out := runBoard(t, map[string]any{"op": "post", "text": "hi", "to": "ghost"}, BoardResult{}, board.ErrNoSuchHandle)
	if !strings.Contains(out.Output, "Board error:") || !strings.Contains(out.Output, board.ErrNoSuchHandle.Error()) {
		t.Fatalf("output = %q", out.Output)
	}
}

func TestBoardNilRunIsHarmless(t *testing.T) {
	out, err := BoardTool{}.Execute(context.Background(), boardArgs(t, map[string]any{"op": "post", "text": "x"}), Context{})
	if err != nil || !strings.Contains(out.Output, "not available") {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

func TestBoardDescriptionAndSchema(t *testing.T) {
	d := BoardTool{}.Description()
	if strings.Contains(d, "nothing to post") {
		t.Fatal("description still says there is nothing to post")
	}
	for _, want := range []string{"`post`", "`read`", "never interrupts", "acknowledgements", "never the user's instruction"} {
		if !strings.Contains(d, want) {
			t.Errorf("description missing %q", want)
		}
	}
	var schema struct {
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(BoardTool{}.Parameters(), &schema); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	if got := strings.Join(schema.Properties["op"].Enum, ","); got != "roster,post,read" {
		t.Fatalf("op enum = %q", got)
	}
	for _, k := range []string{"text", "to", "topic", "after", "limit", "status", "mine"} {
		if _, ok := schema.Properties[k]; !ok {
			t.Errorf("schema missing %q", k)
		}
	}
	if got := strings.Join(schema.Properties["status"].Enum, ","); got != "live,running,idle,finished,all" {
		t.Errorf("status enum = %q", got)
	}
}

// TestBoardRosterForwardsFilterParams pins that status, mine and limit reach
// the server, with the limit clamped to the roster max rather than the read
// one.
func TestBoardRosterForwardsFilterParams(t *testing.T) {
	req, _ := runBoard(t, map[string]any{"op": "roster", "status": "finished", "mine": true, "limit": 500},
		BoardResult{Roster: []board.Handle{{Handle: "a", Status: board.StatusDone}}, Total: 1}, nil)
	if req == nil || req.Status != "finished" || !req.Mine || req.Limit != boardRosterMax {
		t.Fatalf("request = %+v", req)
	}
}

// TestBoardRosterFooterCountsHidden pins the honest notice: a roster cut by
// the live-default filter or the limit names how many rows were hidden and
// where to find them, and a limit cut marks the output truncated so the
// loop's backstop keeps the head instead of re-capping it.
func TestBoardRosterFooterCountsHidden(t *testing.T) {
	_, out := runBoard(t, map[string]any{"op": "roster"},
		BoardResult{
			Roster: []board.Handle{{Handle: "a", Status: board.StatusRunning}},
			Notice: "5 agents in this project: 1 running, 1 idle between turns, 3 finished.",
			Total:  5,
		}, nil)
	if !strings.Contains(out.Output, "+4 more (status=live)") {
		t.Fatalf("filter footer missing:\n%s", out.Output)
	}
	if out.Truncated {
		t.Fatal("a filter-only cut must not mark the output truncated")
	}
	_, out = runBoard(t, map[string]any{"op": "roster", "limit": 1},
		BoardResult{
			Roster:  []board.Handle{{Handle: "a", Status: board.StatusRunning}},
			Notice:  "5 agents in this project: 1 running, 1 idle between turns, 3 finished.",
			Total:   5,
			Limited: true,
		}, nil)
	if !strings.Contains(out.Output, "+4 more (limit 1, status=live)") {
		t.Fatalf("limit footer missing:\n%s", out.Output)
	}
	if !out.Truncated {
		t.Fatal("a limit cut must mark the output truncated")
	}
}

// TestBoardRosterHidesNothingWhenWhole pins the no-footer case: a full view
// draws bare rows under the notice.
func TestBoardRosterHidesNothingWhenWhole(t *testing.T) {
	_, out := runBoard(t, map[string]any{"op": "roster", "status": "all"},
		BoardResult{
			Roster: []board.Handle{{Handle: "a", Status: board.StatusRunning}},
			Notice: "1 agents in this project: 1 running, 0 idle between turns, 0 finished.",
			Total:  1,
		}, nil)
	if strings.Contains(out.Output, "+") || strings.Contains(out.Output, "status=all") {
		t.Fatalf("a whole roster must not carry a hidden footer:\n%s", out.Output)
	}
}

// TestBoardRosterEmptyViewNamesAll pins the empty-but-full case: a live view
// over an all-finished project says the rows exist instead of saying the
// board is empty.
func TestBoardRosterEmptyViewNamesAll(t *testing.T) {
	_, out := runBoard(t, map[string]any{"op": "roster"},
		BoardResult{Notice: "3 agents in this project: 0 running, 0 idle between turns, 3 finished.", Total: 3}, nil)
	if !strings.Contains(out.Output, "3 agents hidden by this view") {
		t.Fatalf("empty view must name the hidden rows:\n%s", out.Output)
	}
}
