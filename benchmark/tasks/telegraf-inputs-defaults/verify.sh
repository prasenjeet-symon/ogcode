#!/bin/sh
# Verifier shim: every Telegraf-suite task is graded by the same script.
# Usage: verify.sh <workdir> <fixture-commit>
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
exec sh "$here/../../suites/telegraf/verify.sh" "$here" "$@"
