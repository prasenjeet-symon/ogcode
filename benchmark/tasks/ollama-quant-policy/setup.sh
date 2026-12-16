#!/bin/sh
# Materialize the Ollama "quant policy" benchmark task in this directory.
#
# The task is a trimmed checkout of Ollama at one pinned upstream commit with
# one regression (bug.patch) applied under create/.  Its repository tree is
# about 16 MB and is generated next to this script as repo/ and reference/.
# The source clone is never modified: every upstream file comes from
# `git archive <commit>`.
#
# Usage (from the benchmark package root):
#   sh tasks/ollama-quant-policy/setup.sh
#
# The task is written to this directory as:
#   repo/        trimmed Ollama tree with bug.patch applied
#   reference/   the eight known-good create/*.go files
#
# The release archive already includes those generated directories, so setup
# is only needed after a fresh source checkout or to rebuild the fixture.
#
# Environment:
#   OLLAMA_SRC              optional local clone of https://github.com/ollama/ollama
#                           to read the pinned commit from; when unset, or when
#                           the clone lacks that commit, upstream is cloned into
#                           a temporary directory
#   OLLAMA_COMMIT           override the pinned upstream commit (for testing a
#                           different revision; bug.patch must still apply)
#
# Requirements: git, tar, patch and a Go 1.26+ toolchain.  Network access is
# needed the first time to clone upstream; the script also warms the Go module
# cache so the verifier can run offline with GOPROXY=off.
set -eu

# Pinned upstream commit: "server: skip local model compatibility migration".
# Keep this a full hash so the fixture and its index-cache key stay stable.
COMMIT=${OLLAMA_COMMIT:-eab97e9f92b9a25c2d52d2cc6c1b1c99bd9fae21}

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
task=$here

for tool in git tar patch go; do
	command -v "$tool" >/dev/null 2>&1 || {
		echo "setup.sh: missing required tool: $tool" >&2
		exit 1
	}
done

tmp=
warm=
cleanup() {
	[ -z "$tmp" ] || rm -rf "$tmp"
	[ -z "$warm" ] || rm -rf "$warm"
}
trap cleanup EXIT INT TERM

# Resolve the upstream source: an explicit local clone when it has COMMIT,
# otherwise a temporary blobless clone of upstream checked out at COMMIT.
src=
if [ -n "${OLLAMA_SRC:-}" ] && [ -d "$OLLAMA_SRC" ] &&
	git -C "$OLLAMA_SRC" cat-file -e "$COMMIT^{commit}" 2>/dev/null; then
	src=$OLLAMA_SRC
	echo "source: local clone $src @ $COMMIT"
fi
if [ -z "$src" ]; then
	tmp=$(mktemp -d)
	src=$tmp/ollama
	echo "source: cloning https://github.com/ollama/ollama.git @ $COMMIT"
	git clone --quiet --filter=blob:none --no-checkout \
		https://github.com/ollama/ollama.git "$src"
	# The pinned commit is normally on the default branch; fetch it explicitly
	# when the blobless clone did not advertise it.
	if ! git -C "$src" cat-file -e "$COMMIT^{commit}" 2>/dev/null; then
		git -C "$src" fetch --quiet origin "$COMMIT"
	fi
	git -C "$src" checkout --quiet "$COMMIT"
fi

# Rebuild the generated tree from scratch so a rerun always matches setup.sh.
# Only repo/ and reference/ are replaced; the recipe files beside this script
# (task.md, verify.sh, bug.patch, the contract test, README.md) stay in place.
rm -rf "$task/repo" "$task/reference"
mkdir -p "$task/repo" "$task/reference/create"
git -C "$src" archive "$COMMIT" | tar -x -C "$task/repo"

# Trim the tree to the packages that build and test offline: the desktop app
# needs generated assets, the CLI imports the app, and the docs, public site
# and integration suite carry multi-megabyte assets the task does not exercise.
# Applying bug.patch and adding the cohere2moe contract test after the trim
# yields the exact fixture the benchmark measured.
(
	cd "$task/repo"
	rm -rf app cmd integration docs public .github .vscode cmake main.go
	patch -p1 -N -s < "$here/bug.patch"
	# The recipe keeps the test with a .txt suffix so ogcode's own
	# `go test ./...` never compiles it; inside the fixture it is a real test.
	cp "$here/quant_policy_contract_test.go.txt" create/quant_policy_contract_test.go
)

# The reference tree holds the unaffected implementation files only; tests are
# restored from the fixture commit by verify.sh before grading.
for f in cohere2moe.go gemma4.go glimmer.go laguna.go nemotron_h.go quantpolicy.go qwen35.go qwen4_exp.go; do
	git -C "$src" show "$COMMIT:create/$f" > "$task/reference/create/$f"
done

# Warm the Go module cache once in a throwaway copy so verify.sh can run with
# GOPROXY=off offline.  The copy keeps go.mod/go.sum in the fixture untouched.
echo "warming the Go module cache"
warm=$(mktemp -d)
cp -R "$task/repo/." "$warm/"
(cd "$warm" && GOFLAGS=-mod=mod go test -run '^$' ./create >/dev/null)

echo "task: $task"
echo "next: sh check_fixtures.sh"
echo "      python3 run_benchmark.py --dry-run"
