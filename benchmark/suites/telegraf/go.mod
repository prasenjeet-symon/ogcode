// Benchmark suite recipe, not a package of the ogcode module.  The go.mod marks
// a module boundary so `go test ./...` at the repository root skips this
// directory.
module ogcode-benchmark-suite-telegraf

go 1.26
