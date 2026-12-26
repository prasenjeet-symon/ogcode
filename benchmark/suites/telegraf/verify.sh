#!/bin/sh
# Shared verifier for every task of the Telegraf suite.
#
# Usage: verify.sh <task-dir> <workdir> <fixture-commit>
#
# Exit 0 means solved; any non-zero exit (including a timeout) means unsolved.
#
# The harness hands this a tree it rebuilt itself: the fixture plus the agent's
# diff.  Nothing the agent did to tests survives -- every test file and every
# test-data file is put back to the fixture commit, and ones it added are
# removed -- and then the task's grading tests are dropped in.  Those tests
# live only in the task directory, which the agent never sees, and they are the
# only thing that fails on the fixture as shipped: its own test suite is green.
set -eu

task=$1
work=$2
rev=$3

# Isolate git from repository hooks, fsmonitor and replace refs: the agent had
# write access to the tree this one was rebuilt from.
git() {
	command git --no-replace-objects -c core.hooksPath=/dev/null \
		-c core.fsmonitor=false -C "$work" "$@"
}

# Test files and test data the agent added.
git clean -qfd -- ':(glob)**/*_test.go' ':(glob)**/testdata/**' ':(glob)**/testcases/**'

# Test files and test data the agent changed or deleted.
git ls-tree -r --name-only -z "$rev" |
	grep -zE '(_test\.go$|(^|/)(testdata|testcases)/)' |
	xargs -0 command git --no-replace-objects -c core.hooksPath=/dev/null \
		-c core.fsmonitor=false -C "$work" checkout --quiet "$rev" --

# The grading tests.
cp -R "$task/hidden/." "$work/"

packages=$(grep -v '^[[:space:]]*#' "$task/packages.txt" | grep -v '^[[:space:]]*$' | tr '\n' ' ')

# Offline, from the cache setup.sh filled: no module is fetched and no other
# toolchain is downloaded while grading.
cache=${OGCODE_BENCH_TELEGRAF_CACHE:-$HOME/.cache/ogcode-benchmark/go/telegraf-v1.39.3}
export GOMODCACHE="$cache/mod"
export GOCACHE="$cache/build"
export GOFLAGS=-mod=mod
export GOPROXY=off
export GOSUMDB=off
export GOTOOLCHAIN=local

cd "$work"
# -short skips the suite's container-backed integration tests.
# shellcheck disable=SC2086
exec go test -short -count=1 $packages
