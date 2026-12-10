package note

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ListDisk returns every .md file under <directory>/.ogcode/notes/ that the
// store does not already know (its id has no row), newest first. The Wiki
// merges this with the stored notes so a page written by hand — or left
// behind by a tool run outside the server — is still reachable. A missing
// notes directory is an empty list, not an error.
//
// Only the head of each file is read for its title (the first H1, falling
// back to the file name); the word count scans the whole file but the file
// must be markdown the user keeps in their own wiki folder, and pathological
// sizes are refused rather than read whole. Symlinked files pointing
// outside the notes directory are skipped, mirroring the doc viewer's
// escape rule.
func ListDisk(directory string) ([]DiskNote, error) {
	dir := filepath.Join(directory, ".ogcode", "notes")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	root, rootErr := filepath.EvalSymlinks(dir)
	if rootErr != nil {
		root = dir
	}

	var out []DiskNote
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(full)
			if err != nil || (target != root && !strings.HasPrefix(target, root+string(filepath.Separator))) {
				continue
			}
		}
		if info.Size() > 8<<20 {
			continue
		}
		body, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		out = append(out, DiskNote{
			Path:      full,
			Title:     diskTitle(string(body), e.Name()),
			WordCount: len(strings.Fields(string(body))),
			SizeBytes: info.Size(),
			UpdatedAt: info.ModTime().UnixMilli(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out, nil
}

// diskTitle extracts the first H1 from a markdown body, falling back to the
// file name without its extension.
func diskTitle(content, filename string) string {
	for _, line := range strings.SplitN(content, "\n", 40) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			if t := strings.TrimSpace(strings.TrimPrefix(line, "# ")); t != "" {
				return t
			}
		}
	}
	return strings.TrimSuffix(filename, filepath.Ext(filename))
}
