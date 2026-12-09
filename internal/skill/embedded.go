package skill

import (
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
)

// embeddedFS holds the built-in skills. Each lives at
// embedded/<name>/SKILL.md — the same directory shape a skill on disk has —
// so a built-in is edited, reviewed and outlined exactly like a disk skill:
// file_map on the .md file returns its heading outline, and read ranges pull
// one section at a time instead of the whole body. Keep the bodies here, not
// in Go string literals: a raw string in this file is one opaque declaration
// to the mapper, and every backtick in the prose needs splicing.
//
//go:embed embedded/*/SKILL.md
var embeddedFS embed.FS

// embeddedNames lists the built-in skill directory names in registration
// order (lowest precedence first). The directory names are the embedded
// skills' identities: each must match its SKILL.md frontmatter name.
var embeddedNames = []string{"ogcode-knowledge", "update-ogcode", "browser-takeover", "mobile-emulator-control"}

var (
	embeddedOnce sync.Once
	embedded     []Skill
	embeddedErrs []error
)

// Embedded returns the built-in skills, parsed once per process.
func Embedded() ([]Skill, []error) {
	embeddedOnce.Do(func() {
		for _, name := range embeddedNames {
			// parseContent rather than Parse: a built-in has no directory on
			// disk for the name to match, but it is held to every other rule a
			// disk skill is. Dir stays empty, which is also the signal that
			// nothing ships beside it.
			data, err := fs.ReadFile(embeddedFS, "embedded/"+name+"/SKILL.md")
			if err != nil {
				embeddedErrs = append(embeddedErrs, fmt.Errorf("built-in skill %q: %w", name, err))
				continue
			}
			s, err := parseContent(data)
			if err != nil {
				embeddedErrs = append(embeddedErrs, fmt.Errorf("built-in skill %q: %w", name, err))
				continue
			}
			if s.Name != name {
				embeddedErrs = append(embeddedErrs, fmt.Errorf("built-in skill %q: frontmatter name %q does not match its directory", name, s.Name))
				continue
			}
			s.Source = SourceEmbedded
			embedded = append(embedded, s)
		}
		if err := checkEmbeddedCoverage(); err != nil {
			embeddedErrs = append(embeddedErrs, err)
		}
	})
	return embedded, embeddedErrs
}

// checkEmbeddedCoverage fails loudly when a SKILL.md is added under
// embedded/ without being named in embeddedNames (or named there without a
// file, which ReadFile already reports): the embed pattern would otherwise
// ship a skill nobody registers, silently. Registration order stays the
// explicit list's, so the check only reports, never reorders.
func checkEmbeddedCoverage() error {
	entries, err := fs.ReadDir(embeddedFS, "embedded")
	if err != nil {
		return fmt.Errorf("built-in skills: %w", err)
	}
	known := make(map[string]bool, len(embeddedNames))
	for _, n := range embeddedNames {
		known[n] = true
	}
	var stray []string
	for _, e := range entries {
		if e.IsDir() && !known[e.Name()] {
			stray = append(stray, e.Name())
		}
	}
	if len(stray) == 0 {
		return nil
	}
	sort.Strings(stray)
	return fmt.Errorf("built-in skills: embedded/%s shipped but not listed in embeddedNames (add the name to register it)", strings.Join(stray, ", "))
}
