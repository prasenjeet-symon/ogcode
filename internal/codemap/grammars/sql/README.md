# tree-sitter-sql (vendored)

`parser.c` and `scanner.c` are **generated output**, not source. Do not edit
them, and do not read them looking for behaviour — the grammar is `grammar.js`
upstream.

## Why this is vendored rather than required

The grammar arrives through `go.mod` for every other language, but SQL cannot:

- Upstream ([DerekStride/tree-sitter-sql]) gitignores `src/parser.c` and
  generates it during `npm install` (`tree-sitter generate`).
- Its own Go binding `#include`s `../../src/parser.c`, a file no module version
  contains, so `go get` yields a package that cannot compile.

Vendoring the generated parser is the only way to depend on this grammar from
Go. `parser.c` is ~46 MB of C, a consequence of the grammar's exhaustive
keyword lists.

## Vendored version

Generated from upstream commit `4cd7224bfcf1fee23227c4d626760341c9b26772`
(tag `v0.3.13`, 2026-09-26) with tree-sitter-cli 0.26.3. Record the commit here
whenever you regenerate: the generated files do not say which grammar they came
from, and without it the next update cannot tell what it pulls in.

## Regenerating

Requires Node. From a scratch directory:

```bash
git clone https://github.com/DerekStride/tree-sitter-sql
cd tree-sitter-sql && git checkout 4cd7224bfcf1fee23227c4d626760341c9b26772
npx --yes tree-sitter-cli@0.26.3 generate
```

Then copy `src/parser.c`, `src/scanner.c` and `src/tree_sitter/*.h` over the
copies here, keep `binding.go` and this file, and run
`go test ./internal/codemap/`.

[DerekStride/tree-sitter-sql]: https://github.com/DerekStride/tree-sitter-sql
