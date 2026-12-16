// This directory is benchmark task recipe data, not a package of the ogcode
// module: the contract test and the generated repo/ and reference/ trees are
// copied into a scratch fixture by setup.sh and built there. The go.mod marks a
// module boundary so `go test ./...` at the repository root skips the whole
// task directory (including the generated reference/ Go files).
module ogcode-benchmark-task

go 1.26
