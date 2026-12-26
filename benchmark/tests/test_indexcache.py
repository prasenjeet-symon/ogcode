"""Tests for the reusable, content-keyed benchmark index.

A fake ``ogcode`` stands in for the real binary: it answers ``version`` and,
on ``index``, writes a project database in the shape ogcode leaves behind —
document pages whose paths are absolute, plus the session and credential rows
that must never reach the cache.
"""

from __future__ import annotations

import dataclasses
import os
import pathlib
import sqlite3
import sys
import tempfile
import unittest
from unittest import mock

try:
    from . import support
except ImportError:
    import support

from benchlib import indexcache, providers, util

FAKE_OGCODE = """#!/usr/bin/env python3
import pathlib
import sqlite3
import sys

if len(sys.argv) > 1 and sys.argv[1] == "version":
    print("ogcode fake-1.0.0")
    raise SystemExit(0)

if not (len(sys.argv) > 1 and sys.argv[1] == "index"):
    raise SystemExit(0)

# The project root as ogcode takes it: Go's os.Getwd() returns $PWD when that
# names the current directory, i.e. the spelling the harness passed, symlinks
# unresolved (/var/folders/... on macOS, where getcwd() says /private/var/...).
import os
root = pathlib.Path.cwd()
pwd = os.environ.get("PWD", "")
if pwd.startswith("/") and os.path.samefile(pwd, root):
    root = pathlib.Path(pwd)
(root / ".ogcode").mkdir(exist_ok=True)
con = sqlite3.connect(root / ".ogcode" / "ogcode.db")
con.executescript(\"\"\"
create table if not exists doc_page_index(id text primary key, doc_path text, page_num integer, keywords text, labels text, indexed_at integer, mod_time integer);
create table if not exists index_excludes(id text primary key, directory text, pattern text, created_at integer);
create table if not exists index_exclude_seed(directory text primary key, seeded_at integer);
create table if not exists session(id text primary key, cwd text);
create table if not exists message(id text primary key);
create table if not exists part(id text primary key);
create table if not exists usage_event(id text primary key, input integer, output integer, reasoning integer, cache_read integer, cache_write integer);
create table if not exists note(id text primary key);
create table if not exists provider_config(id text primary key, api_key text);
create table if not exists ogx_account(id text primary key, token text);
create table if not exists index_consent(directory text primary key, allowed integer, time_updated integer);
create table if not exists permission_grant(id text primary key, note text);
create table if not exists board_agent(id text primary key, note text);
create table if not exists web_cache(id text primary key, url text);
create table if not exists file_change(id text primary key, path text);
create table if not exists turn_summary(id text primary key, note text);
create virtual table if not exists memory_search using fts5(body);
create table if not exists goose_db_version(id integer primary key autoincrement, version_id integer not null, is_applied integer not null, tstamp timestamp default (datetime('now')));
insert or ignore into goose_db_version(version_id, is_applied) values (0, 1), (96, 1);
\"\"\")
docs = [
    path
    for path in root.rglob("*")
    if path.is_file() and not ({".ogcode", ".git"} & set(path.parts))
]
for number, doc in enumerate(sorted(docs)):
    con.execute(
        "insert or replace into doc_page_index values (?, ?, ?, ?, ?, ?, ?)",
        (f"page-{number:04d}", str(doc), 1, "key", "label", 1, 1000),
    )
con.execute("insert or replace into index_excludes values ('exclude-1', ?, '*', 1)", (str(root),))
con.execute("insert or replace into index_exclude_seed values (?, 1)", (str(root),))
con.execute("insert or replace into session values ('session-1', ?)", (str(root),))
con.execute("insert or replace into message values ('message-1')")
con.execute("insert or replace into part values ('part-1')")
con.execute("insert or replace into usage_event values ('usage-1', 100, 50, 10, 20, 5)")
con.execute("insert or replace into note values ('note-1')")
con.execute("insert or replace into provider_config values ('provider-1', 'sk-secret')")
con.execute("insert or replace into ogx_account values ('account-1', 'token-secret')")
con.execute("insert or replace into index_consent values (?, 1, 1)", (str(root),))
con.execute("insert or replace into permission_grant values ('grant-1', 'secret')")
con.execute("insert or replace into board_agent values ('agent-1', 'secret')")
con.execute("insert or replace into web_cache values ('cache-1', 'http://secret.example')")
con.execute("insert or replace into file_change values ('change-1', '/secret/path')")
con.execute("insert or replace into turn_summary values ('turn-1', 'secret')")
con.execute("insert into memory_search(body) values ('secret memory text')")
con.commit()
con.close()
print("index built")
"""

# Tables outside the index allowlist: dropped entirely from stored entries.
DROPPED_TABLES = (
    "session",
    "message",
    "part",
    "usage_event",
    "note",
    "provider_config",
    "ogx_account",
    "index_consent",
    "permission_grant",
    "board_agent",
    "web_cache",
    "file_change",
    "turn_summary",
    "memory_search",
    "memory_search_data",
    "memory_search_idx",
    "memory_search_content",
    "memory_search_docsize",
    "memory_search_config",
)


class FakeContext:
    """The parts of ``runner.RunContext`` a cache operation reads."""

    def __init__(self, config, provider, binary, cache_dir, version="ogcode fake-1.0.0"):
        self.config = config
        self.provider = provider
        self.binaries = {"ogcode": str(binary)}
        self.provider_env = dict(os.environ)
        self.index_cache = cache_dir
        self.index_rebuild = False
        self.ogcode_version = version


class IndexCacheTestCase(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.tmp = pathlib.Path(self._tmp.name)
        self.cache = self.tmp / "cache"
        self.binary = self.tmp / "ogcode"
        self.binary.write_text(FAKE_OGCODE)
        self.binary.chmod(0o755)
        self.cfg = support.load_config_data(
            self.tmp, self.config_data(tasks=["ollama-quant-policy"]), "config.json"
        )
        self.provider = providers.resolve_provider(self.cfg.provider)
        self.context = FakeContext(
            self.cfg, self.provider, self.binary, self.cache
        )

    @staticmethod
    def config_data(tasks: list[str], pricing=None) -> dict:
        data = {
            "name": "fake-index",
            "provider": {
                "kind": "custom",
                "base_url": "http://127.0.0.1:9/v1",
                "api_key_env": "BENCHMARK_API_KEY",
            },
            "model": {"id": "fake-model"},
            "run": {
                "reps": 1,
                "tasks": tasks,
                "agents": ["ogcode"],
                "index_timeout_s": 60,
                "output_dir": "results",
            },
        }
        if pricing is not None:
            data["model"]["pricing"] = pricing
        return data

    def spec(self, **overrides):
        spec = indexcache.Spec.of(
            "ollama-quant-policy",
            config=self.cfg,
            provider=self.provider,
            ogcode_version=self.context.ogcode_version,
            cache_dir=self.cache,
        )
        return dataclasses.replace(spec, **overrides) if overrides else spec

    def paths(self, db: pathlib.Path):
        con = sqlite3.connect(db)
        try:
            return [row[0] for row in con.execute("select doc_path from doc_page_index")]
        finally:
            con.close()

    def test_entry_is_keyed_by_fixture_model_provider_and_version(self) -> None:
        base = self.spec()
        self.assertEqual(base.key, self.spec().key)
        self.assertEqual(base.entry.name, f"ollama-quant-policy-{base.key[:12]}")
        for overrides in (
            {"fixture_sha256": "0" * 64},
            {"model": "other-model"},
            {"provider": "anthropic"},
            {"base_url": "http://other.example/v1"},
            {"ogcode_version": "ogcode 9.9.9"},
        ):
            with self.subTest(overrides=overrides):
                self.assertNotEqual(base.key, dataclasses.replace(base, **overrides).key)

    def test_build_stores_a_scrubbed_entry(self) -> None:
        spec = self.spec()
        result = indexcache.build(spec, self.context)
        self.assertTrue(result["ok"], result)
        self.assertEqual(result["origin"], "built")
        self.assertGreater(result["pages"], 0)
        self.assertTrue(spec.db.is_file())

        meta = indexcache.read_meta(spec)
        self.assertEqual(meta["key"], spec.key)
        self.assertEqual(meta["schema"], 3)
        self.assertEqual(meta["pages"], result["pages"])
        self.assertFalse(pathlib.Path(meta["source_root"]).exists())
        self.assertEqual(
            meta.get("build_tokens"),
            {"input": 100, "output": 50, "reasoning": 10, "cache_read": 20, "cache_write": 5},
        )
        self.assertEqual(result.get("tokens"), meta["build_tokens"])
        self.assertIn("cost_shared_usd", result)

        con = sqlite3.connect(spec.db)
        try:
            present = {
                row[0]
                for row in con.execute(
                    "select name from sqlite_master where type = 'table'"
                )
            }
            for table in DROPPED_TABLES:
                with self.subTest(table=table):
                    self.assertNotIn(table, present)
            self.assertEqual(con.execute("select count(*) from index_excludes").fetchone()[0], 1)
            # Goose is rewound to version 0 so ogcode replays its
            # migrations and recreates the dropped run tables on open;
            # mod_time is dropped so migration 049's bare ADD COLUMN
            # succeeds on replay (restore() re-stamps it).
            self.assertEqual(
                con.execute("select version_id from goose_db_version").fetchall(),
                [(0,)],
            )
            cols = {
                row[1]
                for row in con.execute("pragma table_info(doc_page_index)")
            }
            self.assertNotIn("mod_time", cols)
            # The DROP must name the column as a quoted identifier: an
            # unquoted `drop column mod_time` is parsed by SQLite as
            # dropping a column named `mod_time`... in every build —
            # except the shipped one silently no-ops it, leaving the
            # column in place to fail migration 049 on replay. Pin the
            # observable contract instead: the column is gone above.
            self.assertEqual(len(self.paths(spec.db)), result["pages"])
        finally:
            con.close()
        self.assertEqual(len(self.paths(spec.db)), result["pages"])

    def test_restore_rewrites_paths_and_drops_run_state(self) -> None:
        spec = self.spec()
        self.assertTrue(indexcache.build(spec, self.context)["ok"])
        source_root = indexcache.read_meta(spec)["source_root"]

        work = self.tmp / "work"
        (work / "src").mkdir(parents=True)
        (work / "src" / "ledger.py").write_text("print('hi')\n")
        restored = indexcache.restore(spec, work)
        self.assertIsNotNone(restored)
        self.assertGreater(restored["pages"], 0)

        db = work / ".ogcode" / "ogcode.db"
        paths = self.paths(db)
        self.assertTrue(paths)
        # Every entry lands under the worktree exactly as the agent's process
        # will see it (cwd and $PWD as passed), under no spelling of the
        # build root.
        self.assertEqual(restored["pages"], len(paths))
        for path in paths:
            self.assertTrue(path.startswith(str(work) + "/"), path)
            for spelling in indexcache.root_spellings(source_root):
                self.assertNotIn(spelling, path)

        con = sqlite3.connect(db)
        try:
            self.assertEqual(
                con.execute("select directory from index_excludes").fetchone()[0],
                str(work),
            )
            self.assertEqual(
                con.execute("select directory from index_exclude_seed").fetchone()[0],
                str(work),
            )
            # mod_time stays absent after restore: the scrub dropped
            # it so migration 049 re-adds it (default 0, reads stale,
            # refreshes once) when ogcode replays on open. Re-adding
            # it here would make that replay die on a duplicate column.
            cols = {
                row[1]
                for row in con.execute("pragma table_info(doc_page_index)")
            }
            self.assertNotIn("mod_time", cols)
            present = {
                row[0]
                for row in con.execute(
                    "select name from sqlite_master where type = 'table'"
                )
            }
            for table in DROPPED_TABLES:
                with self.subTest(table=table):
                    self.assertNotIn(table, present)
        finally:
            con.close()

    def test_rewrite_root_escapes_like_wildcards(self) -> None:
        db = self.tmp / "wild.db"
        con = sqlite3.connect(db)
        try:
            con.executescript(
                "create table doc_page_index(id text primary key, doc_path text);"
                "create table index_excludes(id text primary key, directory text);"
                "create table index_exclude_seed(directory text primary key);"
            )
            old = "/tmp/a_b%/repo"
            con.execute("insert into doc_page_index values ('1', ?)", (old + "/src/main.py",))
            con.execute(
                "insert into doc_page_index values ('2', ?)",
                ("/tmp/a_b%/repository/other.py",),
            )
            con.execute("insert into index_excludes values ('1', ?)", (old,))
            con.execute("insert into index_exclude_seed values (?)", (old,))
            con.commit()

            indexcache.rewrite_root(con, old, "/new/r%oot/repo")
            con.commit()

            rows = dict(con.execute("select id, doc_path from doc_page_index"))
            self.assertEqual(rows["1"], "/new/r%oot/repo/src/main.py")
            self.assertEqual(rows["2"], "/tmp/a_b%/repository/other.py")
            self.assertEqual(
                con.execute("select directory from index_excludes").fetchone()[0],
                "/new/r%oot/repo",
            )
            self.assertEqual(
                con.execute("select directory from index_exclude_seed").fetchone()[0],
                "/new/r%oot/repo",
            )
        finally:
            con.close()

    def test_acquire_builds_once_then_restores(self) -> None:
        first_work = self.tmp / "first"
        first_work.mkdir()
        first = indexcache.acquire(
            "ollama-quant-policy", first_work, self.context, self.tmp / "logs-first"
        )
        self.assertTrue(first["ok"], first)
        self.assertEqual(first["origin"], "built")

        second_work = self.tmp / "second"
        second_work.mkdir()
        second = indexcache.acquire(
            "ollama-quant-policy", second_work, self.context, self.tmp / "logs-second"
        )
        self.assertTrue(second["ok"], second)
        self.assertEqual(second["origin"], "restored")
        self.assertEqual(second["pages"], first["pages"])
        self.assertTrue(
            (self.tmp / "logs-second" / "index.stdout.log")
            .read_text()
            .startswith("index: restored")
        )
        for path in self.paths(second_work / ".ogcode" / "ogcode.db"):
            self.assertTrue(path.startswith(str(second_work) + "/"), path)

    def test_restore_finds_the_build_root_under_any_spelling(self) -> None:
        # The 2026-12-19 defect: ogcode stored the build root as $PWD spelled
        # it, the cache recorded it resolved, the rewrite matched nothing and
        # every attempt ran with an index its codebase map could not see.
        # An entry written that way must still restore.
        spec = self.spec()
        self.assertTrue(indexcache.build(spec, self.context)["ok"])
        meta = indexcache.read_meta(spec)
        stored = self.paths(spec.db)[0]
        self.assertTrue(stored.startswith(meta["source_root"] + "/"), stored)
        self.assertIn(meta["source_root"], meta["source_roots"])
        # Rewrite the record the old way: resolved root only.
        meta["source_root"] = os.path.realpath(meta["source_root"])
        meta.pop("source_roots")
        util.write_json(spec.meta, meta)

        work = self.tmp / "work"
        work.mkdir()
        restored = indexcache.restore(spec, work)
        paths = self.paths(work / ".ogcode" / "ogcode.db")
        self.assertEqual(restored["pages"], len(paths))
        self.assertGreater(restored["pages"], 0)
        for path in paths:
            self.assertTrue(path.startswith(str(work) + "/"), path)

    def test_an_index_that_cannot_be_moved_is_refused_not_passed_off(self) -> None:
        spec = self.spec()
        self.assertTrue(indexcache.build(spec, self.context)["ok"])
        # Point every stored path, and the entry's own record, somewhere the
        # restore has no way to know about.
        con = sqlite3.connect(spec.db)
        try:
            for table, column in (
                ("doc_page_index", "doc_path"),
                ("index_excludes", "directory"),
                ("index_exclude_seed", "directory"),
            ):
                con.execute(f"update {table} set {column} = '/elsewhere/tree' || substr({column}, ?)",
                            (len(indexcache.read_meta(spec)["source_root"]) + 1,))
            con.execute("delete from index_excludes")
            con.execute("delete from index_exclude_seed")
            con.commit()
        finally:
            con.close()

        work = self.tmp / "work"
        work.mkdir()
        with self.assertRaises(indexcache.RestoreMismatch):
            indexcache.restore(spec, work)
        self.assertFalse((work / ".ogcode" / "ogcode.db").exists())

        # The runner's guard sees a failed index, and nothing is rebuilt:
        # the entry is there, building again would spend the same money.
        with mock.patch.object(indexcache, "build", side_effect=AssertionError("rebuilt")):
            got = indexcache.acquire("ollama-quant-policy", work, self.context, self.tmp / "logs")
        self.assertFalse(got["ok"])
        self.assertEqual(got["pages"], 0)
        self.assertIn("none of them under", got["error"])

    def test_seen_by_session_counts_pages_under_the_recorded_session_folder(self) -> None:
        work = self.tmp / "work"
        (work / ".ogcode").mkdir(parents=True)
        self.assertIsNone(indexcache.seen_by_session(work))
        con = sqlite3.connect(work / ".ogcode" / "ogcode.db")
        con.executescript(
            "create table doc_page_index(id text primary key, doc_path text);"
            "create table session(id text primary key, directory text);"
        )
        con.execute("insert into doc_page_index values ('a', '/built/elsewhere/main.go')")
        con.execute("insert into doc_page_index values ('b', '/built/elsewhere/pkg/x.go')")
        con.commit()
        # No session yet: nothing can be said.
        self.assertIsNone(indexcache.seen_by_session(work))
        con.execute("insert into session values ('s1', '/attempt/tree')")
        con.commit()
        # The defect: an index is there, none of it under the session's folder.
        self.assertEqual(
            indexcache.seen_by_session(work),
            {"session_dir": "/attempt/tree", "pages": 0, "rows": 2},
        )
        con.execute("update doc_page_index set doc_path = '/attempt/tree' || substr(doc_path, 17)")
        con.commit()
        con.close()
        self.assertEqual(indexcache.seen_by_session(work)["pages"], 2)
        # A sibling folder with the same prefix is not "under" it.
        con = sqlite3.connect(work / ".ogcode" / "ogcode.db")
        con.execute("update session set directory = '/attempt/tre'")
        con.commit()
        con.close()
        self.assertEqual(indexcache.seen_by_session(work)["pages"], 0)

    def test_root_spellings_cover_the_macos_private_prefix(self) -> None:
        self.assertEqual(
            indexcache.root_spellings("/private/var/folders/x/T/build-1/")[:2],
            ["/private/var/folders/x/T/build-1", "/var/folders/x/T/build-1"],
        )
        self.assertIn("/private/var/folders/x/T/build-1", indexcache.root_spellings("/var/folders/x/T/build-1"))
        # A path with no symlink in it has one spelling.
        plain = os.path.realpath(str(self.tmp))
        if not plain.startswith(("/private/", "/var/", "/tmp/", "/etc/")):
            self.assertEqual(indexcache.root_spellings(plain), [plain])
        self.assertEqual(indexcache.root_spellings("/nonexistent-root/build")[0], "/nonexistent-root/build")
        self.assertEqual(indexcache.root_spellings(""), [])

    def test_build_runs_in_its_own_home_and_takes_spend_from_the_wire(self) -> None:
        seen: dict[str, str] = {}

        class FakeRecorder:
            client_base_url = "http://127.0.0.1:1/v1"

            def stop(self) -> dict:
                return {"usage_requests": 2, "tokens": {"input": 1000, "output": 200, "cache_read": 50}}

        real_run = indexcache.util.run_cmd

        def run_cmd(cmd, cwd, timeout, env, **kwargs):
            seen.update(HOME=env["HOME"], BASE=env.get("OPENAI_BASE_URL", ""))
            return real_run(cmd, cwd, timeout, env, **kwargs)

        self.cfg.run.wire_proxy = True
        with mock.patch.object(indexcache.wireproxy, "start", return_value=FakeRecorder()), \
                mock.patch.object(indexcache.util, "run_cmd", side_effect=run_cmd):
            result = indexcache.build(self.spec(), self.context)
        self.assertTrue(result["ok"], result)
        self.assertEqual(result["tokens"]["input"], 1000)
        self.assertEqual(result["tokens"]["output"], 200)
        self.assertEqual(result["tokens"]["cache_read"], 50)
        self.assertNotEqual(seen["HOME"], os.environ.get("HOME"))
        self.assertFalse(pathlib.Path(seen["HOME"]).exists())  # removed afterwards
        self.assertEqual(seen["BASE"], "http://127.0.0.1:1/v1")
        self.assertEqual((indexcache.read_meta(self.spec()) or {})["build_tokens"]["input"], 1000)

    def test_prebuild_skips_cached_entries_unless_forced(self) -> None:
        spec = self.spec()
        self.assertTrue(indexcache.build(spec, self.context)["ok"])

        cached = indexcache.prebuild([spec], self.context)
        self.assertEqual(cached[0]["origin"], "cached")
        self.assertEqual(cached[0]["duration_s"], 0.0)
        self.assertEqual(cached[0]["task"], "ollama-quant-policy")

        forced = indexcache.prebuild([spec], self.context, force=True)
        self.assertEqual(forced[0]["origin"], "built")
        self.assertTrue(forced[0]["ok"])

    def test_build_index_flag_fills_the_cache_and_exits(self) -> None:
        cfg_path = support.write_config(
            self.tmp, self.config_data(tasks=["ollama-quant-policy"]), "fake.json"
        )
        env = support.cli_env(BENCHMARK_API_KEY="test-key")
        args = (
            "--config",
            str(cfg_path),
            "--build-index",
            "--index-cache",
            str(self.cache),
            "--ogcode",
            str(self.binary),
            "--opencode",
            sys.executable,
        )

        proc = support.run_cli(*args, env=env)
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertIn("built", proc.stdout)
        self.assertIn("1 index(es) ready", proc.stdout)
        entries = list(self.cache.glob("ollama-quant-policy-*"))
        self.assertEqual(len(entries), 1, entries)
        self.assertTrue((entries[0] / "index.json").is_file())
        self.assertTrue((entries[0] / "ogcode.db").is_file())

        again = support.run_cli(*args, env=env)
        self.assertEqual(again.returncode, 0, again.stdout + again.stderr)
        self.assertIn("cached", again.stdout)

        rebuilt = support.run_cli(*args, "--rebuild-index", env=env)
        self.assertEqual(rebuilt.returncode, 0, rebuilt.stdout + rebuilt.stderr)
        self.assertIn("built", rebuilt.stdout)


if __name__ == "__main__":
    unittest.main()
