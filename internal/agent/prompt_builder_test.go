package agent

import (
	"os/exec"
	"strings"
	"testing"
)

func TestMemoryMDPrompt_CanWrite(t *testing.T) {
	prompt := memoryMDPrompt(true, "/tmp/proj", nil)

	if !strings.Contains(prompt, "### How to maintain MEMORY.md") {
		t.Error("expected 'How to maintain' heading when canWriteFiles=true")
	}
	if !strings.Contains(prompt, "Use the edit tool for targeted updates") {
		t.Error("expected edit tool mention when canWriteFiles=true")
	}
	if !strings.Contains(prompt, "use write only") {
		t.Error("expected write-tool guidance when canWriteFiles=true")
	}
	if strings.Contains(prompt, "Do not modify MEMORY.md") {
		t.Error("did not expect the do-not-modify rule when canWriteFiles=true")
	}
}

func TestMemoryMDPrompt_ReadOnly(t *testing.T) {
	prompt := memoryMDPrompt(false, "/tmp/proj", nil)

	if !strings.Contains(prompt, "### How to use MEMORY.md") {
		t.Error("expected 'How to use' heading when canWriteFiles=false")
	}
	if strings.Contains(prompt, "Use the edit tool") {
		t.Error("did not expect edit tool mention when canWriteFiles=false")
	}
	if strings.Contains(prompt, "Use the write tool") {
		t.Error("did not expect write tool mention when canWriteFiles=false")
	}
	if !strings.Contains(prompt, "Do not modify MEMORY.md") {
		t.Error("expected the do-not-modify rule when canWriteFiles=false")
	}
}

func TestMemoryMDPrompt_CommonSections(t *testing.T) {
	// Both variants keep the durable content that survived the slim: what
	// MEMORY.md is, when to open it again, and how it relates to
	// AGENTS.md/AGENT.md.
	for _, canWrite := range []bool{true, false} {
		prompt := memoryMDPrompt(canWrite, "/tmp/proj", nil)
		for _, sub := range []string{
			"## MEMORY.md — Project Long-Term Memory",
			"Check it again whenever a task touches something it may already cover",
			"AGENT.md",
		} {
			if !strings.Contains(prompt, sub) {
				t.Errorf("expected %q in prompt (canWrite=%v)", sub, canWrite)
			}
		}
	}
}

func TestMemoryMDPromptListsDiscoveredPaths(t *testing.T) {
	dir := "/tmp/proj"
	prompt := memoryMDPrompt(true, dir, []string{dir + "/MEMORY.md"})
	for _, want := range []string{
		"Files found, outermost first — the closest file is the most specific:",
		"- `MEMORY.md`",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("MEMORY.md section missing %q", want)
		}
	}
	if strings.Contains(prompt, "No MEMORY.md was found") {
		t.Error("section claims MEMORY.md is absent when discovery found one")
	}
}

// MEMORY.md is a long-lived store, so what goes into it must have been seen to
// hold, with its source when that is not obvious; an unchecked inference is
// marked as such or left out. The update comes before the final answer, which
// reports on the task rather than on the bookkeeping.
func TestMemoryMDPrompt_RecordsOnlyVerifiedFacts(t *testing.T) {
	w := memoryMDPrompt(true, "/tmp/proj", nil)
	for _, want := range []string{
		"Write down only what you have seen hold",
		"the command or file that showed it",
		`marked "(unverified)" or left out`,
		"before your final answer",
	} {
		if !strings.Contains(w, want) {
			t.Errorf("writable MEMORY.md section missing %q", want)
		}
	}
	// A read-only agent writes nothing, so it is not told how to write.
	if r := memoryMDPrompt(false, "/tmp/proj", nil); strings.Contains(r, "(unverified)") {
		t.Error("read-only MEMORY.md section carries the writing rule")
	}
}

// The MEMORY.md section is what decides which file a piece of knowledge goes
// into. Without the split it names, procedures keep accumulating in MEMORY.md
// while HOWTO.md stays empty.
func TestMemoryMDPromptNamesTheHowToSplit(t *testing.T) {
	for _, canWrite := range []bool{true, false} {
		if p := memoryMDPrompt(canWrite, "/tmp/proj", nil); !strings.Contains(p, "Ordered procedures belong in `HOWTO.md`") {
			t.Errorf("MEMORY.md section does not send procedures to HOWTO.md (canWrite=%v)", canWrite)
		}
	}
}

// MEMORY.md holds facts a future session needs before acting — never a
// narrative of what one session did. The shapes named
// are the whole list: an entry that fits none of them does not belong.
func TestMemoryMDPromptSavesFactsNotSessionNarratives(t *testing.T) {
	for _, canWrite := range []bool{true, false} {
		p := memoryMDPrompt(canWrite, "/tmp/proj", nil)
		for _, want := range []string{
			"MEMORY.md is not a log",
			"only what a future session must know before acting",
			"a gotcha with its fix",
			"an invariant and the file or test that pins it",
			"a canonical value (path, env var, version, exact command)",
			"a decision and why",
			"History is not memory",
			"would a future session act differently",
			"Keep the file under about 20 KB",
		} {
			if !strings.Contains(p, want) {
				t.Errorf("MEMORY.md section missing %q (canWrite=%v)", want, canWrite)
			}
		}
	}
}

// MEMORY.md and HISTORY.md are different stores: the first is scanned before
// acting, the second is opened when a session investigates the past. If the
// split is not named, measurements and session narratives keep landing in
// MEMORY.md until it turns into a log.
func TestMemoryMDPromptSendsHistoryToHistoryMDPrompt(t *testing.T) {
	for _, canWrite := range []bool{true, false} {
		p := memoryMDPrompt(canWrite, "/tmp/proj", nil)
		for _, want := range []string{
			"HISTORY.md",
			"History is not memory",
			"measurements",
			"session narratives",
			"experiments tried and rejected",
		} {
			if !strings.Contains(p, want) {
				t.Errorf("MEMORY.md section does not route %q to HISTORY.md (canWrite=%v)", want, canWrite)
			}
		}
	}
}

// HISTORY.md is a pointer, not a payload: every project-scoped agent is told
// what the file is and when to open it, and nothing from the file is loaded.
func TestHistoryMDPrompt_CommonSection(t *testing.T) {
	for _, canWrite := range []bool{true, false} {
		p := historyMDPrompt(canWrite, "/tmp/proj", nil)
		for _, want := range []string{
			"## HISTORY.md — Project History",
			"`HISTORY.md` is the project's log",
			"dated changes",
			"measurements with",
			"experiments and what they ruled out",
			"Open it when a task touches past work",
			"Search it by topic or date",
		} {
			if !strings.Contains(p, want) {
				t.Errorf("HISTORY.md section missing %q (canWrite=%v)", want, canWrite)
			}
		}
	}
}

func TestHistoryMDPrompt_WritableRecordsEntries(t *testing.T) {
	p := historyMDPrompt(true, "/tmp/proj", nil)
	for _, want := range []string{
		"### Adding an entry",
		"after the work and before you finish",
		"Create the file at the project root",
		"newest entry last",
		"exactly one entry per finding",
		"what it supersedes",
		"## <date> — <what changed or was learned>",
		"what was rejected",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("writable HISTORY.md section missing %q", want)
		}
	}
}

func TestHistoryMDPrompt_ReadOnlyCarriesNoAuthoringRules(t *testing.T) {
	readOnly := historyMDPrompt(false, "/tmp/proj", nil)
	for _, unwanted := range []string{"### Adding an entry", "newest entry last", "Create the file"} {
		if strings.Contains(readOnly, unwanted) {
			t.Errorf("read-only HISTORY.md section carries %q", unwanted)
		}
	}
}

// HOWTO.md is a pointer, not a payload: every project-scoped agent is told what
// the file is and when to open it, and no agent is given an index of it.
func TestHowToMDPrompt_CommonSection(t *testing.T) {
	for _, canWrite := range []bool{true, false} {
		prompt := howToMDPrompt(canWrite, "/tmp/proj", nil)
		for _, want := range []string{
			"## HOWTO.md — Project Procedures",
			"`HOWTO.md` records procedures",
			"Before you start a task that looks like one it may already cover",
			"when no heading matches",
			"`Verified:`",
			"`Touches:`",
			"`Done when:`",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("HOWTO.md section missing %q (canWrite=%v)", want, canWrite)
			}
		}
	}
}

// The writable branch is the only place the authoring rules reach the agent, so
// every field of an entry and the read-before-writing dedupe are pinned here.
func TestHowToMDPrompt_WritableRecordsEntries(t *testing.T) {
	prompt := howToMDPrompt(true, "/tmp/proj", nil)
	for _, want := range []string{
		"### Adding an entry",
		"record it before you finish",
		"already answers it",
		"creating it at the project root if none was found",
		"Read the closest `HOWTO.md` found above first",
		"update it in place, never a second copy",
		"Name the heading for the task, not the tool",
		"about 30 lines",
		"Verified: <date> @ <version from `ogcode version`>",
		"Touches: <paths or services the steps write to>",
		"Done when: <the check that says it worked>",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("writable HOWTO.md section missing %q", want)
		}
	}
}

// A read-only agent cannot write the file, so it is not handed authoring rules
// it could never carry out.
func TestHowToMDPrompt_ReadOnlyCarriesNoAuthoringRules(t *testing.T) {
	readOnly := howToMDPrompt(false, "/tmp/proj", nil)
	for _, unwanted := range []string{"### Adding an entry", "Verified: <date>", "record it before you finish"} {
		if strings.Contains(readOnly, unwanted) {
			t.Errorf("read-only HOWTO.md section carries %q", unwanted)
		}
	}
}

// The AGENT-vs-MEMORY gotcha boundary: AGENTS.md/AGENT.md carries the
// imperative (must / must not) a gotcha leaves behind; MEMORY.md carries
// the declarative facts. Without the sentence both files claim traps and
// the fact lands in whichever was written last.
func TestAgentMDPromptNamesImperativeBoundary(t *testing.T) {
	wip := agentMDPrompt(true, "/tmp/proj", nil)
	for _, want := range []string{
		"These files hold imperative rules",
		"`MEMORY.md` holds the matching declarative facts",
		"belong in `MEMORY.md`; the imperative",
	} {
		if !strings.Contains(wip, want) {
			t.Errorf("writable AGENTS.md section missing %q", want)
		}
	}
	mp := memoryMDPrompt(true, "/tmp/proj", nil)
	if !strings.Contains(mp, "is declarative (what is true, what pins it)") {
		t.Error("MEMORY.md section does not name the declarative side of the boundary")
	}
}

// Memory files are commonly gitignored, so a restructure has no undo. The
// MEMORY.md section must warn to snapshot first (the rule previously lived
// only in HOWTO's defragmentation procedure).
func TestMemoryMDPromptWarnsNoUndoWhenGitignored(t *testing.T) {
	for _, canWrite := range []bool{true, false} {
		p := memoryMDPrompt(canWrite, "/tmp/proj", nil)
		for _, want := range []string{
			"no version-control undo",
			"snapshot the file first",
		} {
			if !strings.Contains(p, want) {
				t.Errorf("MEMORY.md section missing %q (canWrite=%v)", want, canWrite)
			}
		}
	}
}

// HISTORY.md and HOWTO.md are discovered root-to-leaf like MEMORY.md, so a
// nested project hears about its closest file instead of a root-only
// constant.
func TestHistoryAndHowToPromptListsDiscoveredPaths(t *testing.T) {
	dir := "/tmp/proj"
	history := historyMDPrompt(true, dir, []string{dir + "/HISTORY.md"})
	for _, want := range []string{
		"Files found, outermost first — the closest file is the most specific:",
		"- `HISTORY.md`",
	} {
		if !strings.Contains(history, want) {
			t.Errorf("HISTORY.md section missing %q", want)
		}
	}
	howto := howToMDPrompt(true, dir, []string{dir + "/HOWTO.md"})
	for _, want := range []string{
		"Files found, outermost first — the closest file is the most specific:",
		"- `HOWTO.md`",
	} {
		if !strings.Contains(howto, want) {
			t.Errorf("HOWTO.md section missing %q", want)
		}
	}
	if strings.Contains(howto, "Read the closest") == false {
		t.Error("writable HOWTO.md section does not point at the closest discovered file")
	}
	if strings.Contains(history, "No HISTORY.md was found") || strings.Contains(howto, "No HOWTO.md was found") {
		t.Error("section claims the file is absent when discovery found one")
	}
}

func TestMarkdownCapabilitiesPrompt(t *testing.T) {
	prompt := markdownCapabilitiesPrompt(true, false)
	if !strings.Contains(prompt, "Mermaid diagrams") {
		t.Error("expected Mermaid mention in markdown capabilities prompt")
	}
	if !strings.Contains(prompt, "LaTeX math") {
		t.Error("expected LaTeX math mention in markdown capabilities prompt")
	}
	if !strings.Contains(prompt, "LaTeX documents") {
		t.Error("expected LaTeX documents mention in markdown capabilities prompt")
	}
	if !strings.Contains(prompt, "latex_to_pdf") {
		t.Error("expected latex_to_pdf tool mention in markdown capabilities prompt")
	}
	if !strings.Contains(prompt, "HTML/CSS/JS") {
		t.Error("expected HTML/CSS/JS mention in markdown capabilities prompt")
	}
	if !strings.Contains(prompt, "sandboxed iframe") {
		t.Error("expected sandboxed iframe mention in markdown capabilities prompt")
	}
}

func TestSystemReminderPrompt(t *testing.T) {
	prompt := systemReminderPrompt()
	if !strings.Contains(prompt, "<system-reminder>") {
		t.Error("expected <system-reminder> tag in systemReminderPrompt")
	}
	if !strings.Contains(prompt, "</system-reminder>") {
		t.Error("expected closing </system-reminder> tag in systemReminderPrompt")
	}
	if !strings.Contains(prompt, "Current date:") {
		t.Error("expected 'Current date:' in systemReminderPrompt")
	}
}

func TestBuildSystemPrompt_NoCurrentDate(t *testing.T) {
	// The cacheable base — entry [0], the only block the provider marks with
	// cache_control — must NOT contain the current date. It is injected as a
	// separate system-reminder entry so the cached prefix stays byte-for-byte
	// identical across turns.
	prompt := buildSystemPromptEntries(BuildAgent, "/tmp/test", false, memoryFiles{}, 1920, 1080, "", -1, true, false)[0]
	if strings.Contains(prompt, "Current date:") {
		t.Error("did not expect 'Current date:' in the base system prompt (it should be in a separate system-reminder entry)")
	}
	// Working directory and platform should still be present (they're static).
	if !strings.Contains(prompt, "Working directory:") {
		t.Error("expected 'Working directory:' in the base system prompt")
	}
	if !strings.Contains(prompt, "Platform:") {
		t.Error("expected 'Platform:' in the base system prompt")
	}
	// OS version and shell info are static per session — they belong in the
	// cacheable prefix, not in the per-turn system-reminder.
	if !strings.Contains(prompt, "OS:") {
		t.Error("expected 'OS:' line in the base system prompt")
	}
	if !strings.Contains(prompt, "Shell:") {
		t.Error("expected 'Shell:' line in the base system prompt")
	}
	if !strings.Contains(prompt, "POSIX-compatible shell") {
		t.Error("expected POSIX-compatible shell guidance in the base system prompt")
	}
}

func TestBuildSystemPrompt_OSEnvStaticAcrossAgents(t *testing.T) {
	// OS/shell lines are derived from the host, not the agent — every agent
	// gets the same cacheable prefix lines, so the prompt stays cache-stable
	// regardless of which agent runs.
	detectedOSEnv = nil // force re-detection
	buildPrompt := buildSystemPrompt(BuildAgent, "/tmp/test", false, memoryFiles{}, 0, 0)
	notePrompt := buildSystemPrompt(NoteAgent, "/tmp/test", false, memoryFiles{}, 0, 0)

	for name, p := range map[string]string{"build": buildPrompt, "note": notePrompt} {
		if !strings.Contains(p, "OS:") {
			t.Errorf("%s prompt: expected 'OS:' line", name)
		}
		if !strings.Contains(p, "Shell:") {
			t.Errorf("%s prompt: expected 'Shell:' line", name)
		}
		if !strings.Contains(p, "sh -c") {
			t.Errorf("%s prompt: expected 'sh -c' mention", name)
		}
	}
	// Both should share the identical OS/Shell block since it's host-derived.
	buildOS := substringAfter(buildPrompt, "\nOS:")
	noteOS := substringAfter(notePrompt, "\nOS:")
	if buildOS != noteOS {
		t.Error("expected identical OS/Shell block across all agents (host-derived, not agent-derived)")
	}
}

func TestOSEnvPrompt_CachedAndNonEmpty(t *testing.T) {
	// Reset cache so the first call performs detection.
	detectedOSEnv = nil
	info := getOSEnv()
	if info.OSVersion == "" {
		t.Error("expected non-empty OSVersion from getOSEnv")
	}
	// The prompt must mention POSIX sh so the agent avoids bashisms.
	p := osEnvPrompt(true)
	if !strings.Contains(p, "POSIX-compatible shell") {
		t.Error("expected POSIX-compatible shell guidance in osEnvPrompt")
	}
	if !strings.Contains(p, "sh -c") {
		t.Error("expected 'sh -c' mention in osEnvPrompt")
	}
	if !strings.Contains(p, "OS:") {
		t.Error("expected 'OS:' line in osEnvPrompt")
	}
	if !strings.Contains(p, "Shell:") {
		t.Error("expected 'Shell:' line in osEnvPrompt")
	}
}

// substringAfter returns the portion of s after the first occurrence of sep,
// including everything up to the next newline-boundary block. Used to compare
// the OS/Shell block across agent prompts.
func substringAfter(s, sep string) string {
	idx := strings.Index(s, sep)
	if idx == -1 {
		return ""
	}
	rest := s[idx+len(sep):]
	// Trim to the first two lines (OS + Shell) so the comparison is stable.
	lines := strings.SplitN(rest, "\n", 3)
	if len(lines) > 2 {
		return strings.Join(lines[:2], "\n")
	}
	return strings.Join(lines, "\n")
}

func TestViewportPrompt(t *testing.T) {
	// With valid dimensions
	prompt := viewportPrompt(1920, 1080)
	if !strings.Contains(prompt, "1920") {
		t.Error("expected width 1920 in viewport prompt")
	}
	if !strings.Contains(prompt, "1080") {
		t.Error("expected height 1080 in viewport prompt")
	}
	if !strings.Contains(prompt, "Rendering viewport") {
		t.Error("expected 'Rendering viewport' heading")
	}
	if !strings.Contains(prompt, "responsive") {
		t.Error("expected responsive design guidance in viewport prompt")
	}

	// With zero dimensions (should return empty)
	prompt = viewportPrompt(0, 0)
	if prompt != "" {
		t.Error("expected empty prompt when dimensions are zero")
	}

	// With negative dimensions (should return empty)
	prompt = viewportPrompt(-1, 100)
	if prompt != "" {
		t.Error("expected empty prompt when dimensions are negative")
	}
}

func TestParallelToolCallsPrompt(t *testing.T) {
	prompt := parallelToolCallsPrompt(true)
	if !strings.Contains(prompt, "Parallel tool calls") {
		t.Error("expected 'Parallel tool calls' heading")
	}
	if !strings.Contains(prompt, "independent") {
		t.Error("expected 'independent' mention in parallel tool calls prompt")
	}
}

// The section has to do more than permit batching — permission was what the
// earlier wording gave, and a model reading it still explored one file per
// turn. It has to say batching is the default, give a test the model can apply
// before it has decided anything, and name the case where batching corrupts
// work rather than merely wasting a round trip.
func TestParallelToolCallsPrompt_PushesBatchingAsTheDefault(t *testing.T) {
	prompt := parallelToolCallsPrompt(true)

	for _, want := range []string{
		"Batching is the default", // the framing, not a permission
		"round trip",              // what a sequential call actually costs
		"same block",              // the concrete instruction
		"The exception:",          // when a sequential call IS justified
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("parallel tool calls prompt missing %q", want)
		}
	}
}

// Batching alone does not shorten a turn: a model that batches perfectly but
// keeps searching after the answer is in hand still spends the steps. Every
// code-facing agent has to be told to widen a call instead of multiplying calls,
// and to stop when nothing is owed — the code-facing wording names the tools
// that make each of those concrete.
func TestParallelToolCallsPrompt_SpendsRoundTripsOnTheWork(t *testing.T) {
	writer := parallelToolCallsPrompt(true)
	for _, want := range []string{
		"Widen the call before you reach for another one",
		"Spend round trips on the work",
		"stop exploring and reply",
		`"foo|bar|baz"`, // the multi-pattern grep its schema documents
	} {
		if !strings.Contains(writer, want) {
			t.Errorf("writer prompt missing %q", want)
		}
	}

	// The read-only variant gets the same economy in its own terms, and must
	// still not name a tool it cannot call.
	readOnly := parallelToolCallsPrompt(false)
	for _, want := range []string{"Widen the call", "Spend round trips on the work"} {
		if !strings.Contains(readOnly, want) {
			t.Errorf("read-only prompt missing %q", want)
		}
	}

}

// A post-grep fan-out across several files is the shape the files array exists
// for: without it the model spends one round trip per file, however well it
// batches them into one block.
func TestParallelToolCallsPrompt_NamesTheMultiFileRead(t *testing.T) {
	for _, canWrite := range []bool{true, false} {
		p := parallelToolCallsPrompt(canWrite)
		for _, want := range []string{"Reading several files", `files=[{"path"`} {
			if !strings.Contains(p, want) {
				t.Errorf("code-facing prompt (canWriteFiles=%v) missing %q", canWrite, want)
			}
		}
	}
}

// The runtime serializes same-file mutations behind a per-path mutex
// (internal/tool/pathlock.go): the second edit re-reads fresh content after the
// first applies, and an overlapping anchor fails cleanly ("old_string not
// found") instead of corrupting the file. So batching disjoint edits to one
// file is safe and the prompt must say so — the old blanket prohibition was
// stricter than the runtime and cost a round trip for nothing. The prompt must
// also not overstate it: same-file mutations — write-vs-edit included — run in
// the order the model wrote them, so the pairing is advice about wasted work,
// never stated as forbidden, and the clean-failure message is still what the
// model re-issues from.
// Array parameters are a native form in every tool call: a model that
// stringifies an array turns it into text the runtime must guess about, and
// weak models do it habitually. The prompt teaches the distinction with a
// concrete wrong-vs-right example on the code-facing side.
func TestParallelToolCallsPrompt_TeachesNativeArrays(t *testing.T) {
	for _, canWrite := range []bool{true, false} {
		p := parallelToolCallsPrompt(canWrite)
		for _, want := range []string{"Array parameters are native arrays"} {
			if !strings.Contains(p, want) {
				t.Errorf("code-facing prompt (canWriteFiles=%v) missing %q", canWrite, want)
			}
		}
		if !strings.Contains(p, `"files": [{"path"`) {
			t.Errorf("code-facing prompt (canWriteFiles=%v) lost the right-form example", canWrite)
		}
		if !strings.Contains(p, `"files": "[{`) {
			t.Errorf("code-facing prompt (canWriteFiles=%v) lost the wrong-form example", canWrite)
		}
	}
}
func TestParallelToolCallsPrompt_SameFileEditGuidance(t *testing.T) {
	prompt := parallelToolCallsPrompt(true)

	for _, want := range []string{
		"serializes mutations to the same path",       // the runtime contract the permission rests on
		"old_string not found",                        // the clean-failure message and how to recover
		"Avoid batching a \"write\" with an \"edit\"", // advice now: the pairing wastes a change, it is not forbidden
		"copied from the file, not composed",          // anchors carry the file's bytes, not a retyped recollection
		"copy the anchor from the fresh window",       // the recovery on a not-found is another read, not a resend
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	if !strings.Contains(prompt, "old_string") {
		t.Error("prompt does not say what anchors the same-file edits")
	}

	// The pairing is advice, not a rule: the old "Never batch" phrasing must
	// stay gone, and the runtime contract the advice leans on — written order —
	// must stay present.
	if strings.Contains(prompt, "Never batch a \"write\" with an \"edit\"") {
		t.Error("prompt still states the write-vs-edit pairing as a prohibition")
	}
	if !strings.Contains(prompt, "order you wrote them") {
		t.Error("prompt lost the written-order contract the write-vs-edit advice rests on")
	}
}

// The shell-ordering half is not a writer's advice: bash is the one call the
// runtime cannot order at all, and NoteAgent holds bash with no write or edit.
// So the paragraph rides its own gate — on for bash holders and writers alike,
// off for the agents with neither — and it never drags the edit half along.
func TestParallelToolCallsPrompt_ShellBlockFollowsTheBashGate(t *testing.T) {
	note := parallelToolCallsPrompt(false, true)
	if !strings.Contains(note, "The shell is the one thing the runtime cannot order") {
		t.Error("bash-holding read-only prompt lost the shell-ordering guidance")
	}
	for _, unwanted := range []string{"old_string", "check_syntax"} {
		if strings.Contains(note, unwanted) {
			t.Errorf("bash-holding read-only prompt names %q, which NoteAgent cannot use", unwanted)
		}
	}
	if !strings.Contains(parallelToolCallsPrompt(true), "The shell is the one thing the runtime cannot order") {
		t.Error("writer prompt lost the shell-ordering guidance")
	}
	if strings.Contains(parallelToolCallsPrompt(false), "The shell is the one thing") {
		t.Error("agent without bash got the shell-ordering guidance")
	}
}

// The half about edits is offered only to agents that can edit. A read-only
// agent told to sequence its edits carefully has been handed an instruction it
// cannot act on, and the examples in the shared body have to name tools every
// code-facing agent actually holds — otherwise the guidance points at something
// ForAgent never offers, which fails silently.
func TestParallelToolCallsPrompt_ReadOnlyVariantOmitsEditAdvice(t *testing.T) {
	readOnly := parallelToolCallsPrompt(false)

	for _, unwanted := range []string{"old_string", "check_syntax", "edits to the same file"} {
		if strings.Contains(readOnly, unwanted) {
			t.Errorf("read-only variant mentions %q, which those agents cannot use", unwanted)
		}
	}
	// It still has to carry the part that applies to everyone.
	if !strings.Contains(readOnly, "Batching is the default") {
		t.Error("read-only variant lost the batching guidance itself")
	}
}

// The advice is only true because the loop really does run a block's calls
// concurrently. If that ever changed, the prompt would be telling every agent
// something false — so the two are pinned together.
func TestParallelToolCallsPrompt_MatchesWhatTheLoopDoes(t *testing.T) {
	// executeReadyToolCalls spawns one goroutine per ready call and waits for
	// all of them; there is no serialization by tool type. This test asserts the
	// prompt is offered to every agent that can act on it.
	for _, a := range codeFacingAgents() {
		if !strings.Contains(a.System, "Parallel tool calls") {
			t.Errorf("%s: prompt does not carry the parallel tool calls section", a.Name)
		}
	}
}

func TestNoPackageManagerDirsPrompt(t *testing.T) {
	prompt := noPackageManagerDirsPrompt()
	if !strings.Contains(prompt, "node_modules") {
		t.Error("expected 'node_modules' mention in no-package-manager-dirs prompt")
	}
	if !strings.Contains(prompt, "third-party code") {
		t.Error("expected 'third-party code' mention")
	}
}

func TestProjectNotesPrompt_CanWrite(t *testing.T) {
	prompt := projectNotesPrompt(true)

	if !strings.Contains(prompt, "## Project notes") {
		t.Error("expected 'Project notes' heading when canWriteFiles=true")
	}
	if !strings.Contains(prompt, ".ogcode/notes/*.md") {
		t.Error("expected '.ogcode/notes/*.md' mention when canWriteFiles=true")
	}
	if !strings.Contains(prompt, "managed exclusively by the NoteAgent") {
		t.Error("expected NoteAgent restriction when canWriteFiles=true")
	}
	if !strings.Contains(prompt, "never create, modify or delete one") {
		t.Error("expected explicit read-only restriction for notes dir when canWriteFiles=true")
	}
	if !strings.Contains(prompt, "You may only read notes") {
		t.Error("expected read-only permission wording when canWriteFiles=true")
	}
}

func TestProjectNotesPrompt_ReadOnly(t *testing.T) {
	prompt := projectNotesPrompt(false)

	if !strings.Contains(prompt, "## Project notes") {
		t.Error("expected 'Project notes' heading when canWriteFiles=false")
	}
	if !strings.Contains(prompt, ".ogcode/notes/*.md") {
		t.Error("expected '.ogcode/notes/*.md' mention when canWriteFiles=false")
	}
	// Read-only agents should NOT see the NoteAgent restriction since they can't write anyway
	if strings.Contains(prompt, "managed exclusively by the NoteAgent") {
		t.Error("did not expect NoteAgent restriction when canWriteFiles=false")
	}
	if strings.Contains(prompt, "never create, modify or delete") {
		t.Error("did not expect write restriction wording when canWriteFiles=false (they can't write at all)")
	}
}

func TestProjectNotesPrompt_CommonSections(t *testing.T) {
	// Both variants should include common guidance
	for _, canWrite := range []bool{true, false} {
		prompt := projectNotesPrompt(canWrite)
		for _, sub := range []string{
			"## Project notes",
			".ogcode/notes/",
			"do not repeat what is already documented",
		} {
			if !strings.Contains(prompt, sub) {
				t.Errorf("expected %q in projectNotesPrompt (canWrite=%v)", sub, canWrite)
			}
		}
	}
}

func TestBuildAgent_HasExpectedTools(t *testing.T) {
	if !BuildAgent.HasTool("write") {
		t.Error("BuildAgent should have write tool")
	}
	if !BuildAgent.HasTool("edit") {
		t.Error("BuildAgent should have edit tool")
	}
	if !BuildAgent.HasTool("memory_recall") {
		t.Error("BuildAgent should have memory_recall tool")
	}
	if !BuildAgent.HasTool("project_memory_recall") {
		t.Error("BuildAgent should have project_memory_recall tool")
	}
}

func TestNoteAgent_HasExpectedTools(t *testing.T) {
	if NoteAgent.HasTool("write") {
		t.Error("NoteAgent should not have write tool")
	}
	if NoteAgent.HasTool("edit") {
		t.Error("NoteAgent should not have edit tool")
	}
	// Recall: project scope only (2026-12-09, developer decision). The note
	// run is a one-loop delegation whose own session carries no earlier
	// turns, so memory_recall would search an empty session; history still
	// reaches the note through project_memory_recall, which searches every
	// session. The loop only offers the id when registered (server,
	// TurnMemory on), so a CLI note turn never sees it.
	if NoteAgent.HasTool("memory_recall") {
		t.Error("NoteAgent must not have memory_recall — session recall does not apply to a one-loop note")
	}
	if !NoteAgent.HasTool("project_memory_recall") {
		t.Error("NoteAgent should have project_memory_recall tool")
	}
	if !NoteAgent.HasTool("codebase_map") {
		t.Error("NoteAgent should have codebase_map tool")
	}
	if !NoteAgent.HasTool("deep_search") {
		t.Error("NoteAgent should have deep_search tool")
	}
	if !NoteAgent.HasTool("read") {
		t.Error("NoteAgent should have read tool")
	}
}

func TestBuildAgent_SystemPrompt_ContainsSharedSections(t *testing.T) {
	// Verify that BuildAgent's system prompt includes the shared prompt sections
	if !strings.Contains(BuildAgent.System, "Parallel tool calls") {
		t.Error("BuildAgent system prompt should reference parallel tool calls section")
	}
	if !strings.Contains(BuildAgent.System, "Error recovery") {
		t.Error("BuildAgent system prompt should include error recovery section")
	}
	// The project-notes prose is not part of the static System literal: it is
	// appended at assembly only when the notes feature is enabled, so its text
	// is pinned by the pure projectNotesPrompt tests instead.
}

// The coding agent verifies a change by running it the way it is used, not only
// through its tests, and review work — their own included — to one standard of
// evidence: a clean result needs support as much as a finding does, the review
// reaches past the changed lines to what depends on them, and what could not be
// checked is reported as such. The read-only agents cannot run anything, so
// neither rule reaches them.
func TestCodingAgents_ReviewAndEndToEndVerification(t *testing.T) {
	for _, a := range []Agent{BuildAgent} {
		for _, want := range []string{
			"## Reviewing work",
			"hold every conclusion to the same standard of evidence",
			"trace what depends on the change and what it depends on",
			"list what you could not check as unverified",
			"end to end and confirm the behavior you changed",
		} {
			if !strings.Contains(a.System, want) {
				t.Errorf("%s system prompt missing %q", a.ID, want)
			}
		}
	}
	for _, a := range []Agent{NoteAgent, SubagentAgent} {
		if strings.Contains(a.System, "## Reviewing work") {
			t.Errorf("%s system prompt tells a read-only agent how to run a review", a.ID)
		}
	}
}

// TestBuildAgent_SystemPrompt_ContainsPublicServing verifies writing agents are
// told about the workspace public/ folder served over HTTP at /public.
func TestBuildAgent_SystemPrompt_ContainsPublicServing(t *testing.T) {
	p := staticSystemPrompt(BuildAgent, "/tmp/testproj", false, memoryFiles{}, "anthropic", true, false)
	if !strings.Contains(p, "Public file hosting") {
		t.Error("BuildAgent prompt should include the public file hosting section")
	}
	if !strings.Contains(p, "/public/<filename>") {
		t.Error("BuildAgent prompt should name the /public/<filename> URL")
	}
	if !strings.Contains(p, "/tmp/testproj/public") {
		t.Error("BuildAgent prompt should point at the workspace public/ dir")
	}
	// A write-capable agent must be told it can simply write into the folder.
	if !strings.Contains(p, "regular write") {
		t.Error("BuildAgent prompt should say files go in via the regular write tools")
	}
}

// TestReadOnlyAgent_SystemPrompt_OmitsPublicServing pins that the section is
// gated on writing ability: a read-only agent (no write/edit) must never be
// told about a /public hosting capability it cannot use.
func TestReadOnlyAgent_SystemPrompt_OmitsPublicServing(t *testing.T) {
	p := staticSystemPrompt(NoteAgent, "/tmp/testproj", false, memoryFiles{}, "", true, false)
	if strings.Contains(p, "Public file hosting") {
		t.Error("read-only agent must not be offered the public file hosting section")
	}
}

// TestBuildAgent_SystemPrompt_ContainsPreviewServing verifies the interactive
// Build session is told how to hand the user a URL for a service it started on
// a loopback port.
func TestBuildAgent_SystemPrompt_ContainsPreviewServing(t *testing.T) {
	p := staticSystemPrompt(BuildAgent, "/tmp/testproj", false, memoryFiles{}, "anthropic", true, false)
	if !strings.Contains(p, "Live service preview") {
		t.Error("BuildAgent prompt should include the live service preview section")
	}
	if !strings.Contains(p, "3000."+PreviewDomain()) {
		t.Error("BuildAgent prompt should name the <port>.<domain> preview hostname pattern")
	}
	// The grid is what removes the need to hand back a URL per service; the
	// agent can only rely on it if the prompt says it exists.
	if !strings.Contains(p, "grid of tiles") {
		t.Error("BuildAgent prompt should tell the agent the Preview page lists every service")
	}
	// The address also carries this server's own port. Written without it the
	// browser goes to port 80, which is not this server, and the service never
	// loads — so the section must name the port AND must not show a portless URL
	// as the copyable example.
	if !strings.Contains(p, "<server-port>") {
		t.Error("BuildAgent prompt should show this server's own port in the preview URL")
	}
	if strings.Contains(p, "3000."+PreviewDomain()+"/") {
		t.Error("BuildAgent prompt must not show a portless preview URL as a copyable example")
	}
	// Only Chromium-based browsers resolve a *.localhost hostname to loopback
	// on their own, so the agent must be able to tell the user which browser to
	// open the URL in when it does not load.
	if !strings.Contains(p, "Chromium-based browsers") {
		t.Error("BuildAgent prompt should name the browsers the preview URL works in")
	}
}

// TestPreviewServingPrompt_BrowserNoteOnlyForLocalhost pins the browser caveat to
// the default *.localhost domain: only there does the browser resolving the host
// matter, so a configured real domain (a wildcard DNS record every browser
// resolves) must not carry a warning about a limitation it does not have.
func TestPreviewServingPrompt_BrowserNoteOnlyForLocalhost(t *testing.T) {
	local := previewServingPrompt("preview.localhost")
	if !strings.Contains(local, "Chromium-based browsers") {
		t.Error("a *.localhost preview domain should carry the Chromium browser note")
	}
	real := previewServingPrompt("preview.example.com")
	if strings.Contains(real, "Chromium-based browsers") {
		t.Error("a real preview domain should not carry the Chromium browser note")
	}
	// The rest of the section is domain-independent and must survive the gate.
	for _, want := range []string{"Live service preview", "3000.preview.example.com", "<server-port>"} {
		if !strings.Contains(real, want) {
			t.Errorf("real-domain preview section should still contain %q", want)
		}
	}
}

// The project-notes section appears only in a project-scoped agent's prompt.
func TestBuildSystemPrompt_NotesGate(t *testing.T) {
	on := strings.Join(buildSystemPromptEntries(BuildAgent, "/tmp/proj", false, memoryFiles{}, 1920, 1080, "", -1, true, false), "\n\n")
	if !strings.Contains(on, "Project notes") {
		t.Error("assembled prompt must carry project notes")
	}
}

// TestBuildSystemPrompt_NotesScope pins who carries the project-notes section.
// It reaches every project-scoped agent except the Subagent: the Subagent
// investigates from its delegated task alone and never carried the section.
// Utility agents (index, search, memory-recall) are not project-scoped and
// never see it either.
func TestBuildSystemPrompt_NotesScope(t *testing.T) {
	entries := func(a Agent) string {
		return strings.Join(buildSystemPromptEntries(a, "/tmp/proj", false, memoryFiles{}, 0, 0, "", -1, true, false), "\n\n")
	}

	for _, a := range []Agent{BuildAgent, NoteAgent} {
		if got := entries(a); !strings.Contains(got, "Project notes") {
			t.Errorf("%s should carry project notes", a.ID)
		}
	}

	// The Subagent never had the section and must not gain it.
	if sub := entries(SubagentAgent); strings.Contains(sub, "Project notes") {
		t.Error("Subagent must not gain project notes")
	}

	// Utility agents are not project-scoped, so they never see it.
	for _, a := range []Agent{IndexAgent, MemoryRecallAgent} {
		if got := entries(a); strings.Contains(got, "Project notes") {
			t.Errorf("%s is not project-scoped and must not carry project notes", a.ID)
		}
	}
}

// TestBuildSystemPrompt_FinalInstructionLast verifies an agent's FinalInstruction
// is pinned to the very end of the assembled prompt (after viewport and every
// other dynamic section), and that agents without one get no stray trailer.
func TestBuildSystemPrompt_FinalInstructionLast(t *testing.T) {
	if NoteAgent.FinalInstruction == "" {
		t.Fatal("NoteAgent should define a FinalInstruction")
	}
	// Viewport dims are provided so a dynamic section is appended before the
	// final instruction — proving it really is last.
	p := buildSystemPrompt(NoteAgent, "/tmp/proj", false, memoryFiles{}, 1920, 1080)
	if !strings.HasSuffix(p, NoteAgent.FinalInstruction) {
		t.Error("NoteAgent FinalInstruction should be the final content of the assembled prompt")
	}
	if BuildAgent.FinalInstruction != "" {
		t.Error("BuildAgent should not define a FinalInstruction")
	}
	bp := buildSystemPrompt(BuildAgent, "/tmp/proj", false, memoryFiles{}, 0, 0)
	if strings.HasSuffix(bp, "Reminder:") {
		t.Error("BuildAgent prompt should not gain a stray final reminder")
	}
}

func TestGetAgent(t *testing.T) {
	tests := []struct {
		name     string
		expected string
	}{
		{"note", "note"},
		{"build", "build"},
		{"unknown", "build"}, // default
		{"", "build"},        // default
	}
	for _, tc := range tests {
		agent := GetAgent(tc.name)
		if agent.ID != tc.expected {
			t.Errorf("GetAgent(%q) = %q, want %q", tc.name, agent.ID, tc.expected)
		}
	}
}

func TestProjectIndexPrompt(t *testing.T) {
	// Build role — ends with "make changes"
	prompt := projectIndexPrompt("build", true, true)

	for _, sub := range []string{
		"Mandatory: Explore Before You Read",
		"codebase_map",
		"FIRST EXPLORATION STEP",
		"has not been indexed", // the empty-index escape hatch
		"glob and grep",        // ...and what to do instead
		"subdir",
		"Then make changes",
	} {
		if !strings.Contains(prompt, sub) {
			t.Errorf("expected %q in projectIndexPrompt(build)", sub)
		}
	}

	// Note role — read-only, ends with "produce your note"
	notePrompt := projectIndexPrompt("note", true, true)
	if !strings.Contains(notePrompt, "Then produce your note") {
		t.Error("expected note role workflow to end with 'Then produce your note'")
	}
	if strings.Contains(notePrompt, "Then make changes") {
		t.Error("did not expect 'make changes' in note role workflow (read-only agent)")
	}
}

func TestBuildAgent_SystemPrompt_ContainsProjectIndex(t *testing.T) {
	// BuildAgent should contain the project index prompt since it has the codebase_map tool
	if !strings.Contains(BuildAgent.System, "Mandatory: Explore Before You Read") {
		t.Error("BuildAgent system prompt should include project index section")
	}
	if !strings.Contains(BuildAgent.System, "codebase_map") {
		t.Error("BuildAgent system prompt should reference codebase_map tool")
	}
}

func TestNoteAgent_SystemPrompt_ContainsProjectIndex(t *testing.T) {
	// NoteAgent should contain the project index prompt since it has the codebase_map tool
	if !strings.Contains(NoteAgent.System, "Mandatory: Explore Before You Read") {
		t.Error("NoteAgent system prompt should include project index section")
	}
	if !strings.Contains(NoteAgent.System, "codebase_map") {
		t.Error("NoteAgent system prompt should reference codebase_map tool")
	}
	// The research step names HISTORY.md as the dated-evidence source: the
	// note run gets the HISTORY pointer section via staticSystemPrompt, but
	// its own process is what tells it the file answers "what was decided".
	if !strings.Contains(NoteAgent.System, "HISTORY.md") || !strings.Contains(NoteAgent.System, "dated record") {
		t.Error("NoteAgent research step should name HISTORY.md as the dated record")
	}
}

func TestLatexInfoPrompt_WithLatex(t *testing.T) {
	// Reset cached result so we re-detect
	detectedLatexEnv = nil
	prompt := latexInfoPrompt()

	// If pdflatex is available on the test system, check that the prompt includes useful info
	if _, err := exec.LookPath("pdflatex"); err == nil {
		if prompt == "" {
			t.Error("expected non-empty latexInfoPrompt when pdflatex is available")
		}
		if !strings.Contains(prompt, "LaTeX environment") {
			t.Error("expected 'LaTeX environment' heading in latexInfoPrompt")
		}
		if !strings.Contains(prompt, "pdflatex is available") {
			t.Error("expected 'pdflatex is available' in latexInfoPrompt")
		}
		if !strings.Contains(prompt, "Version") {
			t.Error("expected 'Version' in latexInfoPrompt")
		}
		if !strings.Contains(prompt, "compatible") {
			t.Error("expected compatibility guidance in latexInfoPrompt")
		}
		// Should include standard doc classes
		if !strings.Contains(prompt, "article") {
			t.Error("expected 'article' doc class in latexInfoPrompt")
		}
	} else {
		// pdflatex not installed — prompt should be empty
		if prompt != "" {
			t.Error("expected empty latexInfoPrompt when pdflatex is not available")
		}
	}
}

func TestLatexInfoPrompt_WithoutLatex(t *testing.T) {
	// Force the cached env to simulate no pdflatex
	detectedLatexEnv = &latexEnv{Available: false}
	prompt := latexInfoPrompt()
	if prompt != "" {
		t.Errorf("expected empty prompt when pdflatex not available, got: %q", prompt)
	}
	// Reset for other tests
	detectedLatexEnv = nil
}

func TestBuildSystemPrompt_InjectsLatexInfo(t *testing.T) {
	// Reset cached result
	detectedLatexEnv = nil

	// BuildAgent has latex_to_pdf tool — should get LaTeX info injected
	if _, err := exec.LookPath("pdflatex"); err == nil {
		prompt := buildSystemPrompt(BuildAgent, "/tmp/test", false, memoryFiles{}, 1920, 1080)
		if !strings.Contains(prompt, "LaTeX environment") {
			t.Error("expected LaTeX environment section in BuildAgent prompt when pdflatex is available")
		}
	}

	// NoteAgent does NOT have latex_to_pdf tool — should NOT get LaTeX info
	prompt := buildSystemPrompt(NoteAgent, "/tmp/test", false, memoryFiles{}, 1920, 1080)
	if strings.Contains(prompt, "LaTeX environment") {
		t.Error("did NOT expect LaTeX environment section in NoteAgent prompt (no latex_to_pdf tool)")
	}

	// Reset for other tests
	detectedLatexEnv = nil
}

// TestBuildSystemPromptEntries_CacheablePrefixIsViewportInvariant pins the
// invariant that regressed when the viewport was appended to the base prompt:
// entry [0] is the only block providers mark cacheable, and the browser resends
// its window size with every prompt, so a resize must not change [0] by one byte.
func TestBuildSystemPromptEntries_CacheablePrefixIsViewportInvariant(t *testing.T) {
	desktop := buildSystemPromptEntries(BuildAgent, "/tmp/proj", true, memoryFiles{}, 1920, 1080, "", -1, true, false)
	laptop := buildSystemPromptEntries(BuildAgent, "/tmp/proj", true, memoryFiles{}, 1280, 720, "", -1, true, false)
	none := buildSystemPromptEntries(BuildAgent, "/tmp/proj", true, memoryFiles{}, 0, 0, "", -1, true, false)

	if desktop[0] != laptop[0] {
		t.Error("resizing the window changed the cacheable prefix — the tools+system cache is invalidated on every resize")
	}
	if desktop[0] != none[0] {
		t.Error("cacheable prefix differs between a viewport-carrying request and one without")
	}
	if strings.Contains(desktop[0], "Rendering viewport") {
		t.Error("viewport leaked into the cacheable prefix")
	}
	if strings.Contains(desktop[0], "Current date:") {
		t.Error("date leaked into the cacheable prefix")
	}

	// The viewport must still reach the model, just in a later entry.
	rest := strings.Join(desktop[1:], "\n\n")
	if !strings.Contains(rest, "1920") || !strings.Contains(rest, "Rendering viewport") {
		t.Errorf("viewport is missing from the dynamic entries: %q", rest)
	}
	if len(none) != len(desktop)-1 {
		t.Errorf("expected no viewport entry when dimensions are absent: got %d entries, want %d", len(none), len(desktop)-1)
	}
}

// TestBuildSystemPromptEntries_FinalInstructionIsLastEntry guards the pinning
// that moving the viewport could have broken: an output-only agent's format
// constraint must stay the last thing the model reads.
func TestBuildSystemPromptEntries_FinalInstructionIsLastEntry(t *testing.T) {
	entries := buildSystemPromptEntries(NoteAgent, "/tmp/proj", true, memoryFiles{}, 1920, 1080, "", -1, true, false)
	if got := entries[len(entries)-1]; got != NoteAgent.FinalInstruction {
		t.Errorf("last entry = %q, want the agent's FinalInstruction", got)
	}
	// An agent without one must not gain an empty trailing entry.
	for _, e := range buildSystemPromptEntries(BuildAgent, "/tmp/proj", true, memoryFiles{}, 1920, 1080, "", -1, true, false) {
		if strings.TrimSpace(e) == "" {
			t.Error("assembled entries contain an empty block")
		}
	}
}

// Hard rules names the edit form and points at Parallel tool calls for the
// full contract, where it is stated once. Only the write-capable agents carry
// the pointer, because only they can commit the mistake.
func TestCodingAgentHardRules_PointAtTheEditContract(t *testing.T) {
	for _, a := range []Agent{BuildAgent} {
		hard := a.System[strings.Index(a.System, "## Hard rules"):]
		for _, want := range []string{
			`"edits" array`,
			"The full contract, including the write-vs-edit advice, is in **Parallel tool calls**",
		} {
			if !strings.Contains(hard, want) {
				t.Errorf("%s: Hard rules missing %q", a.Name, want)
			}
		}
	}
	for _, a := range []Agent{NoteAgent, SubagentAgent} {
		if strings.Contains(a.System, "The full contract, including the write-vs-edit advice") {
			t.Errorf("%s: cannot edit, so the rule is noise in its prompt", a.Name)
		}
	}
}

// A helper script that outlives its turn is the next session's tool, so Hard
// rules keeps it instead of letting the turn clean it up: it names the project's
// .ogcode/scripts/ directory (inside the already-ignored .ogcode/) as its home
// and HOWTO.md as the place a later session looks for it.
func TestCodingAgentHardRules_KeepScriptsWorthReusing(t *testing.T) {
	hard := BuildAgent.System[strings.Index(BuildAgent.System, "## Hard rules"):]
	for _, want := range []string{
		"worth reusing is not a temporary file",
		"project's `.ogcode/scripts/` directory",
		"create it if it does not exist yet",
		"never delete it when the turn ends",
		"record it in `HOWTO.md`",
		"the command that runs it",
		"served only this turn can still be cleaned up",
	} {
		if !strings.Contains(hard, want) {
			t.Errorf("Hard rules missing %q", want)
		}
	}
}

// A skill body is instructions, and it arrives through a tool. The
// instruction-source boundary says everything a tool returns is data and must
// not be obeyed, so without an explicit carve-out the two rules contradict each
// other: either the model refuses the skill it was just told to load, or it
// learns that "data, not instructions" bends when convenient — and that is the
// rule least able to afford being read as negotiable.
func TestUntrustedContentPrompt_NamesSkillsAsTheOneException(t *testing.T) {
	withSkill := untrustedContentPrompt(true, true, true)
	if !strings.Contains(withSkill, "The exceptions, and only these") {
		t.Error("boundary does not carve out skills for an agent holding the skill tool")
	}
	if !strings.Contains(withSkill, `"skill" tool`) {
		t.Error("carve-out does not name the tool it applies to")
	}
	// The exception has to stay bounded, or it becomes a way in.
	for _, want := range []string{"reaches beyond its own subject", "downloaded from a configured URL"} {
		if !strings.Contains(withSkill, want) {
			t.Errorf("carve-out missing its limit: %q", want)
		}
	}

	// An agent without the tool must not be told about the exception at all —
	// it can only widen what that agent will accept from a tool result. The
	// AGENTS.md exception shares the header, so assert on the skill text.
	withoutSkill := untrustedContentPrompt(true, true, false)
	for _, unwanted := range []string{`"skill" tool`, "downloaded from a configured URL"} {
		if strings.Contains(withoutSkill, unwanted) {
			t.Errorf("agent without the skill tool was given the skill carve-out: %q", unwanted)
		}
	}
}

// Search and Index are not project-scoped, and a project may simply have no
// AGENT.md. Naming it as a source the agent should be following describes
// something that is not in its prompt.
func TestUntrustedContentPrompt_OnlyClaimsAgentMDWhenPresent(t *testing.T) {
	if !strings.Contains(untrustedContentPrompt(false, true, false), "this project's AGENTS.md or AGENT.md") {
		t.Error("expected AGENT.md named as a source when it is in the prompt")
	}
	if strings.Contains(untrustedContentPrompt(false, false, false), "AGENT.md") {
		t.Error("named AGENT.md as an instruction source when none was supplied")
	}
}

// The markdown section is built once at package init, so it cannot know whether
// this client reported a viewport. It used to end by pointing at "the viewport
// dimensions provided below" — a section that only exists when one was
// reported, leaving the model chasing a block that was never in the prompt.
func TestMarkdownCapabilities_DoesNotPointAtAnAbsentViewport(t *testing.T) {
	if strings.Contains(markdownCapabilitiesPrompt(true, false), "viewport dimensions provided below") {
		t.Error("markdown section still points at a viewport section that may not exist")
	}
	// The guidance itself must survive, in the block that only renders with the
	// numbers it refers to.
	vp := viewportPrompt(1440, 900)
	if !strings.Contains(vp, "responsive") || !strings.Contains(vp, "HTML") {
		t.Error("viewport section lost the responsive-design guidance")
	}

	// End to end: a client that reports no viewport gets neither.
	bare := strings.Join(buildSystemPromptEntries(BuildAgent, "/proj", false, memoryFiles{}, 0, 0, "", -1, true, false), "\n\n")
	if strings.Contains(bare, "viewport dimensions provided below") {
		t.Error("assembled prompt references viewport dimensions that were never supplied")
	}
}

// Note holds bash while being read-only by policy, and
// nothing below the prompt enforces that — permission.go has no mode handling
// and bash_safety.go only blocks catastrophic commands. So the shell paragraph
// must not hand it the mutating uses.
func TestProjectIndexPrompt_ShellRuleMatchesWhetherTheAgentMayWrite(t *testing.T) {
	build := projectIndexPrompt("build", true, true)
	if !strings.Contains(build, "builds, tests, linters, formatters, git") {
		t.Error("write-capable agent lost the full shell guidance")
	}

	for _, role := range []string{"note"} {
		readOnly := projectIndexPrompt(role, true, true)
		if !strings.Contains(readOnly, "inspect, never to change") {
			t.Errorf("%s: shell paragraph does not restrict the shell to inspection", role)
		}
		if !strings.Contains(readOnly, `no "sed -i", no formatter, generator, or build step that rewrites sources`) {
			t.Errorf("%s: shell paragraph does not close the routes around read-only", role)
		}
		if strings.Contains(readOnly, "builds, tests, linters, formatters, git") {
			t.Errorf("%s: shell paragraph still suggests commands that rewrite files", role)
		}
	}

	// An agent with no shell is told nothing about one either way.
	if strings.Contains(projectIndexPrompt("subagent", false, true), "Not The Shell") {
		t.Error("shell-less agent was given the shell paragraph")
	}
}

// After the slim, the MEMORY.md section no longer carries the recall-tool
// comparison — that guidance lives in its own block, gated on the agent actually
// holding the recall tools. So the MEMORY.md section must never name a recall
// tool, even for an agent that holds one: the name belongs in the recall block,
// not duplicated into the pointer section above it.
func TestMemoryMDPrompt_DoesNotNameRecallTools(t *testing.T) {
	for _, canWrite := range []bool{true, false} {
		s := memoryMDPrompt(canWrite, "/tmp/proj", nil)
		for _, unwanted := range []string{"memory_recall", "project_memory_recall", "<prior_context>"} {
			if strings.Contains(s, unwanted) {
				t.Errorf("MEMORY.md section names %q (canWrite=%v); recall belongs in its own block", unwanted, canWrite)
			}
		}
	}

	// End to end: Note holds project_memory_recall only (2026-12-09), so its
	// assembled prompt names that tool — in the recall block, gated on
	// holding it, not in the MEMORY.md section above — and never names
	// memory_recall, which it does not hold.
	note := strings.Join(buildSystemPromptEntries(NoteAgent, "/proj", true, memoryFiles{}, 0, 0, "", -1, true, false), "\n\n")
	if !strings.Contains(note, "project_memory_recall") {
		t.Error("assembled Note prompt should name project_memory_recall, which it holds")
	}
	if strings.Contains(note, "memory_recall for THIS conversation") {
		t.Error("assembled Note prompt advertises session-scoped memory_recall, which it does not hold")
	}
}

// The batching examples were written from file_map and glob, which every agent
// exploring a codebase holds.
func TestParallelToolCallsPrompt_ExamplesMatchTheAgentsTools(t *testing.T) {
	prompt := parallelToolCallsPrompt(false)
	for _, want := range []string{"file_map", `"glob"`, "Batching is the default"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}

// codebase_map returns one directory level per call. An agent told only to
// "call codebase_map first" sees a handful of folder names, concludes the index
// is unhelpful and falls back to grep — having paid for the call and discarded
// the labels that were the answer. The prompt has to teach the descent.
func TestProjectIndexPromptTeachesTheDescent(t *testing.T) {
	for _, role := range []string{"build", "note", "subagent"} {
		prompt := projectIndexPrompt(role, true, true)

		for _, want := range []string{
			"one directory level per call", // what a single call actually returns
			"Navigate by the labels",       // how to choose where to go next
			`subdir`,                       // the mechanism
			"repeat until",                 // that it takes more than one call
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("projectIndexPrompt(%q) missing %q — the descent is not taught", role, want)
			}
		}

		// The workflow must show more than one map call, or it reads as
		// "map once, then read" and the descent never happens.
		if n := strings.Count(prompt, "codebase_map(subdir="); n < 2 {
			t.Errorf("projectIndexPrompt(%q) shows %d subdir calls in the workflow, want at least 2", role, n)
		}

		// Stale claims from the threshold design must not come back.
		for _, gone := range []string{"large folders are summarized", "labeled tree of the project"} {
			if strings.Contains(prompt, gone) {
				t.Errorf("projectIndexPrompt(%q) still claims %q, which no longer describes the tool", role, gone)
			}
		}
	}
}

// Three names (session directory / session dir / project root) denote the one
// session working directory, and "map" names three different tools — codebase_map
// finds files, file_map outlines one file, a bare read is intercepted into that
// outline. The section must say so in at most two sentences where the level is
// first described, or the agent conflates roots and maps.
func TestProjectIndexPromptDisambiguatesRootsAndMaps(t *testing.T) {
	for _, role := range []string{"build", "note", "subagent"} {
		prompt := projectIndexPrompt(role, true, true)
		for _, want := range []string{
			"session directory, the session dir and the project root name one place",
			"refuses to climb above",
			"three different things",
			"finds files",
			"outlines one file",
			"intercepted into that same outline",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("projectIndexPrompt(%q) missing %q — roots/maps are not disambiguated", role, want)
			}
		}
		// It belongs with the codebase_map level description, before the descent.
		level := strings.Index(prompt, "one directory level per call")
		disamb := strings.Index(prompt, "name one place")
		descent := strings.Index(prompt, "Navigate by the labels")
		if !(level >= 0 && level < disamb && disamb < descent) {
			t.Errorf("projectIndexPrompt(%q) disambiguation is not between the level description and the descent", role)
		}
	}
}

// The descent stops at "the files you want are listed", but exploration does
// not stop there: the first read routinely names a caller, a config key, a
// struct, or a test in an area not yet opened. Without a loop-back the workflow
// diagram's arrow order reads as one pass — descend, map, read, done — and the
// agent answers from the wrong package.
func TestProjectIndexPromptLoopsBackWhenAReadPointsElsewhere(t *testing.T) {
	for _, role := range []string{"build", "note", "subagent"} {
		prompt := projectIndexPrompt(role, true, true)

		for _, want := range []string{
			"The loop is not one pass",  // that exploration is iterative
			`go back to "codebase_map"`, // where it re-enters
			"run the flow again",        // and that the whole flow repeats
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("projectIndexPrompt(%q) missing %q — a read that points elsewhere never re-enters the map", role, want)
			}
		}

		// It belongs with the workflow diagram, which is the part read as a
		// single pass, not buried in the descent paragraph above it.
		workflow := prompt[strings.Index(prompt, "### Workflow"):strings.Index(prompt, "### Map a file before reading it")]
		if !strings.Contains(workflow, "The loop is not one pass") {
			t.Errorf("projectIndexPrompt(%q) loop-back clause is outside the workflow block", role)
		}
	}
}

// The index-status line is the first thing said about the tool in an indexed
// project, so it must not contradict the descent the main section teaches.
func TestIndexStatusPromptPointsAtTheDescent(t *testing.T) {
	live := indexStatusPrompt(237)
	if !strings.Contains(live, "subdir") {
		t.Errorf("indexed status line does not mention subdir: %q", live)
	}
	if strings.Contains(indexStatusPrompt(0), "descend") {
		t.Errorf("the empty-index line should not send the agent descending: %q", indexStatusPrompt(0))
	}
}

// The exploration flow is the same in every project: find the files, map all of
// them in one block, then read the ranges those maps printed in the next. The
// index decides only how the files are FOUND — the batching that follows is
// unconditional, and a file read one-per-round-trip is paid for on every step.
func TestExplorationIsMapThenBatchedReadsInEveryProject(t *testing.T) {
	for _, role := range []string{"build", "note", "subagent"} {
		p := projectIndexPrompt(role, true, true)
		for _, want := range []string{
			"## Mandatory: Explore Before You Read",
			"This is not conditional",
			"**map them all in one block**",
			"**read in the next block**",
			"one per file you expect to touch",
			"indexed or not",
		} {
			if !strings.Contains(p, want) {
				t.Errorf("projectIndexPrompt(%q) missing %q", role, want)
			}
		}

		// The flow is stated once, in the one mandatory section. A second copy
		// under its own heading is how the prompt grew six tellings of it.
		// The heading opens the block, so it carries no leading newline.
		if n := strings.Count(p, "## Mandatory:"); n != 1 {
			t.Errorf("projectIndexPrompt(%q) carries %d '## Mandatory:' headings, want 1", role, n)
		}
		if strings.Contains(p, "Mandatory: Explore in Batches") {
			t.Errorf("projectIndexPrompt(%q) still carries the second exploration section", role)
		}
	}

	// The empty-index line must keep the agent on that flow rather than drop
	// the whole section along with the map it cannot use.
	empty := indexStatusPrompt(0)
	for _, want := range []string{"glob and grep", "exploration flow as usual"} {
		if !strings.Contains(empty, want) {
			t.Errorf("empty-index status line missing %q", want)
		}
	}
}

// Step 2 tells the agent to explore; the batched shape it asks for is taught by
// projectIndexPrompt and parallelToolCallsPrompt, which the step names by
// reference. Repeating the calls inside the step made three copies of one rule,
// so the step defers instead of restating — and the pointer must not rot.
func TestProcessStepTwoPointsAtTheBatchingRules(t *testing.T) {
	p := codingAgentSystem()
	start := strings.Index(p, "2. **Explore before you write.**")
	end := strings.Index(p, "3. **Implement focused, minimal changes.**")
	if start < 0 || end <= start {
		t.Fatal("process list lost its exploration or implementation step")
	}

	step := p[start:end]
	if !strings.Contains(step, "following the rules above") {
		t.Error("exploration step no longer points at the rules that teach the batched calls")
	}

	// The rules it points at must keep the shape those words promise.
	rules := projectIndexPrompt("build", true, true) + parallelToolCallsPrompt(true)
	for _, want := range []string{
		`every "file_map" call, one per file you expect to touch`,
		`files=[{"path"`,
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("rules above step 2 no longer teach %q", want)
		}
	}
}

// The section used to lead with the prohibition — "most ambiguity is yours to
// resolve" — and an agent reading it reasoned its way out of asking at all,
// including for a quiz whose topic was the user's to give. The rule now leads,
// positively, and the find-it-out-yourself boundary is the qualifier on it. Both
// halves have to survive: the rule alone turns the tool into a crutch, the
// boundary alone is what the model already rejected.
func TestAskUserPrompt_LeadsWithTheRuleAndKeepsTheBoundary(t *testing.T) {
	p := askUserPrompt()

	for _, want := range []string{
		"rather than in prose", // the channel, not a last resort
		"quiz",                 // the interactive case the old text never contemplated
		"survey",
		"walk-through",
		"Ask everything you need in **one call**",
		"if you can find it out yourself, find it out", // the boundary, stated positively
		"source code",
		"showWhen", // the branching rule: a screen may depend on an earlier answer
	} {
		if !strings.Contains(p, want) {
			t.Errorf("askUserPrompt is missing %q", want)
		}
	}

	// The schema is the contract: options run 2-6 (internal/tool/ask_user.go,
	// minItems 2 / maxItems 6) and one call batches at most 5 questions
	// (maxItems 5). The guidance has to quote both, not a range the parameters
	// no longer hold.
	if !strings.Contains(p, "2-6") {
		t.Error("askUserPrompt still advertises 2-4 options; the schema allows 2-6")
	}
	if !strings.Contains(p, "at most 5 questions") {
		t.Error("askUserPrompt does not state the 5-question batch cap")
	}

	// The rule must come before the boundary, and the old prohibition text must
	// not lead — that ordering is the failure this fixes.
	rule := strings.Index(p, "rather than in prose")
	limit := strings.Index(p, "find it out yourself")
	if rule < 0 || limit < 0 || rule > limit {
		t.Errorf("the section does not lead with the rule before its limit (rule=%d limit=%d)", rule, limit)
	}
	if strings.Contains(p, "Most ambiguity is yours to resolve") {
		t.Error("the old prohibition opener is back, ahead of the rule")
	}
}

// An ask_user exchange steers the rest of the session, so the compaction
// guidance has to hold the questions and their answers apart from the general
// "what you established" material and require them never paraphrased. The
// teammates clause is conditional ("if you spawned teammates") because the
// section reaches agents that never spawn any, for whom the rule would be
// unfollowable.
func TestCompactContextPrompt_CarriesTheUserAnswersVerbatim(t *testing.T) {
	p := compactContextPrompt()

	for _, want := range []string{
		"ask_user",
		"Never Paraphrase",
		"the exact option or text the user replied with",
		"steer every step after them",
		"contract",
		"preserved as written",
		"will not report twice",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("compactContextPrompt is missing %q", want)
		}
	}

	// Conditional, so an agent that never spawns teammates is not handed a
	// rule it cannot carry out.
	if !strings.Contains(p, "if you spawned teammates") {
		t.Error("the teammates clause is not stated conditionally")
	}

	// The newest-steps tail: the summary covers everything before the kept
	// tail, and the tail is insurance that a second compaction sheds.
	for _, want := range []string{"keeping the newest few steps verbatim", "token budget", "The kept tail is insurance, not coverage"} {
		if !strings.Contains(p, want) {
			t.Errorf("compactContextPrompt is missing %q", want)
		}
	}
}

// The prompt must not send the agent to re-check files write and edit already
// checked: that is a round trip per touched file that finds nothing new.
func TestPromptDoesNotAskToRecheckEveryTouchedFile(t *testing.T) {
	prompt := parallelToolCallsPrompt(true)
	if strings.Contains(prompt, "on every file you touched") {
		t.Error("prompt still asks for check_syntax on every touched file")
	}
	if !strings.Contains(prompt, `already report syntax errors`) {
		t.Error("prompt does not say write and edit already check syntax")
	}
}

// A read-only agent has no write tool, so the pointer must not tell it to
// create the file it just reported missing.
func TestMemoryPointersAreRoleAwareWhenTheFileIsMissing(t *testing.T) {
	readOnly := memoryMDPrompt(false, "/tmp/proj", nil)
	if strings.Contains(readOnly, "Create one at the project root") {
		t.Error("read-only agent was told to create MEMORY.md with a write tool it lacks")
	}
	if !strings.Contains(readOnly, "No MEMORY.md was found for this working directory") {
		t.Error("read-only agent lost the no-file report")
	}

	agents := agentMDPrompt(false, "/tmp/proj", nil)
	if strings.Contains(agents, "with the write tool") {
		t.Error("read-only agent was told to create AGENTS.md with a write tool it lacks")
	}

	writable := memoryMDPrompt(true, "/tmp/proj", nil)
	if !strings.Contains(writable, "Create one at the project root") {
		t.Error("writable agent is not told where to create MEMORY.md")
	}
}

// The change description has to be asked for in the prompt as well as the
// schema: it is the only "why" a stale read shows the next agent, and an agent
// left to its own judgement writes a paragraph where three lines would do.
// The writable branch is the only place the write/edit rules reach the
// agent: it must carry the whole convention — the .ogcode/plans/ path, the
// session-keyed filename, the front-matter fields, the heading template and
// the update-in-place rule — because this prose is the mechanism (there is
// no save_plan tool; the agent writes with the ordinary tools).
func TestPlanDocumentsPrompt_WritableTeachesTheConvention(t *testing.T) {
	p := planDocumentsPrompt(true, "ses123")

	for _, want := range []string{
		"## Plan documents — save the plan, not just the reply",
		".ogcode/plans/",
		"ses123-<slug>.md",
		"ses123-auth-redesign.md",
		"title:",
		"session:",
		"status: active",
		"created:",
		"updated:",
		"## Goal & context",
		"## Approach",
		"## Decisions & why",
		"## Risks / open questions",
		"## Next steps",
		"update it in place",
		"Never a second copy",
		"status: superseded",
		"naming the saved or updated plan path",
		// The 2026-12-11 trigger: actionability, not effort. A plan is saved
		// when the turn leaves something the user or a future agent can act
		// on — even if short — and not on how many steps, files or streams
		// the turn had; fully closed turns need none. The effort proxies
		// from the first pass that day (≥3 intent steps, ≥2 files) are
		// banned below so they do not return.
		"leaves something for the user",
		"even if the work itself was short",
		"or another agent picks this up",
		"would they need the reasoning, the rejected alternatives, and the open decisions",
		"If you think or even suspect the user can act on or follow up this result, that is enough",
		"The size of the work does not decide this",
		"Default to saving",
		"If you are deciding whether the turn qualifies, save it",
		"Save nothing only for a fully closed, trivial or purely informational turn",
		"Timing: before the final reply, not after it",
		"do not treat a stated `update_intent` as satisfying this",
		"the chip is turn-scoped progress and dies with the turn",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("writable plan-documents section missing %q", want)
		}
	}
	// The old self-judged threshold and its wide-open escape hatch are gone:
	// "when a turn involves planning" alone let ordinary multi-step turns
	// talk themselves out of saving anything (2026-12-11), as did the
	// effort proxies tried later that day — step counts and file counts
	// measure how hard the agent worked, not whether the user can act on
	// the result, so a short review qualifies and a large closed change
	// may not.
	for _, gone := range []string{
		"When a turn involves planning",
		"Trivial turns — a lookup, a one-line answer, a single obvious change — save nothing",
		"Decide by what this turn observably did",
		"Save when any of these is true",
		"three or more steps",
		"two or more files, packages or areas",
	} {
		if strings.Contains(p, gone) {
			t.Errorf("plan-documents section still carries the vague trigger %q", gone)
		}
	}
}

// A read-only agent cannot create or edit a plan file, so its section is a
// pointer only: where plans live, how to use one that exists, and the
// prohibition. The writable save teach ("Default to saving", the timing
// rule, the session-keyed naming) must not reach it — an instruction to
// save that ends by forbidding the save is the confusion this pins against.
func TestPlanDocumentsPrompt_ReadOnlyForbidsWriting(t *testing.T) {
	p := planDocumentsPrompt(false, "ses123")

	if !strings.Contains(p, ".ogcode/plans/") {
		t.Error("read-only branch must still name the plans folder")
	}
	if !strings.Contains(p, "do not create or modify plan documents") {
		t.Errorf("read-only branch must forbid writing:\n%s", p)
	}
	if !strings.Contains(p, "## Plan documents — check before planning") {
		t.Errorf("read-only branch must use the pointer-only heading:\n%s", p)
	}
	for _, banned := range []string{"update it in place", "Front-matter", "Default to saving", "before the final reply", "ses123-<slug>"} {
		if strings.Contains(p, banned) {
			t.Errorf("read-only branch carries write rule %q:\n%s", banned, p)
		}
	}
}

// The session key is what makes a plan traceable to its conversation. With
// no key (a prompt built outside a session) the section degrades to the
// placeholder form rather than naming a session the turn does not have.
func TestPlanDocumentsPrompt_NoSessionKeyUsesPlaceholder(t *testing.T) {
	p := planDocumentsPrompt(true, "")
	if !strings.Contains(p, "<session-key>-<slug>.md") {
		t.Errorf("no-key branch must name the placeholder form:\n%s", p)
	}
}

// TestBuildSystemPrompt_PlanDocumentsScope pins who carries the plan-
// documents section. It rides inside the project-scoped block, like the
// memory pointers: Build and Note get it (Note read-only — it holds no
// write tool), the other code-facing Subagent gets the read-only branch,
// and utility agents that never see project context never see it.
func TestBuildSystemPrompt_PlanDocumentsScope(t *testing.T) {
	entries := func(a Agent) string {
		return strings.Join(buildSystemPromptEntries(a, "/tmp/proj", false, discoverMemoryFiles("/tmp/proj", "ses_scope"), 0, 0, "", -1, true, false), "\n\n")
	}

	build := entries(BuildAgent)
	if !strings.Contains(build, "## Plan documents") {
		t.Error("Build must carry the plan-documents section")
	}
	if !strings.Contains(build, "ses_scope-<slug>.md") {
		t.Error("Build's section must name files by the root session key")
	}

	for _, a := range []Agent{NoteAgent, SubagentAgent} {
		p := entries(a)
		if !strings.Contains(p, "## Plan documents") {
			t.Errorf("%s should carry the read-only plan-documents section", a.ID)
			continue
		}
		if strings.Contains(p, "update it in place") {
			t.Errorf("%s holds no write tool but got write rules", a.ID)
		}
	}

	for _, a := range []Agent{IndexAgent, MemoryRecallAgent} {
		if p := entries(a); strings.Contains(p, "Plan documents") {
			t.Errorf("%s is not project-scoped and must not carry plan documents", a.ID)
		}
	}
}

func TestParallelToolCallsPrompt_AsksForAShortChangeDescription(t *testing.T) {
	writer := parallelToolCallsPrompt(true)
	for _, want := range []string{`"description"`, "three or four lines at most", "stale read"} {
		if !strings.Contains(writer, want) {
			t.Errorf("writer prompt missing %q", want)
		}
	}
	// Read-only agents have no write or edit, so they must not be told to send
	// a field no tool they hold accepts.
	if strings.Contains(parallelToolCallsPrompt(false), "three or four lines at most") {
		t.Error("read-only prompt asks for a change description it cannot send")
	}
}
