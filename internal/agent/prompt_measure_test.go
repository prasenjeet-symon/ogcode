package agent

import (
	"os"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/memfile"
)

// TestMeasurePromptSizes is an inspection harness, not an assertion: it prints
// the byte size of every system-prompt building block in the agent package so
// a compression pass can be measured section by section. It skips unless
// OGCODE_MEASURE_PROMPTS is set because some sections depend on the host
// (LaTeX detection, OS).
//
//	OGCODE_MEASURE_PROMPTS=1 go test ./internal/agent -run TestMeasurePromptSizes -v
//
// The assembled per-agent dump is TestDumpFullSystemPrompt's job; this covers
// the individual blocks and helper prompts that are not part of that dump.
func TestMeasurePromptSizes(t *testing.T) {
	if os.Getenv("OGCODE_MEASURE_PROMPTS") == "" {
		t.Skip("set OGCODE_MEASURE_PROMPTS=1 to print prompt block sizes")
	}
	type row struct {
		name string
		text string
	}
	rows := []row{
		{"BuildAgent.System", BuildAgent.System},
		{"NoteAgent.System", NoteAgent.System},
		{"NoteAgent.FinalInstruction", NoteAgent.FinalInstruction},
		{"IndexAgent.System", IndexAgent.System},
		{"SubagentAgent.System", SubagentAgent.System},
		{"SubagentAgent.FinalInstruction", SubagentAgent.FinalInstruction},
		{"MemoryRecallAgent.System", MemoryRecallAgent.System},
		{"MemoryRecallAgent.FinalInstruction", MemoryRecallAgent.FinalInstruction},
		{"boardPrompt", boardPrompt()},
		{"projectIndexPrompt(build,true,true)", projectIndexPrompt("build", true, true)},
		{"projectIndexPrompt(note,true,true)", projectIndexPrompt("note", true, true)},
		{"projectIndexPrompt(subagent,false,true)", projectIndexPrompt("subagent", false, true)},
		{"deepSearchPrompt(build)", deepSearchPrompt("build")},
		{"deepSearchPrompt(note)", deepSearchPrompt("note")},
		{"deepSearchPrompt(subagent)", deepSearchPrompt("subagent")},
		{"browserSteerPrompt(granted)", browserSteerPrompt("build", 10, true)},
		{"browserSteerPrompt(no grant)", browserSteerPrompt("build", 0, true)},
		{"browserMDPointer", browserMDPointer([]string{"browser.md"})},
		{"indexStatusPrompt(3705)", indexStatusPrompt(3705)},
		{"memoryCheckPrompt(build)", memoryCheckPrompt("build")},
		{"memoryCheckPrompt(note)", memoryCheckPrompt("note")},
		{"memoryCheckPrompt(subagent)", memoryCheckPrompt("subagent")},
		{"agentMDPrompt(write)", agentMDPrompt(true, ".", []string{"AGENT.md"}, "build")},
		{"agentMDPrompt(read)", agentMDPrompt(false, ".", []string{"AGENT.md"}, "note")},
		{"memoryMDPrompt(write)", memoryMDPrompt(true, ".", []string{"MEMORY.md"}, "build")},
		{"memoryMDPrompt(read)", memoryMDPrompt(false, ".", []string{"MEMORY.md"}, "subagent")},
		{"sessionMemoryPrompt(write)", sessionMemoryPrompt(true, ".ogcode/memory/sessions/x.md")},
		{"sessionMemoryPromptFor(note)", sessionMemoryPromptFor("note", false, ".ogcode/memory/sessions/x.md")},
		{"headlessSessionMemoryPrompt", headlessSessionMemoryPrompt(".ogcode/memory/sessions/x.md")},
		{"historyMDPrompt(write)", historyMDPrompt(true, ".", []string{"HISTORY.md"})},
		{"howToMDPrompt(write)", howToMDPrompt(true, ".", []string{"HOWTO.md"})},
		{"planDocumentsPrompt(write)", planDocumentsPrompt(true, "ses_key")},
		{"planDocumentsPrompt(read)", planDocumentsPrompt(false, "ses_key")},
		{"headlessPlanDocumentsPrompt", headlessPlanDocumentsPrompt()},
		{"markdownCapabilitiesPrompt(build)", markdownCapabilitiesPrompt(true, false)},
		{"markdownCapabilitiesPrompt(note)", markdownCapabilitiesPrompt(false, true)},
		{"decisionSummaryPrompt", decisionSummaryPrompt()},
		{"osEnvPrompt(sh)", osEnvPrompt(true)},
		{"latexInfoPrompt", latexInfoPrompt()},
		{"publicServingPrompt", publicServingPrompt("/repo")},
		{"previewServingPrompt", previewServingPrompt("preview.localhost:7819")},
		{"serverURLPrompt", serverURLPrompt("http://localhost:7819")},
		{"viewportPrompt", viewportPrompt(1710, 989)},
		{"untrustedContentPrompt(build)", untrustedContentPrompt(true, true, true)},
		{"untrustedContentPrompt(note)", untrustedContentPrompt(true, true, false, untrustedContext{source: "the query you were given"})},
		{"untrustedContentPrompt(index)", untrustedContentPrompt(false, false, false, untrustedContext{source: "the indexing request and the page keyword corpora in your input"})},
		{"parallelToolCallsPrompt(build)", parallelToolCallsPrompt(true)},
		{"parallelToolCallsPrompt(note)", parallelToolCallsPrompt(false, true)},
		{"parallelToolCallsPrompt(subagent)", parallelToolCallsPrompt(false)},
		{"systemReminderPrompt", systemReminderPrompt()},
		{"projectNotesPromptFor(write+note)", projectNotesPromptFor(true, true)},
		{"projectNotesPromptFor(read)", projectNotesPromptFor(false, false)},
		{"noPackageManagerDirsPrompt", noPackageManagerDirsPrompt()},
		{"modelFamilyStylePrompt(openai)", modelFamilyStylePrompt("openai")},
		{"modelFamilyStylePrompt(gemini)", modelFamilyStylePrompt("gemini")},
		{"modelFamilyStylePrompt(local)", modelFamilyStylePrompt("local")},
		{"modelFamilyStylePrompt(generic)", modelFamilyStylePrompt("generic")},
		{"compactContextPrompt", compactContextPrompt()},
		{"updateIntentPrompt(tt)", updateIntentPrompt(true, true)},
		{"updateIntentPrompt(tf)", updateIntentPrompt(true, false)},
		{"updateIntentPrompt(ft)", updateIntentPrompt(false, true)},
		{"updateIntentPrompt(ff)", updateIntentPrompt(false, false)},
		{"askUserPrompt", askUserPrompt()},
		{"turnSummarySystemPrompt", turnSummarySystemPrompt},
		{"riskGateSystem", riskGateSystem},
		{"visionTranscribeSystem", visionTranscribeSystem},
		{"visionDescribeSystem", visionDescribeSystem},
		{"visionAnswerSystem", visionAnswerSystem},
		{"audioTranscribeSystem", audioTranscribeSystem},
		{"audioAnswerSystem", audioAnswerSystem},
		{"audioTranscribeOverTranscriptSystem", audioTranscribeOverTranscriptSystem},
		{"audioAnswerOverTranscriptSystem", audioAnswerOverTranscriptSystem},
		{"videoDescribeSystem", videoDescribeSystem},
		{"videoAnswerSystem", videoAnswerSystem},
		{"videoTranscribeSystem", videoTranscribeSystem},
		{"videoReduceSystem", videoReduceSystem},
		{"searchRankSystem+boundary", searchRankSystem},
		{"searchSynthesizeSystem+boundary", searchSynthesizeSystem},
		{"memfile.SummarySystemPrompt", memfile.SummarySystemPrompt},
		{"intentRouteSystem", intentRouteSystem},
		{"capabilityRouteSystem", capabilityRouteSystem},
	}
	total := 0
	for _, r := range rows {
		t.Logf("%6d  %s", len(r.text), r.name)
		total += len(r.text)
	}
	t.Logf("%6d  TOTAL (sum of rows; overlaps exist)", total)
}
