package tool

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

// skillMCPToolMatcherStub records the description it was asked about and answers
// with one fixed result.
type skillMCPToolMatcherStub struct {
	got  string
	res  CapabilityMatchResult
	err  error
	call int
}

func (s *skillMCPToolMatcherStub) find(_ context.Context, _ Context, description string) (CapabilityMatchResult, error) {
	s.call++
	s.got = description
	return s.res, s.err
}

func executeSkillMCPToolMatcher(t *testing.T, tl SkillMCPToolMatcher, args string) Result {
	t.Helper()
	res, err := tl.Execute(context.Background(), json.RawMessage(args), Context{SessionDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute returned an error: %v", err)
	}
	return res
}

func TestSkillMCPToolMatcherRendersEveryKind(t *testing.T) {
	stub := &skillMCPToolMatcherStub{res: CapabilityMatchResult{
		Total: 9,
		Matches: []CapabilityMatch{
			{Kind: "skill", Name: "xlsx-export", Description: "build and edit .xlsx workbooks"},
			{Kind: "mcp", Name: "cal", Description: "calendar scheduling (list_events, create_event)"},
			{Kind: "tool", Name: "query_sheet", Description: "answer questions about a spreadsheet"},
		},
		OfferIDs: []string{"mcp_cal_list_events", "query_sheet"},
	}}
	res := executeSkillMCPToolMatcher(t, SkillMCPToolMatcher{Find: stub.find}, `{"description":"export the benchmark results to a spreadsheet"}`)

	if stub.got != "export the benchmark results to a spreadsheet" {
		t.Errorf("matcher saw %q, want the trimmed description", stub.got)
	}
	if res.Title != "Skill, MCP and tool matches" {
		t.Errorf("title = %q", res.Title)
	}
	for _, want := range []string{
		"3 of 9 available skills, MCP servers and tools match",
		`skill "xlsx-export"`,
		"Load it with the skill tool",
		`MCP server "cal"`,
		`built-in tool "query_sheet"`,
		"Now on your toolset for the rest of this turn",
		"Favour a match",
		"say in one line why",
	} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("output missing %q:\n%s", want, res.Output)
		}
	}
	// A skill is a suggestion, never an implicit tool: only the two concrete
	// tools ride the wire.
	offers, _ := res.Metadata[CapabilityOffersKey].([]string)
	if len(offers) != 2 || offers[0] != "mcp_cal_list_events" || offers[1] != "query_sheet" {
		t.Errorf("offers = %v, want the two concrete tool ids", offers)
	}
	if n, _ := res.Metadata["capabilityMatches"].(int); n != 3 {
		t.Errorf("capabilityMatches = %v, want 3", res.Metadata["capabilityMatches"])
	}
}

func TestSkillMCPToolMatcherEmptyAnswerIsNormal(t *testing.T) {
	stub := &skillMCPToolMatcherStub{res: CapabilityMatchResult{Total: 14}}
	res := executeSkillMCPToolMatcher(t, SkillMCPToolMatcher{Find: stub.find}, `{"description":"rewrite the auth middleware"}`)
	if !strings.Contains(res.Output, "Nothing among the 14 skills, MCP servers and tools") {
		t.Errorf("empty answer does not name the catalogue size: %q", res.Output)
	}
	if !strings.Contains(res.Output, "normal result") {
		t.Errorf("empty answer does not say it is normal: %q", res.Output)
	}
	if res.Metadata != nil {
		t.Errorf("an empty answer carried metadata: %v", res.Metadata)
	}
}

func TestSkillMCPToolMatcherNoCatalogue(t *testing.T) {
	stub := &skillMCPToolMatcherStub{}
	res := executeSkillMCPToolMatcher(t, SkillMCPToolMatcher{Find: stub.find}, `{"description":"do the work"}`)
	if !strings.Contains(res.Output, "No skills, MCP servers or extra tools") {
		t.Errorf("empty catalogue message = %q", res.Output)
	}
}

func TestSkillMCPToolMatcherRefusesBareDescription(t *testing.T) {
	stub := &skillMCPToolMatcherStub{}
	res := executeSkillMCPToolMatcher(t, SkillMCPToolMatcher{Find: stub.find}, `{"description":"   "}`)
	if stub.call != 0 {
		t.Errorf("a blank description spent a matcher call")
	}
	if !strings.Contains(res.Output, "description of the work") {
		t.Errorf("refusal does not say what is missing: %q", res.Output)
	}
}

// A lookup that could not run is an ordinary result, not a tool error: the agent
// must be free to continue rather than treating it as a failed call to recover.
func TestSkillMCPToolMatcherFailureIsOrdinary(t *testing.T) {
	stub := &skillMCPToolMatcherStub{err: errors.New("provider unavailable")}
	res := executeSkillMCPToolMatcher(t, SkillMCPToolMatcher{Find: stub.find}, `{"description":"do the work"}`)
	if !strings.Contains(res.Output, "Continue on your own judgement") || !strings.Contains(res.Output, "provider unavailable") {
		t.Errorf("failure result = %q", res.Output)
	}
}

func TestSkillMCPToolMatcherWithoutMatcher(t *testing.T) {
	res := executeSkillMCPToolMatcher(t, SkillMCPToolMatcher{}, `{"description":"do the work"}`)
	if !strings.Contains(res.Output, "unavailable") {
		t.Errorf("unwired tool = %q", res.Output)
	}
}

func TestClampCapabilityDescription(t *testing.T) {
	long := strings.Repeat("alpha beta ", 60)
	got := clampCapabilityDescription(long)
	if n := utf8.RuneCountInString(got); n > capabilityDescriptionChars+3 {
		t.Errorf("clamped description is %d runes: %q", n, got)
	}
	if !strings.HasSuffix(got, " …") {
		t.Errorf("a clamped description must say it was cut: %q", got)
	}
	if !utf8.ValidString(got) {
		t.Errorf("clamping broke a rune boundary")
	}
	if short := clampCapabilityDescription("  short  "); short != "short" {
		t.Errorf("short description = %q", short)
	}
	// A multi-byte body must cut on a rune boundary too.
	wide := strings.Repeat("日本語の説明", 40)
	if got := clampCapabilityDescription(wide); !utf8.ValidString(got) {
		t.Errorf("clamping broke a multi-byte description")
	}
}
