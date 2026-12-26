"""Wire-proxy token meter for Harbor trials.

Each Harbor trial gets its own ``benchlib.wireproxy.WireProxy`` on the host,
started when the timed agent run begins (after ``configure()``/index build, so
setup spend never enters the wire log) and stopped when the run ends. The proxy
listens on host loopback and the container dials it through
``host.docker.internal`` (verified reachable from a Colima container with the
listener bound to 127.0.0.1). Rows land in ``<trial>/agent/wire.jsonl`` and the
stop summary in ``<trial>/agent/wire.summary.json``.

The adapters (``harbor_ogcode.py``, ``harbor_opencode.py``) call
:func:`start_trial_proxy` / :func:`stop_trial_proxy`; ``OGCODE_HARBOR_WIRE=off``
turns the recorder off so a run can go direct.

Priced afterwards by ``.ogcode/scripts/harbor_cost.py`` with the shared table
(``benchlib.pricing.shared_cost``), the same formula the local harness uses.
"""

from __future__ import annotations

import json
import os
import pathlib
import sys
from typing import Any, Optional

_REPO = pathlib.Path(__file__).resolve().parents[1]
_BENCHMARK = str(_REPO / "benchmark")
if _BENCHMARK not in sys.path:
    sys.path.insert(0, _BENCHMARK)

from benchlib import wireproxy  # noqa: E402

WIRE_ENV = "OGCODE_HARBOR_WIRE"
# Docker resolves this name to the host; under Colima it reaches a listener on
# macOS loopback (verified 2026-12-18 from a container to a 127.0.0.1 listener).
CONTAINER_CLIENT_HOST = "host.docker.internal"
WIRE_FILENAME = "wire.jsonl"
SUMMARY_FILENAME = "wire.summary.json"


def wire_enabled() -> bool:
    """Whether a trial should start a recorder (default on)."""
    raw = (os.environ.get(WIRE_ENV) or "").strip().lower()
    return raw not in ("0", "false", "no", "off")


def start_trial_proxy(
    logs_dir: pathlib.Path,
    upstream: Optional[str],
    logger: Any = None,
) -> Optional[wireproxy.WireProxy]:
    """Start a recorder for one trial; ``None`` when off or no upstream."""
    if not wire_enabled():
        return None
    if not upstream:
        if logger is not None:
            logger.warning(
                "wire proxy: no provider base URL to forward to; running direct"
            )
        return None
    sink = pathlib.Path(logs_dir) / WIRE_FILENAME
    try:
        return wireproxy.WireProxy(
            upstream,
            sink,
            client_host=CONTAINER_CLIENT_HOST,
        ).start()
    except Exception:  # noqa: BLE001 - a recorder failure must not fail the trial
        if logger is not None:
            logger.warning("wire proxy: could not start recorder", exc_info=True)
        return None


def container_base_url(proxy: wireproxy.WireProxy) -> str:
    """Base URL the container dials to reach ``proxy``."""
    return proxy.client_base_url


def stop_trial_proxy(
    proxy: Optional[wireproxy.WireProxy],
    logs_dir: pathlib.Path,
) -> Optional[dict[str, Any]]:
    """Stop the recorder and write its summary beside the wire log."""
    if proxy is None:
        return None
    summary = proxy.stop()
    try:
        (pathlib.Path(logs_dir) / SUMMARY_FILENAME).write_text(
            json.dumps(summary, indent=2, sort_keys=True) + "\n"
        )
    except OSError:
        pass
    return summary
