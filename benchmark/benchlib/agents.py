"""Agent-specific commands, output parsing and isolation.

Both agents receive the same task prompt, the same fresh git fixture and the
same timeout.  The differences handled here are only the mechanics each binary
requires: model-string syntax, output format, autonomy flag and the location
from which it reads skills/MCP configuration.
"""

from __future__ import annotations

import csv
import datetime
import json
import re
import pathlib
import shlex
import shutil
import tempfile
from typing import Any, Optional

from . import providers, util
from .config import AgentConfig, BenchmarkConfig

OGCODE_GLOBAL_CONFIG = pathlib.Path.home() / ".config" / "ogcode" / "config.json"

# Provider retry waits, as logged by each agent.  The backoff is the provider's
# time, not the agent's work, so the benchmark subtracts it from the measured
# duration (see benchlib/runner.py).  ogcode logs the scheduled wait as a Go
# duration in the ``delay=``/``backoff=`` fields of its retry lines (provider
# retries in internal/provider, agent-loop retries in internal/agent); the
# fixed messages below are what those lines carry, matched loosely so a
# reworded message still counts as long as it keeps the field.  opencode logs
# to stderr under --print-logs/--log-level INFO; its AI-SDK retry lines name
# the attempt and the status instead of a wait.
_OGCODE_RETRY_PATTERN = re.compile(
    r"retrying request|transient transport error, retrying|retrying stream chat"
)
_OGCODE_DELAY_PATTERN = re.compile(
    r"(?:delay|backoff)=(\"?)([0-9.]+(?:ns|us|µs|ms|s|m[0-9.]*s|h[0-9.]*m[0-9.]*s))"
)
_OGCODE_TIME_PATTERN = re.compile(r"\btime=([0-9T:.+\-]+)")
_OPENCODE_TIME_PATTERN = re.compile(r"\btimestamp=([0-9T:.+\-Z]+)")
# opencode (AI SDK) retries a failed attempt itself and logs no "retrying"
# line: it logs ``message="stream error"`` and then a fresh ``message=stream``
# for the same session once the wait is over.  The wait is that gap -- measured
# with the two lines' timestamps -- and the pair is also the retry count.
_OPENCODE_STREAM_ERROR = re.compile(r'level=ERROR .*message="stream error"')
_OPENCODE_STEP_END = re.compile(r'message="?loop\s.*\bstep=\d+')
_OPENCODE_STREAM_START = re.compile(r'message="?stream(?! error)\s')
_OPENCODE_SESSION = re.compile(r"session\.id=(\S+)")
_OPENCODE_SMALL = re.compile(r"\bsmall=(true|false)")
# Any other retry wording opencode may adopt, matched by the old loose shape so
# a future log line still registers as a retry (counted, unpriced).
_OPENCODE_RETRY_PATTERN = re.compile(
    r"(retry|Retry).{0,80}(attempt|status|429|5\d\d)"
)


def ogcode_isolation() -> dict[str, Any]:
    """Project config that hides every skill and MCP server from ogcode.

    The skill loader always picks up the machine's global skill roots, and the
    config loader merges the global ``mcp`` map by name, so a run inside a
    throwaway worktree still inherits both.  Shadowing them from the worktree
    closes it: ``permissions`` denies every skill name, and each globally
    configured server is restated as disabled.  Names must be read from the
    machine's config because ogcode has no "ignore global config" switch (a
    project only ever adds to it).

    The skill *tool* is removed separately, by ``OGCODE_SKILLS_ENABLED=off`` in
    the measured child's environment (:func:`runner.ogcode_child_env`): that
    switch stops the loader and the tool being wired at all, while this deny
    governs what any loader that is wired may list.  The pair means a run ships
    no skill machinery even if only one of the two paths is honoured.
    """
    try:
        global_cfg = json.loads(OGCODE_GLOBAL_CONFIG.read_text())
    except (OSError, ValueError):
        global_cfg = {}
    return {
        "skills": {"permissions": {"*": "deny"}},
        "mcp": {name: {"disabled": True} for name in (global_cfg.get("mcp") or {})},
    }


def write_ogcode_model_window(
    work: pathlib.Path, model_id: str, context_window: int
) -> pathlib.Path:
    """Declare an explicit context window in the worktree's ogcode.json.

    The measured ogcode child reads this project config from its work directory
    (the isolation block in :func:`ogcode_isolation` lives there too), and the
    ``models`` block is ogcode's own declaration surface: a positive
    ``contextWindow`` is authoritative, so the agent loop's compaction
    threshold sizes against it instead of the 128K unknown-window fallback
    when the catalogue and the endpoint's /v1/models listing are silent.
    Existing entries for other models, and the isolation keys, are preserved.
    """
    path = work / "ogcode.json"
    try:
        config: dict[str, Any] = json.loads(path.read_text())
        if not isinstance(config, dict):
            config = {}
    except (OSError, ValueError):
        config = {}
    models = config.get("models")
    if not isinstance(models, dict):
        models = {}
    entry = models.get(model_id)
    entry = dict(entry) if isinstance(entry, dict) else {}
    entry["contextWindow"] = int(context_window)
    models[model_id] = entry
    config["models"] = models
    path.write_text(json.dumps(config, indent=2) + "\n")
    return path


def opencode_isolation(
    provider: providers.ResolvedProvider,
    model_id: str,
    extra_args: Optional[list[str]] = None,
) -> tuple[dict[str, str], pathlib.Path]:
    """Create a throwaway opencode config directory.

    opencode reads its global config from ``$XDG_CONFIG_HOME/opencode``.  An
    empty config in a throwaway directory removes the user's MCP servers,
    plugins and skills from the run.  A custom endpoint additionally gets an
    explicit OpenAI-compatible provider block; the key is an environment
    interpolation, never a literal.
    """
    root = pathlib.Path(tempfile.mkdtemp(prefix="ogcode-benchmark-xdg-"))
    cfg_dir = root / "opencode"
    cfg_dir.mkdir(parents=True)
    config: dict[str, Any] = {
        "$schema": "https://opencode.ai/config.json",
        "mcp": {},
    }
    if provider.uses_custom_opencode:
        custom = providers.opencode_custom_config(provider, model_id, extra_args)
        config["provider"] = custom["provider"]
    elif provider.wire_proxy and provider.base_url:
        # Built-in Anthropic provider behind the recorder: keep the provider
        # definition and override only its endpoint, with the key still read
        # from the environment.  Unverified against a live opencode build (no
        # Anthropic key was available); the wire log proves the route.
        config["provider"] = {
            provider.opencode_provider: {
                "options": {
                    "baseURL": provider.base_url,
                    "apiKey": "{env:" + provider.api_key_env + "}",
                }
            }
        }
    (cfg_dir / "opencode.json").write_text(json.dumps(config, indent=2) + "\n")
    return {"XDG_CONFIG_HOME": str(root)}, root


# Appended to ogcode's user prompt only (see :func:`agent_prompt`).  The
# task text itself states only the failure and never where to look or how to
# solve it, for either agent.  ogcode is the only agent with a codebase map
# -- and the only one whose document index the harness stages -- so this
# instruction names a tool opencode does not have and must never reach it.
OGCODE_CODEBASE_MAP_DIRECTIVE = (
    "Explore this codebase with the codebase map before reading files, and "
    "keep exploring the map until it has pinpointed the relevant files: "
    "call `codebase_map` at the project root, then repeatedly call "
    "`codebase_map` with `subdir` set to each folder whose labels match "
    "the failures, descending subfolder by subfolder as needed until a "
    "map level lists the specific files behind the failing tests. Do not "
    "stop after the root call, and do not search or read the tree directly "
    "until that descent has pinpointed the relevant files. Using the "
    "codebase map this way is mandatory here."
)

# The same instruction for a task that describes a problem and names no test
# (``run.ogcode_directive: "symptom"``).  Only the two phrases that pointed at
# failing tests change; it says nothing about where the problem is or how far
# it spreads -- anything of that kind belongs in task.md, where both agents
# read it.
OGCODE_CODEBASE_MAP_DIRECTIVE_SYMPTOM = (
    "Explore this codebase with the codebase map before reading files, and "
    "keep exploring the map until it has pinpointed the relevant files: "
    "call `codebase_map` at the project root, then repeatedly call "
    "`codebase_map` with `subdir` set to each folder whose labels match "
    "the problem described above, descending subfolder by subfolder as "
    "needed until a map level lists the specific files behind it. Do not "
    "stop after the root call, and do not search or read the tree directly "
    "until that descent has pinpointed the relevant files. Using the "
    "codebase map this way is mandatory here."
)

# The whole map-first workflow, spelled out step by step
# (``run.ogcode_directive: "workflow"``).  ogcode's own system prompt already
# states this workflow; the 2026-12-19 Telegraf pilot showed the model not
# following it under the shorter wording above -- one ``codebase_map`` call at
# the root, at most one level below it, then the shell for everything else --
# so the index the comparison is about was barely used.  This wording names
# each step and the point where each ends.  Like the others it is about
# ogcode's tools only: it says nothing about where the problem is or how far
# it spreads, and it is the same text for every task.
OGCODE_WORKFLOW_DIRECTIVE = (
    "How to work here. These steps are mandatory, in this order:\n"
    "1. Locate with the codebase map, not with search. Call `codebase_map` at "
    "the project root, then call it again with `subdir` set to the folder "
    "whose labels match the problem described above, and keep descending one "
    "level at a time. Stopping at the root, or one level under it, is not "
    "enough: go down until the level you are looking at lists, one per line, "
    "the components or files the problem could be in.\n"
    "2. At that level read every line. Each line carries topic labels for one "
    "folder or file: use the labels, not a search, to shortlist the entries "
    "the problem could apply to. Then call `codebase_map` on each shortlisted "
    "folder, all in one block, so the map names their files.\n"
    "3. Until step 2 is done, do not locate or read code with `grep`, `glob`, "
    "`read` or the shell. After it you may search with the `grep` tool, but "
    "only inside the folders the map led you to.\n"
    "4. Before you read a file, call `file_map` on it (every file you expect "
    "to open, in one block), then read only the line ranges it gives, in one "
    "`read` call. Never print source through the shell (`cat`, `sed`, `head`, "
    "`grep`).\n"
    "5. Keep the shell for building, formatting and running tests."
)

OGCODE_DIRECTIVES = {
    "tests": OGCODE_CODEBASE_MAP_DIRECTIVE,
    "symptom": OGCODE_CODEBASE_MAP_DIRECTIVE_SYMPTOM,
    "workflow": OGCODE_WORKFLOW_DIRECTIVE,
}


def agent_prompt(agent: str, prompt: str, directive: str = "tests") -> str:
    """The user prompt one agent actually receives for a task.

    Both agents receive the same ``task.md`` text.  ogcode additionally gets
    the codebase-map directive -- :data:`OGCODE_CODEBASE_MAP_DIRECTIVE`, its
    ``"symptom"`` wording, or the step-by-step ``"workflow"`` one, as the
    config asks; opencode's prompt is the task text unchanged.
    """
    if agent == "ogcode":
        if directive not in OGCODE_DIRECTIVES:
            raise SystemExit(f"unknown ogcode directive {directive!r}")
        return prompt + "\n\n" + OGCODE_DIRECTIVES[directive]
    if agent == "opencode":
        return prompt
    raise SystemExit(f"unknown agent {agent!r}")


def agent_command(
    agent: str,
    config: BenchmarkConfig,
    provider: providers.ResolvedProvider,
    binaries: dict[str, str],
    prompt: str,
) -> list[str]:
    """Build the exact command line for one agent.

    The prompt is one argument, not interpolated into a shell string, so a task
    containing quotes or backticks cannot change the command.  Extra arguments
    from the config are inserted before the prompt so they cannot accidentally
    become part of the task text.  The prompt argument is the shared task
    text; ogcode's branch passes it through :func:`agent_prompt`, which
    appends the codebase-map directive only ogcode can act on.
    """
    if agent == "ogcode":
        return [
            binaries["ogcode"],
            "run",
            "--model",
            config.agent_model("ogcode"),
            "--output-format",
            "json",
            "--yes",
            *config.agents["ogcode"].extra_args,
            agent_prompt(agent, prompt, config.run.ogcode_directive),
        ]
    if agent == "opencode":
        return [
            binaries["opencode"],
            "run",
            "--model",
            config.agent_model("opencode"),
            "--format",
            "json",
            "--auto",
            "--print-logs",
            "--log-level",
            "INFO",
            *config.agents["opencode"].extra_args,
            prompt,
        ]
    raise SystemExit(f"unknown agent {agent!r}")


def command_preview(cmd: list[str]) -> str:
    """Shell-quoted command with the task prompt shortened for display."""
    if not cmd:
        return ""
    shown = list(cmd)
    shown[-1] = "<task prompt>"
    return shlex.join(shown)


def _is_result_doc(obj: Any) -> bool:
    """Whether ``obj`` has the shape of an ogcode result document.

    ``tokens`` alone is not enough: a tool's own output or a progress echo can
    carry a stray ``{"tokens": {...}}`` object.  A real result document also
    carries at least one of ``num_turns``, ``result`` or ``session_id``.
    """
    return isinstance(obj, dict) and "tokens" in obj and any(
        key in obj for key in ("num_turns", "result", "session_id")
    )


def parse_ogcode(stdout: str) -> Optional[dict[str, Any]]:
    """Find the JSON result document in ogcode's stdout.

    ``ogcode run --output-format json`` prints one document, but a warning or a
    tool's own output can share stdout, and a tool can emit a stray object
    that merely looks like a result.  Every strategy (whole stream, each line,
    then every ``{`` position) is scanned for documents of result shape, and
    the LAST valid document wins: the real result is printed last, after any
    tool output that shared the stream.
    """
    text = stdout.strip()
    found: list[dict[str, Any]] = []
    candidates = [text]
    if text:
        candidates.extend(text.splitlines())
    for candidate in candidates:
        candidate = candidate.strip()
        if not candidate.startswith("{"):
            continue
        try:
            obj = json.loads(candidate)
        except json.JSONDecodeError:
            continue
        if _is_result_doc(obj):
            found.append(obj)
    if found:
        return found[-1]
    decoder = json.JSONDecoder()
    start = text.find("{")
    while start != -1:
        try:
            obj, _ = decoder.raw_decode(text[start:])
        except json.JSONDecodeError:
            start = text.find("{", start + 1)
            continue
        if _is_result_doc(obj):
            found.append(obj)
        start = text.find("{", start + 1)
    return found[-1] if found else None


def _num(value: Any) -> float:
    """Coerce a provider-supplied number to float; non-numeric reads as 0."""
    try:
        return float(value)  # type: ignore[arg-type]
    except (TypeError, ValueError):
        return 0.0


def _step_message_id(event: dict[str, Any], payload: dict[str, Any]) -> Any:
    """The message id a step_finish belongs to, if the event carries one."""
    for source in (payload, event):
        for key in ("messageID", "messageId", "message_id", "id"):
            value = source.get(key)
            if value:
                return value
    return None


def parse_opencode(stdout: str) -> dict[str, Any]:
    """Aggregate opencode's newline-delimited JSON event stream.

    ``step_finish`` events are deduped by message id: a repeated event for a
    message already counted contributes neither its tokens/cost nor another
    turn.  Events without any message id keep the legacy count-every-event
    behaviour.  Token and cost fields are coerced through :func:`_num`, so
    numeric strings (``"123.0"``) aggregate instead of raising.
    """
    tokens = dict(util.ZERO_TOKENS)
    cost = 0.0
    steps = 0
    calls = 0
    seen_step_ids: set[Any] = set()
    texts: list[str] = []
    errors: list[str] = []
    for line in stdout.splitlines():
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        kind = event.get("type")
        payload = event.get("part") if isinstance(event.get("part"), dict) else event
        if kind == "step_finish":
            message_id = _step_message_id(event, payload)
            if message_id is not None:
                if message_id in seen_step_ids:
                    continue
                seen_step_ids.add(message_id)
            steps += 1
            step = payload.get("tokens") or {}
            cache = step.get("cache") or {}
            tokens["input"] += int(round(_num(step.get("input"))))
            tokens["output"] += int(round(_num(step.get("output"))))
            tokens["reasoning"] += int(round(_num(step.get("reasoning"))))
            tokens["cache_read"] += int(round(_num(cache.get("read"))))
            tokens["cache_write"] += int(round(_num(cache.get("write"))))
            tokens["total"] += int(round(_num(step.get("total"))))
            cost += _num(payload.get("cost"))
        elif kind == "tool_use":
            calls += 1
        elif kind == "text":
            text = (payload.get("text") or "").strip()
            if text:
                texts.append(text)
        elif kind == "error":
            errors.append(str(payload.get("error") or payload)[:500])
    tokens["total"] = tokens["total"] or tokens["input"] + tokens["output"]
    return {
        "tokens": tokens,
        "cost_reported_usd": cost,
        "turns": steps,
        "tool_calls": calls,
        "final_message": texts[-1] if texts else None,
        "errors": errors,
    }


def normalize_tokens(raw: dict[str, Any]) -> dict[str, int]:
    """Coerce provider-supplied token counts into the benchmark's schema.

    Values go through ``float`` then ``int(round())``, so ``"123.0"`` and
    ``12.7`` both land, and anything non-numeric (or missing/None) reads as
    0 -- this never raises on provider output.  ``utility`` and ``effective``
    counts pass through only when present in the raw document; they are not
    part of the always-present zero-token schema.
    """
    normalized = {
        "input": int(round(_num(raw.get("input")))),
        "output": int(round(_num(raw.get("output")))),
        "reasoning": int(round(_num(raw.get("reasoning")))),
        "cache_read": int(round(_num(raw.get("cache_read")))),
        "cache_write": int(round(_num(raw.get("cache_write")))),
        "total": int(round(_num(raw.get("total")))),
    }
    for key in ("utility", "effective"):
        if key in raw:
            normalized[key] = int(round(_num(raw.get(key))))
    return normalized


def ogcode_log_dir(
    out_dir: pathlib.Path,
    task: str,
    agent: str,
    rep: int,
    stamp: str,
) -> pathlib.Path:
    """Log root for one ogcode run (see :func:`run_log_dir`)."""
    return run_log_dir(out_dir, task, agent, rep, stamp)


def run_log_dir(
    out_dir: pathlib.Path,
    task: str,
    agent: str,
    rep: int,
    stamp: str,
) -> pathlib.Path:
    """Log root for one agent run, inside the results it belongs to.

    ogcode files every record under a per-project folder keyed by the worktree
    path, so the default root (``~/.ogcode/logs``) keeps one folder per run for
    a worktree that no longer exists.  Pointing the root at the results keeps a
    run's log beside its row, where it can be read later.  opencode's
    ``--print-logs`` stderr is written here too, so its retries are auditable.

    The path is resolved before the agent starts: a relative root would be
    resolved inside the worktree and deleted with it.
    """
    directory = (
        out_dir.resolve() / "logs" / f"{task}-{agent}-rep{rep}-{stamp}"
    ).resolve()
    directory.mkdir(parents=True, exist_ok=True)
    return directory


def read_provider_route(log_dir: Optional[pathlib.Path], provider: providers.ResolvedProvider) -> dict[str, Any]:
    """Read the first available ``run.log`` under a run's log directory."""
    if log_dir is None or not log_dir.exists():
        return {"ogcode_provider": None, "ogcode_url": None, "provider_route_ok": None}
    logs = sorted(log_dir.rglob("run.log"))
    if not logs:
        return {"ogcode_provider": None, "ogcode_url": None, "provider_route_ok": None}
    try:
        text = "\n".join(path.read_text(errors="replace") for path in logs)
    except OSError:
        return {"ogcode_provider": None, "ogcode_url": None, "provider_route_ok": None}
    return providers.provider_route_from_log(text, provider)


def read_tool_audit(
    dest: pathlib.Path,
    out_dir: pathlib.Path,
    task: str,
    agent: str,
    rep: int,
    stamp: str,
) -> dict[str, Any]:
    """Copy out the tool calls ogcode recorded for one run.

    Every call appends a row to ``<workdir>/.ogcode/tool_calls.csv`` as it
    finishes.  The file lives in the worktree, which is deleted after the run
    unless ``--keep``, so the rows are copied into ``<out>/toolcalls/`` first.
    The index build writes into the same file under its own agent name before
    the measured run starts, so only ``agent=build`` rows are counted; the copy
    keeps every row for inspection.
    """
    empty = {"count": 0, "failures": 0, "sequence": [], "csv": None}
    src = dest / ".ogcode" / "tool_calls.csv"
    try:
        with src.open(newline="") as fh:
            rows = list(csv.DictReader(fh))
    except (OSError, csv.Error):
        return empty
    directory = out_dir / "toolcalls"
    directory.mkdir(parents=True, exist_ok=True)
    target = directory / f"{task}-{agent}-rep{rep}-{stamp}.csv"
    shutil.copy2(src, target)
    run_rows = [r for r in rows if (r.get("agent") or "").strip() == "build"]
    return {
        "count": len(run_rows),
        "failures": sum(1 for r in run_rows if (r.get("status") or "").strip() != "completed"),
        "sequence": [r.get("tool") or "" for r in run_rows],
        "csv": util.relative_path(target, out_dir),
    }


def read_run_log_text(log_dir: Optional[pathlib.Path]) -> str:
    """Every ``run.log`` under a run's log directory, concatenated."""
    if log_dir is None or not log_dir.exists():
        return ""
    parts: list[str] = []
    for path in sorted(log_dir.rglob("run.log")):
        try:
            parts.append(path.read_text(errors="replace"))
        except OSError:
            continue
    return "\n".join(parts)


def provider_retry_from_ogcode_log(
    text: str, until_epoch: Optional[float] = None
) -> dict[str, Any]:
    """Provider backoff ogcode scheduled before its work ended, from its run log.

    ogcode logs every retry wait with the wait it is about to sleep:
    ``delay=`` from the provider retry loops (internal/provider) and
    ``backoff=`` from the agent loop's own retries (internal/agent).  Sum
    those waits on retry lines; the count is how many waits were summed.
    A retry line without a parseable wait still counts, with 0 seconds, so
    the row shows a retry happened rather than silently reading as clean.

    ``until_epoch`` bounds the sum to retries logged before the work-end
    marker.  A wait slept after the marker is not in the measured window
    already (the window ends there), so subtracting it would understate the
    work; those lines are counted separately instead.
    """
    total = 0.0
    count = 0
    after = 0
    for line in text.splitlines():
        if not _OGCODE_RETRY_PATTERN.search(line):
            continue
        stamp = _log_epoch(line, _OGCODE_TIME_PATTERN)
        if until_epoch is not None and stamp is not None and stamp > until_epoch:
            after += 1
            continue
        count += 1
        match = _OGCODE_DELAY_PATTERN.search(line)
        if match:
            parsed = util.parse_go_duration(match.group(2))
            if parsed is not None and parsed > 0:
                total += parsed
    return {
        "provider_retry_s": round(total, 3),
        "provider_retry_count": count,
        "provider_retry_after_work_count": after,
        "provider_retry_source": "ogcode_run_log",
    }


def _log_epoch(line: str, pattern: Any) -> Optional[float]:
    """A log line's timestamp as epoch seconds, or None when absent."""
    match = pattern.search(line)
    if not match:
        return None
    try:
        parsed = datetime.datetime.fromisoformat(match.group(1).replace("Z", "+00:00"))
    except ValueError:
        return None
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=datetime.timezone.utc)
    return parsed.timestamp()


def _opencode_call_key(line: str) -> str:
    """Which concurrent opencode call a log line belongs to.

    A session can have a title call and the agent's own call in flight, so the
    session id alone would pair one call's error with the other's retry; the
    ``small=`` flag separates them.
    """
    session = _OPENCODE_SESSION.search(line)
    small = _OPENCODE_SMALL.search(line)
    return f"{session.group(1) if session else '-'}|{small.group(1) if small else '-'}"


def provider_retry_from_opencode_log(
    text: str, until_epoch: Optional[float] = None
) -> dict[str, Any]:
    """Provider retry waits opencode slept, from its --print-logs stderr.

    opencode's AI SDK retries a failed attempt itself and never writes a
    "retrying in Ns" line.  What it does log is one ``message=stream`` line
    per attempt -- including each re-attempt -- and one ``message=loop ...
    step=N`` line when a step ends.  So a ``stream`` line for the same call
    (session id + ``small=`` flag) with no step boundary in between is a
    retry, and the gap between the two lines' timestamps is the wait slept
    (it honours the server's ``Retry-After``).  A title call and the agent's
    own call can be in flight together, which is why the key includes
    ``small=``.

    A retry that cannot be timed leaves the seconds unknown (None, never 0 --
    0 would claim nothing was excluded).  Retries logged after ``until_epoch``
    (the work-end marker) are counted separately: their wait is outside the
    measured window already.
    """
    seconds = 0.0
    count = 0
    after = 0
    timed = True
    last_attempt: dict[str, float] = {}
    for line in text.splitlines():
        stamp = _log_epoch(line, _OPENCODE_TIME_PATTERN)
        if _OPENCODE_STEP_END.search(line):
            # A step boundary: the next stream line for any call is a new
            # step, not a re-attempt of the last one.
            last_attempt.clear()
            continue
        if _OPENCODE_STREAM_START.search(line):
            key = _opencode_call_key(line)
            previous = last_attempt.get(key)
            last_attempt[key] = stamp if stamp is not None else -1.0
            if previous is None:
                continue
            in_window = until_epoch is None or stamp is None or stamp <= until_epoch
            if not in_window:
                after += 1
                continue
            count += 1
            if stamp is not None and previous >= 0:
                seconds += max(stamp - previous, 0.0)
            else:
                timed = False
            continue
        if _OPENCODE_RETRY_PATTERN.search(line):
            in_window = until_epoch is None or stamp is None or stamp <= until_epoch
            if not in_window:
                after += 1
                continue
            count += 1
            timed = False
    if not count:
        return {
            "provider_retry_s": 0.0,
            "provider_retry_count": 0,
            "provider_retry_after_work_count": after,
            "provider_retry_source": "none",
        }
    return {
        "provider_retry_s": round(seconds, 3) if timed else None,
        "provider_retry_count": count,
        "provider_retry_after_work_count": after,
        "provider_retry_source": (
            "opencode_stderr_stream_gap" if timed else "opencode_stderr_count_only"
        ),
    }


def work_end_seen(agent: str, stdout_so_far: str) -> bool:
    """Whether the agent's stdout shows its task work is finished.

    ogcode prints its result document last, after every drain, so the
    document's appearance marks the end of the work -- the process may still
    be exiting, but it is not working.  opencode streams NDJSON events; its
    last ``step_finish`` is the final model step, after which only teardown
    remains.  Both checks are deliberately cheap (the harness runs them per
    stdout line) and only ever stamp the FIRST time they match.
    """
    if agent == "ogcode":
        return _is_result_doc_json(stdout_so_far)
    if agent == "opencode":
        return '"type":"step_finish"' in stdout_so_far or '"type": "step_finish"' in stdout_so_far
    return False


def _is_result_doc_json(text: str) -> bool:
    """Whether stdout already contains a complete ogcode result document."""
    stripped = text.strip()
    if not stripped:
        return False
    for candidate in (stripped, *stripped.splitlines()):
        candidate = candidate.strip()
        if not candidate.startswith("{"):
            continue
        try:
            obj = json.loads(candidate)
        except json.JSONDecodeError:
            continue
        if _is_result_doc(obj):
            return True
    return False


def agent_config(config: BenchmarkConfig, agent: str) -> AgentConfig:
    """The parsed per-agent config, with a clear error for an unknown name."""
    if agent not in config.agents:
        raise SystemExit(f"unknown agent {agent!r}")
    return config.agents[agent]
