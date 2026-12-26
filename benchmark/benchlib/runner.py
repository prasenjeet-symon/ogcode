"""The measured run loop.

One row is one agent attempt at one task.  The sequence is deliberately rigid:

1. copy the fixture and commit it,
2. prove it fails its verifier,
3. for ogcode, restore the project index built once for this fixture,
4. run the agent under a wall-clock timeout,
5. restore the tests and run the verifier,
6. record tokens, dollars, diff, tool audit and provider route.

Steps 1-3 are setup and are excluded from the duration figure.  Step 4 is the
only thing the benchmark compares.  Steps 5-6 decide whether the answer was
right and leave evidence for a reviewer.

Within step 4, ``duration_s`` is the agent's WORK time, not its process wall
clock: it ends when the agent's own output shows the task work finished
(before any post-run draining at exit), and provider retry backoff -- time
the provider made the agent wait, not time the agent spent working -- is
subtracted for both agents.  The whole process wall clock is kept as
``process_time_s`` and every row carries its timing breakdown, so nothing is
hidden by the exclusion.
"""

from __future__ import annotations

import concurrent.futures
import json
import os
import pathlib
import platform
import shutil
import subprocess
import sys
import tempfile
import threading
from dataclasses import dataclass
from typing import Any, Optional

from . import agents, config, fixtures, indexcache, pricing, providers, sandbox, util, wireproxy

BENCHMARK_VERSION = (config.PACKAGE_ROOT / "VERSION").read_text().strip()


@dataclass(frozen=True)
class RunContext:
    """Everything a single run needs, resolved once before the loop.

    ``resume`` defaults to False so existing constructors (tests building a
    bare context) keep working; a real run passes ``--resume`` through.
    """

    config: config.BenchmarkConfig
    provider: providers.ResolvedProvider
    price: dict[str, float]
    price_source: str
    binaries: dict[str, str]
    out_dir: pathlib.Path
    provider_env: dict[str, str]
    verify_env: dict[str, str]
    keep: bool
    pristine_root: pathlib.Path
    index_cache: pathlib.Path
    index_rebuild: bool
    ogcode_version: str
    resume: bool = False


def compose_timing(
    process_time_s: float,
    work_end_s: Optional[float],
    retry_s: Optional[float],
    retry_count: int,
    retry_source: Optional[str],
    timed_out: bool,
    retry_after_work_count: int = 0,
) -> dict[str, Any]:
    """Split a run's wall clock into the measured figure and what was excluded.

    ``duration_s`` (what every comparison uses) is the agent's WORK time: from
    process start to the work-end marker when the agent's output carried one,
    else to process exit (a crash or a timeout still counts -- censoring a
    timeout would hide a failed run), minus provider retry backoff.

    Retry time is the provider making the agent wait, not the agent working.
    When the logged backoff is larger than the work window, the surplus fell
    after the marker and was never inside the window: it is reported, not
    double-subtracted.  An agent that retried without logging a wait keeps
    the time in ``duration_s`` and is flagged -- never silently credited with
    an exclusion that could not be measured.
    """
    process = float(process_time_s or 0.0)
    has_marker = isinstance(work_end_s, (int, float))
    work = float(work_end_s) if has_marker else process
    notes: list[str] = []
    excluded = 0.0
    if isinstance(retry_s, (int, float)) and retry_s > 0:
        excluded = min(float(retry_s), work)
        work = max(work - excluded, 0.0)
        notes.append(
            f"excluded {excluded:.1f}s provider retry backoff "
            f"({retry_count} waits, {retry_source})"
        )
        surplus = float(retry_s) - excluded
        if surplus > 0.05:
            notes.append(
                f"{surplus:.1f}s of retry backoff fell after work end, "
                "outside the measured window already"
            )
    elif retry_count:
        notes.append(
            f"provider retried {retry_count}x; backoff not logged by the "
            "agent, so it remains in duration_s"
        )
    if retry_after_work_count:
        notes.append(
            f"{retry_after_work_count} provider retry wait(s) logged after work "
            "end, outside the measured window"
        )
    if not has_marker and not timed_out:
        notes.append("no work-end marker in agent output; timed to process exit")
    return {
        "duration_s": round(work, 2),
        "work_time_s": round(work, 2),
        "process_time_s": round(process, 2),
        "post_work_s": round(max(process - work, 0.0), 2),
        "provider_retry_excluded_s": round(excluded, 2),
        "timing_notes": notes,
    }


def binary_version(binary: str, agent: str) -> str:
    """Best-effort version string for metadata; never fatal."""
    cmd = [binary, "version"] if agent == "ogcode" else [binary, "--version"]
    try:
        proc = subprocess.run(
            cmd,
            capture_output=True,
            text=True,
            timeout=20,
            env=providers.scrub_provider_env(),
        )
    except (OSError, subprocess.TimeoutExpired):
        return "unknown"
    text = (proc.stdout or proc.stderr).strip()
    return text.splitlines()[0] if text else "unknown"


def _index_specs(context: RunContext, tasks: list[str]) -> list[indexcache.Spec]:
    return [
        indexcache.Spec.of(
            task,
            config=context.config,
            provider=context.provider,
            ogcode_version=context.ogcode_version,
            cache_dir=context.index_cache,
        )
        for task in tasks
    ]


def _prepare_indexes(context: RunContext, tasks: list[str]) -> list[dict[str, Any]]:
    """Build every missing index once, before any measured attempt."""
    results = indexcache.prebuild(
        _index_specs(context, tasks), context, force=context.index_rebuild
    )
    print(f"index cache={context.index_cache}", flush=True)
    for result in results:
        print(
            f"index {result['task']:12s} {result['origin']:7s} "
            f"{result['pages']:6d} pages  {result['duration_s']:6.1f}s",
            flush=True,
        )
        if not result["ok"]:
            raise SystemExit(
                f"could not index {result['task']} ({result['pages']} pages): "
                f"{result['error']}\n"
                "an unindexed run is not the measurement"
            )
    return results


def _preflight(context: RunContext, tasks: list[str]) -> None:
    """Prove every fixture fails its verifier once, before spending on runs.

    ``bench_one`` re-checks per attempt as a backstop; doing it here fails
    fast before index builds and repeats the green-check per repetition.
    """
    for task in tasks:
        work = pathlib.Path(tempfile.mkdtemp(prefix=f"ogcode-benchmark-preflight-{task}-"))
        try:
            rev = fixtures.prepare(task, work)
            passed, output = fixtures.verify(
                task, work, rev, context.config.run.verify_timeout_s, context.verify_env
            )
            if passed:
                raise SystemExit(
                    f"preflight: fixture {task} passes before the agent runs, so it cannot measure anything.\n{output}"
                )
        finally:
            shutil.rmtree(work, ignore_errors=True)


def build_indexes(context: RunContext) -> int:
    """Preprocess: fill the cache for every selected task and exit."""
    tasks = config.task_names(context.config)
    missing = sorted(set(tasks) - set(fixtures.discover_all_tasks()))
    if missing:
        raise SystemExit(f"unknown task(s): {', '.join(missing)}")
    _prepare_indexes(context, tasks)
    print(f"\n{len(tasks)} index(es) ready; run the benchmark without rebuilding.")
    return 0


def ogcode_child_env(
    log_dir: pathlib.Path, extra: Optional[dict[str, str]] = None
) -> dict[str, str]:
    """Environment for one measured ogcode run: every pin the measurement needs.

    * ``OGCODE_LOG_DIR`` keeps the run log beside its row, not in the
      developer's global log directory.  The path must be absolute: relative
      paths are resolved inside the throwaway worktree and deleted with it.
    * ``OGCODE_AUTO_INDEX=off`` keeps the post-run refresh out of the measured
      window.  The index this run reads was restored before the clock starts;
      the refresh ogcode would otherwise drain at exit (its capped wait held
      the py-shop row open ~2 minutes of provider retries) is housekeeping
      after the work, not the work.  Only the post-turn refresh is disabled;
      indexcache's restore is a copy.
    * ``OGCODE_TURN_MEMORY``/``OGCODE_TURN_SUMMARY=off`` are inert today —
      ``ogcode run`` wires neither MemFiles/TurnMemory nor TurnSummary — and
      pin the property: a synthesis lands BEFORE the result document the
      harness stamps work-end on, so arming one later would put a scribe call
      inside duration_s.
    * ``OGCODE_SKILLS_ENABLED=off`` removes ogcode's own skill machinery from
      the measurement: no skill tool on the wire, no skill listing in the
      prompt, and no skill candidates in the intent matcher.  A benchmark
      scores the agent, not the four built-in skills that ship inside the
      binary (or whatever skills the machine happens to have).  The worktree's
      ogcode.json still denies every skill (agents.ogcode_isolation), which
      covers any path that loads a loader anyway.
    * ``OGCODE_INTENT_MATCHER=off`` keeps ``update_intent`` on the wire — the plan
     is part of what a benchmark scores — while spending none of the routing
     completion (provider task ``intent``) that a stated, described step would
     otherwise trigger inside ogcode. Measured rows count the agent's own wire
     calls, not a second model's utility call per plan revision; that completion
     lands on ogcode's side of the comparison and opencode has no equivalent.
     With no matcher behind the plan, the lazy tools (document readers,
     ``schedule``, ``create_note``) and the MCP glob stop being withheld for it,
     so they ride the first request rather than being unnameable.
     ``skill_mcp_tool_matcher`` stays registered: it is the agent's own call, and
     the prompt still teaches it as the way to ask now that nothing arrives on
     its own from a stated plan.
    * ``extra`` is the config's ``run.ogcode_env``: extra env the arm is
      measured under, e.g. ``OGCODE_READ_PRESSURE_THRESHOLD_TOKENS=20000``. It
      is merged UNDER the pins below — a config may add a switch but may not
      move the log directory or re-arm a writer the measurement excludes.
    """
    env = {
        "OGCODE_LOG_DIR": str(log_dir),
        "OGCODE_AUTO_INDEX": "off",
        "OGCODE_TURN_MEMORY": "off",
        "OGCODE_TURN_SUMMARY": "off",
        "OGCODE_SKILLS_ENABLED": "off",
        "OGCODE_INTENT_MATCHER": "off",
    }
    if extra:
        merged = dict(extra)
        merged.update(env)
        env = merged
    return env


def attempt_workdir(cfg: config.BenchmarkConfig, task: str, agent: str, rep: int) -> pathlib.Path:
    """Where one attempt's worktree lives, created empty.

    Default: a random temporary directory, as every recorded run before this
    option used.  With ``run.workdir`` every attempt runs at that one path,
    wiped first.  The path is part of what the agent sends: both agents print
    the working directory into their system prompt, so a random path changes
    the prompt's bytes on every attempt and the provider re-bills everything
    behind that line -- for ogcode, the rest of the system prompt and every
    tool schema, ~15K tokens on each first request (measured 2026-12-19).  A
    real project lives at one path, so one path is also the realistic case.
    It keeps a Go build cache valid across attempts as well, since compiled
    packages are keyed by their source directory.
    """
    if not cfg.run.workdir:
        return pathlib.Path(tempfile.mkdtemp(prefix=f"ogcode-benchmark-{task}-{agent}-{rep}-"))
    work = pathlib.Path(config.expand_home(cfg.run.workdir)).expanduser()
    if not work.is_absolute():
        raise SystemExit(f"run.workdir must be an absolute path (or start with {{home}}); got {cfg.run.workdir!r}")
    _reset_dir(work)
    return work


def verify_workdir(cfg: config.BenchmarkConfig) -> Optional[pathlib.Path]:
    """The rebuilt tree the verifier runs in: stable beside ``run.workdir``.

    ``None`` keeps the default random directory.  The stable one sits next to
    the attempt path, never inside it, so the agent's tree stays untouched.
    """
    if not cfg.run.workdir:
        return None
    work = pathlib.Path(config.expand_home(cfg.run.workdir)).expanduser()
    return work.with_name(work.name + ".verify")


def _reset_dir(path: pathlib.Path) -> None:
    """Empty ``path`` (read-only leftovers included) and recreate it."""
    if path.exists():
        # A Go module cache or an agent's own chmod can leave read-only
        # directories behind; rmtree alone stops at the first one.
        for root, dirs, _files in os.walk(path):
            for name in dirs:
                try:
                    os.chmod(os.path.join(root, name), 0o700)
                except OSError:
                    pass
        shutil.rmtree(path, ignore_errors=True)
    if path.exists():
        raise SystemExit(f"could not clear {path} for a new attempt")
    path.mkdir(parents=True)


def sandbox_hidden(
    cfg: config.BenchmarkConfig, out_dir: Optional[pathlib.Path] = None
) -> list[pathlib.Path]:
    """Directories an offline agent may not touch.

    The task sources (fixtures, reference trees, grading tests), the suite
    sources (their READMEs say what each task changed), whatever the config
    lists, and the results directory: it holds the patches and logs of earlier
    attempts, including ones that solved the same task.
    """
    hidden = [config.TASKS_DIR, config.SUITES_DIR]
    hidden.extend(
        pathlib.Path(config.expand_home(path)).expanduser() for path in cfg.run.hidden_paths
    )
    # The verifier's stable directory sits right beside the attempt's.  It is
    # removed after every verification, but a killed run can leave one behind
    # with the grading tests in it.
    rebuilt = verify_workdir(cfg)
    if rebuilt is not None:
        hidden.append(rebuilt)
    if out_dir is not None:
        hidden.append(out_dir)
    return hidden


def agent_env(cfg: config.BenchmarkConfig) -> dict[str, str]:
    """``run.agent_env`` with ``{home}`` resolved, for both agents."""
    return {key: config.expand_home(value) for key, value in cfg.run.agent_env.items()}


def bench_one(
    task: str,
    agent: str,
    rep: int,
    context: RunContext,
    stamp: str,
) -> dict[str, Any]:
    """Run one agent once on one task and return its result row."""
    cfg = context.config
    prompt = fixtures.task_prompt(task)
    started_at = util.iso_now()
    # Every run gets a log directory: it holds the wire log, which is the
    # benchmark's own token measurement, for both agents.
    log_dir = agents.run_log_dir(context.out_dir, task, agent, rep, stamp)
    recorder: Optional[wireproxy.WireProxy] = None
    client_provider = context.provider
    if cfg.run.wire_proxy:
        recorder = wireproxy.start(context.provider.base_url, log_dir / "wire.jsonl")
        if recorder is not None:
            # The agent dials the recorder; the recorder dials the provider.
            # Nothing else about the provider (id, key variable, model string)
            # changes, so the run still exercises the configured lane.
            client_provider = providers.via_proxy(
                context.provider, recorder.client_base_url
            )

    work = attempt_workdir(cfg, task, agent, rep)
    rebuilt = verify_workdir(cfg)
    row: dict[str, Any] = {
        "schema": 1,
        "started_at": started_at,
        "ts": None,
        "task": task,
        "agent": agent,
        "rep": rep,
        "config_name": cfg.name,
        "provider_kind": context.provider.kind,
        "model": cfg.model.id,
        "model_context_window": cfg.model.context_window,
        "agent_model": cfg.agent_model(agent),
        "pricing_source": context.price_source,
        "passed": False,
        "duration_s": 0.0,
        "process_time_s": None,
        "work_time_s": None,
        "post_work_s": None,
        "provider_retry_s": None,
        "provider_retry_count": 0,
        "provider_retry_after_work_count": 0,
        "provider_retry_source": "none",
        "timing_notes": [],
        "exit_code": None,
        "timed_out": False,
        "partial": False,
        "cost_estimated": False,
        "cost_estimation_notes": [],
        "tokens": dict(util.ZERO_TOKENS),
        "turns": 0,
        "cost_shared_usd": None,
        "cost_reported_usd": None,
        "tokens_wire": None,
        "cost_wire_usd": None,
        "wire": None,
        "wire_status": None,
        "wire_log": None,
        "diff": {"files": 0, "added": 0, "removed": 0, "paths": []},
        "final_message": None,
        "tool_calls": 0,
        "verify_output": "",
        "error": None,
        "index": None,
        "resources": None,
        "ogcode_provider": None,
        "ogcode_url": None,
        "provider_route_ok": None,
        "ogcode_env": dict(cfg.run.ogcode_env) if agent == "ogcode" else None,
        "sandbox": cfg.run.sandbox,
        "stable_workdir": bool(cfg.run.workdir),
    }
    isolation_dir: Optional[pathlib.Path] = None
    home_dir: Optional[pathlib.Path] = None
    try:
        rev = fixtures.prepare(task, work)
        if agent == "ogcode" and cfg.model.context_window is not None:
            agents.write_ogcode_model_window(
                work, cfg.agent_model("ogcode"), cfg.model.context_window
            )
        already_green, green_output = fixtures.verify(
            task, work, rev, cfg.run.verify_timeout_s, context.verify_env, rebuilt
        )
        if already_green:
            raise SystemExit(
                f"fixture {task} passes before the agent runs, so it cannot measure anything.\n"
                f"{green_output}"
            )

        if agent == "ogcode":
            assert log_dir is not None
            row["index"] = indexcache.acquire(task, work, context, log_dir)
            if not row["index"]["ok"]:
                raise SystemExit(
                    f"could not index {task} ({row['index']['pages']} pages): "
                    f"{row['index']['error']}\n"
                    "an unindexed run is not the measurement"
                )

        isolation: dict[str, str] = {}
        if agent == "opencode":
            isolation, isolation_dir = agents.opencode_isolation(
                client_provider, cfg.model.id, cfg.agents["opencode"].extra_args
            )

        cmd = agents.agent_command(
            agent, cfg, client_provider, context.binaries, prompt
        )
        run_env = dict(context.provider_env)
        run_env.update(providers.proxied_env(client_provider))
        if recorder is not None:
            # Keep the loopback recorder out of any machine-level egress proxy.
            no_proxy = run_env.get("NO_PROXY", "")
            run_env["NO_PROXY"] = ",".join(
                part
                for part in (no_proxy, "127.0.0.1", "localhost")
                if part
            )
        # Per-run isolated HOME: the child must not read the developer's
        # global config, credentials or caches.  Provider keys already
        # arrive via provider_env; opencode's isolation update below still
        # wins for XDG_CONFIG_HOME.
        home_dir = pathlib.Path(tempfile.mkdtemp(prefix="ogcode-benchmark-home-"))
        run_env["HOME"] = str(home_dir)
        run_env["XDG_CONFIG_HOME"] = str(home_dir / ".config")
        # The config's shared agent environment goes in before the pins, so it
        # can add a toolchain cache but cannot move HOME or re-arm what the
        # measurement switches off.
        for key, value in agent_env(cfg).items():
            if key not in ("HOME", "XDG_CONFIG_HOME"):
                run_env[key] = value
        if agent == "ogcode":
            assert log_dir is not None
            run_env.update(ogcode_child_env(log_dir, cfg.run.ogcode_env))
        run_env.update(isolation)
        if cfg.run.sandbox == "offline":
            # Everything the agent starts inherits the profile.  The recorder
            # is on loopback and runs outside it, so the provider stays
            # reachable through it and through nothing else.
            hidden = sandbox_hidden(cfg, context.out_dir)
            inside = [h for h in hidden if work.resolve().is_relative_to(h.resolve())]
            if inside:
                raise SystemExit(
                    f"the work directory {work} is inside {inside[0]}, which the "
                    "offline sandbox hides from the agent; move run.workdir or --out"
                )
            # ogcode writes its own log beside the row, inside the results.
            cmd = sandbox.wrap(cmd, hidden, [log_dir] if log_dir is not None else [])
        proc = util.run_cmd(
            cmd,
            work,
            cfg.run.timeout_s,
            run_env,
            sample_resources=True,
            work_end_predicate=lambda out, a=agent: agents.work_end_seen(a, out),
        )

        row["resources"] = proc.get("resources")

        # The provider key must never reach a row or a log file: opencode's
        # --print-logs stderr can echo request configuration.
        secret = run_env.get(context.provider.api_key_env)
        if secret:
            proc["stdout"] = proc["stdout"].replace(secret, "<redacted>")
            proc["stderr"] = proc["stderr"].replace(secret, "<redacted>")
        if agent == "opencode":
            # Keep opencode's log beside the row like ogcode's, so a retry the
            # harness counted (or could not price) can be read back later.
            opencode_logs = agents.run_log_dir(
                context.out_dir, task, agent, rep, stamp
            )
            (opencode_logs / "run.log").write_text(proc["stderr"])
            row["tool_log_dir"] = util.relative_path(opencode_logs, context.out_dir)

        row["exit_code"] = proc["code"]
        row["timed_out"] = proc["timed_out"]
        row["partial"] = bool(proc["timed_out"])
        row["diff"] = fixtures.diff_stats(work)
        if log_dir is not None and fixtures.save_patch(work, rev, log_dir / "agent.patch"):
            row["patch_file"] = util.relative_path(log_dir / "agent.patch", context.out_dir)
        passed, verify_output = fixtures.verify(
            task, work, rev, cfg.run.verify_timeout_s, context.verify_env, rebuilt
        )
        row["passed"] = passed
        row["verify_output"] = verify_output

        if agent == "ogcode":
            assert log_dir is not None
            audit = agents.read_tool_audit(
                work, context.out_dir, task, agent, rep, stamp
            )
            row["tool_calls"] = audit["count"]
            row["tool_failures"] = audit["failures"]
            row["tool_sequence"] = audit["sequence"]
            row["tool_audit"] = audit["csv"]
            row["tool_log_dir"] = util.relative_path(log_dir, context.out_dir)

            # The index is only worth measuring if the session could see it.
            # Checked against the folder ogcode itself recorded for the
            # session: until 2026-12-19 every restored index kept the paths
            # of the folder it was built in, and each run's codebase_map
            # answered "no indexed files" while the row said "restored".
            seen = indexcache.seen_by_session(work)
            if seen is not None:
                row["index"]["seen_pages"] = seen["pages"]
                row["index"]["session_dir"] = seen["session_dir"]
                if seen["pages"] == 0 and seen["rows"] > 0:
                    raise SystemExit(
                        f"{task}: ogcode worked in {seen['session_dir']} but none of the "
                        f"{seen['rows']} indexed pages are under it, so its codebase map was empty.\n"
                        "an unindexed run is not the measurement"
                    )

            parsed = agents.parse_ogcode(proc["stdout"])
            if parsed:
                row["tokens"] = agents.normalize_tokens(parsed.get("tokens") or {})
                row["turns"] = int(parsed.get("num_turns", 0) or 0)
                row["cost_reported_usd"] = parsed.get("cost_usd")
                row["finish"] = parsed.get("finish")
                row["final_message"] = parsed.get("result")
            else:
                row["error"] = "could not parse ogcode json output"
            row.update(agents.read_provider_route(log_dir, client_provider))
            row.update(
                agents.provider_retry_from_ogcode_log(
                    agents.read_run_log_text(log_dir),
                    until_epoch=proc.get("work_end_epoch"),
                )
            )
        else:
            parsed = agents.parse_opencode(proc["stdout"])
            row["tokens"] = agents.normalize_tokens(parsed["tokens"])
            row["turns"] = parsed["turns"]
            row["cost_reported_usd"] = round(parsed["cost_reported_usd"], 8)
            row["tool_calls"] = parsed["tool_calls"]
            row["final_message"] = parsed["final_message"]
            if parsed["errors"]:
                row["error"] = "; ".join(parsed["errors"])

        if agent == "opencode":
            row.update(
                agents.provider_retry_from_opencode_log(
                    proc["stderr"], until_epoch=proc.get("work_end_epoch")
                )
            )

        # The recorder is stopped here, not in ``finally``: the row is complete
        # (agent ran, verifier ran) and no further provider traffic is expected,
        # so this is the measurement window's end.
        if recorder is not None:
            row["wire"] = recorder.stop()
            recorder = None
            row["wire_log"] = util.relative_path(log_dir / "wire.jsonl", context.out_dir)
            if int(row["wire"].get("usage_requests") or 0) > 0:
                row["tokens_wire"] = dict(row["wire"]["tokens"])
                row["wire_status"] = "measured"
            else:
                row["wire_status"] = "no_usage"

        row.update(
            compose_timing(
                process_time_s=proc.get("process_time_s", proc["duration_s"]),
                work_end_s=proc.get("work_end_s"),
                retry_s=row.get("provider_retry_s"),
                retry_count=int(row.get("provider_retry_count") or 0),
                retry_source=row.get("provider_retry_source"),
                retry_after_work_count=int(
                    row.get("provider_retry_after_work_count") or 0
                ),
                timed_out=bool(proc["timed_out"]),
            )
        )

        if proc["timed_out"]:
            timeout_note = f"timed out after {cfg.run.timeout_s}s"
            row["error"] = f"{row['error']}; {timeout_note}" if row["error"] else timeout_note
        elif proc["code"] != 0 and not row["error"]:
            tail = (proc["stderr"] or proc["stdout"]).strip()[-500:]
            row["error"] = f"exit {proc['code']}: {tail}"

        row["cost_shared_usd"] = round(
            pricing.shared_cost(row["tokens"], context.price), 8
        )
        if row["tokens_wire"] is not None:
            # Central pricing applied to the proxy's count: the comparable
            # figure.  cost_shared_usd prices what the agent reported about
            # itself and is kept as a cross-check.
            row["cost_wire_usd"] = round(
                pricing.shared_cost(row["tokens_wire"], context.price), 8
            )
        # Flag (never silently estimate) when an absent cache rate priced
        # tokens this run actually used.
        estimated_notes = [
            f"{key} priced at fallback rate"
            for key in pricing.price_fallbacks(context.price)
            if int(row["tokens"].get(key, 0) or 0) > 0
        ]
        row["cost_estimated"] = bool(estimated_notes)
        row["cost_estimation_notes"] = estimated_notes
        row["ts"] = util.iso_now()
        if context.keep:
            row["workdir"] = str(work)
        return row
    finally:
        if recorder is not None:
            # A run that raised before the stop point still closes its proxy.
            try:
                recorder.stop()
            except Exception:  # noqa: BLE001 - shutdown must not mask the error
                pass
        if isolation_dir is not None:
            shutil.rmtree(isolation_dir, ignore_errors=True)
        if home_dir is not None:
            shutil.rmtree(home_dir, ignore_errors=True)
        if not context.keep:
            shutil.rmtree(work, ignore_errors=True)


def _metadata(
    context: RunContext,
    tasks: list[str],
    started_at: str,
    finished_at: Optional[str] = None,
    total_runs: Optional[int] = None,
    index_entries: Optional[list[dict[str, Any]]] = None,
) -> dict[str, Any]:
    """Build the auditable sidecar for a result directory (never a secret)."""
    cfg = context.config
    return {
        "schema": 1,
        "benchmark": {
            "name": "ogcode-benchmark",
            "version": BENCHMARK_VERSION,
            "config": cfg.name,
            "config_path": str(cfg.source),
        },
        "started_at": started_at,
        "finished_at": finished_at,
        "provider": {
            "kind": context.provider.kind,
            "display_name": context.provider.display_name,
            "base_url": context.provider.base_url,
            "api_key_env": context.provider.api_key_env,
            "ogcode_provider": context.provider.ogcode_provider,
            "opencode_provider": context.provider.opencode_provider,
            "opencode_custom_config": context.provider.uses_custom_opencode,
        },
        "pricing": {"source": context.price_source, "usd_per_million_tokens": context.price},
        "agents": {
            name: {
                "binary": context.binaries[name],
                "version": binary_version(context.binaries[name], name),
                "model": cfg.agent_model(name),
                "extra_args": list(cfg.agents[name].extra_args),
            }
            for name in cfg.run.agents
        },
        "tasks": [
            {"name": task, "fixture_sha256": fixtures.fixture_digest(task)}
            for task in tasks
        ],
        "sampling": {
            "reps": cfg.run.reps,
            "jobs": cfg.run.jobs,
            "timeout_s": cfg.run.timeout_s,
            "verify_timeout_s": cfg.run.verify_timeout_s,
            "index_timeout_s": cfg.run.index_timeout_s,
        },
        "host": {
            "platform": platform.platform(),
            "python": sys.version.split()[0],
        },
        "index": {
            "cache_dir": str(context.index_cache),
            "rebuild": context.index_rebuild,
            "entries": [
                {
                    "task": entry.get("task"),
                    "origin": entry.get("origin"),
                    "pages": entry.get("pages"),
                    "duration_s": round(float(entry.get("duration_s") or 0), 3),
                    "key": entry.get("key"),
                    # Token spend of building this entry (setup, excluded from
                    # measured rows but recorded so it is never invisible).
                    "build_tokens": entry.get("tokens") or entry.get("build_tokens"),
                    "build_cost_shared_usd": entry.get(
                        "cost_shared_usd", entry.get("build_cost_shared_usd")
                    ),
                }
                for entry in (index_entries or [])
            ],
        },
        "config": cfg.to_json(),
        "total_runs": total_runs,
    }


def measured_tokens(row: dict[str, Any]) -> dict[str, Any]:
    """The row's token counts: the wire measurement when the recorder ran.

    ``tokens`` is what the agent said about itself; ``tokens_wire`` is what the
    provider reported to the recorder.  Callers that quote a number use this
    helper, so a row measured through the proxy never reports the self-report.
    """
    wire = row.get("tokens_wire")
    return wire if isinstance(wire, dict) else (row.get("tokens") or {})


def measured_cost(row: dict[str, Any]) -> float:
    """The row's cost: central pricing applied to wire tokens when measured."""
    value = row.get("cost_wire_usd")
    if isinstance(value, (int, float)):
        return float(value)
    return float(row.get("cost_shared_usd") or 0.0)


def run(context: RunContext) -> list[dict[str, Any]]:
    """Execute every (task, agent, repetition) job and append raw rows."""
    cfg = context.config
    tasks = config.task_names(cfg)
    missing = sorted(set(tasks) - set(fixtures.discover_all_tasks()))
    if missing:
        raise SystemExit(f"unknown task(s): {', '.join(missing)}")

    if cfg.run.sandbox == "offline":
        # Proved here, before a single request is paid for: a profile that
        # silently stopped blocking would turn every row into a contaminated
        # one with nothing in the row to show it.
        failures = sandbox.self_test(sandbox_hidden(cfg, context.out_dir))
        if failures:
            raise SystemExit(
                "run.sandbox 'offline' is not holding on this machine:\n  - "
                + "\n  - ".join(failures)
            )
        print("sandbox: offline profile verified (loopback only, task sources unreadable)")

    context.out_dir.mkdir(parents=True, exist_ok=True)
    raw = context.out_dir / "raw.jsonl"
    if raw.exists() and raw.stat().st_size > 0 and not context.resume:
        raise SystemExit(
            f"{raw} already exists and is non-empty; rows would mix runs. "
            "Pick a fresh --out directory or pass --resume to append."
        )
    raw.touch(exist_ok=True)
    metadata_path = context.out_dir / "metadata.json"
    started_at = util.iso_now()
    util.write_json(metadata_path, _metadata(context, tasks, started_at))

    fixtures.snapshot_fixtures(tasks, context.pristine_root)
    _preflight(context, tasks)
    index_entries: list[dict[str, Any]] = []
    if "ogcode" in cfg.run.agents:
        index_entries = _prepare_indexes(context, tasks)
    util.write_json(
        metadata_path, _metadata(context, tasks, started_at, index_entries=index_entries)
    )
    print(
        f"benchmark={cfg.name} provider={context.provider.kind} "
        f"model={cfg.model.id} price={pricing.describe_price(context.price)}"
    )
    print(
        f"tasks={tasks} agents={cfg.run.agents} reps={cfg.run.reps} "
        f"jobs={cfg.run.jobs} out={context.out_dir}\n"
    )

    rows: list[dict[str, Any]] = []
    lock = threading.Lock()
    jobs = [
        (task, agent, rep)
        for task in tasks
        for agent in cfg.run.agents
        for rep in range(1, cfg.run.reps + 1)
    ]

    def run_job(job: tuple[str, str, int]) -> dict[str, Any]:
        task, agent, rep = job
        stamp = util.utc_stamp()
        row = bench_one(task, agent, rep, context, stamp)
        with lock:
            drift = fixtures.restore_fixtures([task], context.pristine_root)
            if drift:
                print(
                    f"  !! fixture drifted outside its worktree; restored {drift[0]}",
                    file=sys.stderr,
                    flush=True,
                )
            with raw.open("a") as fh:
                fh.write(json.dumps(row) + "\n")
            tokens = measured_tokens(row)
            print(
                f"{task:12s} {agent:9s} rep{rep}  "
                f"pass={str(row['passed']):5s} ${measured_cost(row):.5f}  "
                f"{row['duration_s']:6.1f}s  turns={row['turns']:2d}  "
                f"tools={row['tool_calls']:2d}  "
                f"reqs={(row.get('wire') or {}).get('usage_requests', 0):2d}  "
                f"tok in/out={tokens.get('input', 0)}/{tokens.get('output', 0)}"
                + (f"  !! {row['error']}" if row["error"] else ""),
                flush=True,
            )
        return row

    try:
        if cfg.run.jobs <= 1:
            for job in jobs:
                rows.append(run_job(job))
        else:
            # No ``with`` pool: exiting the context waits for running futures.
            # On SystemExit we cancel pending work and stop waiting so a
            # killed run exits promptly instead of hanging on stragglers.
            pool = concurrent.futures.ThreadPoolExecutor(max_workers=cfg.run.jobs)
            futures = [pool.submit(run_job, job) for job in jobs]
            try:
                for future in concurrent.futures.as_completed(futures):
                    rows.append(future.result())
            except SystemExit as exc:
                for other in futures:
                    other.cancel()
                pool.shutdown(wait=False, cancel_futures=True)
                print(f"!! {exc}", file=sys.stderr, flush=True)
                raise
            pool.shutdown(wait=True)
    finally:
        util.write_json(
            metadata_path,
            _metadata(
                context,
                tasks,
                started_at,
                util.iso_now(),
                len(rows),
                index_entries,
            ),
        )

    total = sum(measured_cost(row) for row in rows)
    solved = sum(1 for row in rows if row["passed"])
    print(
        f"\n{len(rows)} runs, {solved} solved, ${total:.4f} total. "
        f"Raw rows: {raw}"
    )
    print(f"Report: python3 {config.PACKAGE_ROOT / 'report.py'} --raw {raw}")
    return rows
