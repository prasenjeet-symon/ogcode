#!/usr/bin/env python3
"""Mechanical gate for one Telegraf-suite task.

A task is a regression planted in a pristine Telegraf tree plus the tests that
grade a fix.  This script proves, without any model, the four properties a task
must have before it is worth a paid run:

  A  fixed tree + grading tests       -> PASS   (the task is solvable)
  B  broken tree, its own test suite  -> PASS   (nothing visible gives it away)
  C  broken tree + grading tests      -> FAIL   (the regression is detected)
  D  each changed file broken alone   -> FAIL   (every site counts: a fix that
                                                 misses one file does not pass)

Inputs, all inside the task directory:

  bug.patch      the regression: non-test Go source only
  tests.patch    optional: test functions / test data removed because the
                 regression would turn them red
  hidden/        grading tests at their repository-relative paths
  packages.txt   Go packages the verifier runs, one ./path per line
  task.md        the prompt

Usage: gate.py <task-dir> [--pristine DIR] [--work DIR] [--phases ABCD]
"""

from __future__ import annotations

import argparse
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys

HOME = pathlib.Path.home()
CACHE = pathlib.Path(
    os.environ.get("OGCODE_BENCH_TELEGRAF_CACHE", HOME / ".cache/ogcode-benchmark/go/telegraf-v1.39.3")
)
DEFAULT_PRISTINE = HOME / ".cache/ogcode-benchmark/author/telegraf-pristine"
TEST_DATA = re.compile(r"(_test\.go$|(^|/)(testdata|testcases)/)")
GO_TIMEOUT = 1500


def go_env() -> dict[str, str]:
    env = {k: v for k, v in os.environ.items() if k in ("PATH", "HOME", "TMPDIR", "LANG", "USER")}
    env.update(
        GOMODCACHE=str(CACHE / "mod"),
        GOCACHE=str(CACHE / "build"),
        GOFLAGS="-mod=mod",
        GOPROXY="off",
        GOSUMDB="off",
        GOTOOLCHAIN="local",
        GIT_CONFIG_NOSYSTEM="1",
        GIT_CONFIG_GLOBAL=os.devnull,
    )
    return env


def run(cmd: list[str], cwd: pathlib.Path, timeout: int = GO_TIMEOUT) -> subprocess.CompletedProcess[str]:
    return subprocess.run(cmd, cwd=cwd, env=go_env(), capture_output=True, text=True, timeout=timeout)


def git(work: pathlib.Path, *args: str) -> str:
    proc = run(["git", "-c", "user.email=gate@local", "-c", "user.name=gate", "-c", "commit.gpgsign=false", *args], work)
    if proc.returncode != 0:
        raise SystemExit(f"git {' '.join(args)} failed:\n{proc.stdout}{proc.stderr}")
    return proc.stdout


def patch_files(patch: pathlib.Path) -> list[str]:
    if not patch.is_file() or not patch.read_text().strip():
        return []
    files = []
    for line in patch.read_text().splitlines():
        match = re.match(r"^diff --git a/(\S+) b/(\S+)$", line)
        if match:
            files.append(match.group(2))
    return files


def hidden_files(task: pathlib.Path) -> list[str]:
    root = task / "hidden"
    if not root.is_dir():
        return []
    return sorted(str(p.relative_to(root)) for p in root.rglob("*") if p.is_file() and p.name != ".DS_Store")


def hidden_test_names(task: pathlib.Path) -> list[str]:
    names: list[str] = []
    for rel in hidden_files(task):
        if rel.endswith("_test.go"):
            names += re.findall(r"^func (Test\w+)\(", (task / "hidden" / rel).read_text(), re.M)
    return sorted(set(names))


def packages(task: pathlib.Path) -> list[str]:
    lines = (task / "packages.txt").read_text().splitlines()
    return [line.strip() for line in lines if line.strip() and not line.strip().startswith("#")]


def failing_tests(output: str) -> list[str]:
    return sorted(set(re.findall(r"^\s*--- FAIL: (\S+)", output, re.M)))


def go_test(work: pathlib.Path, pkgs: list[str], only: list[str] | None = None) -> tuple[bool, str]:
    cmd = ["go", "test", "-short", "-count=1"]
    if only:
        cmd += ["-run", "^(" + "|".join(only) + ")$"]
    proc = run(cmd + pkgs, work)
    return proc.returncode == 0, proc.stdout + proc.stderr


def reset(work: pathlib.Path) -> None:
    git(work, "checkout", "-q", "--", ".")
    git(work, "clean", "-qfd")


def overlay_hidden(task: pathlib.Path, work: pathlib.Path) -> None:
    for rel in hidden_files(task):
        dest = work / rel
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(task / "hidden" / rel, dest)


def apply(work: pathlib.Path, patch: pathlib.Path, include: str | None = None) -> None:
    if not patch.is_file() or not patch.read_text().strip():
        return
    args = ["apply", "--whitespace=nowarn"]
    if include:
        args.append(f"--include={include}")
    git(work, *args, str(patch))


def lint(task: pathlib.Path, pristine: pathlib.Path) -> list[str]:
    problems: list[str] = []
    for name in ("bug.patch", "packages.txt", "task.md"):
        if not (task / name).is_file():
            problems.append(f"missing {name}")
    if problems:
        return problems
    bug = patch_files(task / "bug.patch")
    if not bug:
        problems.append("bug.patch changes no files")
    for path in bug:
        if TEST_DATA.search(path) or not path.endswith(".go"):
            problems.append(f"bug.patch touches a test, test-data or non-Go file: {path}")
        if not (pristine / path).is_file():
            problems.append(f"bug.patch touches a file that is not in the pristine tree: {path}")
    for path in patch_files(task / "tests.patch"):
        if not TEST_DATA.search(path):
            problems.append(f"tests.patch touches a non-test file: {path}")
    hidden = hidden_files(task)
    if not any(path.endswith("_test.go") for path in hidden):
        problems.append("hidden/ holds no *_test.go file")
    pkgs = packages(task)
    for path in hidden:
        if not TEST_DATA.search(path):
            problems.append(f"hidden/ file is neither a test nor test data: {path}")
        if (pristine / path).exists():
            problems.append(f"hidden/ file collides with an existing file: {path}")
        if path.endswith("_test.go") and "./" + str(pathlib.PurePosixPath(path).parent) not in pkgs:
            problems.append(f"hidden test's package is not in packages.txt: {path}")
    for pkg in pkgs:
        if not pkg.startswith("./") or not (pristine / pkg[2:]).is_dir():
            problems.append(f"packages.txt entry is not a directory of the tree: {pkg}")
    bug_dirs = {"./" + str(pathlib.PurePosixPath(p).parent) for p in bug}
    for missing in sorted(bug_dirs - set(pkgs)):
        problems.append(f"a changed file's package is not in packages.txt: {missing}")

    prompt = (task / "task.md").read_text()
    for token in re.findall(r"[\w./-]+", prompt):
        if token.endswith(".go") or token.count("/") >= 1 and not token.startswith("http"):
            problems.append(f"task.md contains a path-like token: {token!r}")
    words = set(re.findall(r"[a-z0-9_]+", prompt.lower()))
    stems = set()
    for path in bug:
        pure = pathlib.PurePosixPath(path)
        stems.add(pure.stem.lower())
        stems.add(pure.parent.name.lower())
    generic = {
        "http", "file", "exec", "internal", "config", "models", "metric", "filter", "all",
        "common", "parser", "parsers", "inputs", "outputs", "processors", "aggregators",
        "serializers", "secretstores", "migrations", "plugins", "os", "date", "value", "final",
        "merge", "template", "printer", "split", "batch", "round", "scale", "regex", "strings",
        "rename", "override", "defaults", "noise", "lookup", "enum", "clone", "buffer", "agent",
    }
    for stem in sorted((stems & words) - generic):
        problems.append(f"task.md names a changed file or directory: {stem!r}")
    return problems


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("task", type=pathlib.Path)
    ap.add_argument("--pristine", type=pathlib.Path, default=DEFAULT_PRISTINE)
    ap.add_argument("--work", type=pathlib.Path)
    ap.add_argument("--phases", default="ABCD")
    args = ap.parse_args()
    task = args.task.resolve()
    pristine = args.pristine.resolve()
    work = (args.work or task.parent / "gate").resolve()
    report: dict[str, object] = {"task": str(task), "ok": False}

    problems = lint(task, pristine)
    report["lint"] = problems
    if problems:
        print("LINT")
        for problem in problems:
            print("  -", problem)
    hard = [p for p in problems if not p.startswith("task.md names")]
    if hard:
        (task / "gate.json").write_text(json.dumps(report, indent=2) + "\n")
        return 1

    pkgs = packages(task)
    bug_files = patch_files(task / "bug.patch")
    names = hidden_test_names(task)
    report.update(packages=pkgs, bug_files=bug_files, hidden_tests=names)
    print(f"task: {task.name}  files: {len(bug_files)}  packages: {len(pkgs)}  hidden tests: {len(names)}")

    if work.exists():
        subprocess.run(["chmod", "-R", "u+w", str(work)], check=False)
        shutil.rmtree(work)
    clone = subprocess.run(["cp", "-cR", str(pristine), str(work)], capture_output=True)
    if clone.returncode != 0:
        shutil.rmtree(work, ignore_errors=True)
        shutil.copytree(pristine, work, symlinks=True)
    shutil.rmtree(work / ".git", ignore_errors=True)
    git(work, "init", "-q")
    git(work, "add", "-A")
    git(work, "commit", "-qm", "pristine")

    ok = True

    def record(phase: str, passed: bool, detail: str, tail: str = "") -> None:
        nonlocal ok
        ok = ok and passed
        print(f"{'ok  ' if passed else 'FAIL'} {phase}: {detail}")
        if not passed and tail:
            print("     | " + "\n     | ".join(tail.strip().splitlines()[-40:]))
        report[phase] = {"ok": passed, "detail": detail}

    vet_baseline_clean = True
    if "A" in args.phases:
        apply(work, task / "tests.patch")
        overlay_hidden(task, work)
        vet_baseline_clean = run(["go", "vet", *pkgs], work).returncode == 0
        passed, out = go_test(work, pkgs)
        record("A", passed, "fixed tree + grading tests pass" if passed else "fixed tree + grading tests do NOT pass", out)
        reset(work)

    if "B" in args.phases:
        apply(work, task / "bug.patch")
        apply(work, task / "tests.patch")
        fmt = run(["gofmt", "-l", *[f for f in bug_files]], work).stdout.strip()
        record("B.gofmt", not fmt, "changed files are gofmt-clean" if not fmt else f"not gofmt-clean: {fmt}")
        vet = run(["go", "vet", *pkgs], work)
        vet_ok = vet.returncode == 0 or not vet_baseline_clean
        record("B.vet", vet_ok, "go vet is clean" if vet_ok else "go vet fails on the broken tree", vet.stdout + vet.stderr)
        passed, out = go_test(work, pkgs)
        record("B", passed, "broken tree's own suite passes" if passed else "broken tree's own suite FAILS", out)
        if "C" in args.phases:
            overlay_hidden(task, work)
            passed, out = go_test(work, pkgs)
            failed = failing_tests(out)
            stray = sorted(set(t.split("/")[0] for t in failed) - set(names))
            detail = f"{len(failed)} failing test(s)" if not passed else "grading tests PASS on the broken tree"
            record("C", not passed and not stray, detail + (f"; non-grading tests fail too: {stray}" if stray else ""), out if passed or stray else "")
            report["C_failing"] = failed
        reset(work)

    if "D" in args.phases:
        apply(work, task / "tests.patch")
        overlay_hidden(task, work)
        git(work, "add", "-A")
        git(work, "commit", "-qm", "fixed + grading tests")
        per_file: dict[str, list[str]] = {}
        undetected = []
        for path in bug_files:
            apply(work, task / "bug.patch", include=path)
            passed, out = go_test(work, pkgs, only=names)
            per_file[path] = failing_tests(out)
            if passed:
                undetected.append(path)
            elif not per_file[path]:
                per_file[path] = ["<build or package failure>"]
            git(work, "checkout", "-q", "--", path)
            print(f"     {'UNDETECTED' if passed else 'detected  '} {path}  ->  {', '.join(per_file[path][:4])}")
        record(
            "D",
            not undetected,
            "every changed file is caught on its own" if not undetected else f"not caught alone: {', '.join(undetected)}",
        )
        report["D_per_file"] = per_file

    report["ok"] = ok
    (task / "gate.json").write_text(json.dumps(report, indent=2) + "\n")
    print("GATE", "PASSED" if ok else "FAILED")
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
