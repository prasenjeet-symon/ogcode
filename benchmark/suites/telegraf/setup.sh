#!/bin/sh
# Build the Telegraf suite's fixtures.
#
# Every task of the suite starts from ONE tree: Telegraf at a pinned commit
# with every task's regression applied at once.  A task asks about one of
# them; the others are simply part of the code base, as unknown bugs are in
# any real repository.  One tree also means one ogcode index for the whole
# suite (each task carries the same index_group.txt).
#
# For each tasks/telegraf-*/ directory this writes
#
#   repo/        the shared tree (a copy-on-write clone where the disk allows)
#   reference/   the pristine version of the files that task's regression
#                changed: overlaying it repairs that task and no other
#
# and it fills a dedicated Go module cache so that agents and the verifier
# build offline.  Nothing here calls a model.
#
# Usage: sh suites/telegraf/setup.sh            # needs network once, for the
#                                               # clone and the Go modules
set -eu

PIN=eb37a442fe17694caabb7b83146d81dcd245f717
TAG=v1.39.3
UPSTREAM=https://github.com/influxdata/telegraf

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
tasks=$(CDPATH= cd -- "$here/../../tasks" && pwd)
cache=${OGCODE_BENCH_CACHE:-$HOME/.cache/ogcode-benchmark}
src=$cache/src/telegraf
gocache=${OGCODE_BENCH_TELEGRAF_CACHE:-$cache/go/telegraf-$TAG}

die() {
	echo "setup: $*" >&2
	exit 1
}

# The user's git settings (line endings, hooks, signing) must not shape the
# fixture.
export GIT_CONFIG_GLOBAL=/dev/null
export GIT_CONFIG_NOSYSTEM=1

# 1. The pinned source.
if [ ! -d "$src/.git" ]; then
	mkdir -p "$(dirname "$src")"
	git clone --quiet --depth 1 --branch "$TAG" "$UPSTREAM" "$src"
fi
head=$(git -C "$src" rev-parse HEAD)
[ "$head" = "$PIN" ] || die "$src is at $head, expected $PIN ($TAG)"

# 2. The pristine tree and the shared, broken one.  Built outside any git
#    repository on purpose: `git apply` inside a repository silently skips
#    paths outside the current directory.
build=$(mktemp -d "$cache/build.XXXXXX")
trap 'chmod -R u+w "$build" 2>/dev/null; rm -rf "$build"' EXIT
mkdir "$build/pristine"
git -C "$src" archive "$PIN" | tar -x -C "$build/pristine"

clone() {
	# Copy-on-write where the filesystem has it (APFS), a plain copy elsewhere.
	cp -cR "$1" "$2" 2>/dev/null || cp -R "$1" "$2"
}
clone "$build/pristine" "$build/shared"

found=0
: >"$build/touched"
for task in "$tasks"/telegraf-*/; do
	task=${task%/}
	[ -f "$task/bug.patch" ] || continue
	found=$((found + 1))
	# No two tasks may change the same file: reference/ of one would undo
	# the other.
	grep '^diff --git ' "$task/bug.patch" | sed 's|^diff --git a/.* b/||' |
		while read -r file; do
			if grep -qxF "$file" "$build/touched"; then
				echo "$file" >"$build/clash"
			fi
			echo "$file" >>"$build/touched"
		done
	[ ! -f "$build/clash" ] || die "$(basename "$task") changes $(cat "$build/clash"), which another task also changes"
	(cd "$build/shared" && git apply --whitespace=nowarn "$task/bug.patch") ||
		die "$(basename "$task")/bug.patch does not apply"
	if [ -s "$task/tests.patch" ]; then
		(cd "$build/shared" && git apply --whitespace=nowarn "$task/tests.patch") ||
			die "$(basename "$task")/tests.patch does not apply"
	fi
done
[ "$found" -gt 0 ] || die "no tasks/telegraf-*/bug.patch found"

# 3. Each task's fixture and reference.
for task in "$tasks"/telegraf-*/; do
	task=${task%/}
	[ -f "$task/bug.patch" ] || continue
	chmod -R u+w "$task/repo" "$task/reference" 2>/dev/null || true
	rm -rf "$task/repo" "$task/reference"
	clone "$build/shared" "$task/repo"
	mkdir "$task/reference"
	grep '^diff --git ' "$task/bug.patch" | sed 's|^diff --git a/.* b/||' |
		while read -r file; do
			mkdir -p "$task/reference/$(dirname "$file")"
			cp "$build/pristine/$file" "$task/reference/$file"
		done
done

# 4. The Go modules, once.  After this nothing needs the network: agents and
#    the verifier run with GOPROXY=off against this cache.
export GOMODCACHE="$gocache/mod"
export GOCACHE="$gocache/build"
export GOFLAGS=-mod=mod
export GOTOOLCHAIN=local
mkdir -p "$GOMODCACHE" "$GOCACHE"
if ! (cd "$build/shared" && GOPROXY=off go list ./... >/dev/null 2>&1); then
	echo "setup: downloading Go modules into $GOMODCACHE (several GB, once)"
	(cd "$build/shared" && go mod download)
fi

echo "setup: $found task(s) built from telegraf $TAG; $(wc -l <"$build/touched" | tr -d ' ') regression file(s) in the shared tree"
