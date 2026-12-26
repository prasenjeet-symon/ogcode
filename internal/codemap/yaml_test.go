package codemap

import "testing"

const yamlSource = `# Build settings.
version: 2

# Release targets.
builds:
  - id: app
    goos:
      - linux
      - darwin

# Steps for CI.
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        name: Checkout
        with:
          fetch-depth: 0
`

func TestOutlineYAML(t *testing.T) {
	fm, err := Outline(write(t, "ci.yml", yamlSource))
	if err != nil {
		t.Fatal(err)
	}
	if fm.Lang != "yaml" || fm.Fallback || fm.ParseError {
		t.Fatalf("lang=%q fallback=%v parseError=%v, want yaml, parsed cleanly", fm.Lang, fm.Fallback, fm.ParseError)
	}

	cases := []struct {
		name, at   string
		start, end int
		depth      int
		sig, doc   string
	}{
		{"version", "version", 1, 2, 0, "version: 2", "Build settings."},
		{"builds", "builds", 4, 9, 0, "builds:", "Release targets."},
		{"id", "id", 6, 6, 1, "id: app", ""},
		{"goos", "goos", 7, 9, 1, "goos:", ""},
		// The comment above jobs sits after a sequence and is absorbed into
		// it by the grammar; it must belong to jobs, not to builds.
		{"jobs", "jobs", 11, 19, 0, "jobs:", "Steps for CI."},
		{"build", "build", 13, 19, 1, "build:", ""},
		{"runs-on", "runs-on", 14, 14, 2, "runs-on: ubuntu-latest", ""},
		{"steps", "steps", 15, 19, 2, "steps:", ""},
		{"uses", "uses", 16, 16, 3, "uses: actions/checkout@v4", ""},
		{"name", "name", 17, 17, 3, "name: Checkout", ""},
		{"with", "with", 18, 19, 3, "with:", ""},
		{"fetch-depth", "fetch-depth", 19, 19, 4, "fetch-depth: 0", ""},
	}
	for _, c := range cases {
		s := find(t, fm, c.at)
		if s.StartLine != c.start || s.EndLine != c.end || s.Depth != c.depth || s.Signature != c.sig || s.Doc != c.doc {
			t.Errorf("%s = %d-%d depth %d %q doc %q, want %d-%d depth %d %q doc %q",
				c.name, s.StartLine, s.EndLine, s.Depth, s.Signature, s.Doc, c.start, c.end, c.depth, c.sig, c.doc)
		}
	}
}

// YAML is for the outline only: check_syntax stays on the template-aware
// yaml.v3 validator, which handles the Jinja/Go templates a workflow carries.
func TestYAMLIsNotSyntaxChecked(t *testing.T) {
	for _, name := range []string{"x.yaml", "x.yml"} {
		if lookup(name) != nil {
			t.Errorf("%s resolves to a checked grammar", name)
		}
		if lookupForOutline(name) == nil {
			t.Errorf("%s has no outline grammar", name)
		}
		if validatorFor(name) == nil {
			t.Errorf("%s lost its yaml.v3 validator", name)
		}
	}
}
