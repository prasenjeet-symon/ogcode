"""A reusable ogcode document index for benchmark fixtures.

Building the index is setup, not measurement: it is paid for outside the
agent's window and excluded from every reported figure.  It is also the same
work on every repetition of a task and on every campaign that uses the same
fixture, model, provider and binary, so the benchmark builds it once and
restores the result into each attempt's worktree.

Restoring is not a file copy.  ``doc_page_index.doc_path`` holds the absolute
path of the tree the index was built in, so the entry is keyed by fixture
content and its paths are rewritten to the attempt's worktree.  The database
is ogcode's whole project database — sessions, messages, usage and provider
credentials — so everything except the index itself is cleared before an entry
is stored.

A cached entry is only reused when the fixture digest, model, provider, base
URL and binary version all match, because the labels are model-generated: an
index built by one model is not a valid map for another.
"""

from __future__ import annotations

import hashlib
import json
import os
import pathlib
import shutil
import sqlite3
import tempfile
import time
from dataclasses import dataclass
from typing import Any, Optional

from . import fixtures, pricing, providers, util, wireproxy

SCHEMA = 3
DB_NAME = "ogcode.db"
META_NAME = "index.json"

# The only tables a cached entry keeps.  The cache is copied out of a
# project database that also held sessions, messages, usage and provider
# credentials, so everything not named here is dropped — allowlist, not
# blocklist, so a new table cannot leak run state into the cache by default.
INDEX_TABLES = frozenset(
    {
        "doc_page_index",
        "index_excludes",
        "index_exclude_seed",
        "goose_db_version",
    }
)
_USAGE_COLUMNS = ("input", "output", "reasoning", "cache_read", "cache_write")
_FTS_SHADOW_SUFFIXES = ("_data", "_idx", "_content", "_docsize", "_config")


def default_cache_dir() -> pathlib.Path:
    """Where entries live when the caller does not name a directory."""
    root = os.environ.get("XDG_CACHE_HOME")
    base = pathlib.Path(root).expanduser() if root else pathlib.Path.home() / ".cache"
    return (base / "ogcode-benchmark" / "indexes").resolve()


@dataclass(frozen=True)
class Spec:
    """Everything that decides whether one cached index may be reused."""

    task: str
    fixture_sha256: str
    model: str
    provider: str
    base_url: Optional[str]
    ogcode_version: str
    cache_dir: pathlib.Path
    #: The name the entry is filed under.  Empty means the task itself; a task
    #: with an ``index_group.txt`` shares one entry with every task of that
    #: group whose fixture content is identical (fixtures.index_group).
    group: str = ""

    @classmethod
    def of(
        cls,
        task: str,
        *,
        config: Any,
        provider: Any,
        ogcode_version: str,
        cache_dir: pathlib.Path,
    ) -> "Spec":
        return cls(
            task=task,
            fixture_sha256=fixtures.fixture_digest(task),
            model=config.agent_model("ogcode"),
            provider=provider.kind,
            base_url=provider.base_url,
            ogcode_version=ogcode_version,
            cache_dir=pathlib.Path(cache_dir).expanduser().resolve(),
            group=fixtures.index_group(task),
        )

    @property
    def label(self) -> str:
        """What the entry is keyed and named by: the group, else the task."""
        return self.group or self.task

    def identity(self) -> dict[str, Any]:
        """The key material, also written into the entry for inspection."""
        return {
            "schema": SCHEMA,
            "task": self.label,
            "fixture_sha256": self.fixture_sha256,
            "model": self.model,
            "provider": self.provider,
            "base_url": self.base_url,
            "ogcode_version": self.ogcode_version,
        }

    @property
    def key(self) -> str:
        blob = json.dumps(self.identity(), sort_keys=True, separators=(",", ":"))
        return hashlib.sha256(blob.encode()).hexdigest()

    @property
    def entry(self) -> pathlib.Path:
        return self.cache_dir / f"{self.label}-{self.key[:12]}"

    @property
    def db(self) -> pathlib.Path:
        return self.entry / DB_NAME

    @property
    def meta(self) -> pathlib.Path:
        return self.entry / META_NAME

    @property
    def logs(self) -> pathlib.Path:
        return self.entry / "logs"


def index_pages(db: pathlib.Path) -> int:
    """Number of pages in ogcode's document index, or zero if absent."""
    if not db.exists():
        return 0
    try:
        conn = sqlite3.connect(db)
        try:
            row = conn.execute("select count(*) from doc_page_index").fetchone()
        finally:
            conn.close()
    except sqlite3.Error:
        return 0
    return int(row[0]) if row else 0


def read_meta(spec: Spec) -> Optional[dict[str, Any]]:
    """The entry's identity and provenance, or None when it is unreadable."""
    try:
        return json.loads(spec.meta.read_text())
    except (OSError, ValueError):
        return None


def is_cached(spec: Spec) -> bool:
    """True when this entry exists, matches the key and still has pages."""
    meta = read_meta(spec)
    if not meta or meta.get("key") != spec.key or int(meta.get("pages") or 0) <= 0:
        return False
    return spec.db.is_file() and index_pages(spec.db) > 0


def _escape_like(value: str) -> str:
    return value.replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_")


def _table_exists(con: sqlite3.Connection, name: str) -> bool:
    row = con.execute(
        "select 1 from sqlite_master where type = 'table' and name = ?", (name,)
    ).fetchone()
    return row is not None


def _rewrite_tree(
    con: sqlite3.Connection,
    table: str,
    column: str,
    old_root: str,
    new_root: str,
) -> None:
    """Move one path column from the build root to the new worktree."""
    if not _table_exists(con, table):
        return
    con.execute(
        f"update {table} set {column} = ? where {column} = ?",
        (new_root, old_root),
    )
    prefix = old_root + "/"
    con.execute(
        f"update {table} set {column} = ? || substr({column}, ?) "
        f"where {column} like ? escape '\\'",
        (new_root + "/", len(prefix) + 1, _escape_like(prefix) + "%"),
    )


class RestoreMismatch(RuntimeError):
    """A cached index was copied in but none of its entries point at the worktree."""


def root_spellings(root: str) -> list[str]:
    """Every way one directory may have been written into an index.

    ogcode takes its project root from ``os.Getwd()``, and Go's ``Getwd``
    returns ``$PWD`` when that names the current directory -- the spelling the
    harness passed, symlinks and all.  A resolved path is a different string:
    on macOS a temporary directory is ``/var/folders/...`` as given and
    ``/private/var/folders/...`` resolved.  An index built under one spelling
    and searched for under the other matches nothing, so a restore has to try
    them all.
    """
    root = str(root or "").rstrip("/")
    if not root:
        return []
    found = [root]
    try:
        found.append(os.path.realpath(root))
    except OSError:
        pass
    for path in list(found):
        # The firmlinked system directories of macOS, for a root that no
        # longer exists and so cannot be resolved any more.
        if path.startswith("/private/"):
            found.append(path[len("/private"):])
        elif path.startswith(("/var/", "/tmp/", "/etc/")):
            found.append("/private" + path)
    seen: list[str] = []
    for path in found:
        if path and path not in seen:
            seen.append(path)
    return seen


def _recorded_roots(con: sqlite3.Connection) -> list[str]:
    """The project root(s) the index itself recorded when it was built."""
    roots: list[str] = []
    for table, column in (("index_exclude_seed", "directory"), ("index_excludes", "directory")):
        if not _table_exists(con, table):
            continue
        for (value,) in con.execute(f"select distinct {column} from {table}"):
            if value and str(value) not in roots:
                roots.append(str(value))
    return roots


def rewrite_root(con: sqlite3.Connection, old_root: str, new_root: str) -> None:
    """Point every stored path at the worktree the index is restored into."""
    old_root = str(old_root or "").rstrip("/")
    new_root = str(new_root or "").rstrip("/")
    if not old_root or not new_root or old_root == new_root:
        return
    for table, column in (
        ("doc_page_index", "doc_path"),
        ("index_excludes", "directory"),
        ("index_exclude_seed", "directory"),
    ):
        _rewrite_tree(con, table, column, old_root, new_root)


def _reset_run_state(con: sqlite3.Connection) -> None:
    """Drop every table that is not the index itself (allowlist scrub)."""
    rows = con.execute(
        "select name, sql from sqlite_master where type = 'table'"
    ).fetchall()

    def keep(name: str) -> bool:
        if name == "sqlite_sequence" or name in INDEX_TABLES:
            return True
        return any(
            name.startswith(kept + "_")
            and name[len(kept) :] in _FTS_SHADOW_SUFFIXES
            for kept in INDEX_TABLES
        )

    # Virtual (FTS5) tables first: dropping one removes its shadow tables
    # (``<name>_data`` etc.) with it, so dropping from a stale snapshot by
    # name would fail on the first shadow. Drop the rest afterwards.
    virtual = [
        name
        for name, sql in rows
        if not keep(name) and sql and "using" in sql.lower()
    ]
    rest = [
        name
        for name, sql in rows
        if not keep(name) and name not in virtual
    ]
    for table in virtual + rest:
        con.execute(f'drop table if exists "{table}"')
    con.commit()
    # Rewind goose to its pre-first-migration state (the version-0 row
    # only). The scrub dropped every non-index table but kept
    # goose_db_version at the latest version, so ogcode replayed no
    # migration on open and died creating its first session ("no such
    # table: session"). Replaying from version 0 recreates the run
    # tables. One migration is not replay-safe against the kept tables:
    # 049 does a bare ADD COLUMN mod_time on doc_page_index, which
    # already has the column. Drop that column from the kept copy and
    # let the replay re-add it with its default of 0; restore() stamps
    # a fresh mod_time on every row afterwards, so nothing is lost.
    if _table_exists(con, "goose_db_version"):
        con.execute("delete from goose_db_version where version_id > 0")
    if _table_exists(con, "doc_page_index"):
        cols = {row[1] for row in con.execute("pragma table_info(doc_page_index)")}
        if "mod_time" in cols:
            con.execute('alter table doc_page_index drop column "mod_time"')
    con.commit()
    try:
        con.execute("vacuum")
        con.commit()
    except sqlite3.Error:
        pass


def _start_recorder(
    context: Any, sink: pathlib.Path, env: dict[str, str]
) -> Optional[wireproxy.WireProxy]:
    """Route the build through the recording proxy, when the run uses one.

    Points ``env`` at the recorder and returns it; ``None`` (and an untouched
    ``env``) when the run measures without the proxy or names no endpoint.
    """
    run = getattr(getattr(context, "config", None), "run", None)
    provider = getattr(context, "provider", None)
    if not getattr(run, "wire_proxy", False) or provider is None:
        return None
    recorder = wireproxy.start(getattr(provider, "base_url", None), sink)
    if recorder is None:
        return None
    env.update(providers.proxied_env(providers.via_proxy(provider, recorder.client_base_url)))
    env["NO_PROXY"] = ",".join(
        part for part in (env.get("NO_PROXY", ""), "127.0.0.1", "localhost") if part
    )
    return recorder


def _build_spend(db: pathlib.Path, price: Optional[dict[str, float]]) -> tuple[dict[str, int], Optional[float]]:
    """Token totals and shared-table cost of the build, from its usage ledger."""
    tokens = {name: 0 for name in _USAGE_COLUMNS}
    if db.is_file():
        try:
            con = sqlite3.connect(f"file:{db}?mode=ro", uri=True)
            try:
                cols = {
                    row[1]
                    for row in con.execute("pragma table_info(usage_event)")
                }
                present = [name for name in _USAGE_COLUMNS if name in cols]
                if present:
                    row = con.execute(
                        "select " + ", ".join(f"coalesce(sum({name}), 0)" for name in present) + " from usage_event"
                    ).fetchone()
                    for index, name in enumerate(present):
                        tokens[name] = int(row[index] or 0) if row else 0
            finally:
                con.close()
        except sqlite3.Error:
            pass
    cost = pricing.shared_cost(tokens, price) if price else None
    return tokens, cost


def _copy_db(source: pathlib.Path, dest: pathlib.Path) -> None:
    """Copy a SQLite database without leaving a WAL behind."""
    dest.parent.mkdir(parents=True, exist_ok=True)
    for suffix in ("-wal", "-shm"):
        stale = pathlib.Path(str(dest) + suffix)
        if stale.exists():
            stale.unlink()
    if dest.exists():
        dest.unlink()
    src = sqlite3.connect(str(source))
    try:
        dst = sqlite3.connect(str(dest))
        try:
            src.backup(dst)
            dst.execute("pragma journal_mode=delete")
            dst.commit()
        finally:
            dst.close()
    finally:
        src.close()


def _write_logs(directory: Optional[pathlib.Path], stdout: str, stderr: str) -> None:
    if directory is None:
        return
    directory.mkdir(parents=True, exist_ok=True)
    (directory / "index.stdout.log").write_text(stdout)
    (directory / "index.stderr.log").write_text(stderr)


def _copy_logs(source: pathlib.Path, dest: Optional[pathlib.Path]) -> None:
    if dest is None or dest.resolve() == source.resolve():
        return
    dest.mkdir(parents=True, exist_ok=True)
    for name in ("index.stdout.log", "index.stderr.log"):
        incoming = source / name
        if incoming.is_file():
            shutil.copy2(incoming, dest / name)


def _store(
    spec: Spec,
    source_db: pathlib.Path,
    source_root: pathlib.Path,
    pages: int,
    build_s: float,
    tokens: Optional[dict[str, Any]] = None,
    cost_shared_usd: Optional[float] = None,
) -> None:
    """Keep a scrubbed copy of the index in the cache entry."""
    spec.entry.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=f".{DB_NAME}.", dir=str(spec.entry))
    os.close(fd)
    tmp = pathlib.Path(tmp_name)
    try:
        _copy_db(source_db, tmp)
        con = sqlite3.connect(str(tmp))
        try:
            _reset_run_state(con)
            con.execute("pragma journal_mode=delete")
            con.commit()
        finally:
            con.close()
        os.replace(tmp, spec.db)
    finally:
        if tmp.exists():
            tmp.unlink()
    meta = spec.identity()
    meta.update(
        {
            "key": spec.key,
            "pages": pages,
            # As the build's child saw it ($PWD), plus every other spelling.
            "source_root": str(source_root),
            "source_roots": root_spellings(str(source_root)),
            "built_at": util.iso_now(),
            "build_s": round(build_s, 3),
            "build_tokens": tokens,
            "build_cost_shared_usd": cost_shared_usd,
        }
    )
    util.write_json(spec.meta, meta)


def build(
    spec: Spec,
    context: Any,
    log_dir: Optional[pathlib.Path] = None,
) -> dict[str, Any]:
    """Build one entry from a scratch copy of the fixture."""
    work = pathlib.Path(
        tempfile.mkdtemp(prefix=f"ogcode-benchmark-index-{spec.task}-")
    )
    home = pathlib.Path(tempfile.mkdtemp(prefix="ogcode-benchmark-index-home-"))
    try:
        fixtures.prepare(spec.task, work)
        cmd = [
            context.binaries["ogcode"],
            "index",
            "--model",
            context.config.agent_model("ogcode"),
        ]
        env = dict(context.provider_env)
        spec.logs.mkdir(parents=True, exist_ok=True)
        env["OGCODE_LOG_DIR"] = str(spec.logs)
        # Its own HOME, like an attempt's: the build must resolve the provider
        # from the environment the harness prepared, not from the developer's
        # stored settings, and its token spend must not land in the developer's
        # usage ledger (ogcode keeps that under HOME).
        env["HOME"] = str(home)
        env["XDG_CONFIG_HOME"] = str(home / ".config")
        # The build's spend is measured the way an attempt's is: on the wire.
        # ogcode keeps its usage ledger outside the project database, so the
        # copy made here never holds it and reading it back always gave zero.
        recorder = _start_recorder(context, spec.logs / "wire.jsonl", env)
        wire: Optional[dict[str, Any]] = None
        try:
            proc = util.run_cmd(
                cmd, work, context.config.run.index_timeout_s, env, sample_resources=True
            )
        finally:
            if recorder is not None:
                wire = recorder.stop()
        _write_logs(spec.logs, proc["stdout"], proc["stderr"])
        _copy_logs(spec.logs, log_dir)

        pages = index_pages(work / ".ogcode" / DB_NAME)
        output = (proc["stderr"] or proc["stdout"]).strip()
        if proc["code"] != 0 or pages <= 0:
            return {
                "ok": False,
                "origin": "built",
                "pages": pages,
                "duration_s": proc["duration_s"],
                "resources": proc.get("resources"),
                "error": output[-800:] or "index produced no pages",
                "key": spec.key,
            }
        price = getattr(context, "price", None) or None
        if wire is not None and int(wire.get("usage_requests") or 0) > 0:
            tokens = {name: int(wire["tokens"].get(name) or 0) for name in _USAGE_COLUMNS}
            cost = pricing.shared_cost(tokens, price) if price else None
        else:
            tokens, cost = _build_spend(work / ".ogcode" / DB_NAME, price)
        _store(
            spec,
            work / ".ogcode" / DB_NAME,
            work,
            pages,
            proc["duration_s"],
            tokens=tokens,
            cost_shared_usd=cost,
        )
        return {
            "ok": True,
            "origin": "built",
            "pages": pages,
            "duration_s": proc["duration_s"],
            "resources": proc.get("resources"),
            "tokens": tokens,
            "cost_shared_usd": cost,
            "error": None,
            "key": spec.key,
        }
    finally:
        shutil.rmtree(work, ignore_errors=True)
        shutil.rmtree(home, ignore_errors=True)


def prebuild(
    specs: list[Spec],
    context: Any,
    force: bool = False,
) -> list[dict[str, Any]]:
    """Build every missing entry once, before any attempt starts."""
    results: list[dict[str, Any]] = []
    # Tasks of one index group share an entry.  A forced rebuild must build it
    # once, not once per task: after the first, the entry is fresh.
    rebuilt: set[str] = set()
    for spec in specs:
        if (not force or spec.key in rebuilt) and is_cached(spec):
            meta = read_meta(spec) or {}
            results.append(
                {
                    "ok": True,
                    "origin": "cached",
                    "pages": int(meta.get("pages") or 0),
                    "duration_s": 0.0,
                    "tokens": meta.get("build_tokens"),
                    "cost_shared_usd": meta.get("build_cost_shared_usd"),
                    "error": None,
                    "key": spec.key,
                    "task": spec.task,
                }
            )
            continue
        result = build(spec, context)
        rebuilt.add(spec.key)
        result["task"] = spec.task
        results.append(result)
    return results


def restore(spec: Spec, work: pathlib.Path) -> Optional[dict[str, Any]]:
    """Copy a cached entry into ``work`` and repoint its paths.

    ``pages`` in the result counts the entries that point into ``work`` after
    the rewrite -- what ogcode will find there -- not the rows in the table.
    An entry with rows of which none lands in ``work`` raises
    :class:`RestoreMismatch`: until 2026-12-19 that case passed silently
    (the build root was recorded resolved, ogcode had stored it unresolved,
    nothing was rewritten) and every attempt ran with an index its
    ``codebase_map`` could not see.
    """
    meta = read_meta(spec)
    if not meta or not spec.db.is_file():
        return None
    target = pathlib.Path(work) / ".ogcode" / DB_NAME
    # The spelling the agent's process will see: util.run_cmd hands the
    # worktree to the child as cwd and as $PWD exactly as written here.
    new_root = str(pathlib.Path(work)).rstrip("/")
    try:
        _copy_db(spec.db, target)
        con = sqlite3.connect(str(target))
        try:
            old_roots: list[str] = []
            for candidate in (
                list(meta.get("source_roots") or [])
                + root_spellings(str(meta.get("source_root") or ""))
                + _recorded_roots(con)
            ):
                if candidate and candidate != new_root and candidate not in old_roots:
                    old_roots.append(candidate)
            for old_root in sorted(old_roots, key=len, reverse=True):
                rewrite_root(con, old_root, new_root)
            _reset_run_state(con)
            # The scrub drops mod_time so migration 049 can re-add it
            # when ogcode replays the rewound goose history on open.
            # Do NOT re-add it here: with goose still at version 0 the
            # replay would die at 049 on a duplicate column. Stamp it
            # only if a future scrub ever leaves the column in place.
            cols = {
                row[1]
                for row in con.execute("pragma table_info(doc_page_index)")
            }
            if "mod_time" in cols:
                con.execute(
                    "update doc_page_index set mod_time = ?",
                    (int(time.time() * 1000),),
                )
            con.commit()
            row = con.execute("select count(*) from doc_page_index").fetchone()
            rows = int(row[0]) if row else 0
            row = con.execute(
                "select count(*) from doc_page_index where doc_path like ? escape '\\'",
                (_escape_like(new_root + "/") + "%",),
            ).fetchone()
            pages = int(row[0]) if row else 0
        finally:
            con.close()
    except sqlite3.Error:
        target.unlink(missing_ok=True)
        return None
    if rows > 0 and pages == 0:
        target.unlink(missing_ok=True)
        raise RestoreMismatch(
            f"index entry {spec.entry.name} holds {rows} pages, none of them under {new_root}: "
            "its stored paths could not be moved to this worktree"
        )
    return {"pages": pages, "rows": rows, "entry": spec.entry}


def seen_by_session(work: pathlib.Path) -> Optional[dict[str, Any]]:
    """After a run: how much of the index sat under the folder ogcode worked in.

    The folder is read from the session ogcode itself recorded, so this does
    not depend on the harness guessing how ogcode spells its project root --
    the guess :func:`restore` has to make before the run.  ``pages`` of 0 means
    the run's ``codebase_map`` had nothing to show.  ``None`` when the
    database or its session cannot be read (nothing can be said).
    """
    db = pathlib.Path(work) / ".ogcode" / DB_NAME
    if not db.is_file():
        return None
    try:
        con = sqlite3.connect(str(db), timeout=5)
        try:
            if not _table_exists(con, "session") or not _table_exists(con, "doc_page_index"):
                return None
            dirs = [
                str(row[0]).rstrip("/")
                for row in con.execute("select distinct directory from session")
                if row[0]
            ]
            if not dirs:
                return None
            total = int(con.execute("select count(*) from doc_page_index").fetchone()[0])
            best = {"session_dir": dirs[0], "pages": 0, "rows": total}
            for directory in dirs:
                row = con.execute(
                    "select count(*) from doc_page_index where doc_path like ? escape '\\'",
                    (_escape_like(directory + "/") + "%",),
                ).fetchone()
                pages = int(row[0]) if row else 0
                if pages >= best["pages"]:
                    best = {"session_dir": directory, "pages": pages, "rows": total}
            return best
        finally:
            con.close()
    except (sqlite3.Error, TypeError, ValueError):
        return None


def acquire(
    task: str,
    work: pathlib.Path,
    context: Any,
    log_dir: Optional[pathlib.Path],
) -> dict[str, Any]:
    """Restore the task's index into ``work``, building it only on a miss."""
    spec = Spec.of(
        task,
        config=context.config,
        provider=context.provider,
        ogcode_version=context.ogcode_version,
        cache_dir=context.index_cache,
    )
    started = time.monotonic()
    try:
        restored = restore(spec, work)
    except RestoreMismatch as exc:
        # Not a miss: the entry is there and paid for.  Building it again
        # would spend the same money and fail the same way.
        return {
            "ok": False,
            "origin": "restored",
            "pages": 0,
            "duration_s": time.monotonic() - started,
            "error": str(exc),
            "key": spec.key,
        }
    if restored is not None and restored["pages"] > 0:
        _write_logs(
            log_dir,
            f"index: restored {restored['pages']} pages from {spec.entry}\n",
            "",
        )
        meta = read_meta(spec) or {}
        return {
            "ok": True,
            "origin": "restored",
            "pages": restored["pages"],
            "duration_s": time.monotonic() - started,
            "tokens": meta.get("build_tokens"),
            "cost_shared_usd": meta.get("build_cost_shared_usd"),
            "error": None,
            "key": spec.key,
        }

    built = build(spec, context, log_dir)
    if not built["ok"]:
        return built
    try:
        restored = restore(spec, work)
    except RestoreMismatch:
        restored = None
    if restored is None or restored["pages"] <= 0:
        return {
            "ok": False,
            "origin": "built",
            "pages": 0,
            "duration_s": time.monotonic() - started,
            "error": "index was built but could not be restored into the worktree",
            "key": spec.key,
        }
    return {
        "ok": True,
        "origin": "built",
        "pages": restored["pages"],
        "duration_s": time.monotonic() - started,
        "resources": built.get("resources"),
        "tokens": built.get("tokens"),
        "cost_shared_usd": built.get("cost_shared_usd"),
        "error": None,
        "key": spec.key,
    }
