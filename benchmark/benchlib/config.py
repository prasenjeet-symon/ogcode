"""Load, validate and normalise benchmark JSON configuration.

A configuration is intentionally explicit rather than a pile of environment
variables.  The same file records which provider, model, price table and task
set produced a result, which is what makes a published number auditable months
later.

Presets live in ``configs/`` and are selected by name::

    --config ollama-cloud
    --config configs/my-endpoint.json

All keys are validated here so an unknown field is a startup error rather than
a silent no-op halfway through a paid run.
"""

from __future__ import annotations

import os
import pathlib
import re
from dataclasses import dataclass, field
from typing import Any, Optional

from . import util

PACKAGE_ROOT = pathlib.Path(__file__).resolve().parent.parent
CONFIGS_DIR = PACKAGE_ROOT / "configs"
TASKS_DIR = PACKAGE_ROOT / "tasks"
SUITES_DIR = PACKAGE_ROOT / "suites"
DEFAULT_PRICING = PACKAGE_ROOT / "pricing.json"

# These names are also used by the opencode provider map.  Adding a provider is
# a small, deliberate change: add a preset in providers.py and a sample config.
PROVIDER_KINDS = ("ollama-cloud", "openrouter", "anthropic", "openai", "custom")
AGENT_NAMES = ("ogcode", "opencode")
_ENV_NAME = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*$")
_PROVIDER_ID = re.compile(r"^[A-Za-z0-9_.-]+$")


@dataclass
class ProviderConfig:
    """Where a model is served and which environment variable holds its key."""

    kind: str
    base_url: Optional[str] = None
    api_key_env: Optional[str] = None
    name: Optional[str] = None
    opencode_provider: Optional[str] = None


@dataclass
class ModelConfig:
    """The canonical model id, optional pricing, and optional context window."""

    id: str
    pricing: Optional[dict[str, float]] = None
    #: Explicit context window in tokens, written into the ogcode child's
    #: project config (ogcode.json "models") so its compaction threshold and
    #: context meter size against the declared window even when the endpoint's
    #: /v1/models listing omits it (or the model is absent from the catalogue).
    context_window: Optional[int] = None


@dataclass
class AgentConfig:
    """Per-agent model override and extra CLI arguments (before the prompt)."""

    model: Optional[str] = None
    extra_args: list[str] = field(default_factory=list)


@dataclass
class RunConfig:
    """Sampling and process controls that do not change what is being measured."""

    reps: int = 5
    tasks: list[str] = field(default_factory=list)  # empty = every task
    agents: list[str] = field(default_factory=lambda: list(AGENT_NAMES))
    jobs: int = 1
    timeout_s: int = 600
    verify_timeout_s: int = 300
    index_timeout_s: int = 900
    output_dir: str = "results"
    #: Record every provider request through a local reverse proxy and quote
    #: that measurement instead of the agents' self-reported token counts.
    wire_proxy: bool = True
    #: Extra environment for the measured ogcode child only. An arm's env knob
    #: belongs here (e.g. ``OGCODE_READ_PRESSURE_THRESHOLD_TOKENS``) so the arm
    #: is auditable from its config and row, not from the launching shell.
    #: Additive: the harness's own pins always win, because they are the
    #: measurement.
    ogcode_env: dict[str, str] = field(default_factory=dict)
    #: What the measured agent process may reach.  ``"host"`` (the default) is
    #: the developer's machine as it is.  ``"offline"`` runs each agent under an
    #: OS sandbox (:mod:`benchlib.sandbox`): no outbound network except
    #: loopback -- the wire proxy is how the provider is reached, so it needs
    #: ``wire_proxy`` -- and no read access to the task sources (fixtures,
    #: reference trees, grading tests) or to ``hidden_paths``.  A fixture cut
    #: from a public repository needs this: with the network up, an agent can
    #: fetch the upstream file and copy the fix.
    sandbox: str = "host"
    #: Extra directories an ``"offline"`` agent may not read (``{home}`` is the
    #: developer's home).  For a pristine checkout the fixture was cut from.
    hidden_paths: list[str] = field(default_factory=list)
    #: Run every attempt at this one path instead of a random temporary
    #: directory (``{home}`` is the developer's home).  Both agents print the
    #: working directory into their system prompt, so a random path makes the
    #: first request of every attempt a provider-cache miss for the rest of the
    #: prompt; a real project lives at one path.  Needs ``jobs`` = 1.
    workdir: str = ""
    #: Extra environment for BOTH measured agents (``{home}`` is the
    #: developer's home), e.g. a prepared offline toolchain cache.  Merged
    #: under every harness pin, like ``ogcode_env``.
    agent_env: dict[str, str] = field(default_factory=dict)
    #: Which wording of ogcode's codebase-map directive the task text gets:
    #: ``"tests"`` for a prompt that names a failing command, ``"symptom"``
    #: for one that describes a problem and names no test.
    ogcode_directive: str = "tests"


SANDBOX_MODES = ("host", "offline")
OGCODE_DIRECTIVES = ("tests", "symptom", "workflow")


@dataclass
class BenchmarkConfig:
    """A complete, validated benchmark definition."""

    name: str
    provider: ProviderConfig
    model: ModelConfig
    agents: dict[str, AgentConfig]
    run: RunConfig
    source: pathlib.Path
    description: str = ""

    def agent_model(self, agent: str) -> str:
        """Return the model string passed to one agent.

        An explicit ``agents.<name>.model`` always wins, because some providers
        use different ids for the same weights.  Otherwise ogcode receives the
        raw model id and opencode receives ``provider/model``, which is its
        required format.
        """
        from . import providers

        configured = self.agents[agent].model
        if configured:
            return configured
        resolved = providers.resolve_provider(self.provider)
        if agent == "ogcode":
            return self.model.id
        return providers.opencode_model_string(resolved, self.model.id)

    def to_json(self) -> dict[str, Any]:
        """A serialisable form for ``metadata.json`` (never includes secrets).

        An empty task list means "every task"; it is written back as ``"all"``
        so the payload round-trips through the loader, which rejects ``[]``.
        """
        return {
            "name": self.name,
            "description": self.description,
            "source": str(self.source),
            "provider": {
                "kind": self.provider.kind,
                "base_url": self.provider.base_url,
                "api_key_env": self.provider.api_key_env,
                "name": self.provider.name,
                "opencode_provider": self.provider.opencode_provider,
            },
            "model": {
                "id": self.model.id,
                "pricing": self.model.pricing,
                "context_window": self.model.context_window,
            },
            "agents": {
                name: {"model": cfg.model, "extra_args": list(cfg.extra_args)}
                for name, cfg in self.agents.items()
            },
            "run": {
                "reps": self.run.reps,
                "tasks": list(self.run.tasks) or "all",
                "agents": list(self.run.agents),
                "jobs": self.run.jobs,
                "timeout_s": self.run.timeout_s,
                "verify_timeout_s": self.run.verify_timeout_s,
                "index_timeout_s": self.run.index_timeout_s,
                "output_dir": self.run.output_dir,
                "wire_proxy": self.run.wire_proxy,
                "ogcode_env": dict(self.run.ogcode_env),
                "sandbox": self.run.sandbox,
                "hidden_paths": list(self.run.hidden_paths),
                "workdir": self.run.workdir,
                "agent_env": dict(self.run.agent_env),
                "ogcode_directive": self.run.ogcode_directive,
            },
        }


def available_presets() -> list[str]:
    """Names a user can pass to ``--config`` without a path."""
    return sorted(path.stem for path in CONFIGS_DIR.glob("*.json"))


def resolve_config_path(selector: str) -> pathlib.Path:
    """Turn ``ollama-cloud`` or a path into an existing config file."""
    candidate = pathlib.Path(selector).expanduser()
    if candidate.is_file():
        return candidate.resolve()
    # A bare name is a preset.  A path-looking selector that does not exist is
    # an error, not a reason to guess and run a different config.
    if "/" in selector or selector.endswith(".json"):
        raise SystemExit(f"config file not found: {selector}")
    preset = CONFIGS_DIR / f"{selector}.json"
    if preset.is_file():
        return preset
    raise SystemExit(
        f"unknown config {selector!r}; available presets: {', '.join(available_presets())}"
    )


def _expect(condition: bool, message: str) -> None:
    if not condition:
        raise SystemExit(message)


def _as_mapping(value: Any, where: str) -> dict[str, Any]:
    _expect(isinstance(value, dict), f"{where} must be a JSON object")
    return value


def _positive_int(value: Any, where: str) -> int:
    _expect(isinstance(value, int) and not isinstance(value, bool) and value > 0, f"{where} must be a positive integer")
    return value


def _string_list(value: Any, where: str) -> list[str]:
    _expect(isinstance(value, list) and all(isinstance(item, str) and item.strip() for item in value), f"{where} must be a list of non-empty strings")
    return [item.strip() for item in value]


def _validate_price(
    price: Any, where: str, allow_zero: bool = False
) -> dict[str, float]:
    price = _as_mapping(price, where)
    allowed = {"input", "output", "cache_read", "cache_write"}
    unknown = sorted(set(price) - allowed)
    _expect(not unknown, f"{where} has unknown keys: {', '.join(unknown)}")
    for key in ("input", "output"):
        _expect(key in price, f"{where} must include {key!r}")
    for key, value in price.items():
        _expect(isinstance(value, (int, float)) and not isinstance(value, bool) and value >= 0, f"{where}.{key} must be a non-negative number")
    validated = {key: float(value) for key, value in price.items()}
    if not allow_zero:
        _expect(
            validated["input"] > 0 or validated["output"] > 0,
            f"{where} must not be all zero (input and output are both 0); "
            "use a tiny positive rate if cost must read 0, or pass "
            "--allow-zero-price for a real run",
        )
    return validated


def _parse_provider(raw: Any) -> ProviderConfig:
    data = _as_mapping(raw, "provider")
    allowed = {"kind", "base_url", "api_key_env", "name", "opencode_provider"}
    unknown = sorted(set(data) - allowed)
    _expect(not unknown, f"provider has unknown keys: {', '.join(unknown)}")

    kind = data.get("kind")
    _expect(kind in PROVIDER_KINDS, f"provider.kind must be one of: {', '.join(PROVIDER_KINDS)}")

    base_url = data.get("base_url")
    if base_url is not None:
        _expect(isinstance(base_url, str) and base_url.startswith(("http://", "https://")), "provider.base_url must start with http:// or https://")
        base_url = base_url.rstrip("/")

    api_key_env = data.get("api_key_env")
    if api_key_env is not None:
        _expect(isinstance(api_key_env, str) and bool(_ENV_NAME.match(api_key_env)), "provider.api_key_env must be an environment variable name")

    name = data.get("name")
    if name is not None:
        _expect(isinstance(name, str) and name.strip(), "provider.name must be a non-empty string")

    opencode_provider = data.get("opencode_provider")
    if opencode_provider is not None:
        _expect(isinstance(opencode_provider, str) and bool(_PROVIDER_ID.match(opencode_provider)), "provider.opencode_provider must be a provider id")

    if kind == "custom":
        _expect(bool(base_url), "provider.base_url is required for a custom endpoint")
        _expect(bool(api_key_env), "provider.api_key_env is required for a custom endpoint")

    return ProviderConfig(
        kind=kind,
        base_url=base_url,
        api_key_env=api_key_env,
        name=name.strip() if name else None,
        opencode_provider=opencode_provider,
    )


def _parse_model(raw: Any, allow_zero_price: bool = False) -> ModelConfig:
    data = _as_mapping(raw, "model")
    allowed = {"id", "pricing", "context_window"}
    unknown = sorted(set(data) - allowed)
    _expect(not unknown, f"model has unknown keys: {', '.join(unknown)}")
    model_id = data.get("id")
    _expect(isinstance(model_id, str) and model_id.strip(), "model.id must be a non-empty string")
    pricing = data.get("pricing")
    raw_window = data.get("context_window")
    context_window = None
    if raw_window is not None:
        context_window = _positive_int(raw_window, "model.context_window")
    return ModelConfig(
        id=model_id.strip(),
        pricing=_validate_price(pricing, "model.pricing", allow_zero_price) if pricing is not None else None,
        context_window=context_window,
    )


def _parse_agents(raw: Any) -> dict[str, AgentConfig]:
    data = _as_mapping(raw, "agents")
    unknown = sorted(set(data) - set(AGENT_NAMES))
    _expect(not unknown, f"agents has unknown names: {', '.join(unknown)}")
    agents: dict[str, AgentConfig] = {}
    for name in AGENT_NAMES:
        entry = data.get(name, {})
        entry = _as_mapping(entry, f"agents.{name}")
        extra = sorted(set(entry) - {"model", "extra_args"})
        _expect(not extra, f"agents.{name} has unknown keys: {', '.join(extra)}")
        model = entry.get("model")
        if model is not None:
            _expect(isinstance(model, str) and model.strip(), f"agents.{name}.model must be a non-empty string")
            model = model.strip()
        extra_args = entry.get("extra_args", [])
        _expect(isinstance(extra_args, list) and all(isinstance(item, str) for item in extra_args), f"agents.{name}.extra_args must be a list of strings")
        agents[name] = AgentConfig(model=model, extra_args=list(extra_args))
    return agents


def _parse_run(raw: Any) -> RunConfig:
    data = _as_mapping(raw, "run")
    allowed = {
        "reps",
        "tasks",
        "agents",
        "jobs",
        "timeout_s",
        "verify_timeout_s",
        "index_timeout_s",
        "output_dir",
        "wire_proxy",
        "ogcode_env",
        "sandbox",
        "hidden_paths",
        "workdir",
        "agent_env",
        "ogcode_directive",
    }
    unknown = sorted(set(data) - allowed)
    _expect(not unknown, f"run has unknown keys: {', '.join(unknown)}")

    reps = _positive_int(data.get("reps", 5), "run.reps")
    jobs = _positive_int(data.get("jobs", 1), "run.jobs")
    jobs_cap = max(1, (os.cpu_count() or 2) // 2)
    _expect(
        jobs <= jobs_cap,
        f"run.jobs must be at most {jobs_cap} on this machine "
        f"(oversubscription invalidates timing); got {jobs}",
    )
    timeout_s = _positive_int(data.get("timeout_s", 600), "run.timeout_s")
    verify_timeout_s = _positive_int(data.get("verify_timeout_s", 300), "run.verify_timeout_s")
    index_timeout_s = _positive_int(data.get("index_timeout_s", 900), "run.index_timeout_s")

    tasks_raw = data.get("tasks", "all")
    if isinstance(tasks_raw, str):
        _expect(tasks_raw.strip() in ("", "all"), "run.tasks must be 'all' or a list of task names")
        tasks: list[str] = []
    else:
        tasks = _string_list(tasks_raw, "run.tasks")
        _expect(bool(tasks), "run.tasks must contain at least one task")
        # A repeated name would silently run the same pair twice.
        tasks = list(dict.fromkeys(tasks))

    agents_raw = data.get("agents", list(AGENT_NAMES))
    agents = _string_list(agents_raw, "run.agents")
    _expect(bool(agents), "run.agents must contain at least one agent")
    unknown_agents = sorted(set(agents) - set(AGENT_NAMES))
    _expect(not unknown_agents, f"run.agents has unknown names: {', '.join(unknown_agents)}")
    # A duplicate would otherwise run the same pair twice and distort the
    # repetition count without any indication in the report.
    agents = list(dict.fromkeys(agents))

    output_dir = data.get("output_dir", "results")
    _expect(isinstance(output_dir, str) and output_dir.strip(), "run.output_dir must be a non-empty string")

    wire_proxy = data.get("wire_proxy", True)
    _expect(isinstance(wire_proxy, bool), "run.wire_proxy must be true or false")

    ogcode_env_raw = data.get("ogcode_env", {})
    ogcode_env = _as_mapping(ogcode_env_raw, "run.ogcode_env")
    for key, value in ogcode_env.items():
        _expect(
            bool(_ENV_NAME.match(key)),
            f"run.ogcode_env has an invalid variable name: {key!r}",
        )
        _expect(
            isinstance(value, str),
            f"run.ogcode_env.{key} must be a string",
        )

    sandbox = data.get("sandbox", "host")
    _expect(
        sandbox in SANDBOX_MODES,
        f"run.sandbox must be one of {', '.join(SANDBOX_MODES)}; got {sandbox!r}",
    )
    _expect(
        sandbox != "offline" or wire_proxy,
        "run.sandbox 'offline' needs run.wire_proxy: the loopback recorder is "
        "the only route to the provider once outbound network is blocked",
    )
    hidden_paths = _string_list(data.get("hidden_paths", []), "run.hidden_paths")

    workdir = data.get("workdir", "")
    _expect(isinstance(workdir, str), "run.workdir must be a string")
    workdir = workdir.strip()
    _expect(
        not workdir or jobs == 1,
        "run.workdir runs every attempt at one path, so run.jobs must be 1",
    )

    agent_env_raw = data.get("agent_env", {})
    agent_env = _as_mapping(agent_env_raw, "run.agent_env")
    for key, value in agent_env.items():
        _expect(
            bool(_ENV_NAME.match(key)),
            f"run.agent_env has an invalid variable name: {key!r}",
        )
        _expect(
            isinstance(value, str),
            f"run.agent_env.{key} must be a string",
        )

    ogcode_directive = data.get("ogcode_directive", "tests")
    _expect(
        ogcode_directive in OGCODE_DIRECTIVES,
        "run.ogcode_directive must be one of "
        f"{', '.join(OGCODE_DIRECTIVES)}; got {ogcode_directive!r}",
    )

    return RunConfig(
        reps=reps,
        tasks=tasks,
        agents=agents,
        jobs=jobs,
        timeout_s=timeout_s,
        verify_timeout_s=verify_timeout_s,
        index_timeout_s=index_timeout_s,
        output_dir=output_dir.strip(),
        wire_proxy=wire_proxy,
        ogcode_env=dict(ogcode_env),
        sandbox=sandbox,
        hidden_paths=hidden_paths,
        workdir=workdir,
        agent_env=dict(agent_env),
        ogcode_directive=ogcode_directive,
    )


def expand_home(value: str) -> str:
    """Replace ``{home}`` with the developer's home directory.

    The measured child runs under a throwaway ``HOME``, so a path a config
    needs to hand it -- a prepared toolchain cache, a stable work directory --
    cannot be written with ``~`` or ``$HOME``.
    """
    return value.replace("{home}", str(pathlib.Path.home()))


def load_config(
    selector: str, allow_zero_price: bool = False
) -> BenchmarkConfig:
    """Load a preset or a path and validate every field.

    ``allow_zero_price`` (the CLI's ``--allow-zero-price`` / dry-run paths)
    permits an all-zero embedded price, which otherwise reads as $0 spending
    and is rejected; a real run without the flag stops at the price gate.
    """
    path = resolve_config_path(selector)
    data = _as_mapping(util.read_json(path), f"config {path}")
    allowed = {"$schema", "name", "description", "provider", "model", "agents", "run"}
    unknown = sorted(set(data) - allowed)
    _expect(not unknown, f"{path} has unknown keys: {', '.join(unknown)}")

    name = data.get("name", path.stem)
    _expect(isinstance(name, str) and name.strip(), "name must be a non-empty string")
    description = data.get("description", "")
    _expect(isinstance(description, str), "description must be a string")
    _expect("provider" in data, f"{path}: provider is required")
    _expect("model" in data, f"{path}: model is required")

    return BenchmarkConfig(
        name=name.strip(),
        description=description,
        provider=_parse_provider(data["provider"]),
        model=_parse_model(data["model"], allow_zero_price),
        agents=_parse_agents(data.get("agents", {})),
        run=_parse_run(data.get("run", {})),
        source=path,
    )


def resolve_output_dir(config: BenchmarkConfig, cli_out: Optional[str]) -> pathlib.Path:
    """CLI output wins; otherwise a relative config path is package-relative."""
    if cli_out:
        return pathlib.Path(cli_out).expanduser().resolve()
    configured = pathlib.Path(config.run.output_dir).expanduser()
    if configured.is_absolute():
        return configured
    return (PACKAGE_ROOT / configured).resolve()


def task_names(config: BenchmarkConfig) -> list[str]:
    """Expand ``run.tasks`` against the tasks directory.

    ``run.tasks`` holds task names and suite labels; an empty list means every
    task that is not marked on-request (``on_request.txt``).  A label selects
    every task whose ``suite.txt`` holds it, on-request or not.
    """
    from . import fixtures  # local import: fixtures imports TASKS_DIR from here

    if not config.run.tasks:
        return fixtures.discover_default_tasks()
    # Config objects built by hand (tests, CLI overrides) may repeat a name;
    # expansion dedupes preserving order so a task never runs twice.
    selected, unknown = fixtures.expand_selectors(config.run.tasks)
    _expect(
        not unknown,
        f"unknown task(s) or suite(s): {', '.join(unknown)}; "
        f"available: {', '.join(fixtures.discover_all_tasks())}",
    )
    return selected


def resolve_pricing(
    config: BenchmarkConfig,
    pricing_path: Optional[pathlib.Path] = None,
    allow_zero_price: bool = False,
) -> tuple[Optional[dict[str, float]], str]:
    """Resolve the shared price table, returning ``(price, source)``.

    A price embedded in the chosen config wins over the package table, because
    a provider-specific config is the more local statement of intent.  A model
    without a price is allowed in ``--dry-run`` but rejected by a real run in
    the CLI, where spending money without a price would be misleading.
    """
    if config.model.pricing is not None:
        return config.model.pricing, "config"
    path = pricing_path or DEFAULT_PRICING
    table = util.read_json(path)
    models = table.get("models") if isinstance(table, dict) else None
    if isinstance(models, dict) and isinstance(models.get(config.model.id), dict):
        return _validate_price(models[config.model.id], f"{path}: models.{config.model.id}", allow_zero_price), str(path)
    return None, "missing"


def config_summary(config: BenchmarkConfig) -> str:
    """One-line description used by ``--list-configs``."""
    return f"{config.name:28s} {config.provider.kind:14s} model={config.model.id}"
