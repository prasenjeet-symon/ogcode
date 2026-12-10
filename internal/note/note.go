package note

import (
	"path/filepath"
	"time"
)

const (
	StatusGenerating = "generating"
	StatusDone       = "done"
	StatusError      = "error"

	SourceAI     = "ai"
	SourceManual = "manual"
)

// FilePath is where this note's markdown lives on disk: the store writes
// every note (AI or manual) to <directory>/.ogcode/notes/<id>.md.
func (n *Note) FilePath() string {
	if n.Directory == "" || n.ID == "" {
		return ""
	}
	return filepath.Join(n.Directory, ".ogcode", "notes", n.ID+".md")
}

// DiskNote is a markdown file found under .ogcode/notes/ that has no row in
// the note table — written by hand, left by an older build, or restored
// from a backup. The Wiki lists these alongside stored notes so every
// markdown file in the folder is reachable, not only the ones the store
// knows about.
type DiskNote struct {
	Path      string `json:"path"`
	Title     string `json:"title"`
	WordCount int    `json:"wordCount"`
	SizeBytes int64  `json:"sizeBytes"`
	UpdatedAt int64  `json:"updatedAt"`
}

type Note struct {
	ID        string `json:"id"`
	Directory string `json:"directory"`
	Title     string `json:"title"`
	Query     string `json:"query"`
	Content   string `json:"content"`
	SessionID string `json:"sessionId,omitempty"`
	Status    string `json:"status"`
	Source    string `json:"source"`
	Version   int    `json:"version"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

type NoteVersion struct {
	ID        string `json:"id"`
	NoteID    string `json:"noteId"`
	Version   int    `json:"version"`
	Content   string `json:"content"`
	CreatedAt int64  `json:"createdAt"`
}

func Now() int64 {
	return time.Now().UnixMilli()
}
