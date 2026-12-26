// Package sql provides the tree-sitter grammar for SQL.
//
// The grammar is vendored rather than pulled through go.mod. Upstream
// (DerekStride/tree-sitter-sql) gitignores src/parser.c and generates it at
// build time, so the Go module publishes a bindings package that #includes a
// file no module version contains. Vendoring the generated parser is the only
// way to depend on this grammar from Go.
//
// parser.c and scanner.c are generated output, not source. Do not edit them.
// To move to a newer grammar, re-run the steps in README.md in this directory.
package sql

// #cgo CFLAGS: -I${SRCDIR} -std=c11 -fPIC
// #include <tree_sitter/parser.h>
// const TSLanguage *tree_sitter_sql(void);
import "C"

import "unsafe"

// Language returns the tree-sitter Language for SQL.
func Language() unsafe.Pointer {
	return unsafe.Pointer(C.tree_sitter_sql())
}
