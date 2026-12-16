package agent

import (
	"os"
	"path/filepath"

	"github.com/prasenjeet-symon/ogcode/internal/memfile"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

const memoryMDFilename = "MEMORY.md"

const browserMDFilename = "browser.md"

const historyMDFilename = "HISTORY.md"

const howToMDFilename = "HOWTO.md"

// memoryFiles is what the prompt discovers about the project's memory
// documents: where they live, never what they say. The prompt lists these
// paths and the agent opens them with file_map and read, so editing a memory
// file no longer rewrites the cached system prompt.
//
// Discovery still runs once per turn: a file appearing or disappearing is
// exactly the event the pointer has to report, and it is rare. Content changes
// do not touch the path list.
type memoryFiles struct {
	agentMD   []string
	memoryMD  []string
	browserMD []string
	historyMD []string
	howToMD   []string
	sessionMD string
	// sessionKey is the ROOT session's key the sessionMD path was built
	// from. planDocumentsPrompt names plan files by it, so it rides along
	// with the path it produced rather than being re-derived.
	sessionKey string
}

// discoverMemoryFiles resolves the kinds of memory file for dir.
// sessionKey is the ROOT session's key (see sessionMemoryKey), so a teammate
// shares its parent conversation's file.
func discoverMemoryFiles(dir, sessionKey string) memoryFiles {
	return memoryFiles{
		agentMD:    agentMDPaths(dir),
		memoryMD:   memoryMDPaths(dir),
		browserMD:  browserMDPaths(dir),
		historyMD:  walkUpPaths(dir, historyMDFilename),
		howToMD:    walkUpPaths(dir, howToMDFilename),
		sessionMD:  memfile.SessionMemoryRelPath(dir, sessionKey),
		sessionKey: sessionKey,
	}
}

// sessionMemoryKey returns the id a session's memory file is keyed by. When
// the resolver says this session is a teammate, that is the root session —
// the user-facing conversation the tree serves — so the whole conversation,
// the parent session and the teammates it spawned, share one file. Otherwise
// it is the session's own id.
func sessionMemoryKey(sessionID session.SessionID, resolver func(session.SessionID) (session.SessionID, string)) string {
	if resolver != nil {
		if root, _ := resolver(sessionID); root != "" {
			return string(root)
		}
	}
	return string(sessionID)
}

// memoryMDPaths walks from dir up to the filesystem root collecting MEMORY.md
// paths, root-to-leaf (outermost first). As with agentMDPaths the files are not
// read: a change to MEMORY.md's contents must not rewrite the cached prompt.
func memoryMDPaths(dir string) []string {
	var paths []string

	current := dir
	for {
		candidate := filepath.Join(current, memoryMDFilename)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			paths = append(paths, candidate)
		}

		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}

	// Reverse to get root-to-leaf order
	for i, j := 0, len(paths)-1; i < j; i, j = i+1, j-1 {
		paths[i], paths[j] = paths[j], paths[i]
	}

	return paths
}

// browserMDPaths walks from dir up to the filesystem root collecting
// browser.md paths, root-to-leaf (outermost first), exactly as
// memoryMDPaths does — plus the global ~/.ogcode/browser.md as the
// outermost store, deduped against the walk (a walk that already passed
// through the home directory must not list it twice), so per-site
// learnings shared across projects sit below any project file and the
// closest file wins.
func browserMDPaths(dir string) []string {
	paths := walkUpPaths(dir, browserMDFilename)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		global := filepath.Join(home, ".ogcode", browserMDFilename)
		found := false
		for _, p := range paths {
			if p == global {
				found = true
				break
			}
		}
		if !found {
			if info, err := os.Stat(global); err == nil && !info.IsDir() {
				paths = append([]string{global}, paths...)
			}
		}
	}
	return paths
}

// walkUpPaths collects every <name> from dir up to the filesystem root,
// root-to-leaf (outermost first), without reading any of them.
func walkUpPaths(dir, name string) []string {
	var paths []string
	current := dir
	for {
		candidate := filepath.Join(current, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			paths = append(paths, candidate)
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	for i, j := 0, len(paths)-1; i < j; i, j = i+1, j-1 {
		paths[i], paths[j] = paths[j], paths[i]
	}
	return paths
}
