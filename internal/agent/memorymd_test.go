package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/memfile"
)

func TestMemoryMDPaths_NoFiles(t *testing.T) {
	dir := t.TempDir()
	if got := memoryMDPaths(dir); len(got) != 0 {
		t.Errorf("expected no paths, got %v", got)
	}
}

// The closest MEMORY.md is the most specific one, so the order is outermost
// first and the project's own file comes last — the order the prompt states.
func TestMemoryMDPaths_WalksUpRootToLeaf(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	rootPath := filepath.Join(root, "MEMORY.md")
	projectPath := filepath.Join(project, "MEMORY.md")
	mustWrite(t, rootPath, "Root memory.")
	mustWrite(t, projectPath, "Project memory.")

	got := memoryMDPaths(project)
	if len(got) != 2 || got[0] != rootPath || got[1] != projectPath {
		t.Errorf("want root-to-leaf [%s %s], got %v", rootPath, projectPath, got)
	}
}

// HISTORY.md and HOWTO.md are discovered root-to-leaf like MEMORY.md, so a
// nested project gets its closest file's pointer — not a root-only constant.
func TestHistoryHowToMDPaths_WalkUpRootToLeaf(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	rootHistory := filepath.Join(root, "HISTORY.md")
	projectHistory := filepath.Join(project, "HISTORY.md")
	rootHowTo := filepath.Join(root, "HOWTO.md")
	projectHowTo := filepath.Join(project, "HOWTO.md")
	mustWrite(t, rootHistory, "Root history.")
	mustWrite(t, projectHistory, "Project history.")
	mustWrite(t, rootHowTo, "Root howto.")
	mustWrite(t, projectHowTo, "Project howto.")

	got := discoverMemoryFiles(project, "ses_hist")
	if len(got.historyMD) != 2 || got.historyMD[0] != rootHistory || got.historyMD[1] != projectHistory {
		t.Errorf("historyMD = %v, want root-to-leaf [%s %s]", got.historyMD, rootHistory, projectHistory)
	}
	if len(got.howToMD) != 2 || got.howToMD[0] != rootHowTo || got.howToMD[1] != projectHowTo {
		t.Errorf("howToMD = %v, want root-to-leaf [%s %s]", got.howToMD, rootHowTo, projectHowTo)
	}
}

func TestDiscoverMemoryFiles_NoHistoryOrHowTo(t *testing.T) {
	got := discoverMemoryFiles(t.TempDir(), "ses_empty2")
	if len(got.historyMD) != 0 || len(got.howToMD) != 0 {
		t.Errorf("a directory with no HISTORY.md/HOWTO.md must discover none; got %v / %v", got.historyMD, got.howToMD)
	}
}

// discoverMemoryFiles is the one call the loop makes: project instructions,
// long-term memory, and the per-session path — paths only, never contents.
func TestDiscoverMemoryFiles_CollectsAllThreeStores(t *testing.T) {
	dir := t.TempDir()
	agentPath := filepath.Join(dir, "AGENTS.md")
	memoryPath := filepath.Join(dir, "MEMORY.md")
	mustWrite(t, agentPath, "PROJECT INSTRUCTION BODY")
	mustWrite(t, memoryPath, "LONG TERM MEMORY BODY")
	const key = "ses_01M269J8TEST"

	got := discoverMemoryFiles(dir, key)
	if len(got.agentMD) != 1 || got.agentMD[0] != agentPath {
		t.Errorf("agentMD = %v, want [%s]", got.agentMD, agentPath)
	}
	if len(got.memoryMD) != 1 || got.memoryMD[0] != memoryPath {
		t.Errorf("memoryMD = %v, want [%s]", got.memoryMD, memoryPath)
	}
	if want := memfile.SessionMemoryRelPath(dir, key); got.sessionMD != want {
		t.Errorf("sessionMD = %q, want %q even when the file does not exist yet", got.sessionMD, want)
	}
}

// browser.md discovery mirrors MEMORY.md (walk up, outermost first) plus
// the global ~/.ogcode/browser.md as the outermost store — deduped when the
// walk already passed through the home directory.
func TestBrowserMDPaths_WalksUpAndIncludesGlobal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	project := filepath.Join(home, "proj")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".ogcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	globalPath := filepath.Join(home, ".ogcode", "browser.md")
	projectPath := filepath.Join(project, "browser.md")
	mustWrite(t, globalPath, "Global learnings.")
	mustWrite(t, projectPath, "Project learnings.")

	got := browserMDPaths(project)
	if len(got) != 2 || got[0] != globalPath || got[1] != projectPath {
		t.Errorf("want [global project] %v, got %v", []string{globalPath, projectPath}, got)
	}
}

func TestBrowserMDPaths_NoFiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if got := browserMDPaths(t.TempDir()); len(got) != 0 {
		t.Errorf("expected no paths, got %v", got)
	}
}

// A project with none of the files still gets the session path: it is where the
// writable agent is told to create the file.
func TestDiscoverMemoryFiles_NoProjectFiles(t *testing.T) {
	dir := t.TempDir()
	const key = "ses_empty"

	got := discoverMemoryFiles(dir, key)
	if len(got.agentMD) != 0 || len(got.memoryMD) != 0 {
		t.Errorf("a directory with no memory files must discover none; got %+v", got)
	}
	if got.sessionMD == "" {
		t.Error("sessionMD must name the path the agent can create")
	}
}
