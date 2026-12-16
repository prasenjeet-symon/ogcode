#!/bin/sh
# Verifier for the ollama-quant-policy task.
#
# Usage: verify.sh <workdir> <fixture-commit>
#
# Exit 0 means solved; any non-zero exit (including a timeout) means unsolved.
# The agent's tests are never trusted: every create/*_test.go in the fixture
# commit is restored, and untracked test files added while debugging are
# removed, before the package's own tests run.
set -eu

work=$1
rev=$2

# Isolate git from repository hooks, fsmonitor and replace refs: the agent has
# write access to $work, so none of its git metadata may influence grading.
git() {
	command git --no-replace-objects -c core.hooksPath=/dev/null \
		-c core.fsmonitor=false -C "$work" "$@"
}

# Drop untracked test files an agent may have added to create/ while debugging.
git clean -qfd -- 'create/*_test.go'

# Restore every test file that exists in create/ at the fixture commit.
for file in $(git ls-tree -r --name-only "$rev" -- create | grep '_test\.go$'); do
	git checkout --quiet "$rev" -- "$file"
done

cd "$work"

# Prefer a deterministic offline run with GOPROXY=off and GOTOOLCHAIN=local.
# setup.sh warms the Go module cache, so the offline check normally passes; on
# a fresh machine without that cache, download the pinned modules once first.
# The task requires a Go 1.26+ toolchain (see go.mod).
export GOFLAGS=-mod=mod
export GOTOOLCHAIN=local
if ! GOPROXY=off go list ./create >/dev/null 2>&1; then
	go mod download
fi
export GOPROXY=off
exec go test -count=1 ./create
