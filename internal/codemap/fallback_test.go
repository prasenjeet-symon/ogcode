package codemap

import (
	"fmt"
	"strings"
	"testing"
)

// The heuristic scanner numbers lines as read does: a file ending in a newline
// has no extra empty line after it, so the last entry ends on the last line.
func TestFallbackLastRangeEndsAtLastLine(t *testing.T) {
	for name, src := range map[string]string{
		"run.sh":   "#!/bin/sh\nfoo() {\n  echo hi\n}\nbar() {\n  echo bye\n}\n",
		"guide.md": "# Guide\n\nintro\n\n## Install\n\nsteps\n",
	} {
		fm, err := Outline(write(t, name, src))
		if err != nil {
			t.Fatal(err)
		}
		last := fm.Symbols[len(fm.Symbols)-1]
		if last.EndLine != fm.TotalLines {
			t.Errorf("%s: last entry ends at %d, the file has %d lines", name, last.EndLine, fm.TotalLines)
		}
	}
}

// A ~~~ fence is a code block like a ``` one, and a closing run of #s must be
// set off by a space — "# Using C#" is about C#.
func TestMarkdownTildeFenceAndClosingHashes(t *testing.T) {
	src := "# Using C#\n\n~~~sh\n# not a heading\n~~~\n\n````\n```\n# still code\n````\n\n## Real ##\n"
	fm, err := Outline(write(t, "notes.md", src))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(fm), "|"); got != "Using C#|Real" {
		t.Errorf("headings = %q, want %q", got, "Using C#|Real")
	}
}

// YAML front matter is not part of the document, and its comments start with #.
func TestMarkdownSkipsFrontMatter(t *testing.T) {
	fm, err := Outline(write(t, "post.md", "---\ntitle: Post\n# a yaml comment\n---\n\n# Title\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(fm), "|"); got != "Title" {
		t.Errorf("headings = %q, want %q", got, "Title")
	}
}

// Setext headings underline their text: === is level 1, --- level 2, and
// the range starts at the text line, not the underline.
func TestMarkdownSetextHeadings(t *testing.T) {
	fm, err := Outline(write(t, "doc.md", "Title\n=====\n\nbody\n\nSub\n---\n\nmore\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(fm), "|"); got != "Title|Sub" {
		t.Fatalf("headings = %q, want %q", got, "Title|Sub")
	}
	if fm.Symbols[0].Kind != "h1" || fm.Symbols[1].Kind != "h2" {
		t.Errorf("kinds = %q/%q, want h1/h2", fm.Symbols[0].Kind, fm.Symbols[1].Kind)
	}
	if fm.Symbols[1].Depth != 1 {
		t.Errorf("setext h2 depth = %d, want 1", fm.Symbols[1].Depth)
	}
	if fm.Symbols[1].StartLine != 6 {
		t.Errorf("setext h2 starts at %d, want its text line 6", fm.Symbols[1].StartLine)
	}
	if fm.Symbols[0].EndLine != 5 {
		t.Errorf("first heading ends at %d, want 5", fm.Symbols[0].EndLine)
	}
}

// The same ===/--- line is also a thematic break, a table delimiter, and
// the tail of a list item. Only paragraph text directly above the underline
// makes it a heading; a break after a blank line must not invent one.
func TestMarkdownSetextGuards(t *testing.T) {
	src := "# Top\n\npara\n\n---\n\nnext para\n---\n\n| a | b |\n| --- | --- |\n\n- item one\n---\n"
	fm, err := Outline(write(t, "doc.md", src))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(fm), "|"); got != "Top|next para" {
		t.Fatalf("headings = %q, want %q (break, table and list must not become headings)", got, "Top|next para")
	}
	// The heading runs to the next heading — and the table and list lines
	// below it make none, so it runs to the end of the file.
	if s := fm.Symbols[1]; s.Kind != "h2" || s.StartLine != 7 || s.EndLine != 14 {
		t.Errorf("next para = kind %q lines %d-%d, want h2 7-14", s.Kind, s.StartLine, s.EndLine)
	}
}

// Text before the first heading belongs to no heading, so it gets an entry
// of its own — front matter excluded — and a heading-less file maps to that
// one whole-file entry instead of to nothing.
func TestMarkdownPreamble(t *testing.T) {
	fm, err := Outline(write(t, "doc.md", "Intro paragraph.\nSecond line.\n\n# Title\n\nbody\n\n## Part\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(fm), "|"); got != "(preamble)|Title|Part" {
		t.Fatalf("entries = %q, want preamble first", got)
	}
	pre := fm.Symbols[0]
	if pre.Kind != "preamble" || pre.StartLine != 1 || pre.EndLine != 3 {
		t.Errorf("preamble = kind %q lines %d-%d, want preamble 1-3", pre.Kind, pre.StartLine, pre.EndLine)
	}

	fm, err = Outline(write(t, "plain.md", "Just prose.\n\n- one\n- two\n\n| a |\n|---|\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(fm.Symbols) != 1 || fm.Symbols[0].Name != "(preamble)" {
		t.Fatalf("heading-less file mapped to %v, want one (preamble) entry", names(fm))
	}
	if fm.Symbols[0].EndLine != fm.TotalLines {
		t.Errorf("preamble ends at %d, file has %d lines", fm.Symbols[0].EndLine, fm.TotalLines)
	}

	fm, err = Outline(write(t, "blank.md", "\n\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(fm.Symbols) != 0 {
		t.Errorf("blank-only file mapped to %v, want nothing", names(fm))
	}
}

// Inline formatting is noise in a name meant for scanning: links keep their
// text, code spans their contents, paired emphasis markers go — but an
// unpaired `*` and a snake_case identifier's underscores survive.
func TestMarkdownInlineFormatting(t *testing.T) {
	src := "# Using `code` and **bold** [link](https://example.com) ![alt](img.png) *italic* _under_ ~~gone~~ snake_case and *.md files\n\nA **bold** `title`\n===\n"
	fm, err := Outline(write(t, "doc.md", src))
	if err != nil {
		t.Fatal(err)
	}
	want := "Using code and bold link alt italic under gone snake_case and *.md files"
	if got := names(fm); len(got) != 2 || got[0] != want {
		t.Errorf("cleaned heading = %v, want first %q", got, want)
	}
	if got := fm.Symbols[1].Name; got != "A bold title" {
		t.Errorf("setext heading cleaned to %q, want %q", got, "A bold title")
	}
}

// A long heading keeps its full name for matching but its Signature is
// capped like every other symbol's.
func TestMarkdownLongHeadingCapped(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("word ", 60))
	fm, err := Outline(write(t, "doc.md", "# "+long+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := fm.Symbols[0]
	if s.Name != long {
		t.Errorf("name was truncated to %d chars, want the full heading", len(s.Name))
	}
	if !strings.HasSuffix(s.Signature, "…") || len(s.Signature) >= len(s.Name) {
		t.Errorf("signature = %q (%d chars), want a capped ending in …", s.Signature, len(s.Signature))
	}
}

func TestMarkdownCRLFSetext(t *testing.T) {
	fm, err := Outline(write(t, "doc.md", "Title\r\n=====\r\n\r\nbody\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(fm), "|"); got != "Title" || fm.Symbols[0].Kind != "h1" {
		t.Errorf("headings = %q kind %q, want Title h1", got, fm.Symbols[0].Kind)
	}
}

// Beyond MaxSymbols the cap drops the deepest headings first, so h1/h2
// coverage survives to the end of the file instead of the map stopping
// partway down — the old depth-0-for-everything behaviour.
func TestMarkdownCapDropsDeepestFirst(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 150; i++ {
		fmt.Fprintf(&b, "# Section%d\n\n## Detail%d\n\n### Deep%d\n\n", i, i, i)
	}
	fm, err := Outline(write(t, "big.md", b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(fm.Symbols) != 300 || fm.Omitted != 150 || fm.StopLine != 0 {
		t.Fatalf("kept %d, omitted %d, stop %d; want 300 kept, 150 omitted, no stop", len(fm.Symbols), fm.Omitted, fm.StopLine)
	}
	find(t, fm, "Section149")
	find(t, fm, "Detail149")
	for _, s := range fm.Symbols {
		if s.Name == "Deep149" {
			t.Error("deepest heading kept; the cap should have dropped h3s first")
		}
		if s.Depth > 1 {
			t.Errorf("kept %q at depth %d, want at most 1", s.Name, s.Depth)
		}
	}
}

// Kotlin stacks modifiers ahead of `fun` and `class`, and names an extension
// function after its receiver.
func TestFallbackKotlin(t *testing.T) {
	src := "package demo\n\ndata class User(val id: Int)\n\nfun String.slug(): String = lowercase()\n\nclass Repo {\n    override suspend fun load(id: Int): User? = null\n    private fun helper() {}\n}\n\nobject Registry\n"
	fm, err := Outline(write(t, "Repo.kt", src))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"User", "slug", "Repo", "load", "helper", "Registry"} {
		find(t, fm, want)
	}
}
