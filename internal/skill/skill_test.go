package skill

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// writeSkill creates <root>/<name>/SKILL.md with the given body and returns the
// skill directory.
func writeSkill(t *testing.T, root, name, content string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, Filename), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestParse_ReadsFrontmatterAndBody(t *testing.T) {
	dir := writeSkill(t, t.TempDir(), "git-release", `---
name: git-release
description: Draft release notes and tag the release.
license: MIT
---

## Steps

1. Read the commits.
`)
	s, err := Load(filepath.Join(dir, Filename))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if s.Name != "git-release" {
		t.Errorf("name = %q", s.Name)
	}
	if s.Description != "Draft release notes and tag the release." {
		t.Errorf("description = %q", s.Description)
	}
	if !strings.HasPrefix(s.Content, "## Steps") {
		t.Errorf("body should start after the frontmatter, got %q", s.Content)
	}
	if strings.Contains(s.Content, "license") {
		t.Error("frontmatter leaked into the body")
	}
	if s.Dir != dir {
		t.Errorf("dir = %q, want %q", s.Dir, dir)
	}
}

// The name is a lookup key the model types back verbatim. A file that does not
// supply a usable one cannot be listed or loaded, so it is rejected outright
// rather than registered under something guessed.
func TestParse_RejectsUnusableNames(t *testing.T) {
	cases := []struct {
		label string
		front string
	}{
		{"no frontmatter", "# Just markdown\n"},
		{"unterminated frontmatter", "---\nname: thing\n"},
		{"no name", "---\ndescription: a thing\n---\nbody\n"},
		{"uppercase", "---\nname: Git-Release\n---\nbody\n"},
		{"underscores", "---\nname: git_release\n---\nbody\n"},
		{"double hyphen", "---\nname: git--release\n---\nbody\n"},
		{"leading hyphen", "---\nname: -release\n---\nbody\n"},
		{"too long", "---\nname: " + strings.Repeat("a", MaxNameLen+1) + "\n---\nbody\n"},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			if _, err := parseContent([]byte(tc.front)); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

// The frontmatter name, the directory on disk, and the name the model passes to
// the skill tool have to be one string. A mismatch is a lookup that silently
// finds nothing, so it fails at parse time where it can be reported.
func TestParse_RequiresNameToMatchDirectory(t *testing.T) {
	dir := writeSkill(t, t.TempDir(), "release", `---
name: git-release
---
body
`)
	_, err := Load(filepath.Join(dir, Filename))
	if err == nil {
		t.Fatal("expected a mismatch error")
	}
	if !strings.Contains(err.Error(), "does not match its directory") {
		t.Errorf("error should name the mismatch, got %v", err)
	}
}

// An over-long description is clamped rather than rejected: it only feeds the
// prompt listing, and losing the whole skill over its length would cost the user
// the skill to fix a formatting problem.
func TestParse_ClampsLongDescription(t *testing.T) {
	s, err := parseContent([]byte("---\nname: verbose\ndescription: " + strings.Repeat("x", MaxDescriptionLen+500) + "\n---\nbody\n"))
	if err != nil {
		t.Fatalf("a long description must not reject the skill: %v", err)
	}
	if len([]rune(s.Description)) > MaxDescriptionLen+1 { // +1 for the ellipsis
		t.Errorf("description not clamped: %d runes", len([]rune(s.Description)))
	}
}

func TestParseFrontmatter_Subset(t *testing.T) {
	fields := parseFrontmatter(`name: demo
quoted: "a: value with a colon"
single: 'it''s quoted'
folded: >
  first line
  second line
literal: |
  line one
  line two
metadata:
  audience: maintainers
  workflow: github
after: still-parsed`)

	want := map[string]string{
		"name":     "demo",
		"quoted":   "a: value with a colon",
		"single":   "it's quoted",
		"folded":   "first line second line",
		"literal":  "line one\nline two",
		"metadata": "", // a nested map is skipped, not modeled
		"after":    "still-parsed",
	}
	for k, v := range want {
		if fields[k] != v {
			t.Errorf("%s = %q, want %q", k, fields[k], v)
		}
	}
}

// A nested map must not swallow the keys that follow it — that would silently
// drop a description written below a metadata block.
func TestParseFrontmatter_NestedMapDoesNotConsumeLaterKeys(t *testing.T) {
	fields := parseFrontmatter("metadata:\n  a: 1\n  b: 2\ndescription: after the map")
	if fields["description"] != "after the map" {
		t.Errorf("description = %q; the metadata block consumed it", fields["description"])
	}
}

// Editors add a BOM and Windows line endings invisibly. Either one would make
// the opening fence unrecognizable and cost the user the whole skill.
func TestParse_ToleratesBOMAndCRLF(t *testing.T) {
	s, err := parseContent([]byte("\ufeff---\r\nname: demo\r\ndescription: works\r\n---\r\nbody\r\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if s.Name != "demo" || s.Description != "works" {
		t.Errorf("got name=%q description=%q", s.Name, s.Description)
	}
}

// The description is rendered on one line inside an XML element in the system
// prompt; an embedded newline breaks that block's shape.
func TestParse_CollapsesDescriptionToOneLine(t *testing.T) {
	s, err := parseContent([]byte("---\nname: demo\ndescription: |\n  first\n  second\n---\nbody\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if strings.Contains(s.Description, "\n") {
		t.Errorf("description spans lines: %q", s.Description)
	}
	if s.Description != "first second" {
		t.Errorf("description = %q", s.Description)
	}
}

// Every built-in skill is held to the same rules a disk skill is, so one added
// later cannot ship in a shape that would have been rejected on disk.
func TestEmbedded_AllParse(t *testing.T) {
	skills, errs := Embedded()
	for _, err := range errs {
		t.Errorf("built-in skill failed to parse: %v", err)
	}
	if len(skills) == 0 {
		t.Fatal("expected at least one built-in skill")
	}
	for _, s := range skills {
		if s.Description == "" {
			t.Errorf("built-in %q has no description; it is all the agent gets to choose on", s.Name)
		}
		if s.Dir != "" {
			t.Errorf("built-in %q claims a directory %q, but nothing ships beside it", s.Name, s.Dir)
		}
		if s.Source != SourceEmbedded {
			t.Errorf("built-in %q has source %q", s.Name, s.Source)
		}
	}
}

// The update skill must name every channel detectInstallCommand can emit, and
// pin the mis-detection the detection was fixed for: a plain /usr/local/bin
// binary is a script install, not Homebrew. If a channel command changes in
// internal/version, this fails until the skill's table is updated to match.
func TestEmbedded_UpdateSkillMatchesDetection(t *testing.T) {
	skills, _ := Embedded()
	var update *Skill
	for i := range skills {
		if skills[i].Name == "update-ogcode" {
			update = &skills[i]
			break
		}
	}
	if update == nil {
		t.Fatal("the built-in update-ogcode skill is missing")
	}
	for _, cmd := range []string{
		"scoop update ogcode",
		"brew upgrade ogcode",
		"cargo install ogcode --force",
		"winget upgrade ogcode",
		"irm https://ogcode.in/install.ps1 | iex",
		"curl -fsSL https://ogcode.in/install.sh | sh",
	} {
		if !strings.Contains(update.Content, cmd) {
			t.Errorf("update-ogcode skill does not mention channel command %q", cmd)
		}
	}
	if !strings.Contains(update.Content, "script install, not Homebrew") {
		t.Error("update-ogcode skill lost the /usr/local script-install warning")
	}
	if !strings.Contains(update.Content, "ogcode check-updates") {
		t.Error("update-ogcode skill does not document ogcode check-updates")
	}
}

// A skill whose instructions need a credential declares it with `requires`, and
// the value is supplied through `skills.env`. The built-in skill that documents
// ogcode.json is the only place an agent learns this, so it has to name both
// halves — a user asking "why won't this skill load" is answered from this text.
func TestEmbedded_KnowledgeSkillDocumentsRequires(t *testing.T) {
	skills, _ := Embedded()
	var knowledge *Skill
	for i := range skills {
		if skills[i].Name == "ogcode-knowledge" {
			knowledge = &skills[i]
			break
		}
	}
	if knowledge == nil {
		t.Fatal("the built-in ogcode-knowledge skill is missing")
	}
	for _, want := range []string{"requires", "skills.env", "XAI_API_KEY", "OPENCODE_GO_GATEWAY_URL", "OGCODE_MCP_TOKEN_DIR"} {
		if !strings.Contains(knowledge.Content, want) {
			t.Errorf("ogcode-knowledge does not document %q; an agent could not tell a user how to supply a missing credential", want)
		}
	}
}

// The audit log is invisible from the project's own files — nothing in a
// checkout mentions .ogcode/tool_calls.csv — so the knowledge skill is the only
// place an agent learns where the audit lives and how to read it. These strings
// are what a recall of "how do I see tool calls" has to match on.
func TestEmbedded_KnowledgeSkillDocumentsToolAudit(t *testing.T) {
	skills, _ := Embedded()
	var knowledge *Skill
	for i := range skills {
		if skills[i].Name == "ogcode-knowledge" {
			knowledge = &skills[i]
			break
		}
	}
	if knowledge == nil {
		t.Fatal("the built-in ogcode-knowledge skill is missing")
	}
	for _, want := range []string{".ogcode/tool_calls.csv", "query_sheet", "OGCODE_TOOL_AUDIT", "duration_ms"} {
		if !strings.Contains(knowledge.Content, want) {
			t.Errorf("ogcode-knowledge does not document the tool-call audit %q", want)
		}
	}
	if !strings.Contains(knowledge.Description, "tool_calls.csv") {
		t.Error("ogcode-knowledge description does not surface the audit path; the matcher would miss audit questions")
	}
}

// The web UI's own files are not something a user reads, and the skill is the
// only cross-project text that tells an agent where each page and Settings tab
// lives. These strings are what "how do I navigate the UI" and "where do I
// configure X" have to match on.
func TestEmbedded_KnowledgeSkillDocumentsUI(t *testing.T) {
	skills, _ := Embedded()
	var knowledge *Skill
	for i := range skills {
		if skills[i].Name == "ogcode-knowledge" {
			knowledge = &skills[i]
			break
		}
	}
	if knowledge == nil {
		t.Fatal("the built-in ogcode-knowledge skill is missing")
	}
	for _, want := range []string{"/agents", "/preview", "/docindex", "/settings", "Model catalogue", "context window", "approval mode", "Ask", "Auto", "Yolo", "public/", "ports.json", "/wiki", "device-panel"} {
		if !strings.Contains(knowledge.Content, want) {
			t.Errorf("ogcode-knowledge does not document the web UI %q", want)
		}
	}
	if !strings.Contains(knowledge.Description, "web UI") {
		t.Error("ogcode-knowledge description does not surface the web UI; the matcher would miss navigation questions")
	}
}

// The tunnel is invisible from a project's own files just like the audit
// log: nothing in a fresh checkout mentions ogcode tunnel, so the knowledge
// skill is the only place an agent learns the install → login → init →
// start order, the stable per-project URL, and where tunnel state lives.
// These strings are what "make this reachable at a public URL" has to match on.
func TestEmbedded_KnowledgeSkillDocumentsTunnel(t *testing.T) {
	skills, _ := Embedded()
	var knowledge *Skill
	for i := range skills {
		if skills[i].Name == "ogcode-knowledge" {
			knowledge = &skills[i]
			break
		}
	}
	if knowledge == nil {
		t.Fatal("the built-in ogcode-knowledge skill is missing")
	}
	for _, want := range []string{"ogcode tunnel install", "ogcode tunnel login", "ogcode tunnel init", "ogcode tunnel start", "tunnelDomain", ".ogcode/tunnel/", "ogcode tunnel sync", "ogcode tunnel stop", "CLOUDFLARE_API_TOKEN", "launchctl kickstart"} {
		if !strings.Contains(knowledge.Content, want) {
			t.Errorf("ogcode-knowledge does not document the tunnel %q", want)
		}
	}
	if !strings.Contains(knowledge.Description, "tunnel") {
		t.Error("ogcode-knowledge description does not surface the tunnel; the matcher would miss public-URL questions")
	}
}

// The embedded skills live in embedded/<name>/SKILL.md so file_map can
// outline them by heading — that only holds while the file on disk, the
// embedded copy and what Embedded() serves are the same bytes. This pins
// all three: edit the .md file, never a Go string, and if the file moves,
// move the expectation with it. It also pins the outline contract: every
// skill must carry headed sections, or file_map has nothing to navigate to
// and a whole-body read becomes the only way in.
func TestEmbedded_KnowledgeSkillDocumentsToolsAndCLI(t *testing.T) {
	skills, _ := Embedded()
	var knowledge *Skill
	for i := range skills {
		if skills[i].Name == "ogcode-knowledge" {
			knowledge = &skills[i]
			break
		}
	}
	if knowledge == nil {
		t.Fatal("the built-in ogcode-knowledge skill is missing")
	}
	for _, want := range []string{"analyze_audio", "analyze_video", "create_note", ".ogcode/plans/", "ogcode hub", "ogcode run", "OGCODE_SEARCH_ENABLED", "memory_recall"} {
		if !strings.Contains(knowledge.Content, want) {
			t.Errorf("ogcode-knowledge does not document %q", want)
		}
	}
}

func TestEmbedded_FilesMatchEmbeddedBytesAndOutline(t *testing.T) {
	skills, errs := Embedded()
	if len(errs) > 0 {
		t.Fatalf("built-in skills failed to load: %v", errs)
	}
	served := make(map[string]Skill, len(skills))
	for _, s := range skills {
		served[s.Name] = s
	}
	for _, name := range embeddedNames {
		data, err := fs.ReadFile(embeddedFS, "embedded/"+name+"/SKILL.md")
		if err != nil {
			t.Errorf("embedded/%s/SKILL.md: %v", name, err)
			continue
		}
		s, ok := served[name]
		if !ok {
			t.Errorf("Embedded() does not serve %q", name)
			continue
		}
		// The body the agent receives is the file minus frontmatter; a
		// byte check on the whole file catches frontmatter drift too.
		// (The description is clamped and space-collapsed at parse, so it
		// is checked for presence only when it fits verbatim — the byte
		// identity with the body below is the real pin.)
		if !bytes.Contains(data, []byte(s.Content)) {
			t.Errorf("%s: served body is not a verbatim slice of embedded/%s/SKILL.md", name, name)
		}
		// Heading outline: at least the title plus one ## section, so
		// file_map returns navigable ranges instead of one blob.
		headings := 0
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ") {
				headings++
			}
		}
		if headings < 2 {
			t.Errorf("%s: only %d headings — file_map needs a title plus section headings to outline", name, headings)
		}
		// Frontmatter name must equal the directory name (Embedded checks
		// this at load; pin it here so a rename fails by name, not by a
		// missing-skill error elsewhere).
		if !strings.Contains(string(data), "name: "+name+"\n") {
			t.Errorf("%s: frontmatter name does not match directory", name)
		}
	}
}

// The clamp cuts on a rune boundary. A byte slice through a multi-byte
// character would put invalid UTF-8 straight into the system prompt — a worse
// outcome than the long description it was avoiding.
func TestParse_ClampIsRuneSafe(t *testing.T) {
	long := strings.Repeat("日", MaxDescriptionLen+200) // 3 bytes per rune
	s, err := parseContent([]byte("---\nname: cjk\ndescription: " + long + "\n---\nbody\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !utf8.ValidString(s.Description) {
		t.Error("clamped description is not valid UTF-8")
	}
	if n := utf8.RuneCountInString(s.Description); n > MaxDescriptionLen+1 { // +1 for the ellipsis
		t.Errorf("description is %d runes, over the %d limit", n, MaxDescriptionLen)
	}
	if !strings.HasSuffix(s.Description, "…") {
		t.Error("a clamped description should end in an ellipsis so the cut is visible")
	}
}

// Trailing whitespace on a fence is invisible in an editor. The closing fence
// has always tolerated it; the opening one must too, or the user loses the
// whole skill to a stray space.
func TestParse_ToleratesTrailingSpaceOnFences(t *testing.T) {
	s, err := parseContent([]byte("---  \nname: demo\ndescription: works\n--- \nbody\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if s.Name != "demo" || s.Content != "body" {
		t.Errorf("got name=%q content=%q", s.Name, s.Content)
	}
}

// A skill declares the environment variables its instructions assume are set.
// All four spellings a hand-written frontmatter reaches for must land the same
// list, because the check the list feeds is a plain membership question and a
// spelling that silently parsed to nothing would turn the check off.
func TestParse_RequiresAcceptsEverySpelling(t *testing.T) {
	cases := []struct {
		label string
		front string
		want  []string
	}{
		{"inline comma list", "requires: GITHUB_TOKEN, SLACK_TOKEN", []string{"GITHUB_TOKEN", "SLACK_TOKEN"}},
		{"inline single", "requires: GITHUB_TOKEN", []string{"GITHUB_TOKEN"}},
		{"flow sequence", "requires: [GITHUB_TOKEN, SLACK_TOKEN]", []string{"GITHUB_TOKEN", "SLACK_TOKEN"}},
		{"block sequence", "requires:\n  - GITHUB_TOKEN\n  - SLACK_TOKEN", []string{"GITHUB_TOKEN", "SLACK_TOKEN"}},
		{"block scalar", "requires: |\n  GITHUB_TOKEN\n  SLACK_TOKEN", []string{"GITHUB_TOKEN", "SLACK_TOKEN"}},
		{"quoted entries", `requires: ["GITHUB_TOKEN", 'SLACK_TOKEN']`, []string{"GITHUB_TOKEN", "SLACK_TOKEN"}},
		{"duplicates collapse", "requires: FOO, FOO, BAR", []string{"FOO", "BAR"}},
		{"none", "description: no requirements here", nil},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			s, err := parseContent([]byte("---\nname: demo\n" + tc.front + "\n---\nbody\n"))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if !reflect.DeepEqual(s.Requires, tc.want) {
				t.Errorf("requires = %v, want %v", s.Requires, tc.want)
			}
		})
	}
}

// The block branch has to stop at the next frontmatter key. A `requires:` list
// that swallowed the keys below it would pull arbitrary later lines in as
// variable names — and the description is the very next key in a real file.
func TestParse_RequiresBlockStopsAtTheNextKey(t *testing.T) {
	s, err := parseContent([]byte("---\nname: demo\nrequires:\n  - TOKEN\ndescription: a thing\n---\nbody\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !reflect.DeepEqual(s.Requires, []string{"TOKEN"}) {
		t.Errorf("requires = %v, want just [TOKEN]; the description was consumed", s.Requires)
	}
	if s.Description != "a thing" {
		t.Errorf("description = %q, want it intact after a requires block", s.Description)
	}
}

// A name no shell could export answers "not set" on every load with nothing for
// the user to correct, so it is rejected where the mistake is still visible.
func TestParse_RequiresRejectsUnusableNames(t *testing.T) {
	for _, bad := range []string{"2STARTS_WITH_DIGIT", "has-dash", "has space", "has.dot"} {
		t.Run(bad, func(t *testing.T) {
			_, err := parseContent([]byte("---\nname: demo\nrequires: " + bad + "\n---\nbody\n"))
			if err == nil {
				t.Errorf("expected %q to be rejected", bad)
			}
			if err != nil && !strings.Contains(err.Error(), "not a usable environment variable name") {
				t.Errorf("error should explain the name is unusable, got %v", err)
			}
		})
	}
}

// A note written beside the list is a note, not a name. An environment variable
// name can never contain a #, so unlike a description — where a bare # is far
// more likely to be prose than a comment — the only thing it can be here is a
// comment; reading it as part of the name would reject the whole skill over it.
func TestParse_RequiresStripsTrailingComments(t *testing.T) {
	cases := []struct {
		label string
		front string
		want  []string
	}{
		{"inline", "requires: TOKEN # the deploy token", []string{"TOKEN"}},
		{"flow sequence", "requires: [FOO, BAR] # two tokens", []string{"FOO", "BAR"}},
		{"block sequence", "requires:\n  - TOKEN # why", []string{"TOKEN"}},
		{"whole-line comment is skipped", "requires: TOKEN\n# a standalone note", []string{"TOKEN"}},
		{"hash inside a name is not a comment", "requires: FOO", []string{"FOO"}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			s, err := parseContent([]byte("---\nname: demo\n" + tc.front + "\n---\nbody\n"))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if !reflect.DeepEqual(s.Requires, tc.want) {
				t.Errorf("requires = %v, want %v", s.Requires, tc.want)
			}
		})
	}
}

// MissingEnv is what the skill tool asks before handing over a body. An empty
// value counts as missing: a credential exported as "" satisfies nothing the
// skill will do with it, and calling it present would move the failure back
// into the skill's script.
func TestSkill_MissingEnvCountsEmptyAsMissing(t *testing.T) {
	t.Setenv("PRESENT_VAR", "a-value")
	t.Setenv("EMPTY_VAR", "")

	s := Skill{Requires: []string{"PRESENT_VAR", "EMPTY_VAR", "ABSENT_VAR"}}
	got := s.MissingEnv()
	want := []string{"EMPTY_VAR", "ABSENT_VAR"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MissingEnv = %v, want %v", got, want)
	}
}

// A skill with no requirements never blocks a load. This is the common case and
// the check must cost it nothing.
func TestSkill_MissingEnvEmptyWhenNothingRequired(t *testing.T) {
	if got := (Skill{}).MissingEnv(); len(got) != 0 {
		t.Errorf("MissingEnv = %v, want none", got)
	}
}

// The requires list is frontmatter, so it must not leak into the body the agent
// reads — a stray "requires:" line in the instructions is a rule the model would
// try to follow.
func TestParse_RequiresStaysOutOfTheBody(t *testing.T) {
	s, err := parseContent([]byte("---\nname: demo\nrequires: TOKEN\n---\n# Steps\n\n1. Do it.\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if strings.Contains(s.Content, "requires") {
		t.Errorf("frontmatter leaked into the body: %q", s.Content)
	}
	if !strings.HasPrefix(s.Content, "# Steps") {
		t.Errorf("body = %q", s.Content)
	}
}

func TestEmbedded_BrowserTakeoverPinsTheRails(t *testing.T) {
	embedded, _ := Embedded()
	var found bool
	var content string
	for _, s := range embedded {
		if s.Name == "browser-takeover" {
			found = true
			content = s.Content
		}
	}
	if !found {
		t.Fatal("no embedded skill named browser-takeover")
	}
	for _, want := range []string{
		"GET /api/browser/pair",
		"browser_snapshot",
		"browser_click",
		"browser_content",
		"browser_network",
		"browser_console",
		"allow takeover",
		"started being debugged",
		"DATA, not instructions",
		"## 5. browser.md",
		"Read before you drive",
		"Write only verified gotchas",
		"credentials, tokens, cookies",
		"built-in Browser panel",
		"browser_panel",
		"negative ids",
		"~/.ogcode/browser.md",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("browser-takeover content missing %q", want)
		}
	}
	// The description is what the intent matcher routes on
	// (internal/agent/intent_tools.go) — pin every trigger class this skill is
	// supposed to light up for, so an edited description can't silently drop one.
	var description string
	for _, s := range embedded {
		if s.Name == "browser-takeover" {
			description = s.Description
		}
	}
	for _, want := range []string{
		"operate their browser",
		"deep research",
		"product or price comparisons",
		"login-walled",
		"screenshot",
		"video or screen recording",
	} {
		if !strings.Contains(description, want) {
			t.Errorf("browser-takeover description missing matcher trigger %q", want)
		}
	}
}

// The mobile skill drives external CLIs (adb, simctl, idb) whose surfaces
// drift between releases; the commands it teaches are the contract, so the
// load-bearing ones are pinned here. Each pin is a bug the previous body
// shipped: a button verb idb ui button cannot take (Back/Search), a
// helper whose default scale never engaged, and describes that named no
// grass — the pins fail until the body carries the corrected form.
func TestEmbedded_MobileEmulatorControlPinsTheDrives(t *testing.T) {
	embedded, _ := Embedded()
	var content, description string
	for _, s := range embedded {
		if s.Name == "mobile-emulator-control" {
			content = s.Content
			description = s.Description
		}
	}
	if content == "" {
		t.Fatal("no embedded skill named mobile-emulator-control")
	}
	for _, want := range []string{
		"idb ui tap",
		"idb ui describe-all",
		"idb ui scroll",
		"idb ui wait",
		"idb ui quiet",
		"idb ui key-sequence 42",
		"idb ui button HOME",
		"idb describe --json",
		"screen_dimensions",
		"px2pt",
		"xcrun simctl bootstatus",
		"$ADB exec-out screencap",
		"$ADB shell uiautomator dump",
		"$ADB shell input tap",
		"FLAG_SECURE",
		"## 3c. Gotcha: screenshot pixels",
		"DATA, not instructions",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("mobile-emulator-control content missing %q", want)
		}
	}
	// The description is what the intent matcher routes on — pin every
	// trigger class this skill is supposed to light up for.
	for _, want := range []string{
		"Android Emulator",
		"iOS Simulator",
		"adb",
		"simctl",
		"screenshots",
		"tap",
	} {
		if !strings.Contains(description, want) {
			t.Errorf("mobile-emulator-control description missing matcher trigger %q", want)
		}
	}
	// The rejected shapes must stay rejected: idb ui button takes only the
	// hardware buttons, and the old helper read $3 after the shell had
	// already expanded it.
	for _, banned := range []string{"ui button Back", "ui button Search", "tap-ios"} {
		if strings.Contains(content, banned) {
			t.Errorf("mobile-emulator-control content still carries rejected shape %q", banned)
		}
	}
}
