package codemap

import (
	"embed"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	tsdart "github.com/UserNobody14/tree-sitter-dart/bindings/go"
	tshcl "github.com/tree-sitter-grammars/tree-sitter-hcl/bindings/go"
	ts "github.com/tree-sitter/go-tree-sitter"
	tscs "github.com/tree-sitter/tree-sitter-c-sharp/bindings/go"
	tsc "github.com/tree-sitter/tree-sitter-c/bindings/go"
	tscpp "github.com/tree-sitter/tree-sitter-cpp/bindings/go"
	tscss "github.com/tree-sitter/tree-sitter-css/bindings/go"
	tsgo "github.com/tree-sitter/tree-sitter-go/bindings/go"
	tshtml "github.com/tree-sitter/tree-sitter-html/bindings/go"
	tsjava "github.com/tree-sitter/tree-sitter-java/bindings/go"
	tsphp "github.com/tree-sitter/tree-sitter-php/bindings/go"
	tspy "github.com/tree-sitter/tree-sitter-python/bindings/go"
	tsrs "github.com/tree-sitter/tree-sitter-rust/bindings/go"

	tssql "github.com/prasenjeet-symon/ogcode/internal/codemap/grammars/sql"
	tssw "github.com/prasenjeet-symon/ogcode/internal/codemap/grammars/swift"
	tsyaml "github.com/tree-sitter-grammars/tree-sitter-yaml/bindings/go"
	tsts "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
)

//go:embed queries/*.scm
var queryFS embed.FS

// language binds a file extension to a tree-sitter grammar and the outline
// query run against it.
//
// The grammar and the compiled query are built once on first use and shared
// from then on. Compiling a query means parsing the .scm and building the
// pattern automaton, which is far more expensive than the parse it serves; a
// *ts.Query is only mutated by DisableCapture/DisablePattern, which this
// package never calls, so sharing one across goroutines is safe. The mutable
// half of matching lives in the per-call *ts.QueryCursor.
type language struct {
	// name is what the outline header reports.
	name string
	// newLang returns the grammar. Held as a func so the CGO grammar is only
	// touched for files that actually need it.
	newLang func() *ts.Language
	// queryFile names the .scm under queries/.
	queryFile string
	// commentKinds lists the node kinds that hold a doc comment. docStart()
	// walks preceding siblings of these kinds to pull a declaration's doc
	// comment into its line range. Most grammars name one kind; Rust splits
	// line and block comments into two.
	commentKinds []string
	// attrKind names a node that precedes a declaration as a sibling and
	// belongs to it — Rust's attribute_item. It sits between the doc comment
	// and the declaration it annotates, so without skipping over it the comment
	// walk stops at the attribute and every annotated item loses its doc.
	// Python's decorators nest instead, and use wrapperKind.
	attrKind string
	// wrapperKind names a node that wraps a declaration and carries part of its
	// range — Python's decorated_definition. The queries capture the inner
	// definition, because that is what holds the name and the signature, so
	// without this a decorated declaration would start below its decorators.
	// Empty for grammars where no such wrapper exists.
	wrapperKind string
	// trailingBodyKind names a node that follows a declaration as a sibling and
	// holds the body belonging to it — Dart's function_body. It is the mirror of
	// attrKind: where an attribute sits above the declaration and widens its
	// range upward, this sits below and widens it downward.
	//
	// Without it a Dart symbol's range covers its signature line and stops. The
	// range is what a reader hands to read(), so a method would come back
	// without the code inside it — the one thing the range exists to deliver.
	trailingBodyKind string
	// xmlDocs marks a language whose doc comments are XML rather than prose —
	// C# and the /// <summary> convention. Without it the excerpt spends its
	// budget on markup instead of on the sentence the markup wraps.
	xmlDocs bool
	// docstrings marks a language that documents a declaration from the inside,
	// with a string literal at the top of its body, rather than with a comment
	// above it. docStart finds nothing in such a language; docstringOf does.
	docstrings bool
	// localScopeKind names the node that holds a function's body — C's
	// compound_statement. A capture inside one is dropped. C's file-scope
	// patterns have to reach into preprocessor conditionals, and a conditional
	// can also sit inside a function, where the same patterns would list the
	// function's locals.
	localScopeKind string
	// trailingComments marks a grammar that parks a comment following a block
	// collection inside the collection's own subtree rather than as a sibling
	// of the next declaration. The YAML grammar does this: a comment sitting
	// above the next key after a mapping or sequence parses as the previous
	// pair's trailing child. When set, buildSymbol excludes such trailing
	// comments from the previous pair's range, and docStart walks them back out
	// to attach them to the pair they document.
	trailingComments bool
	// parseErrorNote, when set, replaces the generic "the file has syntax
	// errors" note under a map that hit one. SQL sets it: its grammar is
	// Postgres-shaped, so valid SQLite and MySQL syntax (trigger bodies, FTS5,
	// CREATE DOMAIN) reports as a grammar error, and the generic note would
	// describe a dialect difference as a mistake in the file.
	parseErrorNote string

	langOnce sync.Once
	lang     *ts.Language

	once  sync.Once
	query *ts.Query
	err   error
}

// registry maps lowercased file extension to its language.
//
// Adding a language is an entry here plus a queries/<lang>.scm; everything
// downstream — doc-comment attachment, name extraction, signature rendering,
// the tool itself — is grammar-agnostic. Each grammar compiles its parser.c
// into the binary for all six release targets, so they earn their way in one at
// a time rather than arriving as a bundle.
//
// TypeScript ships two parsers in one module and both are registered: TSX
// cannot parse the `<T>expr` type assertion (it reads as JSX), and TypeScript
// cannot parse JSX at all, so neither covers the other's files.
//
// Plain JavaScript is routed to the TSX parser rather than pulling in a third
// grammar. TypeScript is a syntactic superset of JavaScript and TSX adds JSX on
// top, so every .js and .jsx file is valid input — and .js files carrying JSX,
// which a bare TypeScript parser would reject, parse correctly.
//
// PHP likewise ships two parsers, and here only one is registered: `php` reads
// a file as text that opens into code at `<?php`, which is what a file on disk
// is, while `php_only` expects a bare fragment with no tags. Templates (.phtml)
// return to HTML between blocks, and `php` handles that in the same parser.
//
// Python is the first entry to need more than a grammar and a query: it hangs
// decorators above the declaration they modify and its doc lives inside the
// body, so it sets wrapperKind and docstrings as well.
//
// Rust needs the third such accommodation. It splits comments into two node
// kinds, marks a doc comment with a third slash, and puts attributes between
// the doc comment and the item — as siblings rather than as a wrapper.
//
// Swift needs none of them. It splits comments in two the way Rust does, but
// parses its attributes into a (modifiers) node inside the declaration, so the
// range and the signature cover them without help. Its grammar is the one
// entry that is vendored rather than required — see grammars/swift.
//
// Java is the same shape as Swift and needs nothing beyond the two comment
// kinds: its annotations also live in a (modifiers) node inside the
// declaration.
//
// HTML captures by attribute rather than by declaration kind: an element is
// worth an outline line only when it carries an id or a class, the two
// attributes authors put on a region worth jumping to. script and style
// elements are captured unconditionally, since their bodies parse as a
// raw_text leaf that no other query can see into. Names come from the id, the
// class, or the tag, in that order — markup names itself by role, not by
// syntax.
//
// CSS names a rule by the selectors text itself: there is nothing else to
// name it by, and a collapsed selector line is exactly what a reader scans a
// stylesheet for. Its patterns stay unanchored because rules nest inside the
// blocks of other rules — anchoring under the stylesheet would hide a media
// query's rules, the bulk of most real stylesheets.
var registry = map[string]*language{
	".go": {
		name:         "go",
		newLang:      func() *ts.Language { return ts.NewLanguage(tsgo.Language()) },
		queryFile:    "queries/go.scm",
		commentKinds: []string{"comment"},
	},

	".ts":  typescript(),
	".mts": typescript(),
	".cts": typescript(),

	".tsx": tsx(),
	".js":  tsx(),
	".jsx": tsx(),
	".mjs": tsx(),
	".cjs": tsx(),

	".php":   php(),
	".phtml": php(),

	".py":  python(),
	".pyi": python(),
	".pyw": python(),

	".rs": rust(),

	".cs":  csharp(),
	".csx": csharp(),

	".dart": dart(),

	".swift": swift(),

	".java": java(),

	".html": html(),
	".htm":  html(),

	".css": css(),
}

// outlineOnly holds the grammars file_map parses and check_syntax does not.
//
// C and C++ reach their compiler through a preprocessor, and tree-sitter parses
// the source without running it. Code that leans on macros — one that expands
// to a declaration, a block opened in one #ifdef and closed in another —
// parses with errors no compiler ever reports. An outline recovers around them
// and is still right about everything else; a syntax check would hand them to
// the agent as mistakes to fix. So these languages get a real outline and stay
// unchecked.
//
// HCL is configuration rather than code: Terraform and its siblings validate
// the schema — whether an attribute exists, whether a value has the right type
// — not the grammar, and a file that parses cleanly is exactly what the tool
// expects. So HCL gets a real outline too, and stays unchecked alongside them.
//
// .h is read as C++: C++ parses nearly every C header as well, and a C parser
// fails outright on the classes, namespaces and templates of a C++ one.
//
// SQL is dialect-dependent: the grammar is Postgres-shaped and reads SQLite's
// FTS5 tables and trigger bodies, MySQL extensions and CREATE DOMAIN as
// syntax errors, while an outline recovers around them and still finds the DDL
// statements. So SQL gets an outline and stays unchecked, and a parse error
// there is reported with SQL-specific wording instead of the generic note —
// see parseErrorNote.
//
// YAML already has a template-aware validator (yaml.v3) that is what
// check_syntax uses, and the tree-sitter grammar cannot replace it. The
// grammar is for file_map's outline only and stays out of the checked registry.
var outlineOnly = map[string]*language{
	".c": cLang(),

	".h":   cpp(),
	".cc":  cpp(),
	".cpp": cpp(),
	".cxx": cpp(),
	".c++": cpp(),
	".hh":  cpp(),
	".hpp": cpp(),
	".hxx": cpp(),
	".h++": cpp(),
	".ipp": cpp(),
	".inl": cpp(),
	".tpp": cpp(),

	".tf":     hcl(),
	".tfvars": hcl(),
	".hcl":    hcl(),

	".sql": sql(),

	".yaml": yamlLang(),
	".yml":  yamlLang(),
}

// lookupForOutline returns the language file_map parses path with: any
// language check_syntax covers, and the outline-only ones besides.
func lookupForOutline(path string) *language {
	ext := strings.ToLower(filepath.Ext(path))
	if l := registry[ext]; l != nil {
		return l
	}
	return outlineOnly[ext]
}

// LanguageNames returns the name of every language a real grammar covers, sorted
// and de-duplicated. It exists so callers that describe that coverage to a model
// — FileMapTool.Description — can be pinned against the registry instead of
// against a list someone remembered to update. Adding a grammar without saying
// so leaves the agent treating an approximate scan as exact, and vice versa.
func LanguageNames() []string {
	seen := make(map[string]bool, len(registry)+len(outlineOnly))
	for _, l := range registry {
		seen[l.name] = true
	}
	for _, l := range outlineOnly {
		seen[l.name] = true
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// typescript and tsx each build a fresh language value per extension so that
// every entry owns its own sync.Once. Sharing one value across map keys would
// be safe but makes the zero-value-per-entry invariant easy to break later.
func typescript() *language {
	return &language{
		name:         "typescript",
		newLang:      func() *ts.Language { return ts.NewLanguage(tsts.LanguageTypescript()) },
		queryFile:    "queries/typescript.scm",
		commentKinds: []string{"comment"},
	}
}

func tsx() *language {
	return &language{
		name:         "tsx",
		newLang:      func() *ts.Language { return ts.NewLanguage(tsts.LanguageTSX()) },
		queryFile:    "queries/typescript.scm",
		commentKinds: []string{"comment"},
	}
}

// php builds a fresh language value per extension, for the same
// once-per-entry reason as typescript and tsx above.
func php() *language {
	return &language{
		name:         "php",
		newLang:      func() *ts.Language { return ts.NewLanguage(tsphp.LanguagePHP()) },
		queryFile:    "queries/php.scm",
		commentKinds: []string{"comment"},
	}
}

// python builds a fresh language value per extension, for the same
// once-per-entry reason as typescript and tsx above.
//
// commentKind is still set: a `#` comment above a declaration is the only doc a
// module-level constant can carry, since a binding has no body to hold a
// docstring.
func python() *language {
	return &language{
		name:         "python",
		newLang:      func() *ts.Language { return ts.NewLanguage(tspy.Language()) },
		queryFile:    "queries/python.scm",
		commentKinds: []string{"comment"},
		wrapperKind:  "decorated_definition",
		docstrings:   true,
	}
}

// rust builds a fresh language value per extension, for the same
// once-per-entry reason as typescript and tsx above.
//
// No wrapperKind: Rust hangs its attributes beside the item rather than around
// it, which is what attrKind is for.
func rust() *language {
	return &language{
		name:         "rust",
		newLang:      func() *ts.Language { return ts.NewLanguage(tsrs.Language()) },
		queryFile:    "queries/rust.scm",
		commentKinds: []string{"line_comment", "block_comment"},
		attrKind:     "attribute_item",
	}
}

// swift builds a fresh language value per extension, for the same
// once-per-entry reason as typescript and tsx above.
//
// Neither wrapperKind nor attrKind: Swift keeps its attributes inside the
// declaration node, so nothing has to be walked to find them.
func swift() *language {
	return &language{
		name:         "swift",
		newLang:      func() *ts.Language { return ts.NewLanguage(tssw.Language()) },
		queryFile:    "queries/swift.scm",
		commentKinds: []string{"comment", "multiline_comment"},
	}
}

// csharp builds a fresh language value per extension, for the same
// once-per-entry reason as typescript and tsx above.
//
// Neither wrapperKind nor attrKind: C# keeps its attributes inside the
// declaration node, as Java and Swift do with annotations and attributes, so
// nothing has to be walked to find them.
//
// One commentKind covers all three spellings — //, /* */ and the /// that
// carries XML documentation all parse as (comment).
func csharp() *language {
	return &language{
		// The display name is the language's own spelling. It reaches the
		// model twice — in the outline header and in the file_map description's
		// list of exactly-parsed languages — and those two have to agree, which
		// a test pins against this registry. "csharp" survives only in the
		// query filename, where the "#" would be awkward.
		name:         "c#",
		newLang:      func() *ts.Language { return ts.NewLanguage(tscs.Language()) },
		queryFile:    "queries/csharp.scm",
		commentKinds: []string{"comment"},
		xmlDocs:      true,
	}
}

// dart builds a fresh language value per extension, for the same
// once-per-entry reason as typescript and tsx above.
//
// Dart is the only grammar so far that needs both halves of the range widened.
// An annotation on a class member is a preceding sibling, as in Rust, so
// attrKind carries the start up over @override; and a function's body is a
// following sibling rather than a child, so trailingBodyKind carries the end
// down over it.
//
// Two comment kinds, for a reason unlike Rust's: Dart does not split line from
// block, it splits documentation from ordinary comment. /// and /** */ parse as
// documentation_comment and everything else as comment, and a declaration
// documented with a plain // — which the analyzer does not treat as a doc, but
// which real code is full of — would lose it if only the first were listed.
func dart() *language {
	return &language{
		name:             "dart",
		newLang:          func() *ts.Language { return ts.NewLanguage(tsdart.Language()) },
		queryFile:        "queries/dart.scm",
		commentKinds:     []string{"documentation_comment", "comment"},
		attrKind:         "annotation",
		trailingBodyKind: "function_body",
	}
}

// java builds a fresh language value per extension, for the same
// once-per-entry reason as typescript and tsx above.
//
// Neither wrapperKind nor attrKind: like Swift, Java keeps its annotations
// inside the declaration node, so nothing has to be walked to find them.
func java() *language {
	return &language{
		name:         "java",
		newLang:      func() *ts.Language { return ts.NewLanguage(tsjava.Language()) },
		queryFile:    "queries/java.scm",
		commentKinds: []string{"line_comment", "block_comment"},
	}
}

// html builds a fresh language value per extension, for the same
// once-per-entry reason as typescript and tsx above.
//
// .html and .htm share one builder and one query. The capture side — which
// elements earn a line — lives entirely in the query's id/class predicate and
// the unconditional script/style patterns, so neither accommodation beyond
// commentKinds is needed: comments attach through the standard sibling walk.
func html() *language {
	return &language{
		name:         "html",
		newLang:      func() *ts.Language { return ts.NewLanguage(tshtml.Language()) },
		queryFile:    "queries/html.scm",
		commentKinds: []string{"comment"},
	}
}

// css builds the stylesheet entry, for the same once-per-entry reason as
// typescript and tsx above. Declarations are left to the rule that contains
// them, so the outline stays one line per selector.
func css() *language {
	return &language{
		name:         "css",
		newLang:      func() *ts.Language { return ts.NewLanguage(tscss.Language()) },
		queryFile:    "queries/css.scm",
		commentKinds: []string{"comment"},
	}
}

// cLang builds the C entry, for the same once-per-entry reason as typescript
// and tsx above. (Named cLang because c alone is too short to find.)
func cLang() *language {
	return &language{
		name:           "c",
		newLang:        func() *ts.Language { return ts.NewLanguage(tsc.Language()) },
		queryFile:      "queries/c.scm",
		commentKinds:   []string{"comment"},
		localScopeKind: "compound_statement",
	}
}

// cpp builds a C++ entry, for the same once-per-entry reason as typescript and
// tsx above.
//
// A template is a wrapper, the way Python's decorated_definition is: the
// queries capture the function or class inside it, which holds the name, and
// wrapperKind carries the range up over the `template <typename T>` line.
func cpp() *language {
	return &language{
		name:           "c++",
		newLang:        func() *ts.Language { return ts.NewLanguage(tscpp.Language()) },
		queryFile:      "queries/cpp.scm",
		commentKinds:   []string{"comment"},
		wrapperKind:    "template_declaration",
		localScopeKind: "compound_statement",
	}
}

// hcl builds an HCL entry, for the same once-per-entry reason as typescript and
// tsx above. HCL is Terraform and its siblings — Packer, Nomad, Vault — where a
// file is a list of blocks and a block is named the way the tool addresses it.
func hcl() *language {
	return &language{
		name:         "hcl",
		newLang:      func() *ts.Language { return ts.NewLanguage(tshcl.Language()) },
		queryFile:    "queries/hcl.scm",
		commentKinds: []string{"comment"},
	}
}

// sql builds a SQL entry. The grammar is vendored rather than pulled through
// go.mod; see grammars/sql for why.
func sql() *language {
	return &language{
		name:           "sql",
		newLang:        func() *ts.Language { return ts.NewLanguage(tssql.Language()) },
		queryFile:      "queries/sql.scm",
		commentKinds:   []string{"comment", "marginalia"},
		parseErrorNote: "some SQL dialect syntax does not parse with the Postgres grammar (SQLite trigger bodies, FTS5, CREATE DOMAIN); declarations in or after an unparsed statement may be missing",
	}
}

// yamlLang builds a YAML entry. It is outline-only because the template-aware
// yaml.v3 validator remains what check_syntax uses for .yaml and .yml. Named
// yamlLang because validators.go already imports gopkg.in/yaml.v3 as yaml.
func yamlLang() *language {
	return &language{
		name:             "yaml",
		newLang:          func() *ts.Language { return ts.NewLanguage(tsyaml.Language()) },
		queryFile:        "queries/yaml.scm",
		commentKinds:     []string{"comment"},
		trailingComments: true,
	}
}

// isComment reports whether kind is one of the comment kinds this grammar uses.
func (l *language) isComment(kind string) bool {
	for _, k := range l.commentKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// lookup returns the language for a path, or nil when no grammar covers it.
func lookup(path string) *language {
	return registry[strings.ToLower(filepath.Ext(path))]
}

// grammar returns the shared grammar, built on first use. A syntax check needs
// only this; the outline query is compiled separately by load, so a check
// neither waits on nor depends on it.
func (l *language) grammar() *ts.Language {
	l.langOnce.Do(func() { l.lang = l.newLang() })
	return l.lang
}

// load compiles the grammar and query on first use and returns the shared pair.
func (l *language) load() (*ts.Language, *ts.Query, error) {
	l.once.Do(func() {
		src, err := queryFS.ReadFile(l.queryFile)
		if err != nil {
			l.err = fmt.Errorf("read %s: %w", l.queryFile, err)
			return
		}
		q, qErr := ts.NewQuery(l.grammar(), string(src))
		if qErr != nil {
			// A query that fails to compile is a bug in a file we ship, not
			// anything the caller did — say which pattern so it is findable.
			l.err = fmt.Errorf("compile %s at row %d col %d: %s",
				l.queryFile, qErr.Row, qErr.Column, qErr.Message)
			return
		}
		l.query = q
	})
	return l.grammar(), l.query, l.err
}
