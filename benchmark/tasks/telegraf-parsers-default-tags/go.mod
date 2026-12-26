// Benchmark task recipe data, not a package of the ogcode module: the grading
// tests under hidden/ and the generated repo/ and reference/ trees belong to
// Telegraf.  The go.mod marks a module boundary so `go test ./...` at the
// repository root skips this directory.
module ogcode-benchmark-task

go 1.26
