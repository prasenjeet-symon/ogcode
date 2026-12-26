"""Tests for the options a public-repository suite runs under.

``run.sandbox``, ``run.workdir``, ``run.agent_env``, ``run.ogcode_directive``
and a task's ``index_group.txt`` are all opt-in: with none of them set the
harness behaves exactly as it did for every recorded sample, and the first
group of tests pins that.
"""

from __future__ import annotations

import pathlib
import platform
import shutil
import sys
import tempfile
import unittest
from unittest import mock

try:
    from . import support
except ImportError:
    import support

from benchlib import agents, config, fixtures, indexcache, runner, sandbox


def _config(**run: object) -> config.BenchmarkConfig:
    cfg = config.load_config("ollama-quant-policy", allow_zero_price=True)
    for key, value in run.items():
        setattr(cfg.run, key, value)
    return cfg


class DefaultsUnchangedTest(unittest.TestCase):
    def test_default_attempt_runs_in_a_random_temp_directory(self) -> None:
        cfg = _config()
        first = runner.attempt_workdir(cfg, "t", "ogcode", 1)
        second = runner.attempt_workdir(cfg, "t", "ogcode", 1)
        try:
            self.assertNotEqual(first, second)
            self.assertIsNone(runner.verify_workdir(cfg))
        finally:
            first.rmdir()
            second.rmdir()

    def test_default_prompt_is_the_recorded_directive(self) -> None:
        self.assertEqual(
            agents.agent_prompt("ogcode", "task"),
            "task\n\n" + agents.OGCODE_CODEBASE_MAP_DIRECTIVE,
        )
        self.assertEqual(agents.agent_prompt("opencode", "task"), "task")

    def test_a_task_without_a_group_keys_its_index_by_its_own_name(self) -> None:
        self.assertEqual(fixtures.index_group("ollama-quant-policy"), "ollama-quant-policy")


class StableWorkdirTest(unittest.TestCase):
    def test_every_attempt_gets_the_same_emptied_path(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            target = pathlib.Path(tmp) / "work" / "suite"
            cfg = _config(workdir=str(target))
            work = runner.attempt_workdir(cfg, "t", "ogcode", 1)
            self.assertEqual(work, target)
            # Leftovers from the previous attempt, one of them read-only the
            # way a Go module cache leaves directories.
            locked = work / "pkg" / "mod"
            locked.mkdir(parents=True)
            (locked / "file.go").write_text("x")
            locked.chmod(0o500)
            again = runner.attempt_workdir(cfg, "t", "opencode", 2)
            self.assertEqual(again, target)
            self.assertEqual(list(again.iterdir()), [])
            # The verifier rebuilds beside the attempt, never inside it.
            self.assertEqual(runner.verify_workdir(cfg), target.with_name("suite.verify"))

    def test_relative_workdir_is_refused(self) -> None:
        with self.assertRaises(SystemExit):
            runner.attempt_workdir(_config(workdir="relative/path"), "t", "ogcode", 1)

    def test_home_placeholder_is_the_real_home(self) -> None:
        cfg = _config(agent_env={"GOMODCACHE": "{home}/.cache/mod", "GOPROXY": "off"})
        env = runner.agent_env(cfg)
        self.assertEqual(env["GOPROXY"], "off")
        self.assertEqual(env["GOMODCACHE"], str(pathlib.Path.home() / ".cache/mod"))


class DirectiveTest(unittest.TestCase):
    def test_symptom_wording_names_no_test_and_gives_no_location(self) -> None:
        text = agents.agent_prompt("ogcode", "task", "symptom")
        self.assertTrue(text.startswith("task\n\n"))
        self.assertNotIn("failing tests", text)
        self.assertIn("the problem described above", text)
        # Tool use only: nothing about where the problem is or how wide.
        directive = text.split("\n\n", 1)[1]
        for leak in ("many files", "several", "every folder", "more than one"):
            self.assertNotIn(leak, directive)
        # It differs from the recorded wording only where that named tests.
        recorded = agents.OGCODE_CODEBASE_MAP_DIRECTIVE
        self.assertEqual(
            directive.replace("the problem described above", "the failures").replace(
                "the specific files behind it", "the specific files behind the failing tests"
            ),
            recorded,
        )
        # opencode never receives either wording.
        self.assertEqual(agents.agent_prompt("opencode", "task", "symptom"), "task")

    def test_workflow_wording_states_every_step_and_gives_no_location(self) -> None:
        text = agents.agent_prompt("ogcode", "task", "workflow")
        self.assertTrue(text.startswith("task\n\n"))
        directive = text.split("\n\n", 1)[1]
        # The steps the pilot showed being skipped: the descent below the
        # root, and the file map before a read.
        for step in ("`codebase_map`", "`subdir`", "one level under it, is not enough",
                     "`file_map`", "only the line ranges", "Never print source through the shell"):
            self.assertIn(step, directive)
        self.assertEqual([line[:2] for line in directive.splitlines()[1:]], ["1.", "2.", "3.", "4.", "5."])
        # Tool use only, the same text for every task: no product area, no
        # file or folder of the tree, no count of places.
        lowered = directive.lower()
        for leak in ("plugin", "input", "output", "parser", "telegraf", ".go", "many files",
                     "several", "more than one", "every folder"):
            self.assertNotIn(leak, lowered)
        self.assertFalse(any(ch.isdigit() for ch in directive.replace("1.", "").replace("2.", "")
                             .replace("3.", "").replace("4.", "").replace("5.", "").replace("step 2", "")))
        # The recorded wordings are untouched, and opencode gets none of them.
        self.assertNotEqual(directive, agents.OGCODE_CODEBASE_MAP_DIRECTIVE_SYMPTOM)
        self.assertEqual(agents.agent_prompt("opencode", "task", "workflow"), "task")

    def test_unknown_directive_is_refused(self) -> None:
        with self.assertRaises(SystemExit):
            agents.agent_prompt("ogcode", "task", "hint")


class IndexGroupTest(unittest.TestCase):
    def test_tasks_of_one_group_with_one_tree_share_an_entry(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tasks = pathlib.Path(tmp) / "tasks"
            for name in ("suite-a", "suite-b", "solo"):
                (tasks / name / "repo").mkdir(parents=True)
                (tasks / name / "repo" / "main.go").write_text("package main\n")
                (tasks / name / "task.md").write_text("fix it\n")
            for name in ("suite-a", "suite-b"):
                (tasks / name / "index_group.txt").write_text("suite\n")
            cfg = _config()
            provider = mock.Mock(kind="custom", base_url="https://example.test/v1")
            with mock.patch.object(fixtures, "TASKS_DIR", tasks):
                specs = {
                    name: indexcache.Spec.of(
                        name, config=cfg, provider=provider,
                        ogcode_version="ogcode test", cache_dir=pathlib.Path(tmp) / "cache",
                    )
                    for name in ("suite-a", "suite-b", "solo")
                }
            self.assertEqual(specs["suite-a"].entry, specs["suite-b"].entry)
            self.assertEqual(specs["suite-a"].key, specs["suite-b"].key)
            self.assertTrue(specs["suite-a"].entry.name.startswith("suite-"))
            # Same bytes, no group: its own entry.
            self.assertNotEqual(specs["solo"].entry, specs["suite-a"].entry)
            # The build still copies the task's own fixture.
            self.assertEqual(specs["suite-b"].task, "suite-b")

    def test_a_forced_rebuild_builds_a_shared_entry_once(self) -> None:
        # Fourteen tasks on one tree must not pay for fourteen index builds.
        with tempfile.TemporaryDirectory() as tmp:
            specs = [
                indexcache.Spec(
                    task=name, fixture_sha256="same", model="m", provider="custom",
                    base_url=None, ogcode_version="ogcode test",
                    cache_dir=pathlib.Path(tmp), group="suite",
                )
                for name in ("suite-a", "suite-b", "suite-c")
            ]
            built: list[str] = []

            def fake_build(spec: indexcache.Spec, _context: object) -> dict[str, object]:
                built.append(spec.task)
                spec.entry.mkdir(parents=True, exist_ok=True)
                return {"ok": True, "origin": "built", "key": spec.key}

            with mock.patch.object(indexcache, "build", side_effect=fake_build), \
                    mock.patch.object(indexcache, "is_cached", side_effect=lambda s: s.entry.is_dir()), \
                    mock.patch.object(indexcache, "read_meta", return_value={"pages": 3}):
                forced = indexcache.prebuild(specs, None, force=True)
                self.assertEqual(built, ["suite-a"])
                self.assertEqual([row["origin"] for row in forced], ["built", "cached", "cached"])
                # A second forced pass rebuilds, again once.
                indexcache.prebuild(specs, None, force=True)
                self.assertEqual(built, ["suite-a", "suite-a"])

    def test_a_group_does_not_merge_different_trees(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tasks = pathlib.Path(tmp) / "tasks"
            for name, body in (("suite-a", "one"), ("suite-b", "two")):
                (tasks / name / "repo").mkdir(parents=True)
                (tasks / name / "repo" / "main.go").write_text(body)
                (tasks / name / "task.md").write_text("fix it\n")
                (tasks / name / "index_group.txt").write_text("suite\n")
            provider = mock.Mock(kind="custom", base_url="https://example.test/v1")
            with mock.patch.object(fixtures, "TASKS_DIR", tasks):
                a, b = (
                    indexcache.Spec.of(
                        name, config=_config(), provider=provider,
                        ogcode_version="ogcode test", cache_dir=pathlib.Path(tmp) / "cache",
                    )
                    for name in ("suite-a", "suite-b")
                )
            self.assertNotEqual(a.entry, b.entry)


class OnRequestTest(unittest.TestCase):
    def test_all_leaves_on_request_tasks_out_but_a_suite_selects_them(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tasks = pathlib.Path(tmp) / "tasks"
            for name in ("plain", "wide-a", "wide-b"):
                (tasks / name / "repo").mkdir(parents=True)
                (tasks / name / "task.md").write_text("fix it\n")
            for name in ("wide-a", "wide-b"):
                (tasks / name / "suite.txt").write_text("wide\n")
                (tasks / name / "on_request.txt").write_text("needs the offline sandbox\n")
            with mock.patch.object(fixtures, "TASKS_DIR", tasks):
                cfg = _config(tasks=[])
                self.assertEqual(config.task_names(cfg), ["plain"])
                self.assertEqual(fixtures.discover_all_tasks(), ["plain", "wide-a", "wide-b"])
                cfg = _config(tasks=["wide"])
                self.assertEqual(config.task_names(cfg), ["wide-a", "wide-b"])
                cfg = _config(tasks=["wide-b"])
                self.assertEqual(config.task_names(cfg), ["wide-b"])


class SandboxProfileTest(unittest.TestCase):
    def test_profile_allows_loopback_only_and_hides_both_spellings(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            hidden = pathlib.Path(tmp) / "tasks"
            hidden.mkdir()
            text = sandbox.profile([hidden])
            self.assertIn("(deny network-outbound)", text)
            self.assertIn('(allow network-outbound (remote ip "localhost:*"))', text)
            self.assertIn(f'(deny file-read* file-write* (subpath "{hidden}"))', text)
            self.assertIn(f'(deny file-read* file-write* (subpath "{hidden.resolve()}"))', text)
            self.assertLess(text.index("(deny network-outbound)"), text.index("(allow network-outbound"))
            # An exception inside a hidden directory has to come after the deny.
            logs = hidden / "logs"
            text = sandbox.profile([hidden], [logs])
            self.assertLess(
                text.index(f'(deny file-read* file-write* (subpath "{hidden}"))'),
                text.index(f'(allow file-read* file-write* (subpath "{logs}"))'),
            )

    def test_wrap_refuses_to_run_unsandboxed_where_there_is_no_sandbox(self) -> None:
        with mock.patch.object(sandbox, "available", return_value=False):
            with self.assertRaises(SystemExit):
                sandbox.wrap(["true"])
            self.assertTrue(sandbox.self_test())

    def test_hidden_paths_always_include_the_task_and_suite_sources(self) -> None:
        cfg = _config(hidden_paths=["{home}/.cache/src"])
        hidden = runner.sandbox_hidden(cfg)
        self.assertEqual(hidden[0], config.TASKS_DIR)
        # A suite's README says what each task changed.
        self.assertEqual(hidden[1], config.SUITES_DIR)
        self.assertEqual(hidden[2], pathlib.Path.home() / ".cache/src")
        # Earlier attempts' patches and logs live in the results directory.
        out = pathlib.Path("/tmp/results")
        self.assertEqual(runner.sandbox_hidden(cfg, out)[-1], out)

    def test_the_verifiers_stable_directory_is_hidden_too(self) -> None:
        # It sits beside the attempt's directory and holds the grading tests
        # while a verification runs (and after one that was killed).
        cfg = _config(workdir="/tmp/agent-bench/suite", jobs=1)
        self.assertIn(pathlib.Path("/tmp/agent-bench/suite.verify"), runner.sandbox_hidden(cfg))
        self.assertNotIn(None, runner.sandbox_hidden(_config()))

    @unittest.skipUnless(platform.system() == "Darwin", "sandbox-exec is macOS only")
    def test_profile_holds_on_this_machine(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            hidden = pathlib.Path(tmp).resolve() / "secret"
            hidden.mkdir()
            (hidden / "answer.txt").write_text("42")
            self.assertEqual(sandbox.self_test([hidden]), [])
            # And the same probe outside the sandbox is NOT a denial, so the
            # self-test cannot pass merely because the network is down.
            import subprocess

            outside = subprocess.run(
                [sys.executable, "-c", sandbox._PROBE, "connect", "192.0.2.1", "9", ""],
                capture_output=True, text=True, timeout=30,
            ).stdout.strip()
            self.assertNotEqual(outside, "denied")
            readable = subprocess.run(
                sandbox.wrap([sys.executable, "-c", "print(open(%r).read())" % str(hidden / "answer.txt")]),
                capture_output=True, text=True, timeout=30,
            ).stdout.strip()
            self.assertEqual(readable, "42")  # not hidden unless listed
            # A log folder inside a hidden directory stays usable; its
            # siblings do not.
            logs = hidden / "logs"
            logs.mkdir()
            script = (
                "import sys\n"
                "open(sys.argv[1] + '/run.log', 'w').write('ok')\n"
                "print(open(sys.argv[1] + '/run.log').read())\n"
                "try:\n"
                "    open(sys.argv[2]).read(); print('leak')\n"
                "except OSError:\n"
                "    print('hidden')\n"
            )
            out = subprocess.run(
                sandbox.wrap(
                    [sys.executable, "-c", script, str(logs), str(hidden / "answer.txt")],
                    [hidden],
                    [logs],
                ),
                capture_output=True, text=True, timeout=30,
            ).stdout.split()
            self.assertEqual(out, ["ok", "hidden"])


class VerifyDirectoryTest(unittest.TestCase):
    def test_verifier_can_rebuild_in_a_named_directory(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tasks = pathlib.Path(tmp) / "tasks"
            task = tasks / "probe"
            (task / "repo").mkdir(parents=True)
            (task / "repo" / "a.txt").write_text("a\n")
            (task / "task.md").write_text("fix\n")
            # Passes only when run in the directory it was told to rebuild in.
            (task / "verify.sh").write_text('#!/bin/sh\ncase "$1" in */stable.verify) exit 0;; esac\nexit 1\n')
            work = pathlib.Path(tmp) / "work"
            stable = pathlib.Path(tmp) / "stable.verify"
            stable.mkdir()
            (stable / "stale").write_text("left over")
            with mock.patch.object(fixtures, "TASKS_DIR", tasks):
                work.mkdir()
                rev = fixtures.prepare("probe", work)
                env = support.providers.verifier_env()
                self.assertEqual(fixtures.verify("probe", work, rev, 30, env)[0], False)
                self.assertEqual(fixtures.verify("probe", work, rev, 30, env, stable)[0], True)
            self.assertFalse(stable.exists())


class SavedPatchTest(unittest.TestCase):
    def test_an_attempts_patch_is_saved_and_reapplies(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tasks = pathlib.Path(tmp) / "tasks"
            (tasks / "t" / "repo").mkdir(parents=True)
            (tasks / "t" / "repo" / "a.txt").write_text("one\n")
            work = pathlib.Path(tmp) / "work"
            work.mkdir()
            with mock.patch.object(fixtures, "TASKS_DIR", tasks):
                rev = fixtures.prepare("t", work)
            (work / "a.txt").write_text("two\n")
            (work / "new.txt").write_text("added\n")
            target = pathlib.Path(tmp) / "logs" / "agent.patch"
            self.assertTrue(fixtures.save_patch(work, rev, target))
            text = target.read_text()
            self.assertIn("+two", text)
            self.assertIn("new.txt", text)
            # A tree with no usable history yields no file instead of an error.
            self.assertFalse(
                fixtures.save_patch(pathlib.Path(tmp) / "missing", rev, pathlib.Path(tmp) / "x.patch")
            )


class SymlinkFixtureTest(unittest.TestCase):
    def test_a_fixture_with_links_is_copied_committed_and_overlaid(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tasks = pathlib.Path(tmp) / "tasks"
            repo = tasks / "links" / "repo"
            (repo / "data").mkdir(parents=True)
            (repo / "data" / "real.txt").write_text("real\n")
            (repo / "to_file").symlink_to("data/real.txt")
            (repo / "to_dir").symlink_to("data")
            (repo / "dangling").symlink_to("../nowhere")
            (tasks / "links" / "task.md").write_text("fix\n")
            (tasks / "links" / "verify.sh").write_text(
                '#!/bin/sh\ncd "$1" && test -L dangling && test -L to_dir && test -L to_file\n'
            )
            with mock.patch.object(fixtures, "TASKS_DIR", tasks):
                work = pathlib.Path(tmp) / "work"
                work.mkdir()
                rev = fixtures.prepare("links", work)
                for name in ("to_file", "to_dir", "dangling"):
                    self.assertTrue((work / name).is_symlink(), name)
                env = support.providers.verifier_env()
                # The patch path, and the overlay path taken when the agent's
                # tree has no usable git history.
                self.assertTrue(fixtures.verify("links", work, rev, 30, env)[0])
                shutil.rmtree(work / ".git")
                self.assertTrue(fixtures.verify("links", work, rev, 30, env)[0])
                fixtures.snapshot_fixtures(["links"], pathlib.Path(tmp) / "pristine")
                self.assertTrue((pathlib.Path(tmp) / "pristine" / "links" / "dangling").is_symlink())


if __name__ == "__main__":
    unittest.main()
