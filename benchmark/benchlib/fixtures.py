"""Fixture preparation, verification, diffing and drift repair.

A task is a directory containing:

``repo/``
    The starting source tree.  It must fail ``verify.sh`` before any agent
    edits it.
``task.md``
    The exact prompt handed to both agents.
``verify.sh <workdir> <base-rev>``
    The grader.  It restores its own test files from the fixture commit, then
    runs the suite.  Exit zero means solved.
``reference/``
    The known-good patch used by ``check_fixtures.sh`` to prove the task is
    solvable.

A measured run copies ``repo/`` into a throwaway directory, commits it, and
keeps that commit id so the verifier can restore tests even if the agent changed
them.  The fixture source itself is never edited.
"""

from __future__ import annotations

import hashlib
import json
import os
import pathlib
import shutil
import subprocess
import tempfile
from typing import Any, Optional

from . import util
from .config import TASKS_DIR

# Generated state that is not part of an agent's solution.  Kept out of the
# fixture commit, the measured diff and the pristine comparison.  ``ogcode.json``
# is written after the commit so the isolation config never counts as a change.
JUNK = [
    ".ogcode/",
    "ogcode.json",
    "__pycache__/",
    "node_modules/",
    ".pytest_cache/",
    ".opencode/",
    "*.pyc",
]

JUNK_PARTS = {".ogcode", "__pycache__", "node_modules", ".pytest_cache", ".opencode"}

# Never copy generated state into a measured worktree.  The fixture commit
# excludes it either way, but copying stale bytecode or tool state would still
# give the agent a dirty starting directory.
COPY_IGNORE = shutil.ignore_patterns(
    "__pycache__", "*.pyc", ".pytest_cache", ".DS_Store", ".ogcode", ".opencode"
)


# A task that carries this file belongs to a named suite.  The marker holds the
# suite label, so a run can select the whole suite with ``--tasks <label>``
# instead of listing every task.
SUITE_FILE = "suite.txt"


def discover_all_tasks() -> list[str]:
    """Every task directory that has a prompt file, sorted for stable output."""
    return sorted(
        path.name
        for path in TASKS_DIR.iterdir()
        if path.is_dir()
        and (path / "task.md").is_file()
        and (path / "repo").is_dir()
    )


# A task that carries this file runs only when a config names it or its suite:
# ``"tasks": "all"`` leaves it out.  For tasks that need a run environment the
# ordinary presets do not set up (an offline sandbox, a prepared toolchain
# cache), so adding them does not change what an existing preset measures.
ON_REQUEST_FILE = "on_request.txt"


def discover_default_tasks() -> list[str]:
    """What ``"tasks": "all"`` selects: every task not marked on-request."""
    return [
        name
        for name in discover_all_tasks()
        if not (TASKS_DIR / name / ON_REQUEST_FILE).is_file()
    ]


def suite_of(task: str) -> str:
    """The suite a task belongs to through ``suite.txt``, empty when it carries none."""
    path = TASKS_DIR / task / SUITE_FILE
    return path.read_text().strip() if path.is_file() else ""


# A task that carries this file shares its ogcode index with every other task
# naming the same group AND having the same fixture content.  For a suite whose
# tasks all start from one tree (several independent bugs in one checkout,
# each task asking about one of them): the index is the same for all of them,
# so it is built once instead of once per task.
INDEX_GROUP_FILE = "index_group.txt"


def index_group(task: str) -> str:
    """The name a task's index entry is filed under: its group, else the task."""
    path = TASKS_DIR / task / INDEX_GROUP_FILE
    label = path.read_text().strip() if path.is_file() else ""
    return label or task


def discover_suite(label: str) -> list[str]:
    """Every task whose suite marker is ``label``, sorted."""
    return [name for name in discover_all_tasks() if suite_of(name) == str(label)]


def expand_selectors(selectors: list[str]) -> tuple[list[str], list[str]]:
    """Resolve task names and suite labels, returning chosen tasks and unknown names.

    A selector that names a task selects that task; one that names a suite
    selects every member in discovery order.  Duplicates are dropped while
    keeping the first position, so a run never repeats a task.
    """
    known = discover_all_tasks()
    suites = {}
    for name in known:
        label = suite_of(name)
        if label:
            suites.setdefault(label, []).append(name)
    chosen: list[str] = []
    unknown: list[str] = []
    for selector in selectors:
        if selector in known:
            chosen.append(selector)
        elif selector in suites:
            chosen.extend(suites[selector])
        else:
            unknown.append(selector)
    return list(dict.fromkeys(chosen)), unknown


def task_prompt(task: str) -> str:
    """The shared task text, passed as one argument to each agent.

    It states only the failure, never where to look or how to solve it.
    The per-agent user prompt is derived from it in ``agents.agent_prompt``
    (ogcode alone gets the codebase-map directive).
    """
    prompt = (TASKS_DIR / task / "task.md").read_text().strip()
    if not prompt:
        raise SystemExit(f"task {task} has an empty task.md")
    return prompt


def prepare(task: str, dest: pathlib.Path) -> str:
    """Copy a fixture into ``dest``, commit it, and return the fixture revision."""
    # symlinks=True: a real repository can hold links (Telegraf's test data
    # has dangling ones); following them fails on the dangling and turns the
    # rest into copies the fixture commit would then record as files.
    shutil.copytree(
        TASKS_DIR / task / "repo",
        dest,
        dirs_exist_ok=True,
        ignore=COPY_IGNORE,
        symlinks=True,
    )
    util.git(dest, "init", "-q")
    exclude = dest / ".git" / "info" / "exclude"
    exclude.parent.mkdir(parents=True, exist_ok=True)
    exclude.write_text("\n".join(JUNK) + "\n")
    util.git(dest, "add", "-A")
    util.git(
        dest,
        "-c",
        "user.email=bench@ogcode.in",
        "-c",
        "user.name=bench",
        "-c",
        "commit.gpgsign=false",
        "commit",
        "-qm",
        "fixture",
    )
    # Written after the commit and kept out of the tree by .git/info/exclude, so
    # the isolation config never counts as something the agent changed.
    from .agents import ogcode_isolation

    (dest / "ogcode.json").write_text(
        json_dump(ogcode_isolation()) + "\n"
    )
    return util.git(dest, "rev-parse", "HEAD").strip()


def json_dump(value: Any) -> str:
    """Stable JSON for a file written into a fixture."""
    return json.dumps(value, indent=2)


GIT_ISOLATION_CONFIG = (
    "core.hooksPath=" + os.devnull,
    "core.fsmonitor=false",
)


def _isolated_git(dest: pathlib.Path, *args: str) -> str:
    """Run git with user/system config, hooks and replace refs neutralised."""
    flags = ["--no-replace-objects"]
    for setting in GIT_ISOLATION_CONFIG:
        flags.extend(["-c", setting])
    return util.git(dest, *flags, *args)


def _capture_patch(dest: pathlib.Path, rev: str) -> str:
    """Stage the agent's changes in dest and return its diff vs the fixture rev."""
    _isolated_git(dest, "add", "-A")
    # --binary so binary agent files round-trip through the patch exactly.
    return _isolated_git(dest, "diff", "--cached", "--binary", rev)


def save_patch(dest: pathlib.Path, rev: str, target: pathlib.Path) -> bool:
    """Write the agent's diff against the fixture revision to ``target``.

    Kept with the attempt's logs so a result can be re-graded, or read, after
    the worktree is gone -- without paying for the attempt again.  Best
    effort: a tree whose git history the agent broke yields no file.
    """
    try:
        patch = _capture_patch(dest, rev)
    except (subprocess.CalledProcessError, OSError):
        return False
    try:
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(patch)
    except OSError:
        return False
    return True


def _overlay_tree(source: pathlib.Path, target: pathlib.Path) -> None:
    """Copy source over target, skipping .git and junk directories."""
    for path in sorted(source.rglob("*")):
        if not path.is_file() and not path.is_symlink():
            continue
        rel = path.relative_to(source)
        if rel.parts and rel.parts[0] == ".git":
            continue
        if any(part in JUNK_PARTS for part in rel.parts):
            continue
        dest_path = target / rel
        dest_path.parent.mkdir(parents=True, exist_ok=True)
        if path.is_symlink():
            # Recreate the link itself: its target may be a directory or may
            # not exist, and neither can be copied as a file.
            if dest_path.is_symlink() or dest_path.is_file():
                dest_path.unlink()
            elif dest_path.is_dir():
                shutil.rmtree(dest_path)
            os.symlink(os.readlink(path), dest_path)
            continue
        shutil.copy2(path, dest_path)


def verify(
    task: str,
    dest: pathlib.Path,
    rev: str,
    timeout_s: int,
    env: dict[str, str],
    rebuilt_dir: Optional[pathlib.Path] = None,
) -> tuple[bool, str]:
    """Run a task's verifier against a pristine copy plus the agent's diff.

    The tree the agent ran in is never trusted directly: a fresh copy of the
    pristine fixture is committed, the agent's own diff (staged against the
    fixture revision) is applied on top, and the verifier runs there.  If the
    patch does not apply cleanly -- or the agent's tree has no usable git
    history -- the agent's tree is overlaid onto the pristine copy instead,
    still inside the rebuilt directory.  Either way the verifier executes
    only harness-built state: its .git, the fixture commit it restores tests
    from, and the isolation config are all freshly prepared.

    ``rebuilt_dir`` names the directory to rebuild in (emptied first, removed
    after).  The default is a random temporary directory; a stable one lets a
    compiler cache keyed by source path carry over between verifications.
    """
    child_env = dict(env)
    child_env["GIT_CONFIG_NOSYSTEM"] = "1"
    child_env["GIT_CONFIG_GLOBAL"] = os.devnull
    if rebuilt_dir is None:
        rebuilt = pathlib.Path(tempfile.mkdtemp(prefix="ogcode-benchmark-verify-"))
    else:
        rebuilt = pathlib.Path(rebuilt_dir)
        shutil.rmtree(rebuilt, ignore_errors=True)
        rebuilt.mkdir(parents=True)
    try:
        pristine_rev = prepare(task, rebuilt)
        patch_applied = False
        if (dest / ".git").exists():
            try:
                patch: str | None = _capture_patch(dest, rev)
            except (subprocess.CalledProcessError, OSError):
                patch = None  # corrupt .git: fall through to the overlay
            if patch is None:
                pass
            elif patch.strip():
                proc_patch = rebuilt / ".agent.patch"
                proc_patch.write_text(patch)
                try:
                    _isolated_git(rebuilt, "apply", str(proc_patch))
                    patch_applied = True
                except (subprocess.CalledProcessError, OSError):
                    patch_applied = False
                finally:
                    try:
                        proc_patch.unlink()
                    except OSError:
                        pass
            else:
                patch_applied = True
        if not patch_applied:
            _overlay_tree(dest, rebuilt)
        proc = util.run_cmd(
            ["sh", str(TASKS_DIR / task / "verify.sh"), str(rebuilt), pristine_rev],
            rebuilt,
            timeout_s,
            child_env,
        )
        output = (proc["stdout"] + proc["stderr"]).strip()
        return proc["code"] == 0, output[-2000:]
    finally:
        shutil.rmtree(rebuilt, ignore_errors=True)


def diff_stats(dest: pathlib.Path) -> dict[str, Any]:
    """What the agent changed, relative to the fixture commit.

    Uses ``git diff --cached --numstat -z`` so paths containing tabs or
    newlines, and renames (which carry an extra NUL-separated old-path
    field), parse reliably; the new path is the one recorded.  Binary files
    report ``-`` for both counts and contribute the file with zero lines.
    On any git failure the result carries an ``error`` key so a broken or
    deleted ``.git`` is visible instead of silently reading as no change.
    """
    try:
        util.git(dest, "add", "-A")
        numstat = util.git(dest, "diff", "--cached", "--numstat", "-z")
    except subprocess.CalledProcessError as exc:
        detail = (exc.stderr or str(exc)).strip() if hasattr(exc, "stderr") else str(exc)
        return {
            "files": 0,
            "added": 0,
            "removed": 0,
            "paths": [],
            "error": detail or str(exc),
        }
    except OSError as exc:
        return {
            "files": 0,
            "added": 0,
            "removed": 0,
            "paths": [],
            "error": str(exc),
        }
    files = added = removed = 0
    paths: list[str] = []
    fields = numstat.split("\0")
    index = 0
    while index < len(fields):
        entry = fields[index]
        index += 1
        if not entry:
            continue
        parts = entry.split("\t", 2)
        if len(parts) < 3:
            continue
        files += 1
        added += int(parts[0]) if parts[0].isdigit() else 0
        removed += int(parts[1]) if parts[1].isdigit() else 0
        if parts[2] == "":
            # Rename: NUL-separated fields are "added\tremoved\t", old, new.
            if index + 1 >= len(fields):
                continue
            paths.append(fields[index + 1])
            index += 2
        else:
            paths.append(parts[2])
    return {"files": files, "added": added, "removed": removed, "paths": paths}


def tree_bytes(root: pathlib.Path) -> dict[str, bytes]:
    """Every non-junk file under ``root``, keyed by relative path."""
    out: dict[str, bytes] = {}
    for path in sorted(root.rglob("*")):
        if not path.is_file():
            continue
        rel = path.relative_to(root)
        if any(part in JUNK_PARTS for part in rel.parts):
            continue
        out[str(rel)] = path.read_bytes()
    return out


def fixture_digest(task: str) -> str:
    """Content hash of a task's starting repo, recorded in run metadata."""
    digest = hashlib.sha256()
    root = TASKS_DIR / task / "repo"
    for rel, content in sorted(tree_bytes(root).items()):
        digest.update(rel.encode())
        digest.update(b"\0")
        digest.update(content)
    return digest.hexdigest()


def snapshot_fixtures(tasks: list[str], pristine_root: pathlib.Path) -> None:
    """Keep a known-good copy of every fixture source for this run.

    The snapshot is refreshed at the start of every benchmark rather than kept
    forever: a checkout that was accidentally modified after a previous run
    must not become the pristine baseline for the next one.  Restoring drift is
    still a safety net, not a substitute for starting from the fixture on disk.
    """
    for task in tasks:
        dest = pristine_root / task
        if dest.exists():
            shutil.rmtree(dest)
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copytree(TASKS_DIR / task / "repo", dest, ignore=COPY_IGNORE, symlinks=True)


def drift_paths(pristine: pathlib.Path, live: pathlib.Path) -> list[str]:
    """Which files differ between the snapshot and the live fixture."""
    before, after = tree_bytes(pristine), tree_bytes(live)
    changed = []
    for name in sorted(set(before) | set(after)):
        if name not in before:
            changed.append(f"+{name}")
        elif name not in after:
            changed.append(f"-{name}")
        elif before[name] != after[name]:
            changed.append(f"~{name}")
    return changed


def restore_fixtures(tasks: list[str], pristine_root: pathlib.Path) -> list[str]:
    """Put fixture sources back after a run, returning tasks that had drifted.

    A run should never touch its fixture, but an agent that resolves a path
    outside its worktree can, and one corrupted fixture silently ruins every
    later run that copies it.  Comparing against the snapshot and repairing
    makes that loud instead of invisible.
    """
    repaired = []
    for task in tasks:
        live = TASKS_DIR / task / "repo"
        pristine = pristine_root / task
        if not pristine.exists():
            continue
        drift = drift_paths(pristine, live)
        if drift:
            shutil.rmtree(live, ignore_errors=True)
            shutil.copytree(pristine, live, symlinks=True)
            repaired.append(f"{task}: {', '.join(drift)}")
    return repaired


def check_task(
    task: str,
    timeout_s: int,
    env: dict[str, str],
    rebuilt_dir: Optional[pathlib.Path] = None,
) -> dict[str, Any]:
    """Red/green self-check used by the test suite.

    Returns a small dictionary instead of printing, so one task's failure does
    not hide the result of the others.  ``check_fixtures.sh`` is the
    human-facing wrapper around the same procedure.  ``rebuilt_dir`` is passed
    to :func:`verify`: one stable directory lets a compiler cache carry over
    from task to task, which matters when many tasks share one large tree.
    """
    work = pathlib.Path(tempfile.mkdtemp(prefix=f"check-{task}-"))
    try:
        rev = prepare(task, work)
        red, red_output = verify(task, work, rev, timeout_s, env, rebuilt_dir)
        shutil.copytree(TASKS_DIR / task / "reference", work, dirs_exist_ok=True)
        green, green_output = verify(task, work, rev, timeout_s, env, rebuilt_dir)
        return {
            "task": task,
            "red_as_expected": not red,
            "red_output": red_output,
            "reference_green": green,
            "green_output": green_output,
        }
    finally:
        shutil.rmtree(work, ignore_errors=True)
