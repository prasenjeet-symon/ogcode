"""Harbor adapter that runs ogcode as a coding agent (e.g. on Terminal-Bench).

Sibling of `pier_ogcode.py`. Pier is a Harbor fork, and the two interfaces have
diverged in three places, which is why this is a separate file rather than a
shared base:

  * install -- Pier takes a declarative ``install_spec() -> AgentInstallSpec``;
    Harbor takes an imperative ``async def install(environment)``.
  * network -- Pier adds per-agent ``network_allowlist()``; Harbor has no such
    hook. Terminal-Bench tasks set ``allow_internet = true``, so nothing to
    declare.
  * metrics -- Harbor's AgentContext has no ``n_agent_steps``, so the turn
    count goes in ``metadata``.

Harbor resolves custom agents by import path, so this file only needs to be on
PYTHONPATH:

    harbor dataset download terminal-bench/terminal-bench-2-1
    PYTHONPATH=bench harbor run -p terminal-bench-2-1 \
      --agent-import-path harbor_ogcode:OgCode \
      --model ollama/glm-5.3-flash:cloud --force-build

``--force-build`` matters on arm64: every task pins a prebuilt amd64 image in
task.toml, but the Dockerfiles all build from multi-arch bases, so rebuilding
locally yields a native environment instead of an emulated one.
"""

from __future__ import annotations

import hashlib
import json
import os
import shlex
import sqlite3
import sys
import tempfile
import time
from pathlib import Path
from typing import Any
from urllib.parse import urlparse, urlunparse

from harbor.agents.installed.base import BaseInstalledAgent, CliFlag
from harbor.environments.base import BaseEnvironment
from harbor.models.agent.context import AgentContext

_BENCH_DIR = str(Path(__file__).resolve().parent)
if _BENCH_DIR not in sys.path:
    sys.path.insert(0, _BENCH_DIR)

from harbor_wire import (  # noqa: E402
    container_base_url,
    start_trial_proxy,
    stop_trial_proxy,
    wire_enabled,
)

DEFAULT_VERSION = "0.67.0"

RELEASE_URL = (
    "https://github.com/prasenjeet-symon/ogcode/releases/download"
    "/v{version}/ogcode_{version}_linux_${{arch}}.tar.gz"
)

# ogcode has exactly four provider slots. Anything reached through a gateway
# (Gemini, DeepSeek, Groq, ...) goes through the openai slot with
# OPENAI_BASE_URL pointed at it.
_PROVIDER_SLOTS: dict[str, list[str]] = {
    "anthropic": ["ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL"],
    "openai": ["OPENAI_API_KEY", "OPENAI_BASE_URL"],
    "openrouter": ["OPENROUTER_API_KEY"],
    "ollama": ["OLLAMA_API_KEY", "OLLAMA_BASE_URL"],
}

# Docker resolves "localhost" to the container itself, so a base URL naming a
# loopback address reaches nothing once the agent is sandboxed.
_CONTAINER_HOST_GATEWAY = "host.docker.internal"
_LOOPBACK_HOSTS = {"localhost", "127.0.0.1", "0.0.0.0", "::1"}

# ogcode's own default endpoints when the base-URL env var is unset; the wire
# proxy needs the real upstream to forward to.
_DEFAULT_BASE_URLS: dict[str, str] = {
    "openai": "https://api.openai.com/v1",
    "anthropic": "https://api.anthropic.com/v1",
    "ollama": "http://localhost:11434/v1",
}


def _reachable_from_container(url: str) -> str:
    """Point a loopback base URL at the host gateway; leave others alone."""
    parsed = urlparse(url)
    if (parsed.hostname or "").lower() not in _LOOPBACK_HOSTS:
        return url
    netloc = _CONTAINER_HOST_GATEWAY
    if parsed.port:
        netloc = f"{netloc}:{parsed.port}"
    return urlunparse(parsed._replace(netloc=netloc))


_INDEX_CACHE_ENV = "OGCODE_HARBOR_INDEX_CACHE"
_INDEX_DB = ".ogcode/ogcode.db"
_REMOTE_INDEX_TMP = "/tmp/harbor-ogcode-index.db"
# Same allowlist as benchmark/benchlib/indexcache: only the index tables are
# kept in a cached copy, never the container's usage/session tables.
_INDEX_TABLES = frozenset({
    "doc_page_index",
    "index_excludes",
    "index_exclude_seed",
    "goose_db_version",
})
_FTS_SHADOW_SUFFIXES = ("_data", "_idx", "_content", "_docsize", "_config")


def _index_cache_dir() -> Path:
    """Host dir holding one index entry per repo tree, model and version."""
    raw = os.environ.get(_INDEX_CACHE_ENV, "").strip()
    if raw:
        return Path(raw).expanduser().resolve()
    root = os.environ.get("XDG_CACHE_HOME")
    base = Path(root).expanduser() if root else Path.home() / ".cache"
    return (base / "ogcode-harbor" / "indexes").resolve()


def _index_pages(db: Path) -> int:
    """Number of pages in a project index database, or zero if absent."""
    try:
        con = sqlite3.connect(f"file:{db}?mode=ro", uri=True)
        try:
            row = con.execute("select count(*) from doc_page_index").fetchone()
        finally:
            con.close()
    except sqlite3.Error:
        return 0
    return int(row[0]) if row else 0


def _scrub_index_db(source: Path, dest: Path) -> int:
    """Copy a container index DB to ``dest`` keeping only the index tables.

    The container's project DB also holds usage and session tables; a cached
    copy lives on the host outside any sandbox, so everything else is dropped.
    Goose is rewound to version 0 so ogcode replays its migrations and
    recreates the run tables on open, exactly as benchlib/indexcache does.
    """
    dest.parent.mkdir(parents=True, exist_ok=True)
    for suffix in ("-wal", "-shm"):
        Path(str(dest) + suffix).unlink(missing_ok=True)
    dest.unlink(missing_ok=True)
    src = sqlite3.connect(str(source))
    try:
        dst = sqlite3.connect(str(dest))
        try:
            src.backup(dst)

            def keep(name: str) -> bool:
                if name == "sqlite_sequence" or name in _INDEX_TABLES:
                    return True
                return any(
                    name.startswith(kept + "_")
                    and name[len(kept):] in _FTS_SHADOW_SUFFIXES
                    for kept in _INDEX_TABLES
                )

            rows = dst.execute(
                "select name, sql from sqlite_master where type = 'table'"
            ).fetchall()
            virtual = [n for n, sql in rows
                       if not keep(n) and sql and "using" in sql.lower()]
            rest = [n for n, sql in rows
                    if not keep(n) and n not in virtual]
            for name in virtual + rest:
                dst.execute(f'drop table if exists "{name}"')
            if dst.execute(
                "select 1 from sqlite_master where type = 'table' "
                "and name = 'goose_db_version'"
            ).fetchone():
                dst.execute("delete from goose_db_version where version_id > 0")
            cols = {row[1] for row in dst.execute(
                "pragma table_info(doc_page_index)")}
            if "mod_time" in cols:
                dst.execute('alter table doc_page_index drop column "mod_time"')
            dst.execute("pragma journal_mode=delete")
            dst.commit()
            try:
                dst.execute("vacuum")
                dst.commit()
            except sqlite3.Error:
                pass
        finally:
            dst.close()
    finally:
        src.close()
    return _index_pages(dest)


class OgCode(BaseInstalledAgent):
    """Runs `ogcode run` once per task and reads back its JSON summary."""

    SUPPORTS_ATIF: bool = False

    _OUTPUT_FILENAME = "ogcode.json"
    _LOG_DIR = "/logs/agent"
    _WORKDIR = "/app"
    _INDEX_LOG = "/logs/agent/index.log"

    # Same headless posture as the benchmark rig's ogcode child
    # (benchlib/runner.py:ogcode_child_env / agents.py:ogcode_isolation): no
    # skill machinery, no intent-matcher routing completion, no post-run
    # auto-index, no memory writers inside the timed window.
    _PINNED_ENV = {
        "OGCODE_SKILLS_ENABLED": "off",
        "OGCODE_INTENT_MATCHER": "off",
        "OGCODE_AUTO_INDEX": "off",
        "OGCODE_TURN_MEMORY": "off",
        "OGCODE_TURN_SUMMARY": "off",
        # Same default headless posture as the recorded ollama-quant-policy
        # sample: Shazam off, compact_context offered. A headless session has
        # Shazam=false, so this is the on state; pinning it keeps a host or
        # shell OGCODE_COMPACT_CONTEXT=off veto from ever reaching the arm.
        "OGCODE_COMPACT_CONTEXT": "on",
    }

    CLI_FLAGS = [
        CliFlag("max_turns", cli="--max-turns", type="int", default=250),
        CliFlag("agent", cli="--agent", type="enum",
                choices=["build", "plan"], default="build"),
        CliFlag("effort", cli="--effort", type="str", default="medium"),
    ]

    def __init__(self, *args, version: str | None = None,
                 binary_url: str | None = None, **kwargs):
        super().__init__(*args, version=version or DEFAULT_VERSION, **kwargs)
        # Points the installer at a tarball other than the published release --
        # a branch build, or a rebuild of a release whose binary does not run on
        # the task image.
        self._binary_url = binary_url

    @staticmethod
    def name() -> str:
        return "ogcode"

    def get_version_command(self) -> str | None:
        return "ogcode version"

    def parse_version(self, stdout: str) -> str:
        # First line is "ogcode <version> (linux/arm64)".
        first = stdout.strip().splitlines()[0] if stdout.strip() else ""
        parts = first.split()
        return parts[1] if len(parts) >= 2 else stdout.strip()

    # ---------------------------------------------------------------- install

    async def install(self, environment: BaseEnvironment) -> None:
        await self.ensure_system_dependencies(environment, ("curl",))
        url = _reachable_from_container(
            self._binary_url or RELEASE_URL.format(version=self._version)
        )
        # Root because the binary lands in /usr/local/bin, on PATH for every
        # user the task might run commands as. Arch is detected so the same
        # adapter works on amd64 images and on natively-built arm64 ones.
        await self.exec_as_root(
            environment,
            command=(
                "set -eu; "
                'arch="$(uname -m)"; '
                'case "$arch" in '
                "x86_64|amd64) arch=x86_64 ;; "
                "aarch64|arm64) arch=arm64 ;; "
                '*) echo "ogcode: unsupported arch $arch" >&2; exit 1 ;; '
                "esac; "
                'tmp="$(mktemp -d)"; '
                f'curl -fsSL "{url}" -o "$tmp/ogcode.tar.gz"; '
                'tar -xzf "$tmp/ogcode.tar.gz" -C "$tmp"; '
                'install -m 0755 "$tmp/ogcode" /usr/local/bin/ogcode; '
                'rm -rf "$tmp"; '
                "ogcode version"
            ),
        )

    def _container_env(self) -> dict[str, str]:
        """Env for every ogcode process in the container: pinned + provider keys."""
        keys = self._provider_slot()
        env: dict[str, str] = dict(self._PINNED_ENV)
        for key in keys:
            if value := self._get_env(key):
                env[key] = (_reachable_from_container(value)
                            if key.endswith("_BASE_URL") else value)
        return env

    async def configure(self, environment: BaseEnvironment) -> None:
        """Build the ogcode project index before the timed agent run.

        Same role as benchmark/benchlib/indexcache: the timed `ogcode run`
        reads an index that already exists, and OGCODE_AUTO_INDEX=off only
        keeps the post-turn refresh out of the window. Without this the one-run
        headless agent has no index at all (auto-index is post-turn), so
        codebase_map has nothing to serve. Indexing is a setup step: it runs in
        the setup phase, outside Harbor's agent_execution timing, and its spend
        is excluded from the run cost (harbor_cost.py prices the agent run only).

        The built index is cached on the host under ``$OGCODE_HARBOR_INDEX_CACHE``
        (default ~/.cache/ogcode-harbor/indexes), keyed by the /app tree's
        content digest + model + ogcode version. A later trial on the same
        repository (rerun, retry, another attempt) restores that index instead
        of paying to build it again.

        OGCODE_HARBOR_PREINDEX=off skips the build (e.g. --install-only prep).
        """
        switch = (self._get_env("OGCODE_HARBOR_PREINDEX") or "").strip().lower()
        if switch in ("0", "false", "no", "off"):
            return
        if not self.model_name or "/" not in self.model_name:
            raise ValueError(
                "Model name must be 'provider/model', e.g. anthropic/claude-opus-4-8"
            )
        provider, bare_model = self.model_name.split("/", 1)

        fingerprint = await self._repo_fingerprint(environment)
        key = (self._index_cache_key(fingerprint, provider, bare_model)
               if fingerprint else None)
        cached = self._cached_index(key) if key else None
        if cached is not None:
            db, pages = cached
            try:
                await environment.upload_file(db, _REMOTE_INDEX_TMP)
                await self.exec_as_root(
                    environment,
                    command=(
                        f"mkdir -p {self._WORKDIR}/.ogcode && "
                        f"mv {_REMOTE_INDEX_TMP} {self._WORKDIR}/{_INDEX_DB} && "
                        f"chown $(stat -c '%u:%g' {self._WORKDIR}) "
                        f"{self._WORKDIR}/.ogcode {self._WORKDIR}/{_INDEX_DB}"
                    ),
                )
            except Exception:
                self.logger.warning(
                    "ogcode index cache: restore failed, building instead",
                    exc_info=True,
                )
            else:
                await self.exec_as_agent(
                    environment,
                    command=(
                        f"mkdir -p {self._LOG_DIR} && "
                        f"echo 'index: restored {pages} pages from host cache "
                        f"(setup step, not priced)' > {self._INDEX_LOG}"
                    ),
                )
                return
        await self.exec_as_agent(
            environment,
            command=(
                f"mkdir -p {self._LOG_DIR}; rc=0; cd {self._WORKDIR} && "
                f"ogcode index --model {shlex.quote(bare_model)} "
                f"</dev/null >{self._INDEX_LOG} 2>&1 || rc=$?; exit $rc"
            ),
            env=self._container_env(),
        )
        if key:
            await self._store_index(
                environment, key, fingerprint, provider, bare_model,
            )

    async def _repo_fingerprint(
        self, environment: BaseEnvironment,
    ) -> str | None:
        """Digest of the /app tree (paths + contents, ignoring .ogcode).

        None when the digest cannot be computed; the caller then builds the
        index without consulting the cache.
        """
        command = (
            f"cd {self._WORKDIR} && "
            "h=$(find . -path ./.ogcode -prune -o -type f -exec sha256sum {} + "
            "2>/dev/null | LC_ALL=C sort -k 2 | sha256sum | cut -d' ' -f1); "
            '[ -n "$h" ] && echo "$h"'
        )
        try:
            result = await self.exec_as_agent(environment, command=command)
        except Exception:
            return None
        value = (result.stdout or "").strip()
        if len(value) != 64 or any(c not in "0123456789abcdef" for c in value):
            return None
        return value

    def _index_cache_key(
        self, fingerprint: str, provider: str, bare_model: str,
    ) -> str:
        identity = {
            "schema": 1,
            "fingerprint": fingerprint,
            "model": bare_model,
            "provider": provider,
            "ogcode_version": self._version,
        }
        blob = json.dumps(identity, sort_keys=True, separators=(",", ":"))
        return hashlib.sha256(blob.encode()).hexdigest()

    def _cached_index(self, key: str) -> tuple[Path, int] | None:
        entry = _index_cache_dir() / key[:16]
        db, meta_path = entry / "ogcode.db", entry / "meta.json"
        try:
            meta = json.loads(meta_path.read_text())
        except (OSError, json.JSONDecodeError):
            return None
        pages = int(meta.get("pages") or 0)
        if meta.get("key") != key or pages <= 0 or not db.is_file():
            return None
        if _index_pages(db) <= 0:
            return None
        return db, pages

    async def _store_index(
        self, environment: BaseEnvironment, key: str, fingerprint: str,
        provider: str, bare_model: str,
    ) -> None:
        """Keep a scrubbed copy of the freshly built index on the host."""
        entry = _index_cache_dir() / key[:16]
        incoming: Path | None = None
        scrub: Path | None = None
        try:
            entry.mkdir(parents=True, exist_ok=True)
            fd, incoming_name = tempfile.mkstemp(
                prefix=".incoming.", dir=str(entry),
            )
            os.close(fd)
            incoming = Path(incoming_name)
            await environment.download_file(
                f"{self._WORKDIR}/{_INDEX_DB}", incoming,
            )
            fd, scrub_name = tempfile.mkstemp(prefix=".scrub.", dir=str(entry))
            os.close(fd)
            scrub = Path(scrub_name)
            pages = _scrub_index_db(incoming, scrub)
            if pages <= 0:
                return
            os.replace(scrub, entry / "ogcode.db")
            scrub = None
            meta_tmp = entry / f".meta.{os.getpid()}.json"
            meta_tmp.write_text(json.dumps({
                "schema": 1,
                "key": key,
                "fingerprint": fingerprint,
                "model": bare_model,
                "provider": provider,
                "ogcode_version": self._version,
                "pages": pages,
                "built_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            }, indent=2, sort_keys=True))
            os.replace(meta_tmp, entry / "meta.json")
        except Exception:
            self.logger.warning(
                "ogcode index cache: could not store %s", entry, exc_info=True,
            )
        finally:
            for leftover in (incoming, scrub):
                if leftover is not None:
                    leftover.unlink(missing_ok=True)

    # -------------------------------------------------------------------- run

    def _provider_slot(self) -> list[str]:
        if not self.model_name or "/" not in self.model_name:
            raise ValueError(
                "Model name must be 'provider/model', e.g. anthropic/claude-opus-4-8"
            )
        provider, _ = self.model_name.split("/", 1)
        keys = _PROVIDER_SLOTS.get(provider)
        if keys is None:
            raise ValueError(
                f"ogcode has no '{provider}' provider slot. Its slots are "
                f"{', '.join(sorted(_PROVIDER_SLOTS))}. Reach anything else "
                "through the openai slot by setting OPENAI_BASE_URL to the "
                "gateway and naming the model as openai/<model>."
            )
        return keys

    def _wire_base_url_key(self) -> tuple[str | None, str | None]:
        """(env var ogcode reads its base URL from, real upstream).

        Only provider slots with a ``*_BASE_URL`` env var can be pointed at the
        proxy (openrouter has none); the upstream is the host-side value as
        configured, not the container-rewritten one.
        """
        provider, _ = self.model_name.split("/", 1)
        keys = _PROVIDER_SLOTS.get(provider, [])
        base_key = next((k for k in keys if k.endswith("_BASE_URL")), None)
        if base_key is None:
            return None, None
        upstream = self._get_env(base_key) or _DEFAULT_BASE_URLS.get(provider)
        return base_key, upstream

    async def run(self, instruction: str, environment: BaseEnvironment,
                  context: AgentContext) -> None:
        _, bare_model = self.model_name.split("/", 1)
        env = self._container_env()

        # ogcode merges an ogcode.json found in the working directory or any
        # parent. Writing an explicit one keeps the run hermetic: every skill
        # name is denied (the wildcard deny is the config half of the pair that
        # OGCODE_SKILLS_ENABLED=off closes on the tool side), and a sealed
        # sandbox would make a synchronous MCP connect a stall rather than an
        # error.
        isolation = shlex.quote(json.dumps(
            {"mcp": {}, "skills": {"permissions": {"*": "deny"}}},
        ))
        await self.exec_as_agent(
            environment,
            command=(f"mkdir -p {self._LOG_DIR} && "
                     f"echo {isolation} > {self._WORKDIR}/ogcode.json"),
            env=env,
        )

        # Wire-proxy meter: started here, after configure()'s index build, so
        # only the timed agent run is recorded. The container dials the proxy
        # through host.docker.internal; the proxy forwards to the real upstream.
        proxy = None
        base_key, upstream = self._wire_base_url_key()
        if base_key is None:
            if wire_enabled():
                self.logger.warning(
                    "wire proxy: provider %s has no base-URL env var; running direct",
                    self.model_name.split("/", 1)[0],
                )
        else:
            proxy = start_trial_proxy(self.logs_dir, upstream, self.logger)
            if proxy is not None:
                env[base_key] = container_base_url(proxy)

        out = f"{self._LOG_DIR}/{self._OUTPUT_FILENAME}"
        try:
            await self.exec_as_agent(
                environment,
                # stdin is /dev/null on purpose: `ogcode run` appends piped stdin to
                # the prompt, and an open-but-empty pipe would block it forever.
                # stderr stays off stdout so the JSON document parses. --yes is the
                # legacy ungated headless permission mode: the task needs it to run
                # arbitrary shell commands inside the sandbox.
                command=(
                    f"cd {self._WORKDIR} && "
                    f"ogcode run --yes --output-format json --model {shlex.quote(bare_model)} "
                    f"{self.build_cli_flags()} -- {shlex.quote(self.render_instruction(instruction))} "
                    f"</dev/null >{out} 2>{self._LOG_DIR}/ogcode.stderr.log"
                ),
                env=env,
            )
        finally:
            stop_trial_proxy(proxy, self.logs_dir)

    # ------------------------------------------------------------ post-mortem

    def populate_context_post_run(self, context: AgentContext) -> None:
        path = self.logs_dir / self._OUTPUT_FILENAME
        if not path.exists():
            return
        try:
            raw = path.read_text()
        except OSError:
            self.logger.exception("Failed to read ogcode run summary at %s", path)
            return
        # ogcode releases before the stderr-logging fix print one slog line to
        # stdout ahead of the JSON, so skip to the opening brace rather than
        # lose every metric on an older binary.
        start = raw.find("{")
        if start == -1:
            self.logger.warning("No JSON document in ogcode summary at %s", path)
            return
        try:
            summary: dict[str, Any] = json.loads(raw[start:])
        except json.JSONDecodeError:
            self.logger.exception("Malformed ogcode run summary at %s", path)
            return

        tokens = summary.get("tokens") or {}
        cache_read = tokens.get("cache_read", 0) or 0
        cache_write = tokens.get("cache_write", 0) or 0

        # n_input_tokens is documented as including cache, so fold both counters
        # in; n_cache_tokens reports the read side, the half that displaces
        # fresh input.
        context.n_input_tokens = (tokens.get("input", 0) or 0) + cache_read + cache_write
        context.n_cache_tokens = cache_read
        context.n_output_tokens = tokens.get("output", 0) or 0
        # None rather than 0.0 when ogcode could not price the model -- a fake
        # zero would drag any aggregate cost figure down.
        context.cost_usd = summary.get("cost_usd")
        # Harbor's AgentContext has no n_agent_steps field, unlike Pier's.
        context.metadata = {
            "num_turns": summary.get("num_turns"),
            "finish": summary.get("finish"),
            "session_id": summary.get("session_id"),
            "model": summary.get("model"),
            "reasoning_tokens": tokens.get("reasoning", 0) or 0,
        }
