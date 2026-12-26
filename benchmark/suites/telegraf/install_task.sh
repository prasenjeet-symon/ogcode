#!/bin/sh
# Install one authored task into benchmark/tasks/telegraf-<id>/.
#
# Usage: sh suites/telegraf/install_task.sh <id> <dir with bug.patch, hidden/, ...>
#
# The directory is what gate.py checks: bug.patch, optional tests.patch,
# hidden/, packages.txt, task.md, notes.md.  Run setup.sh afterwards to
# rebuild the shared tree.
set -eu
id=$1
from=$2
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
dest=$here/../../tasks/telegraf-$id

[ -f "$from/gate.json" ] && grep -q '"ok": true' "$from/gate.json" ||
	{ echo "install: $from has not passed gate.py" >&2; exit 1; }

chmod -R u+w "$dest" 2>/dev/null || true
rm -rf "$dest"
mkdir -p "$dest"
cp "$from/bug.patch" "$from/packages.txt" "$from/task.md" "$dest/"
if [ -s "$from/tests.patch" ]; then cp "$from/tests.patch" "$dest/"; fi
if [ -f "$from/notes.md" ]; then cp "$from/notes.md" "$dest/notes.md"; fi
cp -R "$from/hidden" "$dest/hidden"
find "$dest" -name .DS_Store -delete

echo telegraf >"$dest/suite.txt"
echo telegraf-v1.39.3 >"$dest/index_group.txt"
cat >"$dest/on_request.txt" <<'TXT'
Needs the Telegraf suite's run environment (offline sandbox, prepared Go
module cache, one stable work path): use configs/telegraf-suite.json.
TXT
cat >"$dest/go.mod" <<'TXT'
// Benchmark task recipe data, not a package of the ogcode module: the grading
// tests under hidden/ and the generated repo/ and reference/ trees belong to
// Telegraf.  The go.mod marks a module boundary so `go test ./...` at the
// repository root skips this directory.
module ogcode-benchmark-task

go 1.26
TXT
cat >"$dest/verify.sh" <<'TXT'
#!/bin/sh
# Verifier shim: every Telegraf-suite task is graded by the same script.
# Usage: verify.sh <workdir> <fixture-commit>
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
exec sh "$here/../../suites/telegraf/verify.sh" "$here" "$@"
TXT
chmod +x "$dest/verify.sh"
echo "installed telegraf-$id"
